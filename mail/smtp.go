package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	netmail "net/mail"
	"net/smtp"
	"strconv"
	"time"
)

// SMTP sends mail through an SMTP server using the standard library.
type SMTP struct {
	cfg    Config
	sender *netmail.Address
	// now and dial are replaceable in tests.
	now  func() time.Time
	dial func(ctx context.Context, addr string) (net.Conn, error)
}

// NewSMTP returns a Sender for the server in cfg.
func NewSMTP(cfg Config) (*SMTP, error) {
	if err := checkFrom(cfg.From); err != nil {
		return nil, err
	}
	if cfg.Host == "" {
		return nil, errors.New("the SMTP host is not set")
	}
	sender, _ := netmail.ParseAddress(cfg.From)
	return &SMTP{cfg: cfg, sender: sender, now: time.Now}, nil
}

// smtpTimeout bounds one delivery attempt.
const smtpTimeout = 30 * time.Second

// loopbackHost reports whether host is this machine, the one case where an
// unencrypted connection is acceptable (a local mail relay).
func loopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Send delivers m. The connection is encrypted: TLS from the start on port
// 465, STARTTLS on any other port. If the server offers no TLS the message
// is not sent, unless the server is on this machine.
func (s *SMTP) Send(ctx context.Context, m Message) error {
	raw, err := Build(s.cfg.From, m, s.now())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()

	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	tlsConfig := &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	switch {
	case s.dial != nil:
		conn, err = s.dial(ctx, addr)
	case s.cfg.Port == 465:
		conn, err = (&tls.Dialer{Config: tlsConfig}).DialContext(ctx, "tcp", addr)
	default:
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connect to the mail server: %w", errors.New(classify(err)))
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	client, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		return fmt.Errorf("mail server greeting: %w", errors.New(classify(err)))
	}
	defer client.Close()

	encrypted := s.cfg.Port == 465
	if !encrypted {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsConfig); err != nil {
				return fmt.Errorf("start TLS with the mail server: %w", errors.New(classify(err)))
			}
			encrypted = true
		}
	}
	if !encrypted && !loopbackHost(s.cfg.Host) {
		return errors.New("the mail server does not offer TLS, so the message was not sent")
	}
	if s.cfg.Username != "" {
		// PlainAuth itself refuses to send a password over an unencrypted
		// connection to anything but localhost.
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password.Reveal(), s.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("log in to the mail server: %w", errors.New(classify(err)))
		}
	}
	if err := client.Mail(s.sender.Address); err != nil {
		return fmt.Errorf("mail server refused the sender: %w", errors.New(classify(err)))
	}
	if err := client.Rcpt(m.To); err != nil {
		return fmt.Errorf("mail server refused the recipient: %w", errors.New(classify(err)))
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("mail server refused the message: %w", errors.New(classify(err)))
	}
	if _, err := w.Write(raw); err != nil {
		return fmt.Errorf("send the message: %w", errors.New(classify(err)))
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail server refused the message: %w", errors.New(classify(err)))
	}
	return client.Quit()
}
