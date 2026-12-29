package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/web"
)

// sentMail is a mail.Sender that keeps what it is given, after checking it
// the way a real sender does.
type sentMail struct {
	mu   sync.Mutex
	list []mail.Message
	err  error
	// hold, when set, makes Send wait until it is closed.
	hold chan struct{}
}

func (s *sentMail) Send(ctx context.Context, m mail.Message) error {
	if s.hold != nil {
		select {
		case <-s.hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := mail.Validate("Alerts <alerts@example.com>", m); err != nil {
		return fmt.Errorf("the alert email is not a valid message: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.list = append(s.list, m)
	return nil
}

func (s *sentMail) all() []mail.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]mail.Message(nil), s.list...)
}

// hook is a stand-in webhook receiver. It checks every delivery the way the
// documentation tells a receiver to, and keeps the ones that pass.
type hook struct {
	srv    *httptest.Server
	secret config.Secret
	// now is the receiver's clock.
	now func() time.Time

	mu       sync.Mutex
	got      []AlertMessage
	refused  []string
	status   int
	lastBody string
}

func newHook(t *testing.T, secret string) *hook {
	h := &hook{secret: config.Secret(secret), status: http.StatusNoContent, now: time.Now}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.lastBody = string(body)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			h.refused = append(h.refused, "not a JSON POST")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := VerifyAlert(h.secret, r.Header, body, h.now()); err != nil {
			h.refused = append(h.refused, err.Error())
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var m AlertMessage
		if err := json.Unmarshal(body, &m); err != nil {
			h.refused = append(h.refused, err.Error())
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.got = append(h.got, m)
		w.WriteHeader(h.status)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *hook) all() []AlertMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]AlertMessage(nil), h.got...)
}

// alertFixture is an Alerter with an email sender and a webhook receiver.
type alertFixture struct {
	a    *Alerter
	mail *sentMail
	hook *hook
	logs *logBuffer
	now  time.Time
	mu   sync.Mutex
}

const hookSecret = "webhook-secret-0123456789"

func newAlertFixture(t *testing.T, change func(*AlertConfig)) *alertFixture {
	t.Helper()
	f := &alertFixture{mail: &sentMail{}, hook: newHook(t, hookSecret), now: time.Now()}
	log, logs := newLog()
	f.logs = logs
	c := AlertConfig{
		Email: "owner@example.com", Sender: f.mail,
		WebhookURL: f.hook.srv.URL + "/hooks/alerts-path-token", WebhookSecret: hookSecret,
		SiteName: "Example", HTTPClient: f.hook.srv.Client(),
	}
	if change != nil {
		change(&c)
	}
	a, err := NewAlerter(c, log)
	if err != nil {
		t.Fatal(err)
	}
	a.now = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.now
	}
	f.a = a
	f.hook.now = a.now
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	return f
}

// advance moves the fixture's clock.
func (f *alertFixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// wait blocks until every alert accepted so far has been sent or dropped.
func (f *alertFixture) wait(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := f.a.wait(ctx); err != nil {
		t.Fatalf("alerts were still being sent: %v", err)
	}
}

func TestAnAlertGoesToEmailAndTheWebhook(t *testing.T) {
	f := newAlertFixture(t, nil)
	f.a.Alert(context.Background(), "disk-full", "The disk is almost full", "Only 2% of /var is free.")
	f.wait(t)

	mails := f.mail.all()
	if len(mails) != 1 {
		t.Fatalf("%d emails sent, want 1\n%s", len(mails), f.logs.String())
	}
	m := mails[0]
	if m.To != "owner@example.com" || m.Subject != "[Example] The disk is almost full" {
		t.Errorf("email to %q, subject %q", m.To, m.Subject)
	}
	for _, want := range []string{"The disk is almost full", "Only 2% of /var is free.", "disk-full", "Example"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("the email does not mention %q:\n%s", want, m.Text)
		}
	}
	if m.HTML != "" {
		t.Errorf("the alert email has an HTML part")
	}

	if len(f.hook.refused) != 0 {
		t.Fatalf("the webhook receiver refused a delivery: %v", f.hook.refused)
	}
	hooks := f.hook.all()
	if len(hooks) != 1 {
		t.Fatalf("%d webhook deliveries, want 1\n%s", len(hooks), f.logs.String())
	}
	h := hooks[0]
	if h.Site != "Example" || h.Key != "disk-full" || h.Title != "The disk is almost full" || h.Detail != "Only 2% of /var is free." || h.Time.IsZero() || h.Held != 0 {
		t.Errorf("webhook message = %+v", h)
	}
	if !strings.Contains(f.logs.String(), "disk-full") {
		t.Errorf("the alert was not logged")
	}
}

