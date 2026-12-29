package legal

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/i18n"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// now is the moment every test in this file happens at.
var now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

// testAssets holds the banner's script and nothing else.
func testAssets(t *testing.T) *web.Assets {
	t.Helper()
	a, err := web.NewAssets(Assets, fstest.MapFS{})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// testConsents asks about analytics and marketing.
func testConsents(t *testing.T, change ...func(*Options)) *Consents {
	t.Helper()
	o := Options{Categories: []Category{Analytics, Marketing}, Assets: testAssets(t)}
	for _, fn := range change {
		fn(&o)
	}
	c := New(o)
	c.now = func() time.Time { return now }
	return c
}

// value writes a cookie value the way the banner's script does.
func value(c *Consents, at time.Time, keys ...string) string {
	return c.Version() + ":" + strconv.FormatInt(at.Unix(), 10) + ":" + strings.Join(keys, ".")
}

// with returns a request that carries the consent cookie.
func with(v string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: v})
	return r
}

func TestNewRefusesWhatCannotBeRight(t *testing.T) {
	for name, o := range map[string]Options{
		"a key with capitals":             {Categories: []Category{{Key: "Analytics", Name: "A"}}},
		"a key with a dot":                {Categories: []Category{{Key: "a.b", Name: "A"}}},
		"a key with a colon":              {Categories: []Category{{Key: "a:b", Name: "A"}}},
		"a key with a space":              {Categories: []Category{{Key: "a b", Name: "A"}}},
		"an empty key":                    {Categories: []Category{{Key: "", Name: "A"}}},
		"a very long key":                 {Categories: []Category{{Key: strings.Repeat("a", 40), Name: "A"}}},
		"a key listed twice":              {Categories: []Category{Analytics, Analytics}},
		"the key of the built-in":         {Categories: []Category{{Key: Necessary, Name: "N"}}},
		"a category with no name":         {Categories: []Category{{Key: "analytics"}}},
		"too many categories":             {Categories: many(MaxCategories + 1)},
		"an endpoint elsewhere":           {Categories: []Category{Analytics}, Endpoint: "https://evil.example/consent"},
		"an endpoint with no host scheme": {Categories: []Category{Analytics}, Endpoint: "//evil.example/consent"},
		"a relative endpoint":             {Categories: []Category{Analytics}, Endpoint: "consent"},
		"a policy script":                 {Categories: []Category{Analytics}, PolicyHref: "javascript:alert(1)"},
		"a negative lifetime":             {Categories: []Category{Analytics}, MaxAge: -time.Hour},
		"a lifetime of years":             {Categories: []Category{Analytics}, MaxAge: 800 * 24 * time.Hour},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: New accepted it", name)
				}
			}()
			New(o)
		}()
	}
}

func many(n int) []Category {
	var out []Category
	for i := 0; i < n; i++ {
		out = append(out, Category{Key: "c" + strconv.Itoa(i), Name: "C"})
	}
	return out
}

// Changing what is asked changes the version, so that an old answer is not
// taken for an answer to the new question.
func TestVersionFollowsTheQuestion(t *testing.T) {
	base := testConsents(t).Version()
	if !regexp.MustCompile(`^[0-9a-f]{10}$`).MatchString(base) {
		t.Fatalf("version %q", base)
	}
	if again := testConsents(t).Version(); again != base {
		t.Errorf("the same question has two versions: %q and %q", base, again)
	}
	reordered := testConsents(t, func(o *Options) { o.Categories = []Category{Marketing, Analytics} }).Version()
	if reordered != base {
		t.Error("listing the same categories in another order asks again")
	}
	for name, change := range map[string]func(*Options){
		"one more category":   func(o *Options) { o.Categories = append(o.Categories, Preferences) },
		"one category less":   func(o *Options) { o.Categories = o.Categories[:1] },
		"another category":    func(o *Options) { o.Categories = []Category{Analytics, Preferences} },
		"the site's own bump": func(o *Options) { o.Version = "2" },
	} {
		if v := testConsents(t, change).Version(); v == base {
			t.Errorf("%s did not change the version", name)
		}
	}
	// Two keys cannot be glued into one that looks the same.
	a := testConsents(t, func(o *Options) { o.Categories = []Category{{Key: "ab", Name: "x"}, {Key: "c", Name: "x"}} }).Version()
	b := testConsents(t, func(o *Options) { o.Categories = []Category{{Key: "a", Name: "x"}, {Key: "bc", Name: "x"}} }).Version()
	if a == b {
		t.Error("different keys give the same version")
	}
}

