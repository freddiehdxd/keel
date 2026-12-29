package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func loaderFrom(m map[string]string) *Loader {
	return NewLoaderFrom(func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	})
}

func TestRequiredValuesAreReportedTogether(t *testing.T) {
	l := loaderFrom(map[string]string{"PRESENT": "x", "EMPTY": ""})
	_ = l.String("PRESENT")
	_ = l.String("MISSING_ONE")
	_ = l.Secret("MISSING_TWO")
	_ = l.String("EMPTY")
	err := l.Err()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"MISSING_ONE", "MISSING_TWO", "EMPTY"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not name %s: %v", key, err)
		}
	}
	if strings.Contains(err.Error(), "PRESENT") {
		t.Errorf("error names a value that was set: %v", err)
	}
}

func TestNoErrorWhenEverythingIsSet(t *testing.T) {
	l := loaderFrom(map[string]string{"A": "1"})
	if got := l.String("A"); got != "1" {
		t.Fatalf("String = %q", got)
	}
	if err := l.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestErrorsNeverContainValues(t *testing.T) {
	l := loaderFrom(map[string]string{
		"PORT":    "hunter2-not-a-number",
		"DEBUG":   "hunter2-not-a-bool",
		"TIMEOUT": "hunter2-not-a-duration",
	})
	_ = l.Int("PORT")
	_ = l.Bool("DEBUG")
	_ = l.Duration("TIMEOUT")
	err := l.Err()
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error leaks a value: %v", err)
	}
	for _, key := range []string{"PORT", "DEBUG", "TIMEOUT"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not name %s: %v", key, err)
		}
	}
}

func TestDefaultsAndOptional(t *testing.T) {
	l := loaderFrom(map[string]string{"SET": "9", "BLANK": ""})
	if got := l.Int("UNSET", Default("8080")); got != 8080 {
		t.Errorf("Int default = %d", got)
	}
	if got := l.Int("SET", Default("8080")); got != 9 {
		t.Errorf("Int set = %d", got)
	}
	if got := l.String("BLANK", Default("fallback")); got != "fallback" {
		t.Errorf("blank value should use the default, got %q", got)
	}
	if got := l.String("UNSET", Optional()); got != "" {
		t.Errorf("optional unset = %q", got)
	}
	if got := l.Duration("UNSET", Default("15s")); got != 15*time.Second {
		t.Errorf("Duration default = %v", got)
	}
	if got := l.Bool("UNSET", Default("true")); !got {
		t.Error("Bool default = false")
	}
	if err := l.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestTypedValues(t *testing.T) {
	l := loaderFrom(map[string]string{"N": " 42 ", "B": "false", "D": "1m30s", "S": "  keep inner  space  "})
	if got := l.Int("N"); got != 42 {
		t.Errorf("Int = %d", got)
	}
	if got := l.Bool("B"); got {
		t.Error("Bool = true")
	}
	if got := l.Duration("D"); got != 90*time.Second {
		t.Errorf("Duration = %v", got)
	}
	if got := l.String("S"); got != "keep inner  space" {
		t.Errorf("String = %q", got)
	}
	if err := l.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestEnv(t *testing.T) {
	cases := []struct {
		set     bool
		value   string
		want    Env
		wantErr bool
	}{
		{false, "", Production, false},
		{true, "", Production, false},
		{true, "production", Production, false},
		{true, "development", Development, false},
		{true, "test", Test, false},
		{true, "staging", Production, true},
		{true, "Development", Production, true},
	}
	for _, c := range cases {
		m := map[string]string{}
		if c.set {
			m["KEEL_ENV"] = c.value
		}
		l := loaderFrom(m)
		got := l.Env()
		if got != c.want {
			t.Errorf("Env(%q set=%v) = %q, want %q", c.value, c.set, got, c.want)
		}
		if (l.Err() != nil) != c.wantErr {
			t.Errorf("Env(%q) error = %v, wantErr %v", c.value, l.Err(), c.wantErr)
		}
	}
}

func TestSecretNeverPrints(t *testing.T) {
	s := Secret("postgres://user:hunter2@localhost/db")
	type holder struct {
		URL Secret
	}
	h := holder{URL: s}

	var logged bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logged, nil))
	log.Info("config", "url", s, "holder", h)
	text := slog.New(slog.NewTextHandler(&logged, nil))
	text.Info("config", "url", s, "holder", h)

	asJSON, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	outputs := []string{
		fmt.Sprint(s), fmt.Sprintf("%s", s), fmt.Sprintf("%v", s), fmt.Sprintf("%+v", h),
		fmt.Sprintf("%#v", h), fmt.Sprintf("%q", s), fmt.Sprintf("%x", s), fmt.Sprintf("%d", s),
		string(asJSON), logged.String(),
	}
	for _, out := range outputs {
		if strings.Contains(out, "hunter2") {
			t.Errorf("secret leaked: %s", out)
		}
		if strings.Contains(out, "68756e74657232") { // hex of "hunter2"
			t.Errorf("secret leaked as hex: %s", out)
		}
	}
	if s.Reveal() != "postgres://user:hunter2@localhost/db" {
		t.Error("Reveal did not return the real value")
	}
	if !strings.Contains(fmt.Sprint(s), "redacted") {
		t.Errorf("Sprint(secret) = %q", fmt.Sprint(s))
	}
	if Secret("").String() != "" {
		t.Error("an empty secret should print as empty so a missing value is visible")
	}
}

