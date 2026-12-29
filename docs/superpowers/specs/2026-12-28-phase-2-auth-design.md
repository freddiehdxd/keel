# Keel phase 2: accounts and the security baseline

Date: 2026-12-28. Status: approved by the owner on 2026-12-28 as recommended:
htmx option A (no `eval`, no extension), numeric user ids, and Inter may be
vendored for one of the two looks.

## Intent

After this phase a site built on Keel has working accounts (sign up, log in,
log out, reset, verify, change email and password, delete, Google login) and
gets the security baseline without doing anything: hashed passwords,
server-side sessions, CSRF protection, a strict Content Security Policy, rate
limits, bot checks on the forms that send email, no account enumeration and a
security event log. Every protection is listed in `SECURITY.md` with its
location.

## Goals

1. `auth`: the account logic and the middleware for "load current user",
   "require login" and "require role".
2. `ratelimit`: Redis-backed limits by IP and by account, usable on any route.
3. `cloudflare`: Turnstile verification, cache header helpers and an optional
   cache purge call.
4. The security requirements from the brief that apply to accounts, each with
   tests against a real Postgres and a real Redis.
5. The auth and account screens, built from `ui` components that are themed
   only through tokens, shown in two looks for the owner to choose from.
6. The example site wired up end to end: sign up, read the captured email at
   `/dev/mail`, verify, log in, manage the account, log out.

## Non-goals

Two-factor login and the admin panel (phase 7), the rest of the `ui` library
and `/kitchen-sink` (phase 3), upload protections (phase 4), the job queue
(phase 5), payments (phase 6), translations beyond English and the API tokens
(phase 9), the Nginx configuration itself (phase 10).

## Anti-goals

- A response, status code or redirect that differs depending on whether an
  email address has an account.
- A secret, token or password in a log line, an error or a URL that gets
  logged.
- A link in an email built from the request's Host header.
- Inline scripts, inline styles or htmx attributes that need `eval`.
- Tests that flush a Redis database or touch any key outside their own
  random prefix.
- A dependency outside the approved list.

## What the research found

- **Go has built-in CSRF protection.** `http.CrossOriginProtection` (in the Go
  1.27 toolchain) rejects cross-origin state-changing requests using the
  browser's `Sec-Fetch-Site` and `Origin` headers. The brief said to use it if
  it exists, so there are no CSRF tokens.
- **htmx 4 and a strict policy.** htmx 4's core attributes (`hx-get`,
  `hx-post`, `hx-target`, `hx-swap`, plain `hx-trigger`) need no `eval`. Three
  features do, through a `Function` constructor: `hx-on:` handlers, `js:`
  values, and `hx-trigger` filters in square brackets. Its indicator styles
  use a constructed stylesheet, which a policy does not block. htmx ships an
  optional `hx-csp` extension; see Approaches.
- **Turnstile cannot be vendored.** Cloudflare requires its script to be
  loaded from `challenges.cloudflare.com`. This is the one exception to "no
  CDN script tags", and it follows from requiring Turnstile. The script is
  loaded only on pages that show the widget, with the page's nonce.
- **Email has no phase of its own.** The brief lists `mail` as a package but
  no phase builds it, and accounts cannot work without it. It is built here.
- **Library weight.** go-redis v9.24.1 adds about five indirect modules to a
  site binary. `golang.org/x/oauth2`'s Google helper package pulls in a
  Google Cloud metadata module; Keel uses only the core package with Google's
  two endpoint URLs written out, so that module is not linked.

Versions: go-redis v9.24.1, `golang.org/x/crypto` v0.62.0,
`golang.org/x/oauth2` v0.38.0. All three are on the approved list.

## Approaches

### htmx under the Content Security Policy (owner's choice)

- **A. Strict policy, no `eval`, no extension (recommended).** Keel's
  components never use `hx-on:`, `js:` values or trigger filters; anything
  that needs script is a web component in its own file. A test scans every
  template in Keel and in the site and fails on those three features. Nothing
  extra is vendored. Cost: a site cannot write a one-line `hx-on:` handler.
