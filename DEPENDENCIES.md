# Dependencies

Keel exists to keep the dependency tree small enough to audit. Every direct
dependency is listed here with the reason it is allowed and what removing it
would take. A test (`internal/deps`) fails if `go.mod` gains a direct
dependency that is not on the approved list, or if this file falls out of date.

Adding anything that is not on the approved list needs the owner's yes first.

## Approved list

chi, templ, pgx v5, go-redis, AWS SDK for Go v2 (S3 client only), stripe-go,
`golang.org/x/crypto`, `golang.org/x/oauth2`, `golang.org/x/image`.

The AWS SDK is approved but not used. Keel talks to Cloudflare R2 with a
small client of its own (`storage/r2.go`, about 700 lines with its signer),
which the owner chose on 2026-12-28 after it was measured: the SDK's S3 client
would have added 12 modules, 80 packages and about 221,000 lines to every
site's binary, and 7 MB to its size, for eleven operations. The client sits
behind one interface (`storage.Driver`), so switching to the SDK later would
replace one file.

## Direct dependencies in use

### Keel module (`github.com/freddiehdxd/keel`)

| Module | Version | Used by | Why it is here | To remove it |
|--------|---------|---------|----------------|--------------|
| `github.com/a-h/templ` | v0.3.1118 | `ui`, `ui/kitchensink`, `seo`, `authweb`, `storageweb`, `devmode` | Type-checked HTML components with escaping by default. Only its small runtime is linked into a site. | Rewrite every component with `html/template`, losing compile-time checks. Large. |
| `github.com/jackc/pgx/v5` | v5.11.0 | `db`, `keeltest`, `auth` | Postgres driver and connection pool. A database driver is exactly the kind of code that is less safe to write ourselves. | Switch to another driver. `database/sql` has no driver in the standard library, so one dependency is unavoidable. |
| `github.com/redis/go-redis/v9` | v9.24.1 | `kredis`, `ratelimit`, `auth`, `keeltest` | Redis client with a connection pool, for sessions and rate limits. | Write a small client for the handful of commands Keel uses. Feasible (the protocol is simple) but a pool and reconnects are easy to get wrong. It brings three indirect modules. |
| `golang.org/x/crypto` | v0.62.0 | `auth` | argon2id password hashing. Cryptography is never hand-written. | None that is safe. The standard library has no argon2. |
| `golang.org/x/oauth2` | v0.38.0 | `auth` | The OAuth exchange and PKCE for Google login. Only the core package is imported; Google's endpoints are written out, so the Google cloud module it can depend on is not linked. | Write the code exchange by hand: one POST and PKCE, about a hundred lines. Feasible. |
| `github.com/stripe/stripe-go/v87` | v87.3.0 | `payments/stripe` only | Stripe's official SDK: Checkout Sessions, the billing portal, reading subscriptions and checking webhook signatures. A payment SDK is the kind of code that is less safe to write ourselves, and Stripe changes its API often. A site that does not import `payments/stripe` does not link it. It brings one indirect module, `github.com/shopspring/decimal`. | Call Stripe's HTTP API by hand: form-encoded requests and an HMAC check, about six endpoints. Feasible, at the cost of following Stripe's API changes ourselves. |
| `golang.org/x/image` | v0.49.0 | `storage` | High-quality scaling (`draw`) for avatars and thumbnails, and reading WebP pictures (`webp`). The standard library can decode and encode JPEG, PNG and GIF but has only rough scaling and no WebP. No dependencies of its own that are linked. | Drop WebP uploads and write a scaler (about 150 lines for a good one). Feasible. |

### Example site (`github.com/freddiehdxd/keel-starter`)

| Module | Version | Why it is here | To remove it |
|--------|---------|----------------|--------------|
| `github.com/freddiehdxd/keel` | local | The kit itself. | — |
| `github.com/go-chi/chi/v5` | v5.5.0 | Router with route groups and middleware. No dependencies of its own. | Use `net/http`'s `ServeMux`. Feasible; costs route groups and per-group middleware. Keel itself does not import chi. |
| `github.com/a-h/templ` | v0.3.1118 | The site's own pages. | As above. |
| `github.com/jackc/pgx/v5` | v5.11.0 | The site's own queries. | As above. |

## Indirect dependencies

Everything a built site binary contains beyond the standard library, from
`go version -m` on the phase 1 binary:

