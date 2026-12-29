package site

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/a-h/templ"
	"github.com/freddiehdxd/keel/admin"
	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/i18n"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/web"
)

type project struct {
	ID, Name, Status string
	Updated          time.Time
}
type change struct {
	Action, Name string
	At           time.Time
}

func (a *App) dashboardError(w http.ResponseWriter, r *http.Request, err error) {
	a.Log.Error("workspace request failed", "error", err.Error())
	web.Error(w, r, http.StatusInternalServerError)
}

func (a *App) projectList(ctx context.Context, owner int64, limit, offset int) ([]project, error) {
	rows, err := a.Pool.Query(ctx, `select id::text,name,status,updated_at from projects
 where owner_id=$1 order by updated_at desc,id limit $2 offset $3`, owner, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[project])
}

// Project history and the current library share a timeline. Deleted files
// disappear from the feed and totals, including their names.
const timeline = `select e.action,p.name,e.occurred_at as at_time,0::bigint as bytes
 from project_events e join projects p on p.id=e.project_id where p.owner_id=$1
 union all
 select 'uploaded',name,coalesce(completed_at,created_at),size from keel.files
 where owner_id=$1 and status='ready' and kind in ($2,$3)`

func (a *App) changes(ctx context.Context, owner int64, limit, offset int) ([]change, error) {
	rows, err := a.Pool.Query(ctx, `select action,name,at_time from (`+timeline+`) events
 order by at_time desc,name,action limit $4 offset $5`, owner, KindFile, KindVideo, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[change])
}

const pageSize = 25

func workspacePage(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || n < 1 || n > 1000000 {
		return 1
	}
	return n
}

func (a *App) projects(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	owner := auth.CurrentUser(ctx).ID
	w.Header().Set("Cache-Control", "no-store")
	p := a.view(w, r, "Projects · "+Name, "")
	p.NoIndex = true
	q := r.URL.Query()
	if q.Has("new") || q.Has("edit") {
		item := project{Status: "active"}
		if q.Has("edit") {
			err := a.Pool.QueryRow(ctx, `select id::text,name,status from projects where owner_id=$1 and id::text=$2`, owner, q.Get("edit")).Scan(&item.ID, &item.Name, &item.Status)
			if errors.Is(err, pgx.ErrNoRows) {
				web.Error(w, r, 404)
				return
			}
			if err != nil {
				a.dashboardError(w, r, err)
				return
			}
		}
		a.show(w, r, p, projectForm(item, ""))
		return
	}
	n := workspacePage(r)
	items, err := a.projectList(ctx, owner, pageSize+1, (n-1)*pageSize)
	if err != nil {
		a.dashboardError(w, r, err)
		return
	}
	a.show(w, r, p, projectsPage(items, n))
}

func (a *App) activity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := a.view(w, r, "Activity · "+Name, "")
	p.NoIndex = true
	n := workspacePage(r)
	items, err := a.changes(r.Context(), auth.CurrentUser(r.Context()).ID, pageSize+1, (n-1)*pageSize)
	if err != nil {
		a.dashboardError(w, r, err)
		return
	}
	a.show(w, r, p, activityPage(items, n))
}

func (a *App) saveProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	owner := auth.CurrentUser(ctx).ID
	w.Header().Set("Cache-Control", "no-store")
	item := project{ID: r.PostFormValue("id"), Name: strings.TrimSpace(r.PostFormValue("name")), Status: r.PostFormValue("status")}
	switch item.Status {
	case "active", "planned", "completed":
	default:
		web.Error(w, r, 400)
		return
	}
	if item.Name == "" || !utf8.ValidString(item.Name) || utf8.RuneCountInString(item.Name) > 100 || strings.ContainsRune(item.Name, 0) {
		p := a.view(w, r, "Projects · "+Name, "")
		p.NoIndex = true
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
		a.show(w, r, p, projectForm(item, "Enter a project name between 1 and 100 characters."))
		return
	}
	// Record the event in the same statement as the owner-scoped write.
	var err error
	if item.ID == "" {
		_, err = a.Pool.Exec(ctx, `with created as (
    insert into projects (owner_id,name,status) values ($1,$2,$3) returning id)
    insert into project_events(project_id,action) select id,'created' from created`, owner, item.Name, item.Status)
	} else {
		tag, e := a.Pool.Exec(ctx, `with changed as (
    update projects set name=$2,status=$3,updated_at=now() where owner_id=$1 and id::text=$4 returning id)
    insert into project_events(project_id,action) select id,'updated' from changed`, owner, item.Name, item.Status, item.ID)
		if e == nil && tag.RowsAffected() == 0 {
			web.Error(w, r, 404)
			return
		}
		err = e
	}
	if err != nil {
		a.dashboardError(w, r, err)
		return
	}
	http.Redirect(w, r, i18n.Path(ctx, "/members"), http.StatusSeeOther)
}

