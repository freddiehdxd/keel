# Keel Phase 1 Foundation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A hello-world site rendered with templ, styled by Tailwind and driven by htmx, built and run on Windows and Linux by a Go task runner, with no Node.

**Architecture:** One Go module (`github.com/freddiehdxd/keel`) with independent packages `config`, `db`, `web`, `devmode`, `ui`, `keeltest` and `devkit`. A nested module in `example/` is the dev site and calls `devkit` from its `cmd/dev`. `devkit` is standard library only; it shells out to `go`, the templ generator and the Tailwind standalone binary.

**Tech Stack:** Go 1.27.5, chi v5.5.0, templ v0.3.1118, pgx v5.11.0, Tailwind CLI v4.3.5 (standalone), htmx v4.0.2 (vendored), Postgres 17.

**Spec:** `docs/superpowers/specs/2026-12-28-phase-1-foundation-design.md`

## Global Constraints

- Direct dependencies in phase 1: `github.com/go-chi/chi/v5`, `github.com/a-h/templ`, `github.com/jackc/pgx/v5` only. Nothing else without the owner's yes.
- `devkit` and `config` import the standard library only (and `devkit` may import `config`).
- No Node, npm, bash scripts or Makefile. Every task is `go run ./cmd/dev <cmd>`.
- No inline `<script>` or `<style>`, no inline event handlers, no `style=` attributes in any page.
- The server binds `127.0.0.1` only; only the port is configurable.
- Dev-only code sits behind the build tag `keeldev` and also requires `KEEL_ENV=development`.
- Unset `KEEL_ENV` means `production`.
- All SQL is parameterized. Keel tables live in schema `keel`.
- Error messages and logs never contain setting values.
- Every exported identifier has a doc comment.
- `.gitattributes`: `* text=auto eol=lf`; vendored and binary files `-text`.
- `go.mod`: `go 1.27.0`, `toolchain go1.27.5`.
- Commits end with `Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>`. No push until the owner approves the phase.

## Review Focus

1. Migration files checked out with CRLF on Windows and LF on Linux must produce the same checksum. Test in Task 4.
2. A Keel path or site path containing spaces or `@` must work in `@source` and in every subprocess call. Test in Task 1.
3. A truncated or tampered Tailwind binary in the cache must never be executed; it is deleted and downloaded again. Test in Task 1.
4. `.env` values containing `=`, `#`, quotes or spaces (a database password, for example) must parse to the exact value. Test in Task 3.
5. A migration that fails halfway must leave no trace: nothing recorded, nothing half-applied, and the next run retries it. Test in Task 4.

---

## File map

```
go.mod  go.work  .gitattributes  .gitignore
cmd/dev/main.go                      Keel's own runner: devkit.LibraryMain()
config/loader.go  secret.go  dotenv.go  (+ _test.go each)
db/db.go  migrate.go  migrations_test.go
keeltest/db.go
web/server.go  logging.go  recover.go  requestid.go  health.go  htmx.go  assets.go (+ tests)
devmode/devmode.go  on.go (keeldev)  off.go (!keeldev)  reload.go (keeldev)
ui/assets.go  vendor.go  base.templ  base_templ.go  css/keel.css
ui/assets/vendor/htmx.min.js  ui/assets/dev/reload.js
devkit/main.go  tailwind.go  modules.go  templ.go  css.go  watch.go  run.go  build.go  env.go  doctor.go (+ tests)
internal/deps/deps_test.go           approved-dependency test
example/go.mod  .env.example  compose.yaml  .gitignore
example/cmd/server/main.go  seed_dev.go (keeldev)  seed_off.go (!keeldev)
example/cmd/dev/main.go
example/internal/site/routes.go  home.templ  handlers.go  handlers_test.go
example/migrations/embed.go  0001_greetings.sql
example/assets/embed.go  css/site.css  css/theme.css  dist/.gitkeep  static/
.github/workflows/ci.yml
DEPENDENCIES.md  SECURITY.md  CHANGELOG.md  README.md
```

