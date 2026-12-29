package outbox

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/jobs"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/mail"
)

// recorder is a mail.Sender that keeps what it was given and can fail.
type recorder struct {
	mu   sync.Mutex
	sent []mail.Message
	fail error
}

func (r *recorder) Send(_ context.Context, m mail.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.sent = append(r.sent, m)
	return nil
}

type harness struct {
	pool  *pgxpool.Pool
	queue *jobs.Queue
	box   *Outbox
	rec   *recorder
	now   time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{pool: keeltest.NewDB(t, jobs.Migrations, Migrations), rec: &recorder{}, now: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	clock := func() time.Time { return h.now }
	h.queue = jobs.New(h.pool, log, jobs.Options{Now: clock})
	h.box = New(h.pool, h.queue, h.rec, log, Options{Now: clock})
	return h
}

var letter = mail.Message{To: "ada@example.com", Subject: "Reset your password", Text: "Open https://example.com/reset?token=SECRET-LINK", HTML: "<p>SECRET-LINK</p>"}

func TestAMessageIsDeliveredByAJobAndLogged(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := h.box.Send(ctx, letter); err != nil {
		t.Fatal(err)
	}
	if len(h.rec.sent) != 0 {
		t.Fatal("Send delivered the message itself instead of leaving it to a job")
	}
	entries, total, err := h.box.Log(ctx, "", "", 10, 0)
	if err != nil || total != 1 || entries[0].Status != "queued" || entries[0].To != letter.To || entries[0].Subject != letter.Subject {
		t.Fatalf("log before delivery: %+v, %d, %v", entries, total, err)
	}

	if n, err := h.queue.Drain(ctx); n != 1 || err != nil {
		t.Fatalf("Drain = %d, %v", n, err)
	}
	if len(h.rec.sent) != 1 || h.rec.sent[0] != letter {
		t.Fatalf("delivered: %+v", h.rec.sent)
	}
	entries, _, _ = h.box.Log(ctx, "sent", "", 10, 0)
	if len(entries) != 1 || entries[0].Attempts != 1 || entries[0].SentAt.IsZero() {
		t.Fatalf("log after delivery: %+v", entries)
	}
}

func TestTheTextOfAMessageIsWipedAndNeverLogged(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.box.Send(ctx, letter)

	// Not in the mail log at any time.
	var logged string
	h.pool.QueryRow(ctx, `select to_addr || subject || error from keel.mail_log`).Scan(&logged)
	if strings.Contains(logged, "SECRET-LINK") {
		t.Fatal("the mail log holds the message text")
	}
	h.queue.Drain(ctx)
	var payload string
	h.pool.QueryRow(ctx, `select payload::text from keel.jobs`).Scan(&payload)
	if payload != "{}" {
		t.Fatalf("the job kept the message after sending it: %s", payload)
	}
}

func TestAFailingServerIsTriedAgainThenGivenUp(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.rec.fail = &textproto.Error{Code: 451, Msg: "try later, ada@example.com"}
	h.box.Send(ctx, letter)

	h.queue.Drain(ctx)
	entries, _, _ := h.box.Log(ctx, "", "", 10, 0)
	if entries[0].Status != "queued" || entries[0].Attempts != 1 || entries[0].Error != "the mail server answered 451" {
		t.Fatalf("after one failure: %+v", entries[0])
	}
	// The reason kept anywhere never repeats the server's text, which can
	// hold the recipient's address.
	var jobError string
	h.pool.QueryRow(ctx, `select last_error from keel.jobs`).Scan(&jobError)
	if strings.Contains(jobError, "ada@") {
		t.Fatalf("the job's reason repeats the server's text: %q", jobError)
	}

	// The server recovers: the next try delivers.
	h.rec.fail = nil
	h.now = h.now.Add(time.Hour)
	h.queue.Drain(ctx)
	if entries, _, _ := h.box.Log(ctx, "sent", "", 10, 0); len(entries) != 1 || entries[0].Attempts != 2 {
		t.Fatalf("after recovery: %+v", entries)
	}

	// A server that never recovers: given up after five tries.
	h.rec.fail = errors.New("connection refused")
	h.box.Send(ctx, letter)
	for i := 0; i < 6; i++ {
		h.queue.Drain(ctx)
		h.now = h.now.Add(2 * time.Hour)
	}
	failed, _, _ := h.box.Log(ctx, "failed", "", 10, 0)
	if len(failed) != 1 || failed[0].Attempts != 5 {
		t.Fatalf("given-up message: %+v", failed)
	}
	var payload string
	h.pool.QueryRow(ctx, `select payload::text from keel.jobs where status = 'failed'`).Scan(&payload)
	if payload != "{}" {
		t.Fatalf("a given-up job kept the message: %s", payload)
	}
}

func TestSearchAndClean(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.box.Send(ctx, letter)
	h.box.Send(ctx, mail.Message{To: "grace@example.com", Subject: "100% done_now", Text: "x"})

	if entries, total, _ := h.box.Log(ctx, "", "grace", 10, 0); total != 1 || entries[0].To != "grace@example.com" {
		t.Fatalf("search by recipient: %+v", entries)
	}
	// % and _ in a search are plain characters, not wildcards.
	if _, total, _ := h.box.Log(ctx, "", "%", 10, 0); total != 1 {
		t.Fatalf("a search for %% matched %d rows; want the one subject that has it", total)
	}
	if _, total, _ := h.box.Log(ctx, "", "done_now", 10, 0); total != 1 {
		t.Fatalf("search with an underscore matched %d rows", total)
	}

	h.now = h.now.Add(31 * 24 * time.Hour)
	if n, err := h.box.Clean(ctx); n != 2 || err != nil {
		t.Fatalf("Clean = %d, %v", n, err)
	}
}

func TestSendRefusesAnEmptyMessage(t *testing.T) {
	h := newHarness(t)
	if err := h.box.Send(context.Background(), mail.Message{To: "ada@example.com"}); err == nil {
		t.Fatal("an empty message was accepted")
	}
}

func TestTheLogIsPutRightWhenAJobEndsWithoutDelivering(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.box.Send(ctx, letter)
	h.box.Send(ctx, mail.Message{To: "grace@example.com", Subject: "Second", Text: "x"})
	// An operator removes the first message's job before it is sent.
	var jobID int64
	if err := h.pool.QueryRow(ctx, `select job_id from keel.mail_log where to_addr = $1`, letter.To).Scan(&jobID); err != nil || jobID == 0 {
		t.Fatalf("the log does not know its job: %d, %v", jobID, err)
	}
	if err := h.queue.Discard(ctx, jobID); err != nil {
		t.Fatal(err)
	}
	// A moment later nothing is touched: the other message is simply waiting.
	h.box.Clean(ctx)
	if entries, _, _ := h.box.Log(ctx, "queued", "", 10, 0); len(entries) != 2 {
		t.Fatalf("%d rows still waiting right away; want both", len(entries))
	}
	// An hour on, the row whose job is gone says so; the one whose job is
	// still waiting is left alone.
	h.now = h.now.Add(2 * time.Hour)
	h.box.Clean(ctx)
	failed, _, _ := h.box.Log(ctx, "failed", "", 10, 0)
	if len(failed) != 1 || failed[0].To != letter.To || failed[0].Error == "" {
		t.Fatalf("after the clean-up: %+v", failed)
	}
	if waiting, _, _ := h.box.Log(ctx, "queued", "", 10, 0); len(waiting) != 1 || waiting[0].To != "grace@example.com" {
		t.Fatalf("still waiting: %+v", waiting)
	}
}
