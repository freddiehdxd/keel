package mail

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	netmail "net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var fixedTime = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

func TestValidateRefusesHeaderInjection(t *testing.T) {
	good := Message{To: "person@example.com", Subject: "Hello", Text: "Body"}
	if err := Validate("Site <no-reply@example.com>", good); err != nil {
		t.Fatalf("a normal message was refused: %v", err)
	}
	bad := map[string]Message{
		"line break in To":      {To: "a@b.co\r\nBcc: x@y.zz", Subject: "s", Text: "t"},
		"newline in To":         {To: "a@b.co\nBcc: x@y.zz", Subject: "s", Text: "t"},
		"line break in Subject": {To: "a@b.co", Subject: "Hi\r\nBcc: x@y.zz", Text: "t"},
		"two recipients":        {To: "a@b.co, x@y.zz", Subject: "s", Text: "t"},
		"not an address":        {To: "not-an-address", Subject: "s", Text: "t"},
		"empty To":              {To: "", Subject: "s", Text: "t"},
		"empty Subject":         {To: "a@b.co", Subject: "", Text: "t"},
		"empty body":            {To: "a@b.co", Subject: "s", Text: ""},
		"NUL in Subject":        {To: "a@b.co", Subject: "s\x00", Text: "t"},
	}
	for name, m := range bad {
		if err := Validate("no-reply@example.com", m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := Validate("no-reply@example.com\r\nBcc: x@y.zz", good); err == nil {
		t.Error("line break in From: accepted")
	}
	if err := Validate("", good); err == nil {
		t.Error("empty From: accepted")
	}
}

func TestValidateErrorsDoNotRepeatTheAddress(t *testing.T) {
	err := Validate("no-reply@example.com", Message{To: "sekrit-person@example.com\r\nBcc: x@y.zz", Subject: "s", Text: "t"})
	if err == nil || strings.Contains(err.Error(), "sekrit-person") {
		t.Fatalf("err = %v", err)
	}
}

// parts parses a built message and returns its headers and decoded bodies by
// content type.
func parts(t *testing.T, raw []byte) (netmail.Header, map[string]string) {
	t.Helper()
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("built message does not parse: %v\n%s", err, raw)
	}
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	if !strings.HasPrefix(mediaType, "multipart/") {
		t.Fatalf("Content-Type = %s, want multipart", mediaType)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(p) // quoted-printable is decoded for us
		if err != nil {
			t.Fatal(err)
		}
		ct, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		out[ct] = string(body)
	}
	return msg.Header, out
}

func TestBuildProducesBothPartsAndRoundTrips(t *testing.T) {
	m := Message{
		To:      "person@example.com",
		Subject: "Confirma tu correo — ¡hola!",
		Text:    "Open this link:\r\nhttps://example.com/verify?token=abc=def\n\nLine with trailing space \nNon-ASCII: café, 日本語.\n" + strings.Repeat("long ", 40),
		HTML:    "<p>Open <a href=\"https://example.com/verify?token=abc=def\">this link</a>. café</p>",
	}
	raw, err := Build("Keel Site <no-reply@example.com>", m, fixedTime)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("\n")) && !bytes.Contains(raw, []byte("\r\n")) {
		t.Fatal("message does not use CRLF line endings")
	}
	for _, line := range bytes.Split(raw, []byte("\r\n")) {
		if len(line) > 998 {
			t.Fatalf("a line is %d bytes; SMTP allows at most 998", len(line))
		}
		for _, c := range line {
			if c > 127 {
				t.Fatalf("raw 8-bit byte in the message: %q", line)
			}
		}
	}
	header, bodies := parts(t, raw)
	dec := new(mime.WordDecoder)
	if subject, _ := dec.DecodeHeader(header.Get("Subject")); subject != m.Subject {
		t.Errorf("Subject = %q", subject)
	}
	if from, err := netmail.ParseAddress(header.Get("From")); err != nil || from.Address != "no-reply@example.com" || from.Name != "Keel Site" {
		t.Errorf("From = %q (%v)", header.Get("From"), err)
	}
	if header.Get("To") != "person@example.com" {
		t.Errorf("To = %q", header.Get("To"))
	}
	if when, err := header.Date(); err != nil || !when.Equal(fixedTime) {
		t.Errorf("Date = %v (%v)", when, err)
	}
	if id := header.Get("Message-Id"); !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@example.com>") {
		t.Errorf("Message-ID = %q", id)
	}
	if header.Get("Mime-Version") != "1.0" {
		t.Errorf("MIME-Version = %q", header.Get("Mime-Version"))
	}
	wantText := strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\n", "\r\n")
	if bodies["text/plain"] != wantText {
		t.Errorf("text part did not round-trip:\n got %q\nwant %q", bodies["text/plain"], wantText)
	}
	if bodies["text/html"] != m.HTML {
		t.Errorf("html part did not round-trip: %q", bodies["text/html"])
	}
}

