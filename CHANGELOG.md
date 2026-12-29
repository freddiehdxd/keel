# Changelog

All notable changes to Keel are recorded here. Keel follows semantic
versioning. Because many sites depend on it, breaking changes are listed under
their own **Breaking** heading in the release that makes them.

## v0.1.1 (unreleased)

### Breaking

- `admin.Standard.Payments` now accepts a report provider. Passing a
  `*payments.Service` still works. Code that reads the field as a concrete
  service should keep its own pointer. Admin-only sites no longer link
  payment reports or the payment service.

### Added

- Existing sites can run `go run ./cmd/dev features`, `add` and `remove`.
  Both edits support `--dry-run` and check a temporary copy before applying
  changes. Blank sites can change all five pieces. Demo sites can change
  payments, cookies and the API.

- `go run ./cmd/dev starter --blank --with admin,uploads <folder>` exports a
  blank starter: one page, no demo site, the core (accounts, email, jobs,
  languages, alerts, metrics, backups, deployment) and only the pieces
  named: `admin`, `api`, `cookies`, `payments`, `uploads`, or `all`. A piece
  that is left out is not in the site's code, and a site without
  `payments` does not contain Stripe's library. Its files live in
  `example/blank`, with each piece's code marked, and are compiled and
  tested with the example. The export with the demo site still has every
  piece and leaves that folder out.
- The server command says "the commands are listed at the top of
  cmd/server/main.go" for an unknown command, in place of a list.
- Both starters carry `.claude/skills/keel/SKILL.md`, which tells an agent
  such as Claude how to build on Keel: starting a site, pages, forms,
  tables, uploads, payments, jobs, the admin panel, tests and deploys.
- Sites migrating existing accounts can opt into `auth.Options.VerifyLegacyPassword`.
  Prefix each imported hash with `$legacy$`. Keel passes the original encoding and
  submitted password to the site after login limits, then upgrades a match to
  Argon2id before issuing a session or asking for a second factor. Native
  passwords never fall back to this verifier.
- `authweb.Config.ResolveUsername` lets a site accept usernames as well as email
  addresses on the login form. Both identifiers use the same account limits.

- MIT licenses for Keel and the starter, contribution guidelines, issue
  templates and instructions for reporting security problems privately.
- `jobs.EveryAfter` lets interval jobs delay their first run. New backup
  schedules wait 26 hours before checking backup age and testing restores.
- Linux CI installs and requires FFmpeg and the PostgreSQL backup tools.

### Changed (`ui`: fixes from a UX audit of the kitchen sink)

- The highlight in `ui.ThemeSwitch` slides to the selected icon. A `ui.Menu`
  opens from the edge closest to its button, including when it opens above
  the button. Both changes respect reduced motion.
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

### Fixed

- Live reload picks up file changes made while the browser receives the
  initial connection event.
- Error pages fall back to plain text when the layout has no assets,
  avoiding a nil pointer dereference during rendering.
- With reduced motion enabled, closing the cookie banner returns focus to
  the settings button immediately, and theme changes take effect without
  waiting for another frame.
- Development tabs share one live-reload connection per origin in browsers
  with Web Locks and BroadcastChannel. Opening more tabs no longer stalls
  navigation when the HTTP/1.1 connection pool fills up.
- The starter can seed a fresh development database before the CSS build.
- Starter exports default to this release, respect Go's module settings,
  and stop if a migration would be omitted. The exported workflow no
  longer needs a repository token.
- Daily jobs keep their first scheduled time and run on the first poll
  after it passes.
- Deploy uploads the binary the build produced, including on a Linux host
  building for its own architecture.
- Deploy restores the previous release when the service fails to restart
  or fails its readiness check, then checks the restored release.
- Backups and restore checks can run with `DATABASE_MAX_CONNS=1`.
- The starter enforces a 30-minute video limit for free accounts and a
  60-minute limit for Pro accounts.
- Removing an upload from the admin panel also removes its video. The
  starter migration `0003_video_files.sql` removes existing video records
  whose files are already gone.

Sites copied from the starter need to bring over the seed, backup and
video changes and the new migration separately from the Keel module update.

## v0.1.0 (2026-12-29)

The first release included all ten phases.

### Breaking, for anything built on the phase 1 to 4 code

- `auth.Notifier` has four more methods (`TwoFactorEnabled`,
  `TwoFactorDisabled`, `RecoveryCodesRegenerated`, `RecoveryCodeUsed`). A
  site with its own notifier must add them. `authweb.NewNotifier` has them.
- `auth.Session.Pending` is gone: there is no session before the second
  login step. `auth.LoginResult` has `PendingToken` for that step.
- `web.Run` now stops in a different order (it stops accepting, answers what
  it accepted, then shuts down) and uses a socket handed over by systemd
  when there is one. No change is needed in a site.
