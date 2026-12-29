package admin

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/web"
)

// "Use the site as this account" works with two cookies. The session
// cookie holds the separate, marked session auth makes for the member's
// account; a second cookie keeps the admin's own session safe meanwhile, so
// that stopping puts the admin back where they were. While acting, the
// admin is that member as far as the site can tell, except that the session
// is marked, lasts thirty minutes at most, and is refused by everything
// sensitive (see auth.Service.StartActing).

// returnCookie returns the name of the cookie that keeps the admin's own
// session while they act as someone else.
func (a *Admin) returnCookie() string {
	if a.c.Auth.CookiesSecure() {
		return "__Host-keel_admin_return"
	}
	return "keel_admin_return"
}

// actAs starts using the site as the account, and sends the admin to the
// site's front page as that account.
func (a *Admin) actAs(ctx context.Context, r *http.Request, ids []string, reason string) (string, error) {
	id, err := strconv.ParseInt(ids[0], 10, 64)
	if err != nil {
		return "", ErrNotFound
	}
	own := a.c.Auth.SessionToken(r)
	token, err := a.c.Auth.StartActing(ctx, own, id, reason, a.c.Auth.MetaFrom(r))
	if err != nil {
		return "", userError(err)
	}
	// The response writer travels in the context: Run has no other way to
	// set a cookie.
	w, _ := ctx.Value(writerKey{}).(http.ResponseWriter)
	if w == nil {
		return "", errors.New("admin: no response to set the acting cookies on")
	}
	http.SetCookie(w, &http.Cookie{
		Name: a.returnCookie(), Value: own, Path: "/", HttpOnly: true,
		Secure: a.c.Auth.CookiesSecure(), SameSite: http.SameSiteLaxMode, MaxAge: 45 * 60,
	})
	a.c.Auth.SetSession(w, token)
	return "You are now using the site as this account. Use \"Stop\" in the bar at the top to come back.", nil
}

// writerKey carries the response writer to actions that must set cookies.
type writerKey struct{}

// StopActingPath is where the "Stop" button of the acting bar posts,
// under the panel's path.
const StopActingPath = "/stop-acting"

// stopActing ends "use the site as this account": the member's marked
// session is ended, the admin's own session is put back, and the admin
// returns to the account's page in the panel. It is not behind the panel's
// guard, because the request arrives on the member's session; what it does
// is only ever "stop".
func (a *Admin) stopActing(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	session := auth.CurrentSession(r.Context())
	if session == nil || session.ActingAdmin == 0 {
		web.Error(w, r, http.StatusNotFound)
		return
	}
	target := session.UserID
	if err := a.c.Auth.StopActing(r.Context(), a.c.Auth.SessionToken(r), a.c.Auth.MetaFrom(r)); err != nil && !errors.Is(err, auth.ErrNoSession) {
		a.c.Log.Error("admin: an acting session could not be ended", "error", err.Error())
	}
	http.SetCookie(w, &http.Cookie{Name: a.returnCookie(), Value: "", Path: "/", HttpOnly: true, Secure: a.c.Auth.CookiesSecure(), SameSite: http.SameSiteLaxMode, MaxAge: -1})

	// Put the admin's own session back, if it is still theirs and alive.
	back := ""
	if c, err := r.Cookie(a.returnCookie()); err == nil {
		back = c.Value
	}
	own, user, err := a.c.Auth.Authenticate(r.Context(), back)
	if back == "" || err != nil || user == nil || own == nil || user.ID != session.ActingAdmin || user.Role != auth.RoleAdmin {
		a.c.Auth.ClearSession(w)
		http.Redirect(w, r, a.c.LoginPath, http.StatusSeeOther)
		return
	}
	a.c.Auth.SetSession(w, back)
	a.writeAs(r, &user.ID, user.Email, Entry{Section: "users", Action: "action:stop-acting", Target: strconv.FormatInt(target, 10), OK: true})
	http.Redirect(w, r, a.href("users", strconv.FormatInt(target, 10)), http.StatusSeeOther)
}

// ActingInfo says whether the request is an admin using the site as
// someone else, for the bar a site shows on every page while that is so.
type ActingInfo struct {
	// Active is true while an admin is acting as the logged-in account.
	Active bool
	// Email is the account being used.
	Email string
	// Reason is why, as the admin wrote it.
	Reason string
	// StopAction is where the bar's "Stop" form posts.
	StopAction string
}

// Acting returns what the acting bar needs for this request. A site calls
// it in its layout and shows ActingBar when Active is true, so the bar is
// on every page for as long as the admin is acting.
func (a *Admin) Acting(ctx context.Context) ActingInfo {
	session := auth.CurrentSession(ctx)
	user := auth.CurrentUser(ctx)
	if session == nil || user == nil || session.ActingAdmin == 0 {
		return ActingInfo{}
	}
	return ActingInfo{Active: true, Email: user.Email, Reason: session.ActingReason, StopAction: a.c.Path + StopActingPath}
}
