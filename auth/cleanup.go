package auth

import (
	"context"
	"time"
)

// How long Cleanup keeps things.
const (
	// usedTokenKeep is how long a used or expired single-use link is kept
	// after it stopped working. It is useless by then; the week is only so
	// that a problem reported a few days later can still be looked into.
	usedTokenKeep = 7 * 24 * time.Hour
	// deviceKeep is how long a browser is remembered after its last login.
	// A browser forgotten this way gets a "new login" email next time.
	deviceKeep = 180 * 24 * time.Hour
	// defaultEventKeep is how long security events are kept when Cleanup is
	// not told otherwise.
	defaultEventKeep = 365 * 24 * time.Hour
)

// Cleanup removes account records that are no longer needed: single-use
// links a week after they were used or expired, browsers not seen for 180
// days, and security events older than keepEvents (zero means one year). It
// returns how many rows it removed. Run it once a day, for example as a
// scheduled job.
func (s *Service) Cleanup(ctx context.Context, keepEvents time.Duration) (int, error) {
	if keepEvents <= 0 {
		keepEvents = defaultEventKeep
	}
	now := s.now()
	removed := 0
	for _, step := range []struct {
		sql    string
		before time.Time
	}{
		{`delete from keel.auth_tokens where expires_at < $1 or used_at < $1`, now.Add(-usedTokenKeep)},
		{`delete from keel.devices where last_used_at < $1`, now.Add(-deviceKeep)},
		{`delete from keel.security_events where created_at < $1`, now.Add(-keepEvents)},
	} {
		tag, err := s.pool.Exec(ctx, step.sql, step.before)
		if err != nil {
			return removed, err
		}
		removed += int(tag.RowsAffected())
	}
	return removed, nil
}
