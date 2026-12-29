package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/keeltest"
)

// spy wraps a driver to count calls and to fail on request.
type spy struct {
	Driver
	completes  atomic.Int32
	publicPuts atomic.Int32
	failHead   atomic.Int32 // fail this many Head calls
	hangHead   atomic.Bool  // Head waits until its context ends
}

func (s *spy) CompleteUpload(ctx context.Context, b Bucket, key, id string, parts []Part) error {
	s.completes.Add(1)
	return s.Driver.CompleteUpload(ctx, b, key, id, parts)
}

func (s *spy) Head(ctx context.Context, b Bucket, key string) (Object, error) {
	if s.hangHead.Load() {
		<-ctx.Done()
		return Object{}, ctx.Err()
	}
	if s.failHead.Load() > 0 {
		s.failHead.Add(-1)
		return Object{}, errors.New("the storage service is having a bad moment")
	}
	return s.Driver.Head(ctx, b, key)
}

func (s *spy) Put(ctx context.Context, b Bucket, key, typ string, data []byte) error {
	if b == Public {
		s.publicPuts.Add(1)
	}
	return s.Driver.Put(ctx, b, key, typ, data)
}

func (s *spy) Copy(ctx context.Context, from Bucket, fromKey string, to Bucket, toKey string) error {
	if to == Public {
		s.publicPuts.Add(1)
	}
	return s.Driver.Copy(ctx, from, fromKey, to, toKey)
}

type harness struct {
	t    *testing.T
	s    *Service
	d    *Disk
	spy  *spy
	srv  *httptest.Server
	pool *pgxpool.Pool
	now  *time.Time
	mu   sync.Mutex

	onComplete func(ctx context.Context, f *File) error
	completed  atomic.Int32
	allow      func(ctx context.Context, owner int64) error
}

const testPart = 1 << 10

func newHarness(t *testing.T, change ...func(*Options)) *harness {
	t.Helper()
	pool := keeltest.NewDB(t, Migrations)
	d, srv := newDisk(t)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	h := &harness{t: t, d: d, spy: &spy{Driver: d}, srv: srv, pool: pool, now: &now}
	d.now = h.clock
	o := Options{PartSize: testPart, CompleteWait: 5 * time.Second, Now: h.clock}
	for _, c := range change {
		c(&o)
	}
	h.s = New(pool, h.spy, slog.New(slog.NewTextHandler(io.Discard, nil)), o)
	t.Cleanup(h.s.Wait)
	done := func(ctx context.Context, f *File) error {
		h.completed.Add(1)
		if h.onComplete != nil {
			return h.onComplete(ctx, f)
		}
		return nil
	}
	allow := func(ctx context.Context, owner int64) error {
		if h.allow != nil {
			return h.allow(ctx, owner)
		}
		return nil
	}
	small := Variant{Name: "small", Width: 16, Height: 16, Fit: Cover}
	h.s.Register(Kind{Name: "doc", MaxSize: 1 << 20, Types: PDF, OnComplete: done, Allow: allow})
	h.s.Register(Kind{Name: "pic", MaxSize: 1 << 20, Types: Images, Variants: []Variant{small, {Name: "view", Width: 100, Height: 100}}})
	h.s.Register(Kind{Name: "avatar", MaxSize: 1 << 20, Types: Images, Variants: []Variant{small}, DropOriginal: true, Public: true})
	h.s.Register(Kind{Name: "pub", MaxSize: 1 << 20, Types: PDF, Public: true})
	h.s.Register(Kind{Name: "tiny", MaxSize: 1 << 20, Types: Images, Variants: []Variant{small}, MaxPixels: 100})
	h.s.Register(Kind{Name: "tinyface", MaxSize: 1 << 20, Types: Images, Variants: []Variant{small}, MaxPixels: 100, DropOriginal: true})
	h.s.Register(Kind{Name: "vid", MaxSize: 1 << 20, Types: Video})
	return h
}

func (h *harness) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return *h.now
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	*h.now = h.now.Add(d)
}

// pdf returns a PDF-looking file of n bytes.
func pdf(n int, seed string) []byte {
	b := []byte("%PDF-1.7\n" + seed + "\n")
	for len(b) < n {
		b = append(b, seed+"."...)
	}
	return b[:n]
}

// picture returns a PNG of w by h.
func picture(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 5), uint8(y * 5), 120, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// input builds what a browser sends to start an upload of data.
func input(kind, name string, data []byte) BeginInput {
	head := data
	if len(head) > HeadSize {
		head = head[:HeadSize]
	}
	sum := sha256.Sum256(data)
	return BeginInput{Kind: kind, Name: name, Size: int64(len(data)), Head: head, Resume: hex.EncodeToString(sum[:])}
}

