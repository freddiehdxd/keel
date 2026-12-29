---
name: keel
description: Use when building, changing or deploying a site on Keel, the Go kit with templ, Tailwind and htmx. Covers starting a site, pages, forms, tables, uploads, payments, jobs, admin, tests, deploys.
---

# Building a site on Keel

Keel is a Go web kit: server-rendered HTML with templ, styled by Tailwind
(the standalone binary), made interactive by htmx. A site is one Go binary
with its assets and migrations embedded, behind Nginx, with PostgreSQL and
Redis. There is no Node and no npm. Keel is the module
`github.com/freddiehdxd/keel`; a site is its own module that requires it.

If this folder has `cmd/dev/main.go` calling `devkit.Main`, it is already a
Keel site: skip to "Commands".

## Starting a new site

1. Keel is a private module. Let Go and git read it:
   `go env -w GOPRIVATE=github.com/freddiehdxd/*` and `gh auth setup-git`.
2. Export a starter from the root of a Keel Git checkout, into a new or
   empty folder:
   - `go run ./cmd/dev starter --blank --with admin,uploads ../my-site`:
     one page, no demo pages, the core (accounts, email, background jobs,
     languages, alerts, metrics, backups, deployment) and only the pieces
     named after `--with`. Use this for a real site, and when migrating an
     existing site and keeping its design. The pieces:
     - `admin`: the admin panel, its settings page and maintenance mode.
     - `api`: the JSON API and personal access tokens.
     - `cookies`: the cookie consent banner.
     - `payments`: plans, checkout and the billing page, through Stripe.
     - `uploads`: file uploads from the browser to storage.

     `--with all` takes every piece; no `--with` takes none. Ask which the
     site needs and leave the rest out: a piece that is left out is not in
     the site's code. Do not add a piece "in case".
   - `go run ./cmd/dev starter ../my-site`: the demo site (projects, files,
     videos, pricing); the `keel-starter` template repository is this
     export. Read it for working examples; do not base a real site on it.
   - The export ends with `go mod tidy`, which fetches the Keel release
     named by `--version` (it has a default). If that release is not
     published yet, add `--tidy=false`, then in the new folder run
     `go mod edit -replace=github.com/freddiehdxd/keel=<path to keel>` (or
     `go get github.com/freddiehdxd/keel@main`) and `go mod tidy`.
3. Rename: replace `github.com/freddiehdxd/keel-starter` with the site's
   module path in `go.mod` and every `.go` and `.templ` file (generated
   `*_templ.go` included). Set `Name` and `Slug` in `internal/site/site.go`
   and `devkit.Site{Name: ...}` in `cmd/dev/main.go`.
4. Copy `.env.example` to `.env`. Set `DATABASE_URL`,
   `KEEL_TEST_DATABASE_URL` and a `REDIS_KEY_PREFIX` no other site on that
   Redis uses. The rest has defaults that work on a developer's machine.
5. From the site's root: `go run ./cmd/dev doctor`, then `migrate`, `seed`,
   `run`. The site is at http://127.0.0.1:8080. `seed` makes an admin;
   its login is `DevEmail` / `DevPassword` in `internal/site/handlers.go`.

## Commands

Run from the site's root folder (the one with `go.mod`), as
`go run ./cmd/dev <command>`.

| Command | What it does |
|---------|--------------|
| `run` | Start with live reload: editing a `.templ`, `.go` or `.css` file rebuilds and reloads the browser. |
| `generate` | Regenerate templ code and CSS. |
| `features` | List enabled and disabled starter features. |
| `add`, `remove` | Change features on an existing site. Preview with `remove payments --dry-run`. |
| `test` | `go vet` and the tests, twice: production build, then development build. Extra arguments go to `go test`. |
| `build` | One production binary in `bin/`. `--os linux --arch amd64` cross-compiles. |
| `migrate`, `seed` | Apply database migrations; load development data. |
| `doctor` | Check this machine and print the fix for each problem. Run it first when something does not start. |
| `vuln` | govulncheck over the code and its dependencies. |
| `check-storage` | Try the configured file storage and its CORS rule. |
| `deploy-files`, `deploy` | Write the server files into `deploy/out/`; build, upload, back up, migrate and restart. |