type metric struct {
	Label, Value, Trend string
	Icon, Unit          string
	Decimals            int
	Down                bool
	Days                []int64
}
type dashboardData struct {
	Projects      []project
	Activity      []change
	Metrics       [4]metric
	Sample, Admin bool
	Script, Today string
	Range         int
}

func (d dashboardData) url(days int, sample bool) string {
	mode := "live"
	if sample {
		mode = "sample"
	}
	path := "/members"
	if d.Admin {
		path = "/admin"
	}
	return fmt.Sprintf("%s?days=%d&data=%s", path, days, mode)
}

func (a *App) dashboard(r *http.Request, user *auth.User) (dashboardData, error) {
	ctx := r.Context()
	q := r.URL.Query()
	days, _ := strconv.Atoi(q.Get("days"))
	if days != 7 && days != 90 {
		days = 30
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	d := dashboardData{Range: days, Script: a.Assets.Path("dashboard.js"), Today: today.Format(time.DateOnly)}
	var err error
	d.Projects, err = a.projectList(ctx, user.ID, 4, 0)
	if err != nil {
		return d, err
	}
	d.Activity, err = a.changes(ctx, user.ID, 4, 0)
	if err != nil {
		return d, err
	}
	previewByDefault := devmode.Enabled(a.Env) && len(d.Projects) == 0 && (len(d.Activity) == 0 || user.Email == DevEmail)
	d.Sample = q.Get("data") == "sample" || (q.Get("data") == "" && previewByDefault)
	series := make([][4]int64, days*2)
	if d.Sample {
		d.preview(series, time.Now().UTC())
	} else {
		start := today.AddDate(0, 0, 1-len(series))
		rows, err := a.Pool.Query(ctx, `select floor(extract(epoch from (at_time-$4::timestamptz))/86400)::int as day,
    count(*),count(*) filter(where action='created'),count(*) filter(where action='uploaded'),sum(bytes)::bigint
    from (`+timeline+`) events where at_time >= $4 and at_time < $5 group by day`, user.ID, KindFile, KindVideo, start, today.AddDate(0, 0, 1))
		if err != nil {
			return d, err
		}
		defer rows.Close()
		for rows.Next() {
			var index int
			var day [4]int64
			if err := rows.Scan(&index, &day[0], &day[1], &day[2], &day[3]); err != nil {
				return d, err
			}
			series[index] = day
		}
		if err := rows.Err(); err != nil {
			return d, err
		}
	}
	for i, label := range []string{"Total activity", "New projects", "Uploads", "Data uploaded"} {
		values := make([]int64, len(series))
		for j, day := range series {
			values[j] = day[i]
		}
		d.Metrics[i] = reportMetric(ctx, label, []string{"pulse", "layers", "folder", "download"}[i], values)
	}
	uploaded := &d.Metrics[3]
	uploaded.Unit = "bytes"
	uploaded.Value = sizeText(sumDays(uploaded.Days[days:]))
	return d, nil
}

// A read-only preview, stable across range changes. No seeded rows or
// simulated billing information enter a member's workspace.
func (d *dashboardData) preview(series [][4]int64, now time.Time) {
	ago := func(mins int) time.Time { return now.Add(-time.Duration(mins) * time.Minute) }
	d.Projects = []project{{"", "Atlas mobile app", "active", ago(12)}, {"", "Brand system", "completed", ago(76)}, {"", "Orbit analytics", "active", ago(185)}, {"", "Website redesign", "planned", ago(1440)}}
	d.Activity = []change{{"updated", "Atlas mobile app", ago(12)}, {"uploaded", "Product brief.pdf", ago(34)}, {"updated", "Brand system", ago(76)}, {"uploaded", "Launch assets.zip", ago(120)}}
	pattern := []int64{15, 19, 17, 23, 21, 27, 32, 24, 25, 21, 29, 26, 37, 34, 28, 32, 39, 37, 42, 33, 35, 32, 38, 46, 42, 48, 44, 51, 47, 56}
	for i := range series {
		n := 180 - len(series) + i
		uploads := pattern[n%30]*(50+int64(n/30)*10)/100 + int64(n*17%7)
		created := (pattern[(n*7+11)%30] + int64(n*11%19)) * (70 + int64(n/30)*10) / 2400
		series[i] = [4]int64{uploads + created + int64(n*7%11), created, uploads, uploads * int64(2+n*11%19) * 1024 * 1024}
	}
}

func relativeTime(t time.Time) string {
	delta := time.Since(t)
	switch {
	case delta < time.Minute:
		return "Just now"
	case delta < time.Hour:
		return fmt.Sprintf("%dm ago", int(delta.Minutes()))
	case delta < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(delta.Hours()))
	default:
		return t.UTC().Format("Jan 2, 2006")
	}
}