// send uploads the numbered parts of data for an upload.
func (h *harness) send(owner int64, up *Upload, data []byte, numbers ...int) {
	h.t.Helper()
	links, err := h.s.PartLinks(context.Background(), owner, up.ID, numbers)
	if err != nil {
		h.t.Fatalf("PartLinks: %v", err)
	}
	for _, n := range numbers {
		start := int64(n-1) * up.PartSize
		end := min(start+up.PartSize, int64(len(data)))
		if status, _, msg := httpDo(h.t, h.srv.Client(), "PUT", links[n], data[start:end]); status != 200 {
			h.t.Fatalf("part %d: status %d: %s", n, status, msg)
		}
	}
}

// store does a whole upload and returns the result of completing it.
func (h *harness) store(owner int64, kind, name string, data []byte) (Result, *Upload) {
	h.t.Helper()
	ctx := context.Background()
	up, err := h.s.Begin(ctx, owner, input(kind, name, data))
	if err != nil {
		h.t.Fatalf("Begin: %v", err)
	}
	numbers := make([]int, up.Parts)
	for i := range numbers {
		numbers[i] = i + 1
	}
	h.send(owner, up, data, numbers...)
	res, err := h.s.Complete(ctx, owner, up.ID)
	if err != nil {
		h.t.Fatalf("Complete: %v", err)
	}
	return res, up
}

func (h *harness) fetch(link string) (int, string, []byte) {
	h.t.Helper()
	if strings.HasPrefix(link, "/") {
		link = h.srv.URL + link
	}
	status, hd, body := httpDo(h.t, h.srv.Client(), "GET", link, nil)
	return status, hd.Get("Content-Disposition"), body
}