func TestReadingTheCookie(t *testing.T) {
	c := testConsents(t)
	recent := now.Add(-time.Hour)
	for _, tc := range []struct {
		name    string
		value   string
		decided bool
		allowed string
	}{
		{"everything accepted", value(c, recent, "analytics", "marketing"), true, "analytics marketing"},
		{"one category", value(c, recent, "marketing"), true, "marketing"},
		{"necessary only", value(c, recent), true, ""},
		{"the other order", value(c, recent, "marketing", "analytics"), true, "analytics marketing"},
		{"a category listed twice", value(c, recent, "analytics", "analytics"), true, "analytics"},
		{"a category the site no longer knows is dropped", value(c, recent, "analytics", "telemetry"), true, "analytics"},
		{"only unknown categories", value(c, recent, "telemetry"), true, ""},
		{"the built-in named as a category", value(c, recent, "necessary", "marketing"), true, "marketing"},
		{"chosen just inside the lifetime", value(c, now.Add(-DefaultMaxAge+time.Minute), "analytics"), true, "analytics"},
		{"a clock a little ahead", value(c, now.Add(time.Hour), "analytics"), true, "analytics"},

		{"no cookie value", "", false, ""},
		{"an old version", "0000000000:" + strconv.FormatInt(recent.Unix(), 10) + ":analytics", false, ""},
		{"another site's version", testConsents(t, func(o *Options) { o.Version = "2" }).Version() + ":" + strconv.FormatInt(recent.Unix(), 10) + ":analytics", false, ""},
		{"chosen too long ago", value(c, now.Add(-DefaultMaxAge-time.Minute), "analytics"), false, ""},
		{"chosen in the future", value(c, now.Add(48*time.Hour), "analytics"), false, ""},
		{"no time", c.Version() + "::analytics", false, ""},
		{"a time that is not a number", c.Version() + ":yesterday:analytics", false, ""},
		{"a negative time", c.Version() + ":-5:analytics", false, ""},
		{"a time with a sign", c.Version() + ":+" + strconv.FormatInt(recent.Unix(), 10) + ":analytics", false, ""},
		{"a time too long to be one", c.Version() + ":" + strings.Repeat("9", 30) + ":analytics", false, ""},
		{"too few parts", c.Version() + ":" + strconv.FormatInt(recent.Unix(), 10), false, ""},
		{"too many parts", value(c, recent, "analytics") + ":extra", false, ""},
		{"only the version", c.Version(), false, ""},
		{"words", "yes please", false, ""},
		{"json", `{"analytics":true}`, false, ""},
		{"a key with capitals", value(c, recent, "Analytics"), false, ""},
		{"a key with markup", value(c, recent, "<script>"), false, ""},
		{"commas between keys", c.Version() + ":" + strconv.FormatInt(recent.Unix(), 10) + ":analytics,marketing", false, ""},
		{"an empty key between dots", c.Version() + ":" + strconv.FormatInt(recent.Unix(), 10) + ":analytics..marketing", false, ""},
		{"far too long", value(c, recent, strings.Split(strings.Repeat("analytics.", 200)+"marketing", ".")...), false, ""},
		{"long nonsense", strings.Repeat("x", 5000), false, ""},
	} {
		got := c.Read(with(tc.value))
		if got.Decided() != tc.decided || strings.Join(got.Categories(), " ") != tc.allowed {
			t.Errorf("%s: decided %v, allowed %v; want %v, %q", tc.name, got.Decided(), got.Categories(), tc.decided, tc.allowed)
		}
		// Necessary cookies need no permission; nothing else is allowed
		// that was not chosen.
		if !got.Allowed(Necessary) {
			t.Errorf("%s: necessary cookies are refused", tc.name)
		}
		for _, key := range []string{"analytics", "marketing", "telemetry", "", "Analytics"} {
			want := tc.decided && key != "" && strings.Contains(" "+tc.allowed+" ", " "+key+" ")
			if got.Allowed(key) != want {
				t.Errorf("%s: Allowed(%q) = %v", tc.name, key, got.Allowed(key))
			}
		}
	}
	// No cookie at all, and the zero value.
	if got := c.Read(httptest.NewRequest("GET", "/", nil)); got.Decided() || got.Allowed("analytics") || !got.Allowed(Necessary) {
		t.Errorf("without a cookie: %+v", got)
	}
	var zero Consent
	if zero.Decided() || zero.Allowed("analytics") || !zero.Allowed(Necessary) || zero.Categories() != nil || !zero.At().IsZero() {
		t.Errorf("the zero Consent: %+v", zero)
	}
	if at := c.Read(with(value(c, recent, "analytics"))).At(); !at.Equal(recent) {
		t.Errorf("At = %s, want %s", at, recent)
	}
	// Of two cookies with the name, the first is the one browsers send
	// for the closest path; a second one cannot add to it.
	r := with(value(c, recent))
	r.AddCookie(&http.Cookie{Name: CookieName, Value: value(c, recent, "analytics", "marketing")})
	if got := c.Read(r); got.Allowed("analytics") {
		t.Error("a second cookie widened the choice")
	}
}

