// Package reports describes optional read-only reports without importing
// the admin UI in service packages or the services in admin.
package reports

// Set is the list of sections and dashboard queries supplied by a service.
// All SQL expressions are static, trusted code, never input from a request.
type Set struct {
	Sections                            []Section
	CountSQL, CountLabel, CountLink     string
	CurrencySQL, SeriesSQL              string
	SeriesLabel, SeriesNote, SeriesLink string
	Format                              func(int64, string) string
}

type Section struct {
	Slug, Title, Intro, Empty   string
	From, ID                    string
	Expressions, Filters, Sorts map[string]string
	Search                      []string
	Columns, Details            []Column
	Statuses                    []Option
	Order, RecordTitle          string
}

type Column struct {
	Key, Label string
	Sort       bool
	Kind       string
	Badges     map[string]string
}

type Option struct{ Value, Label string }

// TimeExpr wraps a timestamp expression so that its text is what a CellTime
// column reads: RFC 3339 in UTC.
func TimeExpr(expr string) string {
	return `to_char((` + expr + `) at time zone 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`
}