func refusal(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func TestSmallFileBecomesReady(t *testing.T) {
	h := newHarness(t)
	data := pdf(700, "small")
	res, up := h.store(7, "doc", "My Report.pdf", data)
	if res.State != StateReady || res.File == nil {
		t.Fatalf("result = %+v", res)
	}
	if up.Parts != 1 || len(up.Done) != 0 {
		t.Errorf("upload = %+v", up)
	}
	f := res.File
	if f.ID != up.ID || f.Owner != 7 || f.Kind != "doc" || f.Name != "My Report.pdf" || f.ContentType != "application/pdf" || f.Size != 700 || f.Public {
		t.Errorf("file = %+v", f)
	}
	if !regexp.MustCompile(`^[a-z2-7]{26}$`).MatchString(f.ID) {
		t.Errorf("the public id %q is not 26 random characters", f.ID)
	}
	var key string
	if err := h.pool.QueryRow(context.Background(), `select object_key from keel.files where public_id = $1`, f.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^doc/2026/12/[a-z2-7]{26}\.pdf$`).MatchString(key) {
		t.Errorf("object key = %q", key)
	}
	if h.completed.Load() != 1 {
		t.Errorf("OnComplete ran %d times", h.completed.Load())
	}

	show, err := h.s.URL(f, URLOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if status, cd, body := h.fetch(show); status != 200 || !bytes.Equal(body, data) || cd != "" {
		t.Errorf("showing: status %d, disposition %q, %d bytes", status, cd, len(body))
	}
	save, _ := h.s.URL(f, URLOptions{Download: true})
	if _, cd, _ := h.fetch(save); !strings.Contains(cd, `filename="My Report.pdf"`) {
		t.Errorf("download disposition = %q", cd)
	}

	got, err := h.s.File(context.Background(), f.ID)
	if err != nil || got.ID != f.ID {
		t.Errorf("File: %+v, %v", got, err)
	}
	list, err := h.s.FilesOf(context.Background(), 7, "doc", 10, 0)
	if err != nil || len(list) != 1 || list[0].ID != f.ID {
		t.Errorf("FilesOf: %+v, %v", list, err)
	}
	if list, _ := h.s.FilesOf(context.Background(), 8, "", 10, 0); len(list) != 0 {
		t.Errorf("another owner sees %d file(s)", len(list))
	}
}

func TestLargeFileGoesInParts(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	data := pdf(2*testPart+300, "large")
	up, err := h.s.Begin(ctx, 7, input("doc", "big.pdf", data))
	if err != nil {
		t.Fatal(err)
	}
	if up.Parts != 3 || up.PartSize != testPart {
		t.Fatalf("upload = %+v", up)
	}
	for name, numbers := range map[string][]int{"none": {}, "zero": {0}, "past the end": {4}, "too many": make([]int, 17)} {
		if _, err := h.s.PartLinks(ctx, 7, up.ID, numbers); refusal(err) != RefusedNumbers {
			t.Errorf("PartLinks with %s: %v", name, err)
		}
	}
	h.send(7, up, data, 1, 3)
	res, err := h.s.Complete(ctx, 7, up.ID)
	if err != nil || res.State != StatePending || len(res.Missing) != 1 || res.Missing[0] != 2 {
		t.Fatalf("completing with part 2 missing: %+v, %v", res, err)
	}
	h.send(7, up, data, 2)
	res, err = h.s.Complete(ctx, 7, up.ID)
	if err != nil || res.State != StateReady {
		t.Fatalf("completing: %+v, %v", res, err)
	}
	link, _ := h.s.URL(res.File, URLOptions{})
	if _, _, body := h.fetch(link); !bytes.Equal(body, data) {
		t.Errorf("the stored file differs from what was sent")
	}
	// Completing again is safe and gives the same file.
	again, err := h.s.Complete(ctx, 7, up.ID)
	if err != nil || again.State != StateReady || again.File.ID != res.File.ID {
		t.Errorf("completing twice: %+v, %v", again, err)
	}
	// Links for a finished upload are no longer handed out.
	if _, err := h.s.PartLinks(ctx, 7, up.ID, []int{1}); !errors.Is(err, ErrNotFound) {
		t.Errorf("PartLinks after finishing: %v", err)
	}
}

func TestPartSizeGrowsToKeepPartsUnderAThousand(t *testing.T) {
	if size, parts := partPlan(10, 8); size != 8 || parts != 2 {
		t.Errorf("partPlan(10, 8) = %d, %d", size, parts)
	}
	if size, parts := partPlan(8, 8); size != 8 || parts != 1 {
		t.Errorf("partPlan(8, 8) = %d, %d", size, parts)
	}
	size, parts := partPlan(100<<30, 8<<20) // 100 GiB
	if parts > 1000 || size < 8<<20 || int64(parts)*size < 100<<30 {
		t.Errorf("partPlan(100 GiB) = %d, %d", size, parts)
	}
}

func TestBeginRefusals(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	good := pdf(500, "x")
	html := []byte("<html><script>alert(1)</script></html>")
	cases := []struct {
		name string
		in   BeginInput
		want string
	}{
		{"unknown kind", input("nope", "a.pdf", good), RefusedKind},
		{"empty file", BeginInput{Kind: "doc", Name: "a.pdf"}, RefusedEmpty},
		{"too large", BeginInput{Kind: "doc", Name: "a.pdf", Size: 1<<20 + 1, Head: good}, RefusedTooLarge},
		{"HTML named like a PDF", input("doc", "a.pdf", html), RefusedType},
		{"a real picture for a PDF kind", input("doc", "a.pdf", picture(8, 8)), RefusedType},
		{"a head shorter than the file", BeginInput{Kind: "doc", Name: "a.pdf", Size: 500, Head: good[:3]}, RefusedType},
	}
	for _, c := range cases {
		if _, err := h.s.Begin(ctx, 7, c.in); refusal(err) != c.want {
			t.Errorf("%s: err = %v, want refusal %q", c.name, err, c.want)
		}
	}
	h.allow = func(context.Context, int64) error { return errors.New("over quota") }
	if _, err := h.s.Begin(ctx, 7, input("doc", "a.pdf", good)); refusal(err) != RefusedNotAllowed {
		t.Errorf("the site's own rule: %v", err)
	}
	var rows int
	_ = h.pool.QueryRow(ctx, `select count(*) from keel.files`).Scan(&rows)
	if rows != 0 {
		t.Errorf("%d row(s) recorded for refused uploads", rows)
	}
}

func TestNameIsCleanedAndNeverUsedAsKey(t *testing.T) {
	h := newHarness(t)
	long := strings.Repeat("ä", 300) + ".pdf"
	for in, want := range map[string]string{
		`..\..\windows\system32\evil.pdf`: "evil.pdf",
		"/etc/passwd":                     "passwd.pdf",
		"a\x00b\r\nc.pdf":                 "abc.pdf",
		"  spaced out .pdf  ":             "spaced out .pdf",
		"":                                "file.pdf",
		"...":                             "file.pdf",
		long:                              strings.Repeat("ä", 196) + ".pdf",
		"setup.exe":                       "setup.exe.pdf",
	} {
		res, _ := h.store(7, "doc", in, pdf(300, in))
		if res.File == nil || res.File.Name != want {
			t.Errorf("name %q became %+v, want %q", in, res.File, want)
		}
	}
	var bad int
	_ = h.pool.QueryRow(context.Background(), `select count(*) from keel.files where object_key !~ '^doc/[0-9]{4}/[0-9]{2}/[a-z2-7]{26}[.]pdf$'`).Scan(&bad)
	if bad != 0 {
		t.Errorf("%d object key(s) do not have the fixed shape", bad)
	}
}

func TestResume(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	data := pdf(2*testPart+10, "resume")
	first, err := h.s.Begin(ctx, 7, input("doc", "r.pdf", data))
	if err != nil {
		t.Fatal(err)
	}
	h.send(7, first, data, 1)
	again, err := h.s.Begin(ctx, 7, input("doc", "r.pdf", data))
	if err != nil || again.ID != first.ID || len(again.Done) != 1 || again.Done[0] != 1 {
		t.Fatalf("starting the same file again: %+v, %v (first %+v)", again, err, first)
	}
	other := pdf(2*testPart+10, "another file of the same size")
	if up, _ := h.s.Begin(ctx, 7, input("doc", "r.pdf", other)); up == nil || up.ID == first.ID {
		t.Errorf("a different file with the same name and size resumed the first upload")
	}
	if up, _ := h.s.Begin(ctx, 8, input("doc", "r.pdf", data)); up == nil || up.ID == first.ID {
		t.Errorf("another account resumed the upload")
	}
	// A client that sends no usable resume value simply starts afresh.
	in := input("doc", "r.pdf", data)
	in.Resume = "not a hash"
	if up, _ := h.s.Begin(ctx, 7, in); up == nil || up.ID == first.ID {
		t.Errorf("a missing resume value resumed an upload")
	}
	h.send(7, again, data, 2, 3)
	if res, err := h.s.Complete(ctx, 7, first.ID); err != nil || res.State != StateReady {
		t.Fatalf("finishing a resumed upload: %+v, %v", res, err)
	}
	// Once finished, the same file starts a new upload.
	if up, _ := h.s.Begin(ctx, 7, input("doc", "r.pdf", data)); up == nil || up.ID == first.ID {
		t.Errorf("a finished upload was resumed")
	}
}

func TestStartingTheSameFileAtOnceGivesOneUpload(t *testing.T) {
	h := newHarness(t)
	data := pdf(600, "same")
	ids := make(chan string, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			up, err := h.s.Begin(context.Background(), 7, input("doc", "s.pdf", data))
			if err != nil {
				t.Errorf("Begin: %v", err)
				return
			}
			ids <- up.ID
		}()
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Errorf("%d uploads for one file", len(seen))
	}
	left, _ := readDir(h.d.dir + "/uploads")
	if left != 1 {
		t.Errorf("%d unfinished upload(s) in storage, want 1", left)
	}
}

func TestCapDiscardsTheOldest(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.MaxUnfinished = 2 })
	ctx := context.Background()
	var ups []*Upload
	for i := 0; i < 3; i++ {
		h.advance(time.Second)
		up, err := h.s.Begin(ctx, 7, input("doc", "c.pdf", pdf(400, string(rune('a'+i)))))
		if err != nil {
			t.Fatal(err)
		}
		ups = append(ups, up)
	}
	if _, err := h.s.Status(ctx, 7, ups[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the oldest upload is still there: %v", err)
	}
	for _, up := range ups[1:] {
		if res, err := h.s.Status(ctx, 7, up.ID); err != nil || res.State != StatePending {
			t.Errorf("a newer upload: %+v, %v", res, err)
		}
	}
	// Another account's uploads do not count.
	if _, err := h.s.Begin(ctx, 8, input("doc", "c.pdf", pdf(400, "z"))); err != nil {
		t.Error(err)
	}
	if res, err := h.s.Status(ctx, 7, ups[1].ID); err != nil || res.State != StatePending {
		t.Errorf("another account's upload pushed one out: %+v, %v", res, err)
	}
}

func TestContentThatDiffersFromItsHeadIsRefused(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	claimed := pdf(600, "claimed")
	up, err := h.s.Begin(ctx, 7, input("doc", "x.pdf", claimed))
	if err != nil {
		t.Fatal(err)
	}
	// The head said PDF; what is uploaded is a page with a script, of the
	// same length.
	evil := append([]byte("<html><script>alert(1)</script>"), make([]byte, 600)...)[:600]
	h.send(7, up, evil, 1)
	res, err := h.s.Complete(ctx, 7, up.ID)
	if err != nil || res.State != StateRefused || res.Reason != RefusedType {
		t.Fatalf("result = %+v, %v", res, err)
	}
	var key string
	_ = h.pool.QueryRow(ctx, `select object_key from keel.files where public_id = $1`, up.ID).Scan(&key)
	if _, err := h.d.Head(ctx, Private, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("the refused object is still stored: %v", err)
	}
	if _, err := h.s.File(ctx, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a refused upload is offered as a file: %v", err)
	}
	if h.completed.Load() != 0 {
		t.Error("OnComplete ran for a refused upload")
	}
	// The refusal can be read for a while, then the row goes.
	if res, _ := h.s.Status(ctx, 7, up.ID); res.State != StateRefused {
		t.Errorf("status = %+v", res)
	}
	h.advance(2 * time.Hour)
	if err := h.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.Status(ctx, 7, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the refused row was not cleaned up: %v", err)
	}
}

func TestPictureVariants(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	res, _ := h.store(7, "pic", "photo.png", picture(60, 40))
	if res.State != StateReady {
		t.Fatalf("result = %+v", res)
	}
	f := res.File
	if f.Width != 60 || f.Height != 40 || len(f.Variants) != 2 || !f.OriginalKept {
		t.Fatalf("file = %+v", f)
	}
	link, err := h.s.URL(f, URLOptions{Variant: "small"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, body := h.fetch(link)
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(body)); err != nil || cfg.Width != 16 || cfg.Height != 16 {
		t.Errorf("the small variant: %+v, %v", cfg, err)
	}
	if _, err := h.s.URL(f, URLOptions{Variant: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown variant: %v", err)
	}
	if h.spy.publicPuts.Load() != 0 {
		t.Error("a private kind wrote to the public bucket")
	}

	// An avatar keeps only its re-encoded variants, in the public bucket.
	res, _ = h.store(7, "avatar", "me.png", picture(50, 50))
	if res.State != StateReady || res.File.OriginalKept || !res.File.Public {
		t.Fatalf("avatar = %+v", res)
	}
	var key string
	_ = h.pool.QueryRow(ctx, `select object_key from keel.files where public_id = $1`, res.File.ID).Scan(&key)
	for _, b := range []Bucket{Private, Public} {
		if _, err := h.d.Head(ctx, b, key); !errors.Is(err, ErrNotFound) {
			t.Errorf("the avatar's original is still stored in bucket %d: %v", b, err)
		}
	}
	if _, err := h.s.URL(res.File, URLOptions{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("the dropped original has a link: %v", err)
	}
	link, _ = h.s.URL(res.File, URLOptions{Variant: "small"})
	if !strings.Contains(link, "/public?") {
		t.Errorf("a public variant's link is %q", link)
	}
	if status, _, _ := h.fetch(link); status != 200 {
		t.Errorf("the public variant: status %d", status)
	}
}

func TestPublicFilesArePublishedOnlyAfterTheChecks(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	// A refused upload of a public kind never touches the public bucket.
	claimed := pdf(600, "claimed")
	up, _ := h.s.Begin(ctx, 7, input("pub", "x.pdf", claimed))
	h.send(7, up, bytes.Repeat([]byte("<script>"), 75), 1)
	if res, _ := h.s.Complete(ctx, 7, up.ID); res.State != StateRefused {
		t.Fatalf("result = %+v", res)
	}
	if n := h.spy.publicPuts.Load(); n != 0 {
		t.Fatalf("%d write(s) to the public bucket for a refused upload", n)
	}
	// A good one is moved there, and its link is permanent.
	data := pdf(600, "good")
	res, _ := h.store(7, "pub", "ok.pdf", data)
	if res.State != StateReady || !res.File.Public {
		t.Fatalf("result = %+v", res)
	}
	link, _ := h.s.URL(res.File, URLOptions{})
	if !strings.Contains(link, "/public?") {
		t.Errorf("link = %q", link)
	}
	if _, _, body := h.fetch(link); !bytes.Equal(body, data) {
		t.Error("the public file differs from what was sent")
	}
	var key string
	_ = h.pool.QueryRow(ctx, `select object_key from keel.files where public_id = $1`, res.File.ID).Scan(&key)
	if _, err := h.d.Head(ctx, Private, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("a private copy was left behind: %v", err)
	}
}

func TestPicturesThatCannotBeResized(t *testing.T) {
	h := newHarness(t)
	big := picture(20, 20) // 400 pixels against a limit of 100
	broken := picture(30, 30)
	broken = broken[:len(broken)-40]

	// A kind that keeps only the resized copies has nothing to keep when
	// they cannot be made, so the upload is refused.
	res, _ := h.store(7, "tinyface", "big.png", big)
	if res.State != StateRefused || res.Reason != RefusedPixels {
		t.Errorf("over the pixel limit, variants only: %+v", res)
	}
	res, _ = h.store(7, "avatar", "broken.png", broken)
	if res.State != StateRefused || res.Reason != RefusedPicture {
		t.Errorf("a truncated picture, variants only: %+v", res)
	}
	if n := countFiles(h.d.dir + "/objects"); n != 0 {
		t.Errorf("%d object(s) left by refused pictures", n)
	}

	// A kind that keeps the uploaded file keeps it: the visitor's photo is
	// stored as it is, without the variants.
	for name, c := range map[string]struct {
		kind string
		data []byte
	}{"over the pixel limit": {"tiny", big}, "a truncated picture": {"pic", broken}} {
		res, _ := h.store(7, c.kind, "photo.png", c.data)
		if res.State != StateReady || res.File == nil || !res.File.OriginalKept || len(res.File.Variants) != 0 {
			t.Errorf("%s, original kept: %+v", name, res)
			continue
		}
		link, _ := h.s.URL(res.File, URLOptions{})
		if _, _, body := h.fetch(link); !bytes.Equal(body, c.data) {
			t.Errorf("%s: the stored file differs from what was sent", name)
		}
		if _, err := h.s.URL(res.File, URLOptions{Variant: "small"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: a variant that was never made has a link: %v", name, err)
		}
	}
}

func TestAProgramThatPassesForAVideoIsNeverDownloadedAsAProgram(t *testing.T) {
	h := newHarness(t)
	// A real video header, under a name that claims to be a program.
	data := append([]byte("\x00\x00\x00\x20ftypisom\x00\x00\x02\x00isomiso2avc1mp41"), make([]byte, 400)...)
	res, _ := h.store(7, "vid", "setup.exe", data)
	if res.State != StateReady || res.File.Name != "setup.exe.mp4" {
		t.Fatalf("result = %+v", res)
	}
	link, _ := h.s.URL(res.File, URLOptions{Download: true})
	if _, cd, _ := h.fetch(link); !strings.Contains(cd, `filename="setup.exe.mp4"`) || strings.Contains(cd, `.exe"`) {
		t.Errorf("download name: %q", cd)
	}
	// A program with the right letters in its header is not a video at all.
	exe := append([]byte("MZ\x90\x00ftypisom"), make([]byte, 400)...)
	if _, err := h.s.Begin(context.Background(), 7, input("vid", "setup.exe", exe)); refusal(err) != RefusedType {
		t.Errorf("a program with ftyp in its header: %v", err)
	}
}

func TestManyCompletesAtOnceGiveOneFile(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	data := pdf(900, "race")
	up, _ := h.s.Begin(ctx, 7, input("doc", "race.pdf", data))
	h.send(7, up, data, 1)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := h.s.Complete(ctx, 7, up.ID)
			if err != nil || res.State != StateReady || res.File.ID != up.ID {
				t.Errorf("Complete: %+v, %v", res, err)
			}
		}()
	}
	wg.Wait()
	if n := h.spy.completes.Load(); n != 1 {
		t.Errorf("the upload was finished %d times in storage", n)
	}
	if n := h.completed.Load(); n != 1 {
		t.Errorf("OnComplete ran %d times", n)
	}
}

