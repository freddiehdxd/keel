package admin

import (
	"context"
	"encoding/csv"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// slugPattern is what a section's slug, an action's key and a column's key
// may look like.
var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// ErrNotFound is what a resource's Get, Update or action returns for an id
// that does not exist. The panel answers 404.
var ErrNotFound = errors.New("admin: no such record")

// Resource is a table of things an admin looks after: users, jobs, a site's
// orders. Only Slug, Title, Columns and List are required; each further
// field switches on a part of the panel.
type Resource struct {
	// Slug names the resource in addresses: {Path}/{Slug}.
	Slug string
	// Title is its name in the navigation and its heading: "Videos".
	Title string
	// Group is the heading it is listed under in the navigation.
	Group string
	// Intro is one sentence shown under the heading.
	Intro string
	// Columns are the table's columns, in order.
	Columns []Column
	// Filters are the choices above the table that narrow it.
	Filters []Filter
	// DefaultSort is the order when the admin has chosen none. Its Key must
	// be a sortable column; the zero value leaves the order to List.
	DefaultSort ui.Sort
	// PerPage is how many rows a page shows. Default 25.
	PerPage int
	// Searchable shows the search box; List then receives Query.Search.
	Searchable bool
	// List returns one page of rows and how many match in all.
	List func(ctx context.Context, q Query) (Result, error)
	// Get returns one record for its detail page. Without it rows do not
	// link anywhere and the resource has no detail page.
	Get func(ctx context.Context, id string) (Record, error)
	// Fields and Update add an edit form. Update receives the submitted
	// values by field key and returns problems by field key; the record is
	// saved only when it returns none.
	Fields []Field
	Update func(ctx context.Context, id string, values map[string]string) (problems map[string]string, err error)
	// Actions are things an admin can do to a record or to several.
	Actions []Action
	// NoExport hides the CSV export.
	NoExport bool
	// Header, when set, is shown above the table: totals, a notice.
	Header func(ctx context.Context) (templ.Component, error)
	// Empty is what the table says when nothing matches.
	Empty string
}

// CellKind says how a column's text is shown.
type CellKind int

// The kinds of cell.
const (
	// CellText shows the text as it is.
	CellText CellKind = iota
	// CellTime reads the text as a time (RFC 3339) and shows it as a date
	// and time in UTC.
	CellTime
	// CellBadge shows the text as a small coloured label; Column.Badges
	// chooses the colour by value.
	CellBadge
	// CellCode shows the text in a fixed-width face: ids, addresses.
	CellCode
)

// Column is one column of a resource's table.
type Column struct {
	// Key names the column in a Row's Cells and in the sort parameter.
	Key string
	// Label is the column's heading.
	Label string
	// Sort lets the admin order the table by this column.
	Sort bool
	// Kind says how the text is shown.
	Kind CellKind
	// Badges maps a value to a label colour, for CellBadge.
	Badges map[string]ui.BadgeKind
}

// Filter is a choice above the table that narrows it.
type Filter struct {
	// Key names the filter in the address and in Query.Filters.
	Key string
	// Label is its name.
	Label string
	// Options are the values it can take. A value that is not listed is
	// ignored, so List only ever sees listed values.
	Options []ui.Option
}

// Query is what the admin asked a table for.
type Query struct {
	// Search is the text in the search box, trimmed.
	Search string
	// Filters are the chosen filter values by key. Only listed values of
	// declared filters appear.
	Filters map[string]string
	// Sort is the column to order by; its Key is "" or a sortable column.
	Sort ui.Sort
	// Limit and Offset choose the page.
	Limit, Offset int
}

// Row is one row of a table.
type Row struct {
	// ID identifies the record in addresses and actions.
	ID string
	// Cells holds the text of each column, by column key.
	Cells map[string]string
}

// Result is one page of a table.
type Result struct {
	// Rows are the page's rows.
	Rows []Row
	// Total is how many rows match in all.
	Total int
}

// Record is one record, for its detail page.
type Record struct {
	// ID identifies the record.
	ID string
	// Title is the page's heading: the user's email, the order's number.
	Title string
	// Details are the facts shown about it, in order.
	Details []Detail
	// Values are the current values of the edit form's fields, by key.
	Values map[string]string
	// Panels are further blocks shown under the details: a preview, a list
	// of sessions.
	Panels []templ.Component
	// Without lists action keys that do not apply to this record, such as
	// "suspend" for an account that is suspended already.
	Without []string
}

// Detail is one labelled fact on a detail page.
type Detail struct {
	// Label names the fact.
	Label string
	// Value is the fact, as text.
	Value string
	// Kind says how the text is shown.
	Kind CellKind
	// Badge is the label colour, for CellBadge.
	Badge ui.BadgeKind
}

// FieldKind says which control an edit form shows for a field.
type FieldKind int

// The kinds of field.
const (
	// FieldText is a one-line text box.
	FieldText FieldKind = iota
	// FieldTextarea is a box for several lines.
	FieldTextarea
	// FieldSelect is a choice from Options.
	FieldSelect
	// FieldCheckbox is a switch; its value is "true" or "".
	FieldCheckbox
	// FieldNumber is a whole number.
	FieldNumber
)

// Field is one control of an edit form.
type Field struct {
	// Key names the field in the form and in Update's values.
	Key string
	// Label is its visible label.
	Label string
	// Hint is help text below the control.
	Hint string
	// Kind says which control is shown.
	Kind FieldKind
	// Options are the choices of a FieldSelect.
	Options []ui.Option
	// Required marks the field as required.
	Required bool
}

// Action is something an admin can do to a record.
type Action struct {
	// Key names the action in addresses and in the audit log.
	Key string
	// Label is the button's text: "Suspend".
	Label string
	// Danger styles the button as destructive.
	Danger bool
	// Bulk also offers the action for several ticked rows of the table.
	Bulk bool
	// Confirm is the question asked before it runs. Empty asks nothing.
	Confirm string
	// Input, when set, asks for a line of text first (a reason), and Run
	// receives it. Its value is the box's label.
	Input string
	// Then is where the admin is sent after it worked. Empty means back to
	// where they were.
	Then string
	// Run does it, for one id or several, and returns a sentence saying
	// what happened. Returning ErrNotFound for an unknown id answers 404.
	Run func(ctx context.Context, r *http.Request, ids []string, input string) (message string, err error)
}

// check panics when a resource cannot work.
func (res *Resource) check() {
	if !slugPattern.MatchString(res.Slug) || res.Title == "" || res.List == nil || len(res.Columns) == 0 {
		panic("admin: the resource " + res.Slug + " needs a plain slug, a title, columns and List")
	}
	seen := map[string]bool{}
	for _, c := range res.Columns {
		if !slugPattern.MatchString(c.Key) || c.Label == "" || seen[c.Key] {
			panic("admin: the resource " + res.Slug + " has a column without a plain, unique key and a label")
		}
		seen[c.Key] = true
	}
	for _, f := range res.Filters {
		if !slugPattern.MatchString(f.Key) || f.Label == "" || len(f.Options) == 0 {
			panic("admin: the resource " + res.Slug + " has a filter without a plain key, a label and options")
		}
	}
	for _, act := range res.Actions {
		if !slugPattern.MatchString(act.Key) || act.Label == "" || act.Run == nil {
			panic("admin: the resource " + res.Slug + " has an action without a plain key, a label and Run")
		}
	}
	if (len(res.Fields) > 0) != (res.Update != nil) || (res.Update != nil && res.Get == nil) {
		panic("admin: the resource " + res.Slug + " needs Fields, Update and Get together for its edit form")
	}
	for _, f := range res.Fields {
		if !slugPattern.MatchString(f.Key) || f.Label == "" {
			panic("admin: the resource " + res.Slug + " has a field without a plain key and a label")
		}
	}
	if res.PerPage <= 0 {
		res.PerPage = 25
	}
	if res.DefaultSort.Key != "" && !res.sortable(res.DefaultSort.Key) {
		panic("admin: the resource " + res.Slug + " sorts by default on a column that is not sortable")
	}
}

// sortable reports whether the table can be ordered by key.
func (res *Resource) sortable(key string) bool {
	for _, c := range res.Columns {
		if c.Key == key && c.Sort {
			return true
		}
	}
	return false
}

// sortKeys lists the sortable columns.
func (res *Resource) sortKeys() []string {
	var keys []string
	for _, c := range res.Columns {
		if c.Sort {
			keys = append(keys, c.Key)
		}
	}
	return keys
}

// action returns the action with this key.
func (res *Resource) action(key string) *Action {
	for i := range res.Actions {
		if res.Actions[i].Key == key {
			return &res.Actions[i]
		}
	}
	return nil
}

// bulkActions lists the actions offered for ticked rows.
func (res *Resource) bulkActions() []Action {
	var out []Action
	for _, act := range res.Actions {
		if act.Bulk && act.Input == "" {
			out = append(out, act)
		}
	}
	return out
}

// maxSearch is the longest search text passed to List.
const maxSearch = 200

// query reads what the admin asked for from the address. Nothing in it is
// taken on trust: the sort key must be a sortable column and a filter value
// must be one of the filter's options.
func (res *Resource) query(r *http.Request) Query {
	q := Query{Filters: map[string]string{}, Limit: res.PerPage}
	if res.Searchable {
		q.Search = strings.TrimSpace(storable(r.URL.Query().Get("q"), maxSearch))
	}
	for _, f := range res.Filters {
		value := r.URL.Query().Get(f.Key)
		for _, o := range f.Options {
			if value != "" && o.Value == value {
				q.Filters[f.Key] = value
			}
		}
	}
	q.Sort = ui.ParseSort(r, res.DefaultSort, res.sortKeys()...)
	q.Offset = (ui.ParsePage(r) - 1) * res.PerPage
	return q
}

// index serves a section: a page, or a resource's table.
func (a *Admin) index(w http.ResponseWriter, r *http.Request) {
	s := a.find(w, r)
	if s == nil {
		return
	}
	if s.page != nil {
		a.servePage(w, r, s)
		return
	}
	if r.Method != http.MethodGet {
		web.Error(w, r, http.StatusMethodNotAllowed)
		return
	}
	res := s.res
	q := res.query(r)
	result, err := res.List(r.Context(), q)
	if err != nil {
		a.fail(w, r, s, "listing", err)
		return
	}
	pager := ui.NewPager(ui.ParsePage(r), res.PerPage, result.Total)
	if len(result.Rows) == 0 && result.Total > 0 && pager.Page != ui.ParsePage(r) {
		// A page past the end: go to the last one.
		http.Redirect(w, r, ui.URLWith(r, "page", strconv.Itoa(pager.Page)), http.StatusSeeOther)
		return
	}
	view := listView{
		Res: res, Base: a.href(res.Slug), Query: q, Rows: result.Rows, Pager: pager, Request: r,
		Bulk: res.bulkActions(),
	}
	if res.Header != nil {
		if view.Header, err = res.Header(r.Context()); err != nil {
			a.fail(w, r, s, "building the header of", err)
			return
		}
	}
	a.render(w, r, http.StatusOK, res.Slug, res.Title, listPage(view))
}

// fail logs a problem and answers with the site's error page.
func (a *Admin) fail(w http.ResponseWriter, r *http.Request, s *section, doing string, err error) {
	if errors.Is(err, ErrNotFound) {
		web.Error(w, r, http.StatusNotFound)
		return
	}
	a.c.Log.Error("admin: "+doing+" a section failed", "section", s.slug, "error", err.Error())
	web.Error(w, r, http.StatusInternalServerError)
}

// resource returns the resource named in the request, or answers 404.
func (a *Admin) resource(w http.ResponseWriter, r *http.Request) (*section, *Resource) {
	s := a.find(w, r)
	if s == nil {
		return nil, nil
	}
	if s.res == nil {
		web.Error(w, r, http.StatusNotFound)
		return nil, nil
	}
	return s, s.res
}

// maxID is the longest record id the panel passes on.
const maxID = 200

// record loads the record named in the request, or answers 404.
func (a *Admin) record(w http.ResponseWriter, r *http.Request) (*section, *Resource, *Record) {
	s, res := a.resource(w, r)
	if res == nil {
		return nil, nil, nil
	}
	id := r.PathValue("id")
	if res.Get == nil || id == "" || len(id) > maxID {
		web.Error(w, r, http.StatusNotFound)
		return nil, nil, nil
	}
	rec, err := res.Get(r.Context(), id)
	if err != nil {
		a.fail(w, r, s, "loading a record of", err)
		return nil, nil, nil
	}
	if rec.ID == "" {
		rec.ID = id
	}
	return s, res, &rec
}

// detail serves a record's page.
func (a *Admin) detail(w http.ResponseWriter, r *http.Request) {
	_, res, rec := a.record(w, r)
	if rec == nil {
		return
	}
	a.render(w, r, http.StatusOK, res.Slug, rec.Title, detailPage(detailView{
		Res: res, Rec: rec, Base: a.href(res.Slug), Root: a.c.Path, Actions: applicable(res, rec),
	}))
}

// applicable returns the actions that apply to a record.
func applicable(res *Resource, rec *Record) []Action {
	var out []Action
	for _, act := range res.Actions {
		skip := false
		for _, key := range rec.Without {
			skip = skip || key == act.Key
		}
		if !skip {
			out = append(out, act)
		}
	}
	return out
}

// edit serves a record's edit form.
func (a *Admin) edit(w http.ResponseWriter, r *http.Request) {
	_, res, rec := a.record(w, r)
	if rec == nil {
		return
	}
	if res.Update == nil {
		web.Error(w, r, http.StatusNotFound)
		return
	}
	a.render(w, r, http.StatusOK, res.Slug, "Edit "+rec.Title, editPage(editView{
		Res: res, Rec: rec, Base: a.href(res.Slug), Root: a.c.Path, Values: rec.Values,
	}))
}

// maxForm is the largest form the panel reads.
const maxForm = 1 << 20

// update saves a record's edit form.
func (a *Admin) update(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		web.Error(w, r, http.StatusBadRequest)
		return
	}
	s, res, rec := a.record(w, r)
	if rec == nil {
		return
	}
	if res.Update == nil {
		web.Error(w, r, http.StatusNotFound)
		return
	}
	values := map[string]string{}
	changed := []string{}
	for _, f := range res.Fields {
		values[f.Key] = strings.TrimSpace(r.PostForm.Get(f.Key))
		if values[f.Key] != rec.Values[f.Key] {
			changed = append(changed, f.Key)
		}
	}
	problems, err := res.Update(r.Context(), rec.ID, values)
	entry := Entry{Section: res.Slug, Action: "update", Target: rec.ID, Detail: map[string]any{"changed": changed}, OK: err == nil && len(problems) == 0}
	switch {
	case err != nil:
		entry.Error = err.Error()
		a.Record(r, entry)
		a.fail(w, r, s, "saving a record of", err)
		return
	case len(problems) > 0:
		entry.Error = "the form had problems"
		a.Record(r, entry)
		a.render(w, r, http.StatusUnprocessableEntity, res.Slug, "Edit "+rec.Title, editPage(editView{
			Res: res, Rec: rec, Base: a.href(res.Slug), Root: a.c.Path, Values: values, Problems: problems,
		}))
		return
	}
	a.Record(r, entry)
	web.Notify(w, r, web.KindSuccess, "Saved.")
	http.Redirect(w, r, a.href(res.Slug, rec.ID), http.StatusSeeOther)
}