- The example site's `site.New` no longer starts background work; call
  `App.Start`. `site.Build` returns an error as well. `App.Queue` is gone
  (`App.Mail`, `App.Jobs`).

### Added (phase 10: deployment and the starter)

- `db`: a release now starts on a database that a newer release has
  migrated, so the previous release can be put back after a failed deploy;
  `db.Ahead` lists such migrations. A migration changed or removed in the
  middle of the history is still `ErrChanged`.

- `web.Run`: systemd socket activation (a TCP socket on 127.0.0.1 only), and
  a stop that drops no request it accepted.
- Dev runner: `deploy` (build, upload, back up, migrate, switch, restart,
  check, roll back), `deploy-files`, `cloudflare-ips`, and, in Keel's own
  repository, `starter`, which exports `example/` as the standalone
  `keel-starter` site.
- Example site: `deploy/` with the Nginx files, the systemd service and
  socket units, the sudoers file and the server guide; a README for starting
  a new site; a CI workflow for the starter.

### Added (phase 9: ops, languages, legal, API)

- `ops`: `Backups` (`Run`, `RestoreCheck`, `Latest`, `List`, `Age`),
  `CheckBackupAge`, `Alerter`, `Metrics`, `PoolGauges`, `BackupGauges`.
  Table `keel.backups` (migration source `keel/ops`). `web.RecoverWith`.
- `i18n`: `Bundle` (`Localize`, `PathFor`, `Alternates`, `Page`, `Sitemap`,
  `Suggest`), `Path`, `Switcher`, `Hint`, and formatting (`Date`, `Number`,
  `Money`, `Duration`). `seo.Meta.Alternates`. Spanish catalogs for `ui`,
  `authweb`, `storageweb`, `apiweb`, `paymentsweb` and `legal`.
- `legal`: `Consents` (`Banner`, `Middleware`, `Handler`), `Allowed`,
  `Script`, `When`, `SettingsLink`, `LastUpdated`, and the `<keel-consent>`
  script.
- `api`: `Service` (`Create`, `List`, `Revoke`, `RevokeAll`, `Cleanup`,
  `Authenticate`, `Limit`), `RequireScope`, `TokenFrom`, the JSON helpers
  and `ErrorPages`. Table `keel.api_tokens` (migration source `keel/api`).
  `apiweb`: the token page. `auth.WithUser`.
  `storageweb.Config.NoDisk`.
- Settings: `BACKUP_R2_BUCKET` and the other `BACKUP_` settings,
  `PG_DUMP_PATH`, `PG_RESTORE_PATH`, `ALERT_EMAIL`, `ALERT_WEBHOOK_URL`,
  `ALERT_WEBHOOK_SECRET`, `METRICS_TOKEN`.

### Added (phase 8: access for a fixed time)

- `payments.Service.Reminders` and `paymentsweb.SendReminders`: reminder
  emails a week before, a day before and after the end of access that was
  bought for a fixed time. There is no second payment provider; the
  `Provider` interface is where one would plug in.

### Added (phase 7: two-step login and the admin panel)

- `auth`: two-step login (`SetUpTwoFactor`, `ConfirmTwoFactor`,
  `TurnOffTwoFactor`, `NewRecoveryCodes`, `CompleteLogin`), the operator
  functions (`UserByID`, `SetRole`, `Suspend`, `Unsuspend`, `DeleteUser`,
  `SendPasswordReset`, `SessionsOf`, `EndSessionsOf`, `DisableTwoFactor`,
  `GrantAdmin`, `AsOperator`), acting as an account (`StartActing`,
  `StopActing`, `IsActing`, `RefuseActing`), and the middleware
  `RequireTwoFactor` and `RequireFresh`. Tables `keel.two_factor` and
  `keel.recovery_codes`. Setting `AUTH_SECRET_KEY`.
- `authweb`: the second login step and the two-step section of the account
  page.
- `settings`: `Store` and `Maintenance`. Table `keel.settings`.
- `admin`: `Admin` (`Add`, `AddPage`, `AddStandard`, `Mount`, `Record`,
  `Acting`), `Resource`, `Table`, `SQL`, `SQLRecord`, `Chart`, `Stats`,
  `ActingBar`. Tables `keel.admin_audit` and `keel.upload_reviews`
  (migration source `keel/admin`).

### Added (phase 6: payments)

- `payments`: `Plan`, `Price`, `Provider`, the neutral events, and `Service`
  (`Entitled`, `Entitlements`, `Subscription`, `Payments`, `Standings`,
  `Checkout`, `Portal`, `HandleWebhook`, `Apply`, `Grant`, `Revoke`,
  `DeleteOwner`, `PruneEvents`). Migration source `keel/payments`.
- `payments/stripe`: the Stripe provider, and `stripefake`, a stand-in for
  Stripe's API for tests. New dependency: `github.com/stripe/stripe-go/v87`.
