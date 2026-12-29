package ops

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	netmail "net/mail"
	"net/url"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/web"
)

// AlertConfig says where alerts go.
type AlertConfig struct {
	// Email is the address alerts are mailed to. Empty means no email.
	Email string
	// Sender sends the email. Required with Email. A sender that delivers
	// directly, such as mail.NewSMTP's, is best: an alert should not wait
	// behind other mail.
	Sender mail.Sender
	// WebhookURL is an address every alert is also posted to, as JSON.
	// Empty means no webhook. It must be an https address unless AllowHTTP
	// is set.
	WebhookURL string
	// WebhookSecret signs each post so the receiver can tell it came from
	// this site. Required with WebhookURL. See VerifyAlert.
	WebhookSecret config.Secret
	// SiteName starts the subject of every email and is sent to the
	// webhook, so alerts from several sites can be told apart.
	SiteName string
	// Route names the route of a request for the panic hook, for routers
	// that do not set the request's Pattern. It must return a route
	// pattern such as "GET /files/{id}", never the path the visitor asked
	// for. The same function MetricsOptions.Route takes.
	Route func(*http.Request) string
	// AllowHTTP lets WebhookURL be a plain http address. It is for a
	// developer's machine only.
	AllowHTTP bool
	// HTTPClient posts to the webhook. Tests use it to reach a stand-in
	// server.
	HTTPClient *http.Client
}

// LoadAlertConfig reads the alert settings. All are optional; with none set
// alerts are only logged.
//
//   - ALERT_EMAIL: the address alerts are mailed to. A plain address.
//   - ALERT_WEBHOOK_URL: an https address alerts are also posted to.
//   - ALERT_WEBHOOK_SECRET: signs each post. Required with the address, at
//     least 16 characters.
//
// The caller sets Sender, SiteName and, if needed, Route on the result.
func LoadAlertConfig(l *config.Loader) AlertConfig {
	c := AlertConfig{
		Email:         l.String("ALERT_EMAIL", config.Optional()),
		WebhookURL:    l.String("ALERT_WEBHOOK_URL", config.Optional()),
		WebhookSecret: l.Secret("ALERT_WEBHOOK_SECRET", config.Optional()),
		AllowHTTP:     l.Env() != config.Production,
	}
	if c.Email != "" && !plainAddress(c.Email) {
		l.Problem("ALERT_EMAIL must be a single plain email address")
	}
	if c.WebhookURL != "" {
		if err := checkWebhookURL(c.WebhookURL, c.AllowHTTP); err != nil {
			l.Problem("ALERT_WEBHOOK_URL must be a full https address")
		}
		if len(c.WebhookSecret) < 16 {
			l.Problem("ALERT_WEBHOOK_SECRET is required with ALERT_WEBHOOK_URL and must be at least 16 characters")
		}
	}
	return c
}

// plainAddress reports whether s is one bare email address.
func plainAddress(s string) bool {
	a, err := netmail.ParseAddress(s)
	return err == nil && a.Address == s
}

// checkWebhookURL checks a webhook address without repeating it in the
// error: the address can hold a token.
func checkWebhookURL(raw string, allowHTTP bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil {
		return errors.New("ops: the alert webhook address must be a full address such as https://alerts.example.com/hook")
	}
	if u.Scheme != "https" && !(allowHTTP && u.Scheme == "http") {
		return errors.New("ops: the alert webhook address must start with https://")
	}
	return nil
}

const (
	// alertEvery is how often an alert with the same key is sent.
	alertEvery = 10 * time.Minute
	// maxAlertsPerWindow is the most alerts sent in any ten minutes,
	// whatever their keys, so a site that is falling apart does not bury
	// its owner in mail.
	maxAlertsPerWindow = 30
	// maxAlertKeys bounds how many keys are remembered.
	maxAlertKeys = 1024
	// maxAlertQueue bounds how many alerts wait to be sent.
	maxAlertQueue = 64
	// alertSendTimeout bounds each delivery of one alert.
	alertSendTimeout = 20 * time.Second
)

