// Package legal holds what a site needs to ask before it sets cookies it
// could work without: a consent banner, the visitor's answer where the
// server can read it, and helpers that leave optional scripts out of the
// page until the answer allows them.
//
// A site lists the kinds of optional cookie it uses (Category), makes one
// Consents with New, adds its Middleware, and puts Banner in its layout.
// Until the visitor answers, Allowed is false for every category, so only
// necessary cookies exist and nothing optional loads. The banner is
// <keel-consent>, a small script with no dependencies that works under the
// site's Content Security Policy.
//
// Without JavaScript the banner stays hidden and never blocks the page.
// No answer can be given, so none is recorded, and the visitor is treated
// as someone who has not agreed: necessary cookies only.
//
// The terms, privacy and refund pages are the site's own; LastUpdated
// writes the line they end with.
package legal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/web"
)

// CookieName is the cookie that holds the visitor's answer. It is a
// first-party cookie the banner's script writes and the server reads. Its
// value is the version of the question, when it was answered, and the keys
// of the categories that were allowed, and nothing about the visitor.
const CookieName = "keel_consent"

// Necessary is the key of the cookies a site cannot work without: the
// session, security and this answer itself. They need no permission, so
// Allowed(Necessary) is always true, and no Category may use the key.
const Necessary = "necessary"

// DefaultMaxAge is how long an answer is kept before the visitor is asked
// again: 180 days, about six months.
const DefaultMaxAge = 180 * 24 * time.Hour

// DefaultPath is where Mount puts Handler when Options.Endpoint names it.
const DefaultPath = "/consent"

// MaxCategories is the most categories a site may list. It keeps the cookie
// small.
const MaxCategories = 12

// Limits on what is read from the cookie.
const (
	// maxValue is the longest cookie value that is looked at.
	maxValue = 512
	// maxAhead is how far in the future an answer's time may lie: a
	// visitor's clock can be wrong by a day.
	maxAhead = 24 * time.Hour
	// maxLifetime is the longest Options.MaxAge: thirteen months, the
	// longest any regulator accepts before asking again.
	maxLifetime = 396 * 24 * time.Hour
)

// keyPattern is what a category's key must look like. The cookie's
// separators, and anything that would need escaping in a cookie or in
// markup, cannot occur in one.
var keyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Category is one kind of optional cookie a site asks about.
type Category struct {
	// Key names the category in code and in the cookie: "analytics".
	// Lower-case letters, digits and underscores, starting with a letter.
	Key string
	// Name is what the visitor reads: "Analytics". It may be the key of a
	// message registered with ui.Register, so that it can be translated;
	// text that is not a message key is shown as it is.
	Name string
	// Description is one sentence about what the category is for. Like
	// Name, it may be a message key.
	Description string
}

// Categories most sites need, with names and descriptions in English and
// Spanish. List the ones the site uses in Options.Categories.
var (
	// Analytics is for measuring how the site is used.
	Analytics = Category{Key: "analytics", Name: "legal.category.analytics.name", Description: "legal.category.analytics.description"}
	// Marketing is for advertising and measuring it.
	Marketing = Category{Key: "marketing", Name: "legal.category.marketing.name", Description: "legal.category.marketing.description"}
	// Preferences is for remembering choices that are not needed for the
	// site to work.
	Preferences = Category{Key: "preferences", Name: "legal.category.preferences.name", Description: "legal.category.preferences.description"}
)

// Options describes what a site asks its visitors.
type Options struct {
	// Categories are the kinds of optional cookie the site uses. With none
	// there is nothing to ask and Banner renders nothing.
	Categories []Category
	// Version is the site's own mark on the question. Change it to ask
	// everyone again, for example after rewriting what a category is for.
	// Adding or removing a category asks again by itself.
	Version string
	// Secure marks the cookie as HTTPS-only. Set it to
	// web.SiteConfig.Secure(), which is false only for local development.
	Secure bool
	// Assets finds the banner's script. It must include legal.Assets.
	// Required to render Banner.
	Assets *web.Assets
	// PolicyHref is where the banner's "cookie policy" link leads, such
	// as "/privacy". Empty leaves the link out.
	PolicyHref string
	// Endpoint is where Handler is mounted, normally DefaultPath. When it
	// is set the banner's script tells the server about each answer, and
	// the server sets the cookie again itself. Some browsers keep a cookie
	// written by a script for only seven days; one set by the server lasts
	// its whole life. Empty leaves this out: the banner still works, and
	// those browsers ask again each week.
	Endpoint string
	// MaxAge is how long an answer is kept. Default DefaultMaxAge.
	MaxAge time.Duration
	// Reload makes the banner reload the page after an answer that
	// changes what is allowed, so that the server can add or leave out
	// the optional scripts. Without it they change on the next page load,
	// and a page can react at once to the keel:consent event.
	Reload bool
}

