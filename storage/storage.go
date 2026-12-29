// Package storage takes files from a site's visitors and keeps them in
// Cloudflare R2, or in a folder on a developer's machine.
//
// A file goes from the browser straight to the storage service, in parts,
// through short-lived signed links; its bytes never pass through the Go
// server. Nothing the browser says about a file is trusted: the server picks
// the object's key, works out the type from the file's own first bytes, asks
// the storage service which parts arrived, and checks the finished object
// again before recording it as ready.
//
// A site declares each kind of upload it accepts with Register, mounts the
// endpoints of package storageweb, and gets links to stored files from URL.
package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/db"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the migration source for the tables this package owns. List
// it among the sources a site passes to db.Migrate.
var Migrations = db.Source{Name: "keel/storage", FS: mustSub(migrationFiles, "migrations")}

// mustSub returns a subtree of an embedded file system.
func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// Options are the settings of a Service. The zero value is the default.
type Options struct {
	// PartSize is the size of each part of an upload. Default 8 MiB. R2
	// accepts nothing smaller than 5 MiB for a part other than the last.
	PartSize int64
	// LinkTTL is how long a signed link lasts. Default 15 minutes.
	LinkTTL time.Duration
	// Keep is how long an unfinished upload can be resumed before it is
	// removed. Default 24 hours.
	Keep time.Duration
	// CompleteWait is how long Complete waits for the checks before
	// answering "still checking". Default 10 seconds; keep it well under
	// the server's write timeout.
	CompleteWait time.Duration
	// MaxUnfinished is how many unfinished uploads one owner may have.
	// Starting another discards the oldest. Default 20.
	MaxUnfinished int
	// HTTPClient sends the parts of a large file the server attaches itself
	// (see Attach). Nil means a client with a ten-minute limit per request.
	HTTPClient *http.Client
	// Now replaces the clock in tests.
	Now func() time.Time
}

// staleCheck is how long a check may run before another process may assume
// its server stopped and take it over.
const staleCheck = 10 * time.Minute

// refusedKeep is how long a refused upload's row is kept so the browser can
// read why.
const refusedKeep = time.Hour

// maxPublicBytes is the largest file a public kind may accept.
const maxPublicBytes = 5 << 30

// maxPictureBytes is the largest picture file that is read into memory to be
// resized.
const maxPictureBytes = 64 << 20

// Kind is one kind of upload a site accepts, for example "avatar" or
// "video". Everything about it is decided here, in the site's code; the
// browser only names the kind.
type Kind struct {
	// Name identifies the kind. Lower-case letters, digits, "-" and "_".
	// It becomes the first part of every object key.
	Name string
	// MaxSize is the largest file accepted, in bytes. Required.
	MaxSize int64
	// Types lists the content types accepted, from those Detect can
	// recognise: Images, Video, PDF or a list of your own. Required.
	Types []string
	// Public publishes the file, once it has passed every check, to the
	// public bucket, where anyone with the address can read it. Leave it
	// false unless the file is meant for everyone, like a profile picture.
	Public bool
	// Variants are resized copies made of pictures. They only apply to
	// uploads that are pictures.
	Variants []Variant
	// DropOriginal keeps only the variants and deletes the uploaded
	// picture. The variants are encoded afresh, so this also guarantees
	// that no metadata from the visitor's file (such as GPS position) is
	// kept. It needs Variants, and a kind that only accepts pictures.
	DropOriginal bool
	// MaxPixels is the largest picture that is decoded, in pixels. Zero
	// means DefaultMaxPixels. Set it lower for avatars: decoding takes
	// memory in proportion to it.
	MaxPixels int
	// Allow, if set, is asked before an upload starts and may refuse it,
	// for example when the owner is over a quota. Return a *Refusal to
	// choose the reason shown; any other error is logged and shown as "not
	// allowed".
	Allow func(ctx context.Context, owner int64) error
	// OnComplete, if set, runs when a file has passed every check, just
	// before it is marked ready: the place to attach it to something, such
	// as setting it as a profile picture. If it returns an error the file
	// is removed. It can run more than once for the same file if the
	// server stops at the wrong moment, so it must be safe to repeat.
	OnComplete func(ctx context.Context, f *File) error
}

// Refusal is an upload turned down for a reason the visitor can be told.
type Refusal struct {
	// Code is one of the Refused constants.
	Code string
}

// Error implements error.
func (r *Refusal) Error() string { return "storage: upload refused: " + r.Code }

