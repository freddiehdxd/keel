package mail

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
)

func TestSMTPSendsAndTheMessageRoundTrips(t *testing.T) {
	srv := keeltest.NewSMTPServer(t)
	s, err := NewSMTP(Config{From: "Keel Site <no-reply@example.com>", Host: srv.Host(), Port: srv.Port()})
	if err != nil {
		t.Fatal(err)
	}
	m := Message{
		To:      "person@example.org",
		Subject: "Verify your email — ¡hola!",
		Text:    "Open this link:\nhttps://example.com/verify?token=abc=def\n\n.leading dot line\ncafé",
		HTML:    `<p>Open <a href="https://example.com/verify?token=abc=def">this link</a></p>`,
	}
	if err := s.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	got := srv.WaitFor("person@example.org", 5*time.Second)
	if got.From != "no-reply@example.com" {
		t.Errorf("envelope sender = %q", got.From)
	}
	if got.Subject != m.Subject {
		t.Errorf("Subject = %q", got.Subject)
	}
	// The test server hands bodies back with plain \n line endings.
	if got.Text != m.Text {
		t.Errorf("text = %q, want %q", got.Text, m.Text)
	}
	if got.HTML != m.HTML {
		t.Errorf("html = %q", got.HTML)
	}
}

func TestSMTPRefusesAnInvalidMessageBeforeConnecting(t *testing.T) {
	srv := keeltest.NewSMTPServer(t)
	s, _ := NewSMTP(Config{From: "no-reply@example.com", Host: srv.Host(), Port: srv.Port()})
	err := s.Send(context.Background(), Message{To: "a@b.co\r\nRCPT TO:<x@y.zz>", Subject: "s", Text: "t"})
	if err == nil {
		t.Fatal("an injected recipient was accepted")
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(srv.Messages()); n != 0 {
		t.Fatalf("%d message(s) reached the server", n)
	}
}

// A mail server somewhere else that offers no TLS must not be sent anything:
// the message, and a password, would cross the network in the clear. Only a
// relay on this machine may be used without TLS.
func TestSMTPRequiresTLSForRemoteServers(t *testing.T) {
	srv := keeltest.NewSMTPServer(t) // offers no STARTTLS
	s, err := NewSMTP(Config{From: "no-reply@example.com", Host: "mail.example.com", Port: 587, Username: "user", Password: config.Secret("hunter2")})
	if err != nil {
		t.Fatal(err)
	}
	// Pretend mail.example.com is the test server.
	s.dial = func(ctx context.Context, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(srv.Host(), strconv.Itoa(srv.Port())))
	}
	err = s.Send(context.Background(), Message{To: "a@b.co", Subject: "s", Text: "t"})
	if err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("err = %v, want a refusal that mentions TLS", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("the password is in the error: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(srv.Messages()); n != 0 {
		t.Fatalf("%d message(s) were sent without TLS", n)
	}
}

func TestSMTPUnreachableServerErrorHasNoAddress(t *testing.T) {
	s, _ := NewSMTP(Config{From: "no-reply@example.com", Host: "127.0.0.1", Port: 1})
	err := s.Send(context.Background(), Message{To: "person@example.org", Subject: "s", Text: "t"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "person@example.org") {
		t.Fatalf("the recipient is in the error: %v", err)
	}
}

func TestLoadConfigRules(t *testing.T) {
	load := func(m map[string]string) (Config, error) {
		l := config.NewLoaderFrom(func(k string) (string, bool) { v, ok := m[k]; return v, ok })
		return LoadConfig(l), l.Err()
	}
	cfg, err := load(map[string]string{"MAIL_FROM": "Site <no-reply@example.com>", "SMTP_HOST": "smtp.example.com"})
	if err != nil || cfg.Port != 587 || cfg.Username != "" {
		t.Fatalf("cfg = %+v, err = %v", cfg, err)
	}
	if _, err := load(map[string]string{"MAIL_FROM": "no-reply@example.com", "SMTP_HOST": "h", "SMTP_USERNAME": "u"}); err == nil {
		t.Error("a user name without a password was accepted")
	}
	if _, err := load(map[string]string{"MAIL_FROM": "not an address", "SMTP_HOST": "h"}); err == nil {
		t.Error("a bad MAIL_FROM was accepted")
	}
	if _, err := load(map[string]string{}); err == nil || !strings.Contains(err.Error(), "MAIL_FROM") || !strings.Contains(err.Error(), "SMTP_HOST") {
		t.Errorf("missing settings: %v", err)
	}
}
