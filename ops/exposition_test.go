package ops

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// sample is one line of metrics output: a name, its labels and a value.
type sample struct {
	name   string
	labels map[string]string
	value  float64
}

// family is one metric with its HELP and TYPE lines and its samples.
type family struct {
	name, help, kind string
	samples          []sample
}

var (
	metricNameRE = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	labelNameRE  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

// parseExposition reads Prometheus text output line by line and is strict
// about it: every line must be a HELP line, a TYPE line or a sample; each
// family has exactly one HELP then one TYPE before its samples; a family's
// samples are together; names and escapes are valid; no series appears
// twice; counters end in _total; and each histogram's buckets add up.
func parseExposition(text string) (map[string]*family, error) {
	if !strings.HasSuffix(text, "\n") {
		return nil, fmt.Errorf("the output does not end with a line break")
	}
	if strings.Contains(text, "\r") {
		return nil, fmt.Errorf("the output holds a carriage return")
	}
	families := map[string]*family{}
	var cur *family
	series := map[string]bool{}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for n, line := range lines {
		fail := func(format string, args ...any) error {
			return fmt.Errorf("line %d (%q): %s", n+1, line, fmt.Sprintf(format, args...))
		}
		switch {
		case line == "":
			return nil, fail("empty line")
		case strings.HasPrefix(line, "# HELP "):
			name, help, ok := strings.Cut(strings.TrimPrefix(line, "# HELP "), " ")
			if !ok || !metricNameRE.MatchString(name) {
				return nil, fail("bad HELP line")
			}
			if _, dup := families[name]; dup {
				return nil, fail("family %s starts twice", name)
			}
			text, err := unescape(help, false)
			if err != nil {
				return nil, fail("HELP text: %v", err)
			}
			cur = &family{name: name, help: text}
			families[name] = cur
		case strings.HasPrefix(line, "# TYPE "):
			name, kind, ok := strings.Cut(strings.TrimPrefix(line, "# TYPE "), " ")
			if !ok || cur == nil || cur.name != name || cur.kind != "" || len(cur.samples) > 0 {
				return nil, fail("TYPE line out of place")
			}
			if kind != "counter" && kind != "gauge" && kind != "histogram" {
				return nil, fail("unknown type %q", kind)
			}
			if kind == "counter" && !strings.HasSuffix(name, "_total") {
				return nil, fail("a counter's name must end in _total")
			}
			cur.kind = kind
		case strings.HasPrefix(line, "#"):
			return nil, fail("a comment that is neither HELP nor TYPE")
		default:
			s, err := parseSample(line)
			if err != nil {
				return nil, fail("%v", err)
			}
			if cur == nil || cur.kind == "" {
				return nil, fail("a sample before its TYPE line")
			}
			switch cur.kind {
			case "histogram":
				suffix, ok := strings.CutPrefix(s.name, cur.name)
				if !ok || (suffix != "_bucket" && suffix != "_sum" && suffix != "_count") {
					return nil, fail("sample %s does not belong to histogram %s", s.name, cur.name)
				}
				if _, has := s.labels["le"]; has != (suffix == "_bucket") {
					return nil, fail("the le label is on the wrong kind of line")
				}
			default:
				if s.name != cur.name {
					return nil, fail("sample %s is inside family %s", s.name, cur.name)
				}
			}
			id := seriesID(s)
			if series[id] {
				return nil, fail("series %s appears twice", id)
			}
			series[id] = true
			if cur.kind == "counter" && (s.value < 0 || math.IsNaN(s.value)) {
				return nil, fail("a counter is negative")
			}
			cur.samples = append(cur.samples, s)
		}
	}
	for _, f := range families {
		if f.kind == "" {
			return nil, fmt.Errorf("family %s has no TYPE line", f.name)
		}
		if f.kind == "histogram" {
			if err := checkHistogram(f); err != nil {
				return nil, fmt.Errorf("histogram %s: %v", f.name, err)
			}
		}
	}
	return families, nil
}

// seriesID identifies a series: its name and its labels in order.
func seriesID(s sample) string {
	keys := make([]string, 0, len(s.labels))
	for k := range s.labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(s.name)
	for _, k := range keys {
		fmt.Fprintf(&b, "|%s=%q", k, s.labels[k])
	}
	return b.String()
}

// unescape reads an escaped HELP text or label value. Only \\ and \n are
// escapes in HELP text; a label value also has \".
func unescape(s string, label bool) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			if label && c == '"' {
				return "", fmt.Errorf("an unescaped quote")
			}
			b.WriteByte(c)
			continue
		}
		i++
		if i == len(s) {
			return "", fmt.Errorf("a backslash at the end")
		}
		switch {
		case s[i] == '\\':
			b.WriteByte('\\')
		case s[i] == 'n':
			b.WriteByte('\n')
		case s[i] == '"' && label:
			b.WriteByte('"')
		default:
			return "", fmt.Errorf("unknown escape \\%c", s[i])
		}
	}
	return b.String(), nil
}

