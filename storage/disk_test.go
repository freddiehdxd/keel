package storage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// newDisk returns a disk driver in a temporary folder, served by a test
// server so its links can be used.
func newDisk(t testing.TB) (*Disk, *httptest.Server) {
	t.Helper()
	var d *Disk
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { d.Handler().ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	var err error
	d, err = NewDisk(t.TempDir(), srv.URL+DiskPath)
	if err != nil {
		t.Fatal(err)
	}
	return d, srv
}

func TestDiskDriver(t *testing.T) {
	d, srv := newDisk(t)
	testDriver(t, d, srv.Client(), 1<<10, "drivertest")
	left, _ := os.ReadDir(filepath.Join(d.dir, "uploads"))
	if len(left) != 0 {
		t.Errorf("%d unfinished upload(s) left behind", len(left))
	}
}

func TestDiskKeysCannotLeaveTheFolder(t *testing.T) {
	d, srv := newDisk(t)
	ctx := context.Background()
	outside := filepath.Join(filepath.Dir(d.dir), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(outside) })
	for _, key := range []string{"../outside.txt", "a/../../outside.txt", "/etc/passwd", `a\..\..\outside.txt`, "a//b", ".secret", "a/.hidden", "C:/x", ""} {
		if err := d.Put(ctx, Private, key, "text/plain", []byte("x")); err == nil {
			t.Errorf("Put accepted the key %q", key)
		}
		if _, err := d.Read(ctx, Private, key, 0, -1); err == nil {
			t.Errorf("Read accepted the key %q", key)
		}
		if _, err := d.CreateUpload(ctx, Private, key, "text/plain"); err == nil {
			t.Errorf("CreateUpload accepted the key %q", key)
		}
		// The public address takes its key from the request.
		if status, _, body := httpDo(t, srv.Client(), "GET", srv.URL+DiskPath+"/public?k="+key, nil); status == 200 {
			t.Errorf("the public address served %q for the key %q", body, key)
		}
	}
	// The signing key is never served.
	if status, _, _ := httpDo(t, srv.Client(), "GET", srv.URL+DiskPath+"/public?k=.secret", nil); status == 200 {
		t.Error("the signing key was served")
	}
}

func TestDiskServesFilesAsFilesNotPages(t *testing.T) {
	d, srv := newDisk(t)
	ctx := context.Background()
	if err := d.Put(ctx, Private, "k/page.html", "text/html", []byte("<script>alert(1)</script>")); err != nil {
		t.Fatal(err)
	}
	link, _ := d.SignGet(Private, "k/page.html", GetOptions{}, time.Minute)
	status, h, _ := httpDo(t, srv.Client(), "GET", link, nil)
	if status != 200 {
		t.Fatalf("status %d", status)
	}
	if h.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("headers: nosniff=%q policy=%q", h.Get("X-Content-Type-Options"), h.Get("Content-Security-Policy"))
	}
	if !strings.Contains(h.Get("Cache-Control"), "no-store") {
		t.Errorf("a private file may be cached: %q", h.Get("Cache-Control"))
	}
	// Private files are not reachable through the public address.
	if status, _, _ := httpDo(t, srv.Client(), "GET", srv.URL+DiskPath+"/public?k=k/page.html", nil); status == 200 {
		t.Error("a private file was served from the public address")
	}
	// A link signed by another folder's key is refused.
	other, _ := NewDisk(t.TempDir(), srv.URL+DiskPath)
	forged, _ := other.SignGet(Private, "k/page.html", GetOptions{}, time.Minute)
	if status, _, _ := httpDo(t, srv.Client(), "GET", forged, nil); status != http.StatusForbidden {
		t.Errorf("a link signed with another key got status %d", status)
	}
}

func TestDiskKeepsItsKeyAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	a, err := NewDisk(dir, "/x")
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewDisk(dir, "/x")
	if err != nil {
		t.Fatal(err)
	}
	if string(a.key) != string(b.key) || len(a.key) != 32 {
		t.Error("the signing key changed between two starts")
	}
}

func TestDiskIsRefusedOutsideDevelopment(t *testing.T) {
	env := map[string]string{"STORAGE_DRIVER": "disk"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }

	l := config.NewLoaderFrom(lookup)
	LoadConfig(l, false)
	if err := l.Err(); err == nil || !strings.Contains(err.Error(), "STORAGE_DRIVER=disk is only for development builds") {
		t.Errorf("a production build accepted the disk driver: %v", err)
	}

	l = config.NewLoaderFrom(lookup)
	c := LoadConfig(l, true)
	if err := l.Err(); err != nil || c.Driver != DriverDisk || c.Dir == "" {
		t.Errorf("a development build: %+v, %v", c, err)
	}

	// With nothing set, production means R2 and asks for its settings.
	l = config.NewLoaderFrom(func(string) (string, bool) { return "", false })
	LoadConfig(l, false)
	if err := l.Err(); err == nil || !strings.Contains(err.Error(), "R2_BUCKET") {
		t.Errorf("production with no settings: %v", err)
	}
}

// readDir returns how many entries a folder has.
func readDir(dir string) (int, error) {
	entries, err := os.ReadDir(filepath.FromSlash(dir))
	return len(entries), err
}

// countFiles returns how many files are under root, at any depth.
func countFiles(root string) int {
	n := 0
	_ = filepath.WalkDir(filepath.FromSlash(root), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}