Development builds only: `/kitchen-sink` shows every component in every
state, `/dev/mail` every email the site would have sent (none is sent).

## Where things are

| Path | What it is |
|------|------------|
| `internal/site/site.go` | Start here: `Config`/`LoadConfig` (settings), `Build` (what the site is made of), `Routes`, `frame` (navigation, footer), `Plans`, `newFiles`, `registerJobs`, `buildAdmin`, `page`, `view`. |
| `internal/site/handlers.go` | Handlers, `sitemap`, `Seed`. |
| `internal/site/*.templ` | Pages. `home.templ` holds `layout`, the document around every page. `*_templ.go` is generated from them and committed. |
| `internal/site/messages.go` | The site's words, per language. |
| `assets/css/` | `site.css` is the Tailwind entry file, `theme.css` the site's look. |
| `assets/static/` | Static files, embedded in the binary, served under `/static/`. |
| `migrations/` | The site's tables: `NNNN_name.sql`, the first is `0001`. |
| `cmd/server` | The binary: `serve`, `migrate`, `check`, `check-storage`, `make-admin`, `backup`, `restore-check`. |
| `cmd/dev`, `deploy/` | The dev runner; the server files and `deploy/README.md`, the server guide. |

A site made with `--blank` has only the pieces it was exported with. If
`site.go` has no `a.Pay`, `a.Files`, `a.Tokens`, `a.Admin` or `a.Consents`,
that piece (payments, uploads, api, admin, cookies) is not there. To add it,
export a second blank starter into a scratch folder with the pieces the
site has now plus the new one, export another with only the pieces it has
now, and bring the difference between the two into the site (`git diff
--no-index` shows it). Almost all of it is in `internal/site/site.go`. Do
not write a piece's wiring from memory.

To learn a Keel package, run `go doc github.com/freddiehdxd/keel/<package>`
or read its source at `go list -m -f '{{.Dir}}' github.com/freddiehdxd/keel`.
`.env.example` explains every setting.

## Add a page

1. A templ component in `internal/site/<name>.templ`:

   ```
   package site

   import "github.com/freddiehdxd/keel/ui"

   templ aboutPage() {
       <article class="mx-auto flex max-w-2xl flex-col gap-8">
           @ui.PageHeader("About", "One line under the heading.")
       </article>
   }
   ```

2. A handler in `handlers.go`. `a.view` sets the title and description,
   `a.show` puts the component inside the site's layout:

   ```go
   func (a *App) about(w http.ResponseWriter, r *http.Request) {
       p := a.view(w, r, "About - "+Name, "One sentence for search engines.")
       a.show(w, r, p, aboutPage())
   }
   ```

3. A route in `Routes`, next to `r.Get("/", a.home)` (inside the group that
   uses `a.Auth.LoadUser`): `r.Get("/about", a.about)`.
4. Navigation: add `link("site.nav.about", "/about")` to `links` in `frame`,
   and `"site.nav.about": "About"` to `messages.go`.
5. A public page also goes in `sitemap` in `handlers.go`: `{Path: "/about"}`.
6. `go run ./cmd/dev generate` (the running dev server does it by itself),
   then a test.

Write every link, form action and redirect to a page of the site as
`i18n.Path(ctx, "/about")`. Refuse a request with `web.Error(w, r, status)`:
it answers with the site's error page, or a toast on an htmx request.

## A page that needs a login

```go
r.With(a.Auth.RequireLogin(authweb.LoginPath)).Get("/dashboard", a.dashboard)
```

