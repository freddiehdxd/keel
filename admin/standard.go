package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/internal/reports"
	"github.com/freddiehdxd/keel/jobs"
	"github.com/freddiehdxd/keel/mail/outbox"
	"github.com/freddiehdxd/keel/settings"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/ui"
)

// The headings the standard sections are listed under. A site can put its
// own sections under the same ones.
const (
	GroupPeople  = "People"
	GroupContent = "Content"
	GroupMoney   = "Money"
	GroupSystem  = "System"
)

// PaymentReports is implemented by *payments.Service. A nil service
// supplies no reports, even when passed through an interface.
type PaymentReports interface {
	PaymentReports() *reports.Set
}

// Standard names the parts of Keel a site uses, so the panel can add the
// section for each. A part left nil gets no section. Users, security events
// and the audit log are always added: every site has them.
type Standard struct {
	// Jobs adds the job queue: what is waiting, what failed, run it again.
	Jobs *jobs.Queue
	// Mail adds the email log.
	Mail *outbox.Outbox
	// Files adds uploads with their review queue.
	Files *storage.Service
	// Settings adds the settings page, with the settings listed in
	// Editable. Maintenance mode is always offered.
	Settings *settings.Store
	// Editable are the site's own settings an admin may change.
	Editable []Setting
	// Payments adds the payments and subscriptions sections, and revenue
	// to the dashboard.
	Payments PaymentReports
	// Dashboard adds the site's own numbers and charts to the front page.
	Dashboard func(ctx context.Context) ([]Stat, []ChartData, error)
	// DashboardView opts into a custom overview with period comparisons.
	// The default panel keeps its static 30-day report.
	DashboardView func(*http.Request, DashboardReport) templ.Component
}

// SettingKind says which control a setting gets on the settings page.
type SettingKind int

// The kinds of setting.
const (
	// SettingText is a line of text.
	SettingText SettingKind = iota
	// SettingSwitch is on or off.
	SettingSwitch
)

// Setting is one setting an admin may change on the settings page.
type Setting struct {
	// Key is the setting's key in the settings store: "site.name",
	// "feature.videos".
	Key string
	// Label is its name on the page.
	Label string
	// Hint says what it does.
	Hint string
	// Kind says which control it gets.
	Kind SettingKind
	// Default is what a text setting shows when it has never been set.
	Default string
}

// AddStandard adds the sections every site needs, and one for each part of
// Keel named in s. Call it before adding the site's own sections so the
// dashboard comes first.
func (a *Admin) AddStandard(s Standard) {
	var panel *reports.Set
	if s.Payments != nil {
		panel = s.Payments.PaymentReports()
	}
	a.AddPage(Page{Title: "Dashboard", View: func(r *http.Request) (templ.Component, error) {
		return a.dashboard(r, s, panel)
	}})
	a.addUsers()
	a.Add(a.securityEvents())
	if s.Files != nil {
		a.Add(a.uploads(s.Files))
	}
	if panel != nil {
		for _, section := range panel.Sections {
			a.Add(a.reportResource(section))
		}
	}
	if s.Jobs != nil {
		a.Add(a.jobs(s.Jobs))
	}
	if s.Mail != nil {
		a.Add(a.mailLog())
	}
	a.Add(a.auditLog())
	if s.Settings != nil {
		a.addSettings(s.Settings, s.Editable)
	}
}

// yesNo is the label colours of a yes/no column.
var yesNo = map[string]ui.BadgeKind{"yes": ui.BadgeSuccess, "no": ui.BadgeDanger}

// DashboardReport contains the same live numbers as the standard panel.
// Daily values are UTC, oldest first, with the preceding Days values followed
// by the current Days values. Revenue is net of refunds in minor units.
// Active accounts count distinct users per period, not the sum of daily logins.
type DashboardReport struct {
	Today                             time.Time
	Days                              int
	Signups, Active, Uploads, Revenue []int64
	ActiveTotal, PreviousActive       int64
	Currency                          string
	Accounts, Subscriptions           Stat
	Queues                            []Stat
	ExtraStats                        []Stat
	ExtraCharts                       []ChartData
}

