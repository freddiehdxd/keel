package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// NoStore marks a response as never to be stored, by browsers or by
// Cloudflare. Use it for anything personal.
func NoStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Del("CDN-Cache-Control")
}

// CachePublic marks a response as cacheable by everyone: browsers keep it
// for browser, and Cloudflare keeps it at the edge for edge. Use it only for
// pages that are identical for every visitor, together with
// web.StaticPolicy. A response that sets a cookie is never marked cacheable;
// it gets NoStore instead, so a personal cookie cannot be served to someone
// else from the cache.
func CachePublic(w http.ResponseWriter, browser, edge time.Duration) {
	if len(w.Header().Values("Set-Cookie")) > 0 {
		NoStore(w)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age="+strconv.Itoa(int(browser.Seconds())))
	w.Header().Set("CDN-Cache-Control", "max-age="+strconv.Itoa(int(edge.Seconds())))
}

// PurgeConfig holds the settings for clearing Cloudflare's cache.
type PurgeConfig struct {
	// ZoneID is the Cloudflare zone the site is in.
	ZoneID string
	// Token is an API token allowed to purge that zone's cache, and nothing
	// else.
	Token config.Secret
}

// LoadPurgeConfig reads CLOUDFLARE_ZONE_ID and CLOUDFLARE_API_TOKEN. Both are
// optional, but they go together. It returns nil when neither is set, which
// means the site does not purge.
func LoadPurgeConfig(l *config.Loader) *PurgeConfig {
	cfg := PurgeConfig{
		ZoneID: l.String("CLOUDFLARE_ZONE_ID", config.Optional()),
		Token:  l.Secret("CLOUDFLARE_API_TOKEN", config.Optional()),
	}
	if (cfg.ZoneID == "") != (cfg.Token == "") {
		l.Problem("CLOUDFLARE_ZONE_ID and CLOUDFLARE_API_TOKEN must be set together or both left empty")
		return nil
	}
	if cfg.ZoneID == "" {
		return nil
	}
	return &cfg
}

// purgeBatch is how many URLs Cloudflare accepts in one purge call.
const purgeBatch = 30

// Purger clears URLs from Cloudflare's cache.
type Purger struct {
	zone     string
	token    config.Secret
	client   *http.Client
	endpoint string
}

// NewPurger returns a Purger for a zone. c may be nil for a client with a
// ten-second timeout.
func NewPurger(zoneID string, token config.Secret, c *http.Client) *Purger {
	if c == nil {
		c = &http.Client{Timeout: 10 * time.Second}
	}
	return &Purger{zone: zoneID, token: token, client: c, endpoint: "https://api.cloudflare.com/client/v4"}
}

// Purge removes the given full URLs from Cloudflare's cache, so the next
// visitor gets a fresh copy. Errors never include the API token or
// Cloudflare's reply.
func (p *Purger) Purge(ctx context.Context, urls ...string) error {
	for start := 0; start < len(urls); start += purgeBatch {
		batch := urls[start:min(start+purgeBatch, len(urls))]
		body, err := json.Marshal(map[string][]string{"files": batch})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint+"/zones/"+p.zone+"/purge_cache", bytes.NewReader(body))
		if err != nil {
			return errors.New("could not build the Cloudflare purge request")
		}
		req.Header.Set("Authorization", "Bearer "+p.token.Reveal())
		req.Header.Set("Content-Type", "application/json")
		resp, err := p.client.Do(req)
		if err != nil {
			return errors.New("Cloudflare could not be reached to purge the cache")
		}
		var answer struct {
			Success bool `json:"success"`
		}
		decodeErr := json.NewDecoder(resp.Body).Decode(&answer)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || decodeErr != nil || !answer.Success {
			return fmt.Errorf("Cloudflare refused the cache purge (HTTP %d); check the zone ID and the API token's permissions", resp.StatusCode)
		}
	}
	return nil
}
