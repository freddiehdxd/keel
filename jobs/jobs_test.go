package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/keeltest"
)

// clock is a clock tests move by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock {
	return &clock{t: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// newQueue returns a queue on a fresh database with a hand-moved clock.
func newQueue(t *testing.T, change ...func(*Options)) (*Queue, *clock, *pgxpool.Pool) {
	t.Helper()
	pool := keeltest.NewDB(t, Migrations)
	c := newClock()
	o := Options{Now: c.Now, Poll: 10 * time.Millisecond, ShutdownWait: 200 * time.Millisecond}
	for _, fn := range change {
		fn(&o)
	}
	return New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), o), c, pool
}

// status reads a job's status and attempts straight from the table.
func status(t *testing.T, pool *pgxpool.Pool, id int64) (string, int) {
	t.Helper()
	var s string
	var attempts int
	if err := pool.QueryRow(context.Background(), `select status, attempts from keel.jobs where id = $1`, id).Scan(&s, &attempts); err != nil {
		t.Fatalf("read job %d: %v", id, err)
	}
	return s, attempts
}

func TestAJobRunsOnceWithItsPayload(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	type hello struct{ Name string }
	var got []string
	q.Register("hello", func(ctx context.Context, j *Job) error {
		var h hello
		if err := j.Decode(&h); err != nil {
			return err
		}
		got = append(got, h.Name)
		return nil
	}, Kind{})

	id, err := q.Enqueue(ctx, "hello", hello{Name: "Ada"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := q.Drain(ctx)
	if err != nil || n != 1 {
		t.Fatalf("Drain = %d, %v; want 1 job", n, err)
	}
	if len(got) != 1 || got[0] != "Ada" {
		t.Fatalf("handler saw %v", got)
	}
	if s, attempts := status(t, pool, id); s != "done" || attempts != 1 {
		t.Fatalf("job is %s after %d attempts; want done after 1", s, attempts)
	}
	// Nothing is left to run.
	if n, _ := q.Drain(ctx); n != 0 {
		t.Fatalf("a finished job ran again (%d)", n)
	}
}

func TestEnqueueRefusesAnUnknownKind(t *testing.T) {
	q, _, _ := newQueue(t)
	if _, err := q.Enqueue(context.Background(), "nobody", nil); err == nil || !strings.Contains(err.Error(), "nobody") {
		t.Fatalf("err = %v; want one naming the kind", err)
	}
}

func TestAJobWrittenInATransactionExistsOnlyIfItCommits(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	q.Register("x", func(context.Context, *Job) error { return nil }, Kind{})

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Enqueue(ctx, "x", nil, In(tx)); err != nil {
		t.Fatal(err)
	}
	// Not visible to workers before the commit.
	if n, _ := q.Drain(ctx); n != 0 {
		t.Fatalf("a job from an open transaction ran")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := q.Drain(ctx); n != 0 {
		t.Fatalf("a job from a rolled-back transaction ran")
	}

	tx, _ = pool.Begin(ctx)
	if _, err := q.Enqueue(ctx, "x", nil, In(tx)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := q.Drain(ctx); n != 1 {
		t.Fatalf("the committed job did not run")
	}
}

func TestAFailingJobIsRetriedWithGrowingPauses(t *testing.T) {
	q, c, pool := newQueue(t)
	ctx := context.Background()
	var calls int
	q.Register("flaky", func(context.Context, *Job) error {
		calls++
		if calls < 3 {
			return errors.New("not yet")
		}
		return nil
	}, Kind{})
	id, _ := q.Enqueue(ctx, "flaky", nil)

	q.Drain(ctx)
	if s, attempts := status(t, pool, id); s != "queued" || attempts != 1 {
		t.Fatalf("after the first failure the job is %s with %d attempts", s, attempts)
	}
	var runAt time.Time
	var lastErr string
	pool.QueryRow(ctx, `select run_at, last_error from keel.jobs where id = $1`, id).Scan(&runAt, &lastErr)
	if wait := runAt.Sub(c.Now()); wait < 15*time.Second || wait > 18*time.Second {
		t.Fatalf("first pause = %s; want 15s plus up to 20%%", wait)
	}
	if lastErr != "not yet" {
		t.Fatalf("last_error = %q", lastErr)
	}
	// Not due yet.
	if n, _ := q.Drain(ctx); n != 0 {
		t.Fatal("the job ran before its pause was over")
	}

	c.Add(20 * time.Second)
	q.Drain(ctx)
	pool.QueryRow(ctx, `select run_at from keel.jobs where id = $1`, id).Scan(&runAt)
	if wait := runAt.Sub(c.Now()); wait < 60*time.Second || wait > 72*time.Second {
		t.Fatalf("second pause = %s; want 60s plus up to 20%%", wait)
	}

	c.Add(2 * time.Minute)
	q.Drain(ctx)
	if s, attempts := status(t, pool, id); s != "done" || attempts != 3 {
		t.Fatalf("job is %s after %d attempts; want done after 3", s, attempts)
	}
}

func TestAJobIsGivenUpAfterItsLastAttempt(t *testing.T) {
	var gaveUp []string
	q, c, pool := newQueue(t, func(o *Options) {
		o.OnGiveUp = func(j Job, err error) { gaveUp = append(gaveUp, j.Kind+": "+err.Error()) }
	})
	ctx := context.Background()
	q.Register("doomed", func(context.Context, *Job) error { return errors.New("no") }, Kind{MaxAttempts: 2, Forget: true})
	id, _ := q.Enqueue(ctx, "doomed", map[string]string{"secret": "link"})

	q.Drain(ctx)
	c.Add(time.Hour)
	q.Drain(ctx)
	if s, attempts := status(t, pool, id); s != "failed" || attempts != 2 {
		t.Fatalf("job is %s after %d attempts; want failed after 2", s, attempts)
	}
	if len(gaveUp) != 1 || gaveUp[0] != "doomed: no" {
		t.Fatalf("OnGiveUp calls: %v", gaveUp)
	}
	var payload string
	pool.QueryRow(ctx, `select payload::text from keel.jobs where id = $1`, id).Scan(&payload)
	if payload != "{}" {
		t.Fatalf("a Forget kind kept its payload after giving up: %s", payload)
	}
	c.Add(24 * time.Hour)
	if n, _ := q.Drain(ctx); n != 0 {
		t.Fatal("a failed job ran again by itself")
	}

	// Its details are gone, so it cannot be run again.
	if err := q.Retry(ctx, id); !errors.Is(err, ErrForgotten) {
		t.Fatalf("Retry of a wiped job: %v", err)
	}
}

func TestPermanentFailsAtOnce(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	q.Register("bad", func(context.Context, *Job) error { return Permanent(errors.New("the file is not a video")) }, Kind{})
	id, _ := q.Enqueue(ctx, "bad", nil)
	q.Drain(ctx)
	if s, attempts := status(t, pool, id); s != "failed" || attempts != 1 {
		t.Fatalf("job is %s after %d attempts; want failed after 1", s, attempts)
	}
	j, err := q.Get(ctx, id)
	if err != nil || j.LastError != "the file is not a video" {
		t.Fatalf("Get = %+v, %v", j, err)
	}

	// An operator can run it again.
	if err := q.Retry(ctx, id); err != nil {
		t.Fatal(err)
	}
	if s, attempts := status(t, pool, id); s != "queued" || attempts != 0 {
		t.Fatalf("after Retry the job is %s with %d attempts", s, attempts)
	}
	if err := q.Retry(ctx, id); !errors.Is(err, ErrNotFailed) {
		t.Fatalf("Retry of a waiting job: %v", err)
	}
	if err := q.Retry(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Retry of a missing job: %v", err)
	}
}

func TestAPanicCountsAsAFailure(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	q.Register("boom", func(context.Context, *Job) error { panic("kaboom") }, Kind{})
	id, _ := q.Enqueue(ctx, "boom", nil)
	if _, err := q.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := status(t, pool, id); s != "queued" {
		t.Fatalf("job is %s; want queued for another try", s)
	}
	j, _ := q.Get(ctx, id)
	if !strings.Contains(j.LastError, "panic") {
		t.Fatalf("last_error = %q", j.LastError)
	}
}

func TestATimeoutEndsTheHandler(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	q.Register("slow", func(ctx context.Context, _ *Job) error {
		<-ctx.Done()
		return ctx.Err()
	}, Kind{Timeout: 50 * time.Millisecond})
	id, _ := q.Enqueue(ctx, "slow", nil)
	q.Drain(ctx)
	if s, attempts := status(t, pool, id); s != "queued" || attempts != 1 {
		t.Fatalf("job is %s after %d attempts; want queued after 1", s, attempts)
	}
	j, _ := q.Get(ctx, id)
	if !strings.Contains(j.LastError, "took longer than") {
		t.Fatalf("last_error = %q", j.LastError)
	}
}

func TestForgetWipesThePayloadOnSuccess(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	q.Register("mail", func(context.Context, *Job) error { return nil }, Kind{Forget: true})
	id, _ := q.Enqueue(ctx, "mail", map[string]string{"body": "a single-use link"})
	q.Drain(ctx)
	var payload string
	pool.QueryRow(ctx, `select payload::text from keel.jobs where id = $1`, id).Scan(&payload)
	if payload != "{}" {
		t.Fatalf("payload after success: %s", payload)
	}
}

func TestUniqueKeepsOneWaitingJobPerKey(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	q.Register("sync", func(context.Context, *Job) error { return nil }, Kind{})
	a, err := q.Enqueue(ctx, "sync", nil, Unique("user:7"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := q.Enqueue(ctx, "sync", nil, Unique("user:7"))
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("a second job was written for the same key: %d and %d", a, b)
	}
	var n int
	pool.QueryRow(ctx, `select count(*) from keel.jobs`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d rows", n)
	}
	// Once it has run, the key is free again.
	q.Drain(ctx)
	c, _ := q.Enqueue(ctx, "sync", nil, Unique("user:7"))
	if c == a {
		t.Fatal("a finished job still held its key")
	}
}

func TestAtRunsAJobLater(t *testing.T) {
	q, c, _ := newQueue(t)
	ctx := context.Background()
	ran := 0
	q.Register("later", func(context.Context, *Job) error { ran++; return nil }, Kind{})
	q.Enqueue(ctx, "later", nil, At(c.Now().Add(time.Hour)))
	q.Drain(ctx)
	if ran != 0 {
		t.Fatal("ran early")
	}
	c.Add(61 * time.Minute)
	q.Drain(ctx)
	if ran != 1 {
		t.Fatal("did not run when due")
	}
}

func TestManyWorkersNeverRunAJobTwice(t *testing.T) {
	// Both queues use the real clock: with different clocks, one would take
	// the other's running jobs for dead.
	q, _, pool := newQueue(t, func(o *Options) { o.Now = nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const total = 200
	var mu sync.Mutex
	seen := map[int64]int{}
	var done atomic.Int32
	handler := func(_ context.Context, j *Job) error {
		mu.Lock()
		seen[j.ID]++
		mu.Unlock()
		done.Add(1)
		return nil
	}
	q.Register("unit", handler, Kind{})
	// A second queue object on the same database stands for a second process.
	q2 := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Poll: 10 * time.Millisecond})
	q2.Register("unit", handler, Kind{})

	for i := 0; i < total; i++ {
		if _, err := q.Enqueue(ctx, "unit", i); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for _, each := range []*Queue{q, q2} {
		wg.Add(1)
		go func(each *Queue) {
			defer wg.Done()
			each.Run(ctx, Pools{"default": 8})
		}(each)
	}
	deadline := time.Now().Add(20 * time.Second)
	for done.Load() < total && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	wg.Wait()
	if len(seen) != total {
		t.Fatalf("%d of %d jobs ran", len(seen), total)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("job %d ran %d times", id, n)
		}
	}
}

func TestQueuesHaveTheirOwnWorkers(t *testing.T) {
	q, _, _ := newQueue(t, func(o *Options) { o.Now = nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	mailed := make(chan struct{}, 1)
	q.Register("video", func(ctx context.Context, _ *Job) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}, Kind{Queue: "media"})
	q.Register("mail", func(context.Context, *Job) error { mailed <- struct{}{}; return nil }, Kind{Queue: "mail"})

	// Fill the one media worker, then send mail.
	q.Enqueue(ctx, "video", nil)
	q.Enqueue(ctx, "video", nil)
	go q.Run(ctx, Pools{"media": 1, "mail": 1})
	time.Sleep(100 * time.Millisecond)
	q.Enqueue(ctx, "mail", nil)
	select {
	case <-mailed:
	case <-time.After(5 * time.Second):
		t.Fatal("mail waited behind media work")
	}
	close(release)
}

func TestAJobWhoseWorkerDiedIsPickedUpAgain(t *testing.T) {
	q, c, pool := newQueue(t)
	ctx := context.Background()
	ran := 0
	q.Register("work", func(context.Context, *Job) error { ran++; return nil }, Kind{Timeout: time.Minute})
	id, _ := q.Enqueue(ctx, "work", nil)
	// A worker took the job and then the whole process was killed.
	if _, err := q.claim(ctx, "default", 1); err != nil {
		t.Fatal(err)
	}
	if s, _ := status(t, pool, id); s != "running" {
		t.Fatalf("status %s", s)
	}
	// Until its deadline nobody touches it.
	if n, _ := q.rescue(ctx); n != 0 {
		t.Fatal("a job was taken from a worker that may still be alive")
	}
	c.Add(3 * time.Minute)
	if n, err := q.rescue(ctx); n != 1 || err != nil {
		t.Fatalf("rescue = %d, %v", n, err)
	}
	q.Drain(ctx)
	if s, attempts := status(t, pool, id); s != "done" || attempts != 2 || ran != 1 {
		t.Fatalf("job is %s after %d attempts, handler ran %d times", s, attempts, ran)
	}
}

func TestADeadJobOnItsLastAttemptIsGivenUp(t *testing.T) {
	var gaveUp int
	q, c, pool := newQueue(t, func(o *Options) { o.OnGiveUp = func(Job, error) { gaveUp++ } })
	ctx := context.Background()
	q.Register("work", func(context.Context, *Job) error { return nil }, Kind{MaxAttempts: 1})
	id, _ := q.Enqueue(ctx, "work", nil)
	q.claim(ctx, "default", 1)
	c.Add(time.Hour)
	q.rescue(ctx)
	if s, _ := status(t, pool, id); s != "failed" || gaveUp != 1 {
		t.Fatalf("status %s, gave up %d times", s, gaveUp)
	}
}

func TestShutdownPutsARunningJobBackWithoutCountingTheAttempt(t *testing.T) {
	q, _, pool := newQueue(t, func(o *Options) { o.Now = nil; o.ShutdownWait = 50 * time.Millisecond })
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	q.Register("long", func(ctx context.Context, _ *Job) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}, Kind{})
	id, _ := q.Enqueue(ctx, "long", nil)
	stopped := make(chan struct{})
	go func() {
		q.Run(ctx, Pools{"default": 1})
		close(stopped)
	}()
	<-started
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after shutdown")
	}
	if s, attempts := status(t, pool, id); s != "queued" || attempts != 0 {
		t.Fatalf("job is %s with %d attempts; want queued with 0", s, attempts)
	}
}

func TestShutdownLetsAShortJobFinish(t *testing.T) {
	q, _, pool := newQueue(t, func(o *Options) { o.Now = nil; o.ShutdownWait = 5 * time.Second })
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	q.Register("short", func(context.Context, *Job) error {
		close(started)
		time.Sleep(100 * time.Millisecond)
		return nil
	}, Kind{})
	id, _ := q.Enqueue(ctx, "short", nil)
	stopped := make(chan struct{})
	go func() {
		q.Run(ctx, Pools{"default": 1})
		close(stopped)
	}()
	<-started
	cancel()
	<-stopped
	if s, _ := status(t, pool, id); s != "done" {
		t.Fatalf("job is %s; want done", s)
	}
}

func TestASchedule(t *testing.T) {
	q, c, pool := newQueue(t)
	ctx := context.Background()
	ran := 0
	q.Register("tidy", func(context.Context, *Job) error { ran++; return nil }, Kind{})
	q.Schedule("tidy-up", Every(10*time.Minute), "tidy", nil)
	// A second process with the same schedule.
	q2 := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Now: c.Now})
	q2.Register("tidy", func(context.Context, *Job) error { ran++; return nil }, Kind{})
	q2.Schedule("tidy-up", Every(10*time.Minute), "tidy", nil)

	tick := func() {
		t.Helper()
		for _, each := range []*Queue{q, q2} {
			if err := each.tick(ctx); err != nil {
				t.Fatal(err)
			}
		}
		q.Drain(ctx)
	}
	// The first run happens at once, and only once for both processes.
	tick()
	if ran != 1 {
		t.Fatalf("ran %d times at the start; want 1", ran)
	}
	c.Add(5 * time.Minute)
	tick()
	if ran != 1 {
		t.Fatal("ran again before the period was over")
	}
	c.Add(6 * time.Minute)
	tick()
	if ran != 2 {
		t.Fatalf("ran %d times after one period; want 2", ran)
	}
	// A long outage gives one run, not one per missed period.
	c.Add(5 * time.Hour)
	tick()
	tick()
	if ran != 3 {
		t.Fatalf("ran %d times after an outage; want 3", ran)
	}
}

func TestAScheduleDoesNotPileUpBehindASlowRun(t *testing.T) {
	q, c, pool := newQueue(t)
	ctx := context.Background()
	q.Register("slow", func(context.Context, *Job) error { return nil }, Kind{})
	q.Schedule("slow", Every(time.Minute), "slow", nil)
	for i := 0; i < 5; i++ {
		if err := q.tick(ctx); err != nil {
			t.Fatal(err)
		}
		c.Add(2 * time.Minute)
	}
	var n int
	pool.QueryRow(ctx, `select count(*) from keel.jobs where kind = 'slow'`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d jobs waiting; want 1", n)
	}
}

func TestDelayedIntervalKeepsItsFirstRunAcrossRestarts(t *testing.T) {
	q, c, pool := newQueue(t)
	ctx := t.Context()
	const week = 7 * 24 * time.Hour
	if EveryAfter(week, -time.Second).valid() {
		t.Fatal("negative start delay accepted")
	}
	register := func() {
		q.Register("verify", func(context.Context, *Job) error { return nil }, Kind{})
		q.Schedule("restore-check", EveryAfter(week, 26*time.Hour), "verify", nil)
	}
	tick := func(want int) {
		t.Helper()
		if err := q.tick(ctx); err != nil {
			t.Fatal(err)
		}
		if n, err := q.Drain(ctx); err != nil || n != want {
			t.Fatalf("at %v ran %d jobs, want %d: %v", c.Now(), n, want, err)
		}
	}
	register()
	tick(0)
	c.Add(25 * time.Hour)
	q = New(pool, slog.Default(), Options{Now: c.Now})
	register()
	tick(0)
	c.Add(time.Hour)
	tick(1)
	c.Add(week - time.Second)
	tick(0)
	c.Add(time.Second)
	tick(1)
}

func TestDailyScheduleSurvivesUntilItsFirstRun(t *testing.T) {
	q, c, pool := newQueue(t)
	ctx := t.Context()
	q.Register("nightly", func(context.Context, *Job) error { return nil }, Kind{})
	q.Schedule("backup", Daily(3, 30), "nightly", nil)
	tick := func(want int) {
		t.Helper()
		if err := q.tick(ctx); err != nil {
			t.Fatal(err)
		}
		if n, err := q.Drain(ctx); err != nil || n != want {
			t.Fatalf("at %v ran %d jobs, want %d: %v", c.Now(), n, want, err)
		}
	}
	tick(0) // 03:04:05 UTC
	var due time.Time
	if err := pool.QueryRow(ctx, "select next_run_at from keel.job_schedules where name = 'backup'").Scan(&due); err != nil {
		t.Fatal(err)
	}
	if !due.Equal(Daily(3, 30).Next(c.Now())) {
		t.Fatalf("unexpected first run at %v", due)
	}
	c.Add(26 * time.Minute) // First poll just after 03:30.
	tick(1)
	tick(0)
	c.Add(24 * time.Hour)
	tick(1)
}

func TestDailyRunsAtItsTime(t *testing.T) {
	d := Daily(3, 30)
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	if got, want := d.Next(at), time.Date(2027, 1, 2, 3, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("Next = %s; want %s", got, want)
	}
	at = time.Date(2027, 1, 2, 3, 30, 0, 0, time.UTC)
	if got, want := d.Next(at), time.Date(2027, 1, 3, 3, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("Next = %s; want %s", got, want)
	}
}

func TestStatsListAndDiscard(t *testing.T) {
	q, c, _ := newQueue(t)
	ctx := context.Background()
	q.Register("ok", func(context.Context, *Job) error { return nil }, Kind{})
	q.Register("bad", func(context.Context, *Job) error { return Permanent(errors.New("no")) }, Kind{Queue: "media"})
	q.Enqueue(ctx, "ok", nil)
	bad, _ := q.Enqueue(ctx, "bad", nil)
	q.Drain(ctx)
	q.Enqueue(ctx, "ok", nil)
	c.Add(90 * time.Second)

	stats, err := q.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]QueueStats{}
	for _, s := range stats {
		by[s.Queue] = s
	}
	if s := by["default"]; s.Waiting != 1 || s.Done != 1 || s.OldestWaiting != 90*time.Second {
		t.Fatalf("default: %+v", s)
	}
	if s := by["media"]; s.Failed != 1 {
		t.Fatalf("media: %+v", s)
	}

	failed, total, err := q.List(ctx, Filter{Status: Failed})
	if err != nil || total != 1 || len(failed) != 1 || failed[0].ID != bad {
		t.Fatalf("List failed = %+v, %d, %v", failed, total, err)
	}
	if err := q.Discard(ctx, bad); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Get(ctx, bad); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after Discard: %v", err)
	}
	if err := q.Discard(ctx, bad); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Discard: %v", err)
	}
}