func TestAnInterruptedCheckIsPickedUpAgain(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	data := pdf(900, "interrupted")

	// The storage service fails just after the upload was joined. Nothing
	// is lost: asking again carries on from there.
	up, _ := h.s.Begin(ctx, 7, input("doc", "i.pdf", data))
	h.send(7, up, data, 1)
	h.spy.failHead.Store(1)
	res, err := h.s.Complete(ctx, 7, up.ID)
	if err != nil || res.State != StatePending {
		t.Fatalf("with storage failing: %+v, %v", res, err)
	}
	res, err = h.s.Complete(ctx, 7, up.ID)
	if err != nil || res.State != StateReady {
		t.Fatalf("asking again: %+v, %v", res, err)
	}

	// The server stopped in the middle of a check: the row says "checking"
	// and nobody is. Cleanup finishes the job.
	data = pdf(900, "abandoned")
	up, _ = h.s.Begin(ctx, 7, input("doc", "j.pdf", data))
	h.send(7, up, data, 1)
	if _, err := h.pool.Exec(ctx, `update keel.files set status = 'checking', check_started_at = $2 where public_id = $1`, up.ID, h.clock()); err != nil {
		t.Fatal(err)
	}
	if res, _ := h.s.Status(ctx, 7, up.ID); res.State != StateChecking {
		t.Fatalf("status = %+v", res)
	}
	if err := h.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if res, _ := h.s.Status(ctx, 7, up.ID); res.State != StateChecking {
		t.Errorf("a check that only just started was taken over: %+v", res)
	}
	h.advance(11 * time.Minute)
	if err := h.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if res, _ := h.s.Status(ctx, 7, up.ID); res.State != StateReady {
		t.Errorf("after cleanup: %+v", res)
	}
}

