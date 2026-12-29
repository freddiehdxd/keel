# Keel

Keel is a private Go web kit. Every site imports it, so each one starts from
the same secure foundation with a small, auditable dependency tree and no Node
or npm anywhere, including the build.

- Server-rendered HTML with [templ](https://templ.guide), styled by Tailwind
  (built by the Tailwind standalone binary) and made interactive by htmx.
- Each site ships as one Go binary with its assets embedded, behind Nginx,
  with PostgreSQL and Redis.
- Dev tasks are a Go program, so they work the same on Windows and Linux.

**Status: phase 2 of 10.** The foundation and accounts work: sign up, log in,
password reset, Google login, sessions, the security headers, rate limits and
the Turnstile bot check. The Nginx and deployment layer arrives in phase 10,
so run sites on your own machine until then. See
[CHANGELOG.md](CHANGELOG.md), [SECURITY.md](SECURITY.md) and
[DEPENDENCIES.md](DEPENDENCIES.md).

## What is in the repo

| Folder | What it is |
|--------|------------|
| `config` | Typed settings from environment variables. |
| `db` | Postgres pool and migration runner. |
| `web` | Server lifecycle, security headers, CSRF, client IP, health checks, htmx helpers, static assets. |
| `kredis` | The Redis connection, with a per-site key prefix. |
| `ratelimit` | Limits by client or account, kept in Redis. |
| `mail` | Email: SMTP, a development capture, a background queue. |
| `auth` | Account logic: sign up, log in, reset, sessions, roles, Google login. No HTML. |
| `authweb` | The account screens, their handlers and the account emails. |
| `cloudflare` | Turnstile verification, cache headers, cache purge. |
| `devmode` | The gate for dev-only code, and the dev-only mail viewer. |
| `ui` | templ components, design tokens, vendored htmx and font. |
| `devkit` | The dev task runner every site's `cmd/dev` calls. |
| `keeltest` | Helpers for tests that need a real Postgres. |
| `example` | A working site built on Keel. It becomes the `keel-starter` template in phase 10. |
| `docs` | Design documents and build plans, one per phase. |

## Run the example site on Windows

You need Go 1.26 or newer (it fetches the exact Go version in `go.mod` by
itself), PostgreSQL and Redis.

1. Create a database for the site:

   ```powershell
   createdb -h 127.0.0.1 -U postgres keel_starter
   ```

2. Create the settings file and fill it in:

   ```powershell
   cd example
   copy .env.example .env
   ```

   Open `example\.env` and replace `CHANGE_ME` with your Postgres password in
   both `DATABASE_URL` and `KEEL_TEST_DATABASE_URL`. The Redis settings point
   at a native Redis on port 6379; every key the site writes starts with
   `REDIS_KEY_PREFIX`, so it is safe to share that Redis with other things.
   This file is never committed.

3. Check the machine is ready. Each problem is printed with its fix:

   ```powershell
   go run ./cmd/dev doctor
   ```

4. Start the site:

   ```powershell
   go run ./cmd/dev run
   ```

   Open http://127.0.0.1:8080. Edit a `.templ`, `.go` or `.css` file and the
   browser reloads by itself. The first run downloads the Tailwind binary
   (about 110 MB) and checks its SHA-256.

5. Optional: load development data, including an admin account
   (`dev@example.com`, password `keel dev password`):

   ```powershell
   go run ./cmd/dev seed
   ```

### Pages that exist only in development

| Address | What it shows |
|---------|---------------|
| http://127.0.0.1:8080/dev/mail | Every email the site would have sent. Nothing is really sent in development; open the verification or reset message here and follow its link. |
| http://127.0.0.1:8080/dev/looks | Every component and the log-in screen in either of the two looks, with a switch that applies the chosen look to the whole site for your browser. |

The sign-up, log-in and reset forms show Cloudflare's Turnstile check using
Cloudflare's test keys, which always pass and need an internet connection. To
work offline, add `TURNSTILE_DISABLED=true` to `.env`.

"Continue with Google" appears once `GOOGLE_CLIENT_ID` and
`GOOGLE_CLIENT_SECRET` are set. Create an OAuth client in the Google Cloud
console with the redirect address `http://127.0.0.1:8080/auth/google/callback`.

If you would sooner use containers than a native Postgres, `example/compose.yaml`
runs Postgres and Redis on ports that do not clash with native ones; the
matching URLs are in `.env.example`.

## Dev commands

Run these in `example/` (or in any site built on Keel):

| Command | What it does |
|---------|--------------|
| `go run ./cmd/dev run` | Start the site with live reload. |
| `go run ./cmd/dev build` | Build one production binary into `bin/`. Add `--os linux` to build for a Linux server from Windows. |
| `go run ./cmd/dev test` | Run `go vet` and the tests, with and without dev-only code. |
| `go run ./cmd/dev migrate` | Apply database migrations. |
| `go run ./cmd/dev seed` | Load development data. |
| `go run ./cmd/dev generate` | Regenerate templ code and CSS. |
| `go run ./cmd/dev doctor` | Check this machine and say how to fix what is wrong. |
| `go run ./cmd/dev vuln` | Run `govulncheck`. |

In the repository root, `go run ./cmd/dev test`, `generate` and `vuln` do the
same for Keel itself.

## Tests

Tests use a real Postgres and a real Redis, never mocks.

- Postgres: tests read `KEEL_TEST_DATABASE_URL`, create a throwaway database
  named `keel_test_<random>` for each test and drop it afterwards, so they
  never touch your development data. The Postgres user in that URL must be
  allowed to create databases.
- Redis: tests read `KEEL_TEST_REDIS_URL`. Each test writes under its own
  random key prefix and deletes only those keys afterwards. Nothing is ever
  flushed, so the Redis can hold other data.
- Email: tests send through a small mail server they start themselves.

## Using Keel from a site in another folder

Keel is a private module. Tell Go not to look for it on the public proxy, and
let git authenticate through the GitHub CLI:

```powershell
go env -w GOPRIVATE=github.com/freddiehdxd/*
gh auth setup-git
```

## How a site's CSS finds Keel's classes

Tailwind only generates classes it sees in source files, and Keel's components
live wherever Go keeps the module, not in the site's folder. The dev runner
asks Go where Keel is (`go list -m`), and writes a git-ignored file,
`.keel/keel.css`, containing Keel's design tokens and a Tailwind `@source` line
with that absolute path. The site's CSS entry file imports it. This works when
Keel comes from the module cache, from a `replace` line or from a Go workspace.

A site changes Keel's look in one file, `assets/css/theme.css`, by overriding
the `--keel-*` tokens.
