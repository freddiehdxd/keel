# Phases 5 to 10: design

**Status:** written on 2026-12-29 for an unattended overnight build. The owner
asked for phases 5 to 10 to be built back to back without a review stop
between them, so this one document replaces the six separate design
approvals. Every choice that would normally be the owner's is listed under
"Calls made for the owner" at the end, each with what it costs to change.

The owner's build brief governs, with one change the owner made on
2026-12-29: **the Coinplexo payment provider is dropped.** Keel does not
integrate with Coinplexo at all. Phase 8 is therefore only prepaid periods
and their reminder emails, sold through Stripe one-time payments.
`ROADMAP.md` lists phase 8 as "Organizations and teams (Proposed)"; teams are
not part of v0.1.0 either.

## Rules that apply to every package here

- Go 1.27, standard library first. The only new dependency is `stripe-go`
  (on the approved list). Anything else is written here.
- Keel's tables live in the Postgres schema `keel`, written out in full in
  every query. Each package ships its own migration source
  (`db.Source{Name: "keel/<package>", FS: ...}`), numbered from 0001.
- SQL is parameterized. Identifiers that vary (sort columns, filters) come
  only from allowlists written in code.
- Logic packages contain no HTML. Screens live in a sibling `...web` package
  built with templ and the `ui` components, and every string a visitor reads
  goes through `ui.T` with keys registered by `ui.Register`.
- Handlers mount on the small `Router` interface
  (`Method(method, pattern string, h http.Handler)`) and read path values
  with `r.PathValue`, as `storageweb` does.
- Tests use a real Postgres (`keeltest.NewDB`) and Redis (`keeltest.NewRedis`).
  Outside services get an in-process stand-in that checks what the real one
  checks (as `storage/s3fake` does), plus an optional real-service test that
  runs only when its `KEEL_TEST_*` settings are present.
- Secrets are `config.Secret`, never logged. Errors shown to visitors never
  repeat provider or database messages.
- Every exported name has a doc comment in plain language.
- Dev-only code sits behind the `keeldev` build tag and
  `devmode.Enabled(env)`.

---

## Phase 5: `jobs`, `media`, `mail/outbox`

### `jobs`

A durable queue in Postgres. One type, `jobs.Queue`, enqueues, registers
handlers and runs workers.

```go
q := jobs.New(pool, log, jobs.Options{})
q.Register("video.process", handler, jobs.Kind{Queue: "media", Timeout: time.Hour, MaxAttempts: 3})
q.Schedule("storage-cleanup", jobs.Every(10*time.Minute), "storage.sweep", nil)
id, err := q.Enqueue(ctx, "video.process", payload, jobs.In(tx), jobs.At(t), jobs.Unique("video:42"))
go q.Run(ctx, jobs.Pools{"default": 4, "media": 1, "mail": 2})
```

Table `keel.jobs`: `id`, `kind`, `queue`, `payload jsonb`, `status`
(`queued`, `running`, `done`, `failed`), `run_at`, `attempts`,
`max_attempts`, `unique_key`, `locked_by`, `deadline`, `last_error`,
`created_at`, `finished_at`. A partial unique index on `unique_key` where the
job is queued or running makes "at most one waiting job per key" a database
rule. Table `keel.job_schedules`: `name`, `next_run_at`.

- **Claiming** uses `FOR UPDATE SKIP LOCKED` inside an `UPDATE ... WHERE id IN
  (SELECT ...)`, ordered by `run_at, id`, so two workers never take the same
  job and a busy worker never blocks another.
- **Enqueue with the change that needs it:** `jobs.In(tx)` writes the job in
  the caller's transaction; it exists only if that transaction commits.
- **Retries:** a handler error puts the job back with a pause of
  `15s × 4^(attempt-1)` plus up to 20% jitter, capped at one hour. After
  `MaxAttempts` (default 5) the job is `failed` and stays for review.
  `jobs.Permanent(err)` fails at once. A panic in a handler counts as an
  error. A kind may set its own `Backoff`.
- **Timeouts:** each kind has a `Timeout` (default 5 minutes). The handler's
  context ends then. The row carries a `deadline` (claim time + timeout + one
  minute); a job still `running` past its deadline belonged to a worker that
  died, and any worker puts it back (or fails it when attempts are used up).
- **Shutdown:** when `Run`'s context ends, workers stop claiming, running jobs
  get `Options.ShutdownWait` (default 20s), then their contexts are
  cancelled. A job cut short this way goes back to `queued` and the attempt
  is not counted.
