# Changelog

All notable changes to Keel are recorded here. Keel follows semantic
versioning. Because many sites depend on it, breaking changes are listed under
their own **Breaking** heading in the release that makes them.

Until `v0.1.0` is tagged at the end of phase 10, anything may change.

## Unreleased

### Added (phase 2: accounts and the security baseline)

- `web`: `SecureHeaders` (a strict Content Security Policy with a nonce per
  request, HSTS and the other security headers), `CSRF`, `ClientIP`,
  `RequireHost`, `StaticPolicy` and the `SITE_URL` setting.
- `kredis`: the Redis connection with a required per-site key prefix.
- `ratelimit`: limits and login backoff in Redis, failing closed.
- `mail`: SMTP sender, development capture, background queue.
- `auth`: sign up (the password is chosen on the page the emailed link
  opens), log in, log out,
  password reset, change email, change password, delete account, Google
  login, sessions, roles and the security event log.
- `authweb`: the account screens, their handlers and the account emails.
- `cloudflare`: Turnstile verification, cache header helpers, cache purge.
- `ui`: `Button`, `Field`, `Checkbox`, `Alert`, `Card`, `TextLink`,
  `Turnstile`, the translation lookup `T`, and the default look ("Harbor":
  cool blue-grey, cobalt accent, soft shadows, system fonts, light and dark).
- `keeltest`: Redis helper and a test mail server.
- `devmode`: the `/dev/mail` viewer. `authweb`: the `/dev/looks` component
  preview.
- `devkit`: Tailwind now scans every Keel package that has markup.

### Changed in phase 2

- **Breaking for sites built on phase 1:** `SITE_URL`, `REDIS_URL`,
  `REDIS_KEY_PREFIX` and `MAIL_FROM` are new required settings, and
  `web.LogRequests` expects `web.ClientIP` before it.
- `ui.Page` gained `NoIndex`. The design tokens in `ui/css/keel.css`
  were renamed and extended (`--keel-radius` became `--keel-radius-control`
  and `--keel-radius-card`).
- `keeltest`: `KEEL_TEST_REQUIRE` is now `1` or a list such as
  `postgres,redis`.
- A database migrated before the `search_path` fix in phase 1 may have site
  tables in the `keel` schema; move them once with
  `ALTER TABLE keel.<table> SET SCHEMA public`.

### Added (phase 1: foundation)

- `config`: typed settings from environment variables. Every missing or
  invalid setting is reported at once, without values. `Secret` redacts
  itself wherever it is printed. An unset `KEEL_ENV` means production.
- `db`: pgx connection pool, and a forward-only migration runner with
  per-source numbering, checksums, one transaction per file and a database
  lock. Keel's tables live in the Postgres schema `keel`; connections pin
  `search_path` to `public`. Migration files may not contain transaction
  statements. Connection errors never repeat anything from the URL.
- `keeltest`: a throwaway `keel_test_*` database per test.
- `web`: loopback-only server with graceful shutdown (streams learn about it
  through `web.ShuttingDown`), request IDs, request logging, panic recovery,
  health checks, htmx 4 header helpers and static assets served under
  content-hashed URLs.
- `devmode`: the gate for dev-only code (build tag `keeldev` plus
  `KEEL_ENV=development`), with a live-reload event stream.
- `ui`: base page layout, placeholder design tokens and htmx 4.0.2 vendored
  with a checksum.
- `devkit`: the dev task runner behind every site's `cmd/dev`: `run` with
  live reload, `build`, `test`, `migrate`, `seed`, `generate`, `doctor` and
  `vuln`. It pins Tailwind 4.3.5 by checksum and runs the templ generator at
  the version in `go.mod`.
- `example/`: the dev site that becomes keel-starter in phase 10.