func TestTheSameAlertIsSentOncePerTenMinutes(t *testing.T) {
	f := newAlertFixture(t, nil)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		f.a.Alert(ctx, "db-down", "The database is down", "attempt")
	}
	f.a.Alert(ctx, "other", "Something else", "a different key is not held back")
	f.wait(t)
	if n := len(f.mail.all()); n != 2 {
		t.Fatalf("%d emails, want 2 (one per key)", n)
	}

	f.advance(9*time.Minute + 59*time.Second)
	f.a.Alert(ctx, "db-down", "The database is down", "still inside the ten minutes")
	f.wait(t)
	if n := len(f.mail.all()); n != 2 {
		t.Fatalf("%d emails after 9m59s, want still 2", n)
	}

	f.advance(time.Second)
	f.a.Alert(ctx, "db-down", "The database is down", "ten minutes later")
	f.wait(t)
	mails := f.mail.all()
	if len(mails) != 3 {
		t.Fatalf("%d emails after ten minutes, want 3", len(mails))
	}
	// The five held back are reported with the next one that is sent.
	if !strings.Contains(mails[2].Text, "5 more") {
		t.Errorf("the email does not say how many were held back:\n%s", mails[2].Text)
	}
	hooks := f.hook.all()
	if len(hooks) != 3 || hooks[2].Held != 5 {
		t.Errorf("webhook deliveries = %+v", hooks)
	}
}

func TestAlertsNeverBlockTheCaller(t *testing.T) {
	f := newAlertFixture(t, nil)
	f.mail.hold = make(chan struct{})
	began := time.Now()
	// Far more alerts than can be in flight at once, while nothing can be
	// delivered.
	for i := 0; i < 200; i++ {
		f.a.Alert(context.Background(), fmt.Sprintf("key-%d", i), "Stuck", "the mail server does not answer")
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("200 alerts took %v with a mail server that does not answer", took)
	}
	close(f.mail.hold)
	f.wait(t)
	sent := len(f.mail.all())
	if sent == 0 || sent > maxAlertsPerWindow {
		t.Errorf("%d emails sent, want between 1 and %d", sent, maxAlertsPerWindow)
	}
	if !strings.Contains(f.logs.String(), "not sent") {
		t.Errorf("dropped alerts were not logged")
	}
}