func TestOnCompleteFailureRemovesTheFile(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.onComplete = func(context.Context, *File) error { return errors.New("the site said no") }
	res, up := h.store(7, "doc", "no.pdf", pdf(500, "no"))
	if res.State != StateRefused || res.Reason != RefusedSite {
		t.Fatalf("result = %+v", res)
	}
	if _, err := h.s.File(ctx, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the file exists: %v", err)
	}
	if n := countFiles(h.d.dir + "/objects"); n != 0 {
		t.Errorf("%d object(s) left", n)
	}
}

func TestOtherAccountsGetNotFound(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	data := pdf(500, "mine")
	up, _ := h.s.Begin(ctx, 7, input("doc", "mine.pdf", data))
	if _, err := h.s.PartLinks(ctx, 8, up.ID, []int{1}); !errors.Is(err, ErrNotFound) {
		t.Errorf("PartLinks: %v", err)
	}
	if _, err := h.s.Complete(ctx, 8, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Complete: %v", err)
	}
	if _, err := h.s.Status(ctx, 8, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Status: %v", err)
	}
	if err := h.s.Cancel(ctx, 8, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Cancel: %v", err)
	}
	for _, id := range []string{"", "nope", strings.Repeat("a", 26), "'; drop table keel.files; --"} {
		if _, err := h.s.Status(ctx, 7, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Status(%q): %v", id, err)
		}
	}
	// The owner is unaffected.
	if res, err := h.s.Status(ctx, 7, up.ID); err != nil || res.State != StatePending {
		t.Errorf("the owner's status: %+v, %v", res, err)
	}
}