func TestTheRequestCarriesTheConsent(t *testing.T) {
	c := testConsents(t)
	var seen Consent
	var viaAllowed, viaContext bool
	h := c.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = FromRequest(r)
		viaAllowed = Allowed(r, "analytics")
		viaContext = FromContext(r.Context()).Allowed("analytics")
	}))
	h.ServeHTTP(httptest.NewRecorder(), with(value(c, now, "analytics")))
	if !seen.Decided() || !seen.Allowed("analytics") || seen.Allowed("marketing") || !viaAllowed || !viaContext {
		t.Errorf("after a choice: %+v %v %v", seen, viaAllowed, viaContext)
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if seen.Decided() || viaAllowed || viaContext {
		t.Errorf("before a choice: %+v %v %v", seen, viaAllowed, viaContext)
	}
	// Without the middleware nothing optional is allowed, whatever the
	// cookie says: the site has not said which version it is asking for.
	r := with(value(c, now, "analytics"))
	if FromRequest(r).Decided() || Allowed(r, "analytics") || !Allowed(r, Necessary) {
		t.Error("a request that did not pass the middleware has a consent")
	}
}

// render writes a component for a request that passed the middleware.
func render(t *testing.T, c *Consents, r *http.Request, comp templ.Component) string {
	t.Helper()
	var out bytes.Buffer
	h := web.SecureHeaders(web.SecurityOptions{Env: config.Development})(c.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A page is one render: the layout makes the context that "once
		// per page" is counted in.
		if err := comp.Render(templ.InitializeContext(r.Context()), &out); err != nil {
			t.Fatal(err)
		}
	})))
	h.ServeHTTP(httptest.NewRecorder(), r)
	return out.String()
}

func TestScriptIsThereOnlyWithPermission(t *testing.T) {
	c := testConsents(t)
	tag := Script("analytics", "/static/js/analytics.js")
	if out := render(t, c, httptest.NewRequest("GET", "/", nil), tag); strings.TrimSpace(out) != "" {
		t.Errorf("before a choice the script is in the page:\n%s", out)
	}
	if out := render(t, c, with(value(c, now)), tag); strings.TrimSpace(out) != "" {
		t.Errorf("after refusing, the script is in the page:\n%s", out)
	}
	if out := render(t, c, with(value(c, now, "marketing")), tag); strings.TrimSpace(out) != "" {
		t.Errorf("with permission for something else, the script is in the page:\n%s", out)
	}
	out := render(t, c, with(value(c, now, "analytics")), tag)
	if !regexp.MustCompile(`^<script src="/static/js/analytics\.js" defer nonce="[A-Za-z0-9+/]{22}"></script>$`).MatchString(strings.TrimSpace(out)) {
		t.Errorf("with permission:\n%s", out)
	}
	// An address is written as an address, never as markup.
	out = render(t, c, with(value(c, now, "analytics")), Script("analytics", `/x.js"><script>alert(1)</script>`))
	if strings.Count(out, "<script") != 1 {
		t.Errorf("markup got through:\n%s", out)
	}
	// Outside the middleware there is no permission.
	var plain bytes.Buffer
	if err := tag.Render(context.Background(), &plain); err != nil || strings.TrimSpace(plain.String()) != "" {
		t.Errorf("without the middleware: %v %q", err, plain.String())
	}

	pixel := templ.Raw(`<img src="/pixel.gif" alt="">`)
	whenPixel := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return When("marketing").Render(templ.WithChildren(ctx, pixel), w)
	})
	when := func(r *http.Request) string { return render(t, c, r, whenPixel) }
	if out := when(with(value(c, now, "marketing"))); !strings.Contains(out, "pixel.gif") {
		t.Errorf("When with permission:\n%s", out)
	}
	if out := when(with(value(c, now, "analytics"))); strings.Contains(out, "pixel.gif") {
		t.Errorf("When without permission:\n%s", out)
	}
}

