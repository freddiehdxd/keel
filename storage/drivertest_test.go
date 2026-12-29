package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// randomKey returns an object key no other test run uses.
func randomKey(prefix, ext string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "/" + hex.EncodeToString(b[:]) + ext
}

// httpDo sends body to a signed link and returns the status, the headers and
// the answer's body.
func httpDo(t testing.TB, c *http.Client, method, link string, body []byte) (int, http.Header, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, link, rd)
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s to a signed link: %v", method, err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, got
}

// testDriver checks that a driver keeps every promise of the Driver
// interface. part is the size of a full part the driver accepts; prefix
// keeps this run's objects apart from everything else in the bucket.
func testDriver(t *testing.T, d Driver, c *http.Client, part int, prefix string) {
	ctx := context.Background()
	ttl := time.Minute
	full := bytes.Repeat([]byte("keel"), part/4)
	tail := []byte("the end")
	whole := append(append(append([]byte{}, full...), full...), tail...)

	t.Run("an upload in parts becomes one object", func(t *testing.T) {
		key := randomKey(prefix, ".bin")
		t.Cleanup(func() { _ = d.Delete(ctx, Private, key) })
		id, err := d.CreateUpload(ctx, Private, key, "application/octet-stream")
		if err != nil || id == "" {
			t.Fatalf("CreateUpload: %q, %v", id, err)
		}
		if _, err := d.Head(ctx, Private, key); !errors.Is(err, ErrNotFound) {
			t.Fatalf("the object exists before the upload is finished: %v", err)
		}
		links := map[int]string{}
		for n, body := range map[int][]byte{1: full, 2: full, 3: tail} {
			link, err := d.SignPart(Private, key, id, n, int64(len(body)), ttl)
			if err != nil {
				t.Fatal(err)
			}
			links[n] = link
			if status, _, msg := httpDo(t, c, "PUT", link, body); status != 200 {
				t.Fatalf("part %d: status %d: %.200s", n, status, msg)
			}
		}
		// A body of another size is refused, whichever way it is wrong.
		link, _ := d.SignPart(Private, key, id, 4, 10, ttl)
		if status, _, _ := httpDo(t, c, "PUT", link, []byte("eleven byte")); status < 400 {
			t.Errorf("a part one byte too long got status %d", status)
		}
		// A link is for one part number only.
		if status, _, _ := httpDo(t, c, "PUT", strings.Replace(links[3], "partNumber=3", "partNumber=5", 1), tail); status < 400 {
			t.Errorf("a link rewritten for another part got status %d", status)
		}

		parts, err := d.ListParts(ctx, Private, key, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(parts) != 3 || parts[0].Number != 1 || parts[2].Number != 3 ||
			parts[0].Size != int64(len(full)) || parts[2].Size != int64(len(tail)) || parts[0].ETag == "" {
			t.Fatalf("ListParts = %+v", parts)
		}
		if err := d.CompleteUpload(ctx, Private, key, id, parts); err != nil {
			t.Fatalf("CompleteUpload: %v", err)
		}

		obj, err := d.Head(ctx, Private, key)
		if err != nil || obj.Size != int64(len(whole)) || obj.ContentType != "application/octet-stream" {
			t.Fatalf("Head = %+v, %v", obj, err)
		}
		rc, err := d.Read(ctx, Private, key, 0, -1)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(rc)
		rc.Close()
		if !bytes.Equal(got, whole) {
			t.Fatalf("the object is %d bytes and differs from what was sent (%d bytes)", len(got), len(whole))
		}
		rc, err = d.Read(ctx, Private, key, int64(len(whole)-7), 3)
		if err != nil {
			t.Fatal(err)
		}
		got, _ = io.ReadAll(rc)
		rc.Close()
		if string(got) != "the" {
			t.Errorf("a ranged read gave %q", got)
		}

		// Once the upload is finished its links are dead and it is gone.
		if status, _, _ := httpDo(t, c, "PUT", links[1], full); status < 400 {
			t.Errorf("a part link still worked after the upload was finished: status %d", status)
		}
		if _, err := d.ListParts(ctx, Private, key, id); !errors.Is(err, ErrNoUpload) {
			t.Errorf("ListParts after finishing: %v", err)
		}

		// Signed downloads.
		show, err := d.SignGet(Private, key, GetOptions{ContentType: "text/plain"}, ttl)
		if err != nil {
			t.Fatal(err)
		}
		status, h, body := httpDo(t, c, "GET", show, nil)
		if status != 200 || !bytes.Equal(body, whole) {
			t.Fatalf("signed GET: status %d, %d bytes", status, len(body))
		}
		if ct := h.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Errorf("the type override was ignored: %q", ct)
		}
		if cd := h.Get("Content-Disposition"); strings.Contains(cd, "attachment") {
			t.Errorf("a link for showing forces a download: %q", cd)
		}
		save, _ := d.SignGet(Private, key, GetOptions{Download: `my "résumé".pdf`}, ttl)
		_, h, _ = httpDo(t, c, "GET", save, nil)
		if cd := h.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "r%C3%A9sum%C3%A9") {
			t.Errorf("download link's Content-Disposition = %q", cd)
		}
		if status, _, _ := httpDo(t, c, "GET", strings.Replace(show, key, key+"x", 1), nil); status < 400 {
			t.Errorf("a download link rewritten for another object got status %d", status)
		}
		if status, _, _ := httpDo(t, c, "PUT", show, []byte("x")); status < 400 {
			t.Errorf("a download link accepted a PUT: status %d", status)
		}
		expired, _ := d.SignGet(Private, key, GetOptions{}, time.Second)
		time.Sleep(2100 * time.Millisecond)
		if status, _, _ := httpDo(t, c, "GET", expired, nil); status < 400 {
			t.Errorf("an expired link got status %d", status)
		}

		// Copy to the public bucket, when there is one.
		if d.HasPublic() {
			t.Cleanup(func() { _ = d.Delete(ctx, Public, key) })
			if err := d.Copy(ctx, Private, key, Public, key); err != nil {
				t.Fatalf("Copy: %v", err)
			}
			pub, err := d.Head(ctx, Public, key)
			if err != nil || pub.Size != obj.Size || pub.ContentType != obj.ContentType {
				t.Errorf("the public copy: %+v, %v", pub, err)
			}
			if u := d.PublicURL(key); !strings.HasSuffix(u, key) {
				t.Errorf("PublicURL = %q", u)
			}
		}

		if err := d.Delete(ctx, Private, key); err != nil {
			t.Fatal(err)
		}
		if err := d.Delete(ctx, Private, key); err != nil {
			t.Errorf("deleting an object twice: %v", err)
		}
		if _, err := d.Head(ctx, Private, key); !errors.Is(err, ErrNotFound) {
			t.Errorf("Head after delete: %v", err)
		}
		if _, err := d.Read(ctx, Private, key, 0, 10); !errors.Is(err, ErrNotFound) {
			t.Errorf("Read after delete: %v", err)
		}
	})

	t.Run("an aborted upload leaves nothing", func(t *testing.T) {
		key := randomKey(prefix, ".bin")
		id, err := d.CreateUpload(ctx, Private, key, "text/plain")
		if err != nil {
			t.Fatal(err)
		}
		link, _ := d.SignPart(Private, key, id, 1, int64(len(tail)), ttl)
		if status, _, _ := httpDo(t, c, "PUT", link, tail); status != 200 {
			t.Fatalf("part: status %d", status)
		}
		if err := d.AbortUpload(ctx, Private, key, id); err != nil {
			t.Fatal(err)
		}
		if err := d.AbortUpload(ctx, Private, key, id); err != nil {
			t.Errorf("aborting twice: %v", err)
		}
		if status, _, _ := httpDo(t, c, "PUT", link, tail); status < 400 {
			t.Errorf("a part link still worked after the upload was aborted: status %d", status)
		}
		if _, err := d.ListParts(ctx, Private, key, id); !errors.Is(err, ErrNoUpload) {
			t.Errorf("ListParts after abort: %v", err)
		}
		if _, err := d.Head(ctx, Private, key); !errors.Is(err, ErrNotFound) {
			t.Errorf("an aborted upload left an object: %v", err)
		}
	})

	t.Run("a replaced part cannot be finished with the old list", func(t *testing.T) {
		key := randomKey(prefix, ".bin")
		t.Cleanup(func() { _ = d.Delete(ctx, Private, key) })
		id, _ := d.CreateUpload(ctx, Private, key, "text/plain")
		t.Cleanup(func() { _ = d.AbortUpload(ctx, Private, key, id) })
		link, _ := d.SignPart(Private, key, id, 1, 7, ttl)
		httpDo(t, c, "PUT", link, []byte("version"))
		parts, _ := d.ListParts(ctx, Private, key, id)
		httpDo(t, c, "PUT", link, []byte("VERSION"))
		if err := d.CompleteUpload(ctx, Private, key, id, parts); err == nil {
			t.Error("the upload was finished with a list that no longer matches its parts")
		}
	})

	t.Run("small objects the server writes itself", func(t *testing.T) {
		key := randomKey(prefix, ".txt")
		if err := d.Put(ctx, Private, key, "text/plain", []byte("hello")); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Delete(ctx, Private, key) })
		obj, err := d.Head(ctx, Private, key)
		if err != nil || obj.Size != 5 || !strings.HasPrefix(obj.ContentType, "text/plain") {
			t.Errorf("Head = %+v, %v", obj, err)
		}
	})
}