// Consents is a site's question to its visitors and the means to read
// their answers. Make one with New at startup and share it.
type Consents struct {
	opts    Options
	known   map[string]bool
	version string
	maxAge  time.Duration
	now     func() time.Time
}

// New returns the Consents for a site. It panics when the options cannot
// be right, such as a category key with a capital letter, so that a mistake
// stops the site at startup.
func New(o Options) *Consents {
	if len(o.Categories) > MaxCategories {
		panic("legal.New: more than " + strconv.Itoa(MaxCategories) + " categories")
	}
	c := &Consents{opts: o, known: map[string]bool{}, maxAge: o.MaxAge, now: time.Now}
	c.opts.Categories = append([]Category(nil), o.Categories...)
	keys := make([]string, 0, len(o.Categories))
	for _, cat := range o.Categories {
		switch {
		case !keyPattern.MatchString(cat.Key):
			panic("legal.New: the category key " + strconv.Quote(shorten(cat.Key)) + " must be lower-case letters, digits and underscores, starting with a letter")
		case cat.Key == Necessary:
			panic("legal.New: the key \"necessary\" is taken: necessary cookies are always allowed and are not a category")
		case c.known[cat.Key]:
			panic("legal.New: the category " + strconv.Quote(cat.Key) + " is listed twice")
		case cat.Name == "":
			panic("legal.New: the category " + strconv.Quote(cat.Key) + " has no name")
		}
		c.known[cat.Key] = true
		keys = append(keys, cat.Key)
	}
	if o.Endpoint != "" && !localPath(o.Endpoint) {
		panic("legal.New: Endpoint must be a path on this site, such as " + DefaultPath)
	}
	if o.PolicyHref != "" && !localPath(o.PolicyHref) && !strings.HasPrefix(o.PolicyHref, "https://") {
		panic("legal.New: PolicyHref must be a path on this site or an https:// address")
	}
	switch {
	case c.maxAge == 0:
		c.maxAge = DefaultMaxAge
	case c.maxAge < time.Minute || c.maxAge > maxLifetime:
		panic("legal.New: MaxAge must be between a minute and thirteen months")
	}
	// The version names the question: the site's own mark and the set of
	// categories. Each part is written on its own line, and neither can
	// contain a line break that matters: keys cannot, and the mark comes
	// last.
	sort.Strings(keys)
	sum := sha256.Sum256([]byte(strings.Join(keys, "\n") + "\n\n" + o.Version))
	c.version = hex.EncodeToString(sum[:])[:10]
	return c
}

// shorten cuts a value for an error message.
func shorten(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}

// localPath reports whether p is a path on this site: it starts with
// exactly one slash, which a browser cannot read as another site's name.
func localPath(p string) bool {
	return len(p) > 0 && p[0] == '/' && (len(p) == 1 || (p[1] != '/' && p[1] != '\\'))
}

// Version returns the version of the question: ten characters that change
// when the categories or Options.Version change. An answer to another
// version is not an answer, and the visitor is asked again.
func (c *Consents) Version() string { return c.version }

// Consent is one visitor's answer. The zero value is "has not answered":
// nothing optional is allowed.
type Consent struct {
	decided bool
	at      time.Time
	allowed []string
}

// Decided reports whether the visitor has answered the current question
// and the answer is still within its lifetime.
func (c Consent) Decided() bool { return c.decided }

// At returns when the visitor answered, by their own clock. It is the zero
// time before an answer.
func (c Consent) At() time.Time { return c.at }

// Categories returns the keys of the optional categories the visitor
// allowed, sorted. It is empty after "necessary only" and before an answer;
// Decided tells the two apart.
func (c Consent) Categories() []string { return append([]string(nil), c.allowed...) }

// Allowed reports whether the visitor allowed a category. Necessary is
// always allowed. Everything else is refused until the visitor says yes.
func (c Consent) Allowed(category string) bool {
	if category == Necessary {
		return true
	}
	for _, k := range c.allowed {
		if k == category {
			return true
		}
	}
	return false
}

