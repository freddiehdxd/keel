# Keel phase 3: the component library, SEO and the kitchen sink

Status: approved by the owner on 2026-12-28, with approach 3B (the light and
dark switch) and approach 7A (stronger input borders).

Phase 3 of ten. Phases 1 and 2 are on `main`: the build without Node, the
database, the web baseline, accounts and the auth screens with the first few
components (button, field, checkbox, alert, card).

## Intent

A new site should get a complete set of page parts that look finished, work
with a keyboard and a screen reader, and carry correct search and social tags,
without the site writing any of them. The owner reviews all of it on one page,
`/kitchen-sink`, and themes all of it from one file of tokens.

The reason is the same as for the whole project: what Next.js sites get from
shadcn and a dozen npm packages, Keel provides from its own code, with nothing
added to the dependency tree.

## Goals

- Every component the brief lists for `ui`, in light and dark, styled only
  through the `--keel-*` tokens.
- In-browser interaction (modal, dropdown, tabs, toast, confirm) from one
  hand-written JavaScript file with no dependencies and no build step, working
  under the Content Security Policy that phase 2 enforces.
- Motion in CSS only: transitions, keyframes, htmx's swap classes and view
  transitions between pages. All of it off for visitors who ask for reduced
  motion.
- `seo`: one head component (title, description, canonical, Open Graph,
  Twitter card, JSON-LD), and `sitemap.xml` and `robots.txt` handlers.
- `/kitchen-sink`: every component in every state, with live htmx examples.
  Development builds only.
- Styled error pages, and one way to show a one-time message after an action.
- No new dependency in `go.mod`.

## Non-goals

- Pricing and billing screens (phase 6), the upload dropzone and avatars
  (phase 4), admin tables with search, filters and bulk actions (phase 7),
  charts (phase 7), hreflang and language-prefixed URLs (phase 9), the cookie
  banner (phase 9).
- A custom select or combobox, date picker, rich text editor, carousel,
  tooltip or command palette. The native controls are used, styled.
- A JavaScript bundler or minifier. The file is served as written; Nginx
  compresses it.
- Turning the site into a single-page app. `hx-boost` stays something a site
  switches on for itself.

## Anti-goals

These would make the phase a failure even if every component rendered:

- An inline script, inline style, inline event handler, or an htmx feature
  that needs `eval`. The phase 2 guard tests keep running over the new code.
- A component with a literal colour, so that a site's theme file cannot
  restyle it.
- Something that needs JavaScript where HTML can do it. Navigation, forms,
  one-time messages, link tabs and pagination must work with scripts off.
- A kitchen sink page that can be reached in a production build.
- A keyboard dead end: a menu that cannot be closed with Escape, a modal that
  loses focus, a control with no visible focus ring.
- JavaScript that builds HTML from strings. The server renders all markup;
  scripts only add behaviour to it.

## What the research found

Read from the vendored htmx 4.0.2 source and the current code, not assumed.

**htmx 4**

- Error responses are swapped like any other; only 204 and 304 are not. A
  form can answer 422 with itself re-rendered, errors included. The other
  side of this: a 500 page would be swapped into whatever small target the
  request had, so errors on htmx requests need their own short form.
- View transitions are off by default and are switched on per swap
  (`hx-swap="… transition:true"`) or for the page in a
  `<meta name="htmx-config">` tag, which is data and fine under the policy.
- `hx-confirm` raises an `htmx:confirm` event that carries `issueRequest` and
  `dropRequest` functions before it falls back to the browser's own confirm
  box. A styled dialog can take over with no `eval`.
- An `HX-Trigger` response header holding JSON raises named events with a
  detail object. That is the channel for showing a toast after an htmx
  request.
