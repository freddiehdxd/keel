package storage

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/storage/s3fake"
)

// fakeR2 starts a stand-in S3 server and returns a driver pointed at it.
func fakeR2(t testing.TB) (*R2, *s3fake.Server) {
	t.Helper()
	srv := s3fake.New(s3fake.Credentials{AccessKeyID: "test-key", SecretAccessKey: "test-secret"}, "private", "public")
	t.Cleanup(srv.Close)
	d, err := NewR2(R2Config{
		Endpoint: srv.URL, AccessKeyID: "test-key", SecretAccessKey: "test-secret",
		Bucket: "private", PublicBucket: "public", PublicURL: srv.PublicURL("public"),
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return d, srv
}

func TestR2DriverAgainstTheStandIn(t *testing.T) {
	d, srv := fakeR2(t)
	srv.MinPart = 1 << 10
	d.listPage = 2 // so listing parts takes more than one request
	testDriver(t, d, srv.Client(), 1<<10, "drivertest")
	if n := srv.Uploads(); n != 0 {
		t.Errorf("%d unfinished upload(s) left behind", n)
	}
}

// TestR2DriverAgainstARealBucket runs the same checks against Cloudflare R2
// itself. It needs a dev bucket and a key limited to it, in
// KEEL_TEST_R2_ENDPOINT, KEEL_TEST_R2_ACCESS_KEY_ID,
// KEEL_TEST_R2_SECRET_ACCESS_KEY and KEEL_TEST_R2_BUCKET. Without them it is
// skipped, unless KEEL_TEST_REQUIRE lists r2. It only touches keys under a
// prefix of its own and removes them.
func TestR2DriverAgainstARealBucket(t *testing.T) {
	c := R2Config{
		Endpoint:        os.Getenv("KEEL_TEST_R2_ENDPOINT"),
		AccessKeyID:     os.Getenv("KEEL_TEST_R2_ACCESS_KEY_ID"),
		SecretAccessKey: config.Secret(os.Getenv("KEEL_TEST_R2_SECRET_ACCESS_KEY")),
		Bucket:          os.Getenv("KEEL_TEST_R2_BUCKET"),
	}
	if c.Endpoint == "" || c.AccessKeyID == "" || c.SecretAccessKey == "" || c.Bucket == "" {
		for _, s := range strings.Split(os.Getenv("KEEL_TEST_REQUIRE"), ",") {
			if strings.TrimSpace(s) == "r2" {
				t.Fatal("KEEL_TEST_REQUIRE lists r2 but the KEEL_TEST_R2_* settings are not all set")
			}
		}
		t.Skip("no real R2 bucket configured (KEEL_TEST_R2_ENDPOINT, _ACCESS_KEY_ID, _SECRET_ACCESS_KEY, _BUCKET)")
	}
	d, err := NewR2(c)
	if err != nil {
		t.Fatal(err)
	}
	// R2's smallest part is 5 MiB.
	testDriver(t, d, http.DefaultClient, 5<<20, "keeltest")
}

func TestR2SettingsAreChecked(t *testing.T) {
	ok := R2Config{Endpoint: "https://abc.r2.cloudflarestorage.com", AccessKeyID: "k", SecretAccessKey: "s", Bucket: "b"}
	if _, err := NewR2(ok); err != nil {
		t.Fatalf("good settings refused: %v", err)
	}
	bad := map[string]func(*R2Config){
		"plain http":             func(c *R2Config) { c.Endpoint = "http://abc.r2.cloudflarestorage.com" },
		"endpoint with a path":   func(c *R2Config) { c.Endpoint = "https://abc.r2.cloudflarestorage.com/bucket" },
		"no secret":              func(c *R2Config) { c.SecretAccessKey = "" },
		"no bucket":              func(c *R2Config) { c.Bucket = "" },
		"public without a URL":   func(c *R2Config) { c.PublicBucket = "p" },
		"public URL not https":   func(c *R2Config) { c.PublicBucket, c.PublicURL = "p", "http://files.example.com" },
		"public same as private": func(c *R2Config) { c.PublicBucket, c.PublicURL = "b", "https://files.example.com" },
	}
	for name, change := range bad {
		c := ok
		change(&c)
		if _, err := NewR2(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestR2ErrorsNeverHoldTheSecret(t *testing.T) {
	d, srv := fakeR2(t)
	// A wrong secret makes every call fail; the error must not quote it.
	d.creds.SecretAccessKey = "the-wrong-secret-value"
	_, err := d.CreateUpload(context.Background(), Private, "k.bin", "text/plain")
	if err == nil {
		t.Fatal("a request signed with the wrong secret was accepted")
	}
	if strings.Contains(err.Error(), "the-wrong-secret-value") {
		t.Errorf("the error quotes the secret: %v", err)
	}
	var apiErr *apiError
	if !errors.As(err, &apiErr) || apiErr.Code != "SignatureDoesNotMatch" {
		t.Errorf("err = %v", err)
	}
	_ = srv

	// A server that cannot be reached: the error names the address only.
	down, _ := NewR2(R2Config{Endpoint: "https://127.0.0.1:1", AccessKeyID: "k", SecretAccessKey: "another-secret-value", Bucket: "b"})
	_, err = down.Head(context.Background(), Private, "k")
	if err == nil || strings.Contains(err.Error(), "another-secret-value") {
		t.Errorf("err = %v", err)
	}
}

func TestR2AddressesAreLowerCasedForThePolicy(t *testing.T) {
	d, err := NewR2(R2Config{Endpoint: "https://ABC123.R2.CloudflareStorage.com", AccessKeyID: "k", SecretAccessKey: "s",
		Bucket: "b", PublicBucket: "p", PublicURL: "https://Files.Example.com"})
	if err != nil {
		t.Fatal(err)
	}
	p := d.Policy()
	// web.SecureHeaders refuses a source with capital letters, and would
	// stop the site at start-up.
	if p.Connect[0] != "https://abc123.r2.cloudflarestorage.com" || p.Image[1] != "https://files.example.com" {
		t.Errorf("policy = %+v", p)
	}
}

func TestR2Policy(t *testing.T) {
	d, _ := NewR2(R2Config{Endpoint: "https://abc.eu.r2.cloudflarestorage.com/", AccessKeyID: "k", SecretAccessKey: "s",
		Bucket: "b", PublicBucket: "p", PublicURL: "https://files.example.com/"})
	p := d.Policy()
	if len(p.Connect) != 1 || p.Connect[0] != "https://abc.eu.r2.cloudflarestorage.com" {
		t.Errorf("Connect = %v", p.Connect)
	}
	if len(p.Image) != 2 || p.Image[1] != "https://files.example.com" || len(p.Media) != 2 {
		t.Errorf("Image = %v, Media = %v", p.Image, p.Media)
	}
	if got := d.PublicURL("avatar/2026/12/a b.jpg"); got != "https://files.example.com/avatar/2026/12/a%20b.jpg" {
		t.Errorf("PublicURL = %q", got)
	}
}

func TestStandInSwitches(t *testing.T) {
	d, srv := fakeR2(t)
	srv.MinPart = 1
	ctx := context.Background()
	id, err := d.CreateUpload(ctx, Private, "k/switches.bin", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	link, _ := d.SignPart(Private, "k/switches.bin", id, 1, 3, time.Minute)
	srv.FailNextPart(2)
	var got []int
	for i := 0; i < 3; i++ {
		status, _, _ := httpDo(t, srv.Client(), "PUT", link, []byte("abc"))
		got = append(got, status)
	}
	if got[0] != 500 || got[1] != 500 || got[2] != 200 {
		t.Errorf("statuses with two failures asked for: %v", got)
	}
	srv.Slow(300 * time.Millisecond)
	start := time.Now()
	httpDo(t, srv.Client(), "PUT", link, []byte("abc"))
	if time.Since(start) < 300*time.Millisecond {
		t.Error("slow mode did not slow a part down")
	}
	_ = d.AbortUpload(ctx, Private, "k/switches.bin", id)
}
