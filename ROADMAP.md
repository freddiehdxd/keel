# Keel roadmap

Keel is a private Go kit for building multiple sites. The first release,
`v0.1.0`, should let a developer start a site, deploy it, recover it and
upgrade Keel without losing the site's own work.

**Current focus** — Phases 5 to 10 are being built back to back from one
[design](docs/superpowers/specs/2026-12-29-phases-5-to-10-design.md). Phase 8
in this build is prepaid periods, not organizations and teams, which stay a
proposal for after `v0.1.0`.

## The ten phases

| Phase | Status | Outcome | Builds on |
| --- | --- | --- | --- |
| [1. Foundation](#1-foundation) | Implemented | A working site from a fresh checkout | Go, PostgreSQL, Redis |
| [2. Accounts](#2-accounts) | Implemented | Sign-up, login, recovery and session management | 1 |
| [3. UI and SEO](#3-ui-and-seo) | Implemented | Shared components and discoverable public pages | 1–2 |
| [4. Storage and uploads](#4-storage-and-uploads) | Implemented | Resumable uploads, verified files and controlled downloads | 1–3 |
| [5. Jobs and notifications](#5-jobs-and-notifications) | Implemented (jobs, queued mail, video; no in-app notifications) | Work survives restarts and can be retried | 1–4 |
| [6. Payments and entitlements](#6-payments-and-entitlements) | Implemented (Stripe) | Sites can sell plans and enforce their limits | 2, 3, 5 |
| [7. Administration and two-factor login](#7-administration-and-two-factor-login) | Implemented | Operators can support users and review changes | 2–6 |
| [8. Organizations and teams](#8-organizations-and-teams) | Not built. In the v0.1.0 build, phase 8 was prepaid periods and renewal reminders; teams stay a proposal | Sites can offer shared ownership and billing | 2, 4, 6, 7 |
| [9. APIs, localization and operations](#9-apis-localization-and-operations) | Implemented (no OpenAPI description, no outgoing webhooks) | Sites can serve integrations and recover their data | 1–7, optionally 8 |
| [10. Deployment and starter](#10-deployment-and-starter) | Implemented, not yet run on a real server | A site can ship, recover and upgrade independently | 1–9 as enabled |

Phases 1–4 have linked designs and implementation plans. **Outlined** means
earlier documents name work for that phase, but its detailed design is still
open. **Proposed** means no existing assignment was found for phase 8.
Recommendations and suggested checks below are proposals for review.
The approved designs govern implementation. The phase numbers describe
build order. Individual sites can leave optional packages out.

For release history see the [changelog](CHANGELOG.md). For current limits
see [security notes](SECURITY.md#known-limits). Keep development local until
phase 10 covers deployment.

## UI follow-up outside the ten phases

**Implemented** — Optional link preloading. A site can enable
[`ui.Page.Preload`](README.md#optional-link-preloading) on selected pages
and mark individual links with `hx-preload`. Unmarked links, including
boosted links, stay idle until clicked.

## What belongs in Keel

- Keep site-specific workflows and pricing rules in the site. A new package
  should work without configuring unrelated services.
- Preserve the Go build, standalone Tailwind, templ and small browser scripts.
  Check the approved dependency list before adding a module. Keep local
  development usable on Windows without Docker or Node.
- Prefer a working example over a new abstraction. Defer a built-in ORM,
  CMS, page builder, plugin marketplace and dedicated search or real-time
  infrastructure until concrete site requirements justify them.

## Decisions that affect several phases

Resolve these with the first product before committing to a billing schema.
Phase 4 can proceed with its approved account ownership model.

| Question | Recommended rule | First use |
| --- | --- | --- |
| Who owns a resource? | Keep the acting user separate from the owner. Today an account owns a file. If teams are adopted, give personal and team owners distinct identities and migrate existing rows explicitly. | 4, 8 |
| Who can act? | Use the same site policy for handlers, API calls and jobs. Check access before issuing download links. Recheck user permissions when delayed work acts on someone's behalf. | 4, 5, 9 |
| Who pays? | Associate a plan with the paying account or organization. Measure usage against that owner, even when another member uploads the file. | 4, 6, 8 |
| What happens on deletion? | Remove personal data through the existing deletion hook. Preserve team resources, remove membership and require transfer or closure before the last owner leaves. | 2, 4, 8 |
| What can be retried? | Give each durable operation a stable ID. Repeating a completion, job or payment event must leave one business result. | 4–6, 9 |
| How do sites upgrade? | Version Keel independently. Keep site migrations separate, preserve applied migrations and publish upgrade instructions with breaking changes. | 1, 10 |

## 1. Foundation

[Design](docs/superpowers/specs/2026-12-28-phase-1-foundation-design.md) ·
[Build plan](docs/superpowers/plans/2026-12-28-phase-1-foundation.md)

**Implemented** — A Go workspace, typed configuration, PostgreSQL migrations,
an HTTP server, embedded assets, live reload and a cross-platform dev runner.
The example is a separate Go module. Keel owns the `keel` database schema.
Sites own their tables in `public`.

**Keep working** — A fresh Windows or Linux checkout can run the example
without Node. A production build serves its embedded assets and contains no
development routes. A changed, previously applied migration fails validation.

**Recommended follow-up** — Record baseline build time, binary size and
request latency. Include the release version and request ID in error reports.
Add simple feature flags and a maintenance mode when a site needs staged
rollouts. Keep health checks available during maintenance.

## 2. Accounts

[Design](docs/superpowers/specs/2026-12-28-phase-2-auth-design.md) ·
[Build plan](docs/superpowers/plans/2026-12-28-phase-2-auth.md)

**Implemented** — Password and Google login, verification, recovery, session
controls, roles, rate limits, account deletion and security events.
`auth` handles account logic. `authweb` supplies the screens and emails.
Development email stays in the local mail viewer.

**Keep working** — Two simultaneous uses of a single-use link yield one
success. A password reset invalidates old sessions even when Redis is down.
An account deletion rolls back if the site's deletion hook fails.

**Recommended follow-up** — Add personal data export and document retention
for deleted accounts. Consider passkeys or magic links when a product needs
them. Keep team invitations with membership in phase 8.

## 3. UI and SEO

[Design](docs/superpowers/specs/2026-12-28-phase-3-ui-seo-design.md) ·
[Build plan](docs/superpowers/plans/2026-12-28-phase-3-ui-seo.md)

**Implemented** — Shared templ components, theme tokens, forms, tables,
navigation, dialogs, notifications, error pages and the development kitchen
sink. Public pages support canonical URLs, social previews, JSON-LD,
sitemaps and robots rules.

**Keep working** — Run the kitchen sink browser checks under the site's
content security policy. Check light and dark themes, keyboard navigation,
small screens and reduced motion. Confirm that public pages have the right
metadata and private pages stay out of the sitemap.

**Recommended follow-up** — Test form errors, dialogs and announcements
with a screen reader. Prioritize loading placeholders, a searchable combobox,
copy buttons, avatars, progress bars and a dashboard sidebar. Add a date
picker, drawer, tooltip, command palette or multi-step form when a site
provides a real example. Defer rich text editing until a product needs it.

## 4. Storage and uploads

[Approved design](docs/superpowers/specs/2026-12-28-phase-4-storage-design.md) ·
[Build plan](docs/superpowers/plans/2026-12-28-phase-4-storage.md)

**In progress** — Use Keel's own R2 client and restrict the local disk driver
to development builds and tests. All uploads use multipart transfer, including
one-part files. Bytes land in private storage. The server verifies the parts,
size and type before making a file available. Public variants are published
only after validation.

**Completion checks**

- Resume a large upload after a browser restart. Exercise pause, cancel,
  retry, progress and previews on the example site's files page.
- Interrupt verification and repeat completion. Produce one ready file.
  Reject mismatched bytes and prevent another account from acting on it.
- Check image limits, variants, signed downloads, expired uploads and cleanup
  after account deletion. Retry deletion after a temporary storage failure.
- Run disk and cross-origin browser tests against the test services. Record
  the separate real R2 result, including any skipped checks, and document
  bucket setup, CORS and lifecycle rules.

**Recommended follow-up** — Keep quota policy in the site as designed.
Before promising a hard quota, reserve bytes atomically for concurrent
uploads, release reservations on expiry or cancellation and reconcile usage
with stored files. Define how variants count. Consider file revisions and an
optional scanning step before publication for products that need them.

## 5. Jobs and notifications

**Outlined** — Move in-memory mail delivery and periodic upload cleanup to
durable jobs. Schedule removal of expired account records and old security
events according to retention rules. Support video thumbnails and transcoding
with FFmpeg for sites that enable media processing.

**Recommended design** — Start with PostgreSQL-backed jobs. Enqueue work
with the database change that requires it. Give workers timeouts, bounded
retries, scheduled runs and a place to hold failed jobs for review. Expose
queue age and failures to operators. Add in-app notifications, read state,
email preferences and digests when needed.

**Suggested checks**

- Stop a worker during processing. Restart it and verify recovery without
  duplicating application records. Document possible duplicate deliveries
  when an external service cannot confirm whether a send succeeded.
- Exhaust retries, inspect the failure and replay it. Run a scheduled cleanup
  with two workers and verify the result. Keep media work from delaying
  password reset emails.

## 6. Payments and entitlements

**Outlined** — Add payment webhooks, pricing and billing screens. Stripe is
on the [approved dependency list](DEPENDENCIES.md).

**Recommended design** — Let each site define plans, enabled features and
limits such as storage, seats and monthly exports. Keep provider-specific
events inside the billing package. Define what customers retain during
trials, failed payments, grace periods, cancellation and downgrades. Add
coupons and metered billing when the first pricing model needs them.

**Suggested checks**

- Exercise checkout, renewal, failed payment, recovery, cancellation and
  refund in a test environment. Reject invalid webhook signatures. Deliver
  events twice and out of order, then reconcile with the provider.
- Race two requests for the last available unit. Allow one. Downgrade an
  over-limit customer and preserve existing data while applying the agreed
  restrictions on new usage.

## 7. Administration and two-factor login

**Outlined** — Add two-factor login, account security settings, Google
account linking and a production command to grant the first administrator
role. Build admin tables with search, filters and bulk actions, charts,
upload review and moderation.

**Recommended design** — Separate support, moderation and billing powers.
Extend security events with an audit trail recording actor, action, target,
time and outcome. Include suspension controls and failed job replay. Prefer
read-only support views. If impersonation becomes necessary, require fresh
authentication, a reason, a visible banner, expiry and an audit record.

**Suggested checks** — Test enrollment, recovery and loss of a second
factor. Verify that a moderator cannot change billing or grant roles.
Review a bulk action with mixed permissions and confirm each affected
record has an attributable outcome.

## 8. Organizations and teams

**Proposed scope** — The available designs leave phase 8 unspecified.
Adopt this phase if a product needs shared resources. Personal sites should
still run without organization tables, team screens or a billing dependency.

**Recommended design** — Support invitations, membership, owner and member
roles, workspace switching, ownership transfer, shared storage and a single
paying organization. Keep platform administration separate from team roles.
Define how personal resources move into a team and who may transfer them.

**Suggested checks**

- A member of two organizations sees only the selected organization's
  resources in lists, search, exports and background work. Revoke membership
  and verify that new access requests fail.
- Accept an invitation once, reject expired invitations and prevent removal
  of the last owner. Delete a former member's account and retain team files.
- Upgrade a personal-only site with existing files and subscriptions.
  Verify ownership and usage totals before enabling shared accounts.

## 9. APIs, localization and operations

**Outlined** — Add personal API tokens, translated pages, language-prefixed
URLs, `hreflang`, a cookie banner and backups to R2.

**Recommended design**

- Version the API, publish an OpenAPI description and support scoped,
  revocable tokens. Reuse the same permissions and usage limits as the UI.
  For outgoing webhooks, include signatures, event IDs, delivery history,
  bounded retries and manual replay.
- Translate errors, dates, emails and wait times. Define fallback behavior
  for missing translations and let each site configure consent choices.
- Track request latency, errors, slow queries, queue age, email failures,
  storage usage and backup freshness. Give each alert a response procedure.
- Define acceptable data loss and recovery time per site. Encrypt backups,
  set retention and document how to recover credentials, database records
  and the objects those records reference.

**Suggested checks** — Revoke a token and confirm access ends. Replay an
event against a test receiver. Walk an account flow in a second language.
Restore a backup into an isolated environment, verify representative files
and account records, measure recovery time and test a missed-backup alert.

## 10. Deployment and starter

**Outlined** — Turn `example/` into the standalone `keel-starter`, document
Nginx and deployment, and tag `v0.1.0`. Resolve the documented proxy trust,
access log and database role decisions. Keep secrets and email link tokens
out of logs. Use separate runtime and migration privileges.

**Existing migration rule** — Back up the database before applying
migrations. Stop deployment if the backup fails. Migrations only go forward.
Roll back the binary only when the previous release supports the current
schema. Otherwise use a corrective migration or a documented restore.

**Recommended design** — Start with staging, health-checked releases and
graceful shutdown. Use backward-compatible schema changes for deployments
without downtime. Publish versioned upgrade notes and a compatibility table
for Go, Keel and starter releases. Preserve site code and local migrations.

**Suggested release checks**

- Create a site outside this workspace using a release candidate. Build it on
  Windows and Linux, deploy to staging and verify that development routes
  are absent. Exercise sign-up, email, login and the site's main workflow.
- Simulate a failed backup, a failed health check and a restore. Record the
  recovery steps and confirm that operators receive the expected alerts.
- Upgrade a second site that has custom pages, theme changes, data and its
  own migrations. Verify those changes survive without copying the starter
  over the site.

## How to validate the roadmap

**First product experiment** — Build a small client approval portal alongside
the example. Start with one owner, one private file, a revocable review link
and a decision tied to a specific revision. Upload a new revision and check
that the earlier approval still points to the original. Add delivery through
jobs in phase 5 and a plan limit in phase 6. Keep review links and approval
rules in the product. Move shared behavior into Keel when another site needs
it.

**Developer tools** — Keep the existing [dev commands](README.md#dev-commands)
working. Consider a standalone `keel` CLI for creating and upgrading sites
first, then deployment, rollback, backup and restore. Generate migrations,
pages, components, jobs or emails only where repeated work justifies a
generator.

**When a phase changes** — Update the status table and link its design and
plan. Record breaking changes in the changelog, document new settings and
dependencies, and update the security notes. Run the library and example
tests in both build modes. Record which external services and browsers were
actually exercised. Keep skipped checks visible.