// parseSample reads one sample line: name, optional {labels}, one space,
// a value, and nothing else.
func parseSample(line string) (sample, error) {
	s := sample{labels: map[string]string{}}
	i := strings.IndexAny(line, "{ ")
	if i < 0 {
		return s, fmt.Errorf("no value")
	}
	s.name = line[:i]
	if !metricNameRE.MatchString(s.name) {
		return s, fmt.Errorf("bad metric name %q", s.name)
	}
	rest := line[i:]
	if rest[0] == '{' {
		rest = rest[1:]
		for {
			eq := strings.Index(rest, `="`)
			if eq < 0 {
				return s, fmt.Errorf("a label without a value")
			}
			name := rest[:eq]
			if !labelNameRE.MatchString(name) || strings.HasPrefix(name, "__") {
				return s, fmt.Errorf("bad label name %q", name)
			}
			if _, dup := s.labels[name]; dup {
				return s, fmt.Errorf("label %s appears twice", name)
			}
			rest = rest[eq+2:]
			// The value ends at the first quote that is not escaped.
			end := -1
			for j := 0; j < len(rest); j++ {
				if rest[j] == '\\' {
					j++
					continue
				}
				if rest[j] == '"' {
					end = j
					break
				}
			}
			if end < 0 {
				return s, fmt.Errorf("a label value that does not end")
			}
			value, err := unescape(rest[:end], true)
			if err != nil {
				return s, fmt.Errorf("label %s: %v", name, err)
			}
			s.labels[name] = value
			rest = rest[end+1:]
			if strings.HasPrefix(rest, ",") {
				rest = rest[1:]
				continue
			}
			if strings.HasPrefix(rest, "}") {
				rest = rest[1:]
				break
			}
			return s, fmt.Errorf("labels are not closed")
		}
	}
	if !strings.HasPrefix(rest, " ") || strings.Count(rest, " ") != 1 {
		return s, fmt.Errorf("there must be exactly one space, then the value")
	}
	v, err := strconv.ParseFloat(rest[1:], 64)
	if err != nil {
		return s, fmt.Errorf("bad value %q", rest[1:])
	}
	s.value = v
	return s, nil
}

// checkHistogram checks that, for each set of labels, the buckets rise, end
// with +Inf, and that the +Inf bucket equals the count.
func checkHistogram(f *family) error {
	type hist struct {
		les    []float64
		counts []float64
		sum    *float64
		count  *float64
	}
	groups := map[string]*hist{}
	group := func(s sample) *hist {
		labels := map[string]string{}
		for k, v := range s.labels {
			if k != "le" {
				labels[k] = v
			}
		}
		id := seriesID(sample{labels: labels})
		if groups[id] == nil {
			groups[id] = &hist{}
		}
		return groups[id]
	}
	for _, s := range f.samples {
		g := group(s)
		v := s.value
		switch {
		case strings.HasSuffix(s.name, "_bucket"):
			le, err := strconv.ParseFloat(s.labels["le"], 64)
			if err != nil {
				return fmt.Errorf("bad le %q", s.labels["le"])
			}
			g.les, g.counts = append(g.les, le), append(g.counts, v)
		case strings.HasSuffix(s.name, "_sum"):
			g.sum = &v
		case strings.HasSuffix(s.name, "_count"):
			g.count = &v
		}
	}
	for id, g := range groups {
		if g.sum == nil || g.count == nil || len(g.les) == 0 {
			return fmt.Errorf("%s lacks buckets, a sum or a count", id)
		}
		for i := 1; i < len(g.les); i++ {
			if g.les[i] <= g.les[i-1] || g.counts[i] < g.counts[i-1] {
				return fmt.Errorf("%s: buckets do not rise", id)
			}
		}
		last := len(g.les) - 1
		if !math.IsInf(g.les[last], 1) || g.counts[last] != *g.count {
			return fmt.Errorf("%s: the +Inf bucket is missing or differs from the count", id)
		}
	}
	return nil
}

