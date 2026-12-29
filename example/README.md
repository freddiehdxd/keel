# Keel starter

An [MIT-licensed](LICENSE) site built on [Keel](https://github.com/freddiehdxd/keel) with Go,
templ, Tailwind and htmx, with no Node anywhere. Copy it once to start a new
site, then make it yours.

This starter comes with a demo site and every piece of Keel. To start from
one page, with no demo to take out and only the pieces a site needs, export
the blank starter from Keel's root instead:
`go run ./cmd/dev starter --blank --with admin,uploads <folder>`.

It comes with accounts (sign-up, log in, two-step login, Google), a pricing
page with Stripe checkout and a billing page, file and video uploads that go
straight to storage, background jobs, an admin panel, a JSON API with access
tokens, English and Spanish, a cookie banner, legal page templates, backups,
alerts and metrics, and everything needed to deploy it behind Nginx.

## Member dashboard

Signing in opens the workspace at `/members` unless a link requested another
page. Members can create and update projects, browse activity and compare
7, 30 or 90 days of usage with the preceding period. Daily totals use UTC and
include project changes and completed uploads still in the library.

The sample data switch previews the charts and lists without writing records.
Development starts in preview for empty workspaces and for the development
account until its first project. Production starts with live data. Billing and
recent file downloads always use the current account.

Customize the overview in `internal/site/dashboard.templ`, its queries in
`internal/site/dashboard.go`, the chart in `assets/static/dashboard.js` and
the styles in `assets/css/dashboard.css`.

## Admin dashboard

The protected `/admin` page compares revenue after refunds, sign-ups,
distinct active accounts and uploads across 7, 30 or 90 UTC days. Revenue
uses the currency with the most paid orders. The CSV reports daily values,
so a person active on multiple days appears on each day but counts once in
the period total.

The development admin starts with sample trends until the first payment.
Switch off **Sample data** to see live trends. Account and queue counts
always show live data. Production opens with live trends.

## A new site in ten minutes

You need Go, and a Postgres and a Redis to connect to (installed on your
machine, or `docker compose up -d` with the `compose.yaml` here).

1. **Start with the exported template.** Use the exported folder or choose
   "Use this template" on the starter repository. The `example/` folder
   in Keel's repository depends on its parent directory. To make a standalone
   copy, follow the export instructions in Keel's README.
   Rename the module by replacing `github.com/freddiehdxd/keel-starter`
   with your site's module path in `go.mod` and in every `.go` and `.templ`
   file (your editor's "replace in files" does it in one step).

2. **Download dependencies.** From the new site folder, run

   ```powershell
   go mod download
   ```

3. **Settings.** Copy `.env.example` to `.env`. Set `DATABASE_URL` and
   `KEEL_TEST_DATABASE_URL`. For Docker Compose use the matching Redis
   and Postgres URLs in that file. Choose a unique `REDIS_KEY_PREFIX`
   for each site sharing a Redis server. Development captures email at
   `/dev/mail` and uses Turnstile test keys. Set `TURNSTILE_DISABLED=true`
   to work offline.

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

5. **Make it yours.** Set `Name` and the backup folder name `Slug` in `internal/site/site.go`.
   Colours, corners and fonts are tokens in `assets/css/theme.css`. Pages
   are in `internal/site/*.templ`, routes in `site.go`.

## Adding a page

Follow the About handler in `internal/site/handlers.go`. Use `a.view` and
`a.show` to inherit the shared layout and font preload. Keel's stylesheet
keeps the navigation in place as page length changes. For a panel that
needs JavaScript, the chart in `internal/site/dashboard.templ` shows how to
use `keel-reserve` with `hidden` to keep its space while it loads.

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
| `.claude/skills/keel/` | What an agent such as Claude is told about building on Keel. |

## What to change first

- **What you sell:** `Plans` in `site.go`. The pricing and billing pages
  follow it. To take real payments, follow the Stripe steps in
  `.env.example`.
- **What members can upload** is defined by the kinds in `newFiles` in
  `site.go`. The video job in `videos.go` checks the owner's plan when
  processing starts. Free accounts can upload videos up to 30 minutes
  long and Pro accounts up to 60 minutes. Both have a 2 GiB size limit.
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

## Changing features

Run `go run ./cmd/dev features` to inspect the site. The demo supports
adding and removing `payments`, `api` and `cookies`. The dashboard and member
files need `admin` and `uploads`. Commit your work, preview changes with
`go run ./cmd/dev remove payments --dry-run`, then omit `--dry-run` to
apply them. Use `go run ./cmd/dev add payments` to restore the feature.
Keel tests a temporary copy first and stops if it cannot safely match
your edits. Review settings and migrations after adding a feature.
