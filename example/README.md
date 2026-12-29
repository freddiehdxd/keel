# Keel starter

A working site built on [Keel](https://github.com/freddiehdxd/keel): Go,
templ, Tailwind and htmx, with no Node anywhere. Copy it once to start a new
site, then make it yours.

It comes with accounts (sign-up, log in, two-step login, Google), a pricing
page with Stripe checkout and a billing page, file and video uploads that go
straight to storage, background jobs, an admin panel, a JSON API with access
tokens, English and Spanish, a cookie banner, legal page templates, backups,
alerts and metrics, and everything needed to deploy it behind Nginx.

## A new site in ten minutes

You need Go, and a Postgres and a Redis to connect to (installed on your
machine, or `docker compose up -d` with the `compose.yaml` here).

1. **Copy the template.** On GitHub, "Use this template", or copy the
   folder. Then rename the module: replace `github.com/freddiehdxd/keel-starter`
   with your site's module path in `go.mod` and in every `.go` and `.templ`
   file (your editor's "replace in files" does it in one step).

2. **Let Go read Keel.** Keel is a private module:

   ```powershell
   go env -w GOPRIVATE=github.com/freddiehdxd/*
   ```

   and make sure `git` can read the repository (the GitHub CLI's
   `gh auth setup-git` is the simplest way).

3. **Settings.** Copy `.env.example` to `.env` and set `DATABASE_URL` (and
   `KEEL_TEST_DATABASE_URL`, used by the tests). Everything else has a
   default that works on your own machine: files go to a folder, email is
   shown at `/dev/mail`, the bot check is off, payments are off.

4. **Check and start.**

   ```powershell
   go run ./cmd/dev doctor
   ```

   says what is missing and how to fix it. Then:

   ```powershell
   go run ./cmd/dev migrate
   ```

   ```powershell
   go run ./cmd/dev seed
   ```

   ```powershell
   go run ./cmd/dev run
   ```

   The site is at http://127.0.0.1:8080. `seed` makes an admin you can log
   in as; its address and password are in `internal/site/handlers.go`
   (`DevEmail`, `DevPassword`). Edit a `.templ` or `.go` file and the page
   reloads.

5. **Make it yours.** The site's name is `Name` in `internal/site/site.go`.
   Colours, corners and fonts are tokens in `assets/css/theme.css`. Pages
   are in `internal/site/*.templ`, routes in `site.go`.

## Where things are

| Path | What it is |
|------|------------|
| `cmd/server` | The site's one binary: `serve`, `migrate`, `check`, `make-admin`, `backup`, `restore-check`. |
| `cmd/dev` | The dev runner: `run`, `build`, `test`, `migrate`, `seed`, `doctor`, `vuln`, `deploy`, `deploy-files`, `cloudflare-ips`. |
| `internal/site/site.go` | Settings, what the site is put together from, the routes, the catalog of what is sold, the admin's sections, the background jobs. Start reading here. |
| `internal/site/*.templ` | The site's pages. |
| `internal/site/messages.go` | The site's own words, per language. |
| `migrations/` | The site's own tables. Keel's packages bring their own. |
| `assets/css/theme.css` | The site's look, as tokens. |
| `deploy/` | Nginx, systemd and the deploy settings. `deploy/README.md` is the server guide. |
| `.env.example` | Every setting, explained. |

## What to change first

- **What you sell:** `Plans` in `site.go`. The pricing and billing pages
  follow it. To take real payments, follow the Stripe steps in
  `.env.example`.
- **What members can upload:** the kinds in `newFiles` in `site.go`.
- **The admin panel:** `buildAdmin` in `site.go`. The "Videos" section at
  its end is the example of a site's own section: a table description and
  two actions.
- **Languages:** the list in `i18n.New` in `site.go` and the words in
  `messages.go`. Remove `"es"` for an English-only site.
- **The legal pages:** `internal/site/legal.templ`. They are templates with
  placeholders, not legal advice.
- **The first admin on a server:** sign up on the site, then run
  `server make-admin you@example.com` there. The admin panel asks for
  two-step login.

## Tests

```powershell
go run ./cmd/dev test
```

runs `go vet` and the tests twice: as a production build and as a
development build. They use a real Postgres and Redis (the `KEEL_TEST_*`
settings in `.env`) and never touch the development database. The video
tests need ffmpeg and are skipped without it.

## Deploying

`deploy/README.md` is the whole guide: one server, many sites, each with its
own port, Nginx file and systemd units; TLS by Cloudflare origin certificate
or Let's Encrypt; and

```powershell
go run ./cmd/dev deploy
```

which builds for Linux, uploads, takes a database backup, migrates, switches
to the new release and restarts without dropping a request.

## Upgrading Keel

```powershell
go get github.com/freddiehdxd/keel@latest
```

then read Keel's `CHANGELOG.md` for the versions in between: breaking
changes have their own heading. Run `go run ./cmd/dev migrate` (Keel's
packages may bring new migrations; yours are numbered separately and are
never touched) and the tests. Your pages, theme and migrations are yours:
an upgrade never copies the starter over your site.
