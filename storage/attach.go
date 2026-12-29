package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// attachInMemory is the size up to which Attach holds a derived file in
// memory and stores it in one request. Larger ones are streamed. It is a
// variable so tests can lower it.
var attachInMemory int64 = 8 << 20

// attachPart is the part size Attach uses when it streams to a storage
// service that takes uploads in parts.
const attachPart = 16 << 20

// maxAttach is the largest derived file Attach accepts: what R2 takes in one
// object made of 10,000 parts of attachPart.
const maxAttach = 10_000 * attachPart

// streamPutter is a driver that can store an object of any size from a
// reader by itself. The disk driver can; for R2 the service sends parts.
type streamPutter interface {
	putStream(ctx context.Context, b Bucket, key, contentType string, r io.Reader, size int64) error
}

// Download writes the bytes of a ready file, as uploaded, to w. It is for
// background work that needs the original, such as making a video's poster.
// It does not check who is asking.
func (s *Service) Download(ctx context.Context, id string, w io.Writer) error {
	f, err := s.File(ctx, id)
	if err != nil {
		return err
	}
	if !f.OriginalKept {
		return ErrNotFound
	}
	bucket := Private
	if f.published {
		bucket = Public
	}
	rc, err := s.d.Read(ctx, bucket, f.key, 0, -1)
	if err != nil {
		return err
	}
	defer rc.Close()
	n, err := io.Copy(w, rc)
	if err != nil {
		return fmt.Errorf("storage: reading a stored file: %w", err)
	}
	if n != f.Size {
		return fmt.Errorf("storage: a stored file is %d bytes; its record says %d", n, f.Size)
	}
	return nil
}

// Attach stores a file the server made from a ready file, such as a video's
// poster picture or a converted copy, as a variant of it. v needs Name and
// ContentType (and Width and Height when it is a picture or video); r must
// hold exactly size bytes. The variant goes where the kind's other variants
// go, is linked to with URL and URLOptions.Variant, and is removed with the
// file. Attaching again under the same name replaces the earlier one.
//
// The bytes come from the site's own code, not from a visitor, so they are
// not checked the way an upload is.
func (s *Service) Attach(ctx context.Context, id string, v FileVariant, r io.Reader, size int64) error {
	if !variantName.MatchString(v.Name) {
		return fmt.Errorf("storage: %q cannot be a variant's name", v.Name)
	}
	ext := Extension(v.ContentType)
	if ext == "" {
		return fmt.Errorf("storage: a variant cannot have the type %q", v.ContentType)
	}
	if size <= 0 || size > maxAttach {
		return fmt.Errorf("storage: a variant must be between 1 byte and %d bytes", int64(maxAttach))
	}
	if !publicID.MatchString(id) {
		return ErrNotFound
	}
	row, err := scanRow(s.pool.QueryRow(ctx, `select `+rowColumns+` from keel.files where public_id = $1 and status = 'ready'`, id))
	if err != nil {
		return err
	}
	bucket := Private
	if k, ok := s.Kind(row.kind); ok && k.Public && s.d.HasPublic() {
		bucket = Public
	}
	key := strings.TrimSuffix(row.key, Extension(row.contentType)) + "-" + v.Name + ext

	if size <= attachInMemory {
		data, err := io.ReadAll(io.LimitReader(r, size+1))
		if err != nil {
			return fmt.Errorf("storage: reading what to attach: %w", err)
		}
		if int64(len(data)) != size {
			return fmt.Errorf("storage: what to attach is not the %d bytes it was said to be", size)
		}
		if err := s.d.Put(ctx, bucket, key, v.ContentType, data); err != nil {
			return err
		}
	} else if sp, ok := s.d.(streamPutter); ok {
		if err := sp.putStream(ctx, bucket, key, v.ContentType, r, size); err != nil {
			return err
		}
	} else if err := putThroughParts(ctx, s.d, s.o.HTTPClient, bucket, key, v.ContentType, r, size, attachPart); err != nil {
		return err
	}

	// The row is written only if the file is still there; a file deleted
	// while its variant was being stored must not leave the object behind.
	// The file's row is locked against a delete for the length of the
	// statement, so a delete either sees this variant or comes first.
	tag, err := s.pool.Exec(ctx,
		`insert into keel.file_variants (file_id, name, object_key, public, content_type, width, height, size)
		 select id, $2, $3, $4, $5, $6, $7, $8 from keel.files where id = $1 and status = 'ready' for share
		 on conflict (file_id, name) do update set object_key = excluded.object_key, public = excluded.public,
			content_type = excluded.content_type, width = excluded.width, height = excluded.height, size = excluded.size`,
		row.id, v.Name, key, bucket == Public, v.ContentType, v.Width, v.Height, size)
	if err == nil && tag.RowsAffected() == 1 {
		return nil
	}
	if delErr := s.d.Delete(context.WithoutCancel(ctx), bucket, key); delErr != nil {
		s.log.Warn("storage: an attached file whose record could not be written is still in storage", "error", delErr.Error())
	}
	if err != nil {
		return err
	}
	return ErrNotFound
}

