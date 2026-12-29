# Security

Keel includes two-step login, an admin panel, upload checks, payment
webhooks, API tokens and deployment templates for Nginx and systemd.
This document points to the implementation of each protection. Before a
deployment, review the [known limits](#known-limits) and
[integration checks still needed](#not-yet-proven-against-the-real-thing).

For a suspected vulnerability, [report it privately](#reporting-a-problem).

## Passwords

| Protection | What it does | Where |
|------------|--------------|-------|
| argon2id | Passwords are hashed with argon2id (64 MiB, 2 passes, 2 threads) and stored in the standard encoded form with their settings. | `auth/password.go` (`hasher.hash`) |
| Rehash on login | A hash made with weaker settings than today's is replaced when its owner next logs in. | `auth/password.go` (`verify`), `auth/flows.go` (`Login`) |
| Hashing is bounded | At most two hashes run at once per site, so a burst of logins cannot exhaust memory. A stored hash that asks for absurd memory is refused. | `auth/password.go` (`derive`, `parseHash`) |
| Password rules | 10 to 128 characters, not the email address, not a simple run or repeat, not on a short list of common passwords. | `auth/password.go` (`CheckPassword`) |
| Never echoed | A password field never renders its value back into a page. | `ui/components.go` (`inputAttrs`) |

## Sessions and cookies

| Protection | What it does | Where |
|------------|--------------|-------|
| Server-side sessions | A session is a record in Redis. The cookie holds only a random 32-byte ID. | `auth/sessions.go` |
| Stored hashed | Redis keys are the SHA-256 of the session ID, so a copy of Redis holds no usable cookies. | `auth/sessions.go` (`sessionID`), `auth/store.go` (`tokenHash`) |
| Locked-down cookies | `Secure`, `HttpOnly`, `SameSite=Lax`, no `Domain`, and the `__Host-` name prefix. The plain-HTTP form exists only in a development build. | `auth/middleware.go` (`cookie`), `example/internal/site/site.go` (`Insecure: devmode.Enabled`) |
| New ID on login and privilege change | Every login gets a new session; confirming identity and changing the password replace the session's ID. | `auth/sessions.go` (`rotate`), `auth/flows.go` |
| Lifetimes | A session ends after 14 days unused or 60 days in total. | `auth/sessions.go` (`expired`, `ttl`) |
| Session list and "log out everywhere" | The account page lists sessions and can end one or all others. One account can never end another's. | `auth/sessions.go` (`Sessions`, `EndSession`, `EndOtherSessions`) |
| Password change revokes everything older | Changing or resetting a password ends every other session, deletes other browsers' device cookies and kills every unused emailed link of the account, including a pending email change. | `auth/store.go` (`revokeCredentials`), `auth/flows.go` (`ChangePassword`, `ResetPassword`) |
| Revocation does not depend on Redis | The account records the time its password last changed; a session authenticated before it is dead even if Redis could not delete it. | `auth/sessions.go` (`Authenticate`), `keel.users.sessions_valid_after` |
| Logged-in pages are not cached | Any response for a logged-in visitor is marked `no-store` unless the handler says otherwise. | `auth/middleware.go` (`LoadUser`) |
| Recent login for sensitive actions | Changing email or password and deleting the account need a login within ten minutes; otherwise the person confirms with their password or through Google. | `auth/flows.go` (`recent`, `ConfirmIdentity`), `auth/google.go` |
| Malformed cookies are harmless | A cookie that is not exactly the shape of a session ID never reaches Redis and means "logged out". | `auth/store.go` (`validToken`), `auth/sessions.go` (`Authenticate`) |
| Session store down is not "logged out" | If Redis cannot be reached, a request with a session cookie gets a 503. | `auth/middleware.go` (`LoadUser`) |

## No account enumeration

| Protection | What it does | Where |
|------------|--------------|-------|
| Sign up | Always answers "check your email". A known address gets an email saying it already has an account. | `auth/flows.go` (`SignUp`), `authweb/handlers.go` (`signup`) |
| Accounts exist only after verification | A sign-up keeps only the address. The account is created, and its password chosen, on the page the emailed link opens, so starting a sign-up for someone else's address gains nothing whichever email they open. | `auth/flows.go` (`SignUp`, `VerifySignUp`), `authweb/handlers.go` (`verifyForm`, `verify`) |
| Login | One error and one status for a wrong address and a wrong password. An unknown address costs one password hash. | `auth/flows.go` (`Login`), `authweb/handlers.go` (`login`) |
| Password reset | Always answers "if that address has an account, a link is on its way". | `auth/flows.go` (`RequestPasswordReset`), `authweb/handlers.go` (`forgot`) |
| Email change | Same answer whether the new address is free or taken. Confirming needs the link and a live session of the same account. | `auth/flows.go` (`RequestEmailChange`, `ConfirmEmailChange`) |
| ASCII addresses only | Addresses with letters outside ASCII are refused: some lower-case to or look like ASCII letters, and mail to them could not be delivered. | `auth/auth.go` (`NormalizeEmail`) |
| Email after the response | Mail is queued and sent after the response, so timing does not show whether an email was sent. | `mail/queue.go`, `authweb/notifier.go` |

## Tokens in emailed links

| Protection | What it does | Where |
|------------|--------------|-------|
| Random, hashed, single use | Tokens are 32 random bytes; only their SHA-256 is stored; one SQL statement marks a token used, so two simultaneous uses cannot both succeed. | `auth/store.go` (`randomToken`, `newToken`, `useToken`) |
| Short lived | Verification 24 hours; reset and email change one hour. | `auth/store.go` (`signUpLinkLife`, `shortLinkLife`) |
| Looked up by hash | A token is found by its hash, so the secret is never compared byte by byte against stored data. The Google state value is compared in constant time. | `auth/store.go` (`tokenHash`), `auth/google.go` (`GoogleCallback`) |
| Link scanners cannot spend a link | An emailed link opens a page with a form; only posting it uses the token. A refused attempt (a weak password, the wrong account) does not spend it either. | `authweb/handlers.go` (`verifyForm`, `emailConfirmForm`), `auth/store.go` (`peekToken`) |
| Links use the site's own address | Links are built from `SITE_URL`, never from the request's Host header. | `web/site.go` (`Abs`), `authweb/notifier.go` (`link`) |
| No Referer leak | Pages reached through a token send `Referrer-Policy: no-referrer` and `Cache-Control: no-store`. | `authweb/authweb.go` (`tokenPage`, `write`) |

## Rate limiting and bot checks

| Protection | What it does | Where |
|------------|--------------|-------|
| Limits by client | Sign up 5 per hour, login 10 per minute, reset 5 per hour, per client IP. | `authweb/authweb.go` (`Mount`), `ratelimit/ratelimit.go` (`ByIP`) |
| Login backoff | Per address and client: the fifth attempt in a row starts a 30-second wait that doubles up to 15 minutes; attempts during a wait are refused without checking the password. Identical for addresses with no account. The "confirm it is you" step is limited the same way. | `auth/flows.go` (`Login`, `ConfirmIdentity`, `loginBackoff`), `ratelimit/ratelimit.go` (`Attempt`) |
| Spread-out guessing | After 20 failures on one address in an hour, logins are refused unless the browser carries that account's device cookie, so the owner is not locked out. A reset clears it. | `auth/flows.go` (`Login`, `ResetPassword`), `auth/store.go` (`deviceKnown`) |
| Counted before checked | Both limits are taken in one atomic step before the password is looked at, and given back on success, so a burst of simultaneous guesses cannot get ahead of the count. | `ratelimit/ratelimit.go` (`Attempt`, `Allow`, `Refund`), `auth/flows.go` (`Login`) |
| Clients, not addresses | A client is one IPv4 address or one IPv6 /64 network, so a host cannot step around a limit by rotating addresses. | `ratelimit/ratelimit.go` (`IPKey`) |
| Email caps | At most three emails per hour: per address for sign up and reset, per account for email change. Over the cap the answer is unchanged and nothing is sent. | `auth/flows.go` (`mailAllowed`) |
| Fails closed | When Redis is unreachable, limits answer 503; they never let a request through unchecked. | `ratelimit/ratelimit.go` (`ErrUnavailable`, `ByKey`) |
| Keys hashed, prefixed, expiring | Limit keys are hashed, start with the site's prefix and always expire. | `ratelimit/ratelimit.go` (`redisKey`), `kredis/kredis.go` (`Key`) |
| Turnstile | Sign up, login and reset verify a Turnstile token server-side. Failure or an unreachable Cloudflare refuses the form. The token must be for this site's host. | `cloudflare/turnstile.go` (`Verify`), `authweb/authweb.go` (`botCheck`) |
| Turnstile cannot be forgotten | In production the site refuses to start without Turnstile keys unless it is switched off explicitly; Cloudflare's test keys are refused. | `cloudflare/turnstile.go` (`LoadTurnstileConfig`) |
| Visitors cannot fake their IP | The client IP comes from `X-Real-IP` only when the connection is from loopback (Nginx); `X-Forwarded-For` is never read. | `web/clientip.go` |

## Browser protections

| Protection | What it does | Where |
|------------|--------------|-------|
| Content Security Policy | `default-src 'none'`; scripts only with a per-request nonce; styles, fonts, images and connections from the site; forms only to the site; no framing. Extra sources must be plain HTTPS origins. | `web/security.go` (`SecureHeaders`) |
| No eval | Templates may not use the three htmx features that need `eval`; a test scans every template. | `internal/deps/htmx_test.go` |
| No inline code | Pages carry no inline scripts, styles or handlers; tests check every screen, every component and the kitchen sink. | `ui/ui_test.go`, `ui/components_test.go`, `ui/kitchensink/on_test.go`, `authweb/authweb_test.go` |
| Cached pages | Publicly cached pages use a fixed policy without a nonce, and a response that sets a cookie is never marked cacheable. | `web/security.go` (`StaticPolicy`), `cloudflare/cache.go` (`CachePublic`) |
| Other headers | HSTS (production), `nosniff`, referrer policy, `X-Frame-Options`, Permissions-Policy, Cross-Origin-Opener-Policy. | `web/security.go` |
| CSRF | State-changing requests from another origin are refused by the standard library's cross-origin protection. Logout and every account action are POSTs. | `web/security.go` (`CSRF`), `authweb/authweb.go` (`Mount`) |
| Host check | In production, requests for any host but the site's own are refused. | `web/site.go` (`RequireHost`) |
| Safe return paths | The "next" address after login must be a path on this site. | `authweb/authweb.go` (`safeNext`) |
| One-time messages | What happened after an action travels in a short-lived cookie (`HttpOnly`, `SameSite=Lax`, `__Host-` on HTTPS), not in the address, so a link cannot make the site say it. The cookie is not signed: its text is only ever shown escaped, to the browser that holds it, and is capped in size and count. A page that shows one is marked `no-store`. | `web/flash.go` (`Flash`, `Notify`, `TakeFlash`), `authweb/authweb.go` (`notify`) |
| Messages are never cached for everyone | A response that carries a one-time message, in the page, in a header or in the cookie, is marked `no-store` when it starts, after the handler has set its own headers, and loses its CDN caching header. A handler that marks a page public cannot leak one visitor's message. | `web/flash.go` (`flashWriter.decide`) |
| Table links stay on the site | Sort and page links are built from the path as the browser sent it, still encoded, and never start with two slashes, which a browser would read as another site. | `ui/paging.go` (`URLWith`) |
| A confirm cannot be answered by accident | For 0.4 seconds after a dialog opens, pointer clicks on its backdrop and on the confirm buttons are ignored, so the second click of a double-click neither closes it nor answers it. A form marked to ask is held back from every other listener until the answer, and an answer covers exactly one submit. | `ui/assets/js/keel.js` (`justOpened`, `KeelConfirm`) |
| Toasts are text | A toast's text is set with `textContent`, never as HTML, and the header that carries it is ASCII-escaped JSON. | `ui/assets/js/keel.js` (`KeelToaster.show`), `web/messages.go` (`toastHeader`) |
| Toasts stay usable over a modal | Everything outside an open modal is inert. While one is open, toasts are shown inside it, so they can be read, focused and dismissed, and a click on one does not close the modal. | `ui/assets/js/keel.js` (`toastHome`, `settleToasts`) |
| Keel's own script is constrained | `keel.js` and `theme.js` may not use `eval`, build HTML from strings, make network requests, or touch storage beyond the one theme key. A test scans both files. | `ui/script_test.go` (`TestScriptsObeyTheRules`) |
| Script tested under the policy | The components are exercised in a real browser behind the real Content Security Policy; any violation fails the test. | `ui/kitchensink/on_test.go` (`TestComponentsInARealBrowser`), `ui/assets/dev/selftest.js` |
| Error pages reflect nothing | Error pages show fixed text chosen by status. Nothing from the request is echoed. A failure while rendering one falls back to plain text. | `web/errors.go` (`Error`), `ui/feedback.go` (`ErrorPages`) |
| Errors on htmx requests | A failed htmx request, boosted or not, gets a toast and is told to change nothing (`HX-Reswap: none`, `HX-Push-Url: false`), never a page swapped into part of another page. htmx marks a boosted link that replaces one part of the page exactly like a page load, so no exception is made for boosted requests; only a restore from history gets the page. The browser test checks it on a table whose links select one part of the answer. | `web/errors.go` (`Error`), `ui/assets/dev/selftest.js` |
| Sort keys are an allowlist | A table's sort column from the address must be one the page lists, exactly; page numbers must be plain positive numbers and are capped. | `ui/paging.go` (`ParseSort`, `ParsePage`, `NewPager`) |
| Head tags and JSON-LD | Every value in the head is escaped; addresses that are not http or https are left out; JSON-LD is encoded so a value cannot close its script element. JSON-LD is data, not code, and needs no nonce. | `seo/head.templ` (`Head`), `seo/seo.go` (`webAddress`) |
| Staging stays out of search engines | Only a production site is indexable, and `SITE_NOINDEX=true` turns it off there too: every page is marked `noindex`, `robots.txt` disallows everything, the sitemap is empty. | `seo/seo.go` (`LoadConfig`, `Site.Page`), `seo/files.go` |
| Actions are never links | Menu items that change something (log out) are POST forms, so the cross-origin check covers them. | `ui/overlay.templ` (`MenuButton`) |
| Confirm is a convenience | The confirm dialog needs the script. Anything that must not happen by one click has a server-side step as well: account deletion asks for the word DELETE. | `ui/overlay.go` (`Confirm`), `authweb/handlers.go` |
| Output escaping | Screens are templ components, which escape all dynamic text. Nothing bypasses it. Links go through `templ.URL`, which refuses `javascript:` addresses. | `ui/components.templ`, `authweb/screens.templ` |
| Form size limit | Posted forms are capped at 64 KB. | `authweb/authweb.go` (`form`) |
| Not indexed | Account screens ask search engines not to index them. | `authweb/authweb.go` (`write`) |

## File uploads

| Protection | What it does | Where |
|------------|--------------|-------|
| Bytes never pass through the server | A file goes from the browser to R2 through signed links. The Go server hands out instructions and checks results. | `storage/begin.go`, `storageweb/storageweb.go` |
| Keys the visitor cannot choose | The object key is `<kind>/<year>/<month>/<26 random characters>.<ext>`, made by the server. The extension comes from the detected type. The visitor's file name is cleaned and kept only as text. | `storage/begin.go` (`start`), `storage/storage.go` (`cleanName`) |
| Type from the bytes, twice | The type is worked out from the file's first 4 KiB by Keel's own signature table, before anything is uploaded, and must be on the kind's list. The same check runs again on the stored object; a mismatch deletes it. The browser's stated type is never used. SVG and HTML are in no list. A video's first box must state a plausible length, so a program or a script that merely holds a video's four letters in bytes its own format leaves free does not pass. | `storage/sniff.go`, `storage/begin.go`, `storage/complete.go` |
| Names cannot mislead | A stored file's name always ends in an extension of its detected type: one is added when it does not (`setup.exe` that passed as a video becomes `setup.exe.mp4`). A download is therefore never saved as something the file is not. | `storage/sniff.go` (`fitName`), `storage/begin.go` |
| Size limit | Every kind has a required size limit, checked when the upload starts. Every part link fixes its exact `Content-Length`. Before the parts are joined, R2's own list must show each part at exactly the agreed size. | `storage/begin.go`, `storage/complete.go` |
| Links for one part, briefly | A signed link is for one part number of one upload, lasts 15 minutes, and stops working when the upload is finished or cancelled, so a checked file cannot be overwritten through an old link. Links are only made for part numbers that belong to the upload. | `storage/r2.go` (`SignPart`), `storage/begin.go` (`PartLinks`) |
| Parts are not taken on trust | The server asks R2 which parts arrived and joins exactly that list; a part replaced in between makes the join fail. | `storage/complete.go` |
| Private by default | Everything is uploaded to the private bucket. A public kind is copied to the public bucket only after every check has passed. | `storage/complete.go` |
| Signed downloads | A private file is read through a signed link for one object, 15 minutes by default, 24 hours at most. `storage` never decides who may ask: the site checks ownership first, and answers "not found" for someone else's file. | `storage/files.go` (`URL`), `example/internal/site/handlers.go` (`ownFile`) |
| Other accounts see nothing | Every endpoint is tied to the logged-in account; another account's upload id gets 404, the same as one that does not exist. Ids in URLs are 128 random bits, not row numbers. | `storage/storage.go` (`load`), `storageweb/storageweb.go` |
| Pictures cannot exhaust memory | A picture's stated dimensions are checked against the kind's pixel limit (24 megapixels by default) before any pixel is decoded, files over 64 MiB are not decoded at all, and one picture is resized at a time. | `storage/image.go`, `storage/complete.go` |
| No metadata in resized pictures | Variants are encoded afresh, so they carry no EXIF data such as GPS position. `DropOriginal` deletes the uploaded picture and keeps only the variants. | `storage/image.go`, `storage/complete.go` |
| Abuse limits | Starting uploads is limited to 60 an hour per account, and asking for a check, which makes the server question R2, to 600. An account has at most 20 unfinished uploads; unfinished uploads are removed after 24 hours. Request bodies are capped at 64 KiB and unknown JSON fields are refused. Refused uploads are logged with the account and the reason, never with what was sent. | `storageweb/storageweb.go`, `storage/begin.go`, `storage/sweep.go` |
| Deleting an account deletes its files | The account's files are marked for deletion in the same transaction that deletes the account, and no upload can start for it afterwards. | `storage/files.go` (`DeleteOwner`) |
| Own request signing, tested | Keel signs R2 requests itself with HMAC-SHA256 from the standard library. A signing mistake makes R2 refuse a request; it cannot make R2 accept one. The signer is tested against Amazon's published examples and against signatures made by the AWS SDK. The secret is used only as an HMAC key and never appears in a URL, a log or an error. | `storage/internal/sigv4`, `storage/r2_test.go` |
| The dropzone's script | Same written rules as `keel.js`, with one difference: it makes network requests in exactly two places, to the endpoint the server rendered and to a link that endpoint returned. Part requests carry no cookies and no extra headers. A test enforces all of it. | `storageweb/assets/js/upload.js`, `storageweb/script_test.go` |
| Policy additions are narrow | `connect-src`, `img-src` and `media-src` gain the storage address only. `LocalPreviews` adds `blob:` to pictures and media and to nothing else. | `web/security.go`, `storage/r2.go` (`Policy`) |
| The folder driver stays in development | `STORAGE_DRIVER=disk` is reported as a settings problem by a production build. Its links are HMAC-signed and expire; its files are served with `nosniff` and a sandbox policy, private ones with caching forbidden; its keys cannot leave the folder. | `storage/config.go`, `storage/disk.go` |

## Background jobs, queued mail and video

| Protection | What it does | Where |
|------------|--------------|-------|
| Two workers never claim the same job | A job is a row. Workers claim rows with `FOR UPDATE SKIP LOCKED`. A job written inside a transaction exists only if the transaction commits. A job can still run twice after a takeover (below); handlers must be safe to run again. | `jobs/worker.go` (`claim`), `jobs/jobs.go` (`Enqueue`, `In`) |
| A crash is recovered from | A job still marked running after its time limit plus a minute is taken over by another worker, or given up if that was its last attempt. An attempt never runs longer than the limit stored with the job, and a late attempt's result names its attempt, so it cannot overwrite the newer one. A server that stops puts its running jobs back, for handlers that return when their context ends. | `jobs/worker.go` (`rescue`, `execute`, `record`) |
| One bad job cannot take the server down | A panic in a handler is caught and counted as a failure. Every attempt has a time limit. | `jobs/worker.go` (`call`, `execute`) |
| Private payloads are wiped | A kind marked `Forget` has its payload emptied when the job ends or is given up, and such a job cannot be run again by hand. Queued mail uses it. | `jobs/worker.go`, `mail/outbox/outbox.go` |
| Queued mail leaves little behind | The mail log holds the recipient, the subject and the outcome, never the text. The reason stored for a failed delivery is one of a few fixed phrases, never the mail server's own words, which can repeat the address. | `mail/outbox/outbox.go` (`deliver`), `mail/queue.go` (`Reason`) |
| ffmpeg reads only what Keel hands it | Every ffmpeg run names the container Keel detected from the file's own bytes instead of letting ffmpeg guess, allows local files only (no network, no playlists that point elsewhere, no QuickTime references to other files), reads no keyboard input, is stopped when the caller's context ends (the job's time limit), and is started directly with no shell. It is given a minimal environment, not the server's, which holds the database address and keys. Inputs are temp files with names the server chose. | `media/media.go` (`input`, `run`, `childEnv`) |
| Copies carry no tags | The MP4 copy and the poster are written without the original's metadata, such as where it was filmed, and without the lines that name the server's ffmpeg version. | `media/media.go` (`Transcode`, `Poster`) |
| A video's stated length is not trusted | The example's video job cuts the copy off just past the site's limit, so a file that states no length, or a false one, cannot hold the media worker. | `example/internal/site/videos.go` |
| Old account records are removed | Used and expired single-use links go after a week, browsers not seen for 180 days are forgotten, and security events are kept for a year. | `auth/cleanup.go` |

## Payments

| Protection | What it does | Where |
|------------|--------------|-------|
| Card details never reach the site | Payment happens on the provider's page. The site stores what was bought, never how it was paid. | `payments/stripe/stripe.go` |
| Webhooks are verified | The body is capped at 1 MiB, and the signature and a five-minute tolerance are checked before the body is parsed. A refused webhook changes nothing and is answered with a fixed sentence. | `payments/stripe/webhook.go` |
| The provider is the truth | For every handled event the object is read from Stripe again; the event's own snapshot is never used. | `payments/stripe/webhook.go` |
| Safe to receive twice | Each event is applied in one transaction that first records its id; a second delivery finds the record and does nothing. Applying is also idempotent on the provider's own ids, so a replay under a new id changes nothing. | `payments/apply.go` |
| An event cannot name someone else's account | An event is believed only when it names a customer this site created, for the account it was created for. The id a browser could set at checkout is never read. | `payments/apply.go` (`account`) |
| Late news does not undo newer news | An older reading of a subscription never replaces a newer one. | `payments/apply.go` |
| Live keys stay out of development | A live Stripe key is refused unless this is a production build running as production. Keys never appear in errors or logs. | `payments/stripe/stripe.go` (`checkKey`) |
| Deleting an account ends its subscriptions | The account's Stripe customer is deleted with the account, or the deletion fails. | `payments/checkout.go` (`DeleteOwner`) |
| Checkout and the portal | Both need a login, are limited per account, and refuse when the limiter cannot be reached. The page shown after checkout grants nothing; it only reads what the webhook wrote. Provider errors are never shown to visitors. | `paymentsweb/paymentsweb.go`, `paymentsweb/handlers.go` |
| Reminders go out once | A reminder about access that is ending is marked as sent before it is handed over, by an update that names the stage it replaces, so two servers cannot both send it. | `payments/reminders.go` |

## Two-step login

| Protection | What it does | Where |
|------------|--------------|-------|
| No session before the second step | After the password (or Google) is accepted, a five-minute pending token is all that exists, stored hashed in Redis and held in its own cookie. It opens nothing. The session, with a new id, is created when the code is accepted. | `auth/twofactor.go`, `auth/middleware.go` |
| Codes work once | TOTP per RFC 6238, one step either side. An accepted code, and any older one, is refused afterwards by one atomic update. | `auth/totp.go`, `auth/twofactor.go` |
| Secrets are encrypted at rest | AES-256-GCM under `AUTH_SECRET_KEY`, bound to the account's id. Without the key two-step login is not offered. | `auth/totp.go` |
| Recovery codes | Ten, random, shown once, stored as SHA-256, compared in constant time, single use. Using one emails the owner. | `auth/twofactor.go` |
| Attempts are limited | Counted per account before the code is looked at, with pauses that double up to fifteen minutes. A browser the account has used before has its own count, so a stranger cannot lock the owner out. | `auth/twofactor.go` |
| Nothing leaks before the password is right | Whether an account has two-step login cannot be seen until its password is correct. | `auth/twofactor.go` |
| Changes end other sessions | Switching two-step login on or off ends the account's other sessions, writes a security event and emails the owner. | `auth/twofactor.go` |
| The QR code | Drawn on the server as SVG, with no script and no inline style. | `auth/internal/qr`, `authweb` |

## The admin panel

| Protection | What it does | Where |
|------------|--------------|-------|
| Admins only | A visitor who is not logged in is sent to log in; a logged-in account that is not an admin gets the same answer as for a page that does not exist. | `admin/admin.go` (`guard`) |
| Two-step login is required | The panel opens only for a session that passed two-step login. `admin.New` refuses to start without the key for it unless the site sets `PasswordOnly`, which the example does in development builds only. | `admin/admin.go`, `auth/middleware.go` (`RequireTwoFactor`) |
| A short, fresh session | The session must have started within twelve hours and the password must have been confirmed within thirty minutes. | `auth/middleware.go` (`RequireFresh`) |
| Everything is audited | Every request that changes something leaves a line in `keel.admin_audit`: who, what, on what, from where, and whether it worked. The panel writes it itself, also for a site's own sections, for a handler that records nothing, and for one that panics. Text in a line is made storable first, so a line is never lost to bytes the database refuses. | `admin/audit.go` |
| Operator actions name their admin | Changing a role, suspending, deleting, sending a reset: each goes through `auth`, which refuses without an admin behind the request, writes a security event on the account naming the admin, and will not let an admin demote, suspend or delete themselves. | `auth/operator.go`, `admin/users.go` |
| Using the site as an account | Needs a reason, lasts thirty minutes at most, is a separate marked session, shows a bar on every page, and is recorded on both accounts. While it lasts the admin cannot change the account's password, email or two-step login, delete it, make access tokens, or open the panel. It is never possible on another admin. | `auth/acting.go`, `admin/acting.go` |
| Nothing from a request becomes SQL | A table's search text and filter values are parameters. A sort or filter key only chooses between expressions the site wrote; a value that is not one of a filter's options is ignored. | `admin/sql.go`, `admin/resource.go` (`query`) |
| Exports cannot run in a spreadsheet | A CSV cell that starts with `=`, `+`, `-` or `@` gets a leading apostrophe. Every export is audited. | `admin/resource.go` (`csvSafe`) |
| Private job details stay private | The payload of a job kind marked private (queued mail) is never shown. | `admin/standard.go` (`jobs`) |
| Maintenance mode | Answers 503 to everyone but admins, and to every API request; logging in, the panel, health checks and payment webhooks stay up. A database hiccup never flips the switch: the last known value is kept. | `settings/settings.go` |

## Access tokens and the JSON API

| Protection | What it does | Where |
|------------|--------------|-------|
| Tokens are stored as hashes | `kpat_` and 32 random bytes; only the SHA-256 is stored. The token is shown once, in the answer to the request that made it, never in a cookie, an address or a log. | `api/tokens.go`, `apiweb/apiweb.go` |
| One answer for every bad token | Missing, malformed, unknown, revoked, expired and suspended-account tokens get the same 401. A database failure is a 503, never a 401. | `api/middleware.go` |
| Bearer only | A session cookie never opens a route behind the bearer check, so there is nothing for another site to forge. A token is read from the `Authorization` header only. | `api/middleware.go`, `auth/withuser.go` |
| Scopes and limits | A token can only be given scopes the site offers. Requests are limited per token and, before a token is known, per address. | `api/middleware.go` |
| Strict JSON | The content type is checked, the size is capped, and unknown fields, trailing data and wrong types are refused. Errors never repeat a value that was sent. | `api/json.go` |
| Making a token | Needs a recent login. A token cannot make or list tokens, and neither can an admin using the site as the account. | `apiweb/apiweb.go` |

## Languages and the cookie banner

| Protection | What it does | Where |
|------------|--------------|-------|
| A language redirect cannot leave the site | Only paths that start with exactly one slash are touched, and every redirect is written with one leading slash. Only listed languages are prefixes. | `i18n/localize.go` |
| No redirect by browser language | A visitor is only ever redirected to a language they chose themselves. | `i18n/localize.go` |
| Nothing optional loads before consent | `legal.Script` and `legal.When` render nothing until the category is allowed. The consent cookie's parser refuses malformed, oversized, old and future-dated values. Refusing is as easy as accepting. | `legal/legal.go`, `legal/banner.templ` |

## Backups, alerts and metrics

| Protection | What it does | Where |
|------------|--------------|-------|
| The database password never reaches a command line | `pg_dump` and `pg_restore` get the connection through their environment. The password is scrubbed from errors, logs and the backup record. | `ops/pgtools.go` |
| Backups go to the private bucket | Using the public bucket is refused at start-up. The dump file on disk is owner-only and removed afterwards. | `ops/backupconfig.go`, `ops/backup.go` |
| A backup is proven, not assumed | The restore test checks the stored copy's size and SHA-256, restores it into a scratch database whose name can never be a real one, checks it and drops it. A missed backup raises an alert. | `ops/restore.go` |
| Alerts hold nothing a visitor sent | A panic alert names the route's pattern, never the address, and carries no query string, header, cookie or body. The webhook is HTTPS only outside development and signed. | `ops/alert.go` |
| Metrics are for the server itself | `/metrics` answers this machine only; anyone else needs `METRICS_TOKEN`, compared in constant time. A request that came through the proxy is never treated as local. Routes are named by their pattern, never by the address asked for. | `ops/metrics.go` |

## Deployment

| Protection | What it does | Where |
|------------|--------------|-------|
| Loopback only, however it is started | The server opens its port on 127.0.0.1, or takes a socket from systemd and refuses it unless it is a TCP socket on 127.0.0.1. | `web/server.go` |
| The visitor's address cannot be forged | Nginx sets `X-Real-IP` on every request and takes the address from Cloudflare's header only for connections from Cloudflare's published ranges. The list is fetched by a command that refuses anything that is not a narrow address range. | `example/deploy/nginx/`, `devkit/cloudflare.go` |
| Tokens stay out of the access log | The Nginx log format leaves out the query string, where emailed links carry their token. Both server blocks use it. | `example/deploy/nginx/keel-http.conf`, `example/deploy/nginx/site.conf` |
| Going back works | A release starts on a database a newer release has migrated (and logs that), so the previous release can be put back after a failed deploy. A migration removed or changed in the middle of the history is still refused. | `db/migrate.go` (`plan`, `Ahead`), `devkit/deploy.go` |
| A backup before every migration | The deploy takes a database backup with the new binary before it migrates, and stops if the backup fails. Skipping it has to be asked for. | `devkit/deploy.go` |
| The deploy login is narrow | It may run two things as root: the site's binary as the site's own user (to back up and migrate), and a restart of the site's service. Every value put into a command on the server is checked against a strict pattern first. | `example/deploy/sudoers`, `devkit/deploy.go` |
| The service is boxed in | The systemd unit runs as its own user with no new privileges, a private `/tmp`, a read-only file system and no capabilities. | `example/deploy/systemd/site.service` |
| A restart drops no request | systemd holds the listening socket; the server stops accepting, answers what it already accepted, and only then shuts down. Nginx makes a new connection to the site for each request, so there are no idle connections to be closed under a request. | `web/server.go` (`serve`), `example/deploy/systemd/site.socket`, `example/deploy/nginx/site.conf` |

## Google login

| Protection | What it does | Where |
|------------|--------------|-------|
| Authorisation-code flow with PKCE | The secret half of the PKCE pair stays in Redis for ten minutes and is used once. | `auth/google.go` (`GoogleStart`, `GoogleCallback`) |
| State tied to the browser | The state in the callback must equal a cookie set when the login started. The cookie carries the `__Host-` prefix. | `authweb/handlers.go` (`googleStart`, `googleCallback`, `stateCookie`) |
| Verified email only | Google must report the address as verified. | `auth/google.go` (`googleProfile.verified`) |
| A linked identity is never replaced | An account linked to one Google account cannot be re-linked to another. | `auth/google.go` (`googleAccount`) |
| Linking by address only when Google runs the mailbox | An existing account is linked by address only for `gmail.com` addresses or the account's own Workspace domain. For any other address a "verified" flag is a fact about the past, so the login is refused and the person uses their password. The owner is emailed when a link is made. | `auth/google.go` (`authoritative`, `googleAccount`), `authweb/notifier.go` (`GoogleLinked`) |
| Profile from Google directly | The profile is read with the token received straight from Google over TLS. | `auth/google.go` (`googleProfile`) |

## Email

| Protection | What it does | Where |
|------------|--------------|-------|
| No header injection | Addresses and subjects with line breaks or control characters are refused; a recipient must be one plain address. | `mail/mail.go` (`Validate`) |
| TLS for SMTP | Mail is sent only over an encrypted connection, unless the server is on this machine. | `mail/smtp.go` (`Send`) |
| Nothing leaves in development | A development build captures mail to disk and shows it at `/dev/mail`. | `mail/capture.go`, `devmode/mail_on.go` |
| Logs without personal data | Delivery failures are logged with a reason, never the address, subject or body. | `mail/queue.go` (`classify`) |

## Security event log

Sign up, login, failed login, logout, password change and reset, email
change, session ended, identity confirmed, account deleted and Google linked
are written to `keel.security_events` with the time, IP and user agent, and
never a secret. Rows outlive the account they are about. Text taken from the
request (the user agent) is cleaned before it is stored, so a malformed header
cannot make a write fail, and a write inside a transaction uses a savepoint.
Where: `auth/store.go` (`event`, `cleanText`), called throughout `auth/flows.go`
and `auth/sessions.go`.

## Foundation (phase 1)

| Protection | What it does | Where |
|------------|--------------|-------|
| Loopback only | The server listens on `127.0.0.1` and nothing else. The address is a constant; only the port is a setting. | `web/server.go` (`loopback`, `listenLoopback`, `Run`) |
| Server timeouts | Header, read, write and idle timeouts and a header size limit are always set. | `web/server.go` (`serve`) |
| Graceful shutdown | Open requests finish before exit; streams are told the server is stopping. | `web/server.go` (`serve`, `ShuttingDown`) |
| Dev code absent from production | Dev-only code is compiled only with the `keeldev` build tag; the build command passes an explicit empty `-tags=`. | `devmode/`, `ui/assets_dev.go`, `ui/kitchensink/on.go`, `devkit/build.go` (`compileProduction`) |
| No kitchen sink in production | `/kitchen-sink`, its example routes and the self-test script are compiled only into development builds; tests check the production build and the production binary for them. | `ui/kitchensink/off.go`, `ui/kitchensink/off_test.go`, `example/cmd/server/e2e_test.go` |
| A binary runs only in the mode it was built for | A binary built with dev code exits unless `KEEL_ENV=development`. A production build exits unless `KEEL_ENV` is `production` or unset, so it can never run with another mode's weaker settings. | `devmode/devmode.go` (`Check`) |
| Production by default | An unset `KEEL_ENV` means production. | `config/loader.go` (`Env`) |
| Secrets from the environment only | The server reads the process environment and never a `.env` file. | `config/loader.go`, `devkit/env.go` |
| Secrets never printed | `Secret` prints as `[redacted]` everywhere. Config errors name settings and never include values. | `config/secret.go`, `config/loader.go` (`Err`) |
| Connection strings kept out of errors | Postgres and Redis connection failures produce fixed messages with nothing from the URL. | `db/db.go` (`DescribeConnectError`), `kredis/kredis.go` (`describeError`) |
| Parameterized SQL | Every query passes values as parameters. | `db/`, `auth/`, `example/internal/site/` |
| Site tables stay out of Keel's schema | Every connection pins `search_path` to `public`. | `db/db.go` (`PinSearchPath`), `db/migrate.go` |
| Migration integrity | Checksums, one transaction per file, a database lock, no transaction statements in files, a throwaway connection. | `db/migrate.go`, `db/sqlscan.go` |
| No serving a stale schema or half-built binary | The server refuses to start with migrations waiting or without its stylesheet. | `example/cmd/server/main.go`, `example/internal/site/site.go` (`CheckAssets`) |
| Tests cannot touch real data | Tests create throwaway `keel_test_*` databases and Redis keys under their own random prefix; they never flush. | `keeltest/db.go`, `keeltest/redis.go` |
| Panics and health checks do not leak | A panic becomes a fixed 500; a failed readiness check is only named. Details go to the log. | `web/middleware.go` (`Recover`), `web/health.go` |
| Query strings not logged | Request logs record the path only. | `web/middleware.go` (`LogRequests`) |
| Static file safety | Paths validated, dotfiles never served, GET and HEAD only, fixed content types, `nosniff`, hash-checked URLs. | `web/assets.go` |

## Supply chain

| Protection | What it does | Where |
|------------|--------------|-------|
| Approved dependencies only | A test fails if `go.mod` gains a direct dependency outside the approved list. | `internal/deps/deps_test.go` |
| Standard-library-only tooling | `devkit` and `config` may import only the standard library. | `internal/deps/deps_test.go` |
| Pinned, verified Tailwind | The Tailwind binary is fetched over HTTPS from GitHub's release hosts and its SHA-256 is checked before every use. | `devkit/tailwind.go` |
| Vendored htmx | The core and optional preload extension are served locally. A test verifies the recorded SHA-256 of each file. | `ui/ui.go`, `ui/ui_test.go` |
| No JavaScript dependencies | Keel's interactive components are one hand-written file with no imports and no build step. | `ui/assets/js/keel.js` |
| The browser test adds no dependency | The browser test starts a browser already installed on the machine with `os/exec`. Nothing is downloaded and no library is imported. | `ui/kitchensink/on_test.go` (`browser`) |
| One outside script | Turnstile's script is the only script loaded from another origin; Cloudflare does not allow it to be self-hosted. It loads only on forms that show the widget, with the page's nonce. | `ui/components.templ` (`Turnstile`) |
| One templ version | The generator version is read from `go.mod`; a build fails if generated code was stamped by another version. | `devkit/templ.go` |
| Pinned CI actions | GitHub Actions are referenced by commit hash, with read-only permissions. | `.github/workflows/ci.yml` |

## Known limits

- Another process on the same server can connect to a site's port directly
  and send its own `X-Real-IP`. Closing that needs a Unix socket with file
  permissions or a shared secret from Nginx; neither is built.
- The cross-origin check lets through requests that carry neither
  `Sec-Fetch-Site` nor `Origin`. Every current browser sends one of them.
- Links in emails carry their token in the URL. The Nginx access log format
  in `example/deploy` leaves the query string out, but Cloudflare's own logs
  and Nginx's error log (which records the whole request line when the site
  cannot be reached) can still hold it. Tokens are single use and short
  lived.
- The common-password list is short. Checking a large breached list would
  need a large data file or a call to an outside service.
- Mail sent through `mail/outbox` waits in the jobs table until a worker
  sends it, normally about a second. For that moment the message text, and
  any single-use link in it, is in the database in readable form, where
  `auth` otherwise keeps only the link's hash. The text is wiped when the
  message is sent or given up. A site that uses the in-memory `mail.Queue`
  instead loses waiting mail when the process is killed.
- A job is run at least once, so an email can be sent twice if the server
  stops between handing it to the mail server and writing that down.
- A job's stored failure reason is whatever error its handler returned.
  Handlers must not put secrets or personal data in errors.
- ffmpeg is a very large parser of untrusted files. Keel narrows what it is
  given, but its safety rests on the installed package being kept up to
  date. The video job does not run ffmpeg in a sandbox or under a separate
  user; a site that takes video from strangers should consider both.
- An account whose address is not run by Google cannot link a Google account
  yet; there is no "link Google" action for a logged-in account.
- A few visitor-facing strings (wait durations, the plain 403, 421, 429 and
  503 bodies) do not go through the translation lookup yet.
- On a developer's machine the first admin is created by the seed; on a
  server it is made with `server make-admin <email>`.
- On the Windows CI job the Redis-backed tests do not run; they run on the
  developer's Windows machine and in the Linux CI job.
- If the dev runner is killed abruptly on Windows (not with Ctrl+C), the dev
  server it started can keep running and hold its port.
- After a panic, response headers the handler had already set are kept on the
  500 response. `web.Recover` must sit inside `web.LogRequests` for a panic to
  be logged as status 500.
- Embedded asset names are case-sensitive; on Windows the development server
  is not.
- `CREATE SCHEMA IF NOT EXISTS keel` runs on every migrate, which needs the
  CREATE privilege on the database. The server guide gives the site one
  database role for everything; separate roles for running and for migrating
  are not set up.

### File uploads

- A logged-in account can fill the part links it was given with data that is
  then thrown away. If R2 does not enforce a signed `Content-Length` (this is
  not in Cloudflare's documentation; the real-bucket test checks it), one
  part could be as large as 5 GiB until cleanup removes it. The cap on
  unfinished uploads, the 24-hour cleanup and the bucket's lifecycle rule
  bound this. Either way an oversized upload never becomes a file.
- Resuming identifies a file by its size, name and a hash of its first and
  last 64 KiB, not of the whole file. Two different files of one account that
  agree on all of those would be joined into one. Nobody else is affected.
- `Kind.OnComplete` can run more than once for a file if the server stops at
  the wrong moment. It must be safe to repeat.
- There is no virus scanning. Stored files are served from the storage
  service's own address, never from the site's, so a stored file cannot act
  as a page of the site; with the folder driver they are served by the site
  with a sandbox policy instead.
- Private pictures shown in a page use signed links that change on every
  page load, so browsers do not cache them. Use a public kind for pictures
  that everyone may see.
- R2's own behaviour is covered by a stand-in server written from the
  documentation, until the tests are run against a real bucket.
- If an account is deleted while one of its uploads is in the middle of
  being checked, and the cleanup pass runs in that same moment, an object the
  check stores afterwards can be left in the bucket with no record. It holds
  nothing anyone can reach through the site.
- Adding the same file again while its first upload is still being checked
  uploads it a second time.
- An unfinished upload has 24 hours from its start; resuming does not extend
  that.
- A kind that accepts video accepts any file whose first bytes are a valid
  video header, whatever follows. It is stored and served as that video
  type, from the storage service's address.

### Payments

- The webhook endpoint has no rate limit; an unsigned request costs one HMAC.
- A receipt is sent after the payment is committed, so a crash between the
  two loses that receipt. A reminder that fails to send is not tried again.
- A one-time payment that arrives for an account deleted meanwhile (from a
  checkout left open) cannot be undone from here; it is logged for someone
  to refund.
- Refunding one of two stacked prepaid periods does not pull the later one's
  end back. Only a full refund ends access.
- Two subscriptions can result if a customer pays two checkouts opened at
  the same moment. A chargeback that is later won does not restore access.
- Account deletion calls Stripe inside the deletion: while Stripe cannot be
  reached, an account with a Stripe customer cannot be deleted.

### Two-step login and the admin panel

- There is no way yet to change `AUTH_SECRET_KEY` without accounts setting
  two-step login up again.
- Someone who has an account's password can keep its second step locked for
  browsers the account has never used.
- Confirming identity (before a sensitive action, and in the admin panel
  after thirty minutes) asks for the password only, not a code.
- A development build of the example opens the admin panel on a password
  alone.
- The admin can open members' private uploads through the review queue.
  Looking is not audited; approving and removing are.
- Bulk actions ask one general question before running, and there is no
  "select all".
- The audit log has no retention yet; it grows.

### API, languages, ops, deployment

- Access tokens survive a password change; revoke them on the token page.
  Creating or revoking a token writes no security event.
- Pages that render differently by consent or language must not be kept by a
  shared cache.
- Backups are not encrypted by Keel before upload; they rely on the private
  bucket and its key. The restore test needs a database role that may create
  databases.
- Another process on the same server can still connect to a site's port
  directly. A Unix socket with file permissions would close that.
- The deploy login can run any program it uploads as the site's user. That
  is what deploying is; guard its key.
- A bulk action in the admin panel writes one audit line per record with the
  outcome of the whole action: when it fails part-way, records that were
  already done are recorded as failed too.
- An admin who logs out while using the site as an account leaves their own
  admin session alive in that browser (in the cookie that would have brought
  them back) for up to 45 minutes. "Log out everywhere" on the admin's
  account does not end an acting session they started; it ends by itself
  within 30 minutes.
- A logged-in account that is not an admin can still tell the panel exists
  in small ways (an unusual method on its address is answered differently,
  and `robots.txt` names it). A handler that streams must lift the site's
  60-second limit on writing an answer itself.

## Not yet proven against the real thing

Everything here is tested against a stand-in that checks what the real
service checks, and not yet against the service itself:

- **Cloudflare R2**: uploads, signed links and backups ran against Keel's
  own S3 stand-in. Run the real-bucket test with the `KEEL_TEST_R2_*`
  settings, and `go run ./cmd/dev check-storage`.
- **Stripe**: checkout, the portal and webhooks ran against Keel's Stripe
  stand-in. Run `TestAgainstStripeTestMode` with `KEEL_TEST_STRIPE_KEY`, and
  the steps in `example/.env.example` with the Stripe CLI.
- **A server**: the Nginx and systemd files have not been loaded by a real
  Nginx or systemd, and the deploy has only run against a stand-in for SSH.
  The restart without dropped requests is tested on Linux, in a container.
- **Authenticator apps**: the QR code was decoded by a library (OpenCV), not
  scanned with a phone.
- **Browsers**: the browser tests ran in Chrome. Safari and Firefox were not
  driven.
- **Spanish**: the translations were not read by a native speaker.
- **CI**: the workflows have never run on GitHub.

## Reporting a problem

Use [GitHub private vulnerability reporting](https://github.com/freddiehdxd/keel/security/advisories/new)
when available. Include the affected version or commit, the observed impact
and a minimal reproduction using test data. Redact credentials and personal
information.

If the private form is unavailable, request a private contact channel in a
public issue. Keep the report itself, screenshots and logs private. Please
avoid posting details in a public issue, discussion or pull request.