// AlertMessage is the JSON document posted to the webhook.
type AlertMessage struct {
	// Site is the site's name.
	Site string `json:"site"`
	// Key identifies the kind of alert, for example "backup-missed".
	Key string `json:"key"`
	// Title is one line that says what happened.
	Title string `json:"title"`
	// Detail is the rest, in plain text.
	Detail string `json:"detail"`
	// Time is when the alert was raised.
	Time time.Time `json:"time"`
	// Held is how many alerts with the same key were held back since the
	// last one that was sent.
	Held int `json:"held"`
}

// keyState is what is remembered about one alert key.
type keyState struct {
	sent time.Time
	held int
}

// Alerter tells the site's owner that something needs attention, by email
// and, when configured, through a webhook.
//
// An alert with the same key is sent at most once in ten minutes; the ones
// held back are counted and the count goes out with the next. That memory
// is kept in this process: with several server processes, each may send its
// own. No more than thirty alerts of any kind are sent in ten minutes.
//
// Raising an alert never blocks and never fails the request or job that
// raised it: delivery happens in the background, and a delivery that fails
// is logged. Every alert is also written to the log.
//
// The methods of a nil *Alerter do nothing, so a site without alert
// settings can wire the hooks all the same.
type Alerter struct {
	cfg    AlertConfig
	log    *slog.Logger
	client *http.Client
	now    func() time.Time

	mu      sync.Mutex
	keys    map[string]*keyState
	window  time.Time
	inWin   int
	queue   []AlertMessage
	working bool
	closed  bool
	// pending counts the alerts accepted and not yet delivered. idle is
	// closed whenever it is zero.
	pending int
	idle    chan struct{}
}