- htmx adds its indicator CSS through a constructed stylesheet, which the
  policy does not block (phase 2's browser check saw no violation).
- The swap classes do less than their names suggest. `htmx-request` and
  `htmx-indicator` work as expected. `htmx-swapping` is held only for a swap
  that names a delay (`hx-swap="outerHTML swap:150ms"`); there is no default.
  `htmx-added` is added and removed in the same instant, and `htmx-settling`
  lasts one millisecond. So content leaving animates through
  `htmx-swapping` plus a named delay, and content arriving animates through
  `@starting-style`, a keyframe on the new element, or `transition:true`.
- Custom elements start themselves when htmx swaps them into the page, so
  swapped content needs no re-initialising code.

**The Content Security Policy**

- `style-src 'self'`: no `style` attribute anywhere in markup. A script may
  still set `element.style` properties, so a script can position a menu.
  Anything the server sizes dynamically must use classes or SVG attributes.
- A JSON-LD `<script type="application/ld+json">` block is data and is not
  executed, so `script-src` does not apply to it. Go's JSON encoder escapes
  `<`, `>` and `&`, so a value containing `</script>` cannot break out.
  templ has `JSONScript(...).WithType(...)` for this.
- Pages that Cloudflare caches for everyone (`cloudflare.CachePublic` with
  `web.StaticPolicy`) have no nonce and must not vary by visitor. Anything
  per-visitor on such a page (theme choice, one-time message, logged-in
  navigation) cannot be rendered by the server.

**The browser platform**

- `<dialog>` with `showModal()` gives focus trapping, Escape, a backdrop and
  an inert page behind it natively.
- The Popover API gives a top layer, click-outside dismissal and Escape.
  CSS anchor positioning is not in every current browser, so a script places
  the menu under its button.
- `@starting-style` and `transition-behavior: allow-discrete` animate
  elements entering and leaving. A browser without them shows and hides
  without the animation.
- `@view-transition { navigation: auto; }` cross-fades ordinary page loads
  with no script. A browser without it loads pages as usual.
- `light-dark()` lets one token hold its light and dark value on one line and
  lets any element be forced light or dark. It needs a browser from spring
  2024 or later (Chrome 123, Firefox 120, Safari 17.5). Tailwind 4.3.5 passes
  it through unchanged.
- The Popover API needs Safari 17 and Firefox 125 (April 2024). So this
  phase's browser floor is spring 2024 whichever way approach 3 goes;
  Tailwind 4 alone would allow Safari 16.4.

**The code today**

- Refusals are plain text: 403 from the cross-origin check and the role
  check, 421 from the host check, 429 and 503 from the rate limiter, 500 from
  panic recovery, and there is no 404 page.
- The auth screens pass one-time messages as `?notice=code` in the URL. They
  work without cookies but show again on reload, and a site cannot use them
  for its own messages.
- `ui.Page` has `Title`, `Description` and `NoIndex`. `authweb` has its own
  two page shells with the site name on top and no navigation.
- `/dev/looks` in `authweb` is the present component preview.

## Approaches

### 1. How interactive components are built

- **A. Web components in the page's own DOM, wrapping native elements.** The
  server renders the full markup with templ: `<keel-modal>` around a
  `<dialog>`, `<keel-menu>` around a button and a popover, and so on. The
  script only adds behaviour. Tailwind classes and tokens style everything
  because nothing is hidden in a shadow tree. Content is in the HTML for
  search engines and for visitors without scripts.
- B. No script at all, only HTML features (`<details>`, popover attributes,
  invoker commands). Menus could not be positioned or driven with arrow
  keys, toasts could not be dismissed, and opening a modal would rely on
  invoker commands, which are too new to depend on.
- C. Shadow-DOM components that render themselves. Tokens and Tailwind do not
  reach inside, markup would be built in JavaScript, and content would be
  invisible without scripts.

**Chosen: A.** It is what the brief asks for and the only one that keeps the
anti-goals.

### 2. How the JavaScript is tested

- **A. A Go test starts an installed Chrome or Edge headless** against a
  self-test page served by a test server with the real security headers, and
  reads the results from the printed DOM (`--headless --dump-dom`). No
  dependency: it uses `os/exec`. The test is skipped when no browser is found
  unless `KEEL_TEST_REQUIRE` lists `browser`; CI lists it (GitHub's Windows
  and Linux runners both have Chrome).
- B. No automated test; I check by hand in the browser each phase.
- C. A browser-driving library such as chromedp. Not on the approved list and
  a large tree.

**Chosen: A, with B on top** (I still look at every component in a browser).
What it costs: the JavaScript tests depend on a browser being installed, and
headless runs can be flaky. If `--dump-dom` turns out unreliable on Windows I
will say so and fall back to B rather than add a dependency.

### 3. Light and dark (owner's choice)

- A. Follow the visitor's system setting only, as today.
- **B. Follow the system by default, and offer a switch** (system, light,
  dark) that a site can put in its navigation. The choice is kept in the
  browser's `localStorage`. A very small script file in the `<head>` applies
  it before the page paints, so there is no flash of the wrong theme. The
  server is not involved, which is what keeps publicly cached pages correct:
  a cookie read by the server would bake one visitor's choice into a page
  Cloudflare serves to everyone.
- C. The same switch, but kept in a cookie the server reads. Rejected for
  the caching reason above.

**Recommended: B.** Cost: one tiny render-blocking script, cached forever by
its hashed URL. The token file moves to `light-dark()`, which needs Safari
17.5; the dropdown menu already needs Safari 17, so the browser floor is
about the same either way. With B the kitchen sink can also show each
component in light and dark side by side. With A the token file keeps its
two blocks and there is no switch.

### 4. Moving between pages

- **A. Ordinary links and forms, with the CSS cross-document view
  transition.** No script. Every page is a full, independently correct
  response with its own nonce.
- B. `hx-boost` on the whole site. Every page and every script must be safe
  to arrive by body swap, nonces in swapped content do not match the first
  page's, and browser history is htmx's to manage.

**Chosen: A** as the default. htmx is used inside pages (forms, tables,
fragments). A site may still boost its own links.

### 5. One-time messages

- **A. A short-lived cookie written by `web` ("flash")**, read and cleared by
  the next page. Any handler can say "Saved" or "That file was removed" in its
  own words. On an htmx request that stays on the page, the same call shows a
  toast at once instead. The auth screens move to it, so there is one
  mechanism.
- B. Keep the `?notice=code` URL parameter. Only fixed codes, shows again on
  reload, sites cannot use it.
- C. Keep messages in the Redis session. Only works for logged-in visitors
  and costs a Redis call on every page.

**Chosen: A.**

### 6. Where the head tags are described

- **A. `ui.Page` embeds `seo.Meta`.** One struct describes the whole head;
  `ui.Base` renders it with `seo.Head`. `p.Title`, `p.Description`,
  `p.NoIndex` and `p.Canonical` all read and assign as before. A site with
  its own layout can call `seo.Head` directly.
- B. `ui.Page` keeps its own `Title`, `Description`, `NoIndex` and gets a
  slot for extra head content. Two places could then both write a
  description or a robots tag.

**Chosen: A.** Breaking for callers that write `ui.Page{Title: …}` as a
literal; there are a handful, all in this repo.

### 7. Input borders (owner's choice)

- **A. A new `control-line` token at 3:1**, used for the borders of inputs,
  selects, textareas, checkboxes and secondary buttons. Inputs get a clearly
  stronger outline than the look approved in phase 2. Dividers and card
  borders keep the soft `line` colour.
- B. Keep the approved soft borders and leave control borders out of the
  contrast test. Many polished sites do this, Stripe included; it does not
  meet WCAG's non-text contrast rule.

**Recommended: A.** The kitchen sink will show it, and a site that prefers
the softer look changes one token.

## The parts

### Tokens and CSS

`ui/css/keel.css` stays the one token file.

- New tokens: `warning`, `warning-surface`, `warning-line` (a fourth meaning
  next to danger, success and notice), `overlay` (the dimmed page behind a
  modal), `shadow-pop` (menus, dialogs, toasts), `duration-fast`,
  `duration-base` and `ease-out` (all motion).
- With approach 3B each colour token is one line:
  `--keel-surface: light-dark(#f5f7fa, #0a1220);`. `:root` declares
  `color-scheme: light dark`; `[data-theme="light"]` and
  `[data-theme="dark"]` force one on any element. A site overrides a token
  once. With 3A the file keeps its two blocks.
- Below the tokens, the CSS that utilities cannot express: keyframes; enter
  and exit transitions for `dialog`, `[popover]` and toasts; a fade for
  `htmx-swapping`; the `htmx-request` and `htmx-indicator` states;
  `@view-transition`; and one `prefers-reduced-motion` block that removes all
  of it.
- `ui.SwapOut` returns the `hx-swap` value that pairs with the fade
  (`outerHTML swap:150ms`), so a page does not repeat the timing. Content
  that arrives animates by itself through `@starting-style`.
- A test computes WCAG contrast for token pairs in both forms: 4.5:1 for
  every text colour on every surface it is used on (ink, muted and faint
  ink, links, danger and success text, and the ink on accent and danger
  buttons), and 3:1 for focus rings and for the borders of form controls.
- Today's tokens fail that test in two places:
  - Faint ink (placeholders, the "or" divider) on the light surfaces is 3.4
    to 3.9. The light value is darkened until it passes. The change is
    slight.
  - The border of inputs and secondary buttons (`line-strong` on a raised
    surface) is 1.66 in both forms; 3:1 is what WCAG asks of a boundary that
    identifies a control. This one is visible, so it is the owner's choice
    (approach 7 below).
- The test that light and dark define the same tokens is rewritten for
  whichever token layout approach 3 leaves.

### The script: `ui/assets/keel.js`

One file, hand-written, loaded by `ui.Base` with `defer` and the page's
nonce. It defines these elements; each adds behaviour to markup the server
already rendered:

| Element | Wraps | Adds |
| --- | --- | --- |
| `<keel-modal>` | `<dialog>` | Opens from any `data-keel-open="id"` control, closes from `data-keel-close`, the backdrop and Escape; returns focus to the opener; opens itself when swapped in with the `open` attribute, so htmx can load a modal's content. |
| `<keel-confirm>` | one shared `<dialog>` rendered by `ui.Base` | Answers htmx's `htmx:confirm` event and plain forms marked `data-keel-confirm`, in place of the browser's confirm box. |
| `<keel-menu>` | a button with `popovertarget` and a `[popover]` list | The browser opens and closes the list by itself, scripts or not. The element places it under the button and keeps it on screen, and adds arrow keys, Home and End. |
| `<keel-tabs>` | a tab list and panels | Shows one panel; arrow keys, Home, End; the ARIA tab roles. Without scripts every panel shows, one under another. |
| `<keel-toast>` | one message in the toast region | Dismiss button; leaves by itself after six seconds unless it is an error, hovered or focused. |
| `<keel-toaster>` | the toast region | Shows a toast when htmx raises the `keel:toast` event from an `HX-Trigger` header, by cloning a server-rendered `<template>` and setting its text with `textContent`. |
| `<keel-theme>` | the theme switch (3B only) | Stores the choice and sets `data-theme`. |

`ui/assets/theme.js` (3B only) is the separate few-line file in the `<head>`
that applies the stored theme before paint.

Rules for the file, checked by a Go test that scans it: no `eval`, no
`new Function`, no `innerHTML`, `outerHTML`, `insertAdjacentHTML` or
`document.write`, no string passed to `setTimeout`, no network request, no
storage access except the one theme key.

### `ui`: components

All text a component supplies itself (Close, Previous, Next, Dismiss) goes
through `ui.T`. Existing components keep their names and props.

**Forms**

- `Field` (exists), `Textarea`, `Select` (the native control; options with
  value, label, disabled; optional groups), `Checkbox` (exists),
  `RadioGroup` (a fieldset with a legend). All share the label, hint and
  error wiring `Field` has now.
- `Button` gains a loading state: a spinner shown, and the button disabled,
  while an htmx request it started is in flight. `Spinner` is also exported.

**Feedback**

- `Alert` (exists) gains the warning kind and an optional title.
- `Badge`: a small status label in the neutral, success, warning, danger and
  notice kinds.
- `Flashes`: the one-time messages as alerts, for the auth cards.
- `Toaster`: the toast region, with any one-time messages already in it, so
  they show without scripts too.
- `EmptyState`: a title, a sentence and one action, for a list with nothing
  in it.
- `ErrorPage`: a status, a title, what happened and a way back.

**Overlays**

- `Modal` with a title, body and footer; `ModalTrigger` attributes for the
  control that opens it.
- `Menu` with `MenuLink` and `MenuButton` items (a button item submits a
  form, which is how "Log out" stays a POST).
- Confirmation: `hx-confirm="…"` on htmx controls and `ui.Confirm("…")`
  attributes on plain forms.

**Navigation and data**

- `Tabs` (in-page panels) and `NavTabs` (links, one marked current; the
  server picks the panel, so they work without scripts and each tab has a
  URL).
- `Table`: a styled, horizontally scrollable table with a caption, built from
  `Table`, `Th`, `SortTh` and `Td` so a page writes its own rows. `SortTh`
  is a link carrying `aria-sort`.
- `Pagination`: previous, next and numbered pages with gaps, as links with
  `rel="prev"` and `rel="next"`.
- `Pager` and `Sort`: small helpers that read `?page=` and `?sort=` from a
  request. `Sort` accepts only keys from a list the caller gives, so a
  column name from the URL can never reach SQL.
- `Breadcrumbs`: links to the pages above this one.

**Layout**

- `Navbar`: brand, links with the current one marked, and a right-hand slot
  the site fills (a user `Menu`, or Log in and Sign up). On narrow screens
  the links fold into a `<details>` menu, which opens without scripts.
- `Footer`: columns of links and a line of small print.
- `PageHeader`: a page's title, one sentence, and its actions.
- `Shell`: navbar, flash and toast region, main content, footer. A site wraps
  it once in its own layout function.
- `Icon`: about a dozen hand-drawn inline SVG icons (check, close, chevrons,
  menu, alert, info, external link, sort, search, user). No icon library.

### `web`: errors and flash

- `web.Errors(render)` is a middleware that stores the site's error renderer
  in the request. `web.Error(w, r, status)` uses it, and falls back to today's
  plain text when there is none or when the renderer itself fails. Panic
  recovery, the cross-origin check, the host check, the rate limiter and the
  role check all call `web.Error`. It is mounted outermost.
- For an htmx request that is not a boosted page load, `web.Error` does not
  send a page. It sends the status, a short text, `HX-Reswap: none` and a
  toast event, so the visitor sees "Something went wrong. Try again." and the
  page they were on stays intact.
- `ui.ErrorRenderer(page func)` builds that renderer from `ui.ErrorPage`, with
  texts for 400, 403, 404, 405, 421, 429, 500 and 503 through `ui.T`. That
  closes phase 2's deferred item about untranslated refusal bodies.
- Flash is one call for handlers: `web.Notify(w, r, kind, text)`. It does not
  decide how the message travels when it is called, because the handler has
  not chosen its response yet. A middleware, `web.Flash(site)`, keeps the
  pending messages for the request and decides when the response headers are
  written:
  - a redirect (3xx), or an `HX-Redirect`, `HX-Location` or `HX-Refresh`
    header: the messages go into the flash cookie, for the next page. htmx
    never sees headers on a redirect, and a toast raised on a page that is
    unloading is lost, so the cookie is the only thing that works here.
  - any other htmx request that is not a boosted page load: an `HX-Trigger`
    toast event, merged with any trigger the handler set itself. Header
    values are ASCII, so the JSON escapes everything else.
  - anything else: the cookie.
- `web.TakeFlash(w, r) []Message` returns the cookie's messages and this
  request's pending ones, clears both and marks the response `no-store`. A
  page render calls it, so a message added and rendered in the same request
  shows once.
- The middleware's response wrapper has `Unwrap`, so flushing (server-sent
  events) keeps working through it.
