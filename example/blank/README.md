# Keel blank starter

An [MIT-licensed](LICENSE) site built on [Keel](https://github.com/freddiehdxd/keel) with Go,
templ, Tailwind and htmx, with no Node anywhere. Every Keel package is
connected and there is one page: the rest is yours to write. Use it for a
real site, or to move an existing site onto Keel and keep its design.

Connected and ready: accounts (sign-up, log in, two-step login, Google),
the admin panel, background jobs, email through the job queue, file
storage, payments through Stripe, a JSON API with access tokens, languages,
a cookie banner, legal page templates, backups, alerts and metrics, and
everything needed to deploy behind Nginx.

Left for you: the pages, what the site sells, what members can upload and
the site's own tables. There is no demo site to take out first. The
[Keel starter](https://github.com/freddiehdxd/keel-starter) is this with a
demo site built on it: a pricing page, a member dashboard, file and video
uploads. Read it for worked examples of everything below.

## A new site in ten minutes

You need Go, and a Postgres and a Redis to connect to (installed on your
machine, or `docker compose up -d` with the `compose.yaml` here).

1. **Rename the module.** Replace `github.com/freddiehdxd/keel-starter`
   with your site's module path in `go.mod` and in every `.go` and `.templ`
   file (your editor's "replace in files" does it in one step).

2. **Download dependencies.** From the site's folder, run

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

5. **Make it yours.** Set `Name` and the backup folder name `Slug` in
   `internal/site/site.go`, and the names in `cmd/dev/main.go`, `.env` and
   `deploy/deploy.env`. Colours, corners and fonts are tokens in
   `assets/css/theme.css`.

## Where things are

| Path | What it is |
|------|------------|
| `cmd/server` | The site's one binary: `serve`, `migrate`, `check`, `make-admin`, `backup`, `restore-check`. |
| `cmd/dev` | The dev runner: `run`, `build`, `test`, `migrate`, `seed`, `doctor`, `vuln`, `deploy`, `deploy-files`, `cloudflare-ips`. |
| `internal/site/site.go` | Settings, what the site is put together from, the routes, the navigation, the catalog of what is sold, the admin's sections, the background jobs. Start reading here. |
| `internal/site/handlers.go` | The handlers behind the pages, and the development seed. |
| `internal/site/home.templ` | The layout every page sits in, and the home page. |
| `internal/site/legal.templ` | Terms, privacy and refunds: templates with placeholders, not legal advice. |
| `internal/site/messages.go` | The site's own words, per language. |
| `migrations/` | The site's own tables. Keel's packages bring their own. |
| `assets/css/theme.css` | The site's look, as tokens. |
| `deploy/` | Nginx, systemd and the deploy settings. `deploy/README.md` is the server guide. |
| `.env.example` | Every setting, explained. |
| `.claude/skills/keel/` | What an agent such as Claude is told about building on Keel. |

## Adding a page

1. Write the page as a templ component in `internal/site`, in a `.templ`
   file of its own or beside `homePage`.
2. Write its handler in `handlers.go`, like `home`: `a.view` gives the page
   its title and description, `a.show` puts the component inside the site's
   layout.
3. Add the route in `Routes` in `site.go`, next to `r.Get("/", a.home)`. A
   page that needs a login is wrapped in
   `r.With(a.Auth.RequireLogin(authweb.LoginPath))`, and its handler reads
   the account with `auth.CurrentUser(r.Context())`.
4. Add it to the navigation in `frame` in `site.go` and, if search engines
   should find it, to `sitemap` in `handlers.go`.

Every component Keel brings is shown at `/kitchen-sink` while developing.

## Bringing an existing design

Tailwind classes work as they are: paste the markup into a `.templ` file
and the dev runner builds the stylesheet from the classes it finds. Put the
design's colours, radii and fonts into the tokens in `assets/css/theme.css`
so that Keel's own screens (accounts, the admin panel, error pages) follow
it, and its own CSS below them in the same file. Static files go in
`assets/static` and are served under `/static/`.

## What to add next

- **The site's own tables:** add `migrations/0001_name.sql`, then
  `0002_...`. A file that has been applied is never changed.
- **What you sell:** return your plans from `Plans` in `site.go`; the
  comment there shows one. The billing page and the menus follow. To take
  real payments, follow the Stripe steps in `.env.example`.
- **What members can upload:** register kinds in `newFiles` in `site.go`;
  the comment there shows a profile picture.
- **Background work:** `registerJobs` in `site.go` names each job and when
  it runs.
- **The admin panel:** `buildAdmin` in `site.go`. Add a section for
  something the site looks after with `a.Admin.Add`.
- **The API:** the routes under `/api/v1` in `Routes`, and the scopes a
  token can hold in `api.New`.
- **Languages:** the lists in `i18n.New` in `site.go` and the words in
  `messages.go`.
- **The legal pages:** `internal/site/legal.templ`.
- **The first admin on a server:** sign up on the site, then run
  `server make-admin you@example.com` there. The admin panel asks for
  two-step login.

A site that does not need payments, uploads or the API can delete that
block from `site.go`: each one says what it is for.

## Tests

```powershell
go run ./cmd/dev test
```

runs `go vet` and the tests twice: as a production build and as a
development build. They use a real Postgres and Redis (the `KEEL_TEST_*`
settings in `.env`) and never touch the development database.
`internal/site/site_test.go` shows how a test builds the whole site.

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
an upgrade never copies a starter over your site.
