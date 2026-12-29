// Package outbox sends mail through the job queue, so that mail waiting to
// go out survives a restart.
//
// An Outbox is a mail.Sender. Send writes a job and returns; a worker of
// the "mail" queue delivers the message, trying again with growing pauses
// when the mail server has a problem. Every message is also recorded in
// keel.mail_log (recipient, subject and how it went), which is what the
// admin's email log shows.
//
// While a message waits, its text is in the jobs table, and with it any
// single-use link the message carries. The text is wiped as soon as the
// message is sent or given up, and it is never written to the mail log.
//
// Delivery is at least once: if the server stops between handing a message
// to the mail server and writing that down, the message is sent again.
package outbox

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/jobs"
	"github.com/freddiehdxd/keel/mail"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the migration source for the mail log. List it with the
// site's other sources, after jobs.Migrations.
var Migrations = db.Source{Name: "keel/outbox", FS: mustSub(migrationFiles, "migrations")}

// mustSub returns a subtree of an embedded file system.
func mustSub(f embed.FS, dir string) fs.FS {
	sub, err := fs.Sub(f, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

const (
	// JobKind is the kind of job that delivers one message.
	JobKind = "keel.mail"
	// JobQueue is the queue those jobs run on. Give it workers of its own
	// in jobs.Pools so that slow work elsewhere cannot hold up mail.
	JobQueue = "mail"
)

// Options are the settings of an Outbox. The zero value is the default.
type Options struct {
	// Keep is how long the mail log keeps a row. Default 30 days.
	Keep time.Duration
	// Now replaces the clock in tests.
	Now func() time.Time
}

// Outbox sends mail through the job queue. Create one with New.
type Outbox struct {
	pool   *pgxpool.Pool
	queue  *jobs.Queue
	sender mail.Sender
	log    *slog.Logger
	o      Options
}

// message is the job's payload.
type message struct {
	LogID   int64  `json:"log_id"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
	HTML    string `json:"html,omitempty"`
}

// New returns an Outbox that delivers through sender, and registers its job
// on queue. Call it once, before queue.Run. pool must have had Migrations
// and jobs.Migrations applied.
func New(pool *pgxpool.Pool, queue *jobs.Queue, sender mail.Sender, log *slog.Logger, o Options) *Outbox {
	if o.Keep <= 0 {
		o.Keep = 30 * 24 * time.Hour
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	b := &Outbox{pool: pool, queue: queue, sender: sender, log: log, o: o}
	queue.Register(JobKind, b.deliver, jobs.Kind{
		Queue:       JobQueue,
		Timeout:     time.Minute,
		MaxAttempts: 5,
		// The message text is private and may hold a single-use link.
		Forget: true,
	})
	return b
}

// Send records the message and writes the job that delivers it, in one
// transaction, and returns without waiting for delivery. It implements
// mail.Sender.
func (b *Outbox) Send(ctx context.Context, m mail.Message) error {
	if m.To == "" || m.Subject == "" || m.Text == "" {
		return errors.New("outbox: a message needs a recipient, a subject and a text")
	}
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var id int64
	if err := tx.QueryRow(ctx,
		`insert into keel.mail_log (to_addr, subject, created_at) values ($1, $2, $3) returning id`,
		m.To, m.Subject, b.o.Now()).Scan(&id); err != nil {
		return err
	}
	jobID, err := b.queue.Enqueue(ctx, JobKind, message{LogID: id, To: m.To, Subject: m.Subject, Text: m.Text, HTML: m.HTML}, jobs.In(tx))
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update keel.mail_log set job_id = $2 where id = $1`, id, jobID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// The job can be seen now; do not make the message wait for a poll.
	b.queue.Wake(JobKind)
	return nil
}

// deliver is the job: hand one message to the mail server and write down
// how it went. The recipient, subject and text are never logged.
func (b *Outbox) deliver(ctx context.Context, j *jobs.Job) error {
	var m message
	if err := j.Decode(&m); err != nil {
		return err
	}
	err := b.sender.Send(ctx, mail.Message{To: m.To, Subject: m.Subject, Text: m.Text, HTML: m.HTML})
	// Writing the outcome down must not be cut short by the job's own
	// time limit.
	rec, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err == nil {
		if _, dbErr := b.pool.Exec(rec,
			`update keel.mail_log set status = 'sent', attempts = $2, error = '', sent_at = $3 where id = $1`,
			m.LogID, j.Attempts, b.o.Now()); dbErr != nil {
			b.log.Error("outbox: a sent message could not be marked as sent", "error", dbErr.Error())
		}
		return nil
	}
	reason := mail.Reason(err)
	status := "queued"
	if j.Attempts >= j.MaxAttempts {
		status = "failed"
	}
	if _, dbErr := b.pool.Exec(rec,
		`update keel.mail_log set status = $2, attempts = $3, error = $4 where id = $1`,
		m.LogID, status, j.Attempts, reason); dbErr != nil {
		b.log.Error("outbox: a failed delivery could not be written down", "error", dbErr.Error())
	}
	// Only the safe reason goes back to the queue, which stores and logs it.
	return errors.New(reason)
}

// Entry is one row of the mail log.
type Entry struct {
	// ID is the row's number.
	ID int64
	// To is the recipient.
	To string
	// Subject is the subject line.
	Subject string
	// Status is "queued", "sent" or "failed".
	Status string
	// Attempts is how many times delivery was tried.
	Attempts int
	// Error is a short reason for the last failure, or "".
	Error string
	// CreatedAt is when the message was written.
	CreatedAt time.Time
	// SentAt is when the mail server took it; zero if it has not.
	SentAt time.Time
}

// Log returns rows of the mail log, newest first, and how many there are.
// status narrows it to one status; "" means all. search, when set, keeps
// rows whose recipient or subject contains it.
func (b *Outbox) Log(ctx context.Context, status, search string, limit, offset int) ([]Entry, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset = max(offset, 0)
	const where = ` where ($1 = '' or status = $1) and ($2 = '' or to_addr ilike '%' || $2 || '%' or subject ilike '%' || $2 || '%')`
	search = likeEscape(search)
	var total int
	if err := b.pool.QueryRow(ctx, `select count(*) from keel.mail_log`+where, status, search).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := b.pool.Query(ctx,
		`select id, to_addr, subject, status, attempts, error, created_at, sent_at from keel.mail_log`+where+
			` order by id desc limit $3 offset $4`, status, search, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entry, error) {
		var e Entry
		var sent *time.Time
		err := row.Scan(&e.ID, &e.To, &e.Subject, &e.Status, &e.Attempts, &e.Error, &e.CreatedAt, &sent)
		if sent != nil {
			e.SentAt = *sent
		}
		return e, err
	})
	return entries, total, err
}

// likeEscape makes text match literally inside a LIKE pattern.
func likeEscape(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' || s[i] == '%' || s[i] == '_' {
			out = append(out, '\\')
		}
		out = append(out, s[i])
	}
	return string(out)
}

// Clean removes mail log rows older than Options.Keep and returns how many
// it removed. It also puts the log right for messages whose job ended
// without the delivery code having the last word (taken over after a crash
// and given up, or removed by an operator): after an hour such a row is
// marked failed instead of saying "waiting" for ever. Schedule it hourly or
// daily.
func (b *Outbox) Clean(ctx context.Context) (int, error) {
	now := b.o.Now()
	if _, err := b.pool.Exec(ctx, `
		update keel.mail_log m set status = 'failed', error = 'the job that would have sent it ended without sending'
		where m.status = 'queued' and m.created_at < $1
			and not exists (select 1 from keel.jobs j where j.id = m.job_id and j.status in ('queued', 'running'))`,
		now.Add(-time.Hour)); err != nil {
		return 0, err
	}
	tag, err := b.pool.Exec(ctx, `delete from keel.mail_log where created_at < $1`, now.Add(-b.o.Keep))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
