package ui

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/web"
)

func html(t *testing.T, c templ.Component, child string) string {
	t.Helper()
	ctx := context.Background()
	if child != "" {
		ctx = templ.WithChildren(ctx, templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
			_, err := io.WriteString(w, child)
			return err
		}))
	}
	var buf bytes.Buffer
	if err := c.Render(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func noInlineCode(t *testing.T, name, out string) {
	t.Helper()
	if strings.Contains(out, "<style") || regexp.MustCompile(`\sstyle=`).MatchString(out) || regexp.MustCompile(`(?i)\son[a-z]+=`).MatchString(out) {
		t.Errorf("%s has inline style or script:\n%s", name, out)
	}
}

func TestButton(t *testing.T) {
	out := html(t, Button(ButtonProps{}), "Save changes")
	if !strings.Contains(out, `type="submit"`) || !strings.Contains(out, "Save changes") || !strings.Contains(out, "bg-accent") {
		t.Fatalf("default button:\n%s", out)
	}
	out = html(t, Button(ButtonProps{Kind: ButtonDanger, Type: "button", Full: true, Name: "confirm", Value: `"><script>`}), "Delete")
	if !strings.Contains(out, `type="button"`) || !strings.Contains(out, "bg-danger") || !strings.Contains(out, "w-full") || !strings.Contains(out, `name="confirm"`) {
		t.Fatalf("danger button:\n%s", out)
	}
	if strings.Contains(out, "<script>") {
		t.Fatalf("a button value was not escaped:\n%s", out)
	}
	noInlineCode(t, "Button", out)
}

func TestFieldIsWiredForAccessibility(t *testing.T) {
	out := html(t, Field(FieldProps{
		Name: "email", Label: "Email address", Type: "email", Value: `a"b@example.com`,
		Hint: "We send a confirmation link.", Error: "Enter a valid email address.", Autocomplete: "email", Required: true,
	}), "")
	for _, want := range []string{
		`<label for="f-email"`, `id="f-email"`, `name="email"`, `type="email"`, `autocomplete="email"`, ` required`,
		`aria-invalid="true"`, `aria-describedby="f-email-hint f-email-error"`,
		`id="f-email-hint"`, `id="f-email-error"`, `value="a&#34;b@example.com"`,
		"Email address", "We send a confirmation link.", "Enter a valid email address.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("field lacks %s:\n%s", want, out)
		}
	}
	noInlineCode(t, "Field", out)

	plain := html(t, Field(FieldProps{Name: "name", Label: "Name"}), "")
	if strings.Contains(plain, `aria-invalid="`) || strings.Contains(plain, `aria-describedby="`) || strings.Contains(plain, " required") {
		t.Errorf("a plain field carries error or hint wiring:\n%s", plain)
	}
}

// A password must never be sent back to the browser in the page.
func TestPasswordFieldNeverEchoesItsValue(t *testing.T) {
	out := html(t, Field(FieldProps{Name: "password", Label: "Password", Type: "password", Value: "hunter2hunter2", Autocomplete: "current-password"}), "")
	if strings.Contains(out, "hunter2") || strings.Contains(out, "value=") {
		t.Fatalf("the password was rendered:\n%s", out)
	}
}

func TestAlertAndCardAndLinks(t *testing.T) {
	errAlert := html(t, Alert(AlertError), "Something went wrong.")
	if !strings.Contains(errAlert, `role="alert"`) || !strings.Contains(errAlert, "bg-danger-surface") {
		t.Errorf("error alert:\n%s", errAlert)
	}
	ok := html(t, Alert(AlertSuccess), "Saved.")
	if !strings.Contains(ok, `role="status"`) || !strings.Contains(ok, "bg-success-surface") {
		t.Errorf("success alert:\n%s", ok)
	}
	if card := html(t, Card(), "<p>inside</p>"); !strings.Contains(card, "rounded-card") || !strings.Contains(card, "<p>inside</p>") {
		t.Errorf("card:\n%s", card)
	}
	link := html(t, TextLink("/login?next=%2Faccount"), "Log in")
	if !strings.Contains(link, `href="/login?next=%2Faccount"`) || !strings.Contains(link, "text-link") {
		t.Errorf("link:\n%s", link)
	}
	// A javascript: address must never become a working link.
	bad := html(t, TextLink("javascript:alert(1)"), "x")
	if strings.Contains(bad, "javascript:alert") {
		t.Errorf("a javascript: link was rendered:\n%s", bad)
	}
	bad = html(t, LinkButton("javascript:alert(1)", ButtonPrimary, false), "x")
	if strings.Contains(bad, "javascript:alert") {
		t.Errorf("a javascript: link button was rendered:\n%s", bad)
	}
}