// NewAlerter returns an Alerter, or an error that names what is wrong with
// the settings. With neither an email address nor a webhook, alerts are
// only logged.
func NewAlerter(c AlertConfig, log *slog.Logger) (*Alerter, error) {
	if c.Email != "" {
		if !plainAddress(c.Email) {
			return nil, errors.New("ops: the alert email address must be a single plain address")
		}
		if c.Sender == nil {
			return nil, errors.New("ops: an alert email address needs a mail sender")
		}
	}
	if c.WebhookURL != "" {
		if err := checkWebhookURL(c.WebhookURL, c.AllowHTTP); err != nil {
			return nil, err
		}
		if c.WebhookSecret == "" {
			return nil, errors.New("ops: an alert webhook needs a secret to sign with")
		}
	}
	if c.SiteName == "" {
		c.SiteName = "site"
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: alertSendTimeout,
			// An alert is only ever posted to the address that was set.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	idle := make(chan struct{})
	close(idle)
	return &Alerter{cfg: c, log: log, client: client, now: time.Now, keys: map[string]*keyState{}, idle: idle}, nil
}

// urlQuery matches the query string of a web address inside text.
var urlQuery = regexp.MustCompile(`(https?://[^\s"'<>?]+)\?[^\s"'<>]*`)

// tidy makes text safe to send: valid UTF-8, no query strings on web
// addresses, and no longer than max bytes.
func tidy(s string, max int) string {
	s = strings.ToValidUTF8(s, "?")
	s = urlQuery.ReplaceAllString(s, "$1?[removed]")
	if len(s) > max {
		cut := max
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}

// oneLine removes line breaks and other control characters, so text can be
// used in an email subject.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// Alert raises an alert. key identifies the kind of problem and is what
// repeats are held back by: use a short fixed string such as "disk-full",
// never one that holds a visitor's data. title is one line that says what
// happened; detail is the rest.
//
// It returns at once. ctx is only used for the log line; delivery goes on
// after a request's context has ended.
//
// The caller decides what goes into title and detail, and must not put
// request bodies, cookies or tokens there. Query strings of web addresses
// are removed here, because error messages carry them without being asked.
func (a *Alerter) Alert(ctx context.Context, key, title, detail string) {
	if a == nil {
		return
	}
	msg := AlertMessage{
		Site:   a.cfg.SiteName,
		Key:    tidy(oneLine(key), 200),
		Title:  tidy(oneLine(title), 200),
		Detail: tidy(detail, 4000),
		Time:   a.now().UTC(),
	}
	if msg.Title == "" {
		msg.Title = "Alert"
	}
	a.log.LogAttrs(ctx, slog.LevelError, "alert", slog.String("key", msg.Key), slog.String("title", msg.Title), slog.String("detail", msg.Detail))

	a.mu.Lock()
	why := a.accept(&msg)
	if why == "" {
		a.queue = append(a.queue, msg)
		if a.pending == 0 {
			a.idle = make(chan struct{})
		}
		a.pending++
		if !a.working {
			a.working = true
			go a.work()
		}
	}
	a.mu.Unlock()
	if why != "" {
		a.log.LogAttrs(ctx, slog.LevelWarn, "alert not sent", slog.String("key", msg.Key), slog.String("reason", why))
	}
}

// accept decides whether msg is sent now, and fills in how many like it
// were held back. It returns why not, or "". The caller holds the lock.
func (a *Alerter) accept(msg *AlertMessage) string {
	if a.cfg.Email == "" && a.cfg.WebhookURL == "" {
		return "there is nowhere to send alerts: set an alert email address or a webhook"
	}
	if a.closed {
		return "the alerter has been closed"
	}
	now := msg.Time
	st := a.keys[msg.Key]
	if st != nil && now.Sub(st.sent) < alertEvery {
		st.held++
		return "the same alert was sent less than ten minutes ago"
	}
	if now.Sub(a.window) >= alertEvery {
		a.window, a.inWin = now, 0
	}
	if a.inWin >= maxAlertsPerWindow {
		return "too many alerts in ten minutes"
	}
	if len(a.queue) >= maxAlertQueue {
		return "too many alerts are waiting to be sent"
	}
	if st == nil {
		if len(a.keys) >= maxAlertKeys {
			for k, v := range a.keys {
				if now.Sub(v.sent) >= alertEvery {
					delete(a.keys, k)
				}
			}
			if len(a.keys) >= maxAlertKeys {
				return "too many different alerts in ten minutes"
			}
		}
		st = &keyState{}
		a.keys[msg.Key] = st
	}
	msg.Held = st.held
	st.sent, st.held = now, 0
	a.inWin++
	return ""
}

// work sends the waiting alerts one after another and returns when none
// are left.
func (a *Alerter) work() {
	for {
		a.mu.Lock()
		if len(a.queue) == 0 {
			a.working = false
			a.mu.Unlock()
			return
		}
		msg := a.queue[0]
		a.queue = a.queue[1:]
		a.mu.Unlock()
		a.deliver(msg)
		a.mu.Lock()
		a.pending--
		if a.pending == 0 {
			close(a.idle)
		}
		a.mu.Unlock()
	}
}

// deliver sends one alert to every place configured. A failure in one does
// not stop the other.
func (a *Alerter) deliver(msg AlertMessage) {
	defer func() {
		// A sender that panics must not take the process down.
		if v := recover(); v != nil {
			a.log.Error("alert delivery panicked", "key", msg.Key, "panic", fmt.Sprint(v))
		}
	}()
	if a.cfg.Email != "" {
		ctx, cancel := context.WithTimeout(context.Background(), alertSendTimeout)
		err := a.cfg.Sender.Send(ctx, a.email(msg))
		cancel()
		if err != nil {
			a.log.Error("alert email not sent", "key", msg.Key, "error", err.Error())
		}
	}
	if a.cfg.WebhookURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), alertSendTimeout)
		err := a.post(ctx, msg)
		cancel()
		if err != nil {
			a.log.Error("alert webhook not sent", "key", msg.Key, "error", err.Error())
		}
	}
}

// email writes an alert as a plain-text message.
func (a *Alerter) email(msg AlertMessage) mail.Message {
	subject := "[" + oneLine(a.cfg.SiteName) + "] " + msg.Title
	if len(subject) > 250 {
		subject = tidy(subject, 247)
	}
	var b strings.Builder
	b.WriteString(msg.Title + "\n\n")
	if msg.Detail != "" {
		b.WriteString(msg.Detail + "\n\n")
	}
	fmt.Fprintf(&b, "Site: %s\nAlert: %s\nTime: %s\n", a.cfg.SiteName, msg.Key, msg.Time.Format(time.RFC3339))
	if msg.Held > 0 {
		fmt.Fprintf(&b, "\n%d more of this alert were held back since the last one that was sent.\n", msg.Held)
	}
	b.WriteString("\nThe same alert is sent at most once in ten minutes.\n")
	return mail.Message{To: a.cfg.Email, Subject: subject, Text: b.String()}
}

