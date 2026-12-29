package kitchensink

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/ui"
)

// member is one row of the sample table.
type member struct {
	ID     int
	Name   string
	Email  string
	Plan   string
	Status string
}

// members is the sample data. It is never changed.
var members = []member{
	{1, "Ana Okafor", "ana@example.com", "Team", "Active"},
	{2, "Bram de Vries", "bram@example.com", "Free", "Invited"},
	{3, "Chidi Mensah", "chidi@example.com", "Pro", "Active"},
	{4, "Dalia Haddad", "dalia@example.com", "Pro", "Past due"},
	{5, "Emeka Obi", "emeka@example.com", "Free", "Active"},
	{6, "Farah Qureshi", "farah@example.com", "Team", "Active"},
	{7, "Goran Petrov", "goran@example.com", "Free", "Suspended"},
	{8, "Hana Sato", "hana@example.com", "Pro", "Active"},
	{9, "Idris Bello", "idris@example.com", "Free", "Invited"},
	{10, "Jana Novak", "jana@example.com", "Team", "Active"},
	{11, "Kofi Asante", "kofi@example.com", "Pro", "Active"},
	{12, "Lena Fischer", "lena@example.com", "Free", "Active"},
	{13, "Mateo Ruiz", "mateo@example.com", "Pro", "Past due"},
	{14, "Noor Rahman", "noor@example.com", "Team", "Active"},
	{15, "Oskar Lind", "oskar@example.com", "Free", "Active"},
	{16, "Priya Nair", "priya@example.com", "Pro", "Active"},
	{17, "Quentin Roy", "quentin@example.com", "Free", "Invited"},
	{18, "Rosa Conti", "rosa@example.com", "Team", "Active"},
	{19, "Sami Koskinen", "sami@example.com", "Pro", "Suspended"},
	{20, "Tariq Aziz", "tariq@example.com", "Free", "Active"},
	{21, "Uma Reddy", "uma@example.com", "Pro", "Active"},
	{22, "Viktor Hale", "viktor@example.com", "Free", "Active"},
	{23, "Wen Li", "wen@example.com", "Team", "Active"},
}

// sortKeys are the columns the sample table may be ordered by.
var sortKeys = []string{"name", "email", "plan"}

// sorted returns the sample rows in the order s asks for.
func sorted(s ui.Sort) []member {
	rows := append([]member(nil), members...)
	key := func(m member) string {
		switch s.Key {
		case "email":
			return m.Email
		case "plan":
			return m.Plan + " " + m.Name
		}
		return m.Name
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := strings.ToLower(key(rows[i])), strings.ToLower(key(rows[j]))
		if s.Desc {
			return a > b
		}
		return a < b
	})
	return rows
}

// statusBadge returns the badge kind for a member's status.
func statusBadge(status string) ui.BadgeKind {
	switch status {
	case "Active":
		return ui.BadgeSuccess
	case "Invited":
		return ui.BadgeNotice
	case "Past due":
		return ui.BadgeWarning
	case "Suspended":
		return ui.BadgeDanger
	}
	return ui.BadgeNeutral
}

// swatch is one colour token shown on the page.
type swatch struct {
	Name  string
	Class string
}

// swatches are the colour tokens, as the utility classes that use them. A
// test checks that every colour token in keel.css is here.
var swatches = []swatch{
	{"surface", "bg-surface"},
	{"surface-raised", "bg-surface-raised"},
	{"surface-sunken", "bg-surface-sunken"},
	{"line", "bg-line"},
	{"line-strong", "bg-line-strong"},
	{"control-line", "bg-control-line"},
	{"ink", "bg-ink"},
	{"ink-muted", "bg-ink-muted"},
	{"ink-faint", "bg-ink-faint"},
	{"accent", "bg-accent"},
	{"accent-hover", "bg-accent-hover"},
	{"accent-ink", "bg-accent-ink"},
	{"link", "bg-link"},
	{"focus", "bg-focus"},
	{"danger", "bg-danger"},
	{"danger-hover", "bg-danger-hover"},
	{"danger-ink", "bg-danger-ink"},
	{"danger-surface", "bg-danger-surface"},
	{"danger-line", "bg-danger-line"},
	{"success", "bg-success"},
	{"success-surface", "bg-success-surface"},
	{"success-line", "bg-success-line"},
	{"warning", "bg-warning"},
	{"warning-surface", "bg-warning-surface"},
	{"warning-line", "bg-warning-line"},
	{"notice-surface", "bg-notice-surface"},
	{"notice-line", "bg-notice-line"},
	{"overlay", "bg-overlay"},
}

