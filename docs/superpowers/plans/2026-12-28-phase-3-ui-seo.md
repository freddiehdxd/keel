# Phase 3: components, SEO and the kitchen sink. Implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans
> to implement this plan task by task, inline, tests first.

**Goal:** the rest of `ui`, the `seo` package, styled errors, one-time
messages and a development-only `/kitchen-sink`, with no new dependency.

**Architecture:** the server renders all markup with templ; one hand-written
script (`ui/assets/keel.js`) adds behaviour to it through light-DOM custom
elements; all colour comes from `--keel-*` tokens written with `light-dark()`;
`ui.Base` owns the head (through `seo.Head`), the toast region and the confirm
dialog.

**Tech stack:** Go 1.27, templ v0.3.1118, Tailwind 4.3.5 standalone, htmx
4.0.2 (vendored). No new module.

**Spec:** `docs/superpowers/specs/2026-12-28-phase-3-ui-seo-design.md`. The
owner approved it on 2026-12-28 with approach 3B (theme switch) and 7A
(`control-line` token at 3:1).

## Global constraints

- No inline script, style attribute or event handler in any markup. No htmx
  feature that needs `eval` (`hx-on`, `js:`, bracketed trigger filters).
- No literal colour in a component; only token-backed utilities.
- `keel.js` and `theme.js`: no `eval`, `new Function`, `innerHTML`,
  `outerHTML`, `insertAdjacentHTML`, `document.write`, string timers, network
  calls; storage only for the key `keel-theme`.
- Every string a component supplies goes through `ui.T`.
- Every exported name documented. `gofmt`, `go vet`, `govulncheck` clean.
- Tests run in both build modes (`go run ./cmd/dev test`), on Windows and in
  the Linux container, against real Postgres and Redis.
- Generated `_templ.go` files are committed; generate from each module's root
  (`go run ./cmd/dev generate`).
- Commit messages end with
  `Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>`.

## Review focus

Inputs and conditions the spec implies that are most likely to bite; each has
a test in the task named.

1. A flash added before a redirect on an htmx request must travel by cookie,
   not by a toast header that htmx never sees (task 3).
2. An error on an htmx request must not swap a full page into a small target
   (task 2), and the renderer panicking must still produce a response.
3. A value containing `</script>`, quotes or `&` in any `seo.Meta` field or
   JSON-LD value must not break out of its tag (task 4).
4. A sort key or page number from the URL that is not allowed, negative or
   huge must fall back safely (task 7).
5. The kitchen sink and the self-test script must not exist in a production
   build (task 8).

---

## Task 1: tokens, theme and motion CSS

**Files:** `ui/css/keel.css`, `ui/components.go` (control borders),
`ui/tokens_test.go` (new; token and contrast tests move here from
`ui/components_test.go`).

- Every colour token is `--keel-x: light-dark(#light, #dark);` with plain
  six-digit hex, so the test can parse it. `:root { color-scheme: light dark }`;
  `[data-theme="light"] { color-scheme: light }`; `[data-theme="dark"] {
  color-scheme: dark }`.
- New tokens: `control-line`, `warning`, `warning-surface`, `warning-line`,
  `overlay`, `shadow-pop`, `duration-fast` (120ms), `duration-base` (200ms),
  `ease-out`. Mapped in `@theme inline` like the others.
- Inputs, selects, textareas, checkboxes and secondary buttons use
  `border-control-line`.
- Light `ink-faint` darkened to reach 4.5:1 on all three surfaces.
- Below the mapping, inside `@layer components`: `.keel-busy` (hidden unless
  inside or on `.htmx-request`), `.htmx-swapping` fade, dialog and popover
  enter and exit (`@starting-style`, `allow-discrete`), toast enter and
  `.keel-leaving`, `@view-transition { navigation: auto; }` (top level), and a
  `prefers-reduced-motion: reduce` block that removes transitions and
  animations.

**Tests (`ui/tokens_test.go`):**
- `TestEveryColourTokenHasLightAndDark`: each colour token parses as
  `light-dark(#rrggbb, #rrggbb)` or is one of the listed non-colour tokens;
  each token is mapped exactly once; no `@font-face`, no `[data-look`.
- `TestTokenContrast`: 4.5:1 for `ink`, `ink-muted`, `ink-faint`, `link`,
  `danger`, `success`, `warning` on `surface`, `surface-raised`,
  `surface-sunken`; `accent-ink` on `accent` and `accent-hover`; `danger-ink`
  on `danger` and `danger-hover`; `ink` on the four tinted surfaces. 3:1 for
  `focus` and `control-line` on `surface` and `surface-raised`. Both forms.
- `TestReducedMotionBlockExists`.

## Task 2: `web` errors

