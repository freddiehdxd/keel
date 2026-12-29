package keeltest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/kredis"
)

// RedisURLKey names the setting that points tests at a Redis server.
const RedisURLKey = "KEEL_TEST_REDIS_URL"

// testRedisPrefix starts the key prefix of every test client. Cleanup only
// ever deletes keys under a prefix that starts with it.
const testRedisPrefix = "keeltest_"

// Required reports whether tests must fail, instead of skip, when a service
// ("postgres" or "redis") is not configured. KEEL_TEST_REQUIRE is "1" or
// "all" to require everything, or a comma-separated list of services. The
// dev runner's test command requires both; a CI job without Redis lists
// only postgres.
func Required(service string) bool {
	value := strings.TrimSpace(os.Getenv(RequireKey))
	if value == "1" || value == "all" {
		return true
	}
	for _, s := range strings.Split(value, ",") {
		if strings.TrimSpace(s) == service {
			return true
		}
	}
	return false
}

// NewRedis returns a Redis client whose keys all live under a fresh random
// prefix, keeltest_<random>. When the test ends, the keys under that prefix
// are deleted and nothing else is touched: the database is never flushed, so
// it is safe to point tests at a Redis that holds other data.
//
// When KEEL_TEST_REDIS_URL is unset the test is skipped with a message,
// unless Required("redis"), in which case it fails.
func NewRedis(t testing.TB) *kredis.Client {
	t.Helper()
	url := os.Getenv(RedisURLKey)
	if url == "" {
		msg := RedisURLKey + " is not set: this test needs a real Redis. Set it in .env and run the dev runner's test command."
		if Required("redis") {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	prefix := testRedisPrefix + hex.EncodeToString(b[:])

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := kredis.Open(ctx, kredis.Config{URL: config.Secret(url), Prefix: prefix})
	if err != nil {
		t.Fatalf("connect to the test Redis (%s): %v", RedisURLKey, err)
	}
	t.Cleanup(func() { cleanRedis(t, config.Secret(url), prefix) })
	return client
}

// RedisURL returns the test Redis address, for tests that start a separate
// process against it. Use it together with the prefix of a NewRedis client.
func RedisURL(t testing.TB) string {
	t.Helper()
	return os.Getenv(RedisURLKey)
}

// cleanRedis deletes every key under prefix. It opens its own connection so
// it still works when the test closed its client.
func cleanRedis(t testing.TB, url config.Secret, prefix string) {
	if !strings.HasPrefix(prefix, testRedisPrefix) || len(prefix) <= len(testRedisPrefix) {
		t.Errorf("refusing to clean Redis keys under %q: not a test prefix", prefix)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := kredis.Open(ctx, kredis.Config{URL: url, Prefix: prefix})
	if err != nil {
		t.Logf("could not reconnect to clean up Redis keys under %s: %v", prefix, err)
		return
	}
	defer client.Close()
	// The match pattern is the test's own prefix followed by a colon; the
	// prefix is hex after a fixed word, so it has no glob characters.
	iter := client.Scan(ctx, 0, prefix+":*", 500).Iterator()
	var batch []string
	flush := func() {
		if len(batch) > 0 {
			if err := client.Unlink(ctx, batch...).Err(); err != nil {
				t.Logf("could not delete test keys: %v", err)
			}
			batch = batch[:0]
		}
	}
	for iter.Next(ctx) {
		batch = append(batch, iter.Val())
		if len(batch) >= 500 {
			flush()
		}
	}
	flush()
	if err := iter.Err(); err != nil {
		t.Logf("could not list test keys under %s: %v", prefix, err)
	}
}