or `r.Use(a.Auth.RequireLogin(authweb.LoginPath))` in an `r.Group`. In the
handler `auth.CurrentUser(r.Context())` is the account (`ID`, `Email`,
`Role`); on other routes it can be nil. Set `p.NoIndex = true`.
`auth.RequireRole(auth.RoleAdmin)` limits a route to admins. Sign-up, login,
password reset, two-step login, sessions and account deletion exist already
(`authweb.Mount`): do not rebuild them. Every query for a member's data
names the owner (`where owner_id = $1`); answer 404 for someone else's row.

## Forms

```
<form method="post" action={ templ.URL(i18n.Path(ctx, "/things")) } class="flex flex-col gap-5">
    @ui.Field(ui.FieldProps{Name: "name", Label: "Name", Value: v.Name, Error: v.NameError, Required: true})
    @ui.Button(ui.ButtonProps{}) {
        Save
    }
</form>
```

- No token field. `web.CSRF` (already in `Routes`) refuses a POST, PUT,
  PATCH or DELETE that comes from another site. GET is always let through,
  so a GET handler must never change anything.
- Read with `r.PostFormValue` and validate on the server. On a problem
  render the form again with status 422 and the message in the field's
  `Error`. On success:

  ```go
  web.Notify(w, r, web.KindSuccess, "Saved.")
  http.Redirect(w, r, i18n.Path(r.Context(), "/things"), http.StatusSeeOther)
  ```

  Kinds: `web.KindNotice`, `KindSuccess`, `KindWarning`, `KindError`. The
  message shows on the next page, or at once as a toast on an htmx request.
- Other controls: `ui.Textarea`, `ui.Select`, `ui.Checkbox`,
  `ui.RadioGroup`. Before something destructive, spread
  `ui.ConfirmDanger("Delete this?", "Delete")...` on the form.

## htmx

htmx is vendored at version 4 and loaded by `ui.Base`. Put its attributes on
elements, or in `Attrs` on a `ui` component:

```
@ui.Button(ui.ButtonProps{Type: "button", Loading: true, Attrs: templ.Attributes{
    "hx-get": "/fragments/thing", "hx-target": "#thing", "hx-swap": "innerHTML", "hx-disable": "this",
}}) {
    Load
}
```

A fragment handler calls `web.VaryHTMX(w)`, redirects a visitor who opened
the address directly (`if !web.IsHTMX(r)`), and writes the component with
`a.render(w, r, fragment(d))`. `web.HXRedirect`, `web.HXRefresh` and
`web.HXTrigger` set htmx's response headers. In htmx 4 children inherit an
attribute only when it is written with `:inherited`
(`hx-boost:inherited="true"`). Check `/kitchen-sink` for a working example
before using an attribute from older htmx documentation.

## What the browser is allowed to do

Every page is under a strict Content Security Policy, in development too:

- No inline `style="..."` and no `<style>` blocks: use Tailwind classes or a
  class in `assets/css/theme.css`.
- A `<script>` needs the request's nonce (`nonce={ web.Nonce(ctx) }`) and
  comes from the site: put the file in `assets/static/` and reference it by
  `a.Assets.Path("name.js")`. No CDN script tags.
- Styles, fonts, images, video and connections come from the site itself.
  For an outside origin the site really needs (an image or video host, an
  embedded player) add its plain `https://host` to `ImageSources`,
  `MediaSources`, `ConnectSources` or `FrameSources` of the
  `web.SecurityOptions` in `Routes`. Fonts go in `assets/static/fonts/`.

## The look

- Keel's components take every colour, radius and shadow from `--keel-*`
  tokens. Override them in `assets/css/theme.css` and nowhere else; write a
  colour once for both themes as `light-dark(light, dark)`. `/kitchen-sink`
  shows every component following.
- The tokens are Tailwind utilities too: `bg-surface`, `bg-surface-raised`,
  `text-ink`, `text-ink-muted`, `border-line`, `bg-accent`,
  `rounded-control`, `rounded-card`, `shadow-card`.