**Files:** `web/errors.go`, `web/errors_test.go`; callers in
`web/middleware.go` (Recover), `web/security.go` (CSRF), `web/site.go`
(RequireHost), `ratelimit/ratelimit.go` (TooMany, Unavailable),
`auth/middleware.go` (role 403, 503).

**Produces:**
```go
type ErrorPages struct {
    Page func(w http.ResponseWriter, r *http.Request, status int) // full HTML page
    Text func(r *http.Request, status int) string                 // one sentence
}
func Errors(p ErrorPages) func(http.Handler) http.Handler
func Error(w http.ResponseWriter, r *http.Request, status int)
func ErrorText(status int) string            // English default sentence
const ToastEvent = "keel:toast"              // detail: {"messages":[{"k":"error","t":"…"}]}
```
- `Error`: sets `Cache-Control: no-store`. htmx request that is not boosted:
  status, `HX-Reswap: none`, `HX-Trigger` with the toast event (ASCII JSON),
  short `text/plain` body. Otherwise `Page` if set, else `text/plain`
  sentence. A panic inside `Page` is recovered and answered with plain text.
- Headers a caller set before `Error` (for example `Retry-After`) are kept.

**Tests:** plain fallback with no middleware; page used when set; htmx
request gets the trigger and no page; boosted request gets the page; panic in
`Page` yields plain text with the same status; each switched caller renders
through it; non-ASCII text is escaped in the header.

## Task 3: `web` flash

**Files:** `web/flash.go`, `web/flash_test.go`.

**Produces:**
```go
type MessageKind string // KindNotice "notice", KindSuccess "success", KindWarning "warning", KindError "error"
type Message struct { Kind MessageKind `json:"k"`; Text string `json:"t"` }
func Flash(secure bool) func(http.Handler) http.Handler // idempotent when nested
func Notify(w http.ResponseWriter, r *http.Request, kind MessageKind, text string) // panics without Flash
func TakeFlash(w http.ResponseWriter, r *http.Request) []Message                   // nil without Flash
```
- Cookie `__Host-keel_flash` when secure, else `keel_flash`; `HttpOnly`,
  `SameSite=Lax`, `Path=/`, `Max-Age=300`; base64url JSON; at most 4 messages,
  each text cut to 200 characters; unknown kinds become `notice`.
- Decision when headers are written, if messages are pending and not taken:
  3xx or `HX-Redirect`/`HX-Location`/`HX-Refresh` → cookie (merged with any
  unread cookie); else htmx and not boosted → `HX-Trigger` merged with the
  handler's own value; else cookie.
- `TakeFlash` returns cookie plus pending, clears both, sets `no-store`;
  second call returns nil.
- The wrapper implements `Unwrap` and `Flush`.

**Tests:** each branch above; a tampered or oversized cookie is ignored; merge
with an existing `HX-Trigger` in both list and JSON form; `TakeFlash` twice;
flushing through the wrapper; `Notify` without middleware panics with a clear
message.

## Task 4: `seo`, and `ui.Page` embeds `seo.Meta`

**Files:** `seo/seo.go`, `seo/head.templ`, `seo/jsonld.go`, `seo/sitemap.go`,
`seo/robots.go`, tests; `ui/ui.go`, `ui/base.templ`; callers in `authweb`,
`example`, tests.

**Produces:**
```go
type Image struct { URL string; Width, Height int; Alt string }
type Meta struct {
    Title, Description, Canonical string
    NoIndex bool
    Type string // "" means "website"
    Image Image
    SiteName, Locale, TwitterSite string
    Published, Modified time.Time
    JSONLD []any
}
templ Head(m Meta)
type Config struct { NoIndex bool }
func LoadConfig(l *config.Loader, env config.Env) Config // SITE_NOINDEX, or any env but production
type Site struct { Name string; URL *url.URL; Locale, TwitterSite string; Image Image; NoIndex bool }
func (s Site) Abs(path string) string
func (s Site) Page(path, title, description string) Meta
func Organization(name, url, logo string, sameAs ...string) map[string]any
func WebSite(name, url string) map[string]any
type ArticleData struct { Headline, URL, Image, Author string; Published, Modified time.Time }
func Article(a ArticleData) map[string]any
type Crumb struct { Name, URL string }
func BreadcrumbList(items ...Crumb) map[string]any
type Entry struct { Path string; LastMod time.Time }
const MaxSitemapEntries = 50000
func SitemapHandler(site Site, log *slog.Logger, list func(context.Context) ([]Entry, error)) http.Handler
func RobotsHandler(site Site, disallow ...string) http.Handler
```
- `ui.Page` becomes `struct { seo.Meta; Lang, Stylesheet string; Assets
  *web.Assets; Dev bool; Messages []web.Message }`. `ui.Base` renders charset,
  viewport, colour scheme, then `@seo.Head(p.Meta)`.