// daily fills missing dates with zeros. All queries share one UTC boundary.
func (a *Admin) daily(ctx context.Context, d *DashboardReport, sql string, args ...any) ([]int64, error) {
	values := make([]int64, 2*d.Days)
	start := d.Today.AddDate(0, 0, 1-len(values))
	rows, err := a.c.Pool.Query(ctx, sql, append([]any{start}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var day time.Time
		var value int64
		if err := rows.Scan(&day, &value); err != nil {
			return nil, err
		}
		i := int(day.Sub(start) / (24 * time.Hour))
		if i >= 0 && i < len(values) {
			values[i] = value
		}
	}
	return values, rows.Err()
}

func (a *Admin) dashboard(r *http.Request, s Standard, panel *reports.Set) (templ.Component, error) {
	ctx := r.Context()
	d := DashboardReport{Today: a.c.Now().UTC().Truncate(24 * time.Hour), Days: 30}
	if s.DashboardView != nil {
		switch r.URL.Query().Get("days") {
		case "7":
			d.Days = 7
		case "90":
			d.Days = 90
		}
	}
	var users, suspended int
	if err := a.c.Pool.QueryRow(ctx, `select count(*), count(*) filter (where suspended_at is not null) from keel.users`).Scan(&users, &suspended); err != nil {
		return nil, err
	}
	d.Accounts = Stat{Label: "Accounts", Value: strconv.Itoa(users), Note: strconv.Itoa(suspended) + " suspended", Href: a.href("users")}
	var err error
	d.Signups, err = a.daily(ctx, &d, `select (created_at at time zone 'UTC')::date, count(*)
        from keel.users where created_at >= $1 group by 1`)
	if err != nil {
		return nil, err
	}
	d.Active, err = a.daily(ctx, &d, `select (created_at at time zone 'UTC')::date, count(distinct user_id)
        from keel.security_events where type='login' and created_at >= $1 group by 1`)
	if err != nil {
		return nil, err
	}
	start := d.Today.AddDate(0, 0, 1-d.Days)
	if err := a.c.Pool.QueryRow(ctx, `select count(distinct user_id) filter (where created_at >= $1),
        count(distinct user_id) filter (where created_at < $1) from keel.security_events
        where type='login' and created_at >= $2 and created_at < $3`,
		start, start.AddDate(0, 0, -d.Days), d.Today.AddDate(0, 0, 1)).Scan(&d.ActiveTotal, &d.PreviousActive); err != nil {
		return nil, err
	}
	if panel != nil {
		var count int
		if err := a.c.Pool.QueryRow(ctx, panel.CountSQL).Scan(&count); err != nil {
			return nil, err
		}
		d.Subscriptions = Stat{Label: panel.CountLabel, Value: strconv.Itoa(count), Href: a.href(panel.CountLink)}
		if err := a.c.Pool.QueryRow(ctx, panel.CurrencySQL).Scan(&d.Currency); err != nil {
			return nil, err
		}
		if d.Currency == "" {
			d.Revenue = make([]int64, 2*d.Days)
		} else {
			d.Revenue, err = a.daily(ctx, &d, panel.SeriesSQL, d.Currency)
			if err != nil {
				return nil, err
			}
		}
	}
	if s.Files != nil {
		d.Uploads, err = a.daily(ctx, &d, `select (created_at at time zone 'UTC')::date, count(*)
            from keel.files where status='ready' and created_at >= $1 group by 1`)
		if err != nil {
			return nil, err
		}
		var waiting int
		if err := a.c.Pool.QueryRow(ctx, `select count(*) from keel.files f
            where f.status='ready' and not exists (select 1 from keel.upload_reviews r where r.file_id=f.public_id)`).Scan(&waiting); err != nil {
			return nil, err
		}
		d.Queues = append(d.Queues, Stat{Label: "Uploads to review", Value: strconv.Itoa(waiting), Href: a.href("uploads") + "?review=waiting"})
	}
	if s.Jobs != nil {
		queues, err := s.Jobs.Stats(ctx)
		if err != nil {
			return nil, err
		}
		waiting, failed := 0, 0
		var oldest time.Duration
		for _, q := range queues {
			waiting, failed = waiting+q.Waiting, failed+q.Failed
			oldest = max(oldest, q.OldestWaiting)
		}
		note := ""
		if oldest > time.Minute {
			note = "oldest has waited " + oldest.Round(time.Minute).String()
		}
		d.Queues = append(d.Queues,
			Stat{Label: "Jobs waiting", Value: strconv.Itoa(waiting), Note: note, Href: a.href("jobs") + "?status=queued", Warn: oldest > 15*time.Minute},
			Stat{Label: "Jobs failed", Value: strconv.Itoa(failed), Href: a.href("jobs") + "?status=failed", Warn: failed > 0},
		)
	}
	if s.Mail != nil {
		var failed int
		if err := a.c.Pool.QueryRow(ctx,
			`select count(*) from keel.mail_log where status = 'failed' and created_at >= $1`,
			a.c.Now().AddDate(0, 0, -7)).Scan(&failed); err != nil {
			return nil, err
		}
		d.Queues = append(d.Queues, Stat{Label: "Emails not delivered", Value: strconv.Itoa(failed), Note: "last 7 days", Href: a.href("email") + "?status=failed", Warn: failed > 0})
	}
	if s.Dashboard != nil {
		d.ExtraStats, d.ExtraCharts, err = s.Dashboard(ctx)
		if err != nil {
			return nil, err
		}
	}
	if s.DashboardView != nil {
		return s.DashboardView(r, d), nil
	}
	return a.standardDashboard(d, panel), nil
}

// standardDashboard is the standalone, script-free 30-day panel.
func (a *Admin) standardDashboard(d DashboardReport, panel *reports.Set) templ.Component {
	chart := func(title string, values []int64, currency string) ChartData {
		c := ChartData{Title: title, Note: "in the last 30 days"}
		var total int64
		for i, v := range values[d.Days:] {
			day := d.Today.AddDate(0, 0, i+1-d.Days)
			c.Points = append(c.Points, Point{Label: day.Format("2 Jan"), Value: float64(v)})
			total += v
		}
		c.Total = strconv.FormatInt(total, 10)
		if currency != "" {
			c.Format = func(v float64) string { return panel.Format(int64(v), currency) }
			c.Total = panel.Format(total, currency)
		}
		return c
	}
	signups := chart("Sign-ups", d.Signups, "")
	active := chart("Accounts that logged in", d.Active, "")
	active.Total = strconv.FormatInt(d.ActiveTotal, 10)
	active.Note += ", per day"
	stats := []Stat{d.Accounts, {Label: signups.Title, Value: signups.Total, Note: "last 30 days"}, {Label: "Active accounts", Value: active.Total, Note: "logged in, last 30 days"}}
	charts := []ChartData{signups, active}
	if panel != nil {
		revenue := Stat{Label: panel.SeriesLabel, Value: "0", Note: "last 30 days"}
		if d.Currency != "" {
			money := chart(panel.SeriesLabel, d.Revenue, d.Currency)
			money.Note += ", " + panel.SeriesNote
			charts = append(charts, money)
			revenue.Value, revenue.Note, revenue.Href = money.Total, "last 30 days, "+panel.SeriesNote, a.href(panel.SeriesLink)
		}
		stats = append(stats, d.Subscriptions, revenue)
	}
	if d.Uploads != nil {
		charts = append(charts, chart("Uploads", d.Uploads, ""))
	}
	stats = append(stats, d.Queues...)
	return dashboardPage(append(stats, d.ExtraStats...), append(charts, d.ExtraCharts...))
}

// securityEvents is the security event log: logins, failed logins,
// password and email changes.
func (a *Admin) securityEvents() Resource {
	types := []string{
		"login", "login_failed", "login_refused_suspended", "logout", "signup_requested", "signup_verified",
		"password_changed", "password_reset_requested", "password_reset_completed",
		"email_change_requested", "email_changed", "identity_confirmed", "identity_confirm_failed",
		"session_ended", "sessions_ended", "google_linked", "google_link_refused", "account_deleted",
		"twofactor_enabled", "twofactor_disabled", "twofactor_failed", "recovery_code_used", "recovery_codes_regenerated",
	}
	options := make([]ui.Option, len(types))
	for i, t := range types {
		options[i] = ui.Option{Value: t, Label: t}
	}
	return Resource{
		Slug: "security-events", Title: "Security events", Group: GroupPeople,
		Intro:      "Logins, failed logins and changes to accounts. Rows outlive the account they are about.",
		Searchable: true,
		Columns: []Column{
			{Key: "at", Label: "When", Kind: CellTime, Sort: true},
			{Key: "type", Label: "Event", Kind: CellCode},
			{Key: "account", Label: "Account"},
			{Key: "ip", Label: "Address", Kind: CellCode},
			{Key: "agent", Label: "Browser"},
		},
		Filters: []Filter{{Key: "type", Label: "Event", Options: options}},
		List: SQL(a.c.Pool, Table{
			From: "keel.security_events e left join keel.users u on u.id = e.user_id",
			ID:   "e.id",
			Columns: map[string]string{
				"at": TimeExpr("e.created_at"), "type": "e.type", "account": "coalesce(u.email, '')",
				"ip": "e.ip", "agent": "e.user_agent",
			},
			Search:  []string{"u.email", "e.ip", "e.type"},
			Filters: map[string]string{"type": "e.type"},
			Sorts:   map[string]string{"at": "e.created_at"},
		}),
		Empty: "Nothing has happened yet.",
	}
}

// auditLog is the record of what admins did in the panel.
func (a *Admin) auditLog() Resource {
	return Resource{
		Slug: "audit", Title: "Audit log", Group: GroupSystem,
		Intro:      "Everything changed through this panel: who did it, to what, and whether it worked.",
		Searchable: true,
		Columns: []Column{
			{Key: "at", Label: "When", Kind: CellTime, Sort: true},
			{Key: "actor", Label: "Admin"},
			{Key: "section", Label: "Section"},
			{Key: "action", Label: "Action", Kind: CellCode},
			{Key: "target", Label: "On", Kind: CellCode},
			{Key: "ok", Label: "Worked", Kind: CellBadge, Badges: yesNo},
			{Key: "error", Label: "Problem"},
		},
		Filters: []Filter{{Key: "ok", Label: "Worked", Options: []ui.Option{{Value: "yes", Label: "Yes"}, {Value: "no", Label: "No"}}}},
		List: SQL(a.c.Pool, Table{
			From: "keel.admin_audit a",
			ID:   "a.id",
			Columns: map[string]string{
				"at": TimeExpr("a.created_at"), "actor": "a.actor_email", "section": "a.section", "action": "a.action",
				"target": "a.target", "ok": "case when a.ok then 'yes' else 'no' end", "error": "a.error",
			},
			Search:     []string{"a.actor_email", "a.section", "a.action", "a.target"},
			Conditions: map[string]map[string]string{"ok": {"yes": "a.ok", "no": "not a.ok"}},
			Sorts:      map[string]string{"at": "a.created_at"},
		}),
		Empty: "Nothing has been changed through the panel yet.",
	}
}

// mailLog is the record of email sent: to whom, the subject and how it
// went. The text of a message is never kept.
func (a *Admin) mailLog() Resource {
	return Resource{
		Slug: "email", Title: "Email log", Group: GroupSystem,
		Intro:      "Every email the site sent or tried to send. The text of a message is never kept.",
		Searchable: true,
		Columns: []Column{
			{Key: "at", Label: "Written", Kind: CellTime, Sort: true},
			{Key: "to", Label: "To"},
			{Key: "subject", Label: "Subject"},
			{Key: "status", Label: "Status", Kind: CellBadge, Badges: map[string]ui.BadgeKind{
				"sent": ui.BadgeSuccess, "failed": ui.BadgeDanger, "queued": ui.BadgeNotice}},
			{Key: "attempts", Label: "Tries"},
			{Key: "error", Label: "Problem"},
		},
		Filters: []Filter{{Key: "status", Label: "Status", Options: []ui.Option{
			{Value: "queued", Label: "Waiting"}, {Value: "sent", Label: "Sent"}, {Value: "failed", Label: "Failed"}}}},
		List: SQL(a.c.Pool, Table{
			From: "keel.mail_log m",
			ID:   "m.id",
			Columns: map[string]string{
				"at": TimeExpr("m.created_at"), "to": "m.to_addr", "subject": "m.subject", "status": "m.status",
				"attempts": "m.attempts", "error": "m.error",
			},
			Search:  []string{"m.to_addr", "m.subject"},
			Filters: map[string]string{"status": "m.status"},
			Sorts:   map[string]string{"at": "m.created_at"},
		}),
		Empty: "No email has been sent yet.",
	}
}

// jobBadges is the label colours of a job's status.
var jobBadges = map[string]ui.BadgeKind{
	"done": ui.BadgeSuccess, "failed": ui.BadgeDanger, "running": ui.BadgeNotice, "queued": ui.BadgeNeutral,
}

// jobs is the job queue: what is waiting, running, done and failed, with
// "run again" for a job that was given up.
func (a *Admin) jobs(q *jobs.Queue) Resource {
	return Resource{
		Slug: "jobs", Title: "Jobs", Group: GroupSystem,
		Intro: "Background work. A job that failed its last attempt stays here until it is run again or removed.",
		Columns: []Column{
			{Key: "kind", Label: "Kind", Kind: CellCode},
			{Key: "status", Label: "Status", Kind: CellBadge, Badges: jobBadges},
			{Key: "queue", Label: "Queue"},
			{Key: "tries", Label: "Tries"},
			{Key: "run", Label: "Due", Kind: CellTime},
			{Key: "error", Label: "Last problem"},
		},
		Filters: []Filter{{Key: "status", Label: "Status", Options: []ui.Option{
			{Value: "queued", Label: "Waiting"}, {Value: "running", Label: "Running"},
			{Value: "failed", Label: "Failed"}, {Value: "done", Label: "Done"}}}},
		List: func(ctx context.Context, query Query) (Result, error) {
			list, total, err := q.List(ctx, jobs.Filter{Status: jobs.Status(query.Filters["status"]), Limit: query.Limit, Offset: query.Offset})
			if err != nil {
				return Result{}, err
			}
			res := Result{Total: total}
			for _, j := range list {
				res.Rows = append(res.Rows, Row{ID: strconv.FormatInt(j.ID, 10), Cells: map[string]string{
					"kind": j.Kind, "status": string(j.Status), "queue": j.Queue,
					"tries": strconv.Itoa(j.Attempts) + " of " + strconv.Itoa(j.MaxAttempts),
					"run":   j.RunAt.UTC().Format(time.RFC3339), "error": j.LastError,
				}})
			}
			return res, nil
		},
		Get: func(ctx context.Context, id string) (Record, error) {
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				return Record{}, ErrNotFound
			}
			j, err := q.Get(ctx, n)
			if errors.Is(err, jobs.ErrNotFound) {
				return Record{}, ErrNotFound
			}
			if err != nil {
				return Record{}, err
			}
			payload := prettyJSON(j.Payload)
			if j.Forget {
				// Private by the kind's own word: never shown, even while
				// the job still holds it.
				payload = "Not shown: this kind of job holds private details, which are wiped when it ends."
			}
			rec := Record{
				ID: id, Title: j.Kind + " #" + id,
				Details: []Detail{
					{Label: "Status", Value: string(j.Status), Kind: CellBadge, Badge: jobBadges[string(j.Status)]},
					{Label: "Queue", Value: j.Queue},
					{Label: "Tries", Value: strconv.Itoa(j.Attempts) + " of " + strconv.Itoa(j.MaxAttempts)},
					{Label: "Written", Value: j.CreatedAt.UTC().Format(time.RFC3339), Kind: CellTime},
					{Label: "Due", Value: j.RunAt.UTC().Format(time.RFC3339), Kind: CellTime},
					{Label: "Last problem", Value: j.LastError},
					{Label: "Details", Value: payload, Kind: CellCode},
				},
			}
			if !j.FinishedAt.IsZero() {
				rec.Details = append(rec.Details, Detail{Label: "Ended", Value: j.FinishedAt.UTC().Format(time.RFC3339), Kind: CellTime})
			}
			if j.Status != jobs.Failed || j.Forget {
				rec.Without = append(rec.Without, "retry")
			}
			if j.Status == jobs.Running {
				rec.Without = append(rec.Without, "discard")
			}
			return rec, nil
		},
		Actions: []Action{
			{Key: "retry", Label: "Run again", Bulk: true, Run: func(ctx context.Context, _ *http.Request, ids []string, _ string) (string, error) {
				done, err := eachJob(ctx, ids, q.Retry)
				return strconv.Itoa(done) + " put back in the queue.", err
			}},
			{Key: "discard", Label: "Remove", Danger: true, Bulk: true, Confirm: "Remove this job? It will not be run.",
				Run: func(ctx context.Context, _ *http.Request, ids []string, _ string) (string, error) {
					done, err := eachJob(ctx, ids, q.Discard)
					return strconv.Itoa(done) + " removed.", err
				}},
		},
		Header: func(ctx context.Context) (templ.Component, error) {
			queues, err := q.Stats(ctx)
			if err != nil {
				return nil, err
			}
			var stats []Stat
			for _, s := range queues {
				note := strconv.Itoa(s.Running) + " running, " + strconv.Itoa(s.Failed) + " failed"
				if s.OldestWaiting > time.Minute {
					note += ", oldest has waited " + s.OldestWaiting.Round(time.Minute).String()
				}
				stats = append(stats, Stat{Label: "Queue: " + s.Queue, Value: strconv.Itoa(s.Waiting) + " waiting", Note: note, Warn: s.OldestWaiting > 15*time.Minute})
			}
			if len(stats) == 0 {
				return templ.NopComponent, nil
			}
			return Stats(stats), nil
		},
		Empty: "No jobs have been written yet.",
	}
}