// The reasons an upload is refused.
const (
	// RefusedKind: the site accepts no such kind of upload.
	RefusedKind = "kind"
	// RefusedEmpty: the file is empty.
	RefusedEmpty = "empty"
	// RefusedTooLarge: the file is larger than the kind allows.
	RefusedTooLarge = "too_large"
	// RefusedType: the file's real type is not one the kind accepts, or
	// what was uploaded is not what was announced.
	RefusedType = "type"
	// RefusedNotAllowed: the site's own rule (Kind.Allow) said no.
	RefusedNotAllowed = "not_allowed"
	// RefusedGone: the owner's account has been deleted.
	RefusedGone = "gone"
	// RefusedNumbers: part numbers that do not belong to the upload.
	RefusedNumbers = "numbers"
	// RefusedSize: what arrived is not the announced size.
	RefusedSize = "size"
	// RefusedLost: the storage service no longer has the upload.
	RefusedLost = "lost"
	// RefusedPixels: the picture is larger than the kind allows.
	RefusedPixels = "pixels"
	// RefusedPicture: the file could not be read as a picture.
	RefusedPicture = "picture"
	// RefusedSite: the site's OnComplete turned the file down.
	RefusedSite = "site"
)

// Service runs uploads and keeps the record of stored files.
type Service struct {
	pool *pgxpool.Pool
	d    Driver
	log  *slog.Logger
	o    Options

	mu    sync.RWMutex
	kinds map[string]Kind

	// pictures lets one picture be resized at a time, because decoding one
	// can take hundreds of megabytes.
	pictures chan struct{}
	// bg counts background checks, so tests and shutdown can wait for them.
	bg sync.WaitGroup
	// runs holds the checks running in this process, by row id.
	runMu sync.Mutex
	runs  map[int64]*run
	// base is the context background checks run under; stop ends it.
	base context.Context
	stop context.CancelFunc
}

// run is a check in progress.
type run struct {
	done    chan struct{}
	missing []int
}

