package keeltest

import "testing"

func TestRequired(t *testing.T) {
	cases := []struct {
		env, service string
		want         bool
	}{
		{"", "postgres", false},
		{"1", "postgres", true},
		{"1", "redis", true},
		{"all", "redis", true},
		{"postgres", "postgres", true},
		{"postgres", "redis", false},
		{"postgres,redis", "redis", true},
		{" postgres , redis ", "redis", true},
		{"0", "postgres", false},
	}
	for _, c := range cases {
		t.Setenv(RequireKey, c.env)
		if got := Required(c.service); got != c.want {
			t.Errorf("KEEL_TEST_REQUIRE=%q: Required(%q) = %v, want %v", c.env, c.service, got, c.want)
		}
	}
}