- **B. Add htmx's `hx-csp` extension.** One more vendored file (10 KB). Every
  element with htmx attributes must carry an `hx-nonce` attribute stamped by
  the server; elements without it have their htmx attributes stripped. This
  adds a defence against injected HTML that carries htmx attributes, and
  re-enables `hx-on:` safely. Cost: every htmx element in every template
  needs the nonce, fragments need it too, and the extension is new code in a
  new major version.
- **C. Allow `unsafe-eval`.** Rejected: it defeats the policy.

A is recommended because templ already escapes all output, so injected HTML
needs a second bug first, and B's cost lands on every template in every
phase. B can be added later without breaking sites.

### Where the screens live

The account logic (`auth`) has no HTML, so a site can use it with its own
screens or behind the JSON API later. The handlers and screens are a separate
package, `authweb`, which a site mounts in a few lines. The alternative,
putting handlers inside `auth`, would force `ui`, `ratelimit` and
`cloudflare` on every user of `auth`.

### Sending email from a request

Email is sent after the response, from an in-process queue with retries.
Sending inside the request would make sign-up and reset take visibly longer
for addresses that exist, which leaks which addresses have accounts. In phase
5 the queue moves onto the job system. Until then, an email queued at the
moment the process is stopped can be lost; the person asks again.

## The parts

### web: the security baseline

- **Headers on every response:** a Content Security Policy with a fresh nonce
  per request, HSTS (production only, two years), `nosniff`, a referrer
  policy, frame-ancestors and X-Frame-Options, a minimal Permissions-Policy
  and Cross-Origin-Opener-Policy.
- **The policy:** `default-src 'none'`; scripts only with the nonce (plus
  `strict-dynamic`, which Turnstile needs); styles, fonts, images and
  connections from the site itself; forms only to the site itself;
  `base-uri 'none'`; `frame-ancestors 'none'`; Turnstile's frame when
  Turnstile is on. A site can add sources (an image host, for example).
  `ui.Base` puts the nonce on its script tags.
- **Publicly cached pages** get a fixed policy without a nonce
  (`script-src 'self'`), because a cached page would replay its nonce to
  every visitor. They cannot show the Turnstile widget.