// Read returns the answer a request carries. Anything but a well-formed
// answer to the current question, given within its lifetime, is no answer:
// a cookie that is malformed, too long, from an older version, too old or
// dated in the future. A category the site does not list is dropped.
func (c *Consents) Read(r *http.Request) Consent {
	ck, err := r.Cookie(CookieName)
	if err != nil {
		return Consent{}
	}
	return c.parse(ck.Value)
}

// parse reads a cookie value: version, a colon, the time of the answer in
// seconds, a colon, and the allowed keys with dots between them.
func (c *Consents) parse(v string) Consent {
	if v == "" || len(v) > maxValue {
		return Consent{}
	}
	parts := strings.Split(v, ":")
	if len(parts) != 3 || parts[0] != c.version {
		return Consent{}
	}
	if n := len(parts[1]); n == 0 || n > 12 {
		return Consent{}
	}
	for _, d := range []byte(parts[1]) {
		if d < '0' || d > '9' {
			return Consent{}
		}
	}
	secs, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return Consent{}
	}
	at, now := time.Unix(secs, 0).UTC(), c.now()
	if at.After(now.Add(maxAhead)) || now.Sub(at) > c.maxAge {
		return Consent{}
	}
	out := Consent{decided: true, at: at}
	if parts[2] == "" {
		return out
	}
	seen := map[string]bool{}
	for _, key := range strings.Split(parts[2], ".") {
		if !keyPattern.MatchString(key) {
			return Consent{}
		}
		if c.known[key] && !seen[key] {
			seen[key] = true
			out.allowed = append(out.allowed, key)
		}
	}
	sort.Strings(out.allowed)
	return out
}

// value writes an answer as a cookie value.
func (c *Consents) value(a Consent) string {
	return c.version + ":" + strconv.FormatInt(a.at.Unix(), 10) + ":" + strings.Join(a.allowed, ".")
}

// consentKey is the context key under which Middleware keeps the answer.
type consentKey struct{}

// Middleware reads the visitor's answer once and keeps it with the request,
// where FromRequest, Allowed and the Script and When components find it.
//
// A page that differs with the answer must not be stored by a shared cache
// such as Cloudflare: one visitor's permission would be served to the next.
// On publicly cached pages use the banner's keel:consent event in the
// site's own script instead of the server-side helpers.
func (c *Consents) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), consentKey{}, c.Read(r))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// FromContext returns the answer Middleware read for this request. Without
// the middleware it is the zero Consent: nothing optional is allowed.
func FromContext(ctx context.Context) Consent {
	a, _ := ctx.Value(consentKey{}).(Consent)
	return a
}

// FromRequest returns the visitor's answer for a request that passed
// through Middleware.
func FromRequest(r *http.Request) Consent { return FromContext(r.Context()) }

// Allowed reports whether the visitor allowed a category, for a request
// that passed through Middleware: legal.Allowed(r, "analytics").
func Allowed(r *http.Request, category string) bool { return FromRequest(r).Allowed(category) }

// Handler makes an answer last. The banner's script writes the cookie and
// then posts here, with nothing in the body; the handler reads the cookie
// it was just sent and, when it holds a valid answer, sets it again from
// the server for what is left of its lifetime. It sets nothing for anything
// else, so it cannot be used to plant a value: the cookie it writes says
// only what the visitor's own cookie already said.
//
// Mount it with Mount, behind web.CSRF like every other POST.
func (c *Consents) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			web.Error(w, r, http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if a := c.Read(r); a.decided {
			left := c.maxAge - c.now().Sub(a.at)
			http.SetCookie(w, &http.Cookie{
				Name: CookieName, Value: c.value(a), Path: "/", MaxAge: max(1, int(min(left, c.maxAge)/time.Second)),
				Secure: c.opts.Secure, SameSite: http.SameSiteLaxMode,
				// Not HttpOnly: the banner's script reads it to know
				// whether to ask.
			})
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// Router is the part of a router Mount needs. chi.Router satisfies it.
type Router interface {
	Method(method, pattern string, h http.Handler)
}

// Mount serves Handler at Options.Endpoint. It does nothing when the
// endpoint is empty.
func Mount(r Router, c *Consents) {
	if c.opts.Endpoint != "" {
		r.Method(http.MethodPost, c.opts.Endpoint, c.Handler())
	}
}