- **Pools:** each queue name has its own number of workers, so slow media
  work cannot delay mail.
- **Schedules:** `Every(d)` and `Daily(hour, minute)` (UTC). Each worker
  checks schedules every few seconds; the row lock plus a `Unique` key on the
  job means one run per period however many processes are up, and no pile-up
  when a run is slow.
- **Sensitive payloads:** `Kind.Forget` wipes the payload when the job
  finishes or is given up, and the admin never shows it.
- **Housekeeping:** finished jobs are removed after `Options.KeepDone`
  (default 7 days), failed ones after `Options.KeepFailed` (default 30 days),
  by a built-in pass.
- **For operators:** `Stats` (per queue: waiting, running, failed, age of the
  oldest waiting job), `List`, `Get`, `Retry(id)`, `Discard(id)`, and
  `Options.OnGiveUp` (called when a job is given up; `ops` hooks alerts to it).
- Polling is once a second with a wake-up when this process enqueues. No
  LISTEN/NOTIFY: it would cost a held connection per process for a gain of
  under a second.

Delivery is at-least-once. Handlers must be safe to run twice; the docs say
so and the example handlers are.

### `mail/outbox`

`outbox.New(pool, queue, sender, log)` is a `mail.Sender` that writes a
`keel.mail` job (queue `mail`, `Forget: true`, 5 attempts) instead of
sending, and records each message in `keel.mail_log` (`to_addr`, `subject`,
`status`, `error`, `created_at`, `sent_at`): never the body, which holds
single-use links. The admin's email log reads this table. Rows are removed
after 30 days. The in-memory `mail.Queue` stays for sites without jobs.

A waiting mail job holds the message body, and with it a live single-use
link, in the database until it is sent (normally about a second). The link's
hash-only storage in `auth` is therefore weakened for that moment; the
payload is wiped on success and on giving up. This is recorded in
`SECURITY.md`.

### `media`

A thin wrapper over the `ffmpeg` and `ffprobe` programs found on `PATH`
(`FFMPEG_PATH`/`FFPROBE_PATH` override). `media.Find()` returns a clear
error naming how to install them when they are missing. `Probe`, `Poster`
(one JPEG frame) and `Transcode` (H.264/AAC MP4, `+faststart`, capped
height). Every call: `-nostdin`, `-protocol_whitelist file`, the input
format forced from the type Keel detected (never guessed by ffmpeg), a
context deadline, limited threads, no shell. Inputs are temp files with names
Keel chose.

### Storage and auth on jobs

- `storage.Service.Sweep` becomes a scheduled job in the example
  (`storage.sweep` every 10 minutes); `Service.Run` stays for sites without
  jobs. Completion checks stay in-process: they are already idempotent and
  the sweep takes over ones whose server stopped, so moving them would add
  delay and no safety.