---

### Task 1: Repo skeleton, Tailwind download, and the class pickup proof

This task carries the design's main risk, so it goes first.

**Files:** `go.mod`, `go.work`, `.gitattributes`, `.gitignore`, `example/go.mod`, `devkit/tailwind.go`, `devkit/modules.go`, `devkit/css.go`, `ui/css/keel.css`, tests beside each.

**Interfaces (produces):**

```go
package devkit
const TailwindVersion = "4.3.5"
// tailwindAsset returns the release file name for a platform, e.g.
// "tailwindcss-windows-x64.exe". musl is true on Alpine-style Linux.
func tailwindAsset(goos, goarch string, musl bool) (string, error)
// EnsureTailwind returns the path of a checksum-verified Tailwind binary in
// <UserCacheDir>/keel/tailwind/v4.3.5/, downloading it if needed.
func EnsureTailwind(ctx context.Context) (string, error)
// verifyFile reports whether the file's SHA-256 equals wantHex.
func verifyFile(path, wantHex string) (bool, error)
// ModuleDir returns the directory Go uses for modulePath when building in dir.
func ModuleDir(ctx context.Context, dir, modulePath string) (string, error)
// ModuleVersion returns the version of modulePath in dir's build list.
func ModuleVersion(ctx context.Context, dir, modulePath string) (string, error)
// WriteKeelCSS writes <siteDir>/.keel/keel.css: Keel's token CSS followed by
// an @source line for <keelDir>/ui, absolute, forward slashes.
func WriteKeelCSS(siteDir, keelDir string) error
// BuildCSS runs Tailwind: input -> output, minified when minify is true.
func BuildCSS(ctx context.Context, siteDir, input, output string, minify bool) error
const KeelModule = "github.com/freddiehdxd/keel"
```

