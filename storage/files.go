package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// File is a stored file that has passed every check.
type File struct {
	// ID is the file's public id: random, safe to put in a URL.
	ID string
	// Owner is the account the file belongs to.
	Owner int64
	// Kind is the kind of upload it came in as.
	Kind string
	// Name is the visitor's name for the file, cleaned. Show it as text;
	// never use it as a path.
	Name string
	// ContentType is the type worked out from the file's own bytes.
	ContentType string
	// Size is the uploaded file's length in bytes.
	Size int64
	// Width and Height are a picture's upright size in pixels, when
	// variants were made of it; zero otherwise.
	Width, Height int
	// Public reports whether the file, or its variants, are in the public
	// bucket.
	Public bool
	// OriginalKept is false when only the variants were kept.
	OriginalKept bool
	// Variants are the resized copies that exist.
	Variants []FileVariant
	// CreatedAt is when the upload started.
	CreatedAt time.Time

	key       string
	published bool
}

// FileVariant is a resized copy of a picture.
type FileVariant struct {
	// Name is the variant's name from the kind.
	Name string
	// ContentType is image/jpeg or image/png.
	ContentType string
	// Width and Height are its size in pixels.
	Width, Height int
	// Size is its length in bytes.
	Size int64

	key    string
	public bool
}

// URLOptions choose which link URL returns.
type URLOptions struct {
	// Variant names a resized copy. Empty means the uploaded file itself.
	Variant string
	// Download makes browsers save the file under its name instead of
	// showing it. It has no effect on public files.
	Download bool
	// TTL is how long a signed link lasts. Zero means the service's
	// LinkTTL; the most is 24 hours.
	TTL time.Duration
}

// fileOf builds the File for a row, with its variants.
func (s *Service) fileOf(ctx context.Context, r *row) (*File, error) {
	files, err := s.filesOf(ctx, []*row{r})
	if err != nil {
		return nil, err
	}
	return &files[0], nil
}

// filesOf builds the Files for rows, loading all their variants at once.
func (s *Service) filesOf(ctx context.Context, rows []*row) ([]File, error) {
	files := make([]File, len(rows))
	index := make(map[int64]int, len(rows))
	ids := make([]int64, len(rows))
	for i, r := range rows {
		f := File{ID: r.publicID, Owner: r.owner, Kind: r.kind, Name: r.name, ContentType: r.contentType, Size: r.size,
			Public: r.published, OriginalKept: r.originalKept, CreatedAt: r.created, key: r.key, published: r.published}
		if r.width != nil && r.height != nil {
			f.Width, f.Height = int(*r.width), int(*r.height)
		}
		files[i], index[r.id], ids[i] = f, i, r.id
	}
	if len(rows) == 0 {
		return files, nil
	}
	vr, err := s.pool.Query(ctx,
		`select file_id, name, object_key, public, content_type, width, height, size
		 from keel.file_variants where file_id = any($1) order by file_id, name`, ids)
	if err != nil {
		return nil, err
	}
	defer vr.Close()
	for vr.Next() {
		var (
			fileID int64
			v      FileVariant
		)
		if err := vr.Scan(&fileID, &v.Name, &v.key, &v.public, &v.ContentType, &v.Width, &v.Height, &v.Size); err != nil {
			return nil, err
		}
		f := &files[index[fileID]]
		f.Variants = append(f.Variants, v)
		f.Public = f.Public || v.public
	}
	return files, vr.Err()
}

// File returns a ready file by its public id, whoever owns it. The caller
// decides who may see it: compare File.Owner with the logged-in account
// before showing or linking to a private file.
func (s *Service) File(ctx context.Context, id string) (*File, error) {
	if !publicID.MatchString(id) {
		return nil, ErrNotFound
	}
	r, err := scanRow(s.pool.QueryRow(ctx, `select `+rowColumns+` from keel.files where public_id = $1 and status = 'ready'`, id))
	if err != nil {
		return nil, err
	}
	return s.fileOf(ctx, r)
}

// FilesOf lists an owner's ready files, newest first. kind narrows the list
// to one kind; "" means all.
func (s *Service) FilesOf(ctx context.Context, owner int64, kind string, limit, offset int) ([]File, error) {
	if limit < 1 || limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	q, err := s.pool.Query(ctx,
		`select `+rowColumns+` from keel.files
		 where owner_id = $1 and status = 'ready' and ($2 = '' or kind = $2)
		 order by created_at desc, id desc limit $3 offset $4`, owner, kind, limit, offset)
	if err != nil {
		return nil, err
	}
	rows, err := pgx.CollectRows(q, func(r pgx.CollectableRow) (*row, error) { return scanRow(r) })
	if err != nil {
		return nil, err
	}
	return s.filesOf(ctx, rows)
}

// URL returns a link to a file or to one of its variants. For a private
// file it is a signed link that works for a short while; for a public one
// it is the permanent address. It returns ErrNotFound for a variant that
// does not exist, or for the original when only the variants were kept.
//
// URL does not check who is asking. Call it only for a visitor who may see
// the file.
func (s *Service) URL(f *File, o URLOptions) (string, error) {
	key, public, contentType := f.key, f.published, f.ContentType
	if o.Variant != "" {
		found := false
		for _, v := range f.Variants {
			if v.Name == o.Variant {
				key, public, contentType, found = v.key, v.public, v.ContentType, true
			}
		}
		if !found {
			return "", ErrNotFound
		}
	} else if !f.OriginalKept {
		return "", ErrNotFound
	}
	if key == "" {
		return "", ErrNotFound
	}
	if public {
		return s.d.PublicURL(key), nil
	}
	ttl := o.TTL
	if ttl <= 0 {
		ttl = s.o.LinkTTL
	}
	if ttl > 24*time.Hour {
		ttl = 24 * time.Hour
	}
	// The stored type is stated again so that a browser gets the type Keel
	// worked out whatever the storage service has on record.
	opts := GetOptions{ContentType: contentType}
	if o.Download {
		opts.Download = f.Name
	}
	return s.d.SignGet(Private, key, opts, ttl)
}

// Delete removes a file, or an unfinished upload, by its public id, with
// everything it has in storage. The caller decides who may delete it. If
// storage cannot be reached the file is already gone as far as everyone can
// see, the error is returned, and the cleanup pass finishes the job.
func (s *Service) Delete(ctx context.Context, id string) error {
	if !publicID.MatchString(id) {
		return ErrNotFound
	}
	var rowID int64
	err := s.pool.QueryRow(ctx,
		`update keel.files set status = 'deleting'
		 where public_id = $1 and status in ('ready', 'refused', 'pending') returning id`, id).Scan(&rowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return s.purgeID(ctx, rowID)
}

// DeleteOwner marks everything an account has for deletion, inside the
// transaction that deletes the account, and records the account as gone so
// that no upload can be started for it afterwards. The objects themselves
// are removed by the cleanup pass, after the transaction has committed; if
// it rolls back, nothing has changed.
//
// It has the shape auth.Service.OnDelete takes:
//
//	accounts.OnDelete(files.DeleteOwner)
func (s *Service) DeleteOwner(ctx context.Context, tx pgx.Tx, owner int64) error {
	if err := lockOwner(ctx, tx, owner); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `insert into keel.file_owners_gone (owner_id) values ($1) on conflict do nothing`, owner); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `update keel.files set status = 'deleting' where owner_id = $1 and status <> 'deleting'`, owner)
	return err
}