- `Head`: title; description; canonical; robots `noindex` when set; `og:type`,
  `og:title`, `og:description`, `og:url`, `og:site_name`, `og:locale`,
  `og:image` with size and alt; `article:published_time` and
  `article:modified_time` for articles; `twitter:card`
  (`summary_large_image` with an image, else `summary`), `twitter:site`; one
  `application/ld+json` block per JSON-LD value. Empty values leave the tag
  out.
- Sitemap: `encoding/xml`, `Content-Type: application/xml; charset=utf-8`,
  `Cache-Control: public, max-age=3600`; over the limit logs an error and
  serves the first 50,000; a list error answers 500 through `web.Error`.
  With `Site.NoIndex` the sitemap is empty.
- Robots: `User-agent: *`, `Disallow:` lines, `Sitemap:` line; with
  `Site.NoIndex`, `Disallow: /` and no sitemap line.

**Tests:** every tag present or absent as described; hostile values
(`</script><script>`, `"`, `&`, `<`) in every field and in JSON-LD; absolute
URLs; XML parses and round-trips; limit; robots in both modes; `LoadConfig`
for each environment; `ui.Base` renders the head once.

## Task 5: the script

**Files:** `ui/assets/keel.js`, `ui/assets/theme.js`, `ui/base.templ`,
`ui/assets_dev.go`, `ui/assets_prod.go` (embed the two files),
`ui/script_test.go`.

Markup contracts (the templ components in tasks 6 and 7 render exactly this):

| Element | Contract |
| --- | --- |
| modal | `<keel-modal><dialog id=ID aria-labelledby=ID-title [data-keel-autoopen] [data-keel-remove]>…</dialog></keel-modal>`; opener `[data-keel-open=ID]`; closer `[data-keel-close]`; a click on the backdrop closes. |
| confirm | `<keel-confirm><dialog role=alertdialog><p data-keel-confirm-text></p><button data-keel-cancel><button data-keel-accept></dialog></keel-confirm>`; answers `htmx:confirm` and `form[data-keel-confirm]`. |
| menu | `<keel-menu [data-align=end]><button popovertarget=ID aria-expanded=false><div id=ID popover role=menu>` items with `role=menuitem`. |
| tabs | `<keel-tabs><nav data-keel-tablist><a href=#P data-keel-tab>…</nav><section id=P data-keel-panel>…</section></keel-tabs>`; the script adds the tab roles. |
| toast | `<keel-toaster><template data-kind=K>…</template><keel-toast data-kind=K role=status|alert><p data-keel-toast-text><button data-keel-dismiss></keel-toast></keel-toaster>`; listens for `keel:toast` on `document`. |
| theme | `<keel-theme hidden><button data-keel-theme-value=system|light|dark aria-pressed>`; key `keel-theme` in `localStorage`. |

- `ui.Base` loads `theme.js` in the head without `defer`, `keel.js` with
  `defer`, both with the nonce; renders the toaster (with `p.Messages`) and
  the confirm dialog at the end of the body.

**Tests:** `TestScriptsObeyTheRules` scans both files for the forbidden
constructs and for any storage key other than `keel-theme`;
`TestBaseLoadsScripts`; `TestBaseRendersToasterAndConfirm`.

## Task 6: components, part one (forms, feedback, icons)

**Files:** `ui/forms.go`, `ui/forms.templ`, `ui/feedback.go`,
`ui/feedback.templ`, `ui/icons.templ`, `ui/errors.go`, tests; messages in
`ui/i18n.go` or a new `ui/messages.go`.

**Produces:** `Textarea(TextareaProps)`, `Select(SelectProps)`,
`Option{Value, Label, Group string; Disabled bool}`, `RadioGroup(RadioProps)`,
`ButtonProps.Loading`, `Spinner()`, `AlertWarning`, `AlertTitled(kind,
title)`, `Badge(kind BadgeKind)`, `Flashes([]web.Message)`,
`EmptyState(EmptyProps{Title, Body})`, `ErrorPage(ErrorProps{Status, Title,
Body, HomeHref, HomeLabel})`, `ErrorPages(page func(*http.Request, string)
Page) web.ErrorPages`, `Icon(name IconName)`, `Toast` (used by Base).

**Tests:** label, hint and error wiring for each form control; selected
option; option groups; alert roles; badge kinds; error page texts for each
status through `ui.T`; `ErrorPages` end to end with `web.Error`; no inline
style or handler in any output (move `checkNoInline` into a shared test
helper in `ui`).

## Task 7: components, part two (overlays, navigation, data, layout)

**Files:** `ui/overlay.templ`, `ui/overlay.go`, `ui/nav.templ`, `ui/nav.go`,
`ui/table.templ`, `ui/paging.go`, `ui/layout.templ`, `ui/layout.go`, tests.

