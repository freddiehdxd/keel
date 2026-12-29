package ui

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// A sort key from the URL must be one the caller listed: it usually ends up
// choosing a column in SQL.
func TestParseSortAcceptsOnlyListedKeys(t *testing.T) {
	def := Sort{Key: "created", Desc: true}
	for query, want := range map[string]Sort{
		"":                       def,
		"sort=name":              {Key: "name"},
		"sort=-name":             {Key: "name", Desc: true},
		"sort=email":             {Key: "email"},
		"sort=password":          def,
		"sort=name;drop table x": def,
		"sort=-":                 def,
		"sort=--name":            def,
		"sort=NAME":              def,
		"sort=name&sort=email":   {Key: "name"},
	} {
		r := httptest.NewRequest("GET", "/x?"+strings.ReplaceAll(query, " ", "%20"), nil)
		if got := ParseSort(r, def, "name", "email", "created"); got != want {
			t.Errorf("%q: got %+v, want %+v", query, got, want)
		}
	}
	if got := ParseSort(httptest.NewRequest("GET", "/x?sort=name", nil), def); got != def {
		t.Errorf("with nothing allowed: %+v", got)
	}
}

func TestSortToggleAndText(t *testing.T) {
	s := Sort{Key: "name"}
	if got := s.Toggle("name"); got != (Sort{Key: "name", Desc: true}) {
		t.Errorf("toggle same: %+v", got)
	}
	if got := s.Toggle("name").Toggle("name"); got != s {
		t.Errorf("toggle twice: %+v", got)
	}
	if got := (Sort{Key: "name", Desc: true}).Toggle("email"); got != (Sort{Key: "email"}) {
		t.Errorf("toggle other: %+v", got)
	}
	if s.String() != "name" || (Sort{Key: "name", Desc: true}).String() != "-name" || (Sort{}).String() != "" {
		t.Error("String")
	}
}

func TestParsePage(t *testing.T) {
	for query, want := range map[string]int{
		"": 1, "page=1": 1, "page=7": 7, "page=0": 1, "page=-3": 1, "page=abc": 1, "page=2.5": 1,
		"page=99999999999999999999": 1, "page=1000001": 1000000, "page=+4": 1, "page= 4": 1,
	} {
		r := httptest.NewRequest("GET", "/x?"+strings.ReplaceAll(query, " ", "%20"), nil)
		if got := ParsePage(r); got != want {
			t.Errorf("%q: got %d, want %d", query, got, want)
		}
	}
}

func TestPager(t *testing.T) {
	p := NewPager(3, 20, 95)
	if p.Pages() != 5 || p.Offset() != 40 || !p.HasPrev() || !p.HasNext() {
		t.Errorf("%+v: pages %d offset %d", p, p.Pages(), p.Offset())
	}
	// A page past the end is the last page; nonsense sizes get a default.
	if p := NewPager(1000000, 20, 95); p.Page != 5 || p.Offset() != 80 || p.HasNext() {
		t.Errorf("past the end: %+v", p)
	}
	if p := NewPager(-2, 0, 95); p.Page != 1 || p.PerPage != 20 || p.HasPrev() {
		t.Errorf("nonsense: %+v", p)
	}
	if p := NewPager(1, 20, 0); p.Pages() != 1 || p.Offset() != 0 || p.HasNext() || p.HasPrev() {
		t.Errorf("empty: %+v", p)
	}
	if p := NewPager(3, 20, -5); p.Pages() != 1 || p.Page != 1 {
		t.Errorf("negative total: %+v", p)
	}
	for _, c := range []struct {
		page, pages int
		want        []int
	}{
		{1, 1, []int{1}},
		{1, 5, []int{1, 2, 3, 4, 5}},
		{1, 20, []int{1, 2, 0, 20}},
		{2, 20, []int{1, 2, 3, 0, 20}},
		{4, 20, []int{1, 2, 3, 4, 5, 0, 20}},
		{10, 20, []int{1, 0, 9, 10, 11, 0, 20}},
		{17, 20, []int{1, 0, 16, 17, 18, 19, 20}},
		{20, 20, []int{1, 0, 19, 20}},
	} {
		if got := NewPager(c.page, 10, c.pages*10).Window(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("page %d of %d: %v, want %v", c.page, c.pages, got, c.want)
		}
	}
}

