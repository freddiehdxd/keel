package ops

import (
	"errors"
	"sort"
	"strings"
	"testing"
)

// envMap turns "KEY=value" entries into a map.
func envMap(env []string) map[string]string {
	out := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		out[k] = v
	}
	return out
}

func TestDatabaseURLBecomesChildEnvironment(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want map[string]string
		db   string
	}{
		{
			name: "the usual form",
			url:  "postgres://site:s3cr%40t%2Fpw@db.internal:6432/shop?sslmode=verify-full&sslrootcert=/etc/ca.pem",
			want: map[string]string{
				"PGHOST": "db.internal", "PGPORT": "6432", "PGUSER": "site", "PGPASSWORD": "s3cr@t/pw",
				"PGDATABASE": "shop", "PGSSLMODE": "verify-full", "PGSSLROOTCERT": "/etc/ca.pem",
			},
			db: "shop",
		},
		{
			name: "no port and no password",
			url:  "postgresql://site@localhost/shop",
			want: map[string]string{"PGHOST": "localhost", "PGUSER": "site", "PGDATABASE": "shop"},
			db:   "shop",
		},
		{
			name: "an IPv6 host",
			url:  "postgres://site:pw@[::1]:5433/shop",
			want: map[string]string{"PGHOST": "::1", "PGPORT": "5433", "PGUSER": "site", "PGPASSWORD": "pw", "PGDATABASE": "shop"},
			db:   "shop",
		},
		{
			name: "a socket folder and values given as parameters",
			url:  "postgres:///shop?host=/var/run/postgresql&user=site&password=pw&port=5433",
			want: map[string]string{"PGHOST": "/var/run/postgresql", "PGPORT": "5433", "PGUSER": "site", "PGPASSWORD": "pw", "PGDATABASE": "shop"},
			db:   "shop",
		},
		{
			name: "several hosts",
			url:  "postgres://site:pw@a.internal:5432,b.internal:5433/shop?target_session_attrs=read-write",
			want: map[string]string{
				"PGHOST": "a.internal,b.internal", "PGPORT": "5432,5433", "PGUSER": "site", "PGPASSWORD": "pw",
				"PGDATABASE": "shop", "PGTARGETSESSIONATTRS": "read-write",
			},
			db: "shop",
		},
		{
			name: "settings only pgx understands are left out",
			url:  "postgres://site:pw@localhost/shop?pool_max_conns=4&search_path=public&connect_timeout=5",
			want: map[string]string{"PGHOST": "localhost", "PGUSER": "site", "PGPASSWORD": "pw", "PGDATABASE": "shop", "PGCONNECT_TIMEOUT": "5"},
			db:   "shop",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := parseDatabaseURL(tc.url)
			if err != nil {
				t.Fatal(err)
			}
			got := envMap(c.env)
			delete(got, "PGAPPNAME")
			var keys []string
			for k := range tc.want {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if got[k] != tc.want[k] {
					t.Errorf("%s = %q, want %q", k, got[k], tc.want[k])
				}
				delete(got, k)
			}
			for k, v := range got {
				t.Errorf("unexpected %s=%q", k, v)
			}
			if c.database != tc.db {
				t.Errorf("database = %q, want %q", c.database, tc.db)
			}
		})
	}
}

func TestABadDatabaseURLIsRefusedWithoutRepeatingIt(t *testing.T) {
	for _, raw := range []string{
		"",
		"mysql://site:hunter2pw@localhost/shop",
		"host=localhost user=site password=hunter2pw dbname=shop",
		"postgres://site:hunter2pw@localhost",
		"postgres://site:hunter2pw@localhost:port/shop",
	} {
		_, err := parseDatabaseURL(raw)
		if err == nil {
			t.Errorf("%q was accepted", raw)
			continue
		}
		if strings.Contains(err.Error(), "hunter2pw") || strings.Contains(err.Error(), "localhost") {
			t.Errorf("the error repeats the address: %v", err)
		}
	}
}

func TestScrubHidesThePasswordInEveryForm(t *testing.T) {
	c, err := parseDatabaseURL("postgres://site:s3cr%40t%2Fpw@db.internal/shop")
	if err != nil {
		t.Fatal(err)
	}
	text := `connection to "postgres://site:s3cr%40t%2Fpw@db.internal/shop" failed: password s3cr@t/pw (also s3cr%40t%2Fpw) was wrong`
	got := c.scrub(text)
	for _, secret := range []string{"s3cr@t/pw", "s3cr%40t%2Fpw"} {
		if strings.Contains(got, secret) {
			t.Errorf("scrub left %q in %q", secret, got)
		}
	}
	if !strings.Contains(got, "was wrong") {
		t.Errorf("scrub removed too much: %q", got)
	}
	// A connection without a password changes nothing.
	plain, _ := parseDatabaseURL("postgres://site@localhost/shop")
	if got := plain.scrub("nothing to hide"); got != "nothing to hide" {
		t.Errorf("scrub changed %q", got)
	}
}

func TestAMissingToolSaysHowToInstallIt(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := findTool("", "pg_dump", "PG_DUMP_PATH")
	if !errors.Is(err, ErrToolMissing) {
		t.Fatalf("error = %v, want ErrToolMissing", err)
	}
	for _, want := range []string{"pg_dump", "postgresql-client", "Windows", "Command Line Tools", "PG_DUMP_PATH"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message does not mention %q: %v", want, err)
		}
	}
	_, err = findTool(t.TempDir()+"/nope/pg_dump", "pg_dump", "PG_DUMP_PATH")
	if !errors.Is(err, ErrToolMissing) || !strings.Contains(err.Error(), "PG_DUMP_PATH") {
		t.Fatalf("a wrong configured path: %v", err)
	}
}

func TestPartSizeGrowsSoAFileNeverNeedsTooManyParts(t *testing.T) {
	const mib = int64(1) << 20
	tests := []struct {
		size, base, want int64
	}{
		{size: 10, base: 64 * mib, want: 64 * mib},
		{size: 640_000 * mib, base: 64 * mib, want: 64 * mib},    // exactly 10000 parts
		{size: 640_000*mib + 1, base: 64 * mib, want: 128 * mib}, // one byte more
		{size: 5_000_000 * mib, base: 64 * mib, want: 512 * mib}, // about 4.8 TiB
		{size: 100, base: 0, want: 64 * mib},                     // the default
		{size: 30_000, base: 1, want: 4},                         // a tiny base, as tests use
	}
	for _, tc := range tests {
		if got := partSizeFor(tc.size, tc.base); got != tc.want {
			t.Errorf("partSizeFor(%d, %d) = %d, want %d", tc.size, tc.base, got, tc.want)
		}
		if got := partSizeFor(tc.size, tc.base); (tc.size+got-1)/got > maxParts {
			t.Errorf("partSizeFor(%d, %d) = %d needs more than %d parts", tc.size, tc.base, got, maxParts)
		}
	}
}

func TestSiteNamesAreMadeSafeForAKey(t *testing.T) {
	for in, want := range map[string]string{
		"example":        "example",
		"My Shop!":       "my-shop",
		"shop.example":   "shop-example",
		"../../etc":      "etc",
		"":               "site",
		"___":            "site",
		"keel_test_ab12": "keel-test-ab12",
	} {
		if got := safeSite(in); got != want {
			t.Errorf("safeSite(%q) = %q, want %q", in, got, want)
		}
	}
}
