package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/jobs"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/mail/outbox"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/settings"
	"github.com/freddiehdxd/keel/storage"
)

// site is the parts of Keel a standard panel looks after.
type site struct {
	queue    *jobs.Queue
	box      *outbox.Outbox
	files    *storage.Service
	settings *settings.Store
	disk     *storage.Disk
	sendErr  error
}

func (s *site) Send(context.Context, mail.Message) error { return s.sendErr }

// newSite returns a world whose panel has every standard section.
func newSite(t *testing.T) (*world, *site) {
	t.Helper()
	s := &site{}
	w := newWorld(t, func(w *world, c *Config, a *Admin) {
		if a == nil {
			return
		}
		s.queue = jobs.New(w.pool, w.log, jobs.Options{})
		s.box = outbox.New(w.pool, s.queue, s, w.log, outbox.Options{})
		s.queue.Register("report", func(context.Context, *jobs.Job) error {
			return jobs.Permanent(errors.New("the report could not be built"))
		}, jobs.Kind{})
		s.queue.Register("ok", func(context.Context, *jobs.Job) error { return nil }, jobs.Kind{})
		disk, err := storage.NewDisk(t.TempDir(), storage.DiskPath)
		if err != nil {
			t.Fatal(err)
		}
		s.disk = disk
		s.files = storage.New(w.pool, disk, w.log, storage.Options{})
		s.files.Register(storage.Kind{Name: "pic", MaxSize: 1 << 20, Types: storage.Images})
		t.Cleanup(s.files.Wait)
		s.settings = settings.New(w.pool, settings.Options{})
		a.AddStandard(Standard{
			Jobs: s.queue, Mail: s.box, Files: s.files, Settings: s.settings,
			Editable: []Setting{
				{Key: "site.name", Label: "Site name", Default: "Test Site"},
				{Key: "feature.videos", Label: "Videos", Kind: SettingSwitch},
			},
		})
	})
	w.mux.Handle(storage.DiskPath+"/", s.files.DiskHandler())
	return w, s
}

