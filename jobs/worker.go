package jobs

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Pools says how many jobs of each queue this process runs at once.
type Pools map[string]int

// How often Run does its side work.
const (
	scheduleEvery = 5 * time.Second
	rescueEvery   = 30 * time.Second
	cleanEvery    = time.Hour
	// deadlineGrace is added to a kind's timeout before another worker may
	// take the job, so a worker that is merely slow to notice its timeout
	// is not treated as dead.
	deadlineGrace = 60 * time.Second
	// maxErrorLen cuts the stored reason for a failure.
	maxErrorLen = 1000
)

// Reasons a handler's context ends.
var (
	errShutdown = errors.New("the server is stopping")
	errTimeout  = errors.New("the job ran out of time")
)

// Run works the queues in pools until ctx ends, and looks after schedules,
// jobs whose worker died and old finished jobs. It returns after the jobs
// that were running have finished or, once Options.ShutdownWait has passed,
// have been sent back to the queue.
//
// Start it in its own goroutine when the site starts, and cancel ctx when
// the site stops.
func (q *Queue) Run(ctx context.Context, pools Pools) {
	// Handlers get a context that outlives ctx, so a job that is nearly done
	// can finish during shutdown.
	handlers, stopHandlers := context.WithCancelCause(context.Background())
	defer stopHandlers(nil)

	for _, queue := range q.workedQueues() {
		if pools[queue] <= 0 {
			q.log.Warn("jobs: no workers for a queue that has handlers; its jobs will wait", "queue", queue)
		}
	}

	var wg sync.WaitGroup
	for queue, n := range pools {
		if n <= 0 {
			continue
		}
		wake := make(chan struct{}, 1)
		q.mu.Lock()
		q.wake[queue] = wake
		q.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			q.dispatch(ctx, handlers, queue, n, wake)
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		q.sideWork(ctx)
	}()

	<-ctx.Done()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(q.o.ShutdownWait):
		stopHandlers(errShutdown)
		<-done
	}
}