// putThroughParts stores an object of any size on a storage service that
// takes uploads in parts, by sending the parts itself through the same
// signed links a browser would use. Nothing is left behind when it fails.
func putThroughParts(ctx context.Context, d Driver, client *http.Client, b Bucket, key, contentType string, r io.Reader, size, partSize int64) error {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	uploadID, err := d.CreateUpload(ctx, b, key, contentType)
	if err != nil {
		return err
	}
	abort := func(cause error) error {
		if err := d.AbortUpload(context.WithoutCancel(ctx), b, key, uploadID); err != nil {
			return errors.Join(cause, fmt.Errorf("storage: the unfinished upload could not be discarded: %w", err))
		}
		return cause
	}
	buf := make([]byte, min(partSize, size))
	for number, sent := 1, int64(0); sent < size; number++ {
		n := min(partSize, size-sent)
		if _, err := io.ReadFull(r, buf[:n]); err != nil {
			return abort(fmt.Errorf("storage: what to store ended before the %d bytes it was said to be", size))
		}
		link, err := d.SignPart(b, key, uploadID, number, n, 15*time.Minute)
		if err != nil {
			return abort(err)
		}
		if err := putPart(ctx, client, link, buf[:n]); err != nil {
			return abort(err)
		}
		sent += n
	}
	parts, err := d.ListParts(ctx, b, key, uploadID)
	if err != nil {
		return abort(err)
	}
	var total int64
	for _, p := range parts {
		total += p.Size
	}
	if total != size {
		return abort(fmt.Errorf("storage: the storage service holds %d of %d bytes", total, size))
	}
	if err := d.CompleteUpload(ctx, b, key, uploadID, parts); err != nil {
		return abort(err)
	}
	return nil
}

// putPart sends one part to its signed link, trying up to three times.
func putPart(ctx context.Context, client *http.Client, link string, data []byte) error {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, link, bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.ContentLength = int64(len(data))
		resp, err := client.Do(req)
		if err != nil {
			last = errors.New("storage: a part could not be sent to the storage service")
			continue
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		if resp.StatusCode/100 == 2 {
			return nil
		}
		last = fmt.Errorf("storage: the storage service answered %d to a part", resp.StatusCode)
		if resp.StatusCode/100 == 4 {
			break
		}
	}
	return last
}

// putStream implements streamPutter: the disk driver writes the file
// straight into its folder, through a temporary name so a half-written file
// is never seen.
func (d *Disk) putStream(_ context.Context, b Bucket, key, contentType string, r io.Reader, size int64) error {
	dataPath, typePath, err := d.objectPath(b, key)
	if err != nil {
		return err
	}
	for _, p := range []string{dataPath, typePath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(dataPath), ".incoming-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(r, size+1))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n != size {
		return fmt.Errorf("storage: what to store is not the %d bytes it was said to be", size)
	}
	if err := os.WriteFile(typePath, []byte(contentType), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dataPath)
}