func TestCleanRemovesOldFinishedJobs(t *testing.T) {
	q, c, pool := newQueue(t)
	ctx := context.Background()
	q.Register("ok", func(context.Context, *Job) error { return nil }, Kind{})
	q.Register("bad", func(context.Context, *Job) error { return Permanent(errors.New("no")) }, Kind{})
	q.Enqueue(ctx, "ok", nil)
	q.Enqueue(ctx, "bad", nil)
	q.Drain(ctx)

	c.Add(8 * 24 * time.Hour)
	n, err := q.Clean(ctx)
	if err != nil || n != 1 {
		t.Fatalf("Clean = %d, %v; want the finished job only", n, err)
	}
	c.Add(30 * 24 * time.Hour)
	n, _ = q.Clean(ctx)
	if n != 1 {
		t.Fatalf("Clean = %d; want the failed job", n)
	}
	var left int
	pool.QueryRow(ctx, `select count(*) from keel.jobs`).Scan(&left)
	if left != 0 {
		t.Fatalf("%d rows left", left)
	}
}

func TestAKindWithoutAHandlerIsLeftForAnotherProcess(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	// This process only writes "report" jobs; another one runs them.
	q.Register("report", nil, Kind{})
	id, err := q.Enqueue(ctx, "report", nil)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := q.Drain(ctx); n != 0 {
		t.Fatal("a job without a handler was taken")
	}
	if s, _ := status(t, pool, id); s != "queued" {
		t.Fatalf("status %s", s)
	}
}

