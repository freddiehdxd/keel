package settings

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/keeltest"
)

func TestValuesAreStoredAndDefaulted(t *testing.T) {
	pool := keeltest.NewDB(t, Migrations)
	s := New(pool, Options{})
	ctx := context.Background()

	if got := s.String(ctx, "site.name", "Keel Starter"); got != "Keel Starter" {
		t.Fatalf("an unset value = %q; want the default", got)
	}
	if s.Bool(ctx, "feature.videos") {
		t.Fatal("an unset switch is on")
	}
	if err := s.Set(ctx, "site.name", "Harbor", 7); err != nil {
		t.Fatal(err)
	}
	if err := s.SetBool(ctx, "feature.videos", true, 7); err != nil {
		t.Fatal(err)
	}
	if got := s.String(ctx, "site.name", "x"); got != "Harbor" {
		t.Fatalf("after Set: %q", got)
	}
	if !s.Bool(ctx, "feature.videos") {
		t.Fatal("the switch is still off")
	}
	// Setting again replaces.
	s.SetBool(ctx, "feature.videos", false, 0)
	if s.Bool(ctx, "feature.videos") {
		t.Fatal("the switch is still on")
	}
	var by *int64
	pool.QueryRow(ctx, `select updated_by from keel.settings where key = 'site.name'`).Scan(&by)
	if by == nil || *by != 7 {
		t.Fatalf("updated_by = %v; want 7", by)
	}
}

func TestBadKeysAndValuesAreRefused(t *testing.T) {
	s := New(keeltest.NewDB(t, Migrations), Options{})
	ctx := context.Background()
	for _, key := range []string{"", "Site.Name", "1x", "a b", "x'; drop table keel.settings; --"} {
		if err := s.Set(ctx, key, "v", 0); !errors.Is(err, ErrInvalid) {
			t.Errorf("key %q: %v", key, err)
		}
	}
	if err := s.Set(ctx, "big", string(make([]byte, maxValue+1)), 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("an oversized value: %v", err)
	}
}

func TestAnotherServerSeesAChangeWithinTheTTL(t *testing.T) {
	pool := keeltest.NewDB(t, Migrations)
	now := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	clock := func() time.Time { return now }
	a := New(pool, Options{Now: clock})
	b := New(pool, Options{Now: clock})
	ctx := context.Background()

	if b.Bool(ctx, MaintenanceKey) {
		t.Fatal("on before anything was set")
	}
	a.SetBool(ctx, MaintenanceKey, true, 0)
	if !a.Bool(ctx, MaintenanceKey) {
		t.Fatal("the server that made the change does not see it at once")
	}
	// b remembered "off" a moment ago and keeps saying so for the TTL.
	if b.Bool(ctx, MaintenanceKey) {
		t.Fatal("the other server re-read the table on every call")
	}
	now = now.Add(6 * time.Second)
	if !b.Bool(ctx, MaintenanceKey) {
		t.Fatal("the other server never saw the change")
	}
}

func TestADatabaseHiccupKeepsTheLastValues(t *testing.T) {
	pool := keeltest.NewDB(t, Migrations)
	now := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	s := New(pool, Options{Now: func() time.Time { return now }})
	ctx := context.Background()
	s.SetBool(ctx, MaintenanceKey, true, 0)
	if !s.Bool(ctx, MaintenanceKey) {
		t.Fatal("setup")
	}
	now = now.Add(time.Minute)
	cancelled, cancel := context.WithCancel(ctx)
	cancel() // the read fails
	if !s.Bool(cancelled, MaintenanceKey) {
		t.Fatal("a failed read turned maintenance off")
	}
}

func TestMaintenance(t *testing.T) {
	s := New(keeltest.NewDB(t, Migrations), Options{})
	ctx := context.Background()
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("the page")) })
	h := Maintenance(s, MaintenanceOptions{
		Allow:  func(r *http.Request) bool { return r.Header.Get("X-Admin") == "yes" },
		Exempt: []string{"/login", "/admin", "/static/"},
	})(page)
	get := func(path, admin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-Admin", admin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := get("/pricing", ""); rec.Code != 200 {
		t.Fatalf("maintenance off: status %d", rec.Code)
	}
	s.SetBool(ctx, MaintenanceKey, true, 0)
	rec := get("/pricing", "")
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "300" {
		t.Fatalf("a visitor during maintenance: status %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	for _, path := range []string{"/login", "/admin", "/admin/users", "/static/css/site.css"} {
		if rec := get(path, ""); rec.Code != 200 {
			t.Errorf("%s is not exempt: status %d", path, rec.Code)
		}
	}
	// A path that merely starts with the same letters is not exempt.
	if rec := get("/administrator", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("/administrator passed as exempt: status %d", rec.Code)
	}
	if rec := get("/pricing", "yes"); rec.Code != 200 {
		t.Errorf("an admin during maintenance: status %d", rec.Code)
	}
}