| Module | Pulled in by | What it is |
|--------|--------------|------------|
| `github.com/jackc/pgpassfile` | pgx | Reads `.pgpass` files. |
| `github.com/jackc/pgservicefile` | pgx | Reads `pg_service.conf` files. |
| `github.com/jackc/puddle/v2` | pgx | The connection pool. |
| `golang.org/x/sync` | puddle | Semaphore used by the pool. |
| `golang.org/x/text` | pgx | Unicode normalisation for SCRAM passwords. |
| `github.com/cespare/xxhash/v2` | go-redis | Hashing for cluster key slots. |
| `go.uber.org/atomic` | go-redis | Atomic counters. |
| `golang.org/x/sys` | x/crypto, go-redis | CPU feature detection and system calls. |
| `github.com/shopspring/decimal` | stripe-go | Decimal numbers, used by the SDK for some amounts. Linked only into a site that imports `payments/stripe`. It is not on the approved list itself; it comes with the approved SDK and cannot be left out while the SDK is used. |

That is fifteen modules in total in the phase 2 binary, counting the six
direct ones (chi, templ, pgx, go-redis, x/crypto, x/oauth2) and Keel. It was
nine after phase 1; Redis accounts for four of the six added.

Keel's `go.mod` raises `golang.org/x/text` to v0.45.0, above the v0.29.0 that
pgx v5.11.0 asks for, because govulncheck reports GO-2026-6629 and
GO-2026-5970 in the older version on the path pgx uses for passwords. Every
site that imports Keel gets the fixed version.

## Tools that are not Go dependencies

These run at build time only, except ffmpeg, which a server that processes
video runs. None of them is linked into a site binary and none appears in
`go.mod`.

| Tool | Version | How it is fetched | How it is verified |
|------|---------|-------------------|--------------------|
| Tailwind CSS standalone CLI | 4.3.5 | `devkit` downloads the binary for the current platform from Tailwind's GitHub release, over HTTPS, into the user cache directory. | SHA-256 of every platform's binary is recorded in `devkit/tailwind.go` and checked before each use. A mismatch is never executed. |
| templ generator | same as the templ runtime in `go.mod` | `go run github.com/a-h/templ/cmd/templ@<version>` | Go's checksum database. The version is read from `go.mod`, and a build fails if generated code was stamped by another version. |
| Chrome or Edge | whatever is installed | Not fetched. One test starts a browser that is already on the machine; without one the test is skipped (CI requires it). | It only ever loads a page served by the test itself, on 127.0.0.1. |
| ffmpeg and ffprobe | whatever is installed | Not fetched. `media` starts the programs it finds on `PATH` (or at `FFMPEG_PATH` / `FFPROBE_PATH`) on a server that processes video. A site without video does not need them. | They are the operating system's packages, kept current with the system. Keel passes them one local file with a name it chose and never a shell command. |
| govulncheck | v1.11.0 | `go run golang.org/x/vuln/cmd/govulncheck@v1.11.0` | Go's checksum database. |
| htmx | 4.0.2 | Vendored as one file, `ui/assets/vendor/htmx.min.js`, from `https://github.com/bigskysoftware/htmx/releases/download/v4.0.2/htmx.min.js`. No CDN. | SHA-256 `fd25ba3fe5e44768756f23862a6daa4f928192199a121e825e882e719bc8aabd`, recorded in `ui/ui.go` and recomputed by a test. |
| htmx preload (optional) | 4.0.2 | [Upstream extension](https://github.com/bigskysoftware/htmx/blob/v4.0.2/dist/ext/hx-preload.min.js) vendored at `ui/assets/vendor/hx-preload.min.js`. | SHA-256 `6526defdf2cafd6a6b9f09fe39136e7af7611d103f05cc7068489ef83993f244`, recorded in `ui/ui.go` and recomputed by a test. |

A note on the Tailwind binary: it is a large executable with a JavaScript
runtime bundled inside. It meets the "no Node, no npm" rule, and it is pinned
by checksum, but it is not a small auditable tool. It runs only on developer
and CI machines, never on a server.

## The one outside script

Cloudflare Turnstile's widget script (`https://challenges.cloudflare.com/turnstile/v0/api.js`)
is loaded from Cloudflare, because Cloudflare does not allow it to be
self-hosted. It is the only exception to "no CDN script tags". It appears only
on the sign-up, log-in and reset forms, only when Turnstile is on, and carries
the page's Content Security Policy nonce. Turning Turnstile off removes it.

## Upgrading

- A Go dependency: change the version in `go.mod`, run the tests, update the
  table above.
- Tailwind: change `TailwindVersion` and every checksum in `devkit/tailwind.go`
  from the new release's `sha256sums.txt`.
- htmx: replace the core and preload files from the same release. Update
  `HTMXVersion`, `HTMXSource`, `HTMXSHA256` and `HTMXPreloadSHA256`
  together in `ui/ui.go`. Read the htmx release notes first: the
  header names in `web/htmx.go` come from the htmx source.