SHA-256 values for v4.3.5 (from the release's `sha256sums.txt`):

```
tailwindcss-linux-arm64       ffcd0d21dbd7c605dc12743ff0c0b47debc963c86b399674084c1c8f2c96ecad
tailwindcss-linux-arm64-musl  564dad3028c029b0c69042c66a7a79873ed7289b73fcb7b37973fbf79cb9a32f
tailwindcss-linux-x64         e47695cee3f0d90623a91f3939b08bdee610eb5ad99340adff9d4145b284d6cc
tailwindcss-linux-x64-musl    bb050edd13f15006d872a9bb1772b908618a8df6806d30bf095cba26a09e640b
tailwindcss-macos-arm64       f3f4f5d1727e2b693b8f1c9a1492b5dd87008c86ea286bee1589cb458e6235fc
tailwindcss-macos-x64         a63702686a3ed048b3135d84a73be49ea9d47f880c9b20e54b3ef60934ad8cdf
tailwindcss-windows-x64.exe   2803583268c53f4713e89943e211081fddb186c0a4a7d07b5c342c6ae853ec95
```

Download URL: `https://github.com/tailwindlabs/tailwindcss/releases/download/v4.3.5/<asset>`. Download to a temp file in the same directory, verify, then rename. HTTPS only, redirects allowed only to `github.com` and `*.githubusercontent.com`.

- [ ] Write skeleton files; `example/go.mod` is module `github.com/freddiehdxd/keel-starter` with `replace github.com/freddiehdxd/keel => ../`.
- [ ] Tests first (`devkit/tailwind_test.go`, `modules_test.go`, `css_test.go`):
  - `TestTailwindAsset`: windows/amd64 → `tailwindcss-windows-x64.exe`; linux/amd64 → `tailwindcss-linux-x64`; linux/arm64 musl → `tailwindcss-linux-arm64-musl`; plan9/amd64 → error.
  - `TestEveryAssetHasChecksum`: each supported platform's asset has a 64-hex entry.
  - `TestVerifyFileRejectsTamperedBinary`: a file with wrong contents → false; `EnsureTailwind` with a pre-seeded bad cache file deletes it (use an injectable downloader that serves known bytes and a matching test checksum).
  - `TestModuleDirWorkspace`: in `example/` → repo root. `TestModuleDirReplace`: same with `GOWORK=off`.
  - `TestWriteKeelCSSForwardSlashes`: output contains no backslash and contains `@source "` + slash path + `/ui"`.
  - `TestTailwindFindsClassesInModuleCacheShapedPath` (needs network once; skipped with `-short`): temp dir `…/dir with space/github.com/freddiehdxd/keel@v0.1.0/ui/probe.templ` containing class `p-[13.37px]`, files made read-only; `WriteKeelCSS` + `BuildCSS` into a temp site → output CSS contains `13.37px`.
- [ ] Implement. If Tailwind rejects the absolute path, switch `WriteKeelCSS` to mirror `<keelDir>/ui/**/*.templ` into `.keel/src/` and emit a relative `@source`; record which path was taken in the design doc.
- [ ] `go test ./devkit/...` passes. Commit.

### Task 2: templ generation with a single source of truth for the version

**Files:** `devkit/templ.go`, `devkit/templ_test.go`.

**Interfaces (produces):**

```go
const TemplModule = "github.com/a-h/templ"
// Generate runs the templ generator at the runtime version from dir's build list.
func Generate(ctx context.Context, dir string) error
// CheckTemplVersions fails if any *_templ.go under root was generated by a
// templ version other than want. It reads the "// templ: version:" header.
func CheckTemplVersions(root, want string) error
```

- [ ] Tests: `TestCheckTemplVersionsMismatch` (file stamped `v0.0.1`, want `v0.3.1118` → error naming the file and both versions); `TestCheckTemplVersionsMatch`; `TestCheckTemplVersionsMissingHeader` → error.
- [ ] Implement; `Generate` runs `go run github.com/a-h/templ/cmd/templ@<ModuleVersion> generate` in dir. Confirm the header format against a real generated file and adjust the parser to it.
- [ ] Commit.

### Task 3: config

**Files:** `config/loader.go`, `config/secret.go`, `config/dotenv.go`, tests.

**Interfaces (produces):**

```go
package config
type Env string
const ( Development Env = "development"; Test Env = "test"; Production Env = "production" )
type Secret string
func (s Secret) Reveal() string        // the real value
func (s Secret) String() string        // "[redacted]"; also GoString, LogValue, MarshalText, MarshalJSON
type Loader struct{ /* unexported */ }
func NewLoader() *Loader                                   // process environment
func NewLoaderFrom(lookup func(string) (string, bool)) *Loader
type Option func(*spec)
func Default(v string) Option          // use v when unset or empty
func Optional() Option                 // unset is fine, zero value
func (l *Loader) String(key string, opts ...Option) string
func (l *Loader) Secret(key string, opts ...Option) Secret
func (l *Loader) Int(key string, opts ...Option) int
func (l *Loader) Bool(key string, opts ...Option) bool
func (l *Loader) Duration(key string, opts ...Option) time.Duration
func (l *Loader) Env() Env             // KEEL_ENV; unset => Production; other => recorded error
func (l *Loader) Err() error           // all problems, one per line, keys only
func ParseDotEnv(r io.Reader) (map[string]string, error)
```

- [ ] Tests: required-missing collects every key in one error; error text never contains a value; `Env()` unset → `Production`, `"staging"` → error; `Secret` formats as `[redacted]` under `%v`, `%s`, `%+v`, `%#v`, `slog` and `json.Marshal`; `ParseDotEnv` table: `A=1`, `B="x y"`, `C='p#q'`, `D=a=b`, `E=pa#ss` (kept whole: `#` starts a comment only after whitespace), `export F=1`, blank lines, `# comment`, CRLF line ends, unterminated quote → error with line number.
- [ ] Implement. Commit.

### Task 4: db and keeltest

**Files:** `db/db.go`, `db/migrate.go`, `db/migrate_test.go`, `keeltest/db.go`.

**Interfaces (produces):**

```go
package db
type Config struct { URL config.Secret; MaxConns int }
func LoadConfig(l *config.Loader) Config     // DATABASE_URL (required), DATABASE_MAX_CONNS (default 10)
func Open(ctx context.Context, cfg Config) (*pgxpool.Pool, error)   // pings, 5s timeout
type Source struct { Name string; FS fs.FS } // FS root holds NNNN_name.sql files
type Migration struct { Source string; Version int; Name string }
func Migrate(ctx context.Context, pool *pgxpool.Pool, sources ...Source) ([]Migration, error) // returns what it applied
func Pending(ctx context.Context, pool *pgxpool.Pool, sources ...Source) ([]Migration, error)
var ErrChanged = errors.New(...)      // an applied file's contents changed
var ErrOutOfOrder = errors.New(...)   // a new file is numbered below the highest applied in its source

package keeltest
// NewDB creates database keel_test_<random>, applies sources, and drops it at
// cleanup. Skips when KEEL_TEST_DATABASE_URL is unset, or fails when
// KEEL_TEST_REQUIRE=1.
func NewDB(t testing.TB, sources ...db.Source) *pgxpool.Pool
```

Tracking table: `keel.migrations(source text, version int, name text, checksum text, applied_at timestamptz default now(), primary key (source, version))`. Checksum is SHA-256 of the file with `\r\n` normalized to `\n`. One session-level advisory lock around the whole run. One transaction per file, unless its first line is `-- keel:no-transaction`. Sources are identified by `Name`; numbering is per source.

- [ ] Tests (real Postgres via `keeltest`): applies in order and records rows; second run applies nothing; two sources may both have `0001`; edited applied file → `ErrChanged`; CRLF and LF copies of one file give equal checksums; a file whose second statement fails leaves no row and no table from its first statement, and a fixed file then applies; lower-numbered new file → `ErrOutOfOrder`; bad file name and duplicate version → error; two concurrent `Migrate` calls apply each file once; `keeltest` refuses a database name without the `keel_test_` prefix.
- [ ] Implement. Commit.

### Task 5: web server, middleware, health, htmx helpers, assets

**Files:** `web/*.go` and tests.

**Interfaces (produces):**

```go
package web
type Config struct { Port int; ShutdownTimeout time.Duration }
func LoadConfig(l *config.Loader) Config     // PORT (default 8080), SHUTDOWN_TIMEOUT (default 15s)
func NewLogger(env config.Env, w io.Writer) *slog.Logger   // text in development, JSON otherwise
func Run(ctx context.Context, cfg Config, h http.Handler, log *slog.Logger) error
func RequestID(next http.Handler) http.Handler
func RequestIDFrom(ctx context.Context) string
func LogRequests(log *slog.Logger) func(http.Handler) http.Handler
func Recover(log *slog.Logger, page http.Handler) func(http.Handler) http.Handler // page renders the 500 body; nil => plain text
type Health struct{ /* unexported */ }
func NewHealth() *Health
func (h *Health) Add(name string, check func(context.Context) error)
func (h *Health) Live(w http.ResponseWriter, r *http.Request)    // 200 "ok"
func (h *Health) Ready(w http.ResponseWriter, r *http.Request)   // 200, or 503 naming failed checks (no error detail)
type Assets struct{ /* unexported */ }
func NewAssets(layers ...fs.FS) (*Assets, error)       // hashes once at startup; later layers override earlier
func NewLiveAssets(layers ...fs.FS) (*Assets, error)   // re-reads on every call; development only
func (a *Assets) Path(name string) string              // "css/site.css" -> "/static/css/site.<12 hex>.css"
func (a *Assets) Handler() http.Handler                // mount at /static/
```

`Run` listens on `net.JoinHostPort("127.0.0.1", port)`; server timeouts: ReadHeader 5s, Read 30s, Write 60s, Idle 120s, MaxHeaderBytes 64 KiB. It returns on context cancel, interrupt or SIGTERM after draining within `ShutdownTimeout`. Incoming `X-Request-ID` is ignored in phase 1; IDs are 16 random bytes, hex. Hashed assets get `Cache-Control: public, max-age=31536000, immutable`; a URL whose hash does not match the current file is 404. Unknown names make `Path` return the plain path and log once (development) rather than panic. htmx helper names follow the htmx 4 reference: read the vendored version's request and response header list before naming them.

- [ ] Tests: `Run` serves on loopback and the listener address is `127.0.0.1`; an in-flight slow request completes during shutdown; a port already in use returns an error promptly; panic → 500, stack logged, later requests still served; panic after headers were written does not write a second header; request log line has method, path, status, duration and request id; `Ready` → 503 with the failing check's name and without its error text; assets: hashed path round-trips with the immutable header, wrong hash → 404, `..` traversal → 404, later layer overrides earlier, live mode picks up a changed file.
- [ ] Implement. Commit.

### Task 6: devmode and the ui slice

**Files:** `devmode/*`, `ui/*`.

**Interfaces (produces):**

```go
package devmode
const Compiled bool                        // true only with -tags keeldev
func Check(env config.Env) error           // error when Compiled && env != Development
func Enabled(env config.Env) bool          // Compiled && env == Development
func Mount(r chi.Router, env config.Env, reloadFile string) // GET /dev/reload (SSE) when Enabled; otherwise mounts nothing

package ui
var Assets fs.FS                           // vendor/htmx.min.js, and dev/reload.js under keeldev
const HTMXVersion = "4.0.2"
const HTMXSHA256 = "<hex of ui/assets/vendor/htmx.min.js>"
const HTMXSource = "https://github.com/bigskysoftware/htmx/releases/download/v4.0.2/htmx.min.js"
type Page struct { Title, Lang, Description string; Assets *web.Assets; Dev bool }
templ Base(p Page)                         // html shell; children are the body
```

The SSE stream sends the process start ID on connect, then a `reload` event whenever the contents of `reloadFile` change (polled). `reload.js` is an external file: it reloads the page on a `reload` event or when the start ID differs after a reconnect.

- [ ] Download `htmx.min.js` from `HTMXSource`, record its SHA-256, mark it `-text` in `.gitattributes`.
- [ ] Tests: `TestVendoredHTMXChecksum`; `TestBaseRendersHashedAssets` (output links `/static/css/site.<hash>.css` and the htmx file, has no inline script or style); `devmode` without the tag: `Compiled` is false and `Mount` adds no routes; with `-tags keeldev`: `Check(Production)` errors and `/dev/reload` exists only for `Development`.
- [ ] Implement, generate, commit.

### Task 7: the example site and the runner's commands

**Files:** `devkit/main.go`, `env.go`, `watch.go`, `run.go`, `build.go`, `doctor.go`, `cmd/dev/main.go`, everything under `example/`.

**Interfaces (produces):**

```go
package devkit
type Site struct {
    Name      string // binary name
    ServerPkg string // default "./cmd/server"
    CSSInput  string // default "assets/css/site.css"
    CSSOutput string // default "assets/dist/site.css"
}
func Main(site Site)        // run | build | test | migrate | seed | generate | doctor
func LibraryMain()          // generate | test, for the Keel repo itself
```

- `run`: doctor checks → generate → CSS → `go build -tags keeldev` to a fresh file under `.keel/bin/` → start with `.env` values and `KEEL_ENV=development` → poll every 400 ms (debounce 150 ms) over `.go`, `.templ`, `.css`, `.sql`, `.js`, `.env`, skipping `.git`, `.keel`, `bin`, `assets/dist`, `*_templ.go`. `.templ` change → generate; `.go`/`.sql`/`.env` → rebuild and restart; CSS inputs or any `.templ` → rebuild CSS and bump `.keel/reload`. When Keel's directory is outside the module cache, its tree is watched too. A failed build keeps the old server running and prints the error.
- `build [--os X] [--arch Y]`: generate, `CheckTemplVersions` for the site and for Keel's directory, minified CSS, `go build -trimpath -ldflags "-s -w"` with `CGO_ENABLED=0` and no tags, output `bin/<name>[-<os>-<arch>][.exe]`.
- `test`: load `.env`, set `KEEL_TEST_REQUIRE=1`, `go vet ./...`, `go test ./...`, then the same with `-tags keeldev`.
- `migrate` / `seed`: `go run -tags keeldev <ServerPkg> migrate|seed` with `.env` loaded.
- `doctor`: Go version ≥ go.mod's, `.env` present (created from `.env.example` if not), Postgres reachable and database exists (checked by running `<ServerPkg> check`), each failure printed with its fix.
- Server (`example/cmd/server`): `serve` (default; refuses to start if migrations are pending, naming them), `migrate`, `check`, and `seed` only under `keeldev`.
- Routes: `/` (home), `/fragments/greeting` (htmx fragment, a random row from `greetings`), `/healthz`, `/readyz`, `/static/*`.
- `.env.example`: `KEEL_ENV`, `PORT`, `DATABASE_URL`, `DATABASE_MAX_CONNS`, `SHUTDOWN_TIMEOUT`, `KEEL_TEST_DATABASE_URL`, each with a comment.
- `compose.yaml`: `postgres:17` on host port 54329, `redis:8` on 63799, both bound to 127.0.0.1.

- [ ] Tests: `example/internal/site/handlers_test.go` with `keeltest` (home is 200 and contains the hashed CSS link; fragment returns a seeded greeting; fragment HTML is escaped when a greeting contains `<script>`); `devkit` watcher unit test (a changed `.templ` is classified as generate+css, a `.go` as restart, ignored dirs are skipped); `TestProductionBuildHasNoDevRoutes` (build `example` without tags, start it, `/dev/reload` → 404; also `go version -m` output has no `keeldev`).
- [ ] Implement, then drive it for real on Windows: `dev run`, load the page in a browser, click the htmx button, edit a `.templ`, a `.go` and a `.css` file and watch each reload; `dev build`; run the binary from another directory; `dev build --os linux`.
- [ ] Commit.

### Task 8: guard rails, CI, Linux run, docs

**Files:** `internal/deps/deps_test.go`, `.github/workflows/ci.yml`, `DEPENDENCIES.md`, `SECURITY.md`, `CHANGELOG.md`, `README.md`.

- [ ] `TestOnlyApprovedDirectDependencies`: parse `go.mod` and `example/go.mod`; every non-`// indirect` requirement must be in the approved list (the nine from the brief plus Keel itself for the example).
- [ ] `TestDevkitAndConfigAreStdlibOnly`: `go list -deps` for `./devkit` and `./config` contains no module outside the standard library and Keel.
- [ ] CI: matrix `ubuntu-latest`, `windows-latest`; `actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1` (v7.0.1), `actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5` (v7.1.0); Postgres 17 available to tests; steps: `go run ./cmd/dev test`, example `dev test`, `dev build`, stale-generated-code check (`dev generate` then `git diff --exit-code`), `govulncheck`. `permissions: contents: read`.
- [ ] Linux run locally: a `golang:1.27` container with the repo mounted, against the Compose Postgres: `go run ./cmd/dev test` in root and in `example/`, then `dev build`.
- [ ] `go vet ./...` and `govulncheck ./...` clean in both modules.
- [ ] Docs: `DEPENDENCIES.md` (each direct dependency, why, cost to remove; plus tools: Tailwind binary, templ generator, htmx file, with versions and checksums), `SECURITY.md` (each protection present in phase 1 and its file), `CHANGELOG.md` (Unreleased), `README.md` (prerequisites, `GOPRIVATE`, first run on Windows).
- [ ] Walk the design's "Done means" list item by item with evidence. Commit. Stop for the owner's review.
- [ ] After the owner approves and the first push: in a scratch folder outside the repo, with `GOPRIVATE=github.com/freddiehdxd/*`, create a site that fetches Keel from GitHub, run `dev build`, and confirm a Keel-only class is in the CSS (the true module-cache check). Confirm CI is green on both platforms.