func TestHandlerKeepsTheChoiceForItsWholeLife(t *testing.T) {
	c := testConsents(t, func(o *Options) { o.Secure = true })
	chosen := now.Add(-30 * 24 * time.Hour)
	post := func(r *http.Request) *httptest.ResponseRecorder {
		r.Method = http.MethodPost
		rec := httptest.NewRecorder()
		c.Handler().ServeHTTP(rec, r)
		return rec
	}
	rec := post(with(value(c, chosen, "analytics")))
	if rec.Code != http.StatusNoContent || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("status %d, headers %v", rec.Code, rec.Header())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("%d cookies", len(cookies))
	}
	got := cookies[0]
	left := int((DefaultMaxAge - 30*24*time.Hour) / time.Second)
	if got.Name != CookieName || got.Value != value(c, chosen, "analytics") || got.Path != "/" || got.Domain != "" ||
		got.SameSite != http.SameSiteLaxMode || !got.Secure || got.HttpOnly || got.MaxAge != left {
		t.Errorf("cookie %+v, want %d seconds left", got, left)
	}
	// What the cookie says is written again from what was understood, not
	// copied: an unknown category does not survive.
	rec = post(with(value(c, chosen, "telemetry", "marketing")))
	if got := rec.Result().Cookies()[0].Value; got != value(c, chosen, "marketing") {
		t.Errorf("rewritten as %q", got)
	}
	// Nothing to keep.
	for name, r := range map[string]*http.Request{
		"no cookie":      httptest.NewRequest("POST", "/", nil),
		"an old version": with("0000000000:1:analytics"),
		"nonsense":       with(strings.Repeat("x", 5000)),
	} {
		rec := post(r)
		if rec.Code != http.StatusNoContent || rec.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s: %d, Set-Cookie %q", name, rec.Code, rec.Header().Get("Set-Cookie"))
		}
	}
	// Only a POST: a link or an image on another site cannot trigger it.
	rec = httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, with(value(c, chosen, "analytics")))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("GET: %d %v", rec.Code, rec.Header())
	}

	// Mount puts it at the configured address.
	mounted := testConsents(t, func(o *Options) { o.Endpoint = DefaultPath })
	m := http.NewServeMux()
	Mount(muxRouter{m}, mounted)
	rec = httptest.NewRecorder()
	r := with(value(mounted, chosen, "analytics"))
	r.Method, r.URL.Path = "POST", DefaultPath
	m.ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent || len(rec.Result().Cookies()) != 1 || rec.Result().Cookies()[0].Secure {
		t.Errorf("mounted: %d %v", rec.Code, rec.Header())
	}
}

// muxRouter adapts http.ServeMux to Router.
type muxRouter struct{ *http.ServeMux }

func (m muxRouter) Method(method, pattern string, h http.Handler) { m.Handle(method+" "+pattern, h) }