func TestCancelAndDelete(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	data := pdf(2*testPart, "cancel")
	up, _ := h.s.Begin(ctx, 7, input("doc", "c.pdf", data))
	h.send(7, up, data, 1)
	if err := h.s.Cancel(ctx, 7, up.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.Status(ctx, 7, up.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("after cancel: %v", err)
	}
	if n, _ := readDir(h.d.dir + "/uploads"); n != 0 {
		t.Errorf("%d unfinished upload(s) left in storage after cancel", n)
	}

	res, _ := h.store(7, "pic", "p.png", picture(40, 40))
	if err := h.s.Cancel(ctx, 7, res.File.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cancelling a finished file: %v", err)
	}
	if err := h.s.Delete(ctx, res.File.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.File(ctx, res.File.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	var rows int
	_ = h.pool.QueryRow(ctx, `select (select count(*) from keel.files) + (select count(*) from keel.file_variants)`).Scan(&rows)
	if rows != 0 {
		t.Errorf("%d row(s) left", rows)
	}
	if n := countFiles(h.d.dir + "/objects"); n != 0 {
		t.Errorf("%d object(s) left in storage", n)
	}
	if err := h.s.Delete(ctx, res.File.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
}

func TestDeletingAnAccountRemovesItsFiles(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.store(7, "pic", "p.png", picture(40, 40))
	pending, _ := h.s.Begin(ctx, 7, input("doc", "half.pdf", pdf(500, "half")))
	kept, _ := h.store(8, "doc", "other.pdf", pdf(500, "other"))

	err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error { return h.s.DeleteOwner(ctx, tx, 7) })
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := h.s.FilesOf(ctx, 7, "", 10, 0); len(list) != 0 {
		t.Errorf("the deleted account still has %d file(s)", len(list))
	}
	if _, err := h.s.Status(ctx, 7, pending.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("its unfinished upload: %v", err)
	}
	if _, err := h.s.Begin(ctx, 7, input("doc", "new.pdf", pdf(500, "new"))); refusal(err) != RefusedGone {
		t.Errorf("a deleted account started an upload: %v", err)
	}
	if err := h.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	var rows int
	_ = h.pool.QueryRow(ctx, `select count(*) from keel.files where owner_id = 7`).Scan(&rows)
	if rows != 0 {
		t.Errorf("%d row(s) left for the deleted account", rows)
	}
	if n := countFiles(h.d.dir + "/objects"); n != 1 {
		t.Errorf("%d object(s) in storage, want only the other account's", n)
	}
	if _, err := h.s.File(ctx, kept.File.ID); err != nil {
		t.Errorf("another account's file: %v", err)
	}
	// If the account's deletion is rolled back, nothing happened.
	_ = pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		_ = h.s.DeleteOwner(ctx, tx, 8)
		return errors.New("roll back")
	})
	if _, err := h.s.File(ctx, kept.File.ID); err != nil {
		t.Errorf("a rolled-back deletion removed a file: %v", err)
	}
}

func TestSweepRemovesAbandonedUploads(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	data := pdf(2*testPart, "abandoned")
	up, _ := h.s.Begin(ctx, 7, input("doc", "a.pdf", data))
	h.send(7, up, data, 1)
	h.advance(23 * time.Hour)
	_ = h.s.Sweep(ctx)
	if res, err := h.s.Status(ctx, 7, up.ID); err != nil || res.State != StatePending {
		t.Fatalf("an upload younger than a day was removed: %+v, %v", res, err)
	}
	h.advance(2 * time.Hour)
	// Past its time it can no longer be used, even before cleanup runs.
	if _, err := h.s.PartLinks(ctx, 7, up.ID, []int{2}); !errors.Is(err, ErrNotFound) {
		t.Errorf("PartLinks for an expired upload: %v", err)
	}
	if err := h.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := readDir(h.d.dir + "/uploads"); n != 0 {
		t.Errorf("%d unfinished upload(s) left in storage", n)
	}
	var rows int
	_ = h.pool.QueryRow(ctx, `select count(*) from keel.files`).Scan(&rows)
	if rows != 0 {
		t.Errorf("%d row(s) left", rows)
	}
}

func TestRegisterRefusesBadKinds(t *testing.T) {
	h := newHarness(t)
	bad := map[string]Kind{
		"no name":             {MaxSize: 1, Types: PDF},
		"odd name":            {Name: "My Kind", MaxSize: 1, Types: PDF},
		"no size":             {Name: "a", Types: PDF},
		"no types":            {Name: "a", MaxSize: 1},
		"a type with no sign": {Name: "a", MaxSize: 1, Types: []string{"text/html"}},
		"registered twice":    {Name: "doc", MaxSize: 1, Types: PDF},
		"variant name":        {Name: "a", MaxSize: 1, Types: Images, Variants: []Variant{{Name: "Big One", Width: 1, Height: 1}}},
		"variant size":        {Name: "a", MaxSize: 1, Types: Images, Variants: []Variant{{Name: "x", Width: 0, Height: 1}}},
		"variants, no images": {Name: "a", MaxSize: 1, Types: PDF, Variants: []Variant{{Name: "x", Width: 1, Height: 1}}},
		"drop with nothing":   {Name: "a", MaxSize: 1, Types: Images, DropOriginal: true},
		"public over 5 GiB":   {Name: "a", MaxSize: 5<<30 + 1, Types: Video, Public: true},
	}
	for name, k := range bad {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: accepted", name)
				}
			}()
			h.s.Register(k)
		}()
	}
	if k, ok := h.s.Kind("doc"); !ok || k.MaxSize != 1<<20 {
		t.Errorf("Kind(doc) = %+v, %v", k, ok)
	}
}

