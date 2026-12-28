package devkit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// TailwindVersion is the Tailwind CSS release every site built with this
// version of Keel uses. Upgrading Keel is how a site gets a new Tailwind.
const TailwindVersion = "4.3.5"

// tailwindSHA256 holds the SHA-256 of each standalone CLI binary for
// TailwindVersion, copied from the release's sha256sums.txt.
var tailwindSHA256 = map[string]string{
	"tailwindcss-linux-arm64":      "ffcd0d21dbd7c605dc12743ff0c0b47debc963c86b399674084c1c8f2c96ecad",
	"tailwindcss-linux-arm64-musl": "564dad3028c029b0c69042c66a7a79873ed7289b73fcb7b37973fbf79cb9a32f",
	"tailwindcss-linux-x64":        "e47695cee3f0d90623a91f3939b08bdee610eb5ad99340adff9d4145b284d6cc",
	"tailwindcss-linux-x64-musl":   "bb050edd13f15006d872a9bb1772b908618a8df6806d30bf095cba26a09e640b",
	"tailwindcss-macos-arm64":      "f3f4f5d1727e2b693b8f1c9a1492b5dd87008c86ea286bee1589cb458e6235fc",
	"tailwindcss-macos-x64":        "a63702686a3ed048b3135d84a73be49ea9d47f880c9b20e54b3ef60934ad8cdf",
	"tailwindcss-windows-x64.exe":  "2803583268c53f4713e89943e211081fddb186c0a4a7d07b5c342c6ae853ec95",
}

// ErrChecksum means a downloaded tool did not match its recorded SHA-256 and
// was discarded.
var ErrChecksum = errors.New("checksum mismatch")

// maxToolBytes caps a tool download so a bad response cannot fill the disk.
const maxToolBytes = 400 << 20

// tailwindAsset returns the release file name of the Tailwind standalone CLI
// for a platform. musl selects the build for Alpine-style Linux.
func tailwindAsset(goos, goarch string, musl bool) (string, error) {
	var arch string
	switch goarch {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "arm64"
	default:
		return "", fmt.Errorf("tailwind has no standalone binary for %s/%s", goos, goarch)
	}
	switch goos {
	case "windows":
		if arch != "x64" {
			return "", fmt.Errorf("tailwind has no standalone binary for %s/%s", goos, goarch)
		}
		return "tailwindcss-windows-x64.exe", nil
	case "linux":
		if musl {
			return "tailwindcss-linux-" + arch + "-musl", nil
		}
		return "tailwindcss-linux-" + arch, nil
	case "darwin":
		return "tailwindcss-macos-" + arch, nil
	}
	return "", fmt.Errorf("tailwind has no standalone binary for %s/%s", goos, goarch)
}

// downloader fetches url and writes the body to w.
type downloader func(ctx context.Context, url string, w io.Writer) error

// tailwindSource describes where a Tailwind binary comes from and where it is
// cached. Tests replace its fields.
type tailwindSource struct {
	version  string
	sums     map[string]string
	cacheDir string
	download downloader
}

// defaultTailwindSource returns the real release, cached under the user's
// cache directory so every site on the machine shares one copy.
func defaultTailwindSource() (tailwindSource, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return tailwindSource{}, fmt.Errorf("find user cache directory: %w", err)
	}
	return tailwindSource{
		version:  TailwindVersion,
		sums:     tailwindSHA256,
		cacheDir: filepath.Join(cache, "keel", "tailwind"),
		download: httpsDownload,
	}, nil
}

// EnsureTailwind returns the path of a Tailwind CLI binary whose SHA-256
// matches the one recorded for TailwindVersion, downloading it on first use.
// A cached file that no longer matches is deleted and fetched again; a
// download that does not match is discarded and reported as ErrChecksum.
func EnsureTailwind(ctx context.Context) (string, error) {
	src, err := defaultTailwindSource()
	if err != nil {
		return "", err
	}
	return src.ensure(ctx, runtime.GOOS, runtime.GOARCH, isMusl())
}

// ensure implements EnsureTailwind for one platform.
func (s tailwindSource) ensure(ctx context.Context, goos, goarch string, musl bool) (string, error) {
	asset, err := tailwindAsset(goos, goarch, musl)
	if err != nil {
		return "", err
	}
	want, ok := s.sums[asset]
	if !ok {
		return "", fmt.Errorf("no checksum recorded for %s", asset)
	}
	dir := filepath.Join(s.cacheDir, "v"+s.version)
	dest := filepath.Join(dir, asset)

	if _, statErr := os.Stat(dest); statErr == nil {
		good, err := verifyFile(dest, want)
		if err != nil {
			return "", err
		}
		if good {
			return dest, nil
		}
		// Truncated or tampered: never run it.
		if err := os.Remove(dest); err != nil {
			return "", fmt.Errorf("remove bad cached tailwind binary: %w", err)
		}
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, asset+".download-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // no-op after a successful rename

	u := "https://github.com/tailwindlabs/tailwindcss/releases/download/v" + s.version + "/" + asset
	fmt.Fprintf(os.Stderr, "keel: downloading Tailwind v%s (%s)\n", s.version, asset)
	dlErr := s.download(ctx, u, tmp)
	closeErr := tmp.Close()
	if dlErr != nil {
		return "", fmt.Errorf("download tailwind: %w", dlErr)
	}
	if closeErr != nil {
		return "", closeErr
	}
	good, err := verifyFile(tmpPath, want)
	if err != nil {
		return "", err
	}
	if !good {
		return "", fmt.Errorf("%w: %s from %s does not match the SHA-256 recorded in Keel; it was not installed", ErrChecksum, asset, u)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		// Another dev process may have installed it at the same moment.
		if good, vErr := verifyFile(dest, want); vErr == nil && good {
			return dest, nil
		}
		return "", err
	}
	return dest, nil
}

// verifyFile reports whether the SHA-256 of the file at path equals wantHex.
func verifyFile(path, wantHex string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == strings.ToLower(wantHex), nil
}

// downloadURLAllowed reports whether a tool may be fetched from rawURL: HTTPS
// only, and only from GitHub's release hosts.
func downloadURLAllowed(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "github.com" || strings.HasSuffix(host, ".githubusercontent.com")
}

// httpsDownload fetches url over HTTPS, following redirects only to hosts
// downloadURLAllowed accepts.
func httpsDownload(ctx context.Context, rawURL string, w io.Writer) error {
	if !downloadURLAllowed(rawURL) {
		return fmt.Errorf("refusing to download from %s", rawURL)
	}
	client := &http.Client{
		Timeout: 10 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return errors.New("too many redirects")
			}
			if !downloadURLAllowed(req.URL.String()) {
				return fmt.Errorf("refusing redirect to %s", req.URL.Host)
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "keel-devkit")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %s", resp.Status)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, maxToolBytes+1))
	if err != nil {
		return err
	}
	if n > maxToolBytes {
		return errors.New("download is larger than expected")
	}
	return nil
}

// isMusl reports whether this Linux system uses musl libc (Alpine and
// similar), which needs Tailwind's musl build.
func isMusl() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	matches, _ := filepath.Glob("/lib/ld-musl-*")
	return len(matches) > 0
}