**Produces:** `Modal(ModalProps{ID, Title string; AutoOpen, Remove, Wide bool;
Footer templ.Component})`, `OpenModal(id) templ.Attributes`, `CloseModal()
templ.Attributes`, `Confirm(text) templ.Attributes`, `Menu(MenuProps{ID,
Label string; AlignEnd bool; Trigger templ.Component})`, `MenuLink(href)`,
`MenuButton(action string)`, `Tabs(TabsProps{Label string; Tabs []Tab})`,
`Tab{ID, Label string; Content templ.Component}`, `NavTabs(label string,
items []NavItem)`, `NavItem{Label, Href string; Current bool}`,
`Breadcrumbs([]NavItem)`, `Table(caption string)`, `THead`, `TBody`, `Tr`,
`Th`, `Td`, `SortTh(label, key string, s Sort, href string)`, `Sort{Key
string; Desc bool}`, `ParseSort(r, def Sort, allowed ...string) Sort`,
`(Sort).Toggle(key)`, `(Sort).String()`, `Pager{Page, PerPage, Total int}`,
`ParsePage(r) int`, `(Pager)` methods `Pages`, `Offset`, `HasPrev`,
`HasNext`, `Window`, `Pagination(p Pager, href func(int) string)`,
`URLWith(r, key, value) string`, `SwapOut` constant, `Navbar(NavbarProps{Brand,
BrandHref string; Links []NavItem; End templ.Component})`,
`Footer(FooterProps{Columns []FooterColumn; Note string})`, `PageHeader(title,
lead string)`, `Shell(ShellProps{Navbar NavbarProps; Footer FooterProps})`,
`ThemeSwitch()`.

**Tests:** the markup contracts of task 5; `aria-current`, `aria-sort`,
`rel=prev/next`; `ParseSort` rejects keys not allowed; `ParsePage` with `0`,
`-1`, `abc`, a huge number; `Window` gaps; `URLWith` keeps other parameters
and escapes; `MenuButton` is a POST form.

## Task 8: the kitchen sink and the browser test

**Files:** `ui/kitchensink/` (`kitchensink.go`, `on.go`, `off.go`,
`page.templ`, `data.go`, tests), `ui/assets/dev/selftest.js`,
`devkit/css.go` (`KeelSourceDirs` gains `ui/kitchensink`), remove
`authweb/looks*`.

**Produces:** `kitchensink.Path = "/kitchen-sink"`, `kitchensink.Mount(r
Router, env config.Env, page func(*http.Request, string) ui.Page)`.

Routes (dev build in development only): the page; `GET …/table` (sortable,
paged fragment); `POST …/form` (422 with field errors, or a success toast);
`GET …/modal`; `POST …/toast`; `POST …/delete`; `POST …/fail` (500);
`GET …/error?status=`; `GET …/selftest`.

**Tests:** production build mounts nothing and embeds no `selftest.js`;
every route renders; no inline style or handler; `TestBrowserSelfTest` (dev
build): finds Chrome or Edge, serves the self-test behind
`web.SecureHeaders`, runs `--headless --dump-dom`, and fails on any failed
assertion or reported policy violation; skipped without a browser unless
`KEEL_TEST_REQUIRE` lists `browser`.

## Task 9: `authweb`

- One-time messages through `web.Notify` and `web.TakeFlash`; the `?notice=`
  code map goes away; `authweb.Mount` wraps its routes in `web.Flash`.
- `Config.Layout func(r *http.Request, p ui.Page, content templ.Component)
  templ.Component` for the account screen; default is today's wide shell.
- Ending sessions asks through `ui.Confirm`; account deletion keeps its typed
  `DELETE` field.
- Refusals through `web.Error`.

**Tests:** the existing suite passes after its notice assertions move to the
flash; a redirect carries the flash cookie and the next page shows it once.

## Task 10: example site

Layout on `ui.Shell` with navbar, user menu, theme switch and footer;
`/about` with full SEO tags and JSON-LD; `/sitemap.xml`; `/robots.txt`; 404
and 405 pages; `web.Errors(ui.ErrorPages(…))` outermost; `web.Flash`;
kitchen sink mounted; `SITE_NOINDEX` in `.env.example`; CI requires the
browser test. End-to-end test extended: sitemap, robots, 404 page, about
page tags, and no kitchen sink in the production binary.

## Task 11: documents and full checks

README, `SECURITY.md`, `DEPENDENCIES.md` (no change expected; confirm),
`CHANGELOG.md` (breaking: `ui.Page` literals, `/dev/looks`, `?notice=`,
`web.Flash` required by `authweb`). Full runs on Windows and in the Linux
container; `govulncheck`; browser look in light and dark, phone and desktop
width, keyboard only, reduced motion. Then the whole-branch review.
