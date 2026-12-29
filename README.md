# Keel

Keel is an [MIT-licensed](LICENSE) Go web kit for building server-rendered
sites. It keeps the dependency tree small and uses Go tooling throughout
the build. You don't need Node or npm.

[Contributing](CONTRIBUTING.md) · [Reporting a security issue](SECURITY.md#reporting-a-problem)

- Server-rendered HTML with [templ](https://templ.guide), styled by Tailwind
  (built by the Tailwind standalone binary) and made interactive by htmx.
- Each site ships as one Go binary with its assets embedded, behind Nginx,
  with PostgreSQL and Redis.
- Dev tasks are a Go program, so they work the same on Windows and Linux.

**Preparing `v0.1.1` (unreleased).** Accounts with
two-step login, UI and SEO, file uploads, background jobs, payments through
Stripe, the admin panel, a JSON API, languages, the cookie banner, backups,
alerts, metrics and deployment are in place, and `example/` can be exported as
the `keel-starter` template. What has not been tried against the real
outside services (a real R2 bucket, real Stripe, a real server) is listed at
the end of [SECURITY.md](SECURITY.md#not-yet-proven-against-the-real-thing).
See also [CHANGELOG.md](CHANGELOG.md) and [DEPENDENCIES.md](DEPENDENCIES.md).

## What is in the repo

| Folder | What it is |
|--------|------------|
| `config` | Typed settings from environment variables. |
| `db` | Postgres pool and migration runner. |
| `web` | Server lifecycle, security headers, CSRF, client IP, error pages, one-time messages, health checks, htmx helpers, static assets. |
| `kredis` | The Redis connection, with a per-site key prefix. |
| `ratelimit` | Limits by client or account, kept in Redis. |
| `mail` | Email: SMTP, a development capture, a background queue. |
| `mail/outbox` | Mail that waits in the job queue instead of in memory, and the mail log. |
| `jobs` | A background job queue in Postgres: retries, schedules, worker pools. |
| `media` | Posters and web-ready copies of video, made by running ffmpeg. |
| `payments` | What a site sells and what each account is entitled to. Providers plug in; no HTML, no Stripe import. |
| `payments/stripe` | The Stripe provider: Checkout, the billing portal, webhooks. The only package that imports Stripe's SDK. |
| `paymentsweb` | The pricing cards, the billing page, checkout and webhook routes, receipts and renewal reminders. |
| `settings` | The few settings an admin changes while the site runs, and maintenance mode. |
| `admin` | The admin panel: a small framework a site adds sections to, and the standard sections. |
| `api` | Personal access tokens, the bearer check and JSON helpers for an API that shares accounts and storage with the pages. |
| `apiweb` | The page where an account makes and revokes its tokens. |
| `i18n` | Languages in the address (`/es/...`), links, the language switcher, `hreflang`, dates, numbers and money. |
| `legal` | The cookie consent banner and the answer the server can read. |
| `ops` | Database backups with a restore test, alerts by email and webhook, and a metrics endpoint. |
| `auth` | Account logic: sign up, log in, reset, sessions, roles, Google login. No HTML. |
| `authweb` | The account screens, their handlers and the account emails. |
| `cloudflare` | Turnstile verification, cache headers, cache purge. |
| `devmode` | The gate for dev-only code, and the dev-only mail viewer. |
| `ui` | templ components, design tokens, vendored htmx with optional link preloading and Keel's own component script. |
| `ui/kitchensink` | The development page that shows every component, and the browser test of the script. |
| `seo` | Head tags (title, description, canonical, Open Graph, Twitter card, JSON-LD), `sitemap.xml` and `robots.txt`. |
| `storage` | File uploads straight from the browser to Cloudflare R2, checked on the server; signed links; image resizing; a folder driver for development. |
| `storageweb` | The upload endpoints and the dropzone component. |
| `devkit` | The dev task runner every site's `cmd/dev` calls. |
| `keeltest` | Helpers for tests that need a real Postgres, Redis or mail server. |
| `example` | A working site built on Keel, and the development copy of the `keel-starter` template: `go run ./cmd/dev starter` exports it. Its own [README](example/README.md) is the "new site in ten minutes" guide, and [`example/deploy/README.md`](example/deploy/README.md) the server guide. |
| `example/blank` | What the [blank starter](#the-blank-starter) has in place of the demo site: one page, the core, and the pieces asked for. `go run ./cmd/dev starter --blank --with ...` exports it. |
| `example/.claude/skills/keel` | What an agent such as Claude is told about building a site on Keel. It is exported with both starters. |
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
| http://127.0.0.1:8080/kitchen-sink | Every component in every state, with live htmx examples, in light and dark. Change a token in `assets/css/theme.css` and see the result here. |
| http://127.0.0.1:8080/kitchen-sink/selftest | The same page, running Keel's component checks in your browser and listing the results at the foot. Open it in Safari or Firefox to check a browser the automated test does not use. |

The sign-up, log-in and reset forms show Cloudflare's Turnstile check using
Cloudflare's test keys, which always pass and need an internet connection. To
work offline, add `TURNSTILE_DISABLED=true` to `.env`.

"Continue with Google" appears once `GOOGLE_CLIENT_ID` and
`GOOGLE_CLIENT_SECRET` are set. Create an OAuth client in the Google Cloud
console with the redirect address `http://127.0.0.1:8080/auth/google/callback`.

If you would sooner use containers than a native Postgres, `example/compose.yaml`
runs Postgres and Redis on ports that do not clash with native ones; the
matching URLs are in `.env.example`.

## Components, theme and page tags

Everything a page is made of comes from `ui`. Open `/kitchen-sink` to see all
of it.

- **Layout:** `ui.Base` is the HTML shell; `ui.Shell` adds the navbar, the
  footer and a skip link. The example site wraps them once in
  `internal/site/home.templ` (`layout`) and uses that on every page.
- **Theme:** every colour, radius, shadow and timing is a `--keel-*` token in
  `ui/css/keel.css`. A site overrides tokens in `assets/css/theme.css` and
  nowhere else. Each colour is written once as `light-dark(light, dark)`.
  The page follows the visitor's system setting; `ui.ThemeSwitch` lets them
  choose, and the choice is kept in their browser.
- **Interaction:** the modal, dropdown menu, tabs, toasts, confirm dialog and
  theme switch are plain web components in one hand-written file,
  `ui/assets/js/keel.js`. There is no build step and no dependency.
- **Telling the visitor something:** call `web.Notify(w, r, kind, text)`. On
  an htmx request that stays on the page it shows as a toast at once; after
  a redirect it shows on the next page. Both need the `web.Flash`
  middleware.
- **Errors:** call `web.Error(w, r, status)`. With
  `web.Errors(ui.ErrorPages(page))` mounted first, every refusal, Keel's own
  included, is a page in the site's look, and a toast on an htmx request.
- **Page tags:** `ui.Page` embeds `seo.Meta`. Start from
  `seo.Site.Page(path, title, description)`, which fills in the canonical
  address, then add an image or JSON-LD. `seo.SitemapHandler` and
  `seo.RobotsHandler` serve the two files. Set `SITE_NOINDEX=true` on a
  staging copy.

Browsers from spring 2024 on are supported (Chrome 123, Firefox 125, Safari
17.5), because the tokens use `light-dark()` and the menu uses the Popover
API.

### Keeping new pages steady

Pages that use Keel's stylesheet reserve space for the scrollbar and for
the theme switch, copy button and cookie settings while their scripts load.
Menus open in place. Page transitions are opt-in.

Keel uses system fonts by default. For a custom WOFF2 font, set
`ui.Page.FontURL` once in the shared page builder to the same URL used by
`@font-face`. Use `font-display: optional` to keep the fallback font for that
page load if the download is slow.

For a custom block whose markup is already on the page, use
`<div class="keel-reserve" hidden>…</div>` and set `element.hidden = false`
when it is ready. Keel reserves the block's natural size while scripting is
enabled. Give asynchronous images and charts dimensions or an aspect ratio
so the browser can calculate that size before the data arrives.

## File uploads

A visitor's file goes from their browser straight to Cloudflare R2, in parts,
through signed links that each work for one part for fifteen minutes. The
file's bytes never pass through the Go server. The server decides everything
that matters: it picks the object's key, works out the type from the file's
own first bytes before anything is uploaded, asks R2 which parts arrived, and
checks the finished object again before the file counts as ready.

In development nothing needs setting up: files are kept in the folder
`.keel/storage` and the site stands in for R2 (`STORAGE_DRIVER=disk`, the
default there). Log in to the example site and open `/files`.

A site declares each kind of upload it accepts in Go, as the example does in
`internal/site/site.go` (`newFiles`):

```go
files.Register(storage.Kind{
    Name:    "avatar",
    MaxSize: 5 << 20,
    Types:   storage.Images,
    Variants: []storage.Variant{{Name: "small", Width: 64, Height: 64, Fit: storage.Cover}},
    DropOriginal: true, // keep only the resized copies: no photo metadata is stored
})
```

and puts a dropzone on a page:

```go
@storageweb.Dropzone(storageweb.DropzoneProps{Files: a.Files, Kind: "avatar", Assets: a.Assets})
```

The dropzone handles drag and drop, several files, progress, pause, resume,
cancel and retry, and previews pictures and video. An upload that was
interrupted, even by closing the browser, carries on where it stopped when
the same file is added again within a day. When a file is ready the element
fires `keel:uploaded`; the example reloads its list with
`hx-trigger="keel:uploaded from:body"`. `files.URL` gives a signed link to
show or download a private file. Uploading needs JavaScript, because R2 does
not accept plain HTML form uploads.

What it does not do: virus scanning; WebP or AVIF output and HEIC input
(resized pictures are JPEG, or PNG when transparent); a storage quota per
account (use `Kind.Allow`). Resizing a picture takes memory in proportion to
its pixel count, up to about 300 MB for a moment at the default limit of 24
megapixels, so pictures are resized one at a time; set `Kind.MaxPixels` lower
for avatars.

### Setting up R2

1. In the Cloudflare dashboard, create a bucket for development and, later,
   one for production. Leave them private.
2. Under "Manage R2 API Tokens", create a token with the permission "Object
   Read & Write", limited to that bucket. Put its access key id and secret,
   the account's S3 address and the bucket's name in `example\.env`
   (`R2_ENDPOINT`, `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`, `R2_BUCKET`)
   and set `STORAGE_DRIVER=r2`.
3. Run the check. It uploads, downloads and deletes one tiny object and asks
   R2 the question a browser asks before it may upload. If the bucket's CORS
   rule is missing, it prints the exact rule to paste into the bucket's
   settings:

   ```powershell
   go run ./cmd/dev check-storage
   ```

4. In the bucket's settings, add an object lifecycle rule that aborts
   incomplete multipart uploads after one day. Keel removes abandoned uploads
   itself; this is a second net.

Files meant for everyone (a public profile picture, say) can go in a second,
public bucket served from its own custom domain: set `R2_PUBLIC_BUCKET` and
`R2_PUBLIC_URL` and mark the kind `Public`. A file is copied there only after
it has passed every check.

## Background jobs

`jobs` is a queue kept in Postgres. A site writes a job, often in the same
transaction as the change that needs it, and a worker runs it later.

```go
q := jobs.New(pool, log, jobs.Options{})
q.Register("video.process", processVideo, jobs.Kind{Queue: "media", Timeout: 30 * time.Minute, MaxAttempts: 3})
q.Schedule("storage-cleanup", jobs.Every(10*time.Minute), "storage.sweep", nil)
go q.Run(ctx, jobs.Pools{"default": 2, "mail": 2, "media": 1})

id, err := q.Enqueue(ctx, "video.process", payload, jobs.In(tx), jobs.Unique("video:"+fileID))
```

- **Workers never take the same job.** A worker claims jobs with `FOR UPDATE
  SKIP LOCKED`, so two workers asking together get different jobs and neither
  waits.
- **A failing job is tried again** after 15 seconds, then a minute, four
  minutes, sixteen, up to an hour, with a little randomness. After its last
  attempt (five by default) it is kept as failed for someone to look at;
  `Retry` runs it again and `Discard` removes it. Return `jobs.Permanent(err)`
  when trying again cannot help.
- **A job is run at least once.** It can run twice: when a worker dies after
  doing the work and before writing that down. Write handlers so a second
  run does no harm.
- **Restarts are safe.** When the server stops, running jobs get 20 seconds
  to finish and are then put back without losing an attempt. A job whose
  worker died without a word is taken over once its time limit has passed.
- **Each queue has its own workers**, so a long video cannot hold up a
  password reset email.
- **Schedules** (`jobs.Every`, `jobs.Daily`) start one job per period however
  many servers run.
- **In tests** call `q.Drain(ctx)`: it runs everything that is due, in the
  test's own goroutine.

`mail/outbox` is a `mail.Sender` that writes a job instead of sending, so
mail waiting to go out survives a restart, and it keeps a log of what was
sent to whom (never the text). The example sends all its mail this way.

### Video

`media` runs the `ffmpeg` and `ffprobe` programs to read a video's length and
size, make a poster picture and make an MP4 copy every browser plays. ffmpeg
is not bundled: install it and make sure it is on `PATH` (Windows: `winget
install Gyan.FFmpeg`; Debian or Ubuntu: `sudo apt install ffmpeg`), or set
`FFMPEG_PATH` and `FFPROBE_PATH`. `go run .\cmd\dev doctor` says whether it
was found. Without it the site still runs; a video upload is marked as
failed and the job's record says how to install it.

The example's videos page (`/videos`, after logging in) shows the whole
chain: the dropzone uploads to storage, storage's checks pass, a job is
written in the same transaction as the video's record, the job downloads the
file, makes the poster and the copy, attaches both to the stored file with
`storage.Service.Attach`, and the page, which was polling, shows the player.

## Payments

A site describes what it sells in code (`payments.Plan`, `payments.Price`:
a subscription, access for a fixed time, or a one-time purchase) and the
rest of the site asks one question:

```go
ok, err := pay.Entitled(ctx, user.ID, "pro")
```

Everything else follows from the provider's webhooks. `payments/stripe`
sends the buyer to Stripe Checkout, opens Stripe's billing portal, and
turns Stripe's webhooks into four neutral events; `payments` applies each
event once, in one transaction, and keeps the result in its own tables.
For every event the object is read from Stripe again instead of being taken
from the event, so events that arrive late or out of order end in the right
state. A failed renewal keeps access for three days of grace.

Access bought for a fixed time (thirty days, say) is a one-time payment
with an end. Paying again before the end adds to it. `paymentsweb.SendReminders`,
run daily, emails the account a week before the end, a day before, and once
after.

`paymentsweb` has the pricing cards (`Pricing`), the billing page, and the
routes; it works without JavaScript. Leaving for the provider's page is
done with a small "taking you to the payment page" page, because the site's
policy does not let a form post be redirected to another site.

To try it with Stripe's test mode, follow the numbered steps in
[`example/.env.example`](example/.env.example): a test key, two prices,
`stripe listen --forward-to http://127.0.0.1:8080/webhooks/stripe`, and the
test card.

## Two-step login and the admin panel

`auth` has two-step login with an authenticator app (TOTP) and ten recovery
codes, written against the standard library, with the QR code drawn on the
server. It needs `AUTH_SECRET_KEY`, which encrypts the authenticator
secrets in the database. No session exists until the code is accepted.

`admin` is a small framework. A site adds a section with a table
description and whatever actions it wants:

```go
a := admin.New(admin.Config{Auth: accounts, Pool: pool, Page: page, Log: log})
a.AddStandard(admin.Standard{Jobs: queue, Mail: mailbox, Files: files, Settings: store, Payments: pay})
a.Add(admin.Resource{
    Slug: "videos", Title: "Videos",
    Columns: []admin.Column{{Key: "title", Label: "Title", Sort: true}, {Key: "status", Label: "Status"}},
    List: admin.SQL(pool, admin.Table{From: "videos v", ID: "v.file_id",
        Columns: map[string]string{"title": "v.title", "status": "v.status"},
        Search:  []string{"v.title"}}),
})
a.Mount(router)
```

and gets search, filters, sorting, pages, CSV export, a detail page, an
edit form when it declares fields, and single and bulk actions.
`AddStandard` adds the dashboard (numbers and server-drawn SVG charts),
users, security events, uploads with a review queue, payments and
subscriptions, jobs, the email log, the audit log and settings.

The panel protects itself: a logged-in admin only (anyone else is told the
page does not exist), a session that passed two-step login, started within
twelve hours, with the password confirmed within thirty minutes; and every
request that changes something is written to the audit log by the panel
itself, including a site's own actions.

"Use the site as this account" (for support) needs a reason, lasts thirty
minutes, shows a bar on every page (`admin.ActingBar`), is recorded on both
accounts, and is refused by everything sensitive. `auth.Options.NoActing`
switches it off.

The first admin on a server: sign up, then `server make-admin you@example.com`.

## A JSON API

`api` gives an account personal access tokens (`kpat_...`, stored as
hashes, shown once, with scopes and an optional end date) and a bearer
check that puts the same `auth.User` in the request as a session does, so
the same handlers and the same upload endpoints serve both. The example
serves `/api/v1/me`, `/api/v1/files` and `/api/v1/uploads`. The API is
bearer only: a session cookie never opens it.

## Languages, the cookie banner and legal pages

`i18n` puts the language in the address: `/es/pricing` is the Spanish
pricing page, English has no prefix. `Localize` is the outermost
middleware; `i18n.Path(ctx, "/pricing")` writes links; the switcher and
`hreflang` tags come with it. Keel's own screens are translated into
Spanish, and a test fails when a string exists in one language and not the
other. A site translates its own pages by registering its words
(`example/internal/site/messages.go`). The admin panel is English only.

`legal` is the cookie banner: necessary only, accept all, or choose.
Nothing optional loads before an answer (`legal.Script`, `legal.When`).
The terms, privacy and refund pages are templates in the example, to be
edited.

## Backups, alerts and metrics

`ops` backs the database up to a private R2 bucket with `pg_dump`, keeps 14
daily and 8 weekly backups, and restores the newest one into a scratch
database to prove it can be restored (`server backup`, `server
restore-check`, and scheduled jobs in the example). It alerts by email, and
by a signed webhook if one is set, when a handler panics, when a job is
given up, and when a backup is missed. `/metrics` is in the Prometheus text
format and is for the server itself: anyone else needs `METRICS_TOKEN`.

## Deploying and starting a new site

[`example/deploy/README.md`](example/deploy/README.md) is the server guide:
the naming scheme for many sites on one server, the Nginx files, the two
ways to get TLS, the systemd units, and `go run ./cmd/dev deploy`, which
uploads, backs the database up, migrates, switches release and restarts
without dropping a request (systemd holds the listening socket while the
new binary starts).

To try this checkout before the release, run the example above or export
a local copy from the root of a Git checkout. These PowerShell commands
use your local Keel sources until you remove the replacement.

```powershell
$keel = (Get-Location).Path
go run ./cmd/dev starter --tidy=false ..\my-new-site
Set-Location ..\my-new-site
go mod edit "-replace=github.com/freddiehdxd/keel=$keel"
go mod tidy
```

Once `v0.1.1` is available, the standalone export from Keel's root is
`go run ./cmd/dev starter --version v0.1.1 ../my-new-site`. Follow the
[starter guide](example/README.md) in the exported folder. A source
archive can run the example directly. Exporting requires Git's file list.

### The blank starter

The starter comes with a demo site: a pricing page, a member dashboard,
file and video uploads. For a real site, or to move an existing site onto
Keel and keep its design, export the blank starter instead, with the pieces
the site needs:

```powershell
go run ./cmd/dev starter --blank --with admin,uploads ..\my-new-site
```

It takes the same `--version` and `--tidy=false`. It has one page and the
core: accounts, email through the job queue, background jobs, languages,
legal page templates, alerts, metrics, backups and deployment. `--with`
adds pieces, separated by commas:

| Piece | What it adds |
|-------|--------------|
| `admin` | The admin panel, with the settings an admin changes and maintenance mode. |
| `api` | The JSON API and personal access tokens. |
| `cookies` | The cookie consent banner. |
| `payments` | Plans, checkout and the billing page, through Stripe. |
| `uploads` | File uploads from the browser to storage. |

With `--with all` the site gets every piece. Without `--with` it gets none.
Admin can run on its own without the payment service, payment reports,
payment migrations or Stripe. It still uses the storage package.
See the [blank site's guide](example/blank/README.md).

### Changing features in an existing site

Upgrade the site's Keel dependency first. From the site root, run

```sh
go run ./cmd/dev features
go run ./cmd/dev remove payments --dry-run
go run ./cmd/dev remove payments
go run ./cmd/dev add admin,uploads
```

Keel checks the site's Go imports, so older exports need no feature manifest.
Pass names separated by spaces or commas, or use `all`. The blank starter
supports all five pieces. The demo supports changing payments, cookies
and the API. Its dashboard and member files depend on admin and uploads.

Commit your work first. A dry run lists proposed source changes. Applying
also regenerates affected demo templates, runs `go mod tidy`, and vets and
tests a temporary copy in production and development modes. Changes are
installed only after the checks pass. Keel leaves live settings and existing
database tables alone. Review `.env.example` and run `go run ./cmd/dev migrate`
when adding a feature with migrations.

Keel uses Git's three-way merge on edited blank starter files, even outside
a Git repository. It stops on conflicting edits, edited files that would be
deleted, or unrecognized demo code. For custom wiring, put marked versions
of the affected files under `keel/features/`, for example
`keel/features/internal/site/site.go.keel`. Use the markers below in Go,
`.env.example` or `README.md`. Custom sites can also use block markers in
`.templ`, CSS and JavaScript templates. Once the site supplies any `.keel`
templates, only those files and their generated outputs are managed. Include
all the wiring needed for the features you intend to change.

### Maintaining the starter

How it is made:

- The blank starter is the files it shares with the example (`blankShared`
  in `devkit/starter.go`) with the files of `example/blank` laid over them,
  at the same paths without the folder's name. A file added to the demo
  site does not reach it unless it is added to `blankShared`.
- `example/blank` is part of the example's module and holds the site with
  every piece in it, so `go run ./cmd/dev test` compiles and tests it with
  everything else.
- What a piece adds to a file is marked there: a line of Go that ends
  `// keel:payments`, or a block between `// keel:payments begin` and
  `// keel:payments end` (in a settings file `# keel:payments begin`, in
  Markdown `<!-- keel:payments begin -->`). An export keeps the marked code
  of the pieces asked for, drops the rest with the imports it leaves
  unused, and takes every marker out. Whole files that belong to a piece
  are listed in `pieceFiles` in `devkit/pieces.go`. A template cannot be
  marked in part, because its generated code would no longer match: give
  the piece a `.templ` file of its own.
- The server command, `example/cmd/server/main.go`, is shared by both
  starters and marks its two optional commands the same way.
- Keel's tests export the blank starter with no pieces, with every piece,
  with each piece alone and with each piece left out, and build every one.

Both starters carry `.claude/skills/keel/SKILL.md`, which tells an agent
such as Claude how a Keel site is laid out, which pieces there are and how
to add a page, a table, an upload, a plan, a job or an admin section. Ask
the agent to build on Keel from inside a site made from a starter and it
follows that file.

## Optional link preloading

Set `p.Preload = true` on the `ui.Page` passed to `ui.Base` for pages that
need preloading. Other pages skip the extension entirely. Choose individual
links by giving them an explicit trigger, as in this dashboard navigation.

```html
<nav hx-boost:inherited="true">
    <a href="/dashboard" hx-preload="mouseover">Overview</a>
    <a href="/projects" hx-preload="mousedown">Projects</a>
    <a href="/reports">Reports</a>
</nav>
```

Overview starts loading on hover, Projects on mouse-down and Reports only
on click. Keel disables automatic preloading of boosted links. Use an
explicit event even for mouse-down. Plain links need `hx-boost` or `hx-get`.
For a working `hx-get` example, see the server-loaded modal in the kitchen
sink. The [htmx extension](https://four.htmx.org/extensions/hx-preload/)
reuses a matching response for up to five seconds by default.

Choose inexpensive, read-only GETs that can safely run even if the visitor
never clicks. Avoid links that consume one-time messages or tokens.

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
- Browser: Keel's component script is tested in a real browser. One test
  starts an installed Chrome or Edge without a window, loads the kitchen
  sink behind the real security headers, and runs the component checks. It
  uses no library and downloads nothing. It is skipped when neither browser
  is found; set `KEEL_TEST_BROWSER` to a browser's path to point it at one.
  The upload dropzone is tested the same way, with 59 checks: the browser
  sends real parts to a stand-in storage server at another address, so the
  browser's cross-site rules are exercised too.
- Storage: the tests run against the folder driver and against a small
  stand-in for R2 that lives in the test and checks every signature. Keel's
  request signing is also checked against Amazon's published examples. To
  run the same driver tests against a real R2 bucket, set the four
  `KEEL_TEST_R2_*` values described in `example\.env.example`; without them
  that one test is skipped. Use a bucket made for testing.

## Switching a local preview to a release

When the version in your site's `go.mod` is available, run
`go mod edit -dropreplace=github.com/freddiehdxd/keel` and `go mod tidy`
in the site folder. Go will resolve the version using your module settings.

## How a site's CSS finds Keel's classes

Tailwind only generates classes it sees in source files, and Keel's components
live wherever Go keeps the module, not in the site's folder. The dev runner
asks Go where Keel is (`go list -m`), and writes a git-ignored file,
`.keel/keel.css`, containing Keel's design tokens and a Tailwind `@source` line
with that absolute path. The site's CSS entry file imports it. This works when
Keel comes from the module cache, from a `replace` line or from a Go workspace.

A site changes Keel's look in one file, `assets/css/theme.css`, by overriding
the `--keel-*` tokens.