func TestAnAlertFromARequestOutlivesTheRequest(t *testing.T) {
	f := newAlertFixture(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	f.mail.hold = make(chan struct{})
	f.a.Alert(ctx, "late", "Sent after the request ended", "detail")
	cancel() // the request is over
	close(f.mail.hold)
	f.wait(t)
	if n := len(f.mail.all()); n != 1 {
		t.Fatalf("%d emails, want 1: the alert must not die with the request", n)
	}
}

func TestAFailedDeliveryIsLoggedWithoutSecrets(t *testing.T) {
	f := newAlertFixture(t, nil)
	f.mail.err = errors.New("the mail server said no")
	f.hook.status = http.StatusInternalServerError
	f.a.Alert(context.Background(), "k", "Title", "detail")
	f.wait(t)
	logs := f.logs.String()
	if !strings.Contains(logs, "the mail server said no") || !strings.Contains(logs, "500") {
		t.Errorf("failures were not logged:\n%s", logs)
	}

	// A receiver that is gone: the client's error would repeat the address,
	// which can hold a token.
	f.hook.srv.Close()
	f.a.Alert(context.Background(), "k2", "Title", "detail")
	f.wait(t)
	logs = f.logs.String()
	for _, secret := range []string{hookSecret, "alerts-path-token"} {
		if strings.Contains(logs, secret) {
			t.Errorf("the log holds %q:\n%s", secret, logs)
		}
	}
}

func TestThePanicHookSaysWhereAndNothingTheVisitorSent(t *testing.T) {
	f := newAlertFixture(t, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		var list []int
		_ = list[len(r.PathValue("id"))] // index out of range
	})
	mux.HandleFunc("GET /custom", func(w http.ResponseWriter, r *http.Request) {
		panic("custom panic text with visitor-data-in-panic")
	})
	h := web.RequestID(web.RecoverWith(f.a.log, f.a.Panic)(mux))

	req := httptest.NewRequest("POST", "/orders/path-token-777?token=query-token-888", strings.NewReader("card=body-secret-999"))
	req.Header.Set("Cookie", "session=cookie-secret-555")
	req.Header.Set("Authorization", "Bearer header-secret-444")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest("GET", "/custom?x=query-token-888", nil))
	f.wait(t)

	mails, hooks := f.mail.all(), f.hook.all()
	if len(mails) != 2 || len(hooks) != 2 {
		t.Fatalf("%d emails and %d webhook deliveries, want 2 and 2\n%s", len(mails), len(hooks), f.logs.String())
	}
	var first, second mail.Message
	for _, m := range mails {
		if strings.Contains(m.Subject, "/orders/") {
			first = m
		} else {
			second = m
		}
	}
	if first.Subject != "[Example] Panic in POST /orders/{id}" {
		t.Errorf("subject = %q", first.Subject)
	}
	for _, want := range []string{"POST /orders/{id}", "index out of range", rec.Header().Get("X-Request-ID"), "alert_test.go"} {
		if !strings.Contains(first.Text, want) {
			t.Errorf("the alert does not hold %q:\n%s", want, first.Text)
		}
	}
	// A panic value the code made up could hold anything, so only its type
	// is sent; the full value is in the server's log under the request ID.
	if !strings.Contains(second.Text, "string") || !strings.Contains(second.Text, rec2.Header().Get("X-Request-ID")) {
		t.Errorf("the second alert:\n%s", second.Text)
	}
	everything := f.hook.lastBody
	for _, m := range mails {
		everything += m.Subject + m.Text
	}
	for _, h := range hooks {
		everything += h.Title + h.Detail + h.Key
	}
	for _, secret := range []string{"path-token-777", "query-token-888", "body-secret-999", "cookie-secret-555", "header-secret-444", "visitor-data-in-panic"} {
		if strings.Contains(everything, secret) {
			t.Errorf("an alert holds %q, which came from the visitor", secret)
		}
	}
}

func TestPanicsAreHeldBackPerRoute(t *testing.T) {
	f := newAlertFixture(t, func(c *AlertConfig) {
		// A router that does not set the request's pattern names the route
		// through this function.
		c.Route = func(r *http.Request) string { return r.Method + " /named-by-the-site" }
	})
	h := web.RecoverWith(f.a.log, f.a.Panic)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("x") }))
	for i := 0; i < 3; i++ {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", fmt.Sprintf("/thing/%d", i), nil))
	}
	f.wait(t)
	mails := f.mail.all()
	if len(mails) != 1 || mails[0].Subject != "[Example] Panic in GET /named-by-the-site" {
		t.Fatalf("emails = %+v", mails)
	}
}

func TestQueryStringsAreRemovedFromEveryAlert(t *testing.T) {
	f := newAlertFixture(t, nil)
	f.a.JobGivenUp("send-receipt", 4821, 5, `Post "https://api.example.com/v1/send?api_key=job-secret-123&x=1": context deadline exceeded`)
	f.wait(t)
	mails := f.mail.all()
	if len(mails) != 1 {
		t.Fatalf("%d emails, want 1", len(mails))
	}
	m := mails[0]
	if m.Subject != "[Example] Job given up: send-receipt" {
		t.Errorf("subject = %q", m.Subject)
	}
	for _, want := range []string{"send-receipt", "4821", "5 times", "https://api.example.com/v1/send", "context deadline exceeded"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("the alert does not hold %q:\n%s", want, m.Text)
		}
	}
	if strings.Contains(m.Text, "job-secret-123") || strings.Contains(f.hook.lastBody, "job-secret-123") || strings.Contains(f.logs.String(), "job-secret-123") {
		t.Errorf("a query string was sent or logged:\n%s", m.Text)
	}
}