- Tailwind is version 4, run by the dev runner. It finds the classes in
  `.templ` files by itself. There is no `tailwind.config.js`: configuration
  is CSS, in `theme.css`.
- In templates reference static files through `a.Assets.Path(name)`.
- Migrating an existing Tailwind design: keep its markup and classes, turn
  each page into a templ component, move custom CSS and the old config's
  theme values into `theme.css`, bring fonts, images and scripts into
  `assets/static/`, and replace inline styles and inline scripts. The
  account screens, the admin panel and the error pages come from Keel and
  follow the tokens.

## A table of the site's own

Add `migrations/NNNN_name.sql`, numbered above every existing file (name in
lower-case letters, digits, underscores), then `go run ./cmd/dev migrate`:

```sql
create table things (
    id uuid primary key default gen_random_uuid(),
    owner_id bigint not null references keel.users(id) on delete cascade,
    name text not null check (length(name) between 1 and 100),
    created_at timestamptz not null default now()
);
```

- An applied file is permanent: its checksum is recorded, and a changed or
  removed file stops every later migrate. To change the schema add a file.
- Each file runs in its own transaction: no BEGIN or COMMIT in it. Start a
  file with `-- keel:no-transaction` for a statement that cannot run in one.
- Keel's packages keep their tables in the schema `keel` (accounts are
  `keel.users`) with their own migrations; the site's are in `public`. Never
  alter a `keel.*` table. The server will not start with a migration waiting.
- Query with `a.Pool` (a pgx pool) and `$1` parameters, never SQL built from
  a visitor's text.
- An account's rows go when the account is deleted: `on delete cascade`, or
  for anything more a hook in `Build`:

  ```go
  a.Auth.OnDelete(func(ctx context.Context, tx pgx.Tx, userID int64) error {
      _, err := tx.Exec(ctx, `delete from things where owner_id = $1`, userID)
      return err
  })
  ```

- A site that moves to Keel with a database it already has keeps its tables:
  write no migrations for tables that exist. For imported accounts see
  `auth.Options.VerifyLegacyPassword` and `authweb.Config.ResolveUsername`.

## Uploads

Needs the `uploads` piece. Declare each kind in `newFiles`, and put a
dropzone on a page:

```go
files.Register(storage.Kind{
    Name: "avatar", MaxSize: 5 << 20, Types: storage.Images,
    Variants:     []storage.Variant{{Name: "small", Width: 64, Height: 64, Fit: storage.Cover}},
    DropOriginal: true,
})
```

```
@storageweb.Dropzone(storageweb.DropzoneProps{Files: a.Files, Kind: "avatar", Assets: a.Assets})
```

The file goes from the browser straight to storage and the server checks it
before it counts. The element fires `keel:uploaded` when a file is ready:
reload a list with `hx-trigger="keel:uploaded from:body"`. List with
`a.Files.FilesOf(ctx, ownerID, kind, limit, offset)`, link with
`a.Files.URL(&f, storage.URLOptions{Variant: "small"})` (a signed link: mark
the page `Cache-Control: no-store`), remove with `a.Files.Delete(ctx, f.ID)`.
`Kind.OnComplete` can run twice: make it safe to repeat. Other types:
`storage.Video`, `storage.PDF`. Development keeps files in `.keel/storage`;
a server needs the `R2_` settings.

## Payments

Needs the `payments` piece. What the site sells is `Plans` in `site.go`:

```go
return []payments.Plan{{
    ID: "pro", Name: "Pro", Description: "For people who use this every day.",
    Features: []string{"Everything in the free plan"},
    Grants:   []string{"pro"},
    Prices: []payments.Price{
        {ID: "pro-monthly", Amount: 900, Currency: "usd", Every: payments.Month,
            Refs: map[string]string{stripe.Name: priceID}},
        {ID: "pro-30d", Amount: 1200, Currency: "usd", Period: 30 * 24 * time.Hour},
    },
}}
```

