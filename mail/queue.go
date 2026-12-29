package mail

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/textproto"
	"strconv"
	"sync"
	"time"
)

// ErrQueueFull means the queue is holding as many messages as it can and
// this one was not accepted.
var ErrQueueFull = errors.New("the mail queue is full")

// errQueueClosed is returned by Send after Close.
var errQueueClosed = errors.New("the mail queue is closed")

// Queue sends mail in the background. Send returns at once, so a web request
// takes the same time whether or not it causes an email, which matters for
// not revealing which addresses have accounts. Each message is tried up to
// four times with growing pauses.
//
// The queue lives in memory: a message that is waiting when the process is
// killed is lost. Close gives waiting messages a chance to go out during a
// normal shutdown. A site that uses the jobs package should send through
// mail/outbox instead, which keeps waiting mail in the database.
type Queue struct {
	sender Sender
	log    *slog.Logger
	delays []time.Duration // pause before attempt 2, 3, ...

	mu     sync.Mutex
	closed bool
	ch     chan Message
	wg     sync.WaitGroup
	stop   chan struct{} // closed when Close gives up waiting
}

// NewQueue returns a Queue that delivers through s with two workers. It
// holds up to 256 waiting messages.
func NewQueue(s Sender, log *slog.Logger) *Queue {
	return newQueue(s, log, []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second}, 256)
}

// newQueue is NewQueue with the retry pauses and size chosen by the caller.
func newQueue(s Sender, log *slog.Logger, delays []time.Duration, size int) *Queue {
	q := &Queue{sender: s, log: log, delays: delays, ch: make(chan Message, size), stop: make(chan struct{})}
	for i := 0; i < 2; i++ {
		q.wg.Add(1)
		go q.work()
	}
	return q
}

// Send accepts m for delivery and returns immediately. It returns
// ErrQueueFull when too many messages are waiting, and an error after Close.
// The context is not used for delivery, which outlives the request.
func (q *Queue) Send(_ context.Context, m Message) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return errQueueClosed
	}
	select {
	case q.ch <- m:
		return nil
	default:
		return ErrQueueFull
	}
}

// work delivers messages until the queue is closed and empty.
func (q *Queue) work() {
	defer q.wg.Done()
	for m := range q.ch {
		q.deliver(m)
	}
}

// deliver tries one message up to 1+len(delays) times.
func (q *Queue) deliver(m Message) {
	attempts := 1 + len(q.delays)
	for attempt := 1; attempt <= attempts; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), smtpTimeout)
		err := q.sender.Send(ctx, m)
		cancel()
		if err == nil {
			return
		}
		if attempt == attempts {
			// Never log the recipient, the subject, the body or the server's
			// reply, which can repeat the recipient's address.
			q.log.Error("mail delivery gave up", "attempts", attempts, "reason", classify(err))
			return
		}
		select {
		case <-time.After(q.delays[attempt-1]):
		case <-q.stop:
			q.log.Error("mail delivery gave up", "attempts", attempt, "reason", "shutting down")
			return
		}
	}
}

// Reason reduces a delivery error to a short reason that is safe to log and
// to show an operator: it never repeats the recipient or the server's text.
func Reason(err error) string { return classify(err) }

// classify reduces a delivery error to a short reason that is safe to log.
func classify(err error) string {
	var proto *textproto.Error
	if errors.As(err, &proto) {
		return "the mail server answered " + strconv.Itoa(proto.Code)
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "the mail server timed out"
		}
		return "network error"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "the mail server timed out"
	}
	return "delivery failed"
}

// Close stops accepting messages and waits for the waiting ones to be
// delivered, until ctx is done. Call it during shutdown, after the HTTP
// server has stopped. It returns an error if messages were still undelivered
// when ctx ended. Calling it again does nothing.
func (q *Queue) Close(ctx context.Context) error {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil
	}
	q.closed = true
	close(q.ch)
	q.mu.Unlock()

	done := make(chan struct{})
	go func() {
		q.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		close(q.stop)
		return errors.New("some queued mail was not delivered before shutdown")
	}
}
