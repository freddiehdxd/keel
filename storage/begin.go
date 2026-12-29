package storage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// BeginInput is what a browser sends to start an upload. None of it is
// trusted: it is checked here, and what matters is checked again against
// what actually arrives.
type BeginInput struct {
	// Kind names a registered kind.
	Kind string
	// Name is the file's name. It is cleaned and kept only as text.
	Name string
	// Size is the file's length in bytes.
	Size int64
	// Head is the file's first bytes, HeadSize of them or the whole file if
	// it is shorter. The file's type is worked out from it.
	Head []byte
	// Resume identifies the file so an interrupted upload can be found
	// again: the SHA-256, in hex, of its first and last 64 KiB. Optional.
	Resume string
}

// Upload tells the browser how to send a file.
type Upload struct {
	// ID is the upload's public id. It becomes the file's id.
	ID string
	// PartSize is the size of every part except the last.
	PartSize int64
	// Parts is how many parts there are.
	Parts int
	// Done lists the parts the storage service already has, when an
	// earlier upload of the same file is being resumed.
	Done []int
}

// errRace means another request started the same upload at the same moment.
var errRace = errors.New("storage: the same upload was started twice at once")

// ownerLock is the first key of the advisory lock that makes starting an
// upload and deleting its owner take turns.
const ownerLock = 727120294

// lockOwner takes the owner's lock until the transaction ends.
func lockOwner(ctx context.Context, tx pgx.Tx, owner int64) error {
	_, err := tx.Exec(ctx, `select pg_advisory_xact_lock($1::int, $2::int)`, ownerLock, int32(owner^(owner>>32)))
	return err
}

// Begin starts an upload for owner, or resumes the unfinished upload of the
// same file. It returns a *Refusal when the upload is not acceptable: an
// unknown kind, an empty or oversized file, a type the kind does not accept,
// the site's own rule, or a deleted account.
//
// The type is worked out from in.Head, so a file of the wrong type is turned
// down before any of it is uploaded.
func (s *Service) Begin(ctx context.Context, owner int64, in BeginInput) (*Upload, error) {
	k, ok := s.Kind(in.Kind)
	if !ok {
		return nil, &Refusal{Code: RefusedKind}
	}
	if in.Size <= 0 {
		return nil, &Refusal{Code: RefusedEmpty}
	}
	if in.Size > k.MaxSize {
		return nil, &Refusal{Code: RefusedTooLarge}
	}
	head := in.Head
	if len(head) > HeadSize {
		head = head[:HeadSize]
	}
	if int64(len(head)) < min(in.Size, HeadSize) {
		return nil, &Refusal{Code: RefusedType}
	}
	contentType := detect(head, in.Size)
	if contentType == "" || !slices.Contains(k.Types, contentType) {
		return nil, &Refusal{Code: RefusedType}
	}
	if k.Allow != nil {
		if err := k.Allow(ctx, owner); err != nil {
			var r *Refusal
			if errors.As(err, &r) {
				return nil, r
			}
			s.log.Info("storage: the site's rule refused an upload", "owner", owner, "kind", k.Name, "reason", err.Error())
			return nil, &Refusal{Code: RefusedNotAllowed}
		}
	}
	// The name ends in an extension that matches the real type, so that a
	// download can never be saved as something the file is not.
	name := fitName(cleanName(in.Name), contentType)
	resume := resumeKey(in.Resume, name, in.Size)

	for attempt := 0; attempt < 3; attempt++ {
		up, err := s.resume(ctx, owner, k.Name, resume)
		if err != nil || up != nil {
			return up, err
		}
		up, err = s.start(ctx, owner, k, name, contentType, in.Size, resume)
		if errors.Is(err, errRace) {
			continue
		}
		return up, err
	}
	return nil, errors.New("storage: the upload could not be started")
}

// resume returns the owner's unfinished upload of this file, with the parts
// already stored, or nil when there is none.
func (s *Service) resume(ctx context.Context, owner int64, kind, resume string) (*Upload, error) {
	r, err := scanRow(s.pool.QueryRow(ctx,
		`select `+rowColumns+` from keel.files where owner_id = $1 and kind = $2 and resume_hash = $3 and status = 'pending'`,
		owner, kind, resume))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	discard := func() error {
		_, err := s.pool.Exec(ctx, `update keel.files set status = 'deleting' where id = $1 and status = 'pending'`, r.id)
		return err
	}
	if r.expires != nil && s.o.Now().After(*r.expires) {
		return nil, discard()
	}
	_, count := partPlan(r.size, r.partSize)
	up := &Upload{ID: r.publicID, PartSize: r.partSize, Parts: count}
	if r.uploadID == nil {
		// Every part arrived and was joined, but a check was interrupted:
		// there is nothing left to send, only to complete.
		for n := 1; n <= count; n++ {
			up.Done = append(up.Done, n)
		}
		return up, nil
	}
	parts, err := s.d.ListParts(ctx, Private, r.key, *r.uploadID)
	if errors.Is(err, ErrNoUpload) {
		// The storage service dropped it, as its lifecycle rule may.
		return nil, discard()
	}
	if err != nil {
		return nil, err
	}
	for _, p := range parts {
		if p.Number >= 1 && p.Number <= count && p.Size == partLen(r.size, r.partSize, p.Number) {
			up.Done = append(up.Done, p.Number)
		}
	}
	return up, nil
}

