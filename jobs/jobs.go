// Package jobs is a background job queue kept in Postgres.
//
// A site writes a job, often in the same transaction as the change that
// needs it, and a worker runs it later: sending an email, processing a
// video, a nightly cleanup. Jobs survive restarts. A failing job is tried
// again with growing pauses and, after its last attempt, kept for a person
// to look at.
//
//	q := jobs.New(pool, log, jobs.Options{})
//	q.Register("video.process", processVideo, jobs.Kind{Queue: "media", Timeout: time.Hour})
//	q.Schedule("cleanup", jobs.Every(10*time.Minute), "storage.sweep", nil)
//	go q.Run(ctx, jobs.Pools{"default": 4, "media": 1})
//
//	id, err := q.Enqueue(ctx, "video.process", payload, jobs.In(tx))
//
// A job is run at least once. It can run twice: when a worker dies after
// doing the work and before recording it, or when a server is stopped in the
// middle. Write handlers so that running one again does no harm.
package jobs

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	mrand "math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/db"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the migration source for the tables this package owns. List
// it with the site's other sources.
var Migrations = db.Source{Name: "keel/jobs", FS: mustSub(migrationFiles, "migrations")}

// mustSub returns a subtree of an embedded file system.
func mustSub(f embed.FS, dir string) fs.FS {
	sub, err := fs.Sub(f, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// Errors returned by the queue.
var (
	// ErrNotFound means there is no job with that id.
	ErrNotFound = errors.New("jobs: there is no such job")
	// ErrNotFailed means Retry was asked to run a job again that has not
	// been given up.
	ErrNotFailed = errors.New("jobs: only a job that was given up can be run again")
	// ErrForgotten means the job's details were wiped when it ended, so it
	// cannot be run again.
	ErrForgotten = errors.New("jobs: this job's details were wiped when it ended; it cannot be run again")
	// ErrRunning means the job is being run right now and cannot be removed.
	ErrRunning = errors.New("jobs: the job is running")
	// ErrKeyTaken means Retry could not put a job back because another job
	// with the same Unique key is already waiting or running.
	ErrKeyTaken = errors.New("jobs: another job with the same key is already waiting or running")
)

// Status is where a job is in its life.
type Status string

// The four states of a job.
const (
	// Queued jobs are waiting for their time.
	Queued Status = "queued"
	// Running jobs are with a worker.
	Running Status = "running"
	// Done jobs finished without an error.
	Done Status = "done"
	// Failed jobs were given up after their last attempt.
	Failed Status = "failed"
)

// DefaultQueue is the queue of a kind that names none.
const DefaultQueue = "default"

// Options are the settings of a Queue. The zero value is the default.
type Options struct {
	// ShutdownWait is how long running jobs get to finish when Run is told
	// to stop. After it, their contexts end and they go back to the queue.
	// Default 20 seconds.
	ShutdownWait time.Duration
	// KeepDone is how long finished jobs are kept for the record. Default 7
	// days.
	KeepDone time.Duration
	// KeepFailed is how long given-up jobs are kept for review. Default 30
	// days.
	KeepFailed time.Duration
	// Poll is how often an idle worker looks for work. Default one second.
	Poll time.Duration
	// OnGiveUp is called when a job is given up, with the reason. Use it to
	// alert someone. It must not block for long.
	OnGiveUp func(j Job, reason error)
	// Now replaces the clock in tests.
	Now func() time.Time
}

// withDefaults fills in unset fields.
func (o Options) withDefaults() Options {
	if o.ShutdownWait <= 0 {
		o.ShutdownWait = 20 * time.Second
	}
	if o.KeepDone <= 0 {
		o.KeepDone = 7 * 24 * time.Hour
	}
	if o.KeepFailed <= 0 {
		o.KeepFailed = 30 * 24 * time.Hour
	}
	if o.Poll <= 0 {
		o.Poll = time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// Kind is the settings of one kind of job.
type Kind struct {
	// Queue is the pool of workers that runs the kind. Default "default".
	// Give slow work its own queue so it cannot hold up quick work.
	Queue string
	// Timeout is how long one attempt may take; the handler's context ends
	// then. Default 5 minutes.
	Timeout time.Duration
	// MaxAttempts is how many times the job is tried before it is given up.
	// Default 5.
	MaxAttempts int
	// Backoff returns the pause before the next attempt, given how many
	// attempts have been made. Default: 15 seconds, then four times longer
	// each time, up to an hour, plus a little randomness.
	Backoff func(attempt int) time.Duration
	// Forget wipes the job's payload when it ends, whether it worked or was
	// given up. Set it for payloads that hold something private, such as
	// the text of an email. A forgotten job cannot be run again by hand.
	Forget bool
}

// Handler does the work of one job. Returning an error means "try again
// later"; wrap the error with Permanent when trying again cannot help.
type Handler func(ctx context.Context, j *Job) error

// Job is one piece of work.
type Job struct {
	// ID is the job's number.
	ID int64
	// Kind is the name the handler was registered under.
	Kind string
	// Queue is the pool of workers that runs it.
	Queue string
	// Payload is what the handler needs, as JSON. Read it with Decode.
	Payload json.RawMessage
	// Status is where the job is in its life.
	Status Status
	// RunAt is the earliest time the job may run.
	RunAt time.Time
	// Attempts is how many times it has been started.
	Attempts int
	// MaxAttempts is how many times it is started before it is given up.
	MaxAttempts int
	// Forget reports that the payload is private and wiped at the end. Do
	// not show such a payload to anyone.
	Forget bool
	// UniqueKey is the key given with Unique, or "".
	UniqueKey string
	// LastError is why the last attempt failed, or "".
	LastError string
	// CreatedAt is when the job was written.
	CreatedAt time.Time
	// FinishedAt is when it finished or was given up; zero before that.
	FinishedAt time.Time

	// timeout is the time limit stored with the job when it was written.
	timeout time.Duration
}

// Decode reads the job's payload into v, like json.Unmarshal.
func (j *Job) Decode(v any) error {
	if err := json.Unmarshal(j.Payload, v); err != nil {
		return Permanent(fmt.Errorf("the job's payload cannot be read: %w", err))
	}
	return nil
}

// permanentError marks an error that trying again cannot fix.
type permanentError struct{ err error }

func (p *permanentError) Error() string { return p.err.Error() }
func (p *permanentError) Unwrap() error { return p.err }

// Permanent wraps err so that the job is given up at once instead of being
// tried again. Use it when the work can never succeed, for example because
// the input is not what the job needs.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err: err}
}

// kind is a registered kind.
type kind struct {
	Kind
	handler Handler
}

// schedule is a registered repeating job.
type schedule struct {
	name    string
	when    Schedule
	kind    string
	payload any
}

// Queue writes jobs and runs them. Create one with New and share it.
type Queue struct {
	pool   *pgxpool.Pool
	log    *slog.Logger
	o      Options
	worker string // names this process in the table

	mu        sync.RWMutex
	kinds     map[string]kind
	schedules []schedule
	wake      map[string]chan struct{} // one per queue being worked
}

// New returns a Queue. pool must have had Migrations applied.
func New(pool *pgxpool.Pool, log *slog.Logger, o Options) *Queue {
	id := make([]byte, 6)
	if _, err := rand.Read(id); err != nil {
		panic("jobs: no random numbers: " + err.Error())
	}
	return &Queue{
		pool:   pool,
		log:    log,
		o:      o.withDefaults(),
		worker: hex.EncodeToString(id),
		kinds:  map[string]kind{},
		wake:   map[string]chan struct{}{},
	}
}

// now returns the current time.
func (q *Queue) now() time.Time { return q.o.Now() }

// Register names a kind of job and the handler that does it. Call it at
// startup, before Run and before any Enqueue of that kind. A nil handler
// means this process only writes jobs of the kind and another process runs
// them. Registering a kind twice, or with no name, panics.
func (q *Queue) Register(name string, h Handler, k Kind) {
	if name == "" {
		panic("jobs: a kind needs a name")
	}
	if k.Queue == "" {
		k.Queue = DefaultQueue
	}
	if k.Timeout <= 0 {
		k.Timeout = 5 * time.Minute
	}
	if k.MaxAttempts <= 0 {
		k.MaxAttempts = 5
	}
	if k.Backoff == nil {
		k.Backoff = defaultBackoff
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.kinds[name]; ok {
		panic("jobs: the kind " + name + " is registered twice")
	}
	q.kinds[name] = kind{Kind: k, handler: h}
}

// defaultBackoff is 15 seconds, then four times longer after each attempt,
// capped at an hour, plus up to a fifth more so that many jobs that failed
// together do not all come back together.
func defaultBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := time.Hour
	if attempt <= 6 {
		d = min(15*time.Second*time.Duration(math.Pow(4, float64(attempt-1))), time.Hour)
	}
	return d + time.Duration(mrand.Int64N(int64(d)/5+1))
}

// enqueueOptions collects what the options of one Enqueue call set.
type enqueueOptions struct {
	tx     pgx.Tx
	at     time.Time
	unique string
}

// EnqueueOption changes how one job is written.
type EnqueueOption func(*enqueueOptions)

// In writes the job inside tx, so the job exists only if tx commits. Use it
// to write a job together with the change that needs it.
func In(tx pgx.Tx) EnqueueOption {
	return func(o *enqueueOptions) { o.tx = tx }
}

// At makes the job wait until t.
func At(t time.Time) EnqueueOption {
	return func(o *enqueueOptions) { o.at = t }
}

// Unique allows only one waiting or running job with this key. When one
// exists already, Enqueue writes nothing and returns that job's id.
func Unique(key string) EnqueueOption {
	return func(o *enqueueOptions) { o.unique = key }
}

// querier is what pgx.Tx and the pool share.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Enqueue writes a job of a registered kind and returns its id. payload is
// stored as JSON; nil stores an empty object.
func (q *Queue) Enqueue(ctx context.Context, name string, payload any, opts ...EnqueueOption) (int64, error) {
	q.mu.RLock()
	k, ok := q.kinds[name]
	q.mu.RUnlock()
	if !ok {
		return 0, fmt.Errorf("jobs: the kind %q is not registered", name)
	}
	var o enqueueOptions
	for _, fn := range opts {
		fn(&o)
	}
	body := []byte("{}")
	if payload != nil {
		var err error
		if body, err = json.Marshal(payload); err != nil {
			return 0, fmt.Errorf("jobs: the payload of %q cannot be written as JSON: %w", name, err)
		}
	}
	runAt := q.now()
	if o.at.After(runAt) {
		runAt = o.at
	}
	var dbq querier = q.pool
	if o.tx != nil {
		dbq = o.tx
	}
	var unique *string
	if o.unique != "" {
		unique = &o.unique
	}
	timeout := int(math.Ceil(k.Timeout.Seconds()))

	// With a unique key, the insert does nothing when a waiting or running
	// job has the key; then that job's id is the answer. It can finish
	// between the two statements, so try a few times.
	for range 3 {
		var id int64
		err := dbq.QueryRow(ctx, `
			insert into keel.jobs (kind, queue, payload, run_at, max_attempts, timeout_seconds, forget, unique_key, created_at)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			on conflict (unique_key) where status in ('queued', 'running') do nothing
			returning id`,
			name, k.Queue, body, runAt, k.MaxAttempts, timeout, k.Forget, unique, q.now()).Scan(&id)
		if err == nil {
			// A job inside a transaction cannot be seen yet; see Wake.
			if o.tx == nil {
				q.signal(k.Queue)
			}
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, fmt.Errorf("jobs: write %q: %w", name, err)
		}
		err = dbq.QueryRow(ctx,
			`select id from keel.jobs where unique_key = $1 and status in ('queued', 'running')`, o.unique).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, fmt.Errorf("jobs: write %q: %w", name, err)
		}
	}
	return 0, fmt.Errorf("jobs: write %q: the job with key %q kept changing; try again", name, o.unique)
}

// Wake makes this process's workers look for jobs of a kind at once
// instead of at their next poll. Enqueue does it by itself, except for a job
// written with In: that job cannot be seen until the transaction commits,
// so call Wake after the commit when a second's wait matters.
func (q *Queue) Wake(kind string) {
	q.mu.RLock()
	k, ok := q.kinds[kind]
	q.mu.RUnlock()
	if ok {
		q.signal(k.Queue)
	}
}

// signal wakes the workers of a queue in this process.
func (q *Queue) signal(queue string) {
	q.mu.RLock()
	ch := q.wake[queue]
	q.mu.RUnlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// jobColumns is the column list every query that returns a Job uses.
const jobColumns = `id, kind, queue, payload, status, run_at, attempts, max_attempts, forget,
	coalesce(unique_key, ''), last_error, created_at, finished_at, timeout_seconds`

// jobColumnsJ is jobColumns for a statement that names the table "j".
const jobColumnsJ = `j.id, j.kind, j.queue, j.payload, j.status, j.run_at, j.attempts, j.max_attempts, j.forget,
	coalesce(j.unique_key, ''), j.last_error, j.created_at, j.finished_at, j.timeout_seconds`

// scanJob reads one row of jobColumns.
func scanJob(row pgx.Row) (*Job, error) {
	var j Job
	var finished *time.Time
	var payload []byte
	var timeout int
	if err := row.Scan(&j.ID, &j.Kind, &j.Queue, &payload, &j.Status, &j.RunAt, &j.Attempts, &j.MaxAttempts,
		&j.Forget, &j.UniqueKey, &j.LastError, &j.CreatedAt, &finished, &timeout); err != nil {
		return nil, err
	}
	j.Payload = payload
	j.timeout = time.Duration(timeout) * time.Second
	if finished != nil {
		j.FinishedAt = *finished
	}
	return &j, nil
}

// collectJobs reads every row of a query that selects jobColumns.
func collectJobs(rows pgx.Rows) ([]*Job, error) {
	defer rows.Close()
	var out []*Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Get returns one job, or ErrNotFound.
func (q *Queue) Get(ctx context.Context, id int64) (*Job, error) {
	j, err := scanJob(q.pool.QueryRow(ctx, `select `+jobColumns+` from keel.jobs where id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return j, err
}

// Filter narrows List.
type Filter struct {
	// Status keeps jobs in this state; "" keeps all.
	Status Status
	// Kind keeps jobs of this kind; "" keeps all.
	Kind string
	// Queue keeps jobs of this queue; "" keeps all.
	Queue string
	// Limit is the most jobs to return. Default 50, at most 200.
	Limit int
	// Offset skips that many jobs.
	Offset int
}

// List returns jobs, newest first, and how many match the filter in all.
func (q *Queue) List(ctx context.Context, f Filter) ([]Job, int, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	f.Limit = min(f.Limit, 200)
	f.Offset = max(f.Offset, 0)
	const where = ` where ($1 = '' or status = $1) and ($2 = '' or kind = $2) and ($3 = '' or queue = $3)`
	var total int
	if err := q.pool.QueryRow(ctx, `select count(*) from keel.jobs`+where, string(f.Status), f.Kind, f.Queue).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := q.pool.Query(ctx, `select `+jobColumns+` from keel.jobs`+where+` order by id desc limit $4 offset $5`,
		string(f.Status), f.Kind, f.Queue, f.Limit, f.Offset)
	if err != nil {
		return nil, 0, err
	}
	found, err := collectJobs(rows)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Job, len(found))
	for i, j := range found {
		out[i] = *j
	}
	return out, total, nil
}

// Retry puts a given-up job back in the queue with its attempts counted
// from zero. It returns ErrNotFound, ErrNotFailed for a job that was not
// given up, ErrForgotten for one whose payload was wiped, or ErrKeyTaken
// when another job with its Unique key is already waiting.
func (q *Queue) Retry(ctx context.Context, id int64) error {
	var queue string
	err := q.pool.QueryRow(ctx, `
		update keel.jobs set status = 'queued', attempts = 0, run_at = $2, finished_at = null, locked_by = null, deadline = null
		where id = $1 and status = 'failed' and not forget
		returning queue`, id, q.now()).Scan(&queue)
	if err == nil {
		q.signal(queue)
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrKeyTaken
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	j, err := q.Get(ctx, id)
	if err != nil {
		return err
	}
	if j.Status != Failed {
		return ErrNotFailed
	}
	return ErrForgotten
}

// Discard removes a job that is not running. It returns ErrNotFound, or
// ErrRunning for a job a worker has.
func (q *Queue) Discard(ctx context.Context, id int64) error {
	tag, err := q.pool.Exec(ctx, `delete from keel.jobs where id = $1 and status <> 'running'`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	if _, err := q.Get(ctx, id); err != nil {
		return err
	}
	return ErrRunning
}

// QueueStats is the state of one queue.
type QueueStats struct {
	// Queue is the queue's name.
	Queue string
	// Waiting is how many jobs are queued, due or not.
	Waiting int
	// Running is how many are with a worker.
	Running int
	// Done is how many finished jobs are still kept.
	Done int
	// Failed is how many given-up jobs are kept for review.
	Failed int
	// OldestWaiting is how long the oldest due job has been waiting. A
	// number that keeps growing means the workers cannot keep up or are not
	// running.
	OldestWaiting time.Duration
}

// Stats returns the state of every queue that has jobs, by name.
func (q *Queue) Stats(ctx context.Context) ([]QueueStats, error) {
	now := q.now()
	rows, err := q.pool.Query(ctx, `
		select queue,
			count(*) filter (where status = 'queued'),
			count(*) filter (where status = 'running'),
			count(*) filter (where status = 'done'),
			count(*) filter (where status = 'failed'),
			min(run_at) filter (where status = 'queued' and run_at <= $1)
		from keel.jobs group by queue order by queue`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QueueStats
	for rows.Next() {
		var s QueueStats
		var oldest *time.Time
		if err := rows.Scan(&s.Queue, &s.Waiting, &s.Running, &s.Done, &s.Failed, &oldest); err != nil {
			return nil, err
		}
		if oldest != nil {
			s.OldestWaiting = now.Sub(*oldest)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Clean removes finished jobs older than Options.KeepDone and given-up jobs
// older than Options.KeepFailed, and returns how many it removed. Run does
// this by itself every hour.
func (q *Queue) Clean(ctx context.Context) (int, error) {
	now := q.now()
	tag, err := q.pool.Exec(ctx, `
		delete from keel.jobs
		where (status = 'done' and finished_at < $1) or (status = 'failed' and finished_at < $2)`,
		now.Add(-q.o.KeepDone), now.Add(-q.o.KeepFailed))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// workedQueues returns the queues that have a kind with a handler, sorted.
func (q *Queue) workedQueues() []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	seen := map[string]bool{}
	for _, k := range q.kinds {
		if k.handler != nil {
			seen[k.Queue] = true
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// handledKinds returns the kinds of a queue this process can run.
func (q *Queue) handledKinds(queue string) []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	var out []string
	for name, k := range q.kinds {
		if k.handler != nil && k.Queue == queue {
			out = append(out, name)
		}
	}
	return out
}