- The flash cookie is `HttpOnly`, `SameSite=Lax`, five minutes, at most four
  messages of 200 characters and 3,800 bytes, named with the `__Host-` prefix
  when the site is HTTPS. It is not signed: the text is always escaped when shown, only the
  visitor's own browser can set it, and `__Host-` stops another subdomain from
  planting one.

### `seo`

Imports the standard library, templ and Keel's `config` (for its one
setting).

- `seo.Meta`: `Title`, `Description`, `Canonical`, `NoIndex`, `Type`
  (website or article), `Image` (URL, width, height, alt), `SiteName`,
  `Locale`, `TwitterSite`, `Published` and `Modified` times, and `JSONLD`
  (any values that encode to JSON).
- `seo.Head(m)`: the title, description, canonical link, robots tag, Open
  Graph tags, Twitter card tags and one JSON-LD block per value. It leaves
  out any tag whose value is empty and uses the large-image card only when
  there is an image.
- `seo.Site{Name, URL, Locale, TwitterSite, Image}` holds what is the same on
  every page. `site.Page(path, title, description)` returns a `Meta` with
  the canonical and `og:url` built from the site URL and the path. Canonical
  URLs carry no query string unless the caller adds one, so tracking
  parameters never create duplicate pages.
- JSON-LD builders for the four most used types: `Organization`, `WebSite`,
  `Article` and `BreadcrumbList`. Anything else is a map or struct the site
  writes.