func TestPaginationMarkup(t *testing.T) {
	href := func(n int) string { return "/list?page=" + string(rune('0'+n)) }
	if out := html(t, Pagination(NewPager(1, 10, 7), href), ""); strings.TrimSpace(out) != "" {
		t.Errorf("one page still shows pagination: %q", out)
	}
	out := html(t, Pagination(NewPager(2, 10, 45), href), "")
	has(t, "pagination", out, `<nav`, `aria-label="Pagination"`,
		`href="/list?page=1" rel="prev"`, `href="/list?page=3" rel="next"`,
		`aria-current="page"`, "Previous", "Next")
	if strings.Count(out, "aria-current") != 1 {
		t.Errorf("current page marking:\n%s", out)
	}
	// On the first page there is nowhere to go back to.
	out = html(t, Pagination(NewPager(1, 10, 45), href), "")
	if strings.Contains(out, `rel="prev"`) || !strings.Contains(out, `aria-disabled="true"`) {
		t.Errorf("first page:\n%s", out)
	}
	out = html(t, Pagination(NewPager(5, 10, 45), href), "")
	if strings.Contains(out, `rel="next"`) {
		t.Errorf("last page:\n%s", out)
	}
}

func TestURLWith(t *testing.T) {
	r := httptest.NewRequest("GET", "/videos?q=a+b%26c&page=4&sort=-name", nil)
	for _, c := range []struct{ key, value, want string }{
		{"page", "5", "/videos?page=5&q=a+b%26c&sort=-name"},
		{"sort", "name", "/videos?page=4&q=a+b%26c&sort=name"},
		{"page", "", "/videos?q=a+b%26c&sort=-name"},
		{"tag", `"><x>`, "/videos?page=4&q=a+b%26c&sort=-name&tag=%22%3E%3Cx%3E"},
	} {
		if got := URLWith(r, c.key, c.value); got != c.want {
			t.Errorf("URLWith(%q, %q) = %q, want %q", c.key, c.value, got, c.want)
		}
	}
	if got := URLWith(httptest.NewRequest("GET", "/videos?page=2", nil), "page", ""); got != "/videos" {
		t.Errorf("removing the only parameter: %q", got)
	}
	// The link is built from the path as the browser sent it. A decoded
	// path would turn an encoded "#" or "?" into a real one, and a path
	// that starts with two slashes would be read as another site.
	for target, want := range map[string]string{
		"/tags/c%23?page=1":        "/tags/c%23?page=2",
		"/a%3Fb?x=1":               "/a%3Fb?page=2&x=1",
		"/100%25/x":                "/100%25/x?page=2",
		"/caf%C3%A9":               "/caf%C3%A9?page=2",
		"/%2F%2Fevil.test/members": "/%2F%2Fevil.test/members?page=2",
		"//evil.test/x?sort=name":  "/evil.test/x?page=2&sort=name",
		"///evil.test/x":           "/evil.test/x?page=2",
		"/\\evil.test/x":           "/%5Cevil.test/x?page=2",
	} {
		r := httptest.NewRequest("GET", "http://example.com"+target, nil)
		got := URLWith(r, "page", "2")
		if got != want {
			t.Errorf("URLWith on %s = %q, want %q", target, got, want)
		}
		if strings.HasPrefix(got, "//") || strings.HasPrefix(got, "/\\") {
			t.Errorf("URLWith on %s gave a link to another site: %q", target, got)
		}
	}
}

func TestTableMarkup(t *testing.T) {
	s := Sort{Key: "name", Desc: true}
	head := render2(t, html2(THead(), render2(t, html2(Tr(), render2(t, SortTh("Name", "name", s, "/x?sort=name"))+render2(t, SortTh("Email", "email", s, "/x?sort=email"))+render2(t, html2(Th(), "Plan"))))))
	body := render2(t, html2(TBody(), render2(t, html2(Tr(), render2(t, html2(Td(), "Ana"))))))
	out := html(t, Table("Members"), head+body)
	has(t, "table", out, "<table", "<caption", "Members", "<thead", "<tbody", `scope="col"`,
		`aria-sort="descending"`, `aria-sort="none"`, `<a href="/x?sort=name"`, `<a href="/x?sort=email"`, "<td", "Ana", "overflow-x-auto")
	if strings.Count(out, "aria-sort") != 2 {
		t.Errorf("only sortable headers carry aria-sort:\n%s", out)
	}
	asc := render2(t, SortTh("Name", "name", Sort{Key: "name"}, "/x"))
	if !strings.Contains(asc, `aria-sort="ascending"`) {
		t.Errorf("ascending:\n%s", asc)
	}
	if SwapOut != "outerHTML swap:150ms" {
		t.Errorf("SwapOut = %q", SwapOut)
	}
}