func TestRegisterRefusesBadKinds(t *testing.T) {
	q, _, _ := newQueue(t)
	q.Register("once", nil, Kind{})
	for name, fn := range map[string]func(){
		"twice":       func() { q.Register("once", nil, Kind{}) },
		"empty":       func() { q.Register("", nil, Kind{}) },
		"no schedule": func() { q.Schedule("x", Every(time.Minute), "missing", nil) },
		"zero period": func() { q.Schedule("y", Every(0), "once", nil) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			fn()
		}()
	}
}

func TestAStaleAttemptCannotTouchTheJobsNextAttempt(t *testing.T) {
	q, c, pool := newQueue(t)
	ctx := context.Background()
	finish := make(chan error, 1)
	q.Register("slow", func(context.Context, *Job) error { return <-finish }, Kind{Timeout: time.Minute})
	id, _ := q.Enqueue(ctx, "slow", nil)

	// The first attempt hangs past its deadline; the job is taken over and
	// this same process claims it again.
	first, _ := q.claim(ctx, "default", 1)
	c.Add(5 * time.Minute)
	q.rescue(ctx)
	second, _ := q.claim(ctx, "default", 1)
	if len(first) != 1 || len(second) != 1 || second[0].Attempts != 2 {
		t.Fatalf("setup: %d and %d claimed", len(first), len(second))
	}

	// Now the first attempt finally returns, with success and then with an
	// error. Neither may change the row: it belongs to the second attempt.
	for _, result := range []error{nil, errors.New("late failure")} {
		finish <- result
		q.execute(ctx, first[0])
		if s, attempts := status(t, pool, id); s != "running" || attempts != 2 {
			t.Fatalf("after the stale attempt returned %v the job is %s with %d attempts; want running with 2", result, s, attempts)
		}
	}
	// The second attempt's own result is recorded.
	finish <- nil
	q.execute(ctx, second[0])
	if s, _ := status(t, pool, id); s != "done" {
		t.Fatalf("the second attempt's result was not recorded: %s", s)
	}
}

