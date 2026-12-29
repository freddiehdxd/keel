# Keel phase 1: foundation

Date: 2026-12-28. Status: approved by the owner on 2026-12-28, with three notes
recorded below and marked "Owner's note".

## Intent

Keel is a private Go module (`github.com/freddiehdxd/keel`) that every one of the
owner's sites imports, so each site starts from the same secure foundation with a
small, auditable dependency tree and no Node or npm anywhere. Phase 1 proves the
build chain works: a page rendered with templ, styled by Tailwind, made
interactive by htmx, built and run on Windows and on Linux, with nothing from
npm.

Later phases (auth, ui, storage, jobs, payments, admin and the rest) are out of
scope here. Each gets its own design.

## Goals

1. One command, `go run ./cmd/dev run`, brings up a working site locally on
   Windows against natively installed Postgres, with live reload.
2. `go run ./cmd/dev build` produces a single binary with all assets embedded.
3. The same commands work on Linux.
4. A Tailwind class used only inside a Keel component ends up in the site's CSS,
   whether Keel is loaded from the module cache, a `replace` line, or a Go
   workspace.
5. `config`, `db` and `web` exist with tests and documented exported functions.
6. Every direct dependency is on the approved list and recorded in
   `DEPENDENCIES.md`.

## Non-goals for this phase

Auth, sessions, Redis, CSRF, the Content Security Policy and other security
headers, rate limiting, trusted client IP, the real design tokens, Nginx and
deployment. These arrive in phases 2 to 10.

Two security properties are in from the start because they are cheaper to build
in than to add: the server listens on loopback only, and dev-only code cannot
exist in a production build.

## Anti-goals

- A dependency outside the approved list (for example a file watcher, a `.env`
  loader, a migration library or a test assertion library).
- Any dev task that needs bash, Make, Node or npm.
- A dev route reachable in a production binary.
- Inline scripts or inline styles in pages. Phase 2 adds a strict Content
  Security Policy, so pages must not rely on them now.
- Site-specific code in Keel, or shared code in the example site.

## Constraints and versions

Checked on 2026-12-28:

| Tool | Version | Note |
|------|---------|------|
| Go | 1.27.5 | `go.mod` says `go 1.27.0` and `toolchain go1.27.5`. The installed Go 1.26.1 fetches the toolchain itself (`GOTOOLCHAIN=auto`). |
| templ | v0.3.1118 | Runtime is a dependency. The generator is run by version, see below. |
| Tailwind | v4.3.5 | Standalone CLI binary, checksum-verified. |
| htmx | v4.0.2 | Vendored as one file. Work from the htmx 4 docs: it differs from 2.x. |
| chi | v5.5.0 | Router. |
| pgx | v5.11.0 | Postgres driver and pool. |

Approved direct dependencies for the whole project, from the owner's brief: chi,
templ, pgx v5, go-redis, AWS SDK for Go v2 (S3 client only), stripe-go,
`golang.org/x/crypto`, `golang.org/x/oauth2`, `golang.org/x/image`. Anything
else needs the owner's yes first. Phase 1 uses only chi, templ and pgx.
`govulncheck` and the templ generator are run by version with `go run`, so they
are tools, not entries in `go.mod`.

Local services: Postgres 17.6 and Redis 8.6.0 are installed natively and are the
primary target. Docker Compose is optional. Phase 1 uses Postgres only.

The repo has `core.autocrlf=true` on Windows. A `.gitattributes` file sets
`* text=auto eol=lf` and marks vendored files `-text`, so recorded checksums stay
valid on every machine.

## Approaches

**Module shape.** Two ways were considered.

- One module with independent packages (chosen). Go only compiles the packages a
  site imports and only downloads the modules those packages need, so a site
  that uses `auth` and `ui` never downloads the AWS or Stripe SDKs. One version
  number and one changelog for the owner to manage.
- One module per package. Each package could be versioned separately, but a solo
  developer would be tagging and upgrading twenty modules. Rejected.

Packages stay independent by rule: a Keel package never reads another package's
config. Shared things (the database pool, later the Redis client and the mailer)
are passed in by the site.