// eachJob applies fn to every id and says how many worked. Ids that are not
// numbers, or that fn refuses with one of the queue's own reasons, are told
// to the admin in words.
func eachJob(ctx context.Context, ids []string, fn func(context.Context, int64) error) (int, error) {
	done := 0
	var refused error
	for _, id := range ids {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return done, ErrNotFound
		}
		switch err := fn(ctx, n); {
		case err == nil:
			done++
		case errors.Is(err, jobs.ErrNotFound) && len(ids) == 1:
			return done, ErrNotFound
		case errors.Is(err, jobs.ErrNotFound):
			// Gone since the page was loaded; nothing to do.
		case errors.Is(err, jobs.ErrNotFailed):
			refused = Say("only a job that was given up can be run again.")
		case errors.Is(err, jobs.ErrForgotten):
			refused = Say("this job's details were wiped when it ended, so it cannot be run again.")
		case errors.Is(err, jobs.ErrRunning):
			refused = Say("a job that is running cannot be removed.")
		default:
			return done, err
		}
	}
	if done == 0 && refused != nil {
		return 0, refused
	}
	return done, nil
}

// prettyJSON indents JSON for reading.
func prettyJSON(raw []byte) string {
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return string(raw)
	}
	return out.String()
}

// uploads is every stored file, with a review queue: a reviewer looks at
// what has not been looked at, and approves or removes it.
func (a *Admin) uploads(files *storage.Service) Resource {
	t := Table{
		From: `keel.files f
			left join keel.upload_reviews r on r.file_id = f.public_id
			left join keel.users u on u.id = f.owner_id`,
		ID: "f.public_id",
		Columns: map[string]string{
			"name": "f.name", "kind": "f.kind", "type": "f.content_type", "size": "pg_size_pretty(f.size)",
			"owner": "coalesce(u.email, '')", "review": "coalesce(r.status, 'waiting')", "at": TimeExpr("f.created_at"),
		},
		Search: []string{"f.name", "u.email", "f.kind"},
		Conditions: map[string]map[string]string{"review": {
			"waiting": "r.file_id is null", "approved": "r.status = 'approved'",
		}},
		Sorts: map[string]string{"at": "f.created_at", "size": "f.size"},
		Where: "f.status = 'ready'",
		Order: "f.created_at desc, f.id desc",
	}
	badges := map[string]ui.BadgeKind{"waiting": ui.BadgeWarning, "approved": ui.BadgeSuccess}
	columns := []Column{
		{Key: "name", Label: "File"},
		{Key: "kind", Label: "Kind"},
		{Key: "type", Label: "Type", Kind: CellCode},
		{Key: "size", Label: "Size", Sort: true},
		{Key: "owner", Label: "Uploaded by"},
		{Key: "review", Label: "Review", Kind: CellBadge, Badges: badges},
		{Key: "at", Label: "Uploaded", Kind: CellTime, Sort: true},
	}
	load := SQLRecord(a.c.Pool, t, "name", columns[1:]...)
	review := func(ctx context.Context, r *http.Request, ids []string, status string) error {
		var by *int64
		if u := Actor(ctx); u != nil {
			by = &u.ID
		}
		_, err := a.c.Pool.Exec(ctx, `
			insert into keel.upload_reviews (file_id, status, reviewed_by, reviewed_at)
			select id, $2, $3, $4 from unnest($1::text[]) as id
			on conflict (file_id) do update set status = excluded.status, reviewed_by = excluded.reviewed_by, reviewed_at = excluded.reviewed_at`,
			ids, status, by, a.c.Now())
		return err
	}
	return Resource{
		Slug: "uploads", Title: "Uploads", Group: GroupContent,
		Intro:      "Every file members have uploaded. New ones wait here until someone has looked at them.",
		Searchable: true,
		Columns:    columns,
		Filters: []Filter{{Key: "review", Label: "Review", Options: []ui.Option{
			{Value: "waiting", Label: "Waiting for review"}, {Value: "approved", Label: "Approved"}}}},
		List: SQL(a.c.Pool, t),
		Get: func(ctx context.Context, id string) (Record, error) {
			rec, err := load(ctx, id)
			if err != nil {
				return rec, err
			}
			f, err := files.File(ctx, id)
			if errors.Is(err, storage.ErrNotFound) {
				return rec, ErrNotFound
			}
			if err != nil {
				return rec, err
			}
			rec.Panels = append(rec.Panels, filePreview(previewOf(files, f)))
			if rec.Values["review"] == "approved" {
				rec.Without = append(rec.Without, "approve")
			}
			return rec, nil
		},
		Actions: []Action{
			{Key: "approve", Label: "Approve", Bulk: true, Run: func(ctx context.Context, r *http.Request, ids []string, _ string) (string, error) {
				return strconv.Itoa(len(ids)) + " approved.", review(ctx, r, ids, "approved")
			}},
			{Key: "remove", Label: "Remove the file", Danger: true, Bulk: true,
				Confirm: "Remove this file for good? Its owner loses it and this cannot be undone.",
				Run: func(ctx context.Context, r *http.Request, ids []string, _ string) (string, error) {
					removed := 0
					for _, id := range ids {
						err := files.Delete(ctx, id)
						if errors.Is(err, storage.ErrNotFound) {
							if len(ids) == 1 {
								return "", ErrNotFound
							}
							continue
						}
						if err != nil {
							// Already gone from every list; storage is
							// cleaned up by the next cleanup pass.
							a.c.Log.Warn("admin: a removed upload's objects could not be deleted yet", "error", err.Error())
						}
						removed++
					}
					if err := review(ctx, r, ids, "removed"); err != nil {
						return "", err
					}
					return strconv.Itoa(removed) + " removed.", nil
				}},
		},
		Empty: "Nothing has been uploaded yet.",
	}
}

