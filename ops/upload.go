package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/freddiehdxd/keel/storage"
)

// linkLife is how long the link for one piece of an upload works.
const linkLife = time.Hour

// partTimeout bounds the sending of one piece, so a stalled connection
// cannot hold a backup for ever.
const partTimeout = 30 * time.Minute

// partAttempts is how many times one piece is tried.
const partAttempts = 3

// upload stores the first size bytes of f under key in the private bucket.
// The file is sent in pieces read straight from disk, each through a link
// the driver signs, so a dump of any size is never held in memory and no
// single request has to carry it all. The object does not exist until every
// piece has arrived and been checked; on any failure the unfinished upload
// is discarded.
func (b *Backups) upload(ctx context.Context, f *os.File, size int64, key string) (err error) {
	part := partSizeFor(size, b.o.PartSize)
	count := int((size + part - 1) / part)

	id, err := b.driver.CreateUpload(ctx, storage.Private, key, "application/octet-stream")
	if err != nil {
		return fmt.Errorf("ops: starting the upload: %w", err)
	}
	defer func() {
		if err == nil {
			return
		}
		abortCtx, cancel := after(ctx, 30*time.Second)
		defer cancel()
		if abortErr := b.driver.AbortUpload(abortCtx, storage.Private, key, id); abortErr != nil {
			b.log.Error("ops: could not discard an unfinished backup upload", "key", key, "error", b.conn.scrub(abortErr.Error()))
		}
	}()

	want := make([]int64, count)
	for i := 0; i < count; i++ {
		offset := int64(i) * part
		length := min(part, size-offset)
		want[i] = length
		link, err := b.driver.SignPart(storage.Private, key, id, i+1, length, linkLife)
		if err != nil {
			return fmt.Errorf("ops: signing piece %d of the upload: %w", i+1, err)
		}
		if err := b.putPart(ctx, link, f, offset, length, i+1); err != nil {
			return err
		}
	}

	// What the storage service holds is what gets joined, so it is checked
	// against what was sent first.
	got, err := b.driver.ListParts(ctx, storage.Private, key, id)
	if err != nil {
		return fmt.Errorf("ops: listing the uploaded pieces: %w", err)
	}
	if len(got) != count {
		return fmt.Errorf("ops: the storage service holds %d pieces of the upload, not %d", len(got), count)
	}
	for i, p := range got {
		if p.Number != i+1 || p.Size != want[i] {
			return fmt.Errorf("ops: piece %d of the upload did not arrive whole", i+1)
		}
	}
	if err := b.driver.CompleteUpload(ctx, storage.Private, key, id, got); err != nil {
		return fmt.Errorf("ops: finishing the upload: %w", err)
	}
	return nil
}

// putPart sends length bytes of f from offset to a signed link, trying a
// few times when the network or the storage service fails. The link is a
// credential for as long as it lives, so it is never put in an error.
func (b *Backups) putPart(ctx context.Context, link string, f *os.File, offset, length int64, number int) error {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("ops: this storage driver's upload links are not full addresses, so backups cannot be sent through it; use the R2 driver")
	}
	var last error
	for attempt := 0; attempt < partAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * b.o.retryPause):
			}
		}
		retry, err := b.putOnce(ctx, link, f, offset, length, number)
		if err == nil {
			return nil
		}
		last = err
		if !retry {
			break
		}
	}
	return last
}

// putOnce makes one attempt to send a piece. retry says whether another
// attempt could help.
func (b *Backups) putOnce(ctx context.Context, link string, f *os.File, offset, length int64, number int) (retry bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, partTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, link, io.NewSectionReader(f, offset, length))
	if err != nil {
		return false, fmt.Errorf("ops: piece %d of the upload could not be sent", number)
	}
	req.ContentLength = length
	res, err := b.client.Do(req)
	if err != nil {
		if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return false, ctx.Err()
		}
		// The client's error repeats the link; only its cause is kept.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return true, fmt.Errorf("ops: sending piece %d of the upload: %w", number, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
	}()
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return false, nil
	}
	retry = res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusRequestTimeout
	return retry, fmt.Errorf("ops: the storage service answered %d to piece %d of the upload", res.StatusCode, number)
}