func TestAReasonThatIsNotCleanTextIsStillRecorded(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	// Bytes from a program's output: not UTF-8, a NUL, and far too long,
	// with a multi-byte character right where the cut falls.
	ugly := "bad \xff\xfe bytes \x00 here " + strings.Repeat("é", 2000)
	q.Register("ugly", func(context.Context, *Job) error { return Permanent(errors.New(ugly)) }, Kind{})
	id, _ := q.Enqueue(ctx, "ugly", nil)
	q.Drain(ctx)
	if s, _ := status(t, pool, id); s != "failed" {
		t.Fatalf("the job is %s; its failure could not be written down", s)
	}
	j, _ := q.Get(ctx, id)
	if !strings.HasPrefix(j.LastError, "bad ") || strings.ContainsRune(j.LastError, 0) || !utf8.ValidString(j.LastError) || len(j.LastError) > maxErrorLen {
		t.Fatalf("stored reason: %q", j.LastError)
	}
}

func TestTheHandlerNeverRunsPastTheTimeItWasWrittenWith(t *testing.T) {
	q, _, pool := newQueue(t)
	ctx := context.Background()
	// Written when the kind allowed one second; the site now allows an
	// hour. The attempt still ends at the stored limit, so the takeover of
	// "dead" jobs can never hit one that is alive.
	q.Register("grew", func(ctx context.Context, _ *Job) error {
		<-ctx.Done()
		return ctx.Err()
	}, Kind{Timeout: time.Hour})
	id, _ := q.Enqueue(ctx, "grew", nil)
	if _, err := pool.Exec(ctx, `update keel.jobs set timeout_seconds = 1 where id = $1`, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { q.Drain(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the handler ran past the limit stored with the job")
	}
}

func TestRetryOfAJobWhoseKeyIsTakenSaysSo(t *testing.T) {
	q, _, _ := newQueue(t)
	ctx := context.Background()
	fail := true
	q.Register("sync", func(context.Context, *Job) error {
		if fail {
			return Permanent(errors.New("no"))
		}
		return nil
	}, Kind{})
	failed, _ := q.Enqueue(ctx, "sync", nil, Unique("the-key"))
	q.Drain(ctx)
	// The next run is already waiting under the same key.
	q.Enqueue(ctx, "sync", nil, Unique("the-key"))
	if err := q.Retry(ctx, failed); !errors.Is(err, ErrKeyTaken) {
		t.Fatalf("Retry = %v; want ErrKeyTaken", err)
	}
}

func TestWakeMakesAWaitingWorkerLookAtOnce(t *testing.T) {
	q, _, pool := newQueue(t, func(o *Options) { o.Now = nil; o.Poll = time.Hour })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ran := make(chan struct{}, 1)
	q.Register("ping", func(context.Context, *Job) error { ran <- struct{}{}; return nil }, Kind{})
	go q.Run(ctx, Pools{"default": 1})
	time.Sleep(200 * time.Millisecond) // the worker has looked once and found nothing

	tx, _ := pool.Begin(ctx)
	if _, err := q.Enqueue(ctx, "ping", nil, In(tx)); err != nil {
		t.Fatal(err)
	}
	tx.Commit(ctx)
	// With an hour between looks, only a wake-up gets this job run.
	q.Wake("ping")
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not look after Wake")
	}
}