// action runs an action on one record.
func (a *Admin) action(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		web.Error(w, r, http.StatusBadRequest)
		return
	}
	s, res := a.resource(w, r)
	if res == nil {
		return
	}
	act := res.action(r.PathValue("action"))
	id := r.PathValue("id")
	if act == nil || id == "" || len(id) > maxID {
		web.Error(w, r, http.StatusNotFound)
		return
	}
	back := a.href(res.Slug)
	if res.Get != nil {
		back = a.href(res.Slug, id)
	}
	a.run(w, r, s, act, []string{id}, back)
}

// maxBulk is the most rows one bulk action takes.
const maxBulk = 200

// bulk runs an action on the rows ticked in the table.
func (a *Admin) bulk(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		web.Error(w, r, http.StatusBadRequest)
		return
	}
	s, res := a.resource(w, r)
	if res == nil {
		return
	}
	act := res.action(r.PostForm.Get("action"))
	if act == nil || !act.Bulk || act.Input != "" {
		web.Error(w, r, http.StatusNotFound)
		return
	}
	back := r.PostForm.Get("back")
	if !strings.HasPrefix(back, a.href(res.Slug)) || strings.ContainsAny(back, "\r\n\\") {
		back = a.href(res.Slug)
	}
	seen := map[string]bool{}
	var ids []string
	for _, id := range r.PostForm["id"] {
		if id != "" && len(id) <= maxID && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		a.Record(r, Entry{Section: res.Slug, Action: "action:" + act.Key, OK: false, Error: "no rows were ticked"})
		web.Notify(w, r, web.KindError, "Tick at least one row first.")
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if len(ids) > maxBulk {
		a.Record(r, Entry{Section: res.Slug, Action: "action:" + act.Key, OK: false, Error: "too many rows"})
		web.Notify(w, r, web.KindError, "That is too many rows at once. Choose at most "+strconv.Itoa(maxBulk)+".")
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	a.run(w, r, s, act, ids, back)
}

// run runs an action, writes one audit line per record and goes back.
func (a *Admin) run(w http.ResponseWriter, r *http.Request, s *section, act *Action, ids []string, back string) {
	input := ""
	if act.Input != "" {
		input = strings.TrimSpace(r.PostForm.Get("input-" + act.Key))
		// A reason is a line of text: no control characters, which would
		// also be unstorable in the audit log.
		if input == "" || len(input) > 500 || !utf8.ValidString(input) || strings.ContainsFunc(input, unicode.IsControl) {
			for _, id := range ids {
				a.Record(r, Entry{Section: s.slug, Action: "action:" + act.Key, Target: id, OK: false, Error: "nothing was entered"})
			}
			web.Notify(w, r, web.KindError, act.Input+" is needed, in at most 500 characters.")
			http.Redirect(w, r, back, http.StatusSeeOther)
			return
		}
	}
	// Some actions set cookies; the response travels with the context.
	message, err := act.Run(context.WithValue(r.Context(), writerKey{}, w), r, ids, input)
	for _, id := range ids {
		e := Entry{Section: s.slug, Action: "action:" + act.Key, Target: id, OK: err == nil}
		if input != "" {
			e.Detail = map[string]any{"input": input}
		}
		if err != nil {
			e.Error = err.Error()
		}
		a.Record(r, e)
	}
	switch {
	case errors.Is(err, ErrNotFound):
		web.Error(w, r, http.StatusNotFound)
		return
	case err != nil:
		a.c.Log.Error("admin: an action failed", "section", s.slug, "action", act.Key, "error", err.Error())
		web.Notify(w, r, web.KindError, act.Label+" did not work: "+publicError(err))
	default:
		if message == "" {
			message = "Done."
		}
		web.Notify(w, r, web.KindSuccess, message)
		if act.Then != "" {
			back = act.Then
		}
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// PublicError is an error whose text may be shown to the admin as it is.
// Anything else is shown as a general "see the log" message, because
// database and provider errors are not written for people.
type PublicError struct {
	// Text is what the admin reads.
	Text string
}

// Error implements error.
func (e *PublicError) Error() string { return e.Text }

// Say returns an error whose text is shown to the admin.
func Say(text string) error { return &PublicError{Text: text} }

// publicError returns what an admin is told about an error.
func publicError(err error) string {
	var p *PublicError
	if errors.As(err, &p) {
		return p.Text
	}
	return "something went wrong; the server's log has the details."
}

// maxExport is the most rows a CSV export holds.
const maxExport = 100_000

// export sends the table, with the current search and filters, as CSV.
func (a *Admin) export(w http.ResponseWriter, r *http.Request) {
	s, res := a.resource(w, r)
	if res == nil {
		return
	}
	if res.NoExport {
		web.Error(w, r, http.StatusNotFound)
		return
	}
	q := res.query(r)
	q.Limit, q.Offset = 500, 0
	first, err := res.List(r.Context(), q)
	if err != nil {
		a.fail(w, r, s, "exporting", err)
		return
	}
	a.write(r, Entry{Section: res.Slug, Action: "export", OK: true, Detail: map[string]any{"rows": min(first.Total, maxExport), "search": q.Search, "filters": q.Filters}})

	// A large export takes longer than an ordinary answer may.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+res.Slug+`.csv"`)
	out := csv.NewWriter(w)
	header := make([]string, 0, len(res.Columns)+1)
	header = append(header, "id")
	for _, c := range res.Columns {
		header = append(header, c.Label)
	}
	_ = out.Write(header)
	page, written := first, 0
	for {
		for _, row := range page.Rows {
			line := make([]string, 0, len(res.Columns)+1)
			line = append(line, csvSafe(row.ID))
			for _, c := range res.Columns {
				line = append(line, csvSafe(row.Cells[c.Key]))
			}
			_ = out.Write(line)
			written++
		}
		q.Offset += len(page.Rows)
		if len(page.Rows) == 0 || q.Offset >= page.Total || written >= maxExport {
			break
		}
		if page, err = res.List(r.Context(), q); err != nil {
			a.c.Log.Error("admin: an export stopped part way", "section", res.Slug, "error", err.Error())
			break
		}
	}
	out.Flush()
}

// csvSafe keeps a spreadsheet from running a cell as a formula: a cell that
// starts with =, +, - or @ (or a tab or line break) gets a leading
// apostrophe. Data such as a user's name can start with those.
func csvSafe(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r', '\n':
		return "'" + s
	}
	return s
}
