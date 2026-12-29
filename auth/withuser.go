package auth

import "context"

// WithUser returns ctx with u as the current account, so that CurrentUser
// returns u. It is for ways of proving who is asking that are not a session
// cookie, such as the access tokens of package api: handlers written for the
// HTML site then work unchanged.
//
// The returned context has no session, even when ctx had one: CurrentSession
// returns nil. A request that proved itself some other way must never be
// treated as a browser session, and anything that needs a recent login is
// therefore refused for it.
func WithUser(ctx context.Context, u *User) context.Context {
	return context.WithValue(context.WithValue(ctx, userKey{}, u), sessionKeyCtx{}, (*Session)(nil))
}
