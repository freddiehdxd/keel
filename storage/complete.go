package storage

import (
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// State is where an upload has got to.
type State string

const (
	// StatePending: the browser is still sending parts.
	StatePending State = "pending"
	// StateChecking: the server is checking what arrived. Ask again soon.
	StateChecking State = "checking"
	// StateReady: the file passed every check and can be used.
	StateReady State = "ready"
	// StateRefused: the file failed a check and was removed.
	StateRefused State = "refused"
)

// Result is the answer to Complete and Status.
type Result struct {
	// State is where the upload has got to.
	State State
	// Kind is the name of the upload's kind.
	Kind string
	// File is set when State is StateReady.
	File *File
	// Reason is the Refused code when State is StateRefused.
	Reason string
	// Missing lists parts the storage service does not have, when Complete
	// was asked too early. The upload is still pending: send them and ask
	// again.
	Missing []int
}

// errMissing means parts have not arrived yet.
var errMissing = errors.New("storage: parts are missing")

// Complete asks for the owner's upload to be checked and made ready. It is
// safe to call again and again: for a ready file it answers with the file,
// for a refused one with the reason, and while the checks run it answers
// StateChecking, so the caller asks again (Status does not start anything).
//
// The checks run in the background of this process so that the request never
// waits long; Complete waits for them only up to Options.CompleteWait.
func (s *Service) Complete(ctx context.Context, owner int64, id string) (Result, error) {
	r, err := s.load(ctx, owner, id)
	if err != nil {
		return Result{}, err
	}
	if r.status == statusReady || r.status == statusRefused {
		return s.result(ctx, r, nil)
	}
	job := s.startCheck(ctx, r.id)
	timer := time.NewTimer(s.o.CompleteWait)
	defer timer.Stop()
	var missing []int
	if job != nil {
		select {
		case <-job.done:
			missing = job.missing
		case <-timer.C:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	} else {
		// Another server process is checking it. Look again shortly.
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
	wait:
		for {
			if r, err = s.load(ctx, owner, id); err != nil || r.status != statusChecking {
				break wait
			}
			select {
			case <-tick.C:
			case <-timer.C:
				break wait
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
		}
	}
	if r, err = s.load(ctx, owner, id); err != nil {
		return Result{}, err
	}
	return s.result(ctx, r, missing)
}

// Status reports where the owner's upload has got to, without starting
// anything.
func (s *Service) Status(ctx context.Context, owner int64, id string) (Result, error) {
	r, err := s.load(ctx, owner, id)
	if err != nil {
		return Result{}, err
	}
	return s.result(ctx, r, nil)
}

// result turns a row into the answer for its owner.
func (s *Service) result(ctx context.Context, r *row, missing []int) (Result, error) {
	switch r.status {
	case statusReady:
		f, err := s.fileOf(ctx, r)
		if err != nil {
			return Result{}, err
		}
		return Result{State: StateReady, Kind: r.kind, File: f}, nil
	case statusRefused:
		res := Result{State: StateRefused, Kind: r.kind}
		if r.refusal != nil {
			res.Reason = *r.refusal
		}
		return res, nil
	case statusChecking:
		return Result{State: StateChecking, Kind: r.kind}, nil
	}
	return Result{State: StatePending, Kind: r.kind, Missing: missing}, nil
}

// startCheck makes sure a check of the row is running in this process and
// returns it, or returns nil when the row is not this process's to check:
// another process has it, or it is no longer waiting to be checked.
func (s *Service) startCheck(ctx context.Context, rowID int64) *run {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if job, ok := s.runs[rowID]; ok {
		return job
	}
	now := s.o.Now()
	// Claim it: only one process can move it to "checking". A check whose
	// server stopped long ago may be taken over.
	tag, err := s.pool.Exec(ctx,
		`update keel.files set status = 'checking', check_started_at = $2
		 where id = $1 and (status = 'pending' or (status = 'checking' and check_started_at < $3))`,
		rowID, now, now.Add(-staleCheck))
	if err != nil || tag.RowsAffected() == 0 {
		if err != nil {
			s.log.Error("storage: a check could not be started", "error", err.Error())
		}
		return nil
	}
	job := &run{done: make(chan struct{})}
	s.runs[rowID] = job
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		// The check outlives the request that asked for it.
		checkCtx, cancel := context.WithTimeout(s.base, staleCheck)
		defer cancel()
		s.check(checkCtx, job, rowID)
		s.runMu.Lock()
		delete(s.runs, rowID)
		s.runMu.Unlock()
		close(job.done)
	}()
	return job
}

// check runs the checks on a claimed row and records the outcome.
func (s *Service) check(ctx context.Context, job *run, rowID int64) {
	r, err := scanRow(s.pool.QueryRow(ctx, `select `+rowColumns+` from keel.files where id = $1`, rowID))
	if err != nil || r.status != statusChecking {
		return
	}
	release := func() {
		// Handing the row back must work even when the check was cut short
		// by a shutdown, so it gets a short time of its own.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := s.pool.Exec(ctx,
			`update keel.files set status = 'pending', check_started_at = null where id = $1 and status = 'checking'`, r.id); err != nil {
			s.log.Error("storage: an upload could not be handed back", "error", err.Error())
		}
	}
	k, ok := s.Kind(r.kind)
	if !ok {
		s.log.Error("storage: an upload's kind is no longer registered", "kind", r.kind)
		release()
		return
	}
	err = s.checkRow(ctx, job, r, k)
	var refused *Refusal
	switch {
	case err == nil:
	case errors.As(err, &refused):
		s.refuse(ctx, r, refused.Code)
	case errors.Is(err, errMissing):
		release()
	default:
		// The storage service or the database had a problem. Nothing is
		// decided; the upload can be completed again.
		s.log.Error("storage: checking an upload failed", "kind", r.kind, "error", err.Error())
		release()
	}
}

// set runs an update on a row that is still being checked. It reports false
// when the row is no longer in that state, which happens when its owner's
// account was deleted meanwhile.
func (s *Service) set(ctx context.Context, r *row, assignments string, args ...any) (bool, error) {
	tag, err := s.pool.Exec(ctx, `update keel.files set `+assignments+` where id = $1 and status = 'checking'`, append([]any{r.id}, args...)...)
	return err == nil && tag.RowsAffected() == 1, err
}

// errTakenAway means the row stopped being ours to check.
var errTakenAway = errors.New("storage: the upload was removed while it was being checked")

// checkRow does the work of a check. Every step can be repeated: if the
// server stops halfway, the next check carries on from what is recorded.
// It returns a *Refusal when the upload must be turned down.
func (s *Service) checkRow(ctx context.Context, job *run, r *row, k Kind) error {
	// 1. Join the parts, if that has not been done yet.
	if r.uploadID != nil {
		parts, err := s.d.ListParts(ctx, Private, r.key, *r.uploadID)
		switch {
		case errors.Is(err, ErrNoUpload):
			// Either an earlier check joined it and stopped before saying
			// so, or the storage service dropped it.
			if _, herr := s.d.Head(ctx, Private, r.key); errors.Is(herr, ErrNotFound) {
				return &Refusal{Code: RefusedLost}
			} else if herr != nil {
				return herr
			}
		case err != nil:
			return err
		default:
			// Only what the storage service itself reports is believed:
			// every part present, each exactly the agreed size.
			_, count := partPlan(r.size, r.partSize)
			have := make(map[int]bool, len(parts))
			for _, p := range parts {
				if p.Number < 1 || p.Number > count || p.Size != partLen(r.size, r.partSize, p.Number) {
					return &Refusal{Code: RefusedSize}
				}
				have[p.Number] = true
			}
			for n := 1; n <= count; n++ {
				if !have[n] {
					job.missing = append(job.missing, n)
				}
			}
			if len(job.missing) > 0 {
				return errMissing
			}
			sort.Slice(parts, func(i, j int) bool { return parts[i].Number < parts[j].Number })
			// Joining with exactly this list fails if a part was replaced
			// since, so what is joined is what was just measured.
			if err := s.d.CompleteUpload(ctx, Private, r.key, *r.uploadID, parts); err != nil {
				return err
			}
		}
		if ok, err := s.set(ctx, r, `upload_id = null`); err != nil {
			return err
		} else if !ok {
			return s.takenAway(ctx, r)
		}
		r.uploadID = nil
	}

	// 2. Check the object, make the variants, and put it where it belongs.
	// If an earlier check already dropped or published the original, this
	// has all been done.
	if r.originalKept && !r.published {
		obj, err := s.d.Head(ctx, Private, r.key)
		if errors.Is(err, ErrNotFound) {
			return &Refusal{Code: RefusedLost}
		}
		if err != nil {
			return err
		}
		if obj.Size != r.size {
			return &Refusal{Code: RefusedSize}
		}
		head, err := s.read(ctx, r.key, 0, min(r.size, HeadSize))
		if err != nil {
			return err
		}
		// The same question as when the upload started, asked of what is
		// really stored.
		if detect(head, r.size) != r.contentType {
			return &Refusal{Code: RefusedType}
		}
		made := false
		if len(k.Variants) > 0 && isPicture(r.contentType) {
			err := s.makeVariants(ctx, r, k)
			var cannot *Refusal
			switch {
			case err == nil:
				made = true
			case errors.As(err, &cannot) && !k.DropOriginal:
				// The picture has too many pixels to resize, or cannot be
				// read. This kind keeps the uploaded file, so the visitor's
				// file is kept as it is, without the resized copies. A kind
				// that keeps only the copies has nothing to keep, and
				// refuses it.
				s.log.Info("storage: a picture was stored without its resized copies", "kind", r.kind, "owner", r.owner, "reason", cannot.Code)
			default:
				return err
			}
		}
		switch {
		case k.DropOriginal && made:
			// Say so first: if the server stops between the two steps, the
			// next check deletes the original again instead of looking for
			// it.
			if ok, err := s.set(ctx, r, `original_kept = false`); err != nil {
				return err
			} else if !ok {
				return s.takenAway(ctx, r)
			}
			r.originalKept = false
		case k.Public:
			if err := s.d.Copy(ctx, Private, r.key, Public, r.key); err != nil {
				return err
			}
			if ok, err := s.set(ctx, r, `published = true`); err != nil {
				return err
			} else if !ok {
				return s.takenAway(ctx, r)
			}
			r.published = true
		}
	}
	if !r.originalKept || r.published {
		// The private original is no longer wanted.
		if err := s.d.Delete(ctx, Private, r.key); err != nil {
			return err
		}
	}

	// 3. Tell the site, then mark the file ready.
	f, err := s.fileOf(ctx, r)
	if err != nil {
		return err
	}
	if k.OnComplete != nil {
		if err := k.OnComplete(ctx, f); err != nil {
			s.log.Warn("storage: the site turned a finished upload down", "kind", r.kind, "owner", r.owner, "error", err.Error())
			return &Refusal{Code: RefusedSite}
		}
	}
	ok, err := s.set(ctx, r, `status = 'ready', completed_at = $2, expires_at = null, check_started_at = null`, s.o.Now())
	if err != nil {
		return err
	}
	if !ok {
		return s.takenAway(ctx, r)
	}
	return nil
}

// takenAway cleans up after a row that was marked for deletion while it was
// being checked: whatever the check stored since is removed with it.
func (s *Service) takenAway(ctx context.Context, r *row) error {
	if err := s.purgeID(ctx, r.id); err != nil && !errors.Is(err, ErrNotFound) {
		s.log.Warn("storage: an upload removed during its check could not be cleaned up yet", "error", err.Error())
	}
	return errTakenAway
}

// read returns part of the private object.
func (s *Service) read(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	rc, err := s.d.Read(ctx, Private, key, offset, length)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, length))
}