- `seo.SitemapHandler(site, func(ctx) ([]URL, error))`: `sitemap.xml` through
  `encoding/xml`, each URL with an optional last-modified date, cacheable for
  an hour.
- `seo.RobotsHandler(site, disallow...)`: allows everything except the
  listed paths and names the sitemap.
- Staging. A deployed staging copy runs the production build as production
  (phase 2 made anything else refuse to start), so the environment cannot
  tell it apart from the live site. `seo.Site` therefore has `NoIndex`,
  loaded by `seo.LoadSite` from one new setting, `SITE_NOINDEX`. When it is
  true, or the environment is not production, `robots.txt` disallows
  everything and `seo.Head` marks every page `noindex`.

### `ui/kitchensink`

- Mounted by `kitchensink.Mount(r, env, page)`. Like the other development
  pages it exists only in a build with the `keeldev` tag running as
  development; the production build has an empty `Mount`.
- `/kitchen-sink`: a side list of sections and, for each component, every
  kind and state with a one-line note on when to use it. With approach 3B
  each example is shown in light and in dark.
- Live examples that go through real htmx requests: a sortable, paged table
  over sample rows; a form that answers 422 with field errors; a modal whose
  content is loaded from the server; a toast from an `HX-Trigger` header; a
  confirmed delete; a request that fails, to show the error toast.
