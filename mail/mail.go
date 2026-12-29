// Package mail sends email. It is a small interface with three
// implementations: SMTP for real delivery, Capture for development (nothing
// leaves the machine; messages are shown at /dev/mail), and Queue, which
// wraps either and sends after the HTTP response has gone out.
//
// A site that wants another provider implements Sender.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	netmail "net/mail"
	"net/textproto"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// Message is one email to one recipient.
type Message struct {
	// To is the recipient's address. Exactly one address.
	To string
	// Subject is the subject line.
	Subject string
	// Text is the plain-text body. Required.
	Text string
	// HTML is the HTML body. Optional; when set the message carries both.
	HTML string
}

// Sender delivers a message.
type Sender interface {
	// Send delivers m or returns an error. It may block for as long as
	// delivery takes; wrap it in a Queue to send in the background.
	Send(ctx context.Context, m Message) error
}

// Config holds the mail settings.
type Config struct {
	// From is the sender, either "addr@example.com" or
	// "Name <addr@example.com>".
	From string
	// Host and Port are the SMTP server. Port 465 uses TLS from the first
	// byte; any other port upgrades with STARTTLS.
	Host string
	Port int
	// Username and Password log in to the SMTP server. Leave both empty for
	// a server that needs no login, such as a local relay.
	Username string
	Password config.Secret
}

// LoadFrom reads MAIL_FROM (required). It is all a site needs in
// development, where mail is captured instead of sent.
func LoadFrom(l *config.Loader) string {
	from := l.String("MAIL_FROM")
	if from != "" {
		if err := checkFrom(from); err != nil {
			l.Problem("MAIL_FROM must be an email address, or a name followed by an address in angle brackets")
		}
	}
	return from
}

// LoadConfig reads MAIL_FROM and SMTP_HOST (required), SMTP_PORT (default
// 587), and SMTP_USERNAME with SMTP_PASSWORD (optional, but both or neither).
func LoadConfig(l *config.Loader) Config {
	cfg := Config{
		From:     LoadFrom(l),
		Host:     l.String("SMTP_HOST"),
		Port:     l.Int("SMTP_PORT", config.Default("587")),
		Username: l.String("SMTP_USERNAME", config.Optional()),
		Password: l.Secret("SMTP_PASSWORD", config.Optional()),
	}
	if (cfg.Username == "") != (cfg.Password == "") {
		l.Problem("SMTP_USERNAME and SMTP_PASSWORD must be set together or both left empty")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		l.Problem("SMTP_PORT must be between 1 and 65535")
	}
	return cfg
}

// hasControl reports whether s holds a line break or another control
// character. A line break inside a header value is how header injection
// works: it would let whoever supplied the value add headers of their own.
func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// checkFrom validates a sender.
func checkFrom(from string) error {
	if from == "" || hasControl(from) {
		return errors.New("the sender address is missing or contains a line break")
	}
	if _, err := netmail.ParseAddress(from); err != nil {
		return errors.New("the sender address is not valid")
	}
	return nil
}

// Validate checks that a message is safe and complete before it is sent:
// one valid recipient, a subject, a text body, and no line breaks or control
// characters in any header value. Errors never repeat the values.
func Validate(from string, m Message) error {
	if err := checkFrom(from); err != nil {
		return err
	}
	if m.To == "" || hasControl(m.To) {
		return errors.New("the recipient address is missing or contains a line break")
	}
	to, err := netmail.ParseAddress(m.To)
	if err != nil || to.Address != m.To {
		// A bare address only: no display name, no list.
		return errors.New("the recipient must be a single plain email address")
	}
	if m.Subject == "" || hasControl(m.Subject) {
		return errors.New("the subject is missing or contains a line break")
	}
	if len(m.Subject) > 255 {
		return errors.New("the subject is too long")
	}
	if strings.TrimSpace(m.Text) == "" {
		return errors.New("the text body is missing")
	}
	return nil
}

// Build renders a message as the bytes to hand to an SMTP server: headers,
// then a text part and, if there is one, an HTML part, both
// quoted-printable. Lines end in CRLF and the output is 7-bit clean.
func Build(from string, m Message, now time.Time) ([]byte, error) {
	if err := Validate(from, m); err != nil {
		return nil, err
	}
	sender, _ := netmail.ParseAddress(from)
	domain := "localhost"
	if at := strings.LastIndexByte(sender.Address, '@'); at >= 0 {
		domain = sender.Address[at+1:]
	}
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return nil, err
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	writePart := func(contentType, content string) error {
		h := textproto.MIMEHeader{}
		h.Set("Content-Type", contentType+"; charset=utf-8")
		h.Set("Content-Transfer-Encoding", "quoted-printable")
		part, err := mw.CreatePart(h)
		if err != nil {
			return err
		}
		qp := quotedprintable.NewWriter(part)
		// Normalise line endings to CRLF, which is what mail uses.
		content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\n", "\r\n")
		if _, err := qp.Write([]byte(content)); err != nil {
			return err
		}
		return qp.Close()
	}
	if err := writePart("text/plain", m.Text); err != nil {
		return nil, err
	}
	if m.HTML != "" {
		if err := writePart("text/html", m.HTML); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	var out bytes.Buffer
	header := func(name, value string) { fmt.Fprintf(&out, "%s: %s\r\n", name, value) }
	header("From", sender.String())
	header("To", m.To)
	header("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	header("Date", now.Format(time.RFC1123Z))
	header("Message-ID", "<"+hex.EncodeToString(idBytes[:])+"@"+domain+">")
	header("MIME-Version", "1.0")
	header("Content-Type", `multipart/alternative; boundary="`+mw.Boundary()+`"`)
	out.WriteString("\r\n")
	out.Write(body.Bytes())
	return out.Bytes(), nil
}