// sideWork runs the schedules, the rescue of dead jobs and the cleanup
// until ctx ends.
func (q *Queue) sideWork(ctx context.Context) {
	report := func(what string, err error) {
		if err != nil && ctx.Err() == nil {
			q.log.Error("jobs: "+what+" had a problem", "error", err.Error())
		}
	}
	var lastRescue, lastClean time.Time
	tick := time.NewTicker(scheduleEvery)
	defer tick.Stop()
	for {
		report("starting scheduled jobs", q.tick(ctx))
		if time.Since(lastRescue) >= rescueEvery {
			lastRescue = time.Now()
			_, err := q.rescue(ctx)
			report("taking over jobs whose worker stopped", err)
		}
		if time.Since(lastClean) >= cleanEvery {
			lastClean = time.Now()
			_, err := q.Clean(ctx)
			report("removing old jobs", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// dispatch keeps up to n jobs of one queue running until ctx ends, then
// waits for the ones still running.
func (q *Queue) dispatch(ctx, handlers context.Context, queue string, n int, wake <-chan struct{}) {
	slots := make(chan struct{}, n)
	freed := make(chan struct{}, 1)
	var running sync.WaitGroup
	defer running.Wait()

	poll := time.NewTicker(q.o.Poll)
	defer poll.Stop()
	for {
		if free := n - len(slots); free > 0 && ctx.Err() == nil {
			claimed, err := q.claim(ctx, queue, free)
			if err != nil && ctx.Err() == nil {
				q.log.Error("jobs: could not look for work", "queue", queue, "error", err.Error())
			}
			for _, j := range claimed {
				slots <- struct{}{}
				running.Add(1)
				go func() {
					defer running.Done()
					q.execute(handlers, j)
					<-slots
					select {
					case freed <- struct{}{}:
					default:
					}
				}()
			}
			if len(claimed) == free && free > 0 {
				// There may be more; look again as soon as a slot is free.
				select {
				case <-ctx.Done():
					return
				case <-freed:
				}
				continue
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		case <-wake:
		case <-freed:
		}
	}
}

// Drain runs every job that is due right now, one after another, in this
// goroutine, and returns how many it ran. It is meant for tests and for
// one-off commands: a site's test writes its jobs and calls Drain instead of
// waiting for workers.
func (q *Queue) Drain(ctx context.Context) (int, error) {
	ran := 0
	for {
		found := false
		for _, queue := range q.workedQueues() {
			// One at a time: a claimed job's time limit is already running.
			claimed, err := q.claim(ctx, queue, 1)
			if err != nil {
				return ran, err
			}
			for _, j := range claimed {
				found = true
				q.execute(ctx, j)
				ran++
			}
		}
		if !found {
			return ran, nil
		}
	}
}

// claim takes up to n due jobs of a queue for this process. FOR UPDATE SKIP
// LOCKED makes two workers asking at the same moment get different jobs,
// and neither waits for the other.
func (q *Queue) claim(ctx context.Context, queue string, n int) ([]*Job, error) {
	kinds := q.handledKinds(queue)
	if len(kinds) == 0 || n <= 0 {
		return nil, nil
	}
	now := q.now()
	// A claim that reached the database must be heard back from: jobs
	// claimed and then forgotten would sit until their deadline. So the
	// statement is not cut short by a shutdown that arrives mid-flight.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	rows, err := q.pool.Query(ctx, `
		with picked as (
			select id from keel.jobs
			where status = 'queued' and queue = $1 and run_at <= $2 and kind = any($3)
			order by run_at, id
			limit $4
			for update skip locked
		)
		update keel.jobs j
		set status = 'running', attempts = j.attempts + 1, locked_by = $5, started_at = $2,
			deadline = $2 + make_interval(secs => j.timeout_seconds + $6)
		from picked
		where j.id = picked.id
		returning `+jobColumnsJ,
		queue, now, kinds, n, q.worker, deadlineGrace.Seconds())
	if err != nil {
		return nil, err
	}
	return collectJobs(rows)
}

// execute runs one claimed job and records how it went.
func (q *Queue) execute(handlers context.Context, j *Job) {
	q.mu.RLock()
	k := q.kinds[j.Kind]
	q.mu.RUnlock()

	// The limit stored with the job is what the takeover of dead jobs goes
	// by, so the attempt never runs longer than that, even if the kind's
	// limit was raised since the job was written.
	limit := k.Timeout
	if j.timeout > 0 && j.timeout < limit {
		limit = j.timeout
	}
	ctx, cancel := context.WithTimeoutCause(handlers, limit, errTimeout)
	err := q.call(ctx, k.handler, j)
	timedOut := errors.Is(context.Cause(ctx), errTimeout)
	cancel()

	// Recording the result must not be cut short by the shutdown that may
	// have ended the handler.
	rec, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()

	switch {
	case err == nil:
		q.record(rec, j, "finishing", `
			update keel.jobs set status = 'done', finished_at = $3, last_error = '', locked_by = null, deadline = null,
				payload = case when forget then '{}'::jsonb else payload end
			where id = $1 and status = 'running' and locked_by = $2 and attempts = $4`, j.ID, q.worker, q.now(), j.Attempts)

	case errors.Is(context.Cause(handlers), errShutdown):
		// The server stopped under the job. That is not the job's fault:
		// put it back without counting the attempt.
		q.record(rec, j, "putting back", `
			update keel.jobs set status = 'queued', attempts = greatest(attempts - 1, 0), run_at = $3, locked_by = null, deadline = null
			where id = $1 and status = 'running' and locked_by = $2 and attempts = $4`, j.ID, q.worker, q.now(), j.Attempts)

	default:
		reason := err
		if timedOut {
			reason = fmt.Errorf("the job took longer than its limit of %s", limit)
		}
		var permanent *permanentError
		if errors.As(err, &permanent) || j.Attempts >= j.MaxAttempts {
			q.giveUp(rec, j, reason)
			return
		}
		pause := k.Backoff(j.Attempts)
		q.log.Warn("jobs: a job failed and will be tried again", "kind", j.Kind, "id", j.ID, "attempt", j.Attempts, "in", pause.Round(time.Second).String(), "error", cut(reason.Error()))
		q.record(rec, j, "scheduling another try for", `
			update keel.jobs set status = 'queued', run_at = $3, last_error = $4, locked_by = null, deadline = null
			where id = $1 and status = 'running' and locked_by = $2 and attempts = $5`, j.ID, q.worker, q.now().Add(pause), cut(reason.Error()), j.Attempts)
	}
}

// call runs the handler and turns a panic into an error, so one bad job
// cannot take the server down.
func (q *Queue) call(ctx context.Context, h Handler, j *Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			q.log.Error("jobs: a handler panicked", "kind", j.Kind, "id", j.ID, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			err = fmt.Errorf("the handler stopped with a panic: %v", r)
		}
	}()
	return h(ctx, j)
}

// giveUp marks a job failed for good and tells Options.OnGiveUp.
func (q *Queue) giveUp(ctx context.Context, j *Job, reason error) {
	q.log.Error("jobs: a job was given up", "kind", j.Kind, "id", j.ID, "attempts", j.Attempts, "error", cut(reason.Error()))
	if q.record(ctx, j, "giving up", `
		update keel.jobs set status = 'failed', finished_at = $3, last_error = $4, locked_by = null, deadline = null,
			payload = case when forget then '{}'::jsonb else payload end
		where id = $1 and status = 'running' and locked_by = $2 and attempts = $5`, j.ID, q.worker, q.now(), cut(reason.Error()), j.Attempts) {
		q.tellGiveUp(*j, reason)
	}
}

// tellGiveUp calls Options.OnGiveUp, shielding the worker from a panic in
// it.
func (q *Queue) tellGiveUp(j Job, reason error) {
	if q.o.OnGiveUp == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			q.log.Error("jobs: OnGiveUp panicked", "panic", fmt.Sprint(r))
		}
	}()
	j.Status = Failed
	j.LastError = cut(reason.Error())
	if j.Forget {
		j.Payload = []byte("{}")
	}
	q.o.OnGiveUp(j, reason)
}

// record writes a job's outcome and reports whether it was written. The
// statement names the attempt it speaks for (the row's status, this
// worker and the attempt's number), so an attempt that returns after the
// job was taken over and started again cannot touch the newer attempt. A
// brief database problem is retried: a result that is not written down
// means the work is done again.
func (q *Queue) record(ctx context.Context, j *Job, doing, sql string, args ...any) bool {
	var err error
	for try := 0; try < 3; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(try) * 500 * time.Millisecond):
			}
		}
		var rows int64
		if tag, execErr := q.pool.Exec(ctx, sql, args...); execErr != nil {
			err = execErr
			continue
		} else {
			rows = tag.RowsAffected()
		}
		if rows == 0 {
			q.log.Warn("jobs: a job was taken over while this attempt still had it; this attempt's result is dropped", "kind", j.Kind, "id", j.ID, "attempt", j.Attempts)
			return false
		}
		return true
	}
	// The job stays "running" and is taken over after its deadline.
	q.log.Error("jobs: "+doing+" a job could not be written down", "kind", j.Kind, "id", j.ID, "error", err.Error())
	return false
}

// cut makes a failure reason storable: valid text with no NUL, at most
// maxErrorLen bytes, never cut inside a character. Reasons often carry a
// program's raw output.
func cut(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "?")
	if len(s) <= maxErrorLen {
		return s
	}
	n := maxErrorLen
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// rescue takes over jobs whose worker stopped without a word: still marked
// running after their deadline. They go back to the queue, or are given up
// when that was their last attempt. It returns how many it found.
func (q *Queue) rescue(ctx context.Context) (int, error) {
	const reason = "the worker running this job stopped before it finished"
	now := q.now()
	rows, err := q.pool.Query(ctx, `
		update keel.jobs j
		set status = case when attempts >= max_attempts then 'failed' else 'queued' end,
			finished_at = case when attempts >= max_attempts then $1::timestamptz end,
			payload = case when attempts >= max_attempts and forget then '{}'::jsonb else payload end,
			run_at = $1, locked_by = null, deadline = null, last_error = $2
		where status = 'running' and deadline < $1
		returning `+jobColumnsJ, now, reason)
	if err != nil {
		return 0, err
	}
	found, err := collectJobs(rows)
	if err != nil {
		return 0, err
	}
	for _, j := range found {
		if j.Status == Failed {
			q.log.Error("jobs: a job was given up", "kind", j.Kind, "id", j.ID, "attempts", j.Attempts, "error", reason)
			q.tellGiveUp(*j, errors.New(reason))
		} else {
			q.log.Warn("jobs: a job whose worker stopped is back in the queue", "kind", j.Kind, "id", j.ID)
			q.signal(j.Queue)
		}
	}
	return len(found), nil
}

// Schedule says when a repeating job runs. Make one with Every, EveryAfter or Daily.
type Schedule struct {
	every  time.Duration
	delay  time.Duration
	daily  bool
	hour   int
	minute int
}

// Every runs a job once per period, starting as soon as the site starts.
// After an outage it runs once, not once per missed period.
func Every(period time.Duration) Schedule {
	return Schedule{every: period}
}

// EveryAfter works like Every but waits delay before the first run.
// The queue stores the first due time, so restarting does not reset the wait.
func EveryAfter(period, delay time.Duration) Schedule {
	return Schedule{every: period, delay: delay}
}

// Daily runs a job once a day at the given hour and minute, in UTC.
func Daily(hour, minute int) Schedule {
	return Schedule{daily: true, hour: hour, minute: minute}
}

// Next returns the first run after the given time.
func (s Schedule) Next(after time.Time) time.Time {
	if !s.daily {
		return after.Add(s.every)
	}
	after = after.UTC()
	next := time.Date(after.Year(), after.Month(), after.Day(), s.hour, s.minute, 0, 0, time.UTC)
	if !next.After(after) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// first returns when a schedule that has never run should run.
func (s Schedule) first(now time.Time) time.Time {
	if s.daily {
		return s.Next(now)
	}
	return now.Add(s.delay)
}

// valid reports whether the schedule can be used.
func (s Schedule) valid() bool {
	if s.daily {
		return s.hour >= 0 && s.hour <= 23 && s.minute >= 0 && s.minute <= 59
	}
	return s.every > 0 && s.delay >= 0
}

// Schedule makes a job of a registered kind repeat. name identifies the
// schedule across restarts and across processes: however many servers run,
// each period starts one job. If the previous run is still waiting or
// running when the next is due, no second job is written. Call it at
// startup, before Run. A bad schedule or an unknown kind panics.
func (q *Queue) Schedule(name string, when Schedule, kindName string, payload any) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if name == "" || !when.valid() {
		panic("jobs: the schedule " + name + " needs a name and a positive period with a nonnegative delay, or a valid time of day")
	}
	if _, ok := q.kinds[kindName]; !ok {
		panic("jobs: the schedule " + name + " names the kind " + kindName + ", which is not registered")
	}
	for _, s := range q.schedules {
		if s.name == name {
			panic("jobs: the schedule " + name + " is registered twice")
		}
	}
	q.schedules = append(q.schedules, schedule{name: name, when: when, kind: kindName, payload: payload})
}

// tick writes the job of every schedule that is due. The row lock on the
// schedule means that of several processes ticking together, one writes the
// job and the others see nothing due.
func (q *Queue) tick(ctx context.Context) error {
	q.mu.RLock()
	schedules := append([]schedule(nil), q.schedules...)
	q.mu.RUnlock()

	var problems []error
	for _, s := range schedules {
		if err := q.tickOne(ctx, s); err != nil {
			problems = append(problems, fmt.Errorf("schedule %s: %w", s.name, err))
		}
	}
	return errors.Join(problems...)
}

// tickOne handles one schedule in its own transaction.
func (q *Queue) tickOne(ctx context.Context, s schedule) error {
	now := q.now()
	tx, err := q.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))

	if _, err := tx.Exec(ctx,
		`insert into keel.job_schedules (name, next_run_at) values ($1, $2) on conflict (name) do nothing`,
		s.name, s.when.first(now)); err != nil {
		return err
	}
	var due time.Time
	err = tx.QueryRow(ctx,
		`select next_run_at from keel.job_schedules where name = $1 and next_run_at <= $2 for update skip locked`,
		s.name, now).Scan(&due)
	if errors.Is(err, pgx.ErrNoRows) {
		// A new schedule may start in the future. Keep its first due
		// time so the next tick can find it after that time has passed.
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	if _, err := q.Enqueue(ctx, s.kind, s.payload, In(tx), Unique("schedule:"+s.name)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`update keel.job_schedules set next_run_at = $2, last_run_at = $3 where name = $1`,
		s.name, s.when.Next(now), now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