- `/kitchen-sink/errors/{status}` shows each error page.
- `/kitchen-sink/selftest` is the page the browser test reads.
- `/dev/looks` and its code in `authweb` are removed.

### `authweb`

- One-time messages move from `?notice=` to the flash.
- New optional `Config.Layout`: the site's own frame (its `Shell`) for the
  account screen, so the account page sits inside the site's navigation. The
  centred card screens (sign up, log in, reset) keep their own shell.
- Ending a session and ending all other sessions ask through the confirm
  dialog. Deleting the account keeps its typed `DELETE` field, which is its
  confirmation with or without scripts; it gets no second dialog.

### Example site

- A layout built on `Shell`: navbar with Home, About, Members and a user menu
  (Account, Log out) or Log in and Sign up; footer; theme switch (3B).
- `/about`: the brief's sample content page, with full SEO tags and JSON-LD.
- `/sitemap.xml`, `/robots.txt`, a 404 page, and the error renderer wired in.
- The kitchen sink mounted, in development.

## Settings added

- `SITE_NOINDEX`: optional, default false. Set it to true on a staging copy
  so search engines stay away.

## Done means

- `go run ./cmd/dev test` passes in both build modes on Windows and in the
  Linux container, for Keel and the example site, against real Postgres and
  Redis. `go vet` and `govulncheck` are clean. Every exported name is
  documented.