func TestCheckbox(t *testing.T) {
	out := html(t, Checkbox("remember", "Remember this browser", true), "")
	if !strings.Contains(out, `type="checkbox"`) || !strings.Contains(out, `name="remember"`) || !strings.Contains(out, " checked") || !strings.Contains(out, "Remember this browser") {
		t.Fatalf("checkbox:\n%s", out)
	}
	if strings.Contains(html(t, Checkbox("x", "y", false), ""), " checked") {
		t.Fatal("an unchecked box rendered as checked")
	}
}

func TestTurnstileWidget(t *testing.T) {
	if out := html(t, Turnstile(""), ""); strings.TrimSpace(out) != "" {
		t.Fatalf("a disabled check rendered something: %q", out)
	}
	var out string
	h := web.SecureHeaders(web.SecurityOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		if err := Turnstile("1x00000000000000000000AA").Render(r.Context(), &buf); err != nil {
			t.Fatal(err)
		}
		out = buf.String()
		if !strings.Contains(out, `nonce="`+web.Nonce(r.Context())+`"`) {
			t.Errorf("the Turnstile script has no nonce and would be blocked:\n%s", out)
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	for _, want := range []string{`class="cf-turnstile`, `data-sitekey="1x00000000000000000000AA"`, `src="https://challenges.cloudflare.com/turnstile/v0/api.js"`, "<noscript>"} {
		if !strings.Contains(out, want) {
			t.Errorf("widget lacks %s:\n%s", want, out)
		}
	}
}

func TestNoIndex(t *testing.T) {
	a := testAssets(t)
	if out := render(t, Page{Title: "t", Assets: a, NoIndex: true}, ""); !strings.Contains(out, `<meta name="robots" content="noindex">`) {
		t.Errorf("NoIndex:\n%s", out)
	}
	if out := render(t, Page{Title: "t", Assets: a}, ""); strings.Contains(out, "noindex") {
		t.Errorf("a normal page asks not to be indexed:\n%s", out)
	}
}

func TestTranslationLookup(t *testing.T) {
	Register("en", map[string]string{"test.hello": "Hello, %s."})
	Register("es", map[string]string{"test.hello": "Hola, %s."})
	ctx := context.Background()
	if got := T(ctx, "test.hello", "Ana"); got != "Hello, Ana." {
		t.Errorf("T = %q", got)
	}
	if got := T(WithLang(ctx, "es"), "test.hello", "Ana"); got != "Hola, Ana." {
		t.Errorf("T(es) = %q", got)
	}
	// A language without the key falls back to English; a key nobody has
	// shows itself, so the gap is visible on the page.
	if got := T(WithLang(ctx, "fr"), "test.hello", "Ana"); got != "Hello, Ana." {
		t.Errorf("fallback = %q", got)
	}
	if got := T(ctx, "test.missing"); got != "test.missing" {
		t.Errorf("missing key = %q", got)
	}
	if !HasMessage("en", "test.hello") || HasMessage("en", "test.missing") {
		t.Error("HasMessage is wrong")
	}
	defer func() {
		if recover() == nil {
			t.Error("registering one key with two texts did not panic")
		}
	}()
	Register("en", map[string]string{"test.hello": "Something else"})
}

// Light and dark must define the same colour tokens, or a component would
// show a light colour on a dark page. Every token must be mapped onto
// Tailwind exactly once.
func TestLightAndDarkDefineTheSameColours(t *testing.T) {
	data, err := os.ReadFile("css/keel.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(data)
	light := strings.Index(css, "/* ---- Light ---- */")
	dark := strings.Index(css, "/* ---- Dark ---- */")
	end := strings.Index(css, "/* Map the tokens")
	if light < 0 || dark < light || end < dark {
		t.Fatal("the token file does not have its Light, Dark and mapping parts in order")
	}
	token := regexp.MustCompile(`(--keel-[a-z-]+):`)
	names := func(block string) map[string]bool {
		out := map[string]bool{}
		for _, m := range token.FindAllStringSubmatch(block, -1) {
			out[m[1]] = true
		}
		return out
	}
	lightTokens, darkTokens := names(css[light:dark]), names(css[dark:end])
	if len(lightTokens) < 20 {
		t.Fatalf("only %d tokens found; the scan is broken", len(lightTokens))
	}
	for tok := range lightTokens {
		colour := !strings.Contains(tok, "font") && !strings.Contains(tok, "radius")
		if colour && !darkTokens[tok] {
			t.Errorf("dark does not define %s", tok)
		}
		if strings.Count(css, "var("+tok+")") != 1 {
			t.Errorf("%s is mapped onto Tailwind %d times, want once", tok, strings.Count(css, "var("+tok+")"))
		}
	}
	for tok := range darkTokens {
		if !lightTokens[tok] {
			t.Errorf("dark defines %s, which light does not", tok)
		}
	}
	if strings.Contains(css, "[data-look") || strings.Contains(css, "@font-face {") {
		t.Error("the token file still carries a second look or a web font")
	}
}
