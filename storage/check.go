package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Check proves that the configured storage works, with one tiny object that
// it removes again: it uploads a part through a signed link, joins it, reads
// it back and deletes it, and asks the storage service the question a
// browser at origin asks before it may upload (the bucket's CORS rule). It
// writes a line per step to w and returns an error if any step failed. When
// the CORS rule is missing, it prints the exact rule to add.
//
// origin is the site's own address, for example https://www.example.com.
// client replaces the default HTTP client; pass nil outside tests.
func Check(ctx context.Context, d Driver, origin string, client *http.Client, w io.Writer) error {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	if _, ok := d.(*Disk); ok {
		fmt.Fprintln(w, "storage driver: disk (files are kept in a folder and served by the site itself)")
		key := "keel-check/" + randomID() + ".txt"
		if err := d.Put(ctx, Private, key, "text/plain", []byte("keel")); err != nil {
			return fmt.Errorf("the storage folder cannot be written: %w", err)
		}
		if err := d.Delete(ctx, Private, key); err != nil {
			return err
		}
		fmt.Fprintln(w, "write and delete a file ... ok")
		return nil
	}

	var failed []string
	step := func(name string, err error) bool {
		if err != nil {
			fmt.Fprintf(w, "%s ... FAILED: %v\n", name, err)
			failed = append(failed, name)
			return false
		}
		fmt.Fprintf(w, "%s ... ok\n", name)
		return true
	}
	body := []byte("keel storage check")
	key := "keel-check/" + randomID() + ".txt"

	id, err := d.CreateUpload(ctx, Private, key, "text/plain")
	if !step("start an upload", err) {
		return errors.New("storage: the upload could not be started; check the endpoint, the access key and the bucket's name")
	}
	// Whatever happens next, leave nothing behind.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = d.AbortUpload(cleanup, Private, key, id)
		_ = d.Delete(cleanup, Private, key)
	}()

	link, err := d.SignPart(Private, key, id, 1, int64(len(body)), 5*time.Minute)
	if err != nil {
		return err
	}

	// What a browser does first: ask whether a page at origin may PUT here.
	corsOK := false
	pre, _ := http.NewRequestWithContext(ctx, http.MethodOptions, link, nil)
	pre.Header.Set("Origin", origin)
	pre.Header.Set("Access-Control-Request-Method", "PUT")
	if res, err := client.Do(pre); err != nil {
		step("ask as a browser would (CORS)", err)
	} else {
		res.Body.Close()
		allowed := res.Header.Get("Access-Control-Allow-Origin")
		methods := strings.ToUpper(res.Header.Get("Access-Control-Allow-Methods"))
		corsOK = res.StatusCode < 300 && (allowed == origin || allowed == "*") && (strings.Contains(methods, "PUT") || methods == "*")
		if corsOK {
			step("ask as a browser would (CORS)", nil)
		} else {
			step("ask as a browser would (CORS)", fmt.Errorf("the bucket has no CORS rule that lets %s upload", origin))
		}
	}

	put, _ := http.NewRequestWithContext(ctx, http.MethodPut, link, bytes.NewReader(body))
	put.Header.Set("Origin", origin)
	res, err := client.Do(put)
	if err == nil {
		res.Body.Close()
		if res.StatusCode >= 300 {
			err = fmt.Errorf("the storage service answered %d", res.StatusCode)
		}
	}
	if step("upload a part through a signed link", err) {
		parts, err := d.ListParts(ctx, Private, key, id)
		if err == nil && (len(parts) != 1 || parts[0].Size != int64(len(body))) {
			err = fmt.Errorf("the storage service lists %d part(s)", len(parts))
		}
		if step("list the parts", err) && step("join the upload", d.CompleteUpload(ctx, Private, key, id, parts)) {
			obj, err := d.Head(ctx, Private, key)
			if err == nil && obj.Size != int64(len(body)) {
				err = fmt.Errorf("the object is %d bytes, not %d", obj.Size, len(body))
			}
			step("look at the object", err)

			get, err := d.SignGet(Private, key, GetOptions{Download: "check.txt"}, 5*time.Minute)
			if err == nil {
				var res *http.Response
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, get, nil)
				if res, err = client.Do(req); err == nil {
					got, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
					res.Body.Close()
					switch {
					case res.StatusCode != http.StatusOK || !bytes.Equal(got, body):
						err = fmt.Errorf("the download answered %d", res.StatusCode)
					case !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment"):
						err = errors.New("the storage service ignored the download file name")
					}
				}
			}
			step("download through a signed link", err)
			step("delete the object", d.Delete(ctx, Private, key))
		}
	}

	if !corsOK {
		fmt.Fprintf(w, `
Browsers will refuse to upload until the bucket has this CORS rule. In the
Cloudflare dashboard open R2, the bucket, Settings, CORS Policy, and add:

[
  {
    "AllowedOrigins": [%q],
    "AllowedMethods": ["PUT"],
    "AllowedHeaders": ["content-type"],
    "MaxAgeSeconds": 3600
  }
]
`, origin)
	} else {
		fmt.Fprintf(w, "browsers at %s may upload\n", origin)
	}
	if len(failed) > 0 {
		return fmt.Errorf("storage: %d step(s) failed: %s", len(failed), strings.Join(failed, "; "))
	}
	return nil
}