// upload stores a small picture for an owner and returns its public id.
func (s *site) upload(t *testing.T, w *world, owner int64, name string) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < 64; i++ {
		img.Set(i%8, i/8, color.RGBA{uint8(i * 3), 90, 160, 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(append(data, name...))
	ctx := context.Background()
	up, err := s.files.Begin(ctx, owner, storage.BeginInput{Kind: "pic", Name: name, Size: int64(len(data)), Head: data, Resume: hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	links, err := s.files.PartLinks(ctx, owner, up.ID, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("PUT", links[1], bytes.NewReader(data))
	rec := httptest.NewRecorder()
	w.mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("sending the part: %d %s", rec.Code, rec.Body.String())
	}
	res, err := s.files.Complete(ctx, owner, up.ID)
	if err != nil || res.State != storage.StateReady {
		t.Fatalf("completing: %+v, %v", res, err)
	}
	return up.ID
}

func (w *world) page(t *testing.T, path string) string {
	t.Helper()
	rec := w.get(path, w.boss)
	if rec.Code != 200 {
		t.Fatalf("%s: status %d\n%s", path, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestTheDashboardCountsEachPart(t *testing.T) {
	w, s := newSite(t)
	ctx := context.Background()
	id, _ := s.queue.Enqueue(ctx, "report", nil)
	s.queue.Drain(ctx)
	s.sendErr = errors.New("connection refused")
	s.box.Send(ctx, mail.Message{To: "x@example.com", Subject: "Hello", Text: "t"})
	s.upload(t, w, 1, "cat.png")

	body := w.page(t, "/admin")
	for _, want := range []string{"Dashboard", "Accounts", "Sign-ups", "Active accounts", "Uploads to review", "Jobs failed", "Jobs waiting", "Emails not delivered",
		`aria-label="Sign-ups: 2, in the last 30 days"`, `aria-label="Uploads: 1, in the last 30 days"`, `href="/admin/jobs?status=failed"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the dashboard lacks %q", want)
		}
	}
	// Every section is in the navigation, under its heading.
	for _, want := range []string{">People<", ">Content<", ">System<", `href="/admin/users"`, `href="/admin/security-events"`,
		`href="/admin/uploads"`, `href="/admin/jobs"`, `href="/admin/email"`, `href="/admin/audit"`, `href="/admin/settings"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the navigation lacks %q", want)
		}
	}
	_ = id
}

func TestJobsCanBeRunAgainAndRemoved(t *testing.T) {
	w, s := newSite(t)
	ctx := context.Background()
	failed, _ := s.queue.Enqueue(ctx, "report", map[string]string{"month": "2027-01"})
	done, _ := s.queue.Enqueue(ctx, "ok", nil)
	s.queue.Drain(ctx)
	s.box.Send(ctx, mail.Message{To: "ada@example.com", Subject: "Reset", Text: "SECRET-LINK"})
	var mailJob int64
	w.pool.QueryRow(ctx, `select id from keel.jobs where kind = $1`, outbox.JobKind).Scan(&mailJob)

	body := w.page(t, "/admin/jobs")
	for _, want := range []string{"report", "the report could not be built", "Queue: default", "1 of 5"} {
		if !strings.Contains(body, want) {
			t.Errorf("the jobs page lacks %q", want)
		}
	}
	if body := w.page(t, "/admin/jobs?status=failed"); strings.Contains(body, ">ok<") || !strings.Contains(body, "report") {
		t.Error("the failed filter does not narrow the list")
	}
	// A job's details are shown, except for a kind that holds private ones.
	if body := w.page(t, "/admin/jobs/"+itoa64(failed)); !strings.Contains(body, "2027-01") || !strings.Contains(body, "Run again") {
		t.Error("the failed job's page lacks its details or the run-again button")
	}
	if body := w.page(t, "/admin/jobs/"+itoa64(mailJob)); strings.Contains(body, "SECRET-LINK") || strings.Contains(body, "ada@example.com") {
		t.Error("a waiting email's text or recipient is shown on the job's page")
	}
	// A finished job has no run-again button, and asking anyway is refused in words.
	if body := w.page(t, "/admin/jobs/"+itoa64(done)); strings.Contains(body, "Run again") {
		t.Error("a finished job offers to run again")
	}
	rec := w.post("/admin/jobs/"+itoa64(done)+"/actions/retry", w.boss, nil)
	if msg := w.getWithCookies("/admin/jobs", w.boss, rec); !strings.Contains(msg, "only a job that was given up") {
		t.Error("running a finished job again is not refused in words")
	}

	w.post("/admin/jobs/"+itoa64(failed)+"/actions/retry", w.boss, nil)
	if j, _ := s.queue.Get(ctx, failed); j.Status != jobs.Queued {
		t.Errorf("after Run again the job is %s", j.Status)
	}
	w.post("/admin/jobs/actions", w.boss, url.Values{"action": {"discard"}, "id": {itoa64(failed), itoa64(done)}})
	if _, err := s.queue.Get(ctx, failed); !errors.Is(err, jobs.ErrNotFound) {
		t.Errorf("after Remove: %v", err)
	}
	if rec := w.get("/admin/jobs/abc", w.boss); rec.Code != http.StatusNotFound {
		t.Errorf("a job id that is not a number: status %d", rec.Code)
	}
	got := strings.Join(w.audit(), "\n")
	for _, want := range []string{"jobs action:retry " + itoa64(done) + " false", "jobs action:retry " + itoa64(failed) + " true", "jobs action:discard " + itoa64(failed) + " true"} {
		if !strings.Contains(got, want) {
			t.Errorf("the audit log lacks %q:\n%s", want, got)
		}
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

func TestUploadsAreReviewed(t *testing.T) {
	w, s := newSite(t)
	ctx := context.Background()
	var owner int64
	w.pool.QueryRow(ctx, `select id from keel.users where email = 'member@example.com'`).Scan(&owner)
	keep := s.upload(t, w, owner, "holiday.png")
	bad := s.upload(t, w, owner, "nasty.png")

	body := w.page(t, "/admin/uploads?review=waiting")
	for _, want := range []string{"holiday.png", "nasty.png", "member@example.com", "waiting", "image/png"} {
		if !strings.Contains(body, want) {
			t.Errorf("the review queue lacks %q", want)
		}
	}
	// The file's page shows the file through a signed link.
	body = w.page(t, "/admin/uploads/"+keep)
	if !strings.Contains(body, `alt="Preview of holiday.png"`) || !strings.Contains(body, storage.DiskPath+"/object?") {
		t.Errorf("the file's page has no preview:\n%s", body)
	}

	w.post("/admin/uploads/"+keep+"/actions/approve", w.boss, nil)
	w.post("/admin/uploads/"+bad+"/actions/remove", w.boss, nil)

	body = w.page(t, "/admin/uploads?review=waiting")
	if strings.Contains(body, "holiday.png") || strings.Contains(body, "nasty.png") {
		t.Error("reviewed files are still in the queue")
	}
	if body := w.page(t, "/admin/uploads?review=approved"); !strings.Contains(body, "holiday.png") {
		t.Error("the approved file is not listed as approved")
	}
	if _, err := s.files.File(ctx, bad); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("the removed file still exists: %v", err)
	}
	if _, err := s.files.File(ctx, keep); err != nil {
		t.Errorf("the approved file is gone: %v", err)
	}
	if rec := w.get("/admin/uploads/"+bad, w.boss); rec.Code != http.StatusNotFound {
		t.Errorf("the removed file's page: status %d", rec.Code)
	}
	got := strings.Join(w.audit(), "\n")
	for _, want := range []string{"uploads action:approve " + keep + " true boss@example.com", "uploads action:remove " + bad + " true boss@example.com"} {
		if !strings.Contains(got, want) {
			t.Errorf("the audit log lacks %q:\n%s", want, got)
		}
	}
}

func TestSettingsAreChangedAndRecorded(t *testing.T) {
	w, s := newSite(t)
	ctx := context.Background()
	body := w.page(t, "/admin/settings")
	for _, want := range []string{"Maintenance mode", "Site name", `value="Test Site"`, "Videos"} {
		if !strings.Contains(body, want) {
			t.Errorf("the settings page lacks %q", want)
		}
	}
	rec := w.post("/admin/settings", w.boss, url.Values{"site.name": {"Harbor"}, "maintenance": {"true"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("saving: status %d", rec.Code)
	}
	if !s.settings.Bool(ctx, settings.MaintenanceKey) || s.settings.String(ctx, "site.name", "") != "Harbor" || s.settings.Bool(ctx, "feature.videos") {
		t.Error("the settings were not stored as sent")
	}
	// Saving the same again changes nothing; an unticked switch goes off.
	w.post("/admin/settings", w.boss, url.Values{"site.name": {"Harbor"}, "maintenance": {"true"}})
	w.post("/admin/settings", w.boss, url.Values{"site.name": {"Harbor"}})
	if s.settings.Bool(ctx, settings.MaintenanceKey) {
		t.Error("maintenance mode did not go off")
	}
	// A member cannot change settings.
	if rec := w.post("/admin/settings", w.member, url.Values{"maintenance": {"true"}}); rec.Code != http.StatusNotFound {
		t.Errorf("a member saving settings: status %d", rec.Code)
	}
	if s.settings.Bool(ctx, settings.MaintenanceKey) {
		t.Error("a member switched maintenance mode on")
	}
	want := []string{
		"settings set maintenance true boss@example.com",
		"settings set site.name true boss@example.com",
		"settings set  true boss@example.com",
		"settings set maintenance true boss@example.com",
	}
	if got := w.audit(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("audit log:\n%s", strings.Join(got, "\n"))
	}
}

func TestLogsAreListed(t *testing.T) {
	w, s := newSite(t)
	ctx := context.Background()
	s.box.Send(ctx, mail.Message{To: "ada@example.com", Subject: "Welcome aboard", Text: "SECRET-LINK"})
	s.queue.Drain(ctx)
	w.post("/admin/settings", w.boss, url.Values{"maintenance": {"true"}})

	body := w.page(t, "/admin/email")
	if !strings.Contains(body, "ada@example.com") || !strings.Contains(body, "Welcome aboard") || strings.Contains(body, "SECRET-LINK") {
		t.Error("the email log lists the wrong things")
	}
	body = w.page(t, "/admin/security-events?type=login")
	if !strings.Contains(body, "boss@example.com") || !strings.Contains(body, "member@example.com") {
		t.Error("the security events do not list the logins")
	}
	if body := w.page(t, "/admin/security-events?q=member"); strings.Contains(body, `title="boss@example.com"`) || !strings.Contains(body, `title="member@example.com"`) {
		t.Error("searching the security events does not narrow them")
	}
	body = w.page(t, "/admin/audit")
	if !strings.Contains(body, "settings") || !strings.Contains(body, "maintenance") {
		t.Error("the audit log does not list the change of setting")
	}
	body = w.page(t, "/admin/users?state=active&role=admin")
	if !strings.Contains(body, "boss@example.com") || strings.Contains(body, ">member@example.com<") {
		t.Error("the users filter does not narrow the list")
	}
}

func TestNilPaymentServiceOmitsReports(t *testing.T) {
	w := newWorld(t, func(w *world, c *Config, a *Admin) {
		if a != nil {
			var pay *payments.Service
			a.AddStandard(Standard{Payments: pay})
		}
	})
	body := w.page(t, "/admin")
	for _, label := range []string{"Revenue", "Subscriptions running", "/admin/payments", "/admin/subscriptions"} {
		if strings.Contains(body, label) {
			t.Errorf("dashboard with no payment service shows %q", label)
		}
	}
}

func TestPaymentsInThePanel(t *testing.T) {
	var pay *payments.Service
	w := newWorld(t, func(w *world, c *Config, a *Admin) {
		if a == nil {
			return
		}
		pay = payments.New(w.pool, w.log, payments.Options{
			Plans: []payments.Plan{{ID: "pro", Name: "Pro", Grants: []string{"pro"},
				Prices: []payments.Price{{ID: "pro-life", Amount: 19900, Currency: "usd"}}}},
			Providers: []payments.Provider{cash{}},
		})
		a.AddStandard(Standard{Payments: pay})
	})
	ctx := context.Background()
	var member int64
	w.pool.QueryRow(ctx, `select id from keel.users where email = 'member@example.com'`).Scan(&member)
	if err := pay.Apply(ctx, "cash", payments.PaymentSucceeded{
		EventInfo: payments.EventInfo{EventID: "evt_1", EventType: "paid"}, ProviderID: "pay_123", UserID: member, PriceID: "pro-life", Amount: 19900, Currency: "usd",
	}); err != nil {
		t.Fatal(err)
	}
	body := w.page(t, "/admin/payments")
	for _, want := range []string{"member@example.com", "19900", "USD", "paid", "pay_123"} {
		if !strings.Contains(body, want) {
			t.Errorf("the payments section lacks %q", want)
		}
	}
	if body := w.page(t, "/admin/payments?status=refunded"); strings.Contains(body, "pay_123") {
		t.Error("the status filter does not narrow the payments")
	}
	w.page(t, "/admin/subscriptions")
	body = w.page(t, "/admin")
	for _, want := range []string{"Revenue", "$199.00", "Subscriptions running", ">Money<"} {
		if !strings.Contains(body, want) {
			t.Errorf("the dashboard lacks %q", want)
		}
	}
}

// cash is a provider that sells one-time prices and nothing else.
type cash struct{}

func (cash) Name() string              { return "cash" }
func (cash) Sells(payments.Price) bool { return true }
func (cash) HasPortal() bool           { return false }
func (cash) Checkout(context.Context, payments.CheckoutInput) (string, error) {
	return "", payments.ErrProvider
}
func (cash) Portal(context.Context, payments.PortalInput) (string, error) {
	return "", payments.ErrNoPortal
}
func (cash) ParseWebhook(context.Context, *http.Request) ([]payments.Event, error) { return nil, nil }
