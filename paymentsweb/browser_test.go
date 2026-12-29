package paymentsweb

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// The way from a buy button to the provider's page depends on how a browser
// applies the page's Content Security Policy, so it is tested where it
// runs. An installed Chrome or Edge loads the pricing cards from a server
// with the real security headers, presses the first buy button, and must
// arrive at the provider's checkout page, which is the Stripe stand-in at
// another address.
//
// A control runs first: a form whose answer is a plain redirect to another
// site. Chrome refuses to follow it, because the policy says forms may only
// post to the site itself. That is why the checkout answers with a page that
// sends the browser on instead. The control is reported, not required: a
// browser that follows the redirect needs no such page, and loses nothing
// by getting one.
func TestCheckoutReachesTheProviderInARealBrowser(t *testing.T) {
	keeltest.Browser(t) // skip, or fail when a browser is required, before any setup
	s := newSite(t, siteOptions{})

	// Another site, for the control. If the browser gets there it is sent
	// back so the test can carry on.
	var followed atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Store(true)
		http.Redirect(w, r, s.srv.URL+"/test/buy", http.StatusFound)
	}))
	defer elsewhere.Close()

	page := func(step string, content templ.Component) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			body := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
				if _, err := io.WriteString(w, `<div id="test-step" data-step="`+step+`"></div>`); err != nil {
					return err
				}
				if content != nil {
					if err := content.Render(ctx, w); err != nil {
						return err
					}
				} else if err := Pricing(PricingFor(r, s.pay, "")).Render(ctx, w); err != nil {
					return err
				}
				_, err := io.WriteString(w, `<script src="`+s.assets.Path("test/leave.js")+`" defer nonce="`+web.Nonce(ctx)+`"></script>`)
				return err
			})
			p := ui.Page{Meta: seo.Meta{Title: "Checkout test"}, Assets: s.assets}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = ui.Base(p).Render(templ.WithChildren(r.Context(), body), w)
		}
	}
	// The browser starts here: it gets the account's session, then the
	// control page.
	s.mux.HandleFunc("GET /test/start", func(w http.ResponseWriter, r *http.Request) {
		res, err := s.auth.Login(r.Context(), "ana@example.com", password, auth.Meta{IP: "127.0.0.1", UserAgent: r.UserAgent()})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.auth.SetSession(w, res.SessionToken)
		http.Redirect(w, r, "/test/control", http.StatusSeeOther)
	})
	s.mux.HandleFunc("GET /test/control", page("control", templ.Raw(`<form id="direct" method="post" action="/test/direct"></form>`)))
	s.mux.HandleFunc("POST /test/direct", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/landed", http.StatusSeeOther)
	})
	s.mux.HandleFunc("GET /test/buy", page("buy", nil))

	// The report is the browser arriving at the provider's checkout page.
	arrived := make(chan []byte, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			for _, path := range s.fake.Visits() {
				if strings.HasPrefix(path, "/c/pay/cs_test_") {
					arrived <- []byte(path)
					return
				}
			}
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()

	run := keeltest.StartBrowser(t, s.srv.URL+"/test/start")
	path := string(run.AwaitReport(t, arrived, 90*time.Second))

	// It arrived at the session the checkout made for this account.
	sessions := s.fake.Count("POST", "/v1/checkout/sessions")
	if sessions != 1 {
		t.Errorf("%d checkout sessions were created, want 1", sessions)
	}
	if got := "/c/pay/" + s.fake.SessionID(path); got != path {
		t.Errorf("the browser arrived at %q", path)
	}
	if followed.Load() {
		t.Logf("%s followed a redirect to another site after a form post; it does not need the page that sends it on", run.Name())
	} else {
		t.Logf("%s refused the redirect to another site after a form post, and reached the provider through the page that sends it on", run.Name())
	}
}