func TestStopEndsRunningChecksAtOnce(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.CompleteWait = 200 * time.Millisecond })
	ctx := context.Background()
	data := pdf(600, "stop")
	up, _ := h.s.Begin(ctx, 7, input("doc", "stop.pdf", data))
	h.send(7, up, data, 1)
	// The storage service stops answering in the middle of the check.
	h.spy.hangHead.Store(true)
	res, err := h.s.Complete(ctx, 7, up.ID)
	if err != nil || res.State != StateChecking {
		t.Fatalf("with storage hanging: %+v, %v", res, err)
	}
	// Shutting down must not wait for it.
	done := make(chan struct{})
	go func() {
		h.s.Stop()
		h.s.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop and Wait did not return while a check was hanging")
	}
	// Nothing was decided: the upload can be completed after a restart.
	h.spy.hangHead.Store(false)
	if res, _ := h.s.Status(ctx, 7, up.ID); res.State != StatePending {
		t.Errorf("after stopping: %+v", res)
	}
}

func TestAnUploadJoinedButNotRecordedIsCarriedOn(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	data := pdf(600, "joined")
	up, _ := h.s.Begin(ctx, 7, input("doc", "joined.pdf", data))
	h.send(7, up, data, 1)
	// The server stopped right after the storage service joined the parts,
	// before it could write that down: the object exists, the upload is
	// gone, and the row still names the upload.
	var key, id string
	if err := h.pool.QueryRow(ctx, `select object_key, upload_id from keel.files where public_id = $1`, up.ID).Scan(&key, &id); err != nil {
		t.Fatal(err)
	}
	parts, err := h.d.ListParts(ctx, Private, key, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.d.CompleteUpload(ctx, Private, key, id, parts); err != nil {
		t.Fatal(err)
	}
	res, err := h.s.Complete(ctx, 7, up.ID)
	if err != nil || res.State != StateReady {
		t.Fatalf("result = %+v, %v", res, err)
	}
	// And when neither the upload nor the object exists, it is lost.
	up, _ = h.s.Begin(ctx, 7, input("doc", "lost.pdf", pdf(600, "lost")))
	_ = h.pool.QueryRow(ctx, `select object_key, upload_id from keel.files where public_id = $1`, up.ID).Scan(&key, &id)
	_ = h.d.AbortUpload(ctx, Private, key, id)
	if res, _ := h.s.Complete(ctx, 7, up.ID); res.State != StateRefused || res.Reason != RefusedLost {
		t.Errorf("an upload the storage service dropped: %+v", res)
	}
}
