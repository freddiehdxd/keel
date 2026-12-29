package admin

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Table describes a database query for a Resource, so a site can add a
// section without writing the search, filter, sort and paging SQL itself.
//
// Every field is SQL written by the site's own code. Nothing from a request
// ever becomes part of the SQL text: the search text and filter values are
// passed as parameters, and a sort or filter key only chooses between the
// expressions listed here.
type Table struct {
	// From is the FROM clause, with any joins: "videos v join keel.users u
	// on u.id = v.owner_id".
	From string
	// ID is the expression for a row's id: "v.id".
	ID string
	// Columns maps a column key to its SQL expression. Each is shown as
	// text; wrap a timestamp in TimeExpr for a CellTime column.
	Columns map[string]string
	// Search lists the expressions the search box looks in.
	Search []string
	// Filters maps a filter key to an expression that must equal the chosen
	// value.
	Filters map[string]string
	// Conditions maps a filter key and one of its values to a whole
	// condition, for filters that are not a plain "equals":
	// {"state": {"suspended": "u.suspended_at is not null"}}.
	Conditions map[string]map[string]string
	// Sorts maps a column key to the expression to order by, where that
	// differs from the column's own (to order a formatted date by the real
	// one, for example).
	Sorts map[string]string
	// Where is a condition every row must meet.
	Where string
	// Order is the ORDER BY used when the admin has chosen no column.
	// Default: the id, newest first.
	Order string
}

// TimeExpr wraps a timestamp expression so that its text is what a CellTime
// column reads: RFC 3339 in UTC.
func TimeExpr(expr string) string {
	return `to_char((` + expr + `) at time zone 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`
}

// keys returns the table's column keys in a fixed order.
func (t Table) keys() []string {
	keys := make([]string, 0, len(t.Columns))
	for k := range t.Columns {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// selectList returns the SELECT list: the id, then every column as text.
func (t Table) selectList(keys []string) string {
	var b strings.Builder
	b.WriteString("(" + t.ID + ")::text")
	for _, k := range keys {
		b.WriteString(", coalesce((" + t.Columns[k] + ")::text, '')")
	}
	return b.String()
}

// where builds the WHERE clause and its parameters for a query.
func (t Table) where(q Query) (string, []any) {
	var conds []string
	var args []any
	if t.Where != "" {
		conds = append(conds, "("+t.Where+")")
	}
	if q.Search != "" && len(t.Search) > 0 {
		args = append(args, "%"+likeEscape(q.Search)+"%")
		n := "$" + strconv.Itoa(len(args))
		var any []string
		for _, expr := range t.Search {
			any = append(any, "("+expr+")::text ilike "+n)
		}
		conds = append(conds, "("+strings.Join(any, " or ")+")")
	}
	// Filter keys in a fixed order, so the same request always builds the
	// same SQL.
	fkeys := make([]string, 0, len(q.Filters))
	for k := range q.Filters {
		fkeys = append(fkeys, k)
	}
	sort.Strings(fkeys)
	for _, k := range fkeys {
		value := q.Filters[k]
		if cond, ok := t.Conditions[k][value]; ok {
			conds = append(conds, "("+cond+")")
		} else if expr, ok := t.Filters[k]; ok {
			args = append(args, value)
			conds = append(conds, "("+expr+")::text = $"+strconv.Itoa(len(args)))
		}
	}
	if len(conds) == 0 {
		return "", args
	}
	return " where " + strings.Join(conds, " and "), args
}

// orderBy builds the ORDER BY clause. The sort key only picks one of the
// expressions the site listed.
func (t Table) orderBy(q Query) string {
	expr := t.Sorts[q.Sort.Key]
	if expr == "" {
		expr = t.Columns[q.Sort.Key]
	}
	if q.Sort.Key == "" || expr == "" {
		if t.Order != "" {
			return " order by " + t.Order
		}
		return " order by " + t.ID + " desc"
	}
	dir := " asc"
	if q.Sort.Desc {
		dir = " desc"
	}
	return " order by " + expr + dir + " nulls last, " + t.ID + dir
}

// likeEscape makes text match literally inside a LIKE pattern.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// check panics when the table cannot be queried.
func (t Table) check() {
	if strings.TrimSpace(t.From) == "" || strings.TrimSpace(t.ID) == "" || len(t.Columns) == 0 {
		panic("admin: a Table needs From, ID and Columns")
	}
}

// SQL returns a Resource.List that runs the table's query.
func SQL(pool *pgxpool.Pool, t Table) func(ctx context.Context, q Query) (Result, error) {
	t.check()
	keys := t.keys()
	return func(ctx context.Context, q Query) (Result, error) {
		where, args := t.where(q)
		var res Result
		if err := pool.QueryRow(ctx, "select count(*) from "+t.From+where, args...).Scan(&res.Total); err != nil {
			return res, err
		}
		limit := q.Limit
		if limit <= 0 || limit > 1000 {
			limit = 25
		}
		args = append(args, limit, max(q.Offset, 0))
		sql := "select " + t.selectList(keys) + " from " + t.From + where + t.orderBy(q) +
			" limit $" + strconv.Itoa(len(args)-1) + " offset $" + strconv.Itoa(len(args))
		rows, err := pool.Query(ctx, sql, args...)
		if err != nil {
			return res, err
		}
		defer rows.Close()
		for rows.Next() {
			row, err := scanRow(rows, keys)
			if err != nil {
				return res, err
			}
			res.Rows = append(res.Rows, row)
		}
		return res, rows.Err()
	}
}

// scanRow reads the id and the columns of one row.
func scanRow(rows pgx.Row, keys []string) (Row, error) {
	values := make([]string, len(keys)+1)
	dest := make([]any, len(values))
	for i := range values {
		dest[i] = &values[i]
	}
	if err := rows.Scan(dest...); err != nil {
		return Row{}, err
	}
	row := Row{ID: values[0], Cells: make(map[string]string, len(keys))}
	for i, k := range keys {
		row.Cells[k] = values[i+1]
	}
	return row, nil
}

// SQLRecord returns a Resource.Get that loads one row of the table by its
// id. title is the column key used as the page's heading; details are the
// columns shown, in order, with their labels and kinds.
func SQLRecord(pool *pgxpool.Pool, t Table, title string, details ...Column) func(ctx context.Context, id string) (Record, error) {
	t.check()
	keys := t.keys()
	where := "(" + t.ID + ")::text = $1"
	if t.Where != "" {
		where += " and (" + t.Where + ")"
	}
	sql := "select " + t.selectList(keys) + " from " + t.From + " where " + where + " limit 1"
	return func(ctx context.Context, id string) (Record, error) {
		row, err := scanRow(pool.QueryRow(ctx, sql, id), keys)
		if errors.Is(err, pgx.ErrNoRows) {
			return Record{}, ErrNotFound
		}
		if err != nil {
			return Record{}, err
		}
		rec := Record{ID: row.ID, Title: row.Cells[title], Values: row.Cells}
		if rec.Title == "" {
			rec.Title = row.ID
		}
		for _, c := range details {
			d := Detail{Label: c.Label, Value: row.Cells[c.Key], Kind: c.Kind}
			if c.Kind == CellBadge {
				d.Badge = c.Badges[d.Value]
			}
			rec.Details = append(rec.Details, d)
		}
		return rec, nil
	}
}
