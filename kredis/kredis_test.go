package kredis_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/kredis"
)

func loader(m map[string]string) *config.Loader {
	return config.NewLoaderFrom(func(k string) (string, bool) { v, ok := m[k]; return v, ok })
}

func TestLoadConfig(t *testing.T) {
	l := loader(map[string]string{"REDIS_URL": "redis://127.0.0.1:6379/0", "REDIS_KEY_PREFIX": "my-site_1"})
	cfg := kredis.LoadConfig(l)
	if err := l.Err(); err != nil {
		t.Fatal(err)
	}
	if cfg.Prefix != "my-site_1" || cfg.URL.Reveal() != "redis://127.0.0.1:6379/0" {
		t.Fatalf("cfg = %+v", cfg)
	}

	l = loader(map[string]string{})
	kredis.LoadConfig(l)
	if err := l.Err(); err == nil || !strings.Contains(err.Error(), "REDIS_URL") || !strings.Contains(err.Error(), "REDIS_KEY_PREFIX") {
		t.Fatalf("both settings are required: %v", err)
	}

	// Many sites share one Redis server, so the prefix must be a plain name.
	for _, bad := range []string{"has space", "colon:inside", "star*", "", "ümlaut", strings.Repeat("x", 65)} {
		l = loader(map[string]string{"REDIS_URL": "redis://127.0.0.1:6379/0", "REDIS_KEY_PREFIX": bad})
		kredis.LoadConfig(l)
		if l.Err() == nil {
			t.Errorf("prefix %q was accepted", bad)
		}
	}
}

func TestKeyCarriesThePrefix(t *testing.T) {
	c := keeltest.NewRedis(t)
	key := c.Key("sess", "abc")
	if !strings.HasPrefix(key, c.Prefix()+":") || !strings.HasSuffix(key, ":sess:abc") {
		t.Fatalf("Key = %q with prefix %q", key, c.Prefix())
	}
}

func TestOpenErrorsCarryNothingFromTheURL(t *testing.T) {
	ctx := context.Background()
	_, err := kredis.Open(ctx, kredis.Config{URL: "redis://someone:hunter2@127.0.0.1:1/0", Prefix: "x"})
	if err == nil {
		t.Fatal("expected an error for an address with nothing listening")
	}
	for _, leak := range []string{"hunter2", "someone", "127.0.0.1:1"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("error contains %q: %v", leak, err)
		}
	}
	_, err = kredis.Open(ctx, kredis.Config{URL: "not a url with hunter2", Prefix: "x"})
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("err = %v", err)
	}
	_, err = kredis.Open(ctx, kredis.Config{URL: "redis://127.0.0.1:6379/0", Prefix: "bad prefix"})
	if err == nil {
		t.Fatal("a bad prefix was accepted by Open")
	}
}

func TestTestRedisIsIsolatedAndCleanedUp(t *testing.T) {
	outer := keeltest.NewRedis(t)
	ctx := context.Background()

	// A key that is not under any test prefix must survive other tests'
	// cleanup. It lives under this test's prefix so this test removes it.
	bystander := outer.Key("bystander")
	if err := outer.Set(ctx, bystander, "1", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}

	var innerKey string
	t.Run("inner", func(t *testing.T) {
		inner := keeltest.NewRedis(t)
		if inner.Prefix() == outer.Prefix() {
			t.Fatal("two tests share a prefix")
		}
		innerKey = inner.Key("k")
		if err := inner.Set(ctx, innerKey, "v", time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
	})
	if n, err := outer.Exists(ctx, innerKey).Result(); err != nil || n != 0 {
		t.Fatalf("the inner test's key was not cleaned up (exists=%d, err=%v)", n, err)
	}
	if n, err := outer.Exists(ctx, bystander).Result(); err != nil || n != 1 {
		t.Fatalf("cleanup removed a key outside the inner test's prefix (exists=%d, err=%v)", n, err)
	}
}