- `Amount` is in minor units (cents). `Every` makes a subscription, `Period`
  prepaid time, neither a one-time purchase. A subscription needs Stripe's
  id for the price (`price_...`): read it in `LoadConfig` with
  `l.String("STRIPE_PRICE_PRO_MONTHLY", config.Optional())` and pass it in.
  Never reuse a price id for something else.
- The rest of the site asks: `ok, err := a.Pay.Entitled(ctx, user.ID, "pro")`.
- A pricing page shows `@paymentsweb.Pricing(p)` with
  `p := paymentsweb.PricingFor(r, a.Pay, "")` and is marked
  `Cache-Control: no-store`. The billing page, checkout and the webhook
  route come from `paymentsweb.Mount`.
- Settings: `STRIPE_SECRET_KEY`, `STRIPE_WEBHOOK_SECRET`; Stripe's webhooks
  go to `/webhooks/stripe`. `.env.example` has the steps for Stripe's test
  mode. A live key is refused in development and test.

## Background jobs

In `registerJobs`:

```go
q.Register("report.build", a.buildReport, jobs.Kind{Timeout: 10 * time.Minute, MaxAttempts: 3})
q.Schedule("nightly-report", jobs.Daily(4, 30), "report.build", nil)
```

```go
func (a *App) buildReport(ctx context.Context, j *jobs.Job) error {
    var p reportJob
    if err := j.Decode(&p); err != nil {
        return jobs.Permanent(err)
    }
    // do the work
    return nil
}
```

Write a job with `a.Jobs.Enqueue(ctx, "report.build", reportJob{ID: id},
jobs.In(tx), jobs.Unique("report:"+id))`; `jobs.In(tx)` writes it in the
transaction of the change that needs it. A job runs at least once and can
run twice: a second run must do no harm. Return `jobs.Permanent(err)` when
trying again cannot help. Keep secrets and personal data out of returned
errors: they are stored. Slow work gets its own queue: set `Kind.Queue` and
add the queue to `pools` and to the list in `jobGauges`. Schedules:
`jobs.Every`, `jobs.EveryAfter`, `jobs.Daily`. Mail already goes through the
queue (`a.Mail`). In a test run what is due with `app.Jobs.Drain(ctx)`.

## A section of the admin panel

Needs the `admin` piece. In `buildAdmin`, after `AddStandard`:

```go
things := admin.Table{
    From: "things t left join keel.users u on u.id = t.owner_id", ID: "t.id",
    Columns: map[string]string{"name": "t.name", "owner": "coalesce(u.email, '')", "added": admin.TimeExpr("t.created_at")},
    Search:  []string{"t.name", "u.email"},
    Sorts:   map[string]string{"added": "t.created_at"},
}
columns := []admin.Column{
    {Key: "name", Label: "Name", Sort: true},
    {Key: "owner", Label: "Owner"},
    {Key: "added", Label: "Added", Kind: admin.CellTime, Sort: true},
}
a.Admin.Add(admin.Resource{
    Slug: "things", Title: "Things", Group: admin.GroupContent,
    Searchable: true, Columns: columns,
    List: admin.SQL(a.Pool, things),
    Get:  admin.SQLRecord(a.Pool, things, "name", columns[1:]...),
})
```

`Actions` adds buttons: each `admin.Action` has `Key`, `Label`, optional
`Danger`, `Bulk`, `Confirm`, and
`Run func(ctx, r, ids []string, input string) (message string, err error)`.
The panel adds search, sorting, pages, CSV export and the audit record of
every action, and protects itself (admins only, two-step login). Do not
build a separate admin area. The first admin on a server is made with
`server make-admin <email>`; in development the seed makes one.

## The JSON API