func TestBannerIsRenderedByTheServer(t *testing.T) {
	c := testConsents(t, func(o *Options) {
		o.Categories = []Category{Analytics, {Key: "chat", Name: "Live chat", Description: "Lets you <talk> to us."}}
		o.PolicyHref = "/cookies"
		o.Endpoint = DefaultPath
		o.Secure = true
		o.Reload = true
	})
	out := render(t, c, httptest.NewRequest("GET", "/", nil), templ.Join(c.Banner(), c.Banner()))
	for _, want := range []string{
		`<keel-consent`,
		`version="` + c.Version() + `"`,
		`cookie="keel_consent"`,
		`max-age="15552000"`,
		`endpoint="/consent"`,
		` secure`, ` reload`,
		`Cookies`,
		`Necessary only`, `Accept all`, `Choose`, `Save choices`,
		`Analytics`, `Help us understand how the site is used`,
		`Live chat`, `Lets you &lt;talk&gt; to us.`,
		`value="analytics"`, `value="chat"`,
		`href="/cookies"`,
		`data-action="necessary"`, `data-action="all"`, `data-action="choose"`, `data-action="save"`, `data-action="close"`,
		`aria-expanded="false"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s\n%s", want, out)
		}
	}
	// It starts hidden: the script shows it when there is no choice yet.
	if !regexp.MustCompile(`<section[^>]*data-banner[^>]*hidden`).MatchString(out) && !regexp.MustCompile(`<section[^>]*hidden[^>]*data-banner`).MatchString(out) {
		t.Errorf("the banner is not hidden to start with:\n%s", out)
	}
	// Refusing is as easy as accepting: the two buttons look the same.
	classOf := func(action string) string {
		m := regexp.MustCompile(`<button[^>]*data-action="` + action + `"[^>]*>`).FindString(out)
		return regexp.MustCompile(`class="([^"]*)"`).FindStringSubmatch(m)[1]
	}
	if classOf("necessary") != classOf("all") {
		t.Errorf("the two answers are styled differently:\n%s\n%s", classOf("necessary"), classOf("all"))
	}
	// The necessary cookies are shown ticked and cannot be unticked; the
	// optional ones start unticked.
	if !regexp.MustCompile(`<input[^>]*type="checkbox"[^>]*checked[^>]*disabled`).MatchString(out) {
		t.Errorf("no ticked, fixed box for the necessary cookies:\n%s", out)
	}
	for _, box := range regexp.MustCompile(`<input[^>]*data-category[^>]*>`).FindAllString(out, -1) {
		if strings.Contains(box, "checked") {
			t.Errorf("an optional category is ticked before the visitor chose: %s", box)
		}
	}
	// The script is in the page once, however many banners, with the
	// page's nonce.
	scripts := regexp.MustCompile(`<script src="/static/js/consent\.[0-9a-f]{12}\.js" defer nonce="[^"]{22}"></script>`).FindAllString(out, -1)
	if len(scripts) != 1 || strings.Count(out, "<script") != 1 {
		t.Errorf("%d script tags:\n%s", strings.Count(out, "<script"), out)
	}
	// Nothing the page's policy forbids.
	for _, bad := range []string{" style=", " onclick", " onload", "javascript:", "<style"} {
		if strings.Contains(out, bad) {
			t.Errorf("the banner contains %q", bad)
		}
	}

	// In Spanish.
	r := httptest.NewRequest("GET", "/", nil)
	r = r.WithContext(ui.WithLang(r.Context(), "es"))
	out = render(t, c, r, c.Banner())
	for _, want := range []string{`Solo las necesarias`, `Aceptar todas`, `Elegir`, `Guardar elección`, `Analíticas`, `Live chat`} {
		if !strings.Contains(out, want) {
			t.Errorf("in Spanish: missing %s", want)
		}
	}
	// Optional parts are left out when not configured.
	bare := testConsents(t)
	out = render(t, bare, httptest.NewRequest("GET", "/", nil), bare.Banner())
	for _, not := range []string{"endpoint=", " secure", " reload", `href="/cookies"`} {
		if strings.Contains(out, not) {
			t.Errorf("a bare banner has %q", not)
		}
	}
	// A site that asks about nothing shows no banner.
	none := testConsents(t, func(o *Options) { o.Categories = nil })
	if out := render(t, none, httptest.NewRequest("GET", "/", nil), none.Banner()); strings.TrimSpace(out) != "" {
		t.Errorf("a site with no optional cookies shows a banner:\n%s", out)
	}
}

func TestSettingsLinkAndLastUpdated(t *testing.T) {
	c := testConsents(t)
	out := render(t, c, httptest.NewRequest("GET", "/", nil), SettingsLink())
	if !regexp.MustCompile(`<button type="button"[^>]*data-keel-consent-open[^>]*hidden[^>]*>Cookie settings</button>`).MatchString(out) {
		t.Errorf("settings link:\n%s", out)
	}
	es := ui.WithLang(context.Background(), "es")
	var b bytes.Buffer
	day := time.Date(2026, 3, 1, 23, 30, 0, 0, time.UTC)
	if err := LastUpdated(day).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `Last updated: <time datetime="2026-03-01">1 March 2026</time>`) {
		t.Errorf("last updated:\n%s", b.String())
	}
	b.Reset()
	if err := LastUpdated(day).Render(es, &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `Última actualización: <time datetime="2026-03-01">1 de marzo de 2026</time>`) {
		t.Errorf("last updated in Spanish:\n%s", b.String())
	}
}

func TestSpanishMessagesMatchTheEnglishOnes(t *testing.T) {
	for _, problem := range i18n.CheckCatalog("es", "legal.") {
		t.Error(problem)
	}
	n := 0
	for _, key := range ui.MessageKeys("es") {
		if strings.HasPrefix(key, "legal.") {
			n++
		}
	}
	if n < 15 {
		t.Errorf("only %d Spanish messages start with legal.", n)
	}
}
