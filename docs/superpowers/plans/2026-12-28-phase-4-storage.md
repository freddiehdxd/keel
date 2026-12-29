# Phase 4: storage and the upload dropzone — implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Browser-to-R2 uploads in parts with server-side checks, signed downloads, image resizing, a dev-only disk driver and the `<keel-upload>` dropzone.

**Architecture:** `storage` holds a `Service` over Postgres and a `Driver` (Keel's own S3 client for R2, or a disk driver). `storageweb` holds the JSON endpoints, the templ dropzone and its script. A stand-in S3 server (`storage/s3fake`) lets tests and the browser test run without R2.

**Tech stack:** Go 1.27 standard library (crypto/hmac, encoding/xml, net/http, image/*), `golang.org/x/image` (draw, webp), pgx, templ, one hand-written JS file.

**Spec:** `docs/superpowers/specs/2026-12-28-phase-4-storage-design.md` (approved with 1A and 2A).

## Global Constraints

- No new module except `golang.org/x/image`. `internal/deps` tests must pass; `DEPENDENCIES.md` updated in the task that adds it.
- Every exported name documented. `gofmt`, `go vet` (both build modes), `govulncheck` clean.
- Tests run through `go run ./cmd/dev test` (both build modes) against a real Postgres; never mock the database.
- No inline script/style, no HTML from strings in JS, script in strict mode.
- SQL only with parameters. Tables in schema `keel`, names written in full.
- Secrets (`R2_SECRET_ACCESS_KEY`) are `config.Secret`, never logged or put in errors.
- Part size 8 MiB (grown only to keep parts ≤ 1,000); link lifetime 15 min; unfinished uploads kept 24 h; cap of 20 unfinished uploads per owner; 60 begins an hour; JSON bodies ≤ 64 KiB; default 24 megapixels; head sample 4 KiB; resume hash over first and last 64 KiB.
- Disk driver only when `devmode.Enabled(env)`.
- Always pipe test output through `cut -c1-300`.

## Review Focus

1. A part link used after completion, after cancel, for another part number, or with a body of another size: must be refused (fake S3 and disk driver both enforce; tests in Task 1 and 2).
2. A second `complete` while the first is checking, and a check interrupted after R2 finished the upload: must end with one ready file (Task 4).
3. A file whose bytes are not what its name suggests (PNG named `.jpg`, HTML named `.png`, old QuickTime): the real type decides (Task 3 and 4).
4. Another account's upload id or file id used on any endpoint: 404, never 403 with detail (Task 4 and 6).
5. A picture that is small on disk but huge in pixels, and a truncated picture: refused without large allocations (Task 3).

---

### Task 1: signer, stand-in S3 server, R2 driver, settings

**Files:** Create `storage/internal/sigv4/sigv4.go`, `sigv4_test.go`; `storage/s3fake/s3fake.go`; `storage/driver.go`; `storage/r2.go`; `storage/config.go`; `storage/drivertest_test.go`; `storage/r2_test.go`.

**Interfaces (produces):**

```go
// package sigv4
type Credentials struct{ AccessKeyID, SecretAccessKey, Region, Service string }
func Presign(c Credentials, method string, u *url.URL, signed http.Header, now time.Time, ttl time.Duration) string // returns the full URL
func SignRequest(c Credentials, r *http.Request, payloadSHA256 string, now time.Time)                               // adds Authorization, x-amz-date, x-amz-content-sha256
func Verify(c Credentials, r *http.Request, now time.Time) error                                                    // presigned or header-signed; checks expiry and signed headers

// package storage
type Bucket int // Private, Public
type Part struct{ Number int; Size int64; ETag string }
type Object struct{ Size int64; ContentType string }
type GetOptions struct{ Download string; ContentType string } // Download is a file name; "" shows inline
type Policy struct{ Connect, Image, Media []string }
var ErrNotFound, ErrNoUpload error
type Driver interface {
    CreateUpload(ctx, b Bucket, key, contentType string) (uploadID string, err error)
    SignPart(b Bucket, key, uploadID string, number int, size int64, ttl time.Duration) (string, error)
    ListParts(ctx, b Bucket, key, uploadID string) ([]Part, error)
    CompleteUpload(ctx, b Bucket, key, uploadID string, parts []Part) error
    AbortUpload(ctx, b Bucket, key, uploadID string) error
    Head(ctx, b Bucket, key string) (Object, error)
    Read(ctx, b Bucket, key string, offset, length int64) (io.ReadCloser, error) // length < 0: to the end
    Put(ctx, b Bucket, key, contentType string, data []byte) error
    Copy(ctx, from Bucket, fromKey string, to Bucket, toKey string) error
    Delete(ctx, b Bucket, key string) error
    SignGet(b Bucket, key string, o GetOptions, ttl time.Duration) (string, error)
    PublicURL(key string) string
    Policy() Policy
    HasPublic() bool
}
type R2Config struct{ Endpoint, AccessKeyID string; SecretAccessKey config.Secret; Bucket, PublicBucket, PublicURL string }
func NewR2(c R2Config) (*R2, error)
type Config struct{ Driver string; R2 R2Config; Dir string }
func LoadConfig(l *config.Loader, allowDisk bool) Config
func Open(c Config) (Driver, error) // "disk" arrives in Task 2

// package s3fake
type Server struct{ URL string; ... }
func New(c sigv4.Credentials, buckets ...string) *Server // httptest TLS server; Close()
func (s *Server) AllowOrigin(origin string)  // CORS like an R2 rule: PUT, GET, HEAD; content-type
func (s *Server) Slow(d time.Duration)        // delay per part, for pause tests
func (s *Server) FailNextPart(n int)          // answer 500 to the next n part uploads
func (s *Server) Client() *http.Client
```

- [ ] Write `sigv4_test.go`: Amazon's documented presigned example (GET `https://examplebucket.s3.amazonaws.com/test.txt`, key `AKIAIOSFODNN7EXAMPLE`, 2013-05-24T00:00:00Z, 86400 s → `aeeed9bb…04d404`), the documented header-signed GET with `Range` (`f0e8bdb8…6bdb41`), plus vectors produced by aws-sdk-go-v2 in the scratch probe for a part PUT with `content-length` signed and a GET with `response-content-disposition`; `Verify` round trip; expired, altered path, altered signed header, wrong secret all fail. Run: FAIL (package missing).
- [ ] Implement `sigv4`. Run: PASS.
- [ ] Write `drivertest_test.go`: `testDriver(t, d Driver, do func(method, url string, body []byte) (status int))` covering: parts then list then complete then head/read/range; part link for size N refuses N+1 bytes; link dead after complete and after abort; expired link; list of unknown upload → `ErrNoUpload`; head of missing → `ErrNotFound`; delete twice; put; copy to public; signed GET inline and download (headers `Content-Disposition`, `Content-Type`). `r2_test.go` runs it against `s3fake`, and against a real bucket when `KEEL_TEST_R2_*` are set (`keeltest.Required("r2")`). Run: FAIL.
- [ ] Implement `s3fake` (path-style; verifies every request with `sigv4.Verify`; equal part sizes rule; ETag = MD5), `driver.go`, `r2.go` (three tries on network errors and 5xx for server calls; errors never contain the secret), `config.go`. Run: PASS.
- [ ] Commit.

### Task 2: disk driver

**Files:** Create `storage/disk.go`, `storage/disk_test.go`. Modify `storage/config.go` (`Open`).

**Interfaces (produces):** `func NewDisk(dir, basePath string) (*Disk, error)`; `func (d *Disk) Handler() http.Handler` serving `PUT basePath/part` and `GET basePath/object` with query `u,k,n,size,exp,sig` (HMAC-SHA256 with a key kept in `dir/.secret`); `(*Disk).Slow`, `FailNextPart` test hooks are not exported (same-package tests only).

- [ ] `disk_test.go`: run `testDriver` against `NewDisk` through an `httptest.Server`; object keys cannot escape the folder (`../`), responses carry `nosniff`, `Content-Security-Policy: sandbox`, and the body limit is the signed size. Run: FAIL.
- [ ] Implement. `LoadConfig` reports an error for `STORAGE_DRIVER=disk` unless `allowDisk`. Run: PASS. Commit.

### Task 3: type detection and image resizing

**Files:** Create `storage/sniff.go`, `sniff_test.go`, `storage/image.go`, `exif.go`, `image_test.go`. Modify `go.mod`, `DEPENDENCIES.md`.

**Interfaces (produces):**

```go
func Detect(head []byte) string            // "" when unknown
func Extension(contentType string) string  // ".jpg"; "" when unknown
var Images, Video, PDF []string
type Fit int // Contain, Cover
type Variant struct{ Name string; Width, Height int; Fit Fit }
func resize(data []byte, v []Variant, maxPixels int) (out []rendition, w, h int, err error) // rendition{Name, ContentType string; Data []byte; W, H int}
var errTooManyPixels, errNotAPicture error
```

- [ ] `sniff_test.go`: table of real headers (JPEG, PNG, GIF, WebP, PDF, MP4 `isom`/`mp42`, QuickTime `qt  `, old QuickTime starting with `moov`/`mdat`/`wide`/`free`, WebM, Matroska not WebM, HEIC, M4A, HTML, SVG, empty, short). Run FAIL; implement; PASS.
- [ ] `image_test.go` (pictures made in the test with the standard encoders): contain never upscales; cover crops to the exact box; each EXIF orientation 1–8 comes out upright (a JPEG with an APP1 block written by the test); transparent PNG stays PNG, opaque becomes JPEG; output has no EXIF; a 1×1-byte header claiming 30000×30000 → `errTooManyPixels` before decoding; truncated and non-picture data → `errNotAPicture`; WebP decodes (a tiny lossless WebP as bytes in the test). Run FAIL; implement (scale first, rotate the small result); PASS.
- [ ] `go get golang.org/x/image`, update `DEPENDENCIES.md`, run `internal/deps` tests. Commit.

### Task 4: tables and the service

**Files:** Create `storage/migrations/0001_storage.sql`, `storage/storage.go`, `storage/begin.go`, `storage/complete.go`, `storage/files.go`, `storage/sweep.go`, `storage/service_test.go`.

**Interfaces (produces):**

```go
var Migrations = db.Source{Name: "keel/storage", FS: …}
type Options struct{ PartSize int64; LinkTTL, Keep, CompleteWait time.Duration; MaxUnfinished int; Now func() time.Time }
func New(pool *pgxpool.Pool, d Driver, log *slog.Logger, o Options) *Service
type Kind struct{ Name string; MaxSize int64; Types []string; Public bool; Variants []Variant; DropOriginal bool; MaxPixels int; Allow func(ctx context.Context, owner int64) error; OnComplete func(ctx context.Context, f *File) error }
func (s *Service) Register(k Kind)            // panics on a bad kind
func (s *Service) Kind(name string) (Kind, bool)
type BeginInput struct{ Kind, Name string; Size int64; Head []byte; Resume string }
type Upload struct{ ID string; PartSize int64; Parts int; Done []int }
type State string // StatePending, StateChecking, StateReady, StateRefused
type Result struct{ State State; File *File; Reason string; Missing []int }
type File struct{ ID string; Owner int64; Kind, Name, ContentType string; Size int64; Width, Height int; Public bool; Variants []string; CreatedAt time.Time }
type Refusal struct{ Code string }            // Error(); codes: kind, name, empty, too_large, type, limit, pixels, picture, lost, site
var ErrNotFound                                // also for someone else's id
func (s *Service) Begin(ctx, owner int64, in BeginInput) (*Upload, error)
func (s *Service) PartLinks(ctx, owner int64, id string, numbers []int) (map[int]string, error) // at most 16 numbers
func (s *Service) Complete(ctx, owner int64, id string) (Result, error)
func (s *Service) Status(ctx, owner int64, id string) (Result, error)
func (s *Service) Cancel(ctx, owner int64, id string) error
func (s *Service) File(ctx, id string) (*File, error)
func (s *Service) FilesOf(ctx, owner int64, kind string, limit, offset int) ([]File, error)
type URLOptions struct{ Variant string; Download bool; TTL time.Duration }
func (s *Service) URL(f *File, o URLOptions) (string, error)
func (s *Service) Delete(ctx, id string) error
func (s *Service) DeleteOwner(ctx context.Context, tx pgx.Tx, owner int64) error // for auth.Service.OnDelete
func (s *Service) Sweep(ctx) error
func (s *Service) Run(ctx)                    // sweeps every 10 minutes until ctx ends
func (s *Service) Wait()                      // waits for background checks (tests, shutdown)
func (s *Service) Policy() Policy
func (s *Service) DiskHandler() http.Handler  // nil unless the driver is the disk driver
```

Tables: `keel.files` (public_id unique, owner_id, kind, status in pending/checking/ready/refused/deleting, object_key unique, name, content_type, size, part_size, upload_id, resume_hash, published, original_kept, width, height, refusal, check_started_at, created_at, expires_at, completed_at; unique `(owner_id, kind, resume_hash) where status = 'pending'`), `keel.file_variants`, `keel.file_owners_gone`.

- [ ] `service_test.go` against `keeltest.NewDB(t, Migrations)` and the disk driver (helper uploads parts over HTTP): whole flow small and three parts; key shape and extension from real type; name cleaning; refusals at begin (unknown kind, empty, too large, wrong type, `Allow` error); resume returns done parts and the same id; same file twice is one upload; cap discards the oldest; part links only for own numbers and ≤ 16; complete with a missing part lists it and stays resumable; wrong part size aborts; object swapped so the end check differs → refused and object gone; picture kind makes variants, `DropOriginal` removes the original, public kind copied only after the checks; two concurrent completes → one file; check interrupted after `CompleteUpload` (driver wrapper that fails once) then resumed by `Sweep`; `OnComplete` failure removes the file; other owner gets `ErrNotFound` everywhere; `URL` inline/download/variant/public; `Delete`; `DeleteOwner` then `Begin` refused; `Sweep` removes expired uploads. Run: FAIL.
- [ ] Implement. Run: PASS. Commit.

### Task 5: security policy options and the shared browser launcher

**Files:** Modify `web/security.go`, `web/security_test.go`; create `keeltest/browser.go`; modify `ui/kitchensink/on_test.go` to use it.

**Interfaces (produces):** `SecurityOptions.MediaSources []string`, `SecurityOptions.LocalPreviews bool` (policy always has `media-src 'self'`; previews add `blob:` to `img-src` and `media-src`). `keeltest.Browser(t) string` (skips, or fails when required) and `keeltest.StartBrowser(t, url string, extra ...string)` (throwaway profile, stopped at cleanup).

- [ ] Tests first for the policy strings (nonce and static policy); implement; move the launcher; run `web`, `ui/kitchensink` tests. Commit.

### Task 6: endpoints, dropzone, script, browser test

**Files:** Create `storageweb/storageweb.go`, `handlers.go`, `messages.go`, `dropzone.go`, `dropzone.templ`, `assets.go`, `assets/js/upload.js`, `storageweb_test.go`, `script_test.go`, `browser_test.go`, `testdata/selftest.js`. Modify `devkit/css.go` (`KeelSourceDirs`), `web`/`ui` only if needed.

**Interfaces (produces):**

```go
type Router interface{ Method(method, pattern string, h http.Handler) }
type Config struct{ Files *storage.Service; Limiter *ratelimit.Limiter; Log *slog.Logger; Owner func(*http.Request) (int64, bool); Path string; BeginsPerHour int }
func Mount(r Router, c Config)   // POST Path; POST Path/{id}/parts; POST Path/{id}/complete; GET Path/{id}; DELETE Path/{id}; disk routes when present
var Assets fs.FS                 // js/upload.js
type DropzoneProps struct{ Files *storage.Service; Kind string; Assets *web.Assets; Endpoint string; Multiple bool; MaxFiles int; Label, Hint, ID string }
func Dropzone(p DropzoneProps) templ.Component
```

JSON: begin body `{kind,name,size,head (base64),resume}` → `{id,partSize,parts,done}`; parts body `{numbers}` → `{links:{"1":"…"}}`; complete/status → `{state, file:{id,name,size,type}, reason, message, missing}`; errors `{error:{code,message}}` with 400/401/404/413/422/429.

- [ ] `storageweb_test.go` (stdlib mux, fixed `Owner`): each endpoint's happy path and errors, 401 without an owner, 404 for another owner's id, body cap, rate limit when a Limiter is given (needs Redis; skip rule as elsewhere), dropzone markup (real input, template row, noscript note, no inline code, accept list from the kind). `script_test.go`: the `ui` rules minus network; one `fetch(` site, one `XMLHttpRequest` site, no absolute URL literal. Run FAIL; implement; PASS.
- [ ] `browser_test.go`: site on HTTP with `SecureHeaders` built from the service's policy plus `LocalPreviews`; parts go to `s3fake` over HTTPS (browser started with `--ignore-certificate-errors`); `selftest.js` makes files in script and checks: small file, three-part file, progress moves, pause and resume (slow mode), cancel, retry after forced failures, refused type and size before sending, image preview shown, two files at once, `keel:uploaded` fired, resume after reload; results POSTed back; no CSP violation reported. Commit.

### Task 7: example site

**Files:** Modify `example/internal/site/site.go`, `handlers.go`, `home.templ`, tests, `example/cmd/server/main.go`, `e2e_test.go`, `.env.example`, `.gitignore`; create `storage/check.go` (`func Check(ctx, d Driver, origin string, w io.Writer) error`) with a test against `s3fake`.

- [ ] Kinds `avatar` (images, 5 MiB, variants 64 and 256 cover, drop original, 12 megapixels, replaces the previous one) and `file` (images, video, PDF, 2 GiB, variant `thumb` 160 cover). `/files` (members): two dropzones, list with thumbnails, download (`/files/{id}/download` → owner check → redirect to a signed link), delete with `ui.Confirm`, list refreshed on `keel:uploaded`. Policy wired from `Files.Policy()`. `auth.OnDelete(Files.DeleteOwner)`, `Files.Run` started and stopped with the server. `check-storage` command. Tests first, then code. Commit.

### Task 8: documents and CI

- [ ] README (R2 setup, CORS rule, lifecycle rule, dropzone, files page, `check-storage`, the R2 test settings), `SECURITY.md` rows, `CHANGELOG.md`, `DEPENDENCIES.md` check, `.github/workflows/ci.yml` only if a job needs a change. Commit.

### Task 9: full checks

- [ ] Windows: Keel and example `dev test -count=1` with `KEEL_TEST_REQUIRE=postgres,redis,browser`; `dev vuln`; `gofmt -l`; `go vet` both modes. Linux container: same without the browser. Run the example by hand: upload a picture and a multi-part file with the disk driver, look at the page at desktop and phone width.