Needs the `api` piece. Add endpoints inside `r.Route("/api/v1", ...)` in
`Routes`. They are reached
with a personal access token only, never a session cookie;
`auth.CurrentUser` is the token's account. Answer with
`api.JSON(w, status, v)` and `api.Error(w, r, status, code, message)`; read
a body with `api.Decode(w, r, &v, maxBytes)`, which answers the request
itself and returns false on a bad body. To limit what a token may do, name a
scope in `api.New` in `Build` (`api.Scope{Name: "things:write", Description:
"Add things"}`) and guard the route with `api.RequireScope("things:write")`.

## Languages

The language is in the address: `/es/about` is Spanish, the default language
has no prefix. To add one, add its tag to `Languages`, `Names` and `Locales`
of `i18n.New` in `Build` and register its words in `messages.go` with
`ui.Register("es", map[string]string{...})` under the same keys; the
language switcher then shows by itself. Show text with `ui.T(ctx, "key")`.
Text with no translation shows in English. Keel's own screens come in
English and Spanish. Format with `i18n.Date`, `i18n.ShortDate`,
`i18n.Number`, `i18n.Money`.

## Tests

```
go run ./cmd/dev test
go run ./cmd/dev test -run TestAboutPage ./internal/site/
```

- The tests use a real Postgres and Redis (`KEEL_TEST_DATABASE_URL`,
  `KEEL_TEST_REDIS_URL` in `.env`), never the development database. Under
  this command a test that needs them fails when they are not configured.
- Everything runs twice, as a production build and with `-tags keeldev`.
  Both must pass.
- The site's tests have a `newApp(t)` helper that builds the whole site from
  stand-ins (`keeltest.NewDB(t, Migrations()...)`, `keeltest.NewRedis(t)`, a
  folder for files, mail that goes nowhere) and returns `app.Routes()`. Send
  it a request with `httptest` and read the answer. Make an account with
  `app.Auth.CreateVerifiedUser`.
- Test each page and each rule that protects data: someone else's row is not
  found, a logged-out visitor is sent to log in.

## Deploying

`deploy/README.md` is the whole guide. Follow it; do not improvise.

1. Copy `deploy/deploy.env.example` to `deploy/deploy.env` (the site's short
   name, domain, port, SSH login). `go run ./cmd/dev deploy-files` writes
   the Nginx, systemd and sudoers files into `deploy/out/`.
2. Once on the server: the site's user, folders, database role, and its
   settings in `/etc/<site>/env`, with the commands the guide gives.
3. `go run ./cmd/dev deploy`. It backs the database up before it migrates
   and stops if the backup fails; a first deploy with no backups set up
   needs `--skip-backup`. A release that is not ready in 30 seconds is
   replaced by the previous one.
4. After the first deploy, sign up on the site, then run
   `server make-admin <email>` on the server the way the guide shows.

Migrations only go forward and are not undone by going back a release.
Write them so the previous release still runs on the migrated database: add
in one release, remove in a later one.

## Rules

- No Node, no npm, no JavaScript build step.
- Do not add a Go module without the owner's yes; Keel's approved list is
  its `DEPENDENCIES.md`.
- Never edit `*_templ.go` by hand. Edit the `.templ` file, run
  `go run ./cmd/dev generate`, commit both.
- Never change or delete an applied migration. Add a new one.
- Development-only code goes behind the `keeldev` build tag or
  `devmode.Enabled(a.Env)`; a production build must not contain it.
- Secrets live in `.env` on a developer's machine and `/etc/<site>/env` on a
  server. Never commit them, print them or put them in an error.
- A GET never changes anything. Every write is scoped to its owner.
- Stay inside the Content Security Policy; do not loosen it.
- What is specific to this site stays in the site. Behaviour every site
  should have belongs in Keel: say so; do not copy it between sites, and do
  not edit Keel from inside a site.
- Upgrading Keel: `go get github.com/freddiehdxd/keel@latest`, read Keel's
  `CHANGELOG.md` for breaking changes, then migrate and run the tests.
- Run `go run ./cmd/dev test` before saying something works, and say which
  checks you ran and which you could not.
