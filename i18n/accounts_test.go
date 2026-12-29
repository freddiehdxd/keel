package i18n_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/authweb"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/i18n"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// sentMail collects the emails the site sends.
type sentMail struct {
	mu   sync.Mutex
	sent []mail.Message
}

func (o *sentMail) Send(_ context.Context, m mail.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sent = append(o.sent, m)
	return nil
}

func (o *sentMail) to(t *testing.T, address string) mail.Message {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	for i := len(o.sent) - 1; i >= 0; i-- {
		if strings.EqualFold(o.sent[i].To, address) {
			return o.sent[i]
		}
	}
	t.Fatalf("no email was sent to %s", address)
	return mail.Message{}
}

// serveMux adapts http.ServeMux to authweb.Router.
type serveMux struct{ *http.ServeMux }

func (m serveMux) Method(method, pattern string, h http.Handler) { m.Handle(method+" "+pattern, h) }

// Keel's account screens know nothing about languages: their routes, form
// actions and redirects are written once, without a prefix. Behind Localize
// they are read in Spanish at /es/..., a form on a Spanish page is answered
// in Spanish, its redirect stays in Spanish, and the email it causes is
// written in Spanish, because the email is written with the request's
// context.
func TestAccountScreensAndEmailsFollowTheLanguage(t *testing.T) {
	pool := keeltest.NewDB(t, auth.Migrations)
	rdb := keeltest.NewRedis(t)
	limiter := ratelimit.New(rdb)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	siteURL, _ := url.Parse("https://example.com")
	outbox := &sentMail{}
	accounts := auth.New(pool, rdb, limiter, authweb.NewNotifier(outbox, web.SiteConfig{URL: siteURL}, "Test Site", log), log, auth.Options{
		Password: auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2},
		Insecure: true,
	})
	assets, err := web.NewAssets(ui.Assets, fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}})
	if err != nil {
		t.Fatal(err)
	}
	langs := i18n.New(i18n.Options{Languages: []string{"en", "es"}, Names: map[string]string{"en": "English", "es": "Español"}})
	meta := seo.Site{Name: "Test Site", URL: siteURL}

	m := serveMux{http.NewServeMux()}
	authweb.Mount(m, authweb.Config{
		Auth: accounts, Limiter: limiter, SiteName: "Test Site", Log: log,
		Page: func(r *http.Request, title string) ui.Page {
			return ui.Page{Meta: langs.Page(r.Context(), meta, r.URL.Path, title, ""), Lang: ui.Lang(r.Context()), Assets: assets}
		},
	})
	handler := langs.Localize(web.ClientIP(web.SecureHeaders(web.SecurityOptions{Env: config.Test})(web.CSRF(accounts.LoadUser(m)))))
	srv := httptest.NewServer(handler)
	defer srv.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	do := func(method, path string, form url.Values, headers ...string) (*http.Response, string) {
		t.Helper()
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequest(method, srv.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp, string(raw)
	}

	// The same screen, at its two addresses.
	resp, page := do("GET", "/es/signup", nil)
	if resp.StatusCode != 200 || !strings.Contains(page, "Crea tu cuenta") || !strings.Contains(page, `<html lang="es">`) || strings.Contains(page, "Create your account") {
		t.Errorf("the Spanish sign-up page: %d\n%.600s", resp.StatusCode, page)
	}
	resp, page = do("GET", "/signup", nil)
	if resp.StatusCode != 200 || !strings.Contains(page, "Create your account") || !strings.Contains(page, `<html lang="en">`) {
		t.Errorf("the English sign-up page: %d\n%.600s", resp.StatusCode, page)
	}

	// A form posted to the Spanish address.
	resp, _ = do("POST", "/es/signup", url.Values{"email": {"ana@example.com"}})
	if resp.StatusCode != 303 || resp.Header.Get("Location") != "/es/signup/sent" {
		t.Errorf("sign-up in Spanish: %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	got := outbox.to(t, "ana@example.com")
	if got.Subject != "Confirma tu correo para Test Site" || !strings.Contains(got.Text, "Abre este enlace") || !strings.Contains(got.HTML, `<html lang="es">`) {
		t.Errorf("the email after a Spanish sign-up: %q\n%s", got.Subject, got.Text)
	}
	// The link in a Spanish email opens the Spanish page.
	if !strings.Contains(got.Text, "/es/verify?token=") {
		t.Errorf("the link in the Spanish email does not lead to the Spanish page:\n%s", got.Text)
	}

	// The screens' own forms post to an address without a language. From
	// a Spanish page they are still answered in Spanish.
	resp, _ = do("POST", "/signup", url.Values{"email": {"luis@example.com"}}, "Referer", srv.URL+"/es/signup")
	if resp.StatusCode != 303 || resp.Header.Get("Location") != "/es/signup/sent" {
		t.Errorf("the page's own form, from the Spanish page: %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if got := outbox.to(t, "luis@example.com"); got.Subject != "Confirma tu correo para Test Site" {
		t.Errorf("the email after the page's own form: %q", got.Subject)
	}

	// And in English nothing changed.
	resp, _ = do("POST", "/signup", url.Values{"email": {"eve@example.com"}}, "Referer", srv.URL+"/signup")
	if resp.StatusCode != 303 || resp.Header.Get("Location") != "/signup/sent" {
		t.Errorf("sign-up in English: %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if got := outbox.to(t, "eve@example.com"); got.Subject != "Confirm your email for Test Site" || !strings.Contains(got.HTML, `<html lang="en">`) || strings.Contains(got.Text, "/es/") || !strings.Contains(got.Text, "/verify?token=") {
		t.Errorf("the email after an English sign-up: %q", got.Subject)
	}

	// An error on a Spanish form is in Spanish.
	resp, page = do("POST", "/es/login", url.Values{"email": {"nobody@example.com"}, "password": {"wrong password here"}})
	if !strings.Contains(page, "El correo electrónico o la contraseña no son correctos.") {
		t.Errorf("a failed login in Spanish: %d\n%.400s", resp.StatusCode, page)
	}
}