**Tailwind class pickup.** The owner chose scanning Keel's source where Go has
it on disk (option A). Details are in the Tailwind section below. Prebuilt CSS,
a shipped class list and `go mod vendor` were the rejected alternatives.

**Where the dev runner lives.** The logic is a Keel package, `devkit`, so every
site gets the same tasks and the same pinned Tailwind version. A site's
`cmd/dev/main.go` is a few lines that call it. The alternative, copying the
runner into each site, would let sites drift apart.

## Repository layout

```
keel/                         module github.com/freddiehdxd/keel
  config/                     typed settings from the environment
  db/                         pgx pool and migration runner
  web/                        middleware, server lifecycle, health, htmx helpers, assets
  devkit/                     the library behind every site's cmd/dev (standard library only)
  keeltest/                   helpers for tests that need a real Postgres
  ui/                         phase 1: base page layout, token CSS, vendored htmx
  example/                    its own module: the dev site, becomes keel-starter in phase 10
    cmd/server/               entry point
    cmd/dev/                  calls devkit
    internal/                 site-specific code
    migrations/               site SQL migrations
    assets/                   site CSS and static files
    .env.example
  go.work                     uses . and ./example
  .github/workflows/ci.yml    tests on Linux and Windows, actions pinned by commit hash
  DEPENDENCIES.md  SECURITY.md  CHANGELOG.md  README.md
```

## The parts

### config

- Reads the process environment only. The server binary never reads a `.env`
  file. `devkit` reads `.env` and passes the values to the processes it starts.
  In production, systemd supplies the environment.
- An explicit loader, no reflection. Each package that needs settings exposes its
  own config struct and a function that fills it from a loader. Missing and
  invalid values are collected and reported together at startup, then the
  program exits.
- A `Secret` string type that prints as `[redacted]` in logs and formatted
  output.
- `KEEL_ENV` is `development`, `test` or `production`. Unset means `production`,
  the strict mode.

### db

- `Open` creates a pgx pool with sensible limits and pings at startup.
- Migrations are forward-only `.sql` files named `NNNN_name.sql`, embedded by
  the package that owns them. `Migrate` takes an ordered list of sources (Keel
  packages first, then the site) and applies each source's files in order.
- Applied migrations are recorded in `keel.migrations` with a checksum. An
  already-applied file whose contents changed is an error. A Postgres advisory
  lock stops two processes migrating at once. Each file runs in a transaction;
  a first-line `-- keel:no-transaction` comment opts out for statements that
  need it.
- Keel's own tables live in a Postgres schema named `keel` (`keel.users`,
  `keel.jobs` and so on in later phases). Site tables live in `public`. This
  avoids name clashes and is hard to change later, so it is called out here.
