package payments

import (
	"context"
	"time"
)

// The stages of a reminder about access bought for a fixed time.
const (
	// ReminderWeek is sent when a week or less is left.
	ReminderWeek = "week"
	// ReminderDay is sent when a day or less is left.
	ReminderDay = "day"
	// ReminderEnded is sent once the access has ended.
	ReminderEnded = "ended"
)

// reminderRank orders the stages; a later stage is never followed by an
// earlier one.
var reminderRank = map[string]int{"": 0, ReminderWeek: 1, ReminderDay: 2, ReminderEnded: 3}

// Reminder says that access an account bought for a fixed time is about to
// end, or has just ended, and that the account has not been told yet.
type Reminder struct {
	// UserID is the account.
	UserID int64
	// Name is what the access grants, such as "pro".
	Name string
	// Plan is the first plan in the catalog that grants it; its ID is ""
	// when no plan does any more.
	Plan Plan
	// Stage is ReminderWeek, ReminderDay or ReminderEnded.
	Stage string
	// Expires is when the access ends, or ended.
	Expires time.Time
	// Email is the address the account last used at a checkout, or "".
	Email string
}

// Reminders returns the reminders that are due and marks each as sent, so a
// second call (or a second server) does not return it again. Run it once a
// day from a job and email what it returns.
//
// Only access bought for a fixed time is reminded about: a subscription
// renews by itself. An account is reminded when a week is left, when a day
// is left, and once when the access has ended, each at most once. Nothing is
// sent to an account that renewed early, that holds the same access in a
// way that lasts longer (a subscription, a one-time purchase, a grant), or
// whose access ended more than a week ago.
//
// A reminder is marked before it is returned. If the caller then fails to
// send it, it is not tried again: one missed reminder is better than the
// same email twice a day.
func (s *Service) Reminders(ctx context.Context) ([]Reminder, error) {
	now := s.now()
	rows, err := s.pool.Query(ctx, `
		with last as (
			-- The access bought last, per account and name: periods stack,
			-- so the latest end is the one that matters.
			select distinct on (user_id, name) id, user_id, name, expires_at, reminded
			from keel.entitlements
			where source = 'payment' and expires_at is not null
			order by user_id, name, expires_at desc, id desc
		)
		select l.id, l.user_id, l.name, l.expires_at, l.reminded,
			coalesce((select c.email from keel.payment_customers c
				where c.user_id = l.user_id and c.email <> '' order by c.updated_at desc limit 1), '')
		from last l
		where l.expires_at > $1::timestamptz - interval '7 days'
			and l.expires_at <= $1::timestamptz + interval '7 days'
			and not exists (
				select 1 from keel.entitlements o
				where o.user_id = l.user_id and o.name = l.name and o.id <> l.id
					and (o.expires_at is null or o.expires_at > l.expires_at))
			and not exists (select 1 from keel.payment_owners_gone g where g.user_id = l.user_id)
		order by l.id`, now)
	if err != nil {
		return nil, err
	}
	type due struct {
		id       int64
		reminded string
		r        Reminder
	}
	var found []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.r.UserID, &d.r.Name, &d.r.Expires, &d.reminded, &d.r.Email); err != nil {
			rows.Close()
			return nil, err
		}
		left := d.r.Expires.Sub(now)
		switch {
		case left <= 0:
			d.r.Stage = ReminderEnded
		case left <= 24*time.Hour:
			d.r.Stage = ReminderDay
		default:
			d.r.Stage = ReminderWeek
		}
		if reminderRank[d.r.Stage] > reminderRank[d.reminded] {
			found = append(found, d)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var out []Reminder
	for _, d := range found {
		// The update names the stage it replaces, so of two servers asking
		// together only one gets the reminder.
		tag, err := s.pool.Exec(ctx,
			`update keel.entitlements set reminded = $2, updated_at = $3 where id = $1 and reminded = $4`,
			d.id, d.r.Stage, now, d.reminded)
		if err != nil {
			return out, err
		}
		if tag.RowsAffected() != 1 {
			continue
		}
		for _, p := range s.plans {
			for _, grant := range p.Grants {
				if grant == d.r.Name && d.r.Plan.ID == "" {
					d.r.Plan = p
				}
			}
		}
		out = append(out, d.r)
	}
	return out, nil
}
