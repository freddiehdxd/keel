# Security

This file lists each protection Keel provides and where it lives in the code,
so it can be audited. It covers what exists today. Each phase adds its section.

Phase 1 is the foundation only. Authentication, sessions, CSRF protection, the
Content Security Policy and other security headers, rate limiting and trusted
client IP handling are **not built yet**; they arrive in phase 2. Do not put a
phase 1 site on the internet.

## What phase 1 provides

| Protection | What it does | Where |
|------------|--------------|-------|
| Loopback only | The server listens on `127.0.0.1` and nothing else. The address is a constant; only the port is a setting. | `web/server.go` (`loopback`, `listenLoopback`, `Run`) |
| Server timeouts | Header, read, write and idle timeouts and a header size limit are always set, so slow clients cannot hold connections open. | `web/server.go` (`serve`) |
| Graceful shutdown | On a stop signal, open requests finish before the process exits. Streaming responses are told the server is stopping so they end at once. | `web/server.go` (`serve`, `ShuttingDown`) |
| Dev code absent from production | Dev-only code is compiled only with the `keeldev` build tag. The build command passes an explicit empty `-tags=`, which overrides a tag set in the `GOFLAGS` variable or stored with `go env -w`. | `devmode/on.go`, `devmode/off.go`, `ui/assets_dev.go`, `ui/assets_prod.go`, `devkit/build.go` (`compileProduction`) |
| Dev binary refuses production | A binary built with dev code exits at startup unless `KEEL_ENV=development`. | `devmode/devmode.go` (`Check`), called in `example/cmd/server/main.go` |
| Production by default | An unset `KEEL_ENV` means production. | `config/loader.go` (`Env`) |
| Secrets from the environment only | The server reads the process environment and never a `.env` file. `.env` is read only by the dev runner and is git-ignored. | `config/loader.go`, `devkit/env.go`, `.gitignore` |
| Secrets never printed | The `Secret` type prints as `[redacted]` under every `fmt` verb, `slog` and JSON. Config errors name settings and never include values. | `config/secret.go`, `config/loader.go` (`Err`) |
| Database URL kept out of errors | A bad connection string or a failed connection produces a fixed message chosen by error type; pgx's own text, which repeats the host, user and database (and, for a password with an unencoded `/` or `@`, pieces of the password), is dropped. The doctor command prints nothing from the URL either. | `db/db.go` (`Open`, `DescribeConnectError`), `devkit/doctor.go` |
| Site tables stay out of Keel's schema | Every connection pins `search_path` to `public`, so a database role that happens to be named `keel` cannot read or write Keel's schema through unqualified names. | `db/db.go` (`PinSearchPath`), `db/migrate.go` (`Migrate`) |
| Parameterized SQL | Every query passes values as parameters. The two statements that must name a database (`CREATE DATABASE`, `DROP DATABASE`, tests only) check the name against a strict pattern and quote it as an identifier. | `db/migrate.go`, `keeltest/db.go` (`checkTestDBName`), `example/internal/site/handlers.go` |
| Migration integrity | Applied migrations are recorded with a checksum; an edited or removed applied file stops the run. Each file and its tracking row share one transaction. A database-level lock serializes runs. | `db/migrate.go` |
| Migrations cannot half-apply | A file containing `BEGIN`, `COMMIT`, `ROLLBACK` or similar is rejected before anything runs, and the transaction state is checked again after each file. | `db/sqlscan.go` (`transactionControl`), `db/migrate.go` (`apply`) |
| Migration session isolated | Migrations run on a connection that is closed afterwards, so session settings changed by a migration never reach the site's queries. | `db/migrate.go` (`Migrate`) |
| No serving a stale schema | The server refuses to start while migrations are waiting. | `example/cmd/server/main.go` |
| No serving a half-built binary | The server refuses to start if its stylesheet was not embedded. | `example/internal/site/site.go` (`CheckAssets`) |
| Tests cannot touch real data | Tests use `KEEL_TEST_DATABASE_URL`, create a throwaway `keel_test_*` database, and refuse to create or drop any other name. | `keeltest/db.go` |
| Output escaping | Pages are templ components, which escape all dynamic text and attributes. Nothing bypasses templ's escaping. | `ui/base.templ`, `example/internal/site/home.templ` |
| No inline code in pages | Pages contain no inline scripts, styles or event handlers, so they are ready for a strict Content Security Policy. A test enforces it. | `ui/ui_test.go` (`TestBaseHasNoInlineCode`) |
| Panics do not leak | A panic becomes a 500 with a fixed body; the panic value and stack go to the log only. | `web/middleware.go` (`Recover`) |
| Health checks do not leak | A failed readiness check is named in the response; its error text goes to the log only. | `web/health.go` |
| Query strings not logged | Request logs record the path without the query string, which can carry tokens. | `web/middleware.go` (`LogRequests`) |
| Request IDs not client-controlled | The request ID is always generated on the server; an incoming `X-Request-ID` is ignored. | `web/middleware.go` (`RequestID`) |
| Static file safety | Asset paths are validated, dotfiles are never served, only GET and HEAD are allowed, content types come from a fixed table, and `X-Content-Type-Options: nosniff` is set. | `web/assets.go` |
| Cache poisoning guard | A static URL whose hash does not match the current file is 404, so a wrong file cannot be cached under a permanent URL. | `web/assets.go` (`Handler`) |

## Supply chain

| Protection | What it does | Where |
|------------|--------------|-------|
| Approved dependencies only | A test fails if `go.mod` gains a direct dependency outside the approved list. | `internal/deps/deps_test.go` |
| Standard-library-only tooling | `devkit` and `config` may import only the standard library; a test enforces it. | `internal/deps/deps_test.go` |
| Pinned, verified Tailwind | The Tailwind binary is downloaded over HTTPS from GitHub's release hosts only, and its SHA-256 is checked before every use. | `devkit/tailwind.go` |
| Vendored htmx | htmx is one file in the repo with a recorded SHA-256 that a test recomputes. No CDN. | `ui/ui.go`, `ui/ui_test.go` |
| One templ version | The generator version is read from `go.mod`; a build fails if generated code was stamped by another version. | `devkit/templ.go` |
| Pinned CI actions | GitHub Actions are referenced by commit hash, with read-only permissions. | `.github/workflows/ci.yml` |
| Line endings fixed | `.gitattributes` keeps checksummed files byte-identical on Windows and Linux. | `.gitattributes` |

## Known gaps in phase 1

- Everything listed under "not built yet" above.
- htmx 4 evaluates some attribute expressions with a `Function` constructor.
  How that fits a strict Content Security Policy is decided in phase 2.
- If the dev runner is killed abruptly on Windows (not with Ctrl+C), the dev
  server it started can keep running and hold its port.
- After a panic, response headers the handler had already set (such as
  `Content-Length`) are kept on the 500 response.
- `web.Recover` must sit inside `web.LogRequests` (the order the example site
  uses) for a panic to be logged as status 500.
- Embedded asset names are case-sensitive; on Windows the development server
  is not, so a wrong-case name works locally and is 404 in production.
- `CREATE SCHEMA IF NOT EXISTS keel` runs on every migrate, which needs the
  CREATE privilege on the database. Server roles are decided in phase 10.

## Reporting a problem

This is a private project. Tell the owner directly.
