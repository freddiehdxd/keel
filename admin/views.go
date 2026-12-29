package admin

import (
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/ui"
)

// layoutView is what the panel's frame shows around a page.
type layoutView struct {
	Toolbar templ.Component
	Site    string
	Home    string
	Nav     []navGroup
	Title   string
	Email   string
}

// listView is what a resource's table page shows.
type listView struct {
	Res     *Resource
	Base    string
	Query   Query
	Rows    []Row
	Pager   ui.Pager
	Request *http.Request
	Bulk    []Action
	Header  templ.Component
}

// sortHref returns the address that orders the table by a column.
func (v listView) sortHref(key string) string {
	return ui.URLWith(v.Request, "sort", v.Query.Sort.Toggle(key).String())
}

// pageHref returns the address of a page of the table.
func (v listView) pageHref(n int) string {
	return ui.URLWith(v.Request, "page", strconv.Itoa(n))
}

// exportHref returns the address of the CSV export with the same search
// and filters.
func (v listView) exportHref() string {
	q := v.Request.URL.Query()
	q.Del("page")
	out := v.Base + "/export.csv"
	if len(q) > 0 {
		out += "?" + q.Encode()
	}
	return out
}

// here returns the table's own address, for coming back after an action.
func (v listView) here() string { return v.Request.URL.RequestURI() }

// narrowed reports whether a search or a filter is in effect.
func (v listView) narrowed() bool { return v.Query.Search != "" || len(v.Query.Filters) > 0 }

// filterOptions returns a filter's options with "All" in front.
func filterOptions(f Filter) []ui.Option {
	return append([]ui.Option{{Value: "", Label: "All"}}, f.Options...)
}

// bulkOptions returns the bulk actions as choices.
func bulkOptions(actions []Action) []ui.Option {
	out := make([]ui.Option, len(actions))
	for i, a := range actions {
		out[i] = ui.Option{Value: a.Key, Label: a.Label}
	}
	return out
}

// detailView is what a record's page shows.
type detailView struct {
	Res     *Resource
	Rec     *Record
	Base    string
	Root    string
	Actions []Action
}

// editView is what a record's edit form shows.
type editView struct {
	Res      *Resource
	Rec      *Record
	Base     string
	Root     string
	Values   map[string]string
	Problems map[string]string
}

// showTime turns the RFC 3339 text of a CellTime into what the admin reads.
// Text that is not a time is shown as it is.
func showTime(s string) string {
	if s == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.UTC().Format("2 Jan 2006, 15:04") + " UTC"
}

// buttonKind returns the look of an action's button.
func buttonKind(a Action) ui.ButtonKind {
	if a.Danger {
		return ui.ButtonDanger
	}
	return ui.ButtonSecondary
}

// Point is one bar of a chart.
type Point struct {
	// Label names the bar: a date.
	Label string
	// Value is its height.
	Value float64
}

// ChartData is a small bar chart: a count per day, for example.
type ChartData struct {
	// Title names what is counted: "Sign-ups".
	Title string
	// Total is the headline number shown beside the title, as text.
	Total string
	// Note says what the chart covers: "last 30 days".
	Note string
	// Points are the bars, oldest first.
	Points []Point
	// Format writes a value for a bar's tooltip. Nil writes a whole number.
	Format func(float64) string
}

// Chart geometry, in the SVG's own units.
const (
	chartW = 600.0
	chartH = 120.0
)

// bar is one drawn bar.
type bar struct {
	X, Y, W, H string
	Tip        string
}

// bars lays the points out as rectangles.
func (c ChartData) bars() []bar {
	n := len(c.Points)
	if n == 0 {
		return nil
	}
	top := 0.0
	for _, p := range c.Points {
		top = math.Max(top, p.Value)
	}
	slot := chartW / float64(n)
	width := math.Max(slot*0.72, 1)
	format := c.Format
	if format == nil {
		format = func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }
	}
	out := make([]bar, n)
	for i, p := range c.Points {
		h := 0.0
		if top > 0 {
			h = p.Value / top * (chartH - 4)
		}
		if p.Value > 0 && h < 1.5 {
			h = 1.5 // a small value still shows
		}
		out[i] = bar{
			X: num(float64(i)*slot + (slot-width)/2), Y: num(chartH - h), W: num(width), H: num(h),
			Tip: p.Label + ": " + format(p.Value),
		}
	}
	return out
}

// label describes the chart for a screen reader.
func (c ChartData) label() string {
	s := c.Title + ": " + c.Total
	if c.Note != "" {
		s += ", " + c.Note
	}
	return s
}

// first and last return the labels at the ends of the chart.
func (c ChartData) first() string {
	if len(c.Points) == 0 {
		return ""
	}
	return c.Points[0].Label
}

func (c ChartData) last() string {
	if len(c.Points) == 0 {
		return ""
	}
	return c.Points[len(c.Points)-1].Label
}

// num writes a coordinate with at most two decimals.
func num(v float64) string { return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64) }

// viewBox is the chart's coordinate system.
func viewBox() string { return "0 0 " + num(chartW) + " " + num(chartH) }

// Stat is one headline number on a dashboard.
type Stat struct {
	// Label names the number.
	Label string
	// Value is the number, as text.
	Value string
	// Note is a short line under it.
	Note string
	// Href, when set, makes the tile a link.
	Href string
	// Warn marks a number that needs attention.
	Warn bool
}