- `paymentsweb`: `Mount`, `Pricing`, `PricingFor`, and receipts.
- Settings: `STRIPE_SECRET_KEY`, `STRIPE_WEBHOOK_SECRET`.

### Changed (after the review of phase 5)

- `jobs`: an attempt's result names its attempt, an attempt never outlives
  the time limit stored with its job, failure text is always storable,
  `Drain` claims one job at a time, `Retry` returns `ErrKeyTaken` when the
  job's key is in use, and `Wake` exists for jobs written in a transaction.
- `mail/outbox`: the log knows its job and corrects itself when a job ends
  without delivering (a second migration adds `keel.mail_log.job_id`).
- `media`: `Find` reports an ffmpeg build without the needed encoders; only
  the input's fault is `ErrUnreadable`; ffmpeg gets a minimal environment.

### Added (phase 5: background jobs, queued mail and video)

- `jobs`: a job queue in Postgres. `Queue` (`Register`, `Enqueue`,
  `Schedule`, `Run`, `Drain`, `Stats`, `List`, `Get`, `Retry`, `Discard`,
  `Clean`), `Kind`, `Pools`, the options `In`, `At` and `Unique`, the
  schedules `Every` and `Daily`, and `Permanent`. Tables `keel.jobs` and
  `keel.job_schedules` (migration source `keel/jobs`).
- `mail/outbox`: a `mail.Sender` that sends through the job queue, and the
  mail log (`Log`, `Clean`). Table `keel.mail_log` (migration source
  `keel/outbox`).
- `media`: `Find`, `Tools.Probe`, `Tools.Poster` and `Tools.Transcode`, which
  run ffmpeg and ffprobe. Settings `FFMPEG_PATH` and `FFPROBE_PATH`.
- `storage`: `Service.Download` and `Service.Attach`, so background work can
  read a stored file and attach files made from it; `Options.HTTPClient`.
- `auth`: `Service.Cleanup`.
- `mail`: `Reason`.
- The dev runner's `doctor` command says whether ffmpeg was found.
- Example site: a videos page whose uploads are processed by a job, all mail
  sent through the job queue, and the cleanup of uploads, account records
  and the mail log run as scheduled jobs.

### Changed (phase 5)

- Example site: `site.Build` puts the site together from already opened
  parts (`site.Parts`), which is what tests use; `site.New` fills the parts
  in from the settings. `App.Start` begins the background workers.
  `App.Queue` (the in-memory mail queue) is gone; `App.Mail` and `App.Jobs`
  replace it.

### Optional link preloading

- `ui.Page.Preload` loads the vendored htmx preload extension on selected
  pages. Choose individual links and GET controls with `hx-preload`.
  The default page loads no extra JavaScript.

### Added (phase 4: file storage and the upload dropzone)

- `storage`: uploads straight from the browser to Cloudflare R2 in parts,
  with resume; `Service` (`Register`, `Begin`, `PartLinks`, `Complete`,
  `Status`, `Cancel`, `File`, `FilesOf`, `URL`, `Delete`, `DeleteOwner`,
  `Sweep`, `Run`), `Kind`, `Variant`, type detection (`Detect`, `Images`,
  `Video`, `PDF`), image resizing, and `Check`. Tables `keel.files`,
  `keel.file_variants` and `keel.file_owners_gone` (migration source
  `keel/storage`).
- `storage`: two drivers behind `Driver`: `R2`, Keel's own S3 client, and
  `Disk`, a folder for development and tests. `storage/s3fake` is a stand-in
  S3 server for tests.
- `storageweb`: the JSON upload endpoints (`Mount`) and the `Dropzone`
  component with its script, `<keel-upload>`.
- `web.SecurityOptions`: `MediaSources` and `LocalPreviews`. The policy now
  always has `media-src 'self'`.
- `ui`: `ButtonClass`, the icons `upload`, `file`, `pause`, `play`, `retry`
  and `trash`, and styles for a progress bar.
- `keeltest`: `Browser`, `StartBrowser` and `BrowserRun.AwaitReport`, shared
  by the two real-browser tests.
- Settings: `STORAGE_DRIVER`, `STORAGE_DIR`, `R2_ENDPOINT`,
  `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`, `R2_BUCKET`, `R2_PUBLIC_BUCKET`,
  `R2_PUBLIC_URL`.
- Example site: a members' files page with a profile picture and a file
  list, and the `check-storage` command.
- `devkit`: `go run ./cmd/dev check-storage` runs a site's storage check
  with the settings from `.env`.
- Dependency: `golang.org/x/image` v0.49.0.

### Changed (phase 4)

- A site that uses `storage` must list `storage.Migrations` among its
  migration sources, add `storageweb.Assets` to its asset layers, and pass
  `Files.Policy()` to `web.SecureHeaders`. A production build of such a site
  needs the four `R2_*` settings to start.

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