- There are no down migrations. Rolling back means restoring a backup or writing
  a new forward migration. Because of this, the deploy script (phase 10) must
  take a database backup before it runs migrations, and stop if the backup
  fails. (Owner's note.)
- Keel's migrations and each site's migrations are tracked separately. Every
  source has its own name and its own number sequence in the tracking table, so
  a Keel upgrade can never collide with a site's own migration numbers.
  (Owner's note.)

### keeltest

- Tests never touch the development database. `KEEL_TEST_DATABASE_URL` is a
  separate setting that points at the Postgres server with a role allowed to
  create databases.
- Each test package that needs Postgres gets a throwaway database named
  `keel_test_<random>`, migrated from scratch and dropped afterwards. A
  database per run is needed because Keel's tables use a fixed schema name.
- `keeltest` only ever creates and drops databases with the `keel_test_`
  prefix. If the role cannot create databases, the error names the fix.
- CI uses the same setting against a Postgres service on Linux and an installed
  Postgres on Windows.

### web

- `Run` starts an HTTP server with timeouts set, bound to `127.0.0.1` on the
  configured port. The address is not configurable, only the port. It shuts down
  gracefully on interrupt or terminate, draining open requests.
- Middleware: request ID, request logging with `slog` (JSON in production, text
  in development), and panic recovery that logs the stack and returns a 500
  page.
- `/healthz` reports the process is up. `/readyz` runs registered checks; in
  phase 1 that is a database ping.
- htmx helpers for reading and writing htmx request and response headers, named
  to match htmx 4.
- Static assets: built from one or more embedded file systems (Keel's and the
  site's). Each file is served at a URL containing a hash of its contents, with
  a one-year immutable cache header. Templates ask for a file by its plain name
  and get the hashed URL. In development, files are read from disk so a CSS
  change shows without recompiling.

### Dev-only code

Two independent locks:

1. Dev-only code is behind a Go build tag, `keeldev`. `dev run` passes the tag;
   `dev build` never does. A production binary does not contain the code.
2. A dev-tagged binary still refuses to start unless `KEEL_ENV=development`.

Phase 1's only dev-only code is the live-reload endpoint. A test builds without
the tag and asserts the dev routes are absent.

### devkit and cmd/dev

Subcommands: `run`, `build`, `test`, `migrate`, `seed`, `generate`, `doctor`.

- `run`: generates templ code, builds CSS, builds and starts the server with
  the dev tag, then watches the tree by polling file times. A change regenerates
  what is needed, restarts the server and reloads the browser through a
  server-sent events endpoint. On Windows the old process is stopped before its
  executable is replaced.
- `build`: generate, build minified CSS, then compile a single binary into
  `bin/`. `--os` and `--arch` cross-compile, so a Linux binary can be built on
  Windows.
- `test`: loads `.env`, then runs `go vet` and `go test`. Tests that need
  Postgres fail under `dev test` if it is unreachable. Under a bare `go test`
  without settings they skip with a visible message.
- `migrate` and `seed`: run the site's migrations and seed function. The server
  binary also has a `migrate` subcommand, so a deployment needs only the binary.
- `doctor`: checks the Go version, that Postgres is reachable, and that the
  database exists, and prints the exact fix for each problem. If `.env` is
  missing it is created from `.env.example`.
- Keel's own tree: the Keel repo root has its own small `cmd/dev` with
  `generate` and `test` only, for Keel's `.templ` files and tests. When a site
  loads Keel from a writable folder (a workspace or a `replace` line, not the
  module cache), the site's `dev run` also watches Keel's tree, so editing a
  Keel component regenerates it and reloads the browser.
- Tailwind: `devkit` holds the required Tailwind version and the SHA-256 of
  each platform's binary. It downloads the right one from Tailwind's GitHub
  release into the user cache directory (shared by all sites), verifies the
  checksum before first use and again at the start of each `dev` invocation,
  and refuses to run a binary that does not match. Upgrading Keel is how a site
  gets a new Tailwind.
- templ generator: run as `go run github.com/a-h/templ/cmd/templ@<version>`,
  where the version is the templ runtime version in the site's build list. The
  generator's own dependencies stay out of the site's `go.mod`. The version is
  read from `go.mod` through the build list and is written nowhere else. The
  build fails if the generator version stamped in a generated file differs from
  the runtime version. (Owner's note.) Go verifies the download against its checksum
  database. Generated `_templ.go` files are committed, in Keel (sites cannot
  generate inside the module cache) and in sites (so `go build` works alone).
  CI fails if they are stale.

### Tailwind picking up Keel's classes

- `devkit` runs `go list -m -f {{.Dir}} github.com/freddiehdxd/keel` in the site
  to find where Keel is on disk. This gives the right answer for the module
  cache, a `replace` line and a Go workspace, and in CI after `go mod download`.
- It writes a git-ignored file, `.keel/keel.css`, in the site. The file contains
  a copy of Keel's token CSS and an `@source` line with the absolute path to
  Keel's `ui` directory, written with forward slashes.
- The site's CSS entry file imports Tailwind, then `.keel/keel.css`, then the
  site's own `theme.css`, which is the one file where a site overrides tokens.
- Risk: Tailwind must accept an absolute Windows path with a drive letter, an
  `@` in a directory name and read-only files. This is the first thing built
  and tested. If Tailwind rejects it, the fallback is for `devkit` to mirror
  Keel's `.templ` files into `.keel/src/` and scan that with a relative path.
- Tests cover three setups: workspace, `replace` with the workspace off, and a
  read-only directory shaped like a module cache path. A true module-cache
  check (a scratch site that fetches Keel from GitHub) runs after the first
  push, because it needs the repo to have a commit. It runs on the owner's
  machine only, with `GOPRIVATE=github.com/freddiehdxd/*` and the gh credential
  helper. The README documents that setup.

### ui (phase 1 slice)

- htmx 4.0.2 vendored as one minified file, with its version, source URL and
  SHA-256 recorded beside it. A test recomputes the hash.
- A token CSS file with neutral placeholder values. The real tokens come in
  phase 2, after the owner picks between two design options.
- A base page layout component that links the hashed CSS and JS files.

### example site

A home page using the base layout and Tailwind classes, with one htmx
interaction that fetches a server-rendered fragment showing a value read from
Postgres. One example migration and a seed. `.env.example` explains every
setting and defaults to native Postgres on `127.0.0.1:5432`. An optional Compose
file runs Postgres and Redis on other host ports, because 5432 and 6379 are
taken by the native ones.

## Done means

1. On Windows, with `.env` filled in, `go run ./cmd/dev run` in `example/`
   serves a styled page, the htmx button works, and editing a `.templ`, `.go` or
   `.css` file reloads the browser.
2. `go run ./cmd/dev build` produces one binary that serves the whole site when
   run from a different directory, with no dev routes.
3. `go run ./cmd/dev build --os linux` produces a Linux binary on Windows.
4. `dev test` passes on Windows and on Linux. Before approval, the Linux run is
   a Go container on the owner's Docker Desktop (installed, version 28.3.2),
   using the Compose Postgres. CI on Linux and Windows confirms it after the
   first push, since pushing waits for approval.
5. `go vet` and `govulncheck` are clean.
6. A class used only in Keel's `ui` appears in the built CSS in all three
   setups.
7. A test fails if `go.mod` gains a direct dependency that is not on the
   approved list.
8. The work is committed. After the owner approves, it is pushed to the private
   repo.

## Changes made while building

These came out of building and of an independent review of the finished
branch. None changes the intent above.

- Tailwind accepted the absolute Windows `@source` path, including spaces, `@`
  and read-only files, so the mirror-folder fallback was not needed.
- templ stamps each generated file with its template's path relative to the
  folder generation ran in. Each module is therefore always generated from its
  own root, so the committed output does not depend on who ran it.
- Built CSS goes to `assets/static/css/site.css`, inside the one folder a site
  embeds, and is git-ignored. The server refuses to start without it.
- Every connection pins `search_path` to `public`. Without this, a database
  role named `keel` would create site tables in Keel's schema.
- Migrations run on a connection that is closed afterwards, and a file that
  contains a transaction statement (BEGIN, COMMIT and so on) is rejected
  before anything runs.
- Connection errors are fixed messages chosen by error type. They repeat
  nothing from the connection string.
- A server tells open streams when it is stopping (`web.ShuttingDown`), so a
  live-reload tab does not delay shutdown.
- The production build passes an explicit empty `-tags=`, because clearing
  `GOFLAGS` in the environment does not override a value stored with
  `go env -w`.
- `devkit` gained a `vuln` command (govulncheck v1.11.0).
- `golang.org/x/text` is raised to v0.45.0 to clear two known vulnerabilities
  in the version pgx asks for.
- `web.NewHealth` takes a logger, and URLs without a hash are served with
  `no-cache` and an ETag (CSS files need them for relative references).

## Left to the builder

File and function names inside packages, the exact polling interval and
debounce, whether Tailwind runs once per change or in watch mode, whether built
CSS is committed or git-ignored, the migration tracking table's exact columns,
and the layout of `DEPENDENCIES.md` and `SECURITY.md`.

## Calls made by the designer, not the owner

- One module, not many.
- `devkit` as a Keel package.
- Keel tables in a `keel` Postgres schema.
- Forward-only migrations.
- templ generator run by version instead of a pinned tools module.
- Unset `KEEL_ENV` means production.
- A CI workflow for the Keel repo in phase 1 (the brief only asks for one in the
  starter).
- File watching by polling instead of a watcher dependency.
- Tests use a throwaway database per run, which needs a role that can create
  databases.
- Keel gets its own small `cmd/dev`, and a site's `dev run` watches Keel when it
  is loaded from a writable folder.
