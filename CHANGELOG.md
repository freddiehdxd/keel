# Changelog

All notable changes to Keel are recorded here. Keel follows semantic
versioning. Because many sites depend on it, breaking changes are listed under
their own **Breaking** heading in the release that makes them.

Until `v0.1.0` is tagged at the end of phase 10, anything may change.

## Unreleased

### Changed (`ui`: fixes from a UX audit of the kitchen sink)

- A request that gets no answer (a lost connection, a timeout) now shows an
  error toast; before, it failed without a word. The text is the new message
  `ui.error.network`, which a site with its own language must translate.
- `ui.ConfirmDanger` and `ui.HXConfirmDanger` ask a destructive question on a
  red button that names the action ("Remove") in place of "Continue".
  `ui.Confirm` and a bare `hx-confirm` are unchanged.
- `FieldProps`, `TextareaProps` and `SelectProps` gained `Disabled`, and a
  disabled control has its own look. `TextareaProps` gained `MaxLength`.
- **Visible change:** buttons, link buttons, icon buttons, menu items,
  pagination links, tabs and a toast's dismiss button are at least 44px
  high (buttons were 40px); text fields and selects are 48px.
- **Visible change:** `ui.TextLink` is underlined at rest, not only on hover.
- A loading `ui.Button` keeps its width: the spinner lies over the label,
  which is now inside `<span class="keel-label">`.
- `ui/kitchensink`: a row of section links on a narrow window; a swatch for
  every colour token, checked by a test; a "Shape, depth and motion"
  section; examples of a disabled field and of a request that gets no
  answer.

### Added (phase 3: components, SEO and the kitchen sink)

- `ui`: `Textarea`, `Select`, `RadioGroup`, a loading state for `Button`,
  `Spinner`, `Badge`, `AlertTitled` and the warning kind, `Flashes`,
  `EmptyState`, `ErrorPage`, `ErrorPages`, `ErrorFor`, `Modal`, `Menu`,
  `Confirm`, `Tabs`, `NavTabs`, `Breadcrumbs`, `Table`, `SortTh`,
  `Pagination`, `Pager`, `Sort`, `URLWith`, `Navbar`, `Footer`,
  `PageHeader`, `Shell`, `ThemeSwitch` and `Icon`.
- `ui`: one hand-written script, `keel.js`, behind the modal, menu, tabs,
  toasts, confirm dialog and theme switch, and `theme.js`, which applies the
  visitor's theme before the page is painted. `ui.Base` loads both and
  renders the toast region and the confirm dialog on every page.
- `ui`: each colour token is written once with `light-dark()`;
  `data-theme="light"` or `"dark"` forces a form on any element. New tokens:
  `control-line`, `warning`, `warning-surface`, `warning-line`, `overlay`,
  `shadow-pop`, `duration-fast`, `duration-base`, `ease-out`. A test checks
  contrast in both forms.
- `seo`: `Meta`, `Head`, `Site`, JSON-LD builders, `SitemapHandler`,
  `RobotsHandler`, and the optional `SITE_NOINDEX` setting.
- `web`: `Errors`, `Error` and `ErrorPages` (one way to answer every
  refusal); `Flash`, `Notify` and `TakeFlash` (one-time messages).
- `ui/kitchensink`: the `/kitchen-sink` development page, and a test that
  runs the components in an installed Chrome or Edge.

### Changed in phase 3

- **Breaking:** `ui.Page` embeds `seo.Meta`. `p.Title`, `p.Description` and
  `p.NoIndex` still read and assign, but a literal is now
  `ui.Page{Meta: seo.Meta{Title: "…"}, …}`.
- **Breaking:** `web.Recover(log)` no longer takes a page; it answers through
  `web.Error`. `ratelimit.TooMany` and `ratelimit.Unavailable` take the
  request as well.
- **Breaking:** the account screens show what happened through the flash
  cookie; the `?notice=` parameter is gone. `authweb.Mount` wraps its routes
  in `web.Flash`; a site mounts `web.Flash` itself to show messages on its
  own pages.
- **Breaking:** `/dev/looks`, `authweb.MountLooks` and `authweb.LooksPath`
  are removed; use `kitchensink.Mount` and `kitchensink.Path`.
- **Breaking:** the middleware order changed. Mount `web.Errors` first and
  `web.SecureHeaders` before `web.Recover`: Errors, RequestID, ClientIP,
  LogRequests, SecureHeaders, Recover, CSRF, RequireHost, Flash. With Recover
  outside SecureHeaders the page a panic produces has no nonce and its
  scripts are blocked.
- **Breaking for themes:** tokens are `light-dark(light, dark)` values, so a
  theme overrides a colour once instead of in two blocks. Inputs and
  secondary buttons use the new `control-line` token (3:1 against the page).
  The light value of `ink-faint` is darker.
- Every htmx request that fails gets a toast and no swap, boosted requests
  included; `web.Notify` on any htmx request that stays on the page is a
  toast. Only a restore from history gets a page.
- A response that carries a one-time message is forced to `no-store`, even if
  the handler called `cloudflare.CachePublic`.
- Refusals from the cross-origin check, the host check, the rate limiter, the
  role check and panic recovery now share one sentence per status; with
  `web.Errors` mounted they are pages in the site's look.
- `authweb.Config` gained `Layout`, which puts the account screen inside the
  site's own frame. Ending a session asks first.
- Browsers older than spring 2024 (before Chrome 123, Firefox 125, Safari
  17.5) are no longer supported.
- `keeltest`: `KEEL_TEST_REQUIRE` accepts `browser`.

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