- Each component has render tests: structure, ARIA wiring, and no inline
  style, script or handler.
- The contrast test, the JavaScript rules test and the htmx `eval`-feature
  test pass over the new code.
- `seo` tests cover escaping in every tag, a `</script>` inside JSON-LD,
  absolute URLs, valid XML, and robots in and out of production.
- The browser self-test passes under the enforced policy with no violation
  reported, on Windows. CI is set to require it, but the workflow has never
  run because of the account's billing block; until it runs, the CI half is
  reported as not verified.
- I have looked at the kitchen sink in a browser in light and dark, at phone
  and desktop widths, by keyboard only, and with reduced motion on, and I
  report what I saw.
- The production binary has no kitchen sink route (tested, as for
  `/dev/mail`).
- `DEPENDENCIES.md`, `SECURITY.md`, `CHANGELOG.md` and the README are
  current. The changelog calls out the breaking changes: `ui.Page` literals,
  the removal of `/dev/looks` and of `?notice=`.

## Known limits, stated up front

- Without scripts a modal cannot open, so nothing essential may live only in
  one. A dropdown menu still opens (the browser does that), but in the middle
  of the screen instead of under its button. Actions that ask through the
  confirm dialog submit without asking; that is why account deletion keeps
  its typed `DELETE` field.