- **CSRF:** `http.CrossOriginProtection` on every route, with a plain 403 page.
- **Client IP:** Nginx sets one header, `X-Real-IP`, and always overwrites it.
  Keel uses that header only when the connection comes from loopback, and the
  raw peer address otherwise. Because the Go process listens on loopback only,
  a visitor cannot reach it to send a forged header. The Cloudflare half
  (Nginx restoring the visitor IP from Cloudflare's ranges) is Nginx
  configuration and arrives in phase 10; the contract is fixed now.
- **Host check:** in production, requests whose Host is not the host in
  `SITE_URL` are refused, except the two health routes, which local probes
  call by IP address. Links in emails and the OAuth redirect are built from
  the required setting `SITE_URL`, never from the request.

### Redis

- Settings: `REDIS_URL` and `REDIS_KEY_PREFIX`, both required by packages that
  use Redis. Many sites share one Redis server, so every key a site writes
  starts with its prefix.
- `keeltest` gains a Redis helper. Each test gets a random key prefix and
  afterwards deletes the keys under that prefix and nothing else. Tests never
  flush a database, so they are safe on a Redis that holds other data. Every
  key Keel writes also has an expiry, so nothing is left behind for good.
- Which services tests insist on becomes a list. On the owner's machine and
  in the Linux CI job, Postgres and Redis are both required. The Windows CI
  job requires Postgres only and visibly skips the Redis-backed tests,
  because GitHub's Windows runners have no Redis and installing a
  third-party Windows build there would be a supply-chain risk for little
  gain.
- If Redis is unreachable, session and rate-limit checks fail closed: the
  request gets a 503, not a pass.

### ratelimit

- A limiter with one atomic operation (a Lua script): "allow this key N times
  per window", returning what is left and when to retry.
- Middleware by client IP and by account, answering 429 with `Retry-After`.
- A backoff counter for repeated failures. For logins it is kept per address
  and client IP together: after five failures the wait doubles each time up
  to fifteen minutes, attempts during the wait are refused without checking
  the password, and a success clears it. It behaves the same for addresses
  that have no account.
- A second, wider counter per address across all IPs stops a guessing attack
  spread over many machines: after 20 failures in an hour, logins for that
  address are refused unless the browser carries that account's device
  cookie (below). The real owner, on a browser they have used before, is not
  locked out, and a password reset clears the counter.
- Defaults for the account routes: login 10 per minute per IP plus the account
  backoff; sign up 5 per hour per IP; reset and resend 5 per hour per IP and 3
  per hour per address.

### mail

- A `Sender` interface with one method, and three implementations: SMTP
  (standard library; TLS is required unless the SMTP host is loopback, which
  is how a local mail relay on the server is reached), a capturing sender for
  development, and the queue that wraps either.
- In development nothing is sent. Messages are written to a git-ignored
  folder and shown at `/dev/mail`, which exists only in dev builds.
- Messages have a text part and an HTML part. Addresses and subjects are
  checked for line breaks, which is how header injection works.
- Templates: verify your email, reset your password, new login, password
  changed, confirm your new email, your email was changed, and "you already
  have an account".

### auth

Tables, in schema `keel`, owned by the migration source `keel/auth`:

- `users`: id (a 64-bit number), email as typed, normalised email (unique),
  password hash (empty for Google-only accounts), Google subject (unique),
  role (`user` or `admin`), status (`active` or `suspended`), timestamps. A
  row exists only for a verified address; there are no unverified accounts.
- `auth_tokens`: purpose, SHA-256 of the token, expiry, used-at, the user
  (for reset and email change), and for a pending sign-up the address and
  the password hash that verification will turn into an account.
- `devices`: SHA-256 of a device cookie, user, first and last use.
- `security_events`: type, user (kept as empty when the user is deleted),
  IP, user agent, details, time.

Email addresses are normalised by trimming and lower-casing only. No
provider-specific rules (dots or plus signs), because those are wrong for
most providers. This rule sits behind a unique column and is hard to change.

Passwords:

- argon2id, 64 MiB memory, 2 passes, 2 threads, stored in the standard
  encoded form with its parameters. On login, a hash made with weaker
  parameters than the current ones is replaced.
- At most two hashes run at once per site by default, so one site's burst of
  logins uses at most 128 MiB. The limit is per site process; a server with
  many sites should size it against its memory. Both numbers are options.
- Rules: 10 to 128 characters, not the email address, not on a short built-in
  list of the most common passwords. No composition rules.

Sessions:

- The session ID is 32 random bytes in a cookie that is `Secure`, `HttpOnly`,
  `SameSite=Lax`, named with the `__Host-` prefix. In a dev build only, the
  cookie drops `Secure` and the prefix so it works over plain HTTP on
  loopback.
- Redis stores the session under the SHA-256 of the ID, so a copy of Redis
  does not contain usable cookies. Each user has an index of their sessions.
- A session ends after 14 days without use or 60 days in total, whichever
  comes first. Both are options.
- A new ID is issued on login and on any privilege change. Changing or
  resetting a password ends every other session.
- **Recent login for sensitive actions.** Changing the email or password and
  deleting the account need a login within the last ten minutes. If the
  session is older, the person confirms first: with their password, or, for
  an account that has no password, by going through Google again. An account
  without a password can set one this way.
- **Device cookie.** After a successful login the browser gets a separate
  long-lived random cookie, stored hashed against the account. It has two
  uses: a login from a browser without it sends the "new login" email, and it
  lets the owner log in while the address is under a spread-out guessing
  attack (see ratelimit).
- The account page lists active sessions with device, IP and last use, and
  can end one or all of them.
- The session record has a "second step pending" state from the start, so
  two-factor login in phase 7 does not change the flow.

Flows, each written so the response is the same whether or not the address
has an account:

- **Sign up:** always answers "check your email". For a new address, the
  address and the hashed password are kept as a pending sign-up and a
  verification link is sent. An address that already has an account gets an
  email saying so. The password is hashed in both cases so timing does not
  differ. Signing up again simply sends a fresh link.
- **Verify:** the link opens a page with a button; the button's POST uses the
  token and creates the account with the password from that same sign-up.
  This stops mail scanners that fetch links from using the token up. Because
  an account only comes into being through a link sent to its address, nobody
  can pre-register someone else's address with a password of their own. After
  verifying, the person logs in. Logging a new sign-up straight in is not
  possible under the no-enumeration rule, because it would reveal that the
  address was new.
- **Log in:** one generic error for a wrong address or wrong password. An
  unknown address still costs one password hash. The login page carries a
  fixed line: "Just signed up? Open the link we emailed you first."
- **Reset:** always answers "if that address has an account, a link is on its
  way". The link works once, for one hour. Resetting also verifies the
  address and ends all sessions.
- **Change password and change email:** both need a recent login (above).
  The new address must confirm through a link; the old address is told.
- **Delete account:** needs a recent login, then deletes the user at once and
  ends all sessions. A site registers a function that runs in the same
  transaction to remove its own data.
- **Google login:** the authorisation-code flow with PKCE and a `state` value
  held in Redis. Keel reads the profile from Google's userinfo endpoint with
  the token it received directly from Google, so no token-signature library
  is needed. Google must report the email as verified. A Google login for an
  address that already has an account links to it; otherwise it creates the
  account. The "Continue with Google" control is a link, not a form, because
  the policy restricts where forms may go. Google login is off unless its two
  settings are present.

Tokens are 32 random bytes, stored only as a SHA-256, compared in constant
time, single use: verification lasts 24 hours, reset and email change one
hour. Pages reached through a token link send `Referrer-Policy: no-referrer`
and load nothing from other sites.

Security events recorded: sign up, login, failed login, logout, password
changed, password reset requested and completed, email change requested and
completed, session ended, account deleted, Google linked. A login from a
browser without the account's device cookie sends the "new login" email.

Middleware: `LoadUser` (reads the session, loads the user), `RequireLogin`
(redirects to the login page with a checked, local-only return path),
`RequireRole`, and `CurrentUser(ctx)`.

### cloudflare

- **Turnstile:** server-side verification with a timeout. In production the
  hostname in Cloudflare's answer must be the site's own; Cloudflare's test
  keys answer with a placeholder hostname, so the check is skipped for them.
  It is on for sign up, login and reset. If Cloudflare cannot be reached the form is refused, not passed. In
  development the default is Cloudflare's published always-pass test keys;
  `TURNSTILE_DISABLED=true` turns it off for working offline. In production a
  site must either set real keys or set that switch explicitly.
- **Cache helpers:** `NoStore`, and public caching with separate browser and
  edge lifetimes. Pages for a logged-in user are `no-store` by default.
- **Purge:** an optional call that clears URLs from Cloudflare's cache.

### authweb and ui

- `authweb` holds the HTTP handlers and screens: sign up, check your email,
  verify, log in, forgot password, reset password, and the account page
  (email, password, sessions, delete), and the "confirm it's you" step. Forms
  are ordinary POST forms: Keel's own part needs no JavaScript. The Turnstile
  widget does, so with Turnstile on, the four protected forms need JavaScript
  and say so in a `noscript` note. A site passes its own page layout so the
  screens sit inside its chrome.
- `ui` gains what those screens need: button, input, field with label, hint
  and error, checkbox, alert, card, link, the auth layout and the Turnstile
  widget. Every string goes through a translation lookup with an English
  catalog.
- **Two looks.** Components take every colour, radius, shadow, border and
  font from tokens. Two complete token sets are built, both neutral and
  Stripe-like, in light and dark. A dev-only page shows the components and
  the real login screen in either look. The owner picks one at the phase
  review; the other is deleted. Because looks are only tokens, nothing is
  built twice and there is no stop in the middle of the phase.

### Example site

Wires all of it: Redis, the security middleware, mail capture, `authweb`
mounted, a page that needs login, and a seed that creates a verified dev user.

## Settings added

`SITE_URL`, `REDIS_URL`, `REDIS_KEY_PREFIX`, `MAIL_FROM`, `SMTP_HOST`,
`SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `TURNSTILE_SITE_KEY`,
`TURNSTILE_SECRET_KEY`, `TURNSTILE_DISABLED`, `GOOGLE_CLIENT_ID`,
`GOOGLE_CLIENT_SECRET`, `CLOUDFLARE_ZONE_ID`, `CLOUDFLARE_API_TOKEN`,
`KEEL_TEST_REDIS_URL`. Each is read only by the package that needs it, so a
site that does not use Google or Cloudflare purge sets nothing for them.

## Done means

1. On Windows, in the example site: sign up, open the message at `/dev/mail`,
   verify, log in, change the password, see and end sessions, log out, reset
   the password, delete the account.
2. The hello-world htmx button still works with the policy enforced, and the
   browser console shows no policy violations on any page.
3. Tests cover: sessions (rotation, expiry, ending one and all), CSRF, rate
   limits and backoff, identical responses for known and unknown addresses on
   sign up, login and reset, token single use and expiry, password rehash,
   the Google flow against a fake provider including the take-over case,
   client IP trust, the security headers, Turnstile against a fake server,
   mail capture and header-injection refusal, and security events.
4. An end-to-end test drives the production binary through sign up,
   verification, login and logout. It reads the verification email from a
   small fake SMTP server the test runs on loopback, so the real SMTP sender
   is exercised too.
5. `dev test` passes on Windows and in the Linux container. `go vet`,
   `gofmt` and `govulncheck` are clean.
6. `SECURITY.md` lists every protection with its file, and
   `DEPENDENCIES.md` lists the three new dependencies.
7. Two looks are ready to compare on a dev-only page.

## Known limits, stated up front

- Another process on the same server can connect to a site's port directly
  and send its own `X-Real-IP`. Closing that needs a Unix socket with file
  permissions or a shared secret from Nginx, which is decided with the server
  layout in phase 10.
- `http.CrossOriginProtection` lets through requests that carry neither
  `Sec-Fetch-Site` nor `Origin`. Every current browser sends one of them;
  such requests come from tools, which do not carry the visitor's cookies.
- The common-password list is short. Checking against a large breached list
  would mean either a large data file or a call to an outside service.
- The first admin is created by the seed in development. A command to grant
  the admin role on a server comes with the admin panel in phase 7.
- Links in emails carry their token in the URL, so the token appears in
  Nginx's and Cloudflare's access logs. Tokens are single use and short
  lived, and Keel's own logs drop query strings. Keeping them out of Nginx's
  log is part of the Nginx configuration in phase 10.
- On the Windows CI job the Redis-backed tests do not run. They run on the
  owner's Windows machine and in the Linux CI job.

## Changes made while building

- htmx 4's core works under the enforced policy; this was checked in a
  browser. Option A stands with no fallback needed.
- Tailwind was scanning only Keel's `ui` folder, so classes used by the
  account screens were missing. `devkit` now lists every Keel folder with
  markup, and a test fails if one is left out.
- The two looks are "Harbor" (the default: cool blue-grey, cobalt accent,
  soft shadows, system fonts) and "Graphite" (`data-look="b"`: neutral greys,
  ink-black primary buttons, teal links, flat, Inter 4.1 vendored).
- `auth.CreateVerifiedUser` was added for seeds and operator tools; it is
  never reachable from a public form.
- `config.Loader.Problem` lets a package report its own setting problems
  together with the rest.
- The device cookie is issued at every login from a browser that has none,
  and a "new login" email is sent only when the account had logged in before.
- Sign-up emails are capped at three per address per hour, like reset.
- A database migrated before phase 1's `search_path` fix needs its site
  tables moved from the `keel` schema to `public` once.

### Changes after the independent review

A fresh reviewer read the finished branch and found one critical and seven
important defects. All were fixed, each with a test that failed first.

- **The sign-up form asks for the address only.** The password is chosen on
  the page the emailed link opens. Before, a sign-up carried its password, so
  someone who started a sign-up for another person's address would have known
  the account's password if that person opened the wrong email.
- **A password reset or change revokes everything older**: other sessions,
  other browsers' device cookies, and every unused emailed link, including a
  pending email change, which previously survived a reset and let an attacker
  finish moving the account.
- **Confirming an email change needs a login** as well as the link.
- **Revocation no longer depends on Redis.** The account records when its
  password last changed, and older sessions are refused even if Redis could
  not delete them.
- **Login limits are counted before the password is checked**, in one atomic
  step, and given back on success. Before, simultaneous guesses could all be
  checked before any was counted.
- **Clients are counted by IPv4 address or IPv6 /64 network.**
- **Google login never replaces a linked identity**, and attaches to an
  existing account by address only when Google runs the mailbox (a
  `gmail.com` address or the account's Workspace domain). The owner is
  emailed when a link is made.
- **Request text is cleaned before it is stored.** A malformed User-Agent
  used to make security-event writes fail silently.
- **Only ASCII email addresses are accepted.**
- **Pages for a logged-in visitor are `no-store` by default.**
- **A production build refuses to start in any mode but production.**
- The Google state cookie carries the `__Host-` prefix, and logout and
  session-ending events record the request's IP and user agent.

### The owner's choices at the phase review

The owner approved phase 2 on 2026-12-28 and chose look A, "Harbor". Look B
("Graphite"), its tokens, the look switch and the vendored Inter font were
removed. `/dev/looks` stays as a development component preview.

## Left to the builder

File and function names, the Lua script's exact form, table indexes, the
layout of the dev-only pages, the wording of emails and screens, and how the
"new device" check is stored.

## Calls made by the designer, not the owner

- No CSRF tokens; Go's built-in protection is used, as the brief preferred.
- `mail` is built in this phase.
- Screens live in a separate `authweb` package.
- Email is sent from an in-process queue until phase 5.
- An account exists only once its address is verified; a sign-up is held as
  pending until then. Verifying does not log the person in.
- User ids are 64-bit numbers, not UUIDs. Every later table refers to them,
  so this is hard to change. They are simpler and faster; the cost is that an
  id reveals roughly how many accounts exist, so ids are not put in public
  URLs, and the API in phase 9 can add a random public id if needed.
- Email addresses are normalised by trimming and lower-casing only.
- Sensitive actions need a login within the last ten minutes.
- A device cookie drives the "new login" email and the lockout protection.
- Windows CI skips Redis-backed tests.
- SMTP without TLS is allowed only to a loopback host.
- Publicly cached pages use a fixed policy without a nonce.
- Account deletion is immediate, with a hook for the site's own data.
- Session lifetimes of 14 days idle and 60 days total.
- argon2id at 64 MiB, 2 passes, 2 threads, two at a time per site.
- Password rules: 10 to 128 characters and a short common-password list.
- Backoff per address and IP, plus a wider per-address limit that the
  device cookie exempts, instead of account lockout.
- Rate limits and sessions fail closed when Redis is down.
- Google profile read from the userinfo endpoint.
- `REDIS_KEY_PREFIX` and `SITE_URL` are required settings.
- The look is chosen at the phase review from two token sets, not at a stop
  in the middle of the phase.
