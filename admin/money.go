package admin

import (
	"github.com/freddiehdxd/keel/internal/reports"
	"github.com/freddiehdxd/keel/ui"
)

// reportResource translates a service's read-only section to the panel's
// regular table, filters and detail view.
func (a *Admin) reportResource(s reports.Section) Resource {
	t := Table{From: s.From, ID: s.ID, Columns: s.Expressions, Search: s.Search, Filters: s.Filters, Sorts: s.Sorts}
	columns := func(fields []reports.Column) []Column {
		var result []Column
		for _, f := range fields {
			c := Column{Key: f.Key, Label: f.Label, Sort: f.Sort}
			switch f.Kind {
			case "time":
				c.Kind = CellTime
			case "code":
				c.Kind = CellCode
			case "badge":
				c.Kind = CellBadge
				c.Badges = make(map[string]ui.BadgeKind)
				for value, badge := range f.Badges {
					c.Badges[value] = ui.BadgeKind(badge)
				}
			}
			result = append(result, c)
		}
		return result
	}
	status := Filter{Key: "status", Label: "Status"}
	for _, o := range s.Statuses {
		status.Options = append(status.Options, ui.Option{Value: o.Value, Label: o.Label})
	}
	return Resource{
		Slug: s.Slug, Title: s.Title, Intro: s.Intro, Group: GroupMoney, Empty: s.Empty,
		Searchable: true, Columns: columns(s.Columns), Filters: []Filter{status},
		DefaultSort: ui.Sort{Key: s.Order, Desc: true},
		List:        SQL(a.c.Pool, t),
		Get:         SQLRecord(a.c.Pool, t, s.RecordTitle, columns(s.Details)...),
	}
}