func TestTheBackupMissedAlert(t *testing.T) {
	f := newAlertFixture(t, nil)
	f.a.BackupMissed(50 * time.Hour)
	f.wait(t)
	f.advance(time.Hour)
	f.a.BackupMissed(0)
	f.wait(t)
	mails := f.mail.all()
	if len(mails) != 2 {
		t.Fatalf("%d emails, want 2", len(mails))
	}
	if !strings.Contains(mails[0].Subject, "2 days") || !strings.Contains(mails[0].Text, "50 hours") {
		t.Errorf("first alert: %q\n%s", mails[0].Subject, mails[0].Text)
	}
	if !strings.Contains(mails[1].Subject, "no good database backup") {
		t.Errorf("second alert: %q", mails[1].Subject)
	}
}

func TestLongAndOddTextIsMadeSafeToSend(t *testing.T) {
	f := newAlertFixture(t, nil)
	f.a.Alert(context.Background(), "odd", "A title\r\nBcc: someone@example.com "+strings.Repeat("long ", 100), strings.Repeat("détail ", 5000))
	f.wait(t)
	mails := f.mail.all()
	if len(mails) != 1 {
		t.Fatalf("%d emails, want 1:\n%s", len(mails), f.logs.String())
	}
	if strings.ContainsAny(mails[0].Subject, "\r\n") || len(mails[0].Subject) > 255 {
		t.Errorf("subject = %q", mails[0].Subject)
	}
	if len(mails[0].Text) > 6000 {
		t.Errorf("the email body is %d bytes", len(mails[0].Text))
	}
}

func TestWebhookAddressesMustBeHTTPSOutsideDevelopment(t *testing.T) {
	log, _ := newLog()
	base := AlertConfig{WebhookSecret: hookSecret}
	for _, addr := range []string{"http://hooks.internal.test/hook", "ftp://hooks.internal.test/hook", "hooks.internal.test/hook", "https://", "https://user:pw@hooks.internal.test/hook"} {
		c := base
		c.WebhookURL = addr
		if _, err := NewAlerter(c, log); err == nil {
			t.Errorf("%q was accepted", addr)
		} else if strings.Contains(err.Error(), "hooks.internal.test") {
			t.Errorf("the error repeats the address: %v", err)
		}
	}
	c := base
	c.WebhookURL, c.AllowHTTP = "http://127.0.0.1:9/hook", true
	if _, err := NewAlerter(c, log); err != nil {
		t.Errorf("http was refused in development: %v", err)
	}
	c = AlertConfig{WebhookURL: "https://hooks.internal.test/hook"}
	if _, err := NewAlerter(c, log); err == nil {
		t.Errorf("a webhook without a secret was accepted")
	}
	c = AlertConfig{Email: "owner@example.com"}
	if _, err := NewAlerter(c, log); err == nil {
		t.Errorf("an email address without a sender was accepted")
	}
}