// The headers a webhook delivery is signed with.
const (
	// AlertTimestampHeader carries the time the delivery was signed, in
	// seconds since 1970.
	AlertTimestampHeader = "Keel-Alert-Timestamp"
	// AlertSignatureHeader carries "v1=" and the signature in hex.
	AlertSignatureHeader = "Keel-Alert-Signature"
)

// alertTolerance is how far a delivery's timestamp may be from the
// receiver's clock.
const alertTolerance = 5 * time.Minute

// alertMAC computes the signature of a delivery: HMAC-SHA256, keyed with
// the secret, over the timestamp, a full stop, and the body.
func alertMAC(secret config.Secret, timestamp string, body []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret.Reveal()))
	mac.Write([]byte(timestamp))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return mac.Sum(nil)
}

// signAlert sets the two signature headers for body.
func signAlert(h http.Header, secret config.Secret, body []byte, now time.Time) {
	ts := strconv.FormatInt(now.Unix(), 10)
	h.Set(AlertTimestampHeader, ts)
	h.Set(AlertSignatureHeader, "v1="+hex.EncodeToString(alertMAC(secret, ts, body)))
}

// VerifyAlert checks that a webhook delivery came from a site that knows
// secret and is fresh. A receiver calls it with the request's headers and
// its exact body, before parsing the body.
//
// Each delivery is a POST with Content-Type application/json and two
// headers:
//
//	Keel-Alert-Timestamp: 1800000000
//	Keel-Alert-Signature: v1=<hex>
//
// The signature is HMAC-SHA256, keyed with the secret, over the timestamp
// as written, one full stop, and the body's bytes. A receiver in another
// language computes the same value, compares it with the header in constant
// time, and refuses a timestamp more than five minutes from its own clock,
// which stops an old delivery from being sent again.
func VerifyAlert(secret config.Secret, h http.Header, body []byte, now time.Time) error {
	if secret == "" {
		return errors.New("ops: no webhook secret to check the alert with")
	}
	ts := h.Get(AlertTimestampHeader)
	sig, ok := strings.CutPrefix(h.Get(AlertSignatureHeader), "v1=")
	if ts == "" || !ok {
		return errors.New("ops: the alert is not signed")
	}
	got, err := hex.DecodeString(sig)
	if err != nil || !hmac.Equal(got, alertMAC(secret, ts, body)) {
		return errors.New("ops: the alert's signature is wrong")
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return errors.New("ops: the alert's timestamp is not a number")
	}
	if d := now.Sub(time.Unix(sec, 0)); d > alertTolerance || d < -alertTolerance {
		return errors.New("ops: the alert's timestamp is too far from now")
	}
	return nil
}

// post sends one alert to the webhook. Its errors never repeat the
// address, which can hold a token.
func (a *Alerter) post(ctx context.Context, msg AlertMessage) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("the webhook request could not be built")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "keel-ops")
	signAlert(req.Header, a.cfg.WebhookSecret, body, a.now())
	res, err := a.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("reaching the webhook: %w", err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("the webhook answered %d", res.StatusCode)
	}
	return nil
}

// wait blocks until every accepted alert has been delivered or ctx ends.
func (a *Alerter) wait(ctx context.Context) error {
	a.mu.Lock()
	idle := a.idle
	a.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return errors.New("ops: some alerts were not sent in time")
	}
}

// Close waits for the alerts that are on their way, until ctx is done.
// Call it during shutdown. Alerts raised afterwards are only logged.
func (a *Alerter) Close(ctx context.Context) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	return a.wait(ctx)
}

// route names the route a request was matched to, or "" when that is not
// known. It never returns the path the visitor asked for.
func (a *Alerter) route(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	if a.cfg.Route != nil {
		return a.cfg.Route(r)
	}
	return ""
}