// makeVariants resizes a picture and stores the results.
func (s *Service) makeVariants(ctx context.Context, r *row, k Kind) error {
	if r.size > maxPictureBytes {
		return &Refusal{Code: RefusedPixels}
	}
	// One picture at a time: decoding can take hundreds of megabytes.
	select {
	case s.pictures <- struct{}{}:
		defer func() { <-s.pictures }()
	case <-ctx.Done():
		return ctx.Err()
	}
	data, err := s.read(ctx, r.key, 0, r.size)
	if err != nil {
		return err
	}
	out, w, h, err := renderVariants(data, k.Variants, k.MaxPixels)
	switch {
	case errors.Is(err, errTooManyPixels):
		return &Refusal{Code: RefusedPixels}
	case errors.Is(err, errNotAPicture):
		return &Refusal{Code: RefusedPicture}
	case err != nil:
		return err
	}
	bucket := Private
	if k.Public {
		bucket = Public
	}
	base := strings.TrimSuffix(r.key, Extension(r.contentType))
	for _, v := range out {
		key := base + "-" + v.Name + Extension(v.ContentType)
		if err := s.d.Put(ctx, bucket, key, v.ContentType, v.Data); err != nil {
			return err
		}
		if _, err := s.pool.Exec(ctx,
			`insert into keel.file_variants (file_id, name, object_key, public, content_type, width, height, size)
			 values ($1, $2, $3, $4, $5, $6, $7, $8)
			 on conflict (file_id, name) do update set object_key = excluded.object_key, public = excluded.public,
				content_type = excluded.content_type, width = excluded.width, height = excluded.height, size = excluded.size`,
			r.id, v.Name, key, bucket == Public, v.ContentType, v.Width, v.Height, len(v.Data)); err != nil {
			return err
		}
	}
	ok, err := s.set(ctx, r, `width = $2, height = $3`, w, h)
	if err != nil {
		return err
	}
	if !ok {
		return s.takenAway(ctx, r)
	}
	w32, h32 := int32(w), int32(h)
	r.width, r.height = &w32, &h32
	return nil
}

