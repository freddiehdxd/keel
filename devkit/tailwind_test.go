package devkit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestTailwindAsset(t *testing.T) {
	cases := []struct {
		goos, goarch string
		musl         bool
		want         string
	}{
		{"windows", "amd64", false, "tailwindcss-windows-x64.exe"},
		{"linux", "amd64", false, "tailwindcss-linux-x64"},
		{"linux", "amd64", true, "tailwindcss-linux-x64-musl"},
		{"linux", "arm64", false, "tailwindcss-linux-arm64"},
		{"linux", "arm64", true, "tailwindcss-linux-arm64-musl"},
		{"darwin", "arm64", false, "tailwindcss-macos-arm64"},
		{"darwin", "amd64", false, "tailwindcss-macos-x64"},
	}
	for _, c := range cases {
		got, err := tailwindAsset(c.goos, c.goarch, c.musl)
		if err != nil {
			t.Errorf("tailwindAsset(%s, %s, %v): %v", c.goos, c.goarch, c.musl, err)
			continue
		}
		if got != c.want {
			t.Errorf("tailwindAsset(%s, %s, %v) = %q, want %q", c.goos, c.goarch, c.musl, got, c.want)
		}
	}
}

func TestTailwindAssetUnsupportedPlatform(t *testing.T) {
	for _, p := range [][2]string{{"plan9", "amd64"}, {"windows", "arm"}, {"linux", "386"}} {
		if _, err := tailwindAsset(p[0], p[1], false); err == nil {
			t.Errorf("tailwindAsset(%s, %s) returned no error", p[0], p[1])
		}
	}
}

func TestEveryAssetHasChecksum(t *testing.T) {
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	platforms := []struct {
		goos, goarch string
		musl         bool
	}{
		{"windows", "amd64", false}, {"linux", "amd64", false}, {"linux", "amd64", true},
		{"linux", "arm64", false}, {"linux", "arm64", true}, {"darwin", "arm64", false}, {"darwin", "amd64", false},
	}
	for _, p := range platforms {
		asset, err := tailwindAsset(p.goos, p.goarch, p.musl)
		if err != nil {
			t.Fatal(err)
		}
		if !hex64.MatchString(tailwindSHA256[asset]) {
			t.Errorf("no valid SHA-256 recorded for %s", asset)
		}
	}
}

// fakeSource returns a tailwindSource whose "release" serves body and whose
// recorded checksum is the hash of good.
func fakeSource(t *testing.T, good, body []byte, calls *int) tailwindSource {
	t.Helper()
	sum := sha256.Sum256(good)
	return tailwindSource{
		version:  "9.9.9",
		sums:     map[string]string{"tailwindcss-linux-x64": hex.EncodeToString(sum[:])},
		cacheDir: t.TempDir(),
		download: func(_ context.Context, _ string, w io.Writer) error {
			*calls++
			_, err := w.Write(body)
			return err
		},
	}
}

func TestEnsureDownloadsAndVerifies(t *testing.T) {
	calls := 0
	src := fakeSource(t, []byte("real binary"), []byte("real binary"), &calls)
	path, err := src.ensure(context.Background(), "linux", "amd64", false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "real binary" {
		t.Fatalf("cached file = %q", got)
	}
	if want := filepath.Join(src.cacheDir, "v9.9.9", "tailwindcss-linux-x64"); path != want {
		t.Fatalf("path = %q, want %q", path, want)
	}

	// A second call must reuse the verified file without downloading.
	if _, err := src.ensure(context.Background(), "linux", "amd64", false); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("downloaded %d times, want 1", calls)
	}
}

func TestEnsureReplacesTamperedCacheFile(t *testing.T) {
	calls := 0
	src := fakeSource(t, []byte("real binary"), []byte("real binary"), &calls)
	dir := filepath.Join(src.cacheDir, "v9.9.9")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "tailwindcss-linux-x64")
	if err := os.WriteFile(bad, []byte("truncat"), 0o755); err != nil {
		t.Fatal(err)
	}

	path, err := src.ensure(context.Background(), "linux", "amd64", false)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "real binary" {
		t.Fatalf("tampered file was kept: %q", got)
	}
	if calls != 1 {
		t.Fatalf("downloaded %d times, want 1", calls)
	}
}

func TestEnsureRefusesDownloadWithWrongChecksum(t *testing.T) {
	calls := 0
	src := fakeSource(t, []byte("real binary"), []byte("evil binary"), &calls)
	path, err := src.ensure(context.Background(), "linux", "amd64", false)
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v, want ErrChecksum", err)
	}
	if path != "" {
		t.Fatalf("returned a path for an unverified binary: %q", path)
	}
	// Nothing may be left behind that a later run could execute.
	entries, _ := os.ReadDir(filepath.Join(src.cacheDir, "v9.9.9"))
	if len(entries) != 0 {
		t.Fatalf("unverified files left in cache: %v", entries)
	}
}

func TestVerifyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	const abc = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if ok, err := verifyFile(p, abc); err != nil || !ok {
		t.Fatalf("verifyFile(good) = %v, %v", ok, err)
	}
	if ok, err := verifyFile(p, "00"+abc[2:]); err != nil || ok {
		t.Fatalf("verifyFile(bad) = %v, %v", ok, err)
	}
}

func TestDownloadHostAllowed(t *testing.T) {
	allowed := []string{
		"https://github.com/tailwindlabs/tailwindcss/releases/download/v4.3.5/x",
		"https://objects.githubusercontent.com/x",
		"https://release-assets.githubusercontent.com/x",
	}
	denied := []string{
		"http://github.com/x",
		"https://github.com.evil.example/x",
		"https://evilgithubusercontent.com/x",
		"https://example.com/x",
	}
	for _, u := range allowed {
		if !downloadURLAllowed(u) {
			t.Errorf("%s should be allowed", u)
		}
	}
	for _, u := range denied {
		if downloadURLAllowed(u) {
			t.Errorf("%s should be denied", u)
		}
	}
}