- A page that Cloudflare caches for everyone cannot show a one-time message
  or a logged-in user menu rendered by the server. Such a page shows the
  logged-out navigation or loads the user part with an htmx request. This
  phase documents the pattern; it does not build it.
- One sitemap file, up to the format's limit of 50,000 URLs. Past that the
  handler logs an error and serves the first 50,000. A sitemap index can be
  added later without breaking the API.
- Cross-document view transitions and the enter and exit animations appear
  only in browsers that have them. Everything works without them.
- Browsers older than spring 2024 are not supported (Popover API; with
  approach 3B also `light-dark()`).
- The JavaScript tests need Chrome or Edge on the machine.
- The component set is what the brief lists plus textarea, radio group,
  badge, spinner, breadcrumbs and page header. No tooltip, date picker or
  combobox.

## Changes made while building

- **The browser test does not use `--dump-dom`.** Chrome delivers a dialog's
  `close` event with an animation frame, and frames do not advance under the
  fast-forward mode `--dump-dom` needs. The test now runs the browser in
  real time; the self-test posts its results to the test server. It takes
  about two seconds.
- **`/kitchen-sink/selftest` can be run by hand.** It lists its results at
  the foot of the page, so the same checks can be run in Safari or Firefox.
- **Focus returns to a modal's opener from the script**, not only from the
  browser, because a click does not focus a button in every browser. The
  browser test found this.
- **The flash cookie holds up to four messages of 200 characters**, capped
  at 3,800 bytes, not the one kilobyte first written. One kilobyte would cut
  ordinary messages in non-Latin scripts.
- **One sentence per status.** Keel's refusals used to carry a sentence per
  cause (cross-origin, role). They now share the status's sentence, so one
  renderer covers all of them.
- **`ui.ErrorFor` and `ui.NewPager` and `ui.MenuSeparator` were added.**
  `ErrorFor` lets a site build its own error pages from Keel's words.
- **The error page is bare** (no navigation), so it can still be shown when
  the session store or the database is what failed.