func TestBuildTextOnly(t *testing.T) {
	raw, err := Build("no-reply@example.com", Message{To: "a@b.co", Subject: "s", Text: "just text"}, fixedTime)
	if err != nil {
		t.Fatal(err)
	}
	_, bodies := parts(t, raw)
	if bodies["text/plain"] != "just text" || len(bodies) != 1 {
		t.Fatalf("bodies = %v", bodies)
	}
}

func TestBuildMessageIDsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		raw, err := Build("no-reply@example.com", Message{To: "a@b.co", Subject: "s", Text: "t"}, fixedTime)
		if err != nil {
			t.Fatal(err)
		}
		msg, _ := netmail.ReadMessage(bytes.NewReader(raw))
		id := msg.Header.Get("Message-Id")
		if seen[id] {
			t.Fatal("Message-ID repeated")
		}
		seen[id] = true
	}
}

func TestCaptureStoresListsAndGets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mail")
	c, err := NewCapture(dir, "Site <no-reply@example.com>")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, subject := range []string{"first", "second", "third"} {
		if err := c.Send(ctx, Message{To: "a@b.co", Subject: subject, Text: "text of " + subject, HTML: "<p>" + subject + "</p>"}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	list, err := c.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].Subject != "third" || list[2].Subject != "first" {
		t.Fatalf("list = %+v", list)
	}
	got, err := c.Get(list[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != "second" || got.Text != "text of second" || got.HTML != "<p>second</p>" || got.To != "a@b.co" || got.From != "Site <no-reply@example.com>" {
		t.Fatalf("got = %+v", got)
	}

	// A second Capture on the same folder sees the same messages, because a
	// live-reload restart must not lose the email a developer is about to
	// click.
	again, err := NewCapture(dir, "Site <no-reply@example.com>")
	if err != nil {
		t.Fatal(err)
	}
	if list2, _ := again.List(); len(list2) != 3 {
		t.Fatalf("after reopening: %d messages", len(list2))
	}
}

func TestCaptureValidatesLikeARealSender(t *testing.T) {
	c, err := NewCapture(t.TempDir(), "no-reply@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Send(context.Background(), Message{To: "a@b.co\r\nBcc: x@y.zz", Subject: "s", Text: "t"}); err == nil {
		t.Fatal("capture accepted a message a real sender would refuse")
	}
}

func TestCaptureIDsCannotEscapeTheFolder(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "mail")
	c, err := NewCapture(dir, "no-reply@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.json"), []byte(`{"subject":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../secret", `..\secret`, "/etc/passwd", "secret.json", "", "a/b", "..", "1-zz"} {
		if _, err := c.Get(id); err == nil {
			t.Errorf("Get(%q) succeeded", id)
		}
	}
}

func TestCaptureKeepsOnlyTheNewest(t *testing.T) {
	c, err := NewCapture(t.TempDir(), "no-reply@example.com")
	if err != nil {
		t.Fatal(err)
	}
	c.keep = 3
	for i := 0; i < 6; i++ {
		if err := c.Send(context.Background(), Message{To: "a@b.co", Subject: string(rune('a' + i)), Text: "t"}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	list, _ := c.List()
	if len(list) != 3 || list[0].Subject != "f" || list[2].Subject != "d" {
		t.Fatalf("list = %+v", list)
	}
}

// flaky fails the first n sends.
type flaky struct {
	mu    sync.Mutex
	fails int
	calls int
	sent  []Message
}

func (f *flaky) Send(_ context.Context, m Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls <= f.fails {
		return errors.New("550 mailbox person@example.com unavailable")
	}
	f.sent = append(f.sent, m)
	return nil
}

func (f *flaky) snapshot() (calls int, sent []Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]Message(nil), f.sent...)
}

func quickQueue(s Sender, log *slog.Logger) *Queue {
	q := newQueue(s, log, []time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond}, 8)
	return q
}

func TestQueueDeliversAfterTheCallReturns(t *testing.T) {
	f := &flaky{}
	q := quickQueue(f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := q.Send(context.Background(), Message{To: "a@b.co", Subject: "s", Text: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, sent := f.snapshot(); len(sent) != 1 {
		t.Fatalf("sent = %v", sent)
	}
}

func TestQueueRetriesThenDelivers(t *testing.T) {
	f := &flaky{fails: 2}
	q := quickQueue(f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	q.Send(context.Background(), Message{To: "a@b.co", Subject: "s", Text: "t"})
	q.Close(context.Background())
	calls, sent := f.snapshot()
	if calls != 3 || len(sent) != 1 {
		t.Fatalf("calls = %d, sent = %d", calls, len(sent))
	}
}

func TestQueueGivesUpAndLogsWithoutPersonalData(t *testing.T) {
	var buf bytes.Buffer
	f := &flaky{fails: 100}
	q := quickQueue(f, slog.New(slog.NewTextHandler(&buf, nil)))
	q.Send(context.Background(), Message{To: "person@example.com", Subject: "Sekrit subject", Text: "sekrit body with token=abc123"})
	q.Close(context.Background())
	calls, sent := f.snapshot()
	if calls != 4 || len(sent) != 0 {
		t.Fatalf("calls = %d (want 4 attempts), sent = %d", calls, len(sent))
	}
	logged := buf.String()
	if !strings.Contains(logged, "gave up") {
		t.Fatalf("the failure was not logged: %q", logged)
	}
	for _, leak := range []string{"person@example.com", "Sekrit", "abc123", "mailbox"} {
		if strings.Contains(logged, leak) {
			t.Errorf("log contains %q: %s", leak, logged)
		}
	}
}

func TestQueueRefusesInvalidAndFull(t *testing.T) {
	block := make(chan struct{})
	slow := senderFunc(func(context.Context, Message) error { <-block; return nil })
	q := newQueue(slow, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, 2)
	defer func() { close(block); q.Close(context.Background()) }()

	ctx := context.Background()
	full := false
	for i := 0; i < 10; i++ {
		if err := q.Send(ctx, Message{To: "a@b.co", Subject: "s", Text: "t"}); errors.Is(err, ErrQueueFull) {
			full = true
			break
		}
	}
	if !full {
		t.Fatal("a full queue kept accepting messages")
	}
}

func TestQueueSendAfterCloseFails(t *testing.T) {
	q := quickQueue(&flaky{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	q.Close(context.Background())
	if err := q.Send(context.Background(), Message{To: "a@b.co", Subject: "s", Text: "t"}); err == nil {
		t.Fatal("Send succeeded after Close")
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatalf("a second Close failed: %v", err)
	}
}

func TestQueueCloseStopsWaitingWhenTheContextEnds(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	slow := senderFunc(func(context.Context, Message) error { <-block; return nil })
	q := newQueue(slow, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, 8)
	q.Send(context.Background(), Message{To: "a@b.co", Subject: "s", Text: "t"})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := q.Close(ctx); err == nil {
		t.Fatal("Close reported success while a send was still stuck")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("Close did not honour its context")
	}
}

type senderFunc func(context.Context, Message) error

func (f senderFunc) Send(ctx context.Context, m Message) error { return f(ctx, m) }