// New returns a Service. pool must have had Migrations applied.
func New(pool *pgxpool.Pool, d Driver, log *slog.Logger, o Options) *Service {
	if o.PartSize <= 0 {
		o.PartSize = 8 << 20
	}
	if o.LinkTTL <= 0 {
		o.LinkTTL = 15 * time.Minute
	}
	if o.Keep <= 0 {
		o.Keep = 24 * time.Hour
	}
	if o.CompleteWait <= 0 {
		o.CompleteWait = 10 * time.Second
	}
	if o.MaxUnfinished <= 0 {
		o.MaxUnfinished = 20
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	base, stop := context.WithCancel(context.Background())
	return &Service{pool: pool, d: d, log: log, o: o, kinds: map[string]Kind{}, pictures: make(chan struct{}, 1), runs: map[int64]*run{},
		base: base, stop: stop}
}

var (
	kindName    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	variantName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	publicID    = regexp.MustCompile(`^[a-z2-7]{26}$`)
	resumeValue = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// isPicture reports whether Keel can decode and resize the type.
func isPicture(contentType string) bool { return slices.Contains(Images, contentType) }

// Register adds a kind of upload. It panics on a kind that cannot work,
// because that is a mistake in the site's code and should stop it starting.
func (s *Service) Register(k Kind) {
	problem := ""
	switch {
	case !kindName.MatchString(k.Name):
		problem = "the name must be lower-case letters, digits, - or _"
	case k.MaxSize <= 0:
		problem = "MaxSize is required"
	case len(k.Types) == 0:
		problem = "Types is required"
	case k.Public && !s.d.HasPublic():
		problem = "it is public but no public bucket is configured"
	case k.DropOriginal && len(k.Variants) == 0:
		problem = "DropOriginal needs Variants"
	case k.Public && k.MaxSize > maxPublicBytes:
		problem = "a public kind cannot accept files over 5 GiB: publishing is one copy request, and the storage service limits one request to that"
	}
	pictures := 0
	for _, t := range k.Types {
		if Extension(t) == "" {
			problem = "the type " + strconv.Quote(t) + " is not one Keel can recognise from a file's bytes"
		}
		if isPicture(t) {
			pictures++
		}
	}
	if len(k.Variants) > 0 && pictures == 0 {
		problem = "it has Variants but accepts no picture type"
	}
	if k.DropOriginal && pictures != len(k.Types) {
		problem = "DropOriginal needs a kind that only accepts pictures"
	}
	seen := map[string]bool{}
	for _, v := range k.Variants {
		if !variantName.MatchString(v.Name) || seen[v.Name] || v.Width < 1 || v.Height < 1 || v.Width > 4096 || v.Height > 4096 {
			problem = "the variant " + strconv.Quote(v.Name) + " needs a unique simple name and a box from 1 to 4096 pixels"
		}
		seen[v.Name] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.kinds[k.Name]; dup && problem == "" {
		problem = "it is registered twice"
	}
	if problem != "" {
		panic(fmt.Sprintf("storage: kind %q: %s", k.Name, problem))
	}
	if k.MaxPixels <= 0 {
		k.MaxPixels = DefaultMaxPixels
	}
	s.kinds[k.Name] = k
}

// Kind returns a registered kind.
func (s *Service) Kind(name string) (Kind, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.kinds[name]
	return k, ok
}

// Policy lists the origins a page's Content Security Policy must allow.
func (s *Service) Policy() Policy { return s.d.Policy() }

// DiskHandler returns the handler that stands in for the storage service
// when the driver is the disk driver, to be served at DiskPath, and nil
// otherwise.
func (s *Service) DiskHandler() http.Handler {
	if d, ok := s.d.(*Disk); ok {
		return d.Handler()
	}
	return nil
}

// Wait blocks until the checks running in the background have finished.
// At shutdown, after the server has stopped taking requests, give them a
// moment with Wait and then call Stop.
func (s *Service) Wait() { s.bg.Wait() }

// Stop ends the checks running in the background, so that shutting down
// never waits on the storage service. A check that is cut short decides
// nothing: its upload goes back to waiting and can be completed again. The
// service must not be used to complete uploads after Stop.
func (s *Service) Stop() { s.stop() }

// randomID returns 26 random characters: 128 bits in lower-case base32.
func randomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
}

// cleanName turns the name a browser gave a file into text that is safe to
// show and to offer as a download's name. It is never used as a path.
func cleanName(name string) string {
	name = strings.ToValidUTF8(name, "")
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.Trim(strings.TrimSpace(name), ".")
	if utf8.RuneCountInString(name) > 200 {
		name = strings.TrimSpace(string([]rune(name)[:200]))
	}
	if name == "" {
		return "file"
	}
	return name
}

// partPlan returns the part size and the number of parts for a file. Parts
// are the configured size unless the file would need more than a thousand
// of them.
func partPlan(size, partSize int64) (int64, int) {
	for (size+partSize-1)/partSize > 1000 {
		partSize *= 2
	}
	return partSize, int((size + partSize - 1) / partSize)
}

// partLen returns the exact size part number n must have.
func partLen(size, partSize int64, n int) int64 {
	if rest := size - int64(n-1)*partSize; rest < partSize {
		return rest
	}
	return partSize
}

// resumeKey is what identifies "the same file again" for one owner and
// kind: the browser's hash of the file's ends, with the name and size. A
// browser that sends no usable hash gets a random key, which never matches.
func resumeKey(browser, name string, size int64) string {
	if !resumeValue.MatchString(browser) {
		return randomID() + randomID()
	}
	sum := sha256.Sum256([]byte(browser + "\x00" + name + "\x00" + strconv.FormatInt(size, 10)))
	return hex.EncodeToString(sum[:])
}

// row is one line of keel.files.
type row struct {
	id           int64
	publicID     string
	owner        int64
	kind         string
	status       string
	key          string
	name         string
	contentType  string
	size         int64
	partSize     int64
	uploadID     *string
	published    bool
	originalKept bool
	width        *int32
	height       *int32
	refusal      *string
	checkStarted *time.Time
	expires      *time.Time
	created      time.Time
}

const rowColumns = `id, public_id, owner_id, kind, status, object_key, name, content_type, size, part_size,
	upload_id, published, original_kept, width, height, refusal, check_started_at, expires_at, created_at`

func scanRow(r pgx.Row) (*row, error) {
	var x row
	err := r.Scan(&x.id, &x.publicID, &x.owner, &x.kind, &x.status, &x.key, &x.name, &x.contentType, &x.size, &x.partSize,
		&x.uploadID, &x.published, &x.originalKept, &x.width, &x.height, &x.refusal, &x.checkStarted, &x.expires, &x.created)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &x, nil
}

// load returns the owner's upload or file with this public id. Anything
// that is not the owner's, is being deleted or has passed its time is
// ErrNotFound, so nobody can tell that another account's file exists.
func (s *Service) load(ctx context.Context, owner int64, id string) (*row, error) {
	if !publicID.MatchString(id) {
		return nil, ErrNotFound
	}
	r, err := scanRow(s.pool.QueryRow(ctx,
		`select `+rowColumns+` from keel.files where public_id = $1 and owner_id = $2 and status <> 'deleting'`, id, owner))
	if err != nil {
		return nil, err
	}
	if (r.status == statusPending || r.status == statusRefused) && r.expires != nil && s.o.Now().After(*r.expires) {
		return nil, ErrNotFound
	}
	return r, nil
}

// The values of keel.files.status.
const (
	statusPending  = "pending"
	statusChecking = "checking"
	statusReady    = "ready"
	statusRefused  = "refused"
	statusDeleting = "deleting"
)