// find returns the value of the one sample of name with exactly these
// labels, given as "key=value" pairs.
func find(t *testing.T, fams map[string]*family, fam, name string, labels ...string) (float64, bool) {
	t.Helper()
	f := fams[fam]
	if f == nil {
		return 0, false
	}
	want := map[string]string{}
	for _, l := range labels {
		k, v, _ := strings.Cut(l, "=")
		want[k] = v
	}
	for _, s := range f.samples {
		if s.name != name || len(s.labels) != len(want) {
			continue
		}
		same := true
		for k, v := range want {
			if s.labels[k] != v {
				same = false
			}
		}
		if same {
			return s.value, true
		}
	}
	return 0, false
}

func TestTheCheckerRefusesBadOutput(t *testing.T) {
	good := "# HELP a_total Things.\n# TYPE a_total counter\na_total{x=\"1\"} 2\n"
	if _, err := parseExposition(good); err != nil {
		t.Fatalf("good output refused: %v", err)
	}
	bad := map[string]string{
		"no final line break":      "# HELP a_total Things.\n# TYPE a_total counter\na_total 2",
		"an empty line":            "# HELP a_total Things.\n# TYPE a_total counter\n\na_total 2\n",
		"a sample with no TYPE":    "a_total 2\n",
		"a TYPE with no HELP":      "# TYPE a_total counter\na_total 2\n",
		"an unescaped quote":       "# HELP a_total Things.\n# TYPE a_total counter\na_total{x=\"a\"b\"} 2\n",
		"an unknown escape":        "# HELP a_total Things.\n# TYPE a_total counter\na_total{x=\"a\\tb\"} 2\n",
		"a raw line break":         "# HELP a_total Things.\n# TYPE a_total counter\na_total{x=\"a\nb\"} 2\n",
		"a series twice":           "# HELP a_total Things.\n# TYPE a_total counter\na_total{x=\"1\"} 2\na_total{x=\"1\"} 3\n",
		"a family twice":           good + good,
		"a foreign sample":         "# HELP a_total Things.\n# TYPE a_total counter\nb_total 2\n",
		"a bad value":              "# HELP a_total Things.\n# TYPE a_total counter\na_total two\n",
		"a timestamp":              "# HELP a_total Things.\n# TYPE a_total counter\na_total 2 1700000000\n",
		"a bad label name":         "# HELP a_total Things.\n# TYPE a_total counter\na_total{1x=\"1\"} 2\n",
		"empty braces":             "# HELP a_total Things.\n# TYPE a_total counter\na_total{} 2\n",
		"a counter not in _total":  "# HELP a Things.\n# TYPE a counter\na 2\n",
		"a stray comment":          "# hello\n",
		"a histogram that shrinks": "# HELP h Times.\n# TYPE h histogram\nh_bucket{le=\"1\"} 5\nh_bucket{le=\"+Inf\"} 4\nh_sum 1\nh_count 4\n",
		"a histogram without +Inf": "# HELP h Times.\n# TYPE h histogram\nh_bucket{le=\"1\"} 4\nh_sum 1\nh_count 4\n",
	}
	for name, text := range bad {
		if _, err := parseExposition(text); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