// refuse removes everything stored for an upload and records why it was
// turned down. The row is kept for a while so the browser can be told.
func (s *Service) refuse(ctx context.Context, r *row, code string) {
	s.log.Warn("storage: upload refused", "owner", r.owner, "kind", r.kind, "reason", code)
	if err := s.removeObjects(ctx, r); err != nil {
		// The cleanup pass will try again; the row is marked either way.
		s.log.Warn("storage: a refused upload's objects could not be removed yet", "error", err.Error())
		if _, err := s.pool.Exec(ctx, `update keel.files set status = 'deleting' where id = $1`, r.id); err != nil {
			s.log.Error("storage: a refused upload could not be marked", "error", err.Error())
		}
		return
	}
	if _, err := s.pool.Exec(ctx,
		`update keel.files set status = 'refused', refusal = $2, upload_id = null, check_started_at = null, expires_at = $3
		 where id = $1 and status in ('checking', 'pending')`, r.id, code, s.o.Now().Add(refusedKeep)); err != nil {
		s.log.Error("storage: a refusal could not be recorded", "error", err.Error())
	}
}

// removeObjects deletes everything an upload or file has in storage. Each
// step is safe to repeat.
func (s *Service) removeObjects(ctx context.Context, r *row) error {
	if r.uploadID != nil {
		if err := s.d.AbortUpload(ctx, Private, r.key, *r.uploadID); err != nil {
			return err
		}
	}
	if err := s.d.Delete(ctx, Private, r.key); err != nil {
		return err
	}
	if s.d.HasPublic() {
		if err := s.d.Delete(ctx, Public, r.key); err != nil {
			return err
		}
	}
	rows, err := s.pool.Query(ctx, `select object_key, public from keel.file_variants where file_id = $1`, r.id)
	if err != nil {
		return err
	}
	type variant struct {
		key    string
		public bool
	}
	variants, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (variant, error) {
		var v variant
		err := row.Scan(&v.key, &v.public)
		return v, err
	})
	if err != nil {
		return err
	}
	for _, v := range variants {
		bucket := Private
		if v.public {
			bucket = Public
		}
		if err := s.d.Delete(ctx, bucket, v.key); err != nil {
			return err
		}
	}
	_, err = s.pool.Exec(ctx, `delete from keel.file_variants where file_id = $1`, r.id)
	return err
}

// purgeID removes a row that is marked for deletion, and everything it has
// in storage. If storage cannot be reached the row stays marked and the
// cleanup pass tries again.
func (s *Service) purgeID(ctx context.Context, rowID int64) error {
	r, err := scanRow(s.pool.QueryRow(ctx, `select `+rowColumns+` from keel.files where id = $1 and status = 'deleting'`, rowID))
	if err != nil {
		return err
	}
	if err := s.removeObjects(ctx, r); err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `delete from keel.files where id = $1 and status = 'deleting'`, rowID)
	return err
}
