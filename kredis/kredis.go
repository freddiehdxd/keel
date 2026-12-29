// Package kredis opens the site's Redis connection and gives every key the
// site's prefix. Sessions and rate limits live in Redis.
//
// Many sites share one Redis server, so each site has its own key prefix
// (REDIS_KEY_PREFIX) and every key Keel writes goes through Client.Key.
package kredis

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/freddiehdxd/keel/config"
)

// Config holds the Redis settings.
type Config struct {
	// URL is the Redis connection string, for example
	// redis://127.0.0.1:6379/0. It is a Secret because it can hold a password.
	URL config.Secret
	// Prefix starts every key the site writes. It keeps sites that share a
	// Redis server apart.
	Prefix string
}

// prefixPattern is what a key prefix may look like: a short plain name.
var prefixPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// LoadConfig reads REDIS_URL and REDIS_KEY_PREFIX. Both are required. The
// prefix may hold letters, digits, hyphens and underscores, at most 64.
func LoadConfig(l *config.Loader) Config {
	cfg := Config{
		URL:    l.Secret("REDIS_URL"),
		Prefix: l.String("REDIS_KEY_PREFIX"),
	}
	if cfg.Prefix != "" && !prefixPattern.MatchString(cfg.Prefix) {
		l.Problem("REDIS_KEY_PREFIX may only contain letters, digits, hyphens and underscores (at most 64)")
	}
	return cfg
}

// Client is a Redis client that knows the site's key prefix. All of
// go-redis's commands are available on it; build keys with Key.
type Client struct {
	*redis.Client
	prefix string
}

// Open connects to Redis and checks that it answers, so a wrong address or
// password fails at startup. Errors contain nothing from the connection
// string.
func Open(ctx context.Context, cfg Config) (*Client, error) {
	if !prefixPattern.MatchString(cfg.Prefix) {
		return nil, errors.New("the Redis key prefix may only contain letters, digits, hyphens and underscores (at most 64)")
	}
	opts, err := redis.ParseURL(cfg.URL.Reveal())
	if err != nil {
		// The parser's message can repeat parts of the URL, so it is dropped.
		return nil, errors.New("REDIS_URL is not a valid Redis connection string (expected redis://HOST:PORT/DB)")
	}
	opts.DialTimeout = 3 * time.Second
	opts.ReadTimeout = 2 * time.Second
	opts.WriteTimeout = 2 * time.Second
	opts.MaxRetries = 1

	client := redis.NewClient(opts)
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, errors.New(describeError(err))
	}
	return &Client{Client: client, prefix: cfg.Prefix}, nil
}

// describeError turns a connection failure into a message with nothing from
// the connection string in it.
func describeError(err error) string {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "wrongpass"), strings.Contains(text, "noauth"), strings.Contains(text, "invalid username-password"), strings.Contains(text, "invalid password"):
		return "Redis rejected the user name or password in the connection string"
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(text, "timeout"):
		return "Redis did not answer in time at the host and port in the connection string"
	}
	return "nothing answered as Redis at the host and port in the connection string"
}

// Prefix returns the site's key prefix, without the trailing colon.
func (c *Client) Prefix() string { return c.prefix }

// Key builds a Redis key from parts, joined by colons and starting with the
// site's prefix: Key("sess", id) is "<prefix>:sess:<id>". Every key the site
// writes must be built with it.
func (c *Client) Key(parts ...string) string {
	return c.prefix + ":" + strings.Join(parts, ":")
}