// start records a new upload and starts it at the storage service.
func (s *Service) start(ctx context.Context, owner int64, k Kind, name, contentType string, size int64, resume string) (*Upload, error) {
	now := s.o.Now()
	partSize, count := partPlan(size, s.o.PartSize)
	key := k.Name + "/" + now.UTC().Format("2006/01") + "/" + randomID() + Extension(contentType)
	id := randomID()

	uploadID, err := s.d.CreateUpload(ctx, Private, key, contentType)
	if err != nil {
		return nil, err
	}
	var discarded []int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		discarded = discarded[:0]
		if err := lockOwner(ctx, tx, owner); err != nil {
			return err
		}
		var gone bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from keel.file_owners_gone where owner_id = $1)`, owner).Scan(&gone); err != nil {
			return err
		}
		if gone {
			return &Refusal{Code: RefusedGone}
		}
		// Keep the owner under the cap by discarding the oldest.
		rows, err := tx.Query(ctx,
			`select id from keel.files where owner_id = $1 and status = 'pending' order by created_at desc, id desc offset $2`,
			owner, s.o.MaxUnfinished-1)
		if err != nil {
			return err
		}
		discarded, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		if len(discarded) > 0 {
			if _, err := tx.Exec(ctx, `update keel.files set status = 'deleting' where id = any($1)`, discarded); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx,
			`insert into keel.files (public_id, owner_id, kind, status, object_key, name, content_type, size, part_size,
				upload_id, resume_hash, created_at, expires_at)
			 values ($1, $2, $3, 'pending', $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			id, owner, k.Name, key, name, contentType, size, partSize, uploadID, resume, now, now.Add(s.o.Keep))
		return err
	})
	if err != nil {
		// Nothing was recorded, so the upload just started must not be
		// left at the storage service.
		abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if aerr := s.d.AbortUpload(abortCtx, Private, key, uploadID); aerr != nil {
			s.log.Warn("storage: an upload that was not recorded could not be aborted", "key", key, "error", aerr.Error())
		}
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" && strings.Contains(pg.ConstraintName, "resume") {
			return nil, errRace
		}
		return nil, err
	}
	for _, old := range discarded {
		if err := s.purgeID(ctx, old); err != nil {
			s.log.Warn("storage: a discarded upload could not be removed yet", "error", err.Error())
		}
	}
	return &Upload{ID: id, PartSize: partSize, Parts: count}, nil
}

// PartLinks returns signed links for the numbered parts of the owner's
// unfinished upload, at most sixteen at a time. Each link accepts one PUT of
// exactly that part's size for a short while, and stops working when the
// upload is finished or cancelled.
func (s *Service) PartLinks(ctx context.Context, owner int64, id string, numbers []int) (map[int]string, error) {
	r, err := s.load(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if r.status != statusPending || r.uploadID == nil {
		return nil, ErrNotFound
	}
	_, count := partPlan(r.size, r.partSize)
	if len(numbers) < 1 || len(numbers) > 16 {
		return nil, &Refusal{Code: RefusedNumbers}
	}
	links := make(map[int]string, len(numbers))
	for _, n := range numbers {
		if n < 1 || n > count {
			return nil, &Refusal{Code: RefusedNumbers}
		}
		link, err := s.d.SignPart(Private, r.key, *r.uploadID, n, partLen(r.size, r.partSize, n), s.o.LinkTTL)
		if err != nil {
			return nil, err
		}
		links[n] = link
	}
	return links, nil
}

// Cancel discards the owner's unfinished or refused upload and whatever of
// it was stored. A finished file is removed with Delete instead.
func (s *Service) Cancel(ctx context.Context, owner int64, id string) error {
	if !publicID.MatchString(id) {
		return ErrNotFound
	}
	var rowID int64
	err := s.pool.QueryRow(ctx,
		`update keel.files set status = 'deleting'
		 where public_id = $1 and owner_id = $2 and status in ('pending', 'refused') returning id`, id, owner).Scan(&rowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return s.purgeID(ctx, rowID)
}