- **`seo` imports `web`** for `web.Error`, as well as `config`, and is listed
  for Tailwind's scan because it has a template.
- **The example site runs the security headers before panic recovery**, so
  the page a panic produces carries the nonce.
- **The sortable table example keeps ordinary links** and uses htmx 4's
  inherited attributes to replace only the table; without scripts it reloads
  the page.

## Changes after the independent review

A fresh reviewer found no critical defect and seven important ones, each
confirmed by running code. All seven were fixed, each with a test that failed
first, along with two holes in the confirm dialog graded minor by the
reviewer.

- **Every failed htmx request gets a toast, boosted ones too.** htmx marks a
  boosted link that replaces one part of the page (`hx-select`) exactly like
  a boosted page load. The full error page sent to it was searched for that
  part, and the part vanished. Only a restore from history gets a page now.
  The same rule decides how a one-time message travels.
- **Toasts are shown inside an open modal.** Left in the page they were
  inert: visible but impossible to click, and a click on one closed the
  modal.
- **A dialog ignores pointer clicks for 0.4 seconds after it opens.** The
  second click of a double-click used to close a modal that had just opened,
  or answer the confirm dialog unread.
- **A form marked to ask is held back from htmx until the answer**, an
  answer covers exactly one submit, and a submit button that has gone away
  no longer lets the next submit through unasked.
- **Table links are built from the encoded path** and never start with two
  slashes, which a browser reads as another site.
- **A response with a one-time message is forced to `no-store`** when it
  starts, so `cloudflare.CachePublic` on the same page cannot cache one
  visitor's message for everyone.
- **Messages in the page at load are put into the live region again after
  load**, so a screen reader announces them. This was not tested with a
  screen reader.
- **The browser test grew from 52 to 77 checks**: the plain-form confirm the
  account screens use, the theme surviving a reload, a click on the
  backdrop, and each case above.

## The brief's list, for the builder

The owner's brief for `ui` names: button, input, form field with errors,
select, modal, dropdown, tabs, toast, card, table, pagination, navbar,
footer, empty state, error pages, flash messages, and complete auth, account
and billing screens. Auth and account screens exist; billing is phase 6. The
parts above cover the rest. For `seo` it names the head component (title,
description, canonical, Open Graph, Twitter card, JSON-LD) and sitemap.xml
and robots.txt helpers. The starter is to have "a sample content page with
full SEO tags"; that is `/about`.

## Left to the builder

Exact class strings and icon drawings, the internals of `keel.js`, timing
values, how the self-test page reports results, the layout of the kitchen
sink, and the sample content on `/about`.

## Calls made by the designer, not the owner

1. The kitchen sink is at `/kitchen-sink` in development builds only and
   replaces `/dev/looks`.
2. The JavaScript is tested with an installed Chrome or Edge run headless
   from a Go test (approach 2A).
3. Page changes are ordinary page loads with a CSS view transition;
   `hx-boost` is not switched on (approach 4A).
4. One-time messages are an unsigned flash cookie in `web`, and the auth
   screens move to it (approach 5A). Whether a message travels as a cookie
   or a toast is decided when the response starts, not by the handler.
5. `ui.Page` embeds `seo.Meta` (approach 6A).
6. Errors on htmx requests show as a toast instead of a swapped-in page.
7. Success and notice toasts leave after six seconds; errors stay until
   dismissed.
8. Six components beyond the brief's list (textarea, radio group, badge,
   spinner, breadcrumbs, page header), and a hand-drawn icon set instead of
   an icon library.
9. One new setting, `SITE_NOINDEX`, keeps a staging copy out of search
   engines; outside production nothing is indexable either.
10. One sitemap file with the 50,000 URL limit; no index yet.
11. The light value of faint ink is darkened slightly to reach 4.5:1.
12. Account deletion keeps its typed `DELETE` field and gets no dialog.

The owner's two decisions were approach 3 and approach 7. The owner chose 3B
(the switch) and 7A (the `control-line` token at 3:1).
