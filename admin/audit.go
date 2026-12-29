package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/web"
)

// Entry is one line of the audit log: what an admin did.
type Entry struct {
	// Section is the part of the panel: "users", "jobs", a site's own slug.
	Section string
	// Action is what was done: "update", "action:suspend", "export".
	Action string
	// Target is what it was done to: a row's id, or "" for the section.
	Target string
	// Detail is anything worth keeping about it. Never put a secret here.
	Detail map[string]any
	// OK is false when the action failed.
	OK bool
	// Error is why it failed, in words that hold no secret.
	Error string
}

// auditState travels with a request that changes something, so the panel
// can tell whether a handler wrote its own audit line.
type auditState struct {
	recorded bool
	failed   bool
	reason   string
}

type auditKey struct{}

// statusWriter remembers the status a handler answered with.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// audited makes sure a request that changes something leaves a line in the
// audit log. Handlers that know what they changed call Record; for any that
// do not, a plain line is written here, so nothing done through the panel
// goes unrecorded.
func (a *Admin) audited(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		state := &auditState{}
		r = r.WithContext(context.WithValue(r.Context(), auditKey{}, state))
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if state.recorded {
			return
		}
		rest := strings.Trim(strings.TrimPrefix(r.URL.Path, a.c.Path), "/")
		section, sub, _ := strings.Cut(rest, "/")
		e := Entry{Section: section, Action: strings.ToLower(r.Method), Target: sub, OK: sw.status < 400 && !state.failed, Error: state.reason}
		if sw.status >= 400 && e.Error == "" {
			e.Error = http.StatusText(sw.status)
		}
		a.write(r, e)
	})
}

// noteOutcome tells the plain audit line that the request failed.
func (a *Admin) noteOutcome(r *http.Request, ok bool, reason string) {
	if state, _ := r.Context().Value(auditKey{}).(*auditState); state != nil && !ok {
		state.failed, state.reason = true, reason
	}
}

// Record writes a line to the audit log for the admin making the request.
// The panel calls it for every update, action and export of a resource; a
// site's own page calls it from its Post to say what it changed.
func (a *Admin) Record(r *http.Request, e Entry) {
	if state, _ := r.Context().Value(auditKey{}).(*auditState); state != nil {
		state.recorded = true
	}
	a.write(r, e)
}

// write stores one audit line. A line that cannot be stored is logged
// loudly: the action has happened by then and cannot be taken back.
func (a *Admin) write(r *http.Request, e Entry) {
	var actorID *int64
	email := ""
	if u := auth.CurrentUser(r.Context()); u != nil {
		actorID, email = &u.ID, u.Email
	}
	a.writeAs(r, actorID, email, e)
}

// writeAs stores one audit line for a named admin.
func (a *Admin) writeAs(r *http.Request, actorID *int64, email string, e Entry) {
	detail := []byte("{}")
	if e.Detail != nil {
		if raw, err := json.Marshal(e.Detail); err == nil {
			detail = raw
		}
	}
	// The request may have been cancelled by now; the record still matters.
	ctx := context.WithoutCancel(r.Context())
	if _, err := a.c.Pool.Exec(ctx, `
		insert into keel.admin_audit (actor_id, actor_email, section, action, target, detail, ip, ok, error, created_at)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		actorID, email, e.Section, e.Action, e.Target, detail, web.ClientIPFrom(r.Context()), e.OK, cutText(e.Error, 500), a.c.Now()); err != nil {
		a.c.Log.Error("admin: AN AUDIT LINE COULD NOT BE WRITTEN", "section", e.Section, "action", e.Action, "target", e.Target, "ok", e.OK, "error", err.Error())
	}
}

// cutText shortens text to n bytes.
func cutText(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
