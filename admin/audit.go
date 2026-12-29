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
		plain := func(ok bool, problem string) {
			rest := strings.Trim(strings.TrimPrefix(r.URL.Path, a.c.Path), "/")
			section, sub, _ := strings.Cut(rest, "/")
			e := Entry{Section: section, Action: strings.ToLower(r.Method), Target: sub, OK: ok, Error: problem}
			a.write(r, e)
		}
		// A handler that panics has still done whatever it did before the
		// panic. Its line is written, as failed, and the panic carries on
		// to the site's recovery.
		defer func() {
			if p := recover(); p != nil {
				if !state.recorded {
					plain(false, "the handler stopped with a panic")
				}
				panic(p)
			}
		}()
		next.ServeHTTP(sw, r)
		if state.recorded {
			return
		}
		problem := state.reason
		if sw.status >= 400 && problem == "" {
			problem = http.StatusText(sw.status)
		}
		plain(sw.status < 400 && !state.failed, problem)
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
	// An audit line that the database refuses is an action with no record.
	// Text from a request (a reason, an id from the address) can hold bytes
	// Postgres will not store, so everything is made storable first.
	e.Section, e.Action, e.Target, e.Error = storable(e.Section, 100), storable(e.Action, 100), storable(e.Target, 500), storable(e.Error, 500)
	detail := []byte("{}")
	if e.Detail != nil {
		if raw, err := json.Marshal(storableValue(e.Detail)); err == nil {
			detail = raw
		}
	}
	// The request may have been cancelled by now; the record still matters.
	ctx := context.WithoutCancel(r.Context())
	if _, err := a.c.Pool.Exec(ctx, `
		insert into keel.admin_audit (actor_id, actor_email, section, action, target, detail, ip, ok, error, created_at)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		actorID, storable(email, 320), e.Section, e.Action, e.Target, detail, web.ClientIPFrom(r.Context()), e.OK, e.Error, a.c.Now()); err != nil {
		a.c.Log.Error("admin: AN AUDIT LINE COULD NOT BE WRITTEN", "section", e.Section, "action", e.Action, "target", e.Target, "ok", e.OK, "error", err.Error())
	}
}

// storable makes text safe to store: valid UTF-8, no NUL, at most n
// characters.
func storable(s string, n int) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "?")
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// storableValue applies storable to every string inside an audit line's
// detail.
func storableValue(v any) any {
	switch x := v.(type) {
	case string:
		return storable(x, 2000)
	case []string:
		out := make([]string, len(x))
		for i, s := range x {
			out[i] = storable(s, 2000)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[storable(k, 100)] = storableValue(item)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(x))
		for k, item := range x {
			out[storable(k, 100)] = storable(item, 2000)
		}
		return out
	}
	return v
}
