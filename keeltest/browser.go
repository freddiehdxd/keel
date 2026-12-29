package keeltest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// BrowserKey names the setting that points tests at a browser when it is
// not installed in one of the usual places.
const BrowserKey = "KEEL_TEST_BROWSER"

// findBrowser returns the path of an installed Chrome, Chromium or Edge, or
// "".
func findBrowser() string {
	if p := os.Getenv(BrowserKey); p != "" {
		return p
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if root != "" {
				candidates = append(candidates,
					filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
					filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"))
			}
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// Browser returns the path of an installed Chrome, Chromium or Edge for
// tests that must run JavaScript where it really runs. When none is found
// the test is skipped with a message, unless Required("browser"), in which
// case it fails. KEEL_TEST_BROWSER overrides the search.
func Browser(t testing.TB) string {
	t.Helper()
	bin := findBrowser()
	if bin == "" {
		if Required("browser") {
			t.Fatal("no Chrome, Chromium or Edge found, and KEEL_TEST_REQUIRE asks for a browser; set KEEL_TEST_BROWSER to its path")
		}
		t.Skip("no Chrome, Chromium or Edge found; set KEEL_TEST_BROWSER to its path to run this test")
	}
	return bin
}

// BrowserRun is a browser started by StartBrowser.
type BrowserRun struct {
	name   string
	exited chan error
	mu     sync.Mutex
	stderr strings.Builder
}

// Write collects the browser's error output.
func (b *BrowserRun) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stderr.Write(p)
}

// Name returns the browser program's file name, for log lines.
func (b *BrowserRun) Name() string { return b.name }

// StartBrowser opens url in a headless browser with a throwaway profile and
// stops it when the test ends. extra are more command-line flags. The test
// needs no browser-driving library: the page under test runs its own checks
// and posts what it found back to the test's server; AwaitReport waits for
// that.
//
// The browser runs in real time. Do not add --virtual-time-budget: pages
// that wait on animation frames or keep a connection open hang under it.
func StartBrowser(t testing.TB, url string, extra ...string) *BrowserRun {
	t.Helper()
	bin := Browser(t)
	// The profile lives in a folder of its own. It is removed with a few
	// tries, because the browser's helper processes let go of their files a
	// moment after the browser is stopped.
	profile, err := os.MkdirTemp("", "keel-browser-")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{
		"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--disable-extensions",
		"--disable-background-networking", "--disable-sync", "--mute-audio", "--window-size=1280,900",
		"--user-data-dir=" + profile,
	}
	if runtime.GOOS == "linux" {
		// CI containers run as root, where the browser's sandbox cannot
		// start. The only pages loaded are the test's own.
		args = append([]string{"--no-sandbox"}, args...)
	}
	args = append(args, extra...)
	args = append(args, url)
	run := &BrowserRun{name: filepath.Base(bin), exited: make(chan error, 1)}
	cmd := exec.Command(bin, args...)
	cmd.Stderr = run
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(profile)
		t.Fatalf("starting %s: %v", bin, err)
	}
	done := make(chan struct{})
	go func() {
		err := cmd.Wait()
		run.exited <- err
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
		for i := 0; i < 20 && os.RemoveAll(profile) != nil; i++ {
			time.Sleep(100 * time.Millisecond)
		}
	})
	return run
}

// AwaitReport waits for the page to post its report (the test's server puts
// the body on the channel) and returns it. It fails the test if the browser
// exits first or nothing arrives within timeout.
func (b *BrowserRun) AwaitReport(t testing.TB, report <-chan []byte, timeout time.Duration) []byte {
	t.Helper()
	output := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		s := b.stderr.String()
		if len(s) > 2000 {
			s = s[len(s)-2000:]
		}
		return s
	}
	select {
	case body := <-report:
		return body
	case err := <-b.exited:
		t.Fatalf("%s exited before the page reported: %v\n%s", b.name, err, output())
	case <-time.After(timeout):
		t.Fatalf("the page did not report within %s\n%s", timeout, output())
	}
	return nil
}
