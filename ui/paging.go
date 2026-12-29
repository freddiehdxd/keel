package ui

import (
	"net/http"
	"strconv"
	"strings"
)

// SwapOut is the hx-swap value for content that should fade out before it is
// replaced or removed, such as a deleted table row. Keel's CSS fades
// anything htmx marks as leaving; the delay here gives the fade time to
// finish.
const SwapOut = "outerHTML swap:150ms"

// Sort is a column and a direction to order a list by.
type Sort struct {
	// Key names the column. It is one of the keys the page allows, never
	// raw text from the URL.
	Key string
	// Desc orders from high to low.
	Desc bool
}

// ParseSort reads the order of a list from the request's "sort" parameter:
// "name" for ascending, "-name" for descending. The key must be one of
// allowed, exactly; anything else gives def. That makes the result safe to
// choose a column with, though the caller should still map keys to column
// names rather than use the key as one.
func ParseSort(r *http.Request, def Sort, allowed ...string) Sort {
	value := r.URL.Query().Get("sort")
	s := Sort{Key: value}
	if len(value) > 0 && value[0] == '-' {
		s = Sort{Key: value[1:], Desc: true}
	}
	for _, key := range allowed {
		if key != "" && key == s.Key {
			return s
		}
	}
	return def
}

// Toggle returns the order a click on a column heading gives: ascending for
// a new column, and the other direction for the column already in use.
func (s Sort) Toggle(key string) Sort {
	if s.Key == key {
		return Sort{Key: key, Desc: !s.Desc}
	}
	return Sort{Key: key}
}

// String returns the order as the "sort" parameter writes it.
func (s Sort) String() string {
	if s.Desc && s.Key != "" {
		return "-" + s.Key
	}
	return s.Key
}

// aria returns the aria-sort value of the heading for key.
func (s Sort) aria(key string) string {
	switch {
	case s.Key != key:
		return "none"
	case s.Desc:
		return "descending"
	}
	return "ascending"
}

// icon returns the icon of the heading for key.
func (s Sort) icon(key string) IconName {
	switch {
	case s.Key != key:
		return IconSort
	case s.Desc:
		return IconSortDown
	}
	return IconSortUp
}

// maxPage is the highest page number ParsePage returns. It keeps a number
// from the URL from overflowing when it is multiplied by the page size.
const maxPage = 1000000

// ParsePage reads the page number from the request's "page" parameter. It
// returns 1 for anything that is not a plain positive number.
func ParsePage(r *http.Request) int {
	value := r.URL.Query().Get("page")
	if value == "" {
		return 1
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return 1
		}
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		return 1
	}
	if n > maxPage {
		return maxPage
	}
	return n
}

// Pager describes where a page sits in a list.
type Pager struct {
	// Page is the current page, starting at 1.
	Page int
	// PerPage is how many items a page holds.
	PerPage int
	// Total is how many items the whole list holds.
	Total int
}

// NewPager returns a Pager with its numbers made sane: a page before the
// first becomes the first, a page past the end becomes the last, and a page
// size below 1 becomes 20.
func NewPager(page, perPage, total int) Pager {
	if perPage < 1 {
		perPage = 20
	}
	if total < 0 {
		total = 0
	}
	p := Pager{Page: page, PerPage: perPage, Total: total}
	if p.Page > p.Pages() {
		p.Page = p.Pages()
	}
	if p.Page < 1 {
		p.Page = 1
	}
	return p
}

// Pages returns how many pages there are, at least 1.
func (p Pager) Pages() int {
	if p.PerPage < 1 || p.Total < 1 {
		return 1
	}
	return (p.Total + p.PerPage - 1) / p.PerPage
}

// Offset returns how many items come before the current page, for a query's
// OFFSET.
func (p Pager) Offset() int {
	if p.Page < 1 {
		return 0
	}
	return (p.Page - 1) * p.PerPage
}

// HasPrev reports whether there is a page before this one.
func (p Pager) HasPrev() bool { return p.Page > 1 }

// HasNext reports whether there is a page after this one.
func (p Pager) HasNext() bool { return p.Page < p.Pages() }

// Window returns the page numbers to offer: the first, the last, and the
// current page with its neighbours. A zero stands for a gap.
func (p Pager) Window() []int {
	pages := p.Pages()
	if pages <= 7 {
		out := make([]int, pages)
		for i := range out {
			out[i] = i + 1
		}
		return out
	}
	show := map[int]bool{1: true, pages: true}
	for n := p.Page - 1; n <= p.Page+1; n++ {
		if n >= 1 && n <= pages {
			show[n] = true
		}
	}
	var out []int
	last := 0
	for n := 1; n <= pages; n++ {
		if !show[n] {
			continue
		}
		switch {
		case n-last == 2:
			// One page is missing: show it, a gap would save nothing.
			out = append(out, n-1)
		case n-last > 2:
			out = append(out, 0)
		}
		out = append(out, n)
		last = n
	}
	return out
}

// URLWith returns the request's own address with one query parameter set to
// value, and every other parameter kept. An empty value removes the
// parameter. Use it for the links of a table: its sort headings and its
// pages.
//
// The path is used as the browser sent it, still encoded, so an encoded "#"
// or "?" in it stays encoded. Slashes at its start are reduced to one: a
// link that starts with two is read by browsers as another site.
func URLWith(r *http.Request, key, value string) string {
	q := r.URL.Query()
	if value == "" {
		q.Del(key)
	} else {
		q.Set(key, value)
	}
	path := "/" + strings.TrimLeft(r.URL.EscapedPath(), "/")
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

const (
	pageLinkClass = "inline-flex min-h-11 min-w-11 items-center justify-center gap-1 rounded-control px-3 py-2 text-sm font-medium text-ink-muted transition-colors hover:bg-surface-sunken hover:text-ink " +
		"focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus " +
		"aria-[current=page]:bg-surface-sunken aria-[current=page]:text-ink aria-disabled:cursor-not-allowed aria-disabled:opacity-50 aria-disabled:hover:bg-transparent"
)
