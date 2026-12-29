package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/authweb"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/kredis"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/web"
)

// nowhere is a mail sender that sends nothing.
type nowhere struct{}

func (nowhere) Send(context.Context, mail.Message) error { return nil }

// safeBuffer is a log sink that is safe to write from several requests.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

const password = "correct horse battery"

// harness is a database with auth's and api's tables, an auth service and a
// token service that share one clock, and a record of everything logged.
type harness struct {
	t       *testing.T
	pool    *pgxpool.Pool
	redis   *kredis.Client
	limiter *ratelimit.Limiter
	auth    *auth.Service
	tokens  *Service
	now     *time.Time
	logged  *safeBuffer
	log     *slog.Logger
}

func newHarness(t *testing.T, change ...func(*Options)) *harness {
	t.Helper()
	return newHarnessWith(t, nil, change...)
}

// newHarnessWith is newHarness with the tables of more packages.
func newHarnessWith(t *testing.T, more []db.Source, change ...func(*Options)) *harness {
	t.Helper()
	pool := keeltest.NewDB(t, append([]db.Source{auth.Migrations, Migrations}, more...)...)
	r := keeltest.NewRedis(t)
	now := time.Now().UTC().Truncate(time.Second)
	h := &harness{t: t, pool: pool, redis: r, limiter: ratelimit.New(r), now: &now, logged: &safeBuffer{}}
	h.log = slog.New(slog.NewTextHandler(h.logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	clock := func() time.Time { return *h.now }
	siteURL, _ := url.Parse("https://example.com")
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	h.auth = auth.New(pool, r, h.limiter, authweb.NewNotifier(nowhere{}, web.SiteConfig{URL: siteURL}, "Test Site", quiet), quiet, auth.Options{
		Password: auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2},
		Insecure: true,
		Now:      clock,
	})
	o := Options{
		Scopes: []Scope{
			{Name: "files:read", Description: "See your files"},
			{Name: "files:write", Description: "Add and remove files"},
			{Name: "profile", Description: "See your email address"},
		},
		Now: clock,
	}
	for _, ch := range change {
		ch(&o)
	}
	h.tokens = New(pool, h.log, o)
	return h
}

// user creates an account.
func (h *harness) user(email string) *auth.User {
	h.t.Helper()
	u, err := h.auth.CreateVerifiedUser(context.Background(), email, password, auth.RoleUser)
	if err != nil {
		h.t.Fatal(err)
	}
	return u
}

// token creates a token for an account and returns the token itself.
func (h *harness) token(userID int64, scopes ...string) (string, *Token) {
	h.t.Helper()
	secret, tok, err := h.tokens.Create(context.Background(), userID, "test token", scopes, time.Time{})
	if err != nil {
		h.t.Fatal(err)
	}
	return secret.Reveal(), tok
}

// advance moves the shared clock forward.
func (h *harness) advance(d time.Duration) { *h.now = h.now.Add(d) }

// answer is what a test request got back.
type answer struct {
	status int
	header http.Header
	body   string
	// Error is the decoded error, when the body has one.
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// call sends one request to handler. headers are name, value pairs.
func call(t *testing.T, handler http.Handler, method, path, body string, headers ...string) answer {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Add(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	res := rec.Result()
	raw, _ := io.ReadAll(res.Body)
	a := answer{status: res.StatusCode, header: res.Header, body: string(raw)}
	if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(raw, &a); err != nil {
			t.Fatalf("%s %s answered %d with a body that is not JSON: %.300s", method, path, res.StatusCode, raw)
		}
	}
	return a
}

// bearer returns the header pair that carries a token.
func bearer(token string) []string { return []string{"Authorization", "Bearer " + token} }

// testHandler is whoami as a handler.
var testHandler = http.HandlerFunc(whoami)

// whoami answers with what the middleware put in the context.
func whoami(w http.ResponseWriter, r *http.Request) {
	u := auth.CurrentUser(r.Context())
	tok := TokenFrom(r.Context())
	out := map[string]any{"session": auth.CurrentSession(r.Context()) != nil}
	if u != nil {
		out["user"] = u.ID
		out["email"] = u.Email
		out["role"] = string(u.Role)
	}
	if tok != nil {
		out["token"] = tok.ID
		out["scopes"] = tok.Scopes
	}
	JSON(w, http.StatusOK, out)
}