// preview is what the upload's detail page shows of the file itself.
type preview struct {
	// Image, Video and Link are signed links that last a few minutes; at
	// most one of Image and Video is set.
	Image, Video, Poster, Link string
	Name                       string
}

// previewOf makes short-lived links for looking at a file. They are made
// for the admin who opened the page and are not kept anywhere.
func previewOf(files *storage.Service, f *storage.File) preview {
	p := preview{Name: f.Name}
	ttl := storage.URLOptions{TTL: 5 * time.Minute}
	variant := func(name string) string {
		link, _ := files.URL(f, storage.URLOptions{Variant: name, TTL: 5 * time.Minute})
		return link
	}
	original, _ := files.URL(f, ttl)
	p.Link, _ = files.URL(f, storage.URLOptions{Download: true, TTL: 5 * time.Minute})
	switch {
	case len(f.ContentType) > 6 && f.ContentType[:6] == "image/":
		p.Image = original
		if p.Image == "" && len(f.Variants) > 0 {
			// Only resized copies were kept: show the largest.
			best := f.Variants[0]
			for _, v := range f.Variants {
				if v.Width > best.Width {
					best = v
				}
			}
			p.Image = variant(best.Name)
		}
	case len(f.ContentType) > 6 && f.ContentType[:6] == "video/":
		p.Video, p.Poster = original, variant("poster")
		if play := variant("play"); play != "" {
			p.Video = play
		}
	}
	return p
}