func TestParseDotEnv(t *testing.T) {
	in := strings.Join([]string{
		"# a comment",
		"",
		"A=1",
		`B="x y"`,
		`C='p#q'`,
		"D=a=b",
		"E=pa#ss",
		"export F=1",
		"G=value # trailing comment",
		"H=",
		`I="line\nbreak \"quoted\""`,
		`J='raw\n'`,
		"  K  =  spaced  ",
		"L=postgres://u:p%40ss@127.0.0.1:5432/db?sslmode=disable",
		`M="has # hash"`,
	}, "\r\n")
	got, err := ParseDotEnv(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"A": "1",
		"B": "x y",
		"C": "p#q",
		"D": "a=b",
		"E": "pa#ss",
		"F": "1",
		"G": "value",
		"H": "",
		"I": "line\nbreak \"quoted\"",
		"J": `raw\n`,
		"K": "spaced",
		"L": "postgres://u:p%40ss@127.0.0.1:5432/db?sslmode=disable",
		"M": "has # hash",
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %q, want %q", k, got[k], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d keys, want %d: %v", len(got), len(want), got)
	}
}

func TestParseDotEnvErrors(t *testing.T) {
	cases := map[string]string{
		"A=1\nB=\"unterminated\n": "line 2",
		"A=1\n\nnot a pair\n":     "line 3",
		"1BAD=x\n":                "line 1",
		"A='unterminated\n":       "line 1",
		"A=\"closed\" trailing\n": "line 1",
	}
	for in, want := range cases {
		_, err := ParseDotEnv(strings.NewReader(in))
		if err == nil {
			t.Errorf("ParseDotEnv(%q) returned no error", in)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("ParseDotEnv(%q) error %q does not mention %q", in, err, want)
		}
		if strings.Contains(err.Error(), "unterminated\"") || strings.Contains(err.Error(), "closed") {
			t.Errorf("error leaks the value: %v", err)
		}
	}
}

// Windows editors can put a byte-order mark at the start of a file.
func TestParseDotEnvIgnoresByteOrderMark(t *testing.T) {
	got, err := ParseDotEnv(strings.NewReader("\uFEFFPORT=9000\r\nNAME=x\r\n"))
	if err != nil {
		t.Fatalf("a .env saved with a byte-order mark was rejected: %v", err)
	}
	if got["PORT"] != "9000" || got["NAME"] != "x" {
		t.Fatalf("got %v", got)
	}
}

func TestParseDotEnvEmptyValueWithComment(t *testing.T) {
	got, err := ParseDotEnv(strings.NewReader("A= # optional\nB=\t# also a comment\nC=#not-a-comment\nD= value # c\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "", "B": "", "C": "#not-a-comment", "D": "value"}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %q, want %q", k, got[k], w)
		}
	}
}

func TestProblemIsReportedWithTheRest(t *testing.T) {
	l := loaderFrom(map[string]string{})
	_ = l.String("MISSING")
	l.Problem("SITE_URL must start with https://")
	l.Problem("SITE_URL must start with https://")
	err := l.Err()
	if err == nil || !strings.Contains(err.Error(), "MISSING") || strings.Count(err.Error(), "SITE_URL must start") != 1 {
		t.Fatalf("err = %v", err)
	}
}
