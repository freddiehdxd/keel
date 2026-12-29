# Keel phase 4: file storage and the upload dropzone

Status: approved by the owner on 2026-12-28 with choice 1A (Keel's own R2 client)
and choice 2A (the disk driver in development builds and tests only). The two
choices are kept below for the record. A fresh
reviewer has read this design; what changed because of that is listed at the
end.

Phase 4 of ten. Phases 1 to 3 are on `main`: the build without Node, the
database, the web baseline, accounts, the component library and `seo`.

## Intent

A site should be able to take files from its visitors (a profile picture, a
video of several gigabytes) without the file passing through the Go server,
without trusting anything the browser says about the file, and without the
site writing any of the upload code. The files live in Cloudflare R2; on a
developer's machine with no internet they live in a folder, through the same
steps.

## Goals

- `storage`: uploads straight from the browser to R2, in parts, so a large
  file survives a dropped connection, a closed tab and a restart of the
  browser. A small file is simply an upload of one part.
- A completion step on the server that checks what actually arrived (every
  part, its size, the file's real type) and only then records the file in
  Postgres as ready.
- Signed, short-lived links for private files, for downloading and for
  showing a picture or video in a page. Optional public files (a second
  bucket on the site's own domain) for things like profile pictures.
- Image resizing for avatars and thumbnails.
- A local-disk driver that follows the same steps, for working offline and
  for the tests.
- The dropzone: a plain JavaScript web component with drag and drop or click
  to pick, several files, progress per file, pause, resume, cancel, retry,
  checks in the browser before anything is sent, and a preview for images and
  video. Styled with the `ui` tokens.
- The example site gets a members-only files page that uses all of it.

## Non-goals

- Video thumbnails and transcoding (phase 5, with `jobs` and ffmpeg).
- The moderation queue and the uploads section of the admin panel (phase 7).
- Backups to R2 (phase 9, `ops`). Personal access tokens for the API
  (phase 9); the upload endpoints are already plain JSON so a mobile app can
  use them then.
- A storage quota per account. Each kind of upload has a size limit, and
  there is a cap on unfinished uploads per account; a total-bytes quota is a
  site's own rule, and there is a hook for it.
- Virus scanning. Nothing in the approved dependencies can do it.
- Output in WebP or AVIF, and reading HEIC. There is no encoder or decoder
  for them in the approved dependencies. Resized pictures come out as JPEG,
  or PNG when the picture has transparency.
- Uploading with JavaScript switched off. R2 does not accept HTML form
  uploads ("`POST` ... is not currently supported"), so a direct upload needs
  a script. The page says so in a `noscript` note.
- Public files larger than 5 GiB. Publishing is one copy request, and R2
  limits one request to 5 GiB. Private files have no such limit.

## Anti-goals

These would make the phase a failure even if uploads worked:

- A file's bytes passing through the Go server on the way up, when the
  driver is R2.
- Trusting the browser: its file name used as the object key, its stated type
  or size recorded without checking, or a part list taken from the browser.
- A signed upload link that still works after the file has been checked, or
  that works for more than one part of one upload.
- Unchecked bytes reachable on the public domain, even briefly.
- Anything in the dropzone that breaks the page's Content Security Policy, or
  HTML built from strings in its script.
- The local-disk driver reachable in a production build by a setting.

## Constraints

- Approved dependencies only. This phase adds `golang.org/x/image` (already
  approved) and, depending on Choice 1, the AWS SDK's S3 client.
- No Node. The dropzone is one hand-written file, served as written.
- Tests use a real Postgres, and a real browser for the dropzone. R2 itself
  can only be tested with a real bucket; see "Testing".
- Windows first for local work; nothing may depend on Docker.
- The server's write timeout is 60 seconds, so no request may wait on R2 or
  on a resize for longer than a few seconds.

## What R2 allows (read from Cloudflare's documentation on 2026-12-28)

These facts shape the design. Items marked "to confirm" are not stated in
the documentation and are checked against a real bucket before the phase is
called proven.

- Signed links work for GET, HEAD, PUT and DELETE, for 1 second to 7 days,
  and only on the S3 address (`<account>.r2.cloudflarestorage.com`, or the
  jurisdiction form such as `<account>.eu.r2.cloudflarestorage.com`), never
  on a custom domain.
- Uploads in parts: every part except the last must be the same size, at
  least 5 MiB; the last may be any size; at most 10,000 parts; 5 GiB at most
  in one request. Sending a part number again replaces that part. Unfinished
  uploads are aborted by R2 after 7 days unless a lifecycle rule says sooner.
- `CreateMultipartUpload`, `ListParts`, `CompleteMultipartUpload`,
  `AbortMultipartUpload`, `HeadObject`, ranged `GetObject`, `PutObject`,
  `CopyObject` and `DeleteObject` are all supported.
- Buckets are private unless made public. A public bucket should be served
  from a custom domain; the `r2.dev` address is rate-limited and for
  development only.
- An access key can be limited to "Object Read & Write" on named buckets.
- Browsers need a CORS rule on the bucket for the site's address.
- To confirm: that an upload-part request can be signed like any other PUT;
  that a signed part link which fixes `Content-Length` refuses a body of
  another size; that a signed GET honours `response-content-disposition` and
  `response-content-type`. What happens if one fails is stated where each is
  used; none of them can let a bad file through.

## Approaches

### Choice 1 (the owner's): how Keel talks to R2

The brief approves the AWS SDK for Go v2, S3 client only. I measured what it
costs, with a small program that signs three links:

| | AWS SDK S3 client | A small client of Keel's own |
|---|---|---|
| Modules added to `go.mod` | 12 | 0 |
| Code that ends up in the binary | 80 packages, about 221,000 lines | about 700 lines |
| Binary size | about 7 MB more | no visible change |
| Who maintains it | Amazon | this project |
| Retries, every S3 feature | built in | a short retry of our own; only the calls Keel uses |

Keel needs two kinds of signed link (a part PUT, a GET) and nine plain
requests (start, list, finish and abort an upload; head, read, put, copy and
delete an object). Signing is a published recipe built from HMAC-SHA256,
which is in the standard library, and the answers are small XML documents.

- **1A, own client (recommended).** The whole point of Keel is a dependency
  tree small enough to read; 221,000 lines for eleven operations is the
  largest single addition the project would ever take. The risk of writing
  it ourselves is smaller than it sounds: a signing mistake makes R2 refuse
  the request, it cannot make R2 accept one it should not. What is signed
  (which object, for how long, which headers) is decided by Keel either way.
  The signer is tested against Amazon's published examples and against a
  real bucket. The SDK is also not free of upkeep: its defaults changed in
  early 2025 (it began sending checksums R2 did not accept) and R2 users had
  to change settings to keep working.
- **1B, AWS SDK.** Less code of ours, and Amazon keeps it correct for
  Amazon. Costs the table above, and its signed links are whatever the SDK
  version decides to sign.

Either way the client sits behind one driver interface, so changing the
answer later replaces one file.

### Choice 2 (the owner's): where the local-disk driver may run

- **2A, development builds and tests only (recommended).** A production
  build refuses to start with `STORAGE_DRIVER=disk`. Production then has one
  storage story to secure and back up, and files never pass through the Go
  server there.
- **2B, also allowed in production**, for a small site on one server. Files
  would pass through Nginx and Go, Nginx's body limit would have to be
  raised, and backups would have to cover the folder. This can be added later
  without changing anything else.

### Decided here (my calls, with reasons)

- **Every file is an upload in parts, even a small one.** A single signed
  PUT would stay usable for its whole lifetime: after the file had been
  checked, its owner could overwrite it with other bytes. With parts, the
  object does not exist until the server finishes the upload, and every part
  link dies at that moment. It also leaves one path through the code
  instead of two.
- **Everything is uploaded to the private bucket.** A public kind is copied
  to the public bucket only after it has passed the checks.
- **The server works out the file's type from its first bytes, before the
  upload starts.** The browser sends the first 4 KiB with its opening
  request. A wrong kind of file is refused before a single part is sent, the
  browser's own idea of the type is never used, and the same check is run
  again on what R2 holds at the end.
- **The server asks R2 which parts arrived** (`ListParts`) rather than
  taking the browser's word. This also means the bucket's CORS rule does not
  need to expose `ETag`.
- **Resume is remembered by the server, not the browser.** An unfinished
  upload is found again by account, kind, size, name and a hash of the
  file's first and last 64 KiB. Nothing is kept in browser storage, and an
  upload can be resumed from another browser. It is not a hash of the whole
  file: two different files of one account with the same size, name,
  beginning and end would be treated as one. I accept that.
- **Resizing and the final checks run in the background of the server
  process**, one picture at a time; the browser asks for the result. Phase 5
  moves this to a job.
- **Two tables, `keel.files` and `keel.file_variants`**, with no foreign key
  to `keel.users`, so `storage` works without `auth`'s tables.

## The parts

### Packages

- `storage`: the service, the drivers (R2 and disk), type detection, image
  resizing, the settings and the migrations. No HTML. Imports `db`, `config`
  and the standard library, plus `golang.org/x/image`.
- `storageweb`: the JSON endpoints, the dropzone component (templ) and its
  script. Imports `storage`, `auth` (for the logged-in account),
  `ratelimit`, `web` and `ui`. Added to Tailwind's scan list.

### Kinds of upload

A site declares each kind of upload in Go. Nothing about a kind comes from
the browser except its name.

```go
files.Register(storage.Kind{
    Name:     "avatar",
    MaxSize:  5 << 20,                 // required
    Types:    storage.Images,          // an allowlist of real types; required
    Public:   false,                   // true publishes it after the checks
    Variants: []storage.Variant{{Name: "small", Width: 64, Height: 64, Fit: storage.Cover}},
    DropOriginal: true,                // keep only the re-encoded pictures
    MaxPixels:  0,                     // 0 means the default, 24 megapixels
    Allow:      func(ctx, owner) error // optional: the site's own rule, e.g. a quota
    OnComplete: func(ctx, file) error  // optional: e.g. set it as the profile picture
})
```

Ready-made type lists: `storage.Images` (JPEG, PNG, GIF, WebP),
`storage.Video` (MP4, WebM, QuickTime), `storage.PDF`. SVG and HTML are in
no list because they can carry scripts. Types are recognised by Keel's own
table of file signatures, because the standard library's does not know
QuickTime.

### The upload, step by step

```
browser                         Go server                         R2
  |  POST /uploads  {kind, name, size, first 4 KiB, resume hash}    |
  |------------------------------>| checks login, limits, the kind's |
  |                               | rules and the real type; picks a |
  |                               | random key; starts the upload ---->|
  |  {id, partSize, parts, done:[…]}                                 |
  |<------------------------------|                                  |
  |  POST /uploads/{id}/parts {numbers}  -> signed links for parts   |
  |  PUT link (one part)                                             |
  |----------------------------------------------------------------->|
  |  POST /uploads/{id}/complete  |                                  |
  |------------------------------>| lists the parts, checks them,    |
  |                               | finishes the upload, checks the  |
  |  {status: checking | ready | refused, file}   object, resizes    |
  |<------------------------------|                                  |
  |  GET /uploads/{id}       asks again while the status is checking  |
  |  DELETE /uploads/{id}    cancels: aborts and removes the row      |
```

- Parts are 8 MiB (larger only when a file would need more than 1,000 of
  them). A file of 8 MiB or less is one part.
- A part link lasts 15 minutes and is for one part number of one upload,
  with a fixed `Content-Length`. Links are handed out a few at a time, on
  request, only for part numbers that belong to that upload. They stop
  working when the upload is finished or aborted.
- The stored `Content-Type` is set by the server when it starts the upload,
  from the type it worked out. The browser sets no header at all.
- An unfinished upload is kept for 24 hours so it can be resumed, then
  aborted and removed.
- The same file started twice while unfinished (two tabs, or dropped twice)
  is one upload: both send the same parts, the first completion wins and the
  second gets the same file back. A database rule enforces one unfinished
  upload per account, kind and resume hash.
- The object key is `<kind>/<year>/<month>/<26 random characters>.<ext>`.
  The extension comes from the real type, never from the file's name. The
  name is kept only as text in the database, cleaned and cut to 200
  characters, for showing and for the download's file name.

### The completion step

A file moves through `pending`, `checking`, `ready`. Asking to complete is
safe to repeat: for a ready file it answers with the file; while checking it
says so and the browser asks again. No database lock is held while Keel
talks to R2. Every step can be repeated, so a server that stops halfway
picks the file up again from where it was.

1. The upload must belong to the caller and not have expired.
2. R2's own list must show every part, each exactly the agreed size, adding
   up to the stated size, which was checked against the kind's limit at the
   start. Missing parts: the answer says which, and the upload stays
   resumable. A part of the wrong size: the upload is aborted. Nothing has
   been assembled yet at this point, so an oversized upload never becomes an
   object, whether or not R2 enforces the signed `Content-Length`.
3. The upload is finished with exactly the parts just listed. If a part was
   replaced in between, R2 refuses, and the step starts again.
4. The object must exist and be exactly the stated size.
5. Its first 4 KiB are read back and must give the same type as at the
   start. If not, the object is deleted and the upload refused.
6. Pictures with variants: the dimensions are read first and refused above
   the kind's limit, 24 megapixels by default; then the picture is decoded,
   turned upright from its EXIF orientation, resized and re-encoded.
   Re-encoding drops all metadata, including GPS position. With
   `DropOriginal` the original is deleted, so nothing with metadata is kept.
7. A public kind is copied to the public bucket (variants are written there
   directly).
8. The row is marked ready and the kind's `OnComplete` runs. If it fails the
   file is removed.

Memory, stated plainly: decoding a 24-megapixel progressive JPEG can take
about 300 MB for a moment. That is why pictures are resized one at a time
and why the limit is per kind; an avatar kind should set it lower.

### Showing and downloading

`files.URL(ctx, file, options)` returns a link. For a private file it is a
signed GET, 15 minutes by default, either for showing in a page or forcing a
download with the file's cleaned name. For a public file it is the permanent
address on the public bucket's domain. The site decides who may ask;
`storage` never serves a file to someone just because they know its id.
Files are addressed in URLs by a random public id, not the row number.

If R2 turns out to ignore `response-content-disposition`, the fallback is to
store "download" on the object when the upload starts, per kind. Private
pictures and video are still shown through signed links either way.

### Deleting and cleaning up

- `files.Delete` marks the row, deletes the object, its public copy and its
  variants, then removes the row. If R2 is down the row stays marked and is
  retried.
- Account deletion: `auth` already has the hook this needs
  (`Service.OnDelete`, run inside the transaction that deletes the account).
  `storage` supplies a function for it that marks the account's files and
  unfinished uploads for deletion and records the account as gone, so an
  upload starting at the same moment is refused rather than orphaned.
- At the cap of 20 unfinished uploads, starting another discards the oldest.
- `files.Run(ctx)` wakes every ten minutes: removes expired unfinished
  uploads, finishes marked deletions and picks up checks a stopped server
  left behind. In phase 5 this becomes a scheduled job.
- The README also tells the owner to set a one-day lifecycle rule for
  unfinished uploads on the bucket, as a second net.

### The local-disk driver

The same steps, with the site standing in for R2. A "signed link" is an
address on the site itself (`/uploads/disk/…`) carrying an expiry and an
HMAC; parts are written to a folder and joined on completion; downloads are
signed the same way and served with `nosniff`, a sandboxing policy and the
right download header. Default folder `.keel/storage`, git-ignored.

### Settings

| Setting | Meaning |
|---|---|
| `STORAGE_DRIVER` | `r2` or `disk`. Defaults to `disk` in development. |
| `R2_ENDPOINT` | The S3 address of the account, including a jurisdiction if any. |
| `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY` | An "Object Read & Write" key limited to the site's buckets. The secret is never logged. |
| `R2_BUCKET` | The private bucket. |
| `R2_PUBLIC_BUCKET`, `R2_PUBLIC_URL` | Optional: the public bucket and its custom domain. |
| `STORAGE_DIR` | The disk driver's folder. |

A site that does not use `storage` reads none of these.

### Changes to the page's security policy

The policy today has no `media-src` at all, so no video can play.

- `connect-src` gains the R2 address, so the script may send parts there.
- `img-src` and a new `media-src` gain the R2 address (private files shown
  through signed links) and the public bucket's domain when there is one.
  With the disk driver they are the site itself.
- A new option, `web.SecurityOptions.LocalPreviews`, adds `blob:` to
  `img-src` and `media-src`, so the dropzone can show a picture or video the
  visitor has just picked. `blob:` addresses only ever point at data already
  in the page; scripts cannot be loaded from them under this policy.
- `storage` hands the site the right lists, so they are written once.

### The dropzone

```
+--------------------------------------------------------------+
|        Drop files here, or  [ Choose files ]                 |
|        MP4, WebM or MOV, up to 2 GB each                     |
+--------------------------------------------------------------+
 [img] holiday.mp4             312 MB of 1.2 GB    [Pause] [x]
       [==========>                          ] 26%
 [img] notes.pdf               Not a video. Choose an MP4, WebM or MOV file.
 [img] clip.webm               Uploaded                      [x]
 [img] long.mov                Connection lost. [Retry]      [x]
```

- `storageweb.Dropzone(props)` renders everything: the label and a real file
  input (so click, keyboard and screen readers work), the drop area, and a
  `<template>` for one file row. The script, `<keel-upload>`, only clones
  that template and fills in text; it builds no HTML from strings.
- Before anything is sent: size and number of files are checked against the
  kind, and the type by the file's extension as a first courtesy. The
  server's answer to the opening request is the real type check, and it
  comes before any part is uploaded. A refused file says why in its row.
- Three parts of a file at a time, two files at a time. A failed part is
  retried three times with growing waits, then the row offers Retry. Pause
  stops the requests in flight; resume sends only what R2 does not have.
  Losing and regaining the network pauses and resumes by itself.
- Progress uses the native `<progress>` element. A polite live region says
  when a file starts, finishes or fails, not every percent.
- When a file is ready the element fires `keel:uploaded` with the file's id,
  so a page can refresh a list with one htmx attribute.
- The script follows the same written rules as `keel.js`, with one
  difference: it may make network requests, and only to the endpoint the
  server rendered and the links that endpoint returns. A test enforces this.

### Limits and abuse

- Every endpoint needs a logged-in account and passes the cross-site check.
- Starting uploads is rate-limited per account (60 an hour by default) and
  an account may have at most 20 unfinished uploads.
- Request bodies to the endpoints are small JSON, capped at 64 KiB.
- Refused uploads are logged with the account and the reason.
- What a logged-in account can still do: fill part links it was given with
  data that is then thrown away. If R2 does not enforce the signed
  `Content-Length`, a part could be up to 5 GiB until cleanup removes it.
  The cap on unfinished uploads, the 24-hour cleanup and the bucket's
  lifecycle rule bound this; the real-bucket test says which case holds.

## Testing

- `storage` against a real Postgres with the disk driver: the whole flow,
  resume, the same file twice, every refusal in the completion step, a
  check interrupted halfway, cleanup, deletion, account deletion.
- The R2 client (with Choice 1A): the signer against Amazon's published
  examples; every call against a small stand-in S3 server inside the test
  that checks signatures, expiry, fixed headers and the part rules.
- Against a real R2 bucket, when `KEEL_TEST_R2_ENDPOINT`,
  `KEEL_TEST_R2_ACCESS_KEY_ID`, `KEEL_TEST_R2_SECRET_ACCESS_KEY` and
  `KEEL_TEST_R2_BUCKET` are set (`KEEL_TEST_REQUIRE=r2` forbids skipping):
  the whole flow, plus the "to confirm" items. It only touches keys under
  its own random prefix and removes them. Without these it is skipped, and
  the hand-over says so.
- Type detection on real file headers, including old QuickTime files and
  files whose name lies about them. Image resizing: sizes, orientation,
  transparency, the pixel limit, files that are not pictures.
- The dropzone in a real Chrome or Edge, as in phase 3. The page makes its
  own test files, picks and drops them, and checks progress, pause, resume,
  cancel, retry after a forced failure, the browser-side refusals, previews
  and the `keel:uploaded` event. The parts go to the stand-in S3 server on a
  different address over HTTPS, with R2's CORS rule and a slow mode, so the
  browser's cross-origin behaviour (the preflight, `connect-src`, the fixed
  headers) is really exercised.
- A `check-storage` command on the site's binary does one small upload,
  download and delete against the configured bucket and tests the CORS rule
  the way a browser would ask, printing the exact rule to paste into
  Cloudflare if it is missing.
- Not provable without the owner's bucket: R2's own behaviour. The stand-in
  server is written from the documentation.

## What the owner needs to do

Nothing to start building. Before the phase can be called proven on R2: a
dev bucket, an "Object Read & Write" key limited to it, and the four
`KEEL_TEST_R2_*` values in `example/.env` (never in chat). The README will
give the steps and the CORS rule.

## Left to the builder

The exact Go signatures, the driver interface, the JSON field names, the
signature table, how the dropzone's script tag is placed once per page, the
wording of messages, the table columns beyond those implied above, how the
account for a request is supplied in tests, and the example page's layout.

## Documents

`DEPENDENCIES.md` (x/image, and the SDK if chosen), `SECURITY.md` (each
upload rule and where it lives), `CHANGELOG.md`, the README (R2 setup, CORS,
lifecycle rule, the dropzone) and `example/.env.example`.

## Changes after the reviewer's check

The first draft was read by a fresh reviewer acting as the builder. It found
these, and the design above already includes the fixes:

- A single signed PUT for small files would have stayed usable after the
  file was checked. Now every file is an upload in parts.
- Public kinds would have been reachable before checking. Now everything
  lands in the private bucket and is copied out after the checks.
- Completion could have outlasted the server's 60-second write timeout and
  held a database lock while talking to R2. Now it has a `checking` state,
  is safe to repeat, and the browser asks for the result.
- A 50-megapixel limit did not bound memory. Now 24 by default, per kind,
  one picture at a time, with the cost stated.
- The account-deletion hook already exists in `auth`; nothing is added there.
- Resume by name, size and modified time could join two different files and
  failed on phones. Now it uses a hash of the file's ends, with one upload
  per file and a rule for the cap.
- The security policy lists were incomplete (no `media-src`, no R2 address
  for showing private files).
- Requiring the browser's stated type to match would have refused honest
  files. Now the server works out the type itself, before the upload.
- The browser test would not have exercised a cross-origin upload. Now it
  uses the stand-in S3 server on another address.

## Changes made while building

- The disk driver's routes live at the fixed path `/_storage`, not under the
  upload endpoints' path.
- The dropzone asks for one part link at a time, just before using it,
  instead of a few at once, so a link cannot go stale behind slow parts.
- A single-file dropzone replaces its file when another is picked.
- `Kind.OnComplete` runs just before the file is marked ready and may run
  more than once after a crash, so it must be safe to repeat.
- A public kind's original is moved to the public bucket, not kept twice.
- The example's profile picture is a private kind shown through signed
  links, so the example needs no public bucket.
- `ui` gained `ButtonClass`, six icons and progress-bar styles; `keeltest`
  gained the shared browser launcher.

## Changes after the independent review

A fresh reviewer read the finished branch and found no critical problem, six
important ones and some smaller ones. Fixed, each with a test that failed
first:

- A program or script could pass for a video and be downloaded under its own
  name. A video's first box must now state a plausible length, and a stored
  name always ends in the detected type's extension.
- A kind that keeps the uploaded file refused the whole file when a
  thumbnail could not be made (a 48-megapixel photo, for example). It now
  keeps the file without the resized copies; only a kind that keeps the
  copies alone refuses.
- The documented storage check did not read `.env`. It now runs through the
  dev runner: `go run ./cmd/dev check-storage`.
- Pausing and resuming at once ended as failed, and keyboard focus was lost
  when a pressed button disappeared.
- Asking for an upload to be checked was not rate-limited; it is now, per
  account.
- Shutdown could wait up to ten minutes on a hanging check; `Service.Stop`
  ends checks.
- Smaller: public kinds over 5 GiB are refused when registered; storage
  addresses are lower-cased for the security policy; the example's avatar
  hook only removes older pictures; refusals are logged.

Left as known limits, listed in `SECURITY.md`: an object can be left without
a record if an account is deleted mid-check while cleanup runs; the same file
added again during its check is uploaded twice; resuming does not extend an
upload's 24 hours.