- New `storage.Service.Download(ctx, id, w)` and
  `PutVariant(ctx, id, variant, r, size)` so a job can read an original and
  attach derived files (a video's poster and MP4).
- New `auth.Service.Cleanup(ctx)`: removes used or expired tokens after 7
  days, devices unused for 180 days and security events older than
  `Options.EventRetention` (default 365 days). Scheduled daily.

### Example site

A `videos` table and page: upload with the dropzone (kind `video`), an
`OnComplete` hook that inserts the row and enqueues `video.process` in one
transaction, a job that downloads the original, probes it, makes a poster
and a 720p MP4, attaches both and marks the video ready. The page lists the
member's videos with status (polled with htmx) and plays ready ones. Without
ffmpeg the job fails with the install message and the page shows it.

---

## Phase 6: `payments`, `payments/stripe`, `paymentsweb`

The rest of the site asks one question: `payments.Service.Entitled(ctx,
userID, "pro")`.

### Catalog (written by the site, in code)

```go
payments.Plan{
    ID: "pro", Name: "Pro", Description: "...", Features: []string{...},
    Grants: []string{"pro"},
    Prices: []payments.Price{
        {ID: "pro-monthly", Amount: 900, Currency: "usd", Every: payments.Month, Refs: map[string]string{"stripe": cfg.StripePriceMonthly}},
        {ID: "pro-yearly",  Amount: 9000, Currency: "usd", Every: payments.Year,  Refs: ...},
        {ID: "pro-30d",     Amount: 1000, Currency: "usd", Period: 30 * 24 * time.Hour}, // prepaid, phase 8
        {ID: "pro-life",    Amount: 19900, Currency: "usd"},                              // one-time, never expires
    },
}
```

Amounts are whole minor units (cents) with an ISO currency code. A price is
exactly one of: recurring (`Every`), prepaid (`Period`), or one-time for
good. `Providers` on a price limits which providers may sell it (recurring
prices are never offered by a provider that cannot renew).

### Tables (source `keel/payments`)

- `keel.payment_customers` (`user_id`, `provider`, `provider_customer_id`).
- `keel.subscriptions` (`user_id`, `provider`, `provider_id`, `plan`, `price`,
  `status`, `current_period_end`, `cancel_at_period_end`, timestamps).
- `keel.payments` (`user_id`, `provider`, `provider_id`, `plan`, `price`,
  `amount`, `currency`, `status` `pending|paid|failed|refunded|expired`,
  `paid_at`, `refunded_at`, timestamps). One row per money movement,
  including each subscription renewal: this is the receipt list and the
  revenue chart.
- `keel.entitlements` (`user_id`, `name`, `source` `subscription|payment|grant`,
  `source_ref`, `expires_at` null = forever, `reminded` stage, timestamps),
  unique on (`user_id`, `name`, `source`, `source_ref`).
- `keel.payment_events` (`provider`, `event_id`, `type`, `received_at`), primary
  key (`provider`, `event_id`).

Deleting an account removes its rows here through `auth.Service.OnDelete`
(the site wires `payments.Service.DeleteOwner`); payment rows are kept with
`user_id` null for the books.

### Providers and events

```go
type Provider interface {
    Name() string
    Checkout(ctx context.Context, in CheckoutInput) (redirectURL string, err error)
    Portal(ctx context.Context, user UserRef, returnURL string) (string, error) // ErrNoPortal if it has none
    ParseWebhook(ctx context.Context, r *http.Request) ([]Event, error)        // verifies the signature first
}
```

A provider turns its webhooks into neutral events: `SubscriptionChanged`,
`PaymentSucceeded`, `PaymentFailed`, `PaymentRefunded`. The service applies an
event in one transaction that first inserts into `keel.payment_events`; a
second delivery of the same event finds the row and does nothing. Applying an
event is also idempotent on the provider's own ids, so a replay under a new
event id changes nothing either.

Entitlements are the single answer. A live subscription holds one with
`expires_at = current_period_end + grace` (default 3 days, which is what a
failed renewal gets before access ends). A one-time price holds one forever.
A prepaid price extends from the later of now and the current expiry, so
renewing early loses nothing. A refund ends the entitlement the payment
created. `Grant` and `Revoke` exist for the admin.

### Stripe

`stripe-go`, official SDK, one client per service, no globals. Checkout
Sessions (mode `subscription` or `payment`) with the user id in
`client_reference_id` and metadata; the Stripe customer is created once per
user and reused. The billing portal for managing or cancelling. Webhook:
signature verified with the endpoint secret and Stripe's five-minute
tolerance; body capped at 1 MiB.

For subscription events the handler **fetches the subscription from Stripe**
and syncs from that, instead of trusting the event's snapshot: events can
arrive late or out of order, and the provider's current state is the truth.
Events handled: `checkout.session.completed`,
`checkout.session.async_payment_succeeded`/`_failed`,
`customer.subscription.created`/`updated`/`deleted`, `invoice.paid`,
`invoice.payment_failed`, `charge.refunded`.

Settings: `STRIPE_SECRET_KEY`, `STRIPE_WEBHOOK_SECRET`, price ids. A key that
starts `sk_live_` is refused in development and test builds; a key that
starts `sk_test_` logs a warning in production.

Tests: an in-process stand-in for Stripe's API (the SDK is pointed at it)
that returns realistic objects, plus webhooks signed with the SDK's own test
helper. A real test-mode run happens when `KEEL_TEST_STRIPE_KEY` is set.

### `paymentsweb`

- Pricing component: plan cards, a monthly/yearly switch when both exist,
  one button per enabled provider that can sell the chosen price.
- Billing page: current plan and what it grants, renewal or expiry date,
  "Manage billing" (portal), prepaid "Renew" button, payment history.
- Routes: `POST {Path}/checkout`, `GET {Path}` (billing), `POST {Path}/portal`,
  `GET {Path}/done` (after checkout: waits for the webhook, then shows the
  result), `POST /webhooks/<provider>`. Checkout and portal need a login and
  are rate limited per account. Webhooks carry no session and are exempt
  from nothing: the cross-site check already lets through requests that are
  not from a browser.
- A receipt email on every successful payment, sent through `mail.Sender`.

---

## Phase 7: two-factor login and `admin`

### Two-factor (in `auth` and `authweb`)

- TOTP per RFC 6238 (SHA-1, 6 digits, 30 seconds, one step either side),
  written against the standard library. A code is accepted once: the last
  accepted step is stored.
- The shared secret is encrypted at rest with AES-256-GCM under
  `Options.SecretKey` (setting `AUTH_SECRET_KEY`, 32 random bytes in
  base64). Without the key two-factor cannot be switched on.
- Ten recovery codes, random, shown once, stored as SHA-256, single use.
- Login: after the password (or Google) is accepted for an account with
  two-factor, no session exists yet. A five-minute pending token (Redis) is
  set in a cookie and the code screen is shown. Attempts are limited per
  account with backoff. The session is created only after the second step,
  so the session id is new at the moment of privilege.
- `Session.TwoFactor` records that the session passed a second step.
- Set-up, turning off and new recovery codes need a recent login. Each writes
  a security event and emails the owner.
- The set-up screen shows a QR code, drawn as SVG by a small encoder in
  `auth/internal/qr` (byte mode, error level M), and the secret as text.

### `admin`

A small framework. A site registers sections:

```go
a := admin.New(admin.Config{Auth: auth, Pool: pool, Page: page, Log: log, Path: "/admin"})
a.Add(admin.Resource{
    Slug: "videos", Title: "Videos",
    Columns: []admin.Column{{Key: "title", Label: "Title", Sort: true}, ...},
    Filters: []admin.Filter{{Key: "status", Label: "Status", Options: ...}},
    List:    admin.SQL(pool, admin.Query{From: "videos v", ID: "v.id", Select: map[string]string{"title": "v.title", ...}, Search: []string{"v.title"}}),
    Actions: []admin.Action{{Key: "remove", Label: "Remove", Danger: true, Bulk: true, Run: removeVideos}},
})
a.Mount(r)
```

The framework gives every resource: a table with search, filters, sorting
and pagination; a detail page; an edit form when `Fields` and `Update` are
set; row and bulk actions with confirmation; CSV export of the current
filter. `admin.SQL` builds one parameterized query from allowlisted column
expressions.

Protection, applied to every admin route by the framework:

1. logged in, role `admin`;
2. the session passed two-factor (an admin without it is sent to set it up);
3. the session is no older than `Config.SessionMax` (default 12 hours) and
   the identity was confirmed within `Config.Recent` (default 30 minutes),
   otherwise the confirm-identity screen is shown;
4. every state-changing request is written to `keel.admin_audit` (who, what,
   on what, from where, when, outcome) by the framework itself, so a site's
   own actions are audited without the site doing anything.

Built-in sections: dashboard (sign-ups, revenue, uploads, active users: key
numbers and server-rendered SVG charts); users (search, view, change role,
suspend, delete, send a password reset, list and end sessions, act as user);
payments and subscriptions; uploads with a review queue (approve, remove);
jobs (list, retry, discard); security events; email log; audit log; settings
(site name, feature switches, maintenance mode), stored in `keel.settings`
and read through a short cache. Sections whose package the site does not use
are simply not added.

"Act as user" starts a separate, clearly marked session: a reason is
required, it lasts 30 minutes, a banner shows on every page, it cannot open
the admin or change the password, email or two-factor, and both start and
end are audited.

Maintenance mode answers 503 with the site's page to everyone but admins;
health checks, static files, login and the admin stay up.

---

## Phase 8: prepaid periods

There is no second payment provider: Coinplexo was dropped by the owner. The
`Provider` interface stays, so another provider can be added later without
changing the rest.

Prepaid periods: a one-time payment (through Stripe Checkout in `payment`
mode) buys access for a fixed time, for example 30 days. The entitlement has
an expiry and is extended on renewal. A daily job sends a reminder 7 days and
1 day before expiry (each once, tracked by the `reminded` stage) and an
"expired" notice, each with a renew link. The pricing and billing screens
show a prepaid price beside the subscription ones and a "Renew" button on
the billing page.

---

## Phase 9: `ops`, `i18n`, `legal`, `api`

### `ops`

- **Backups:** `ops.Backup` runs `pg_dump --format=custom` (found on `PATH`,
  clear error if missing) to a temp file, uploads it to a private bucket
  (`BACKUP_R2_BUCKET`, its own credentials allowed), records it in
  `keel.backups` and deletes backups past the retention (default 14 daily,
  8 weekly). `ops.RestoreCheck` downloads the newest backup, restores it
  into a scratch database with `pg_restore`, checks it and drops it: the
  documented restore test, also run on a schedule so a bad backup is found
  before it is needed.
- **Alerts:** `ops.Alerter` sends to an email address and, optionally, a
  webhook (JSON, HMAC-signed). Wired to panics (`web.Recover`) and to jobs
  that are given up. The same alert is sent at most once per ten minutes.
  A missed backup alerts too.
- **Metrics:** `GET /metrics` in the Prometheus text format, written by
  hand: requests by route and status, latency histogram, job queue depth
  and age, database pool, backup age. Served only to loopback or with
  `METRICS_TOKEN`; the Nginx snippet does not proxy it.

### `i18n`

`ui.T` and the catalogs exist already. `i18n` adds: the list of languages a
site offers; middleware that reads a language prefix (`/es/pricing`), strips
it for routing and sets the language (the default language has no prefix);
`i18n.Path(ctx, "/pricing")` for links; a language switcher; `hreflang`
alternates (with `x-default`) in `seo`; dates, numbers and money formatted
per language; the language kept for emails. A Spanish catalog ships for
every visitor-facing Keel string, and a test fails when a key exists in one
language and not the other. The admin stays English.

### `legal`

A cookie consent banner as a small web component (necessary only, or chosen
categories), the choice kept in a first-party cookie readable on the server
(`legal.Allowed(r, "analytics")`), and nothing optional loaded before
consent. Terms, privacy and refund pages are templ templates in the starter,
written to be edited.

### `api`

Personal access tokens (`kpat_` + 32 random bytes, stored as SHA-256, shown
once, optional expiry, scopes, last-used time, revocable) and a bearer
middleware that puts the same `auth.User` in the context the HTML site uses,
so handlers and `storageweb` work for both. JSON helpers with strict
decoding and size limits, the error shape `{"error":{"code","message"}}`,
rate limits per token. Token screens on the account page. The example
serves `/api/v1/me`, `/api/v1/files` and the upload endpoints.

---

## Phase 10: starter, deployment, CI, v0.1.0

- `example/` stays the development copy inside Keel's workspace. A dev
  command exports it as the standalone `keel-starter` (no `replace`, Keel
  pinned to the tagged version), so the two cannot drift.
- `web.Run` accepts a listening socket handed over by systemd (socket
  activation), which is how a restart drops no requests: systemd holds the
  port while the new binary starts.
- Deployment files in the starter: an Nginx shared snippet and a per-site
  server block, a command that refreshes Cloudflare's address ranges, a
  systemd service and socket unit, and a deploy command written in Go
  (`go run ./cmd/dev deploy`) that builds for Linux, uploads over SSH, takes
  a database backup and stops if it fails, migrates, switches the release
  and restarts.
- A GitHub Actions workflow for the starter, actions pinned by commit hash.
- Keel is tagged `v0.1.0`.

---

## Calls made for the owner

Each of these would normally have been asked. They are listed again in the
hand-over.

1. **Phase 8 is prepaid periods only.** The owner dropped Coinplexo; the
   roadmap's teams proposal is not built either. Prepaid periods are kept
   because they are small and useful with Stripe alone; removing them later
   means deleting one price type and one reminder job.
2. **Mail waits in the database** (`mail/outbox`), with the body wiped after
   sending. The alternative, keeping mail in memory, loses messages on a
   restart.
3. **Upload checks stay in-process**; only the cleanup pass moves to jobs.
4. **ffmpeg wrapper in Keel (`media`), the video job in the starter.**
5. **Stripe is the truth for subscriptions:** each event triggers a fetch.
   One extra API call per event.
6. **Three days' grace** after a failed renewal before access ends.
7. **Two-factor secrets are encrypted** with a new required setting
   (`AUTH_SECRET_KEY`) when two-factor is used.
8. **A QR encoder is written here** rather than adding a dependency.
9. **Admins must use two-factor**, sessions in the admin last 12 hours and
   need the password again after 30 idle minutes.
10. **"Act as user" is included**, with a reason, a banner, a 30-minute limit
    and an audit record, because the brief asks for it. It is the riskiest
    feature in the kit; it can be switched off with one setting.
11. **Backups are not encrypted by Keel** before upload in v0.1.0; they rely
    on the private bucket. Adding encryption is listed as follow-up work.
12. **Spanish ships as the second language** for visitor-facing strings.
13. **The starter is exported from `example/`** by a command.
14. **Server versions were not sent**, so the deployment files assume a
    current Debian or Ubuntu with systemd, Nginx 1.25 or later, PostgreSQL
    16 or later and Redis 7 or later, and say so.