func sumDays(days []int64) int64 {
	var total int64
	for _, v := range days {
		total += v
	}
	return total
}

func reportMetric(ctx context.Context, label, icon string, values []int64) metric {
	m := metric{Label: label, Icon: icon, Days: values}
	mid := len(values) / 2
	m.totals(ctx, sumDays(values[mid:]), sumDays(values[:mid]))
	return m
}

func (m *metric) totals(ctx context.Context, current, previous int64) {
	m.Value = i18n.Number(ctx, current)
	m.Trend = ""
	m.Down = current < previous
	if previous > 0 && current != previous {
		m.Trend = fmt.Sprintf("%+.1f%%", 100*float64(current-previous)/float64(previous))
	}
}

func (a *App) adminDashboard(r *http.Request, report admin.DashboardReport) templ.Component {
	ctx := r.Context()
	mode := r.URL.Query().Get("data")
	// Only the local seed account starts with example trends, and only
	// before the first payment. Operational counts always come from Keel.
	preview := mode == "sample" || (mode == "" && devmode.Enabled(a.Env) && auth.CurrentUser(ctx).Email == DevEmail && report.Currency == "")
	d := dashboardData{Admin: true, Sample: preview, Today: report.Today.Format(time.DateOnly), Range: report.Days, Script: a.Assets.Path("dashboard.js")}
	if preview {
		previewAdmin(&report)
	}
	currency := report.Currency
	if currency == "" {
		currency = "usd"
	} // Starter's plans are priced in USD.
	d.Metrics[0] = reportMetric(ctx, "Revenue", "card", report.Revenue)
	revenue := &d.Metrics[0]
	revenue.Unit = strings.ToUpper(currency)
	revenue.Decimals = payments.Decimals(currency)
	revenue.Value = payments.FormatMoney(sumDays(report.Revenue[d.Range:]), currency)
	d.Metrics[1] = reportMetric(ctx, "Sign-ups", "user", report.Signups)
	d.Metrics[2] = reportMetric(ctx, "Active accounts", "pulse", report.Active)
	d.Metrics[2].totals(ctx, report.ActiveTotal, report.PreviousActive)
	d.Metrics[3] = reportMetric(ctx, "Uploads", "folder", report.Uploads)
	return adminOverview(d, report)
}

// Keep the same example days when switching between ranges. Never modify
// the live counters or insert sample accounts, files or transactions.
func previewAdmin(d *admin.DashboardReport) {
	d.Currency = "usd"
	pattern := []int64{22, 28, 25, 33, 40, 35, 38, 31, 36, 39, 43, 40, 48, 51, 45, 40, 44, 53, 57, 52, 46, 58, 56, 65, 61, 54, 59, 63, 60, 72}
	for i := range d.Revenue {
		n := 180 - len(d.Revenue) + i
		scale := int64(55 + 9*(n/30))
		d.Revenue[i] = (pattern[n%30]*scale/100 + int64(n*11%6)) * 900
		d.Signups[i] = pattern[n*7%30]*scale/250 + int64(n%4)
		d.Active[i] = int64(110+n) + pattern[n%30]*2 + int64(n*17%31)
		d.Uploads[i] = pattern[n%30]*scale/50 + int64(n*13%35)
	}
	d.ActiveTotal = 485 + int64(d.Days)*11
	d.PreviousActive = 419 + int64(d.Days)*9
}

func queueIcon(href string) string {
	switch {
	case strings.Contains(href, "uploads"):
		return "folder"
	case strings.Contains(href, "email"):
		return "mail"
	case strings.Contains(href, "failed"):
		return "pulse"
	default:
		return "code"
	}
}
