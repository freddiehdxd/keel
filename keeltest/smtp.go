package keeltest

import (
	"bufio"
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net"
	netmail "net/mail"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

// SMTPMessage is a message received by an SMTPServer.
type SMTPMessage struct {
	// From and To are the envelope addresses from MAIL FROM and RCPT TO.
	From, To string
	// Subject, Text and HTML are decoded from the message. Line endings in
	// the bodies are plain \n.
	Subject, Text, HTML string
	// Raw is the message exactly as it was received.
	Raw []byte
}

// SMTPServer is a minimal mail server for tests. It listens on loopback
// without TLS, accepts every message and keeps them in memory, so a test can
// exercise the real SMTP sender and read what was sent.
type SMTPServer struct {
	t  testing.TB
	ln net.Listener

	mu       sync.Mutex
	messages []SMTPMessage
	arrived  chan struct{}
}

// NewSMTPServer starts a server that stops when the test ends.
func NewSMTPServer(t testing.TB) *SMTPServer {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &SMTPServer{t: t, ln: ln, arrived: make(chan struct{}, 64)}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s
}

// Host returns the address to connect to, always 127.0.0.1.
func (s *SMTPServer) Host() string { return "127.0.0.1" }

// Port returns the server's port.
func (s *SMTPServer) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// Messages returns everything received so far, oldest first.
func (s *SMTPServer) Messages() []SMTPMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SMTPMessage(nil), s.messages...)
}

// WaitFor returns the newest message addressed to to, waiting up to timeout
// for one to arrive. It fails the test if none does.
func (s *SMTPServer) WaitFor(to string, timeout time.Duration) SMTPMessage {
	s.t.Helper()
	deadline := time.After(timeout)
	for {
		msgs := s.Messages()
		for i := len(msgs) - 1; i >= 0; i-- {
			if strings.EqualFold(msgs[i].To, to) {
				return msgs[i]
			}
		}
		select {
		case <-s.arrived:
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			s.t.Fatalf("no email for %s arrived within %s (%d message(s) received)", to, timeout, len(msgs))
		}
	}
}

// serve speaks just enough SMTP for Go's client: EHLO, MAIL, RCPT, DATA,
// RSET, NOOP, QUIT.
func (s *SMTPServer) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	tp := textproto.NewConn(conn)
	reply := func(code int, msg string) { _ = tp.PrintfLine("%d %s", code, msg) }
	reply(220, "keeltest ESMTP")
	var from, to string
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		verb := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(verb, "EHLO"), strings.HasPrefix(verb, "HELO"):
			reply(250, "keeltest")
		case strings.HasPrefix(verb, "MAIL FROM:"):
			from = address(line[len("MAIL FROM:"):])
			reply(250, "ok")
		case strings.HasPrefix(verb, "RCPT TO:"):
			to = address(line[len("RCPT TO:"):])
			reply(250, "ok")
		case verb == "DATA":
			reply(354, "end with a dot on its own line")
			data, err := io.ReadAll(tp.DotReader())
			if err != nil {
				return
			}
			s.store(from, to, data)
			reply(250, "queued")
		case verb == "RSET":
			from, to = "", ""
			reply(250, "ok")
		case verb == "NOOP":
			reply(250, "ok")
		case verb == "QUIT":
			reply(221, "bye")
			return
		default:
			reply(502, "command not implemented")
		}
	}
}

// address extracts the address from "<a@b.c> PARAMS".
func address(arg string) string {
	arg = strings.TrimSpace(arg)
	if i := strings.IndexByte(arg, '>'); strings.HasPrefix(arg, "<") && i > 0 {
		return arg[1:i]
	}
	return strings.Fields(arg + " ")[0]
}

// store parses and records one message.
func (s *SMTPServer) store(from, to string, raw []byte) {
	msg := SMTPMessage{From: from, To: to, Raw: raw}
	if parsed, err := netmail.ReadMessage(bufio.NewReader(bytes.NewReader(raw))); err == nil {
		msg.Subject, _ = new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
		mediaType, params, _ := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
		if strings.HasPrefix(mediaType, "multipart/") {
			mr := multipart.NewReader(parsed.Body, params["boundary"])
			for {
				part, err := mr.NextPart()
				if err != nil {
					break
				}
				body, _ := io.ReadAll(part) // quoted-printable is decoded for us
				switch ct, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type")); ct {
				case "text/plain":
					msg.Text = string(body)
				case "text/html":
					msg.HTML = string(body)
				}
			}
		} else {
			body, _ := io.ReadAll(parsed.Body)
			msg.Text = string(body)
		}
	}
	s.mu.Lock()
	s.messages = append(s.messages, msg)
	s.mu.Unlock()
	select {
	case s.arrived <- struct{}{}:
	default:
	}
}
