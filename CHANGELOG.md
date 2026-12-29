# Changelog

All notable changes to Keel are recorded here. Keel follows semantic
versioning. Because many sites depend on it, breaking changes are listed under
their own **Breaking** heading in the release that makes them.

Until `v0.1.0` is tagged at the end of phase 10, anything may change.

## Unreleased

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