func TestVerifyAlert(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"key":"k"}`)
	h := http.Header{}
	signAlert(h, hookSecret, body, now)
	if h.Get(AlertTimestampHeader) != "1800000000" || !strings.HasPrefix(h.Get(AlertSignatureHeader), "v1=") {
		t.Fatalf("headers = %v", h)
	}
	if err := VerifyAlert(hookSecret, h, body, now.Add(time.Minute)); err != nil {
		t.Fatalf("a good delivery was refused: %v", err)
	}
	if err := VerifyAlert("another-secret-0123456789", h, body, now); err == nil {
		t.Error("the wrong secret was accepted")
	}
	if err := VerifyAlert(hookSecret, h, []byte(`{"key":"changed"}`), now); err == nil {
		t.Error("a changed body was accepted")
	}
	if err := VerifyAlert(hookSecret, h, body, now.Add(6*time.Minute)); err == nil {
		t.Error("an old delivery was accepted")
	}
	if err := VerifyAlert(hookSecret, h, body, now.Add(-6*time.Minute)); err == nil {
		t.Error("a delivery from the future was accepted")
	}
	moved := h.Clone()
	moved.Set(AlertTimestampHeader, "1800000001")
	if err := VerifyAlert(hookSecret, moved, body, now); err == nil {
		t.Error("a changed timestamp was accepted")
	}
	if err := VerifyAlert(hookSecret, http.Header{}, body, now); err == nil {
		t.Error("a delivery without headers was accepted")
	}
	if err := VerifyAlert("", h, body, now); err == nil {
		t.Error("an empty secret was accepted")
	}
}

func TestANilAlerterDoesNothing(t *testing.T) {
	var a *Alerter
	a.Alert(context.Background(), "k", "t", "d")
	a.Panic(httptest.NewRequest("GET", "/", nil), "x")
	a.JobGivenUp("kind", 1, 1, "reason")
	a.BackupMissed(time.Hour)
	if err := a.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAnAlerterWithNowhereToSendStillLogs(t *testing.T) {
	log, logs := newLog()
	a, err := NewAlerter(AlertConfig{SiteName: "Example"}, log)
	if err != nil {
		t.Fatal(err)
	}
	a.Alert(context.Background(), "quiet", "Nobody is told", "but it is logged")
	if err := a.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "Nobody is told") {
		t.Errorf("the alert was not logged:\n%s", logs.String())
	}
}

func TestAlertSettings(t *testing.T) {
	l := loaderFor(map[string]string{})
	c := LoadAlertConfig(l)
	if err := l.Err(); err != nil || c.Email != "" || c.WebhookURL != "" {
		t.Fatalf("with nothing set: %+v, %v", c, err)
	}

	l = loaderFor(map[string]string{
		"ALERT_EMAIL":          "owner@example.com",
		"ALERT_WEBHOOK_URL":    "https://alerts.example.com/hook",
		"ALERT_WEBHOOK_SECRET": hookSecret,
	})
	c = LoadAlertConfig(l)
	if err := l.Err(); err != nil {
		t.Fatal(err)
	}
	if c.Email != "owner@example.com" || c.WebhookURL != "https://alerts.example.com/hook" || c.WebhookSecret.Reveal() != hookSecret || c.AllowHTTP {
		t.Fatalf("config = %+v", c)
	}

	bad := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"an address with a name", map[string]string{"ALERT_EMAIL": "Owner <owner@example.com>"}, "ALERT_EMAIL"},
		{"a webhook without a secret", map[string]string{"ALERT_WEBHOOK_URL": "https://alerts.example.com/hook"}, "ALERT_WEBHOOK_SECRET"},
		{"a short secret", map[string]string{"ALERT_WEBHOOK_URL": "https://alerts.example.com/hook", "ALERT_WEBHOOK_SECRET": "short"}, "ALERT_WEBHOOK_SECRET"},
		{"plain http in production", map[string]string{"ALERT_WEBHOOK_URL": "http://alerts.example.com/hook", "ALERT_WEBHOOK_SECRET": hookSecret}, "ALERT_WEBHOOK_URL"},
	}
	for _, tc := range bad {
		l := loaderFor(tc.env)
		LoadAlertConfig(l)
		if err := l.Err(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: problems = %v, want one that mentions %s", tc.name, err, tc.want)
		} else if strings.Contains(err.Error(), "alerts.example.com") || strings.Contains(err.Error(), hookSecret) {
			t.Errorf("%s: the problem repeats a value: %v", tc.name, err)
		}
	}

	l = loaderFor(map[string]string{"KEEL_ENV": "development", "ALERT_WEBHOOK_URL": "http://127.0.0.1:9000/hook", "ALERT_WEBHOOK_SECRET": hookSecret})
	c = LoadAlertConfig(l)
	if err := l.Err(); err != nil || !c.AllowHTTP {
		t.Errorf("http in development: %+v, %v", c, err)
	}
}