// addSettings adds the settings page.
func (a *Admin) addSettings(store *settings.Store, editable []Setting) {
	all := append([]Setting{{
		Key: settings.MaintenanceKey, Label: "Maintenance mode", Kind: SettingSwitch,
		Hint: "While this is on, visitors see a \"back soon\" page. Admins, the login page and this panel keep working.",
	}}, editable...)
	a.AddPage(Page{
		Slug: "settings", Title: "Settings", Group: GroupSystem,
		View: func(r *http.Request) (templ.Component, error) {
			values := make(map[string]string, len(all))
			for _, s := range all {
				values[s.Key] = store.String(r.Context(), s.Key, s.Default)
			}
			return settingsPage(a.href("settings"), all, values), nil
		},
		Post: func(w http.ResponseWriter, r *http.Request) (string, error) {
			r.Body = http.MaxBytesReader(w, r.Body, maxForm)
			if err := r.ParseForm(); err != nil {
				return "", Say("the form could not be read.")
			}
			actor := Actor(r.Context())
			changed := 0
			for _, s := range all {
				value := r.PostForm.Get(s.Key)
				if s.Kind == SettingSwitch {
					if value == "true" {
						value = "true"
					} else {
						value = "false"
					}
				}
				old := store.String(r.Context(), s.Key, s.Default)
				if s.Kind == SettingSwitch && old == "" {
					old = "false"
				}
				if value == old {
					continue
				}
				err := store.Set(r.Context(), s.Key, value, actor.ID)
				entry := Entry{Section: "settings", Action: "set", Target: s.Key, Detail: map[string]any{"from": old, "to": value}, OK: err == nil}
				if err != nil {
					entry.Error = err.Error()
					a.Record(r, entry)
					if errors.Is(err, settings.ErrInvalid) {
						return "", Say(s.Label + " is too long or holds characters that cannot be stored.")
					}
					return "", err
				}
				a.Record(r, entry)
				changed++
			}
			if changed == 0 {
				a.Record(r, Entry{Section: "settings", Action: "set", OK: true, Detail: map[string]any{"changed": 0}})
				return "Nothing was changed.", nil
			}
			return "Settings saved.", nil
		},
	})
}