// Panic raises an alert for a panic in a handler. It is the hook
// web.RecoverWith takes:
//
//	web.RecoverWith(log, alerter.Panic)
//
// The alert names the route's pattern, not the path that was asked for,
// and carries the request ID, so the full log line can be found, and the
// stack. It holds nothing the visitor sent: no path, query string, header,
// cookie or body. The panic's own message is included only when the Go
// runtime wrote it (a nil pointer, an index out of range); for any other
// value only its type is sent, because the code that panicked may have put
// anything into it. Panics are held back per route.
func (a *Alerter) Panic(r *http.Request, recovered any) {
	if a == nil {
		return
	}
	where := a.route(r)
	title := "Panic in " + where
	if where == "" {
		where = "a route that is not known"
		title = "Panic in a handler"
	}
	what := fmt.Sprintf("a value of type %T (see the log for the value)", recovered)
	if re, ok := recovered.(runtime.Error); ok {
		what = re.Error()
	}
	var b strings.Builder
	b.WriteString("A handler panicked. The visitor was shown the error page.\n\n")
	fmt.Fprintf(&b, "Route: %s\n", where)
	if id := web.RequestIDFrom(r.Context()); id != "" {
		fmt.Fprintf(&b, "Request ID: %s\n", id)
	}
	fmt.Fprintf(&b, "Panic: %s\n\nStack:\n%s", what, panicStack())
	a.Alert(r.Context(), "panic:"+a.route(r), title, b.String())
}

// panicStack returns the stack of the panic being recovered, from the
// frame that panicked down, shortened to fit an alert. It holds function
// names, files and line numbers, never the values of arguments.
func panicStack() string {
	stack := string(debug.Stack())
	// Everything above "panic(" is this hook and the recovery around it.
	if i := strings.Index(stack, "\npanic("); i >= 0 {
		stack = stack[i+1:]
	}
	if len(stack) > 2500 {
		stack = stack[:2500]
		if i := strings.LastIndexByte(stack, '\n'); i > 0 {
			stack = stack[:i]
		}
		stack += "\n(shortened)"
	}
	return stack
}

// JobGivenUp raises an alert for a background job that failed for the last
// time and will not be tried again. kind is the job's kind, id its row,
// attempts how often it was tried, and reason the last error. Alerts are
// held back per kind.
func (a *Alerter) JobGivenUp(kind string, id int64, attempts int, reason string) {
	if a == nil {
		return
	}
	detail := fmt.Sprintf("The job %q (id %d) failed %d times and will not be tried again.\n\nLast error: %s",
		kind, id, attempts, tidy(reason, 500))
	a.Alert(context.Background(), "job:"+kind, "Job given up: "+kind, detail)
}

// BackupMissed raises an alert that the newest good database backup is too
// old. age is how long ago it finished; zero or less means there is no good
// backup at all. See CheckBackupAge.
func (a *Alerter) BackupMissed(age time.Duration) {
	if a == nil {
		return
	}
	if age <= 0 {
		a.Alert(context.Background(), "backup-missed", "There is no good database backup",
			"No backup of the database has succeeded yet. Check the backup job and its log.")
		return
	}
	hours := int(age.Hours())
	title := fmt.Sprintf("No good database backup for %d hours", hours)
	if days := hours / 24; days >= 2 {
		title = fmt.Sprintf("No good database backup for %d days", days)
	}
	detail := fmt.Sprintf("The newest good backup of the database finished %d hours ago. Check the backup job and its log.", hours)
	a.Alert(context.Background(), "backup-missed", title, detail)
}

// CheckBackupAge raises the missed-backup alert when the newest good backup
// is older than max, or when there is none. Run it on a schedule, a little
// less often than backups are made: with a daily backup, a max of 26 hours
// checked every hour works. The error is only for a database that could
// not be read.
func CheckBackupAge(ctx context.Context, b *Backups, a *Alerter, max time.Duration) error {
	age, err := b.Age(ctx)
	if errors.Is(err, ErrNoBackup) {
		a.BackupMissed(0)
		return nil
	}
	if err != nil {
		return err
	}
	if age > max {
		a.BackupMissed(age)
	}
	return nil
}