// radii and shadows are the shape and depth tokens, as the utility classes
// that use them.
var (
	radii   = []swatch{{"radius-control", "rounded-control"}, {"radius-card", "rounded-card"}}
	shadows = []swatch{{"shadow-control", "shadow-control"}, {"shadow-card", "shadow-card"}, {"shadow-pop", "shadow-pop"}}
)

// formView is the state of the sample form.
type formView struct {
	Name, Email, Plan, About, Size string
	Terms                          bool
	Errors                         map[string]string
}

// validate fills in the form's errors and reports whether there are none.
func (f *formView) validate() bool {
	f.Errors = map[string]string{}
	if strings.TrimSpace(f.Name) == "" {
		f.Errors["name"] = "Enter a name."
	}
	if !strings.Contains(f.Email, "@") {
		f.Errors["email"] = "Enter an email address, like ana@example.com."
	}
	if f.Plan == "" {
		f.Errors["plan"] = "Choose a plan."
	}
	if len(f.About) > 200 {
		f.Errors["about"] = "Keep it under 200 characters."
	}
	if f.Size == "" {
		f.Errors["size"] = "Choose a team size."
	}
	return len(f.Errors) == 0
}

// planOptions are the choices of the sample select.
var planOptions = []ui.Option{
	{Value: "free", Label: "Free"},
	{Value: "pro", Label: "Pro", Group: "Paid"},
	{Value: "team", Label: "Team", Group: "Paid"},
	{Value: "legacy", Label: "Legacy (closed)", Group: "Paid", Disabled: true},
}

// sizeOptions are the choices of the sample radio group.
var sizeOptions = []ui.Option{
	{Value: "solo", Label: "Just me"},
	{Value: "small", Label: "2 to 10 people"},
	{Value: "large", Label: "More than 10"},
}

// section is one part of the page, for the list of contents.
type section struct {
	ID    string
	Title string
}

// sections lists the parts of the page in order.
var sections = []section{
	{"colours", "Colours"},
	{"shape", "Shape, depth and motion"},
	{"buttons", "Buttons"},
	{"forms", "Form controls"},
	{"feedback", "Feedback"},
	{"overlays", "Modal, menu, confirm"},
	{"navigation", "Navigation"},
	{"table", "Table and pagination"},
	{"layout", "Layout"},
	{"errors", "Error pages"},
}

// errorStatuses are the statuses the error page preview offers.
var errorStatuses = []int{400, 403, 404, 405, 421, 429, 500, 503}

// view is what the page shows.
type view struct {
	// Request is the request being answered; the table's links are built
	// from its address.
	Request *http.Request
	// Sort and Pager are the sample table's order and page.
	Sort  ui.Sort
	Pager ui.Pager
	// Rows are the rows of the current page.
	Rows []member
	// Form is the state of the sample form.
	Form formView
	// SelfTest adds the script that exercises the page in the browser test.
	SelfTest bool
}

// sortHref returns where a click on the heading for key leads.
func (v view) sortHref(key string) string {
	return ui.URLWith(v.Request, "sort", v.Sort.Toggle(key).String())
}

// pageHref returns the address of a page of the table.
func (v view) pageHref(n int) string {
	return ui.URLWith(v.Request, "page", strconv.Itoa(n))
}

// tableAttrs make the links inside the sample table load through htmx and
// replace only the table. Each link is still an ordinary address, so the
// table sorts and pages without scripts too; with htmx, the same page is
// fetched and only the table is taken from it. htmx 4 inherits attributes
// only when they say so, hence ":inherited".
var tableAttrs = templ.Attributes{
	"hx-boost:inherited":    "true",
	"hx-target:inherited":   "#sink-table",
	"hx-select:inherited":   "#sink-table",
	"hx-swap:inherited":     "outerHTML",
	"hx-push-url:inherited": "false",
}

// status returns a status code as text.
func statusText(status int) string { return strconv.Itoa(status) }

// mergeAttrs returns one set of attributes holding all of the given ones.
func mergeAttrs(sets ...templ.Attributes) templ.Attributes {
	out := templ.Attributes{}
	for _, set := range sets {
		for k, v := range set {
			out[k] = v
		}
	}
	return out
}

// removeURL returns the address that removes a row of the confirm example.
func removeURL(name string) string {
	return Path + "/delete?name=" + url.QueryEscape(name)
}
