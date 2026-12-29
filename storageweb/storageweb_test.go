package storageweb

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/web"
)

// mux adapts http.ServeMux to Router.
type mux struct{ *http.ServeMux }

func (m mux) Method(method, pattern string, h http.Handler) { m.Handle(method+" "+pattern, h) }

const testPart = 1 << 10

type site struct {
	t     *testing.T
	srv   *httptest.Server
	files *storage.Service
}

// newSite serves the endpoints over the disk driver. The account of a
// request is whatever its X-Test-Owner header says.
func newSite(t *testing.T, change ...func(*Config)) *site {
	t.Helper()
	pool := keeltest.NewDB(t, storage.Migrations)
	m := mux{http.NewServeMux()}
	srv := httptest.NewServer(web.CSRF(m))
	t.Cleanup(srv.Close)
	disk, err := storage.NewDisk(t.TempDir(), srv.URL+storage.DiskPath)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	files := storage.New(pool, disk, log, storage.Options{PartSize: testPart})
	t.Cleanup(files.Wait)
	files.Register(storage.Kind{Name: "doc", MaxSize: 1 << 20, Types: storage.PDF})
	files.Register(storage.Kind{Name: "pic", MaxSize: 5 << 20, Types: storage.Images})
	c := Config{Files: files, Log: log, Owner: func(r *http.Request) (int64, bool) {
		n, err := strconv.ParseInt(r.Header.Get("X-Test-Owner"), 10, 64)
		return n, err == nil
	}}
	for _, ch := range change {
		ch(&c)
	}
	Mount(m, c)
	return &site{t: t, srv: srv, files: files}
}

// call sends a JSON request as owner (0 means no account) and decodes the
// answer into out.
func (s *site) call(owner int64, method, path string, body any, out any) (int, http.Header) {
	s.t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = strings.NewReader(b)
		default:
			raw, _ := json.Marshal(b)
			rd = bytes.NewReader(raw)
		}
	}
	req, _ := http.NewRequest(method, s.srv.URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if owner != 0 {
		req.Header.Set("X-Test-Owner", strconv.FormatInt(owner, 10))
	}
	res, err := s.srv.Client().Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			s.t.Fatalf("%s %s answered %d with something that is not JSON: %.200s", method, path, res.StatusCode, raw)
		}
	}
	return res.StatusCode, res.Header
}

func pdf(n int) []byte {
	b := []byte("%PDF-1.7\n")
	for len(b) < n {
		b = append(b, "keel "...)
	}
	return b[:n]
}

type beginOut struct {
	ID       string `json:"id"`
	PartSize int64  `json:"partSize"`
	Parts    int    `json:"parts"`
	Done     []int  `json:"done"`
	Error    struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func beginBody(kind, name string, data []byte) map[string]any {
	head := data
	if len(head) > storage.HeadSize {
		head = head[:storage.HeadSize]
	}
	return map[string]any{"kind": kind, "name": name, "size": len(data), "head": head, "resume": ""}
}

func TestUploadThroughTheEndpoints(t *testing.T) {
	s := newSite(t)
	data := pdf(2*testPart + 100)
	var up beginOut
	status, h := s.call(7, "POST", "/uploads", beginBody("doc", "report.pdf", data), &up)
	if status != 200 || up.Parts != 3 || up.PartSize != testPart || up.Done == nil || len(up.Done) != 0 {
		t.Fatalf("begin: %d %+v", status, up)
	}
	if h.Get("Cache-Control") != "no-store" || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		t.Errorf("begin headers: %v", h)
	}

	var links struct {
		Links map[string]string `json:"links"`
	}
	if status, _ := s.call(7, "POST", "/uploads/"+up.ID+"/parts", map[string]any{"numbers": []int{1, 2, 3}}, &links); status != 200 || len(links.Links) != 3 {
		t.Fatalf("parts: %d %+v", status, links)
	}
	// Complete before the parts are there: told which are missing.
	var res resultBody
	if status, _ := s.call(7, "POST", "/uploads/"+up.ID+"/complete", nil, &res); status != 200 || res.State != "pending" || len(res.Missing) != 3 {
		t.Fatalf("early complete: %d %+v", status, res)
	}
	for n := 1; n <= 3; n++ {
		start := (n - 1) * testPart
		end := min(start+testPart, len(data))
		req, _ := http.NewRequest("PUT", links.Links[strconv.Itoa(n)], bytes.NewReader(data[start:end]))
		put, err := s.srv.Client().Do(req)
		if err != nil || put.StatusCode != 200 {
			t.Fatalf("part %d: %v %v", n, put, err)
		}
		put.Body.Close()
	}
	res = resultBody{}
	if status, _ := s.call(7, "POST", "/uploads/"+up.ID+"/complete", nil, &res); status != 200 || res.State != "ready" {
		t.Fatalf("complete: %d %+v", status, res)
	}
	if f := res.File; f == nil || f.ID != up.ID || f.Name != "report.pdf" || f.Size != int64(len(data)) || f.Type != "application/pdf" || f.Kind != "doc" {
		t.Errorf("file = %+v", res.File)
	}
	res = resultBody{}
	if status, _ := s.call(7, "GET", "/uploads/"+up.ID, nil, &res); status != 200 || res.State != "ready" || res.File == nil {
		t.Errorf("status: %d %+v", status, res)
	}
}

func TestEndpointsNeedAnAccountAndHideOtherAccounts(t *testing.T) {
	s := newSite(t)
	var up beginOut
	s.call(7, "POST", "/uploads", beginBody("doc", "a.pdf", pdf(300)), &up)
	calls := []struct {
		method, path string
		body         any
	}{
		{"POST", "/uploads", beginBody("doc", "a.pdf", pdf(300))},
		{"POST", "/uploads/" + up.ID + "/parts", map[string]any{"numbers": []int{1}}},
		{"POST", "/uploads/" + up.ID + "/complete", nil},
		{"GET", "/uploads/" + up.ID, nil},
		{"DELETE", "/uploads/" + up.ID, nil},
	}
	for _, c := range calls {
		var out beginOut
		if status, _ := s.call(0, c.method, c.path, c.body, &out); status != 401 || out.Error.Code != "login" || out.Error.Message == "" {
			t.Errorf("%s %s without an account: %d %+v", c.method, c.path, status, out.Error)
		}
	}
	for _, c := range calls[1:] {
		var out beginOut
		if status, _ := s.call(8, c.method, c.path, c.body, &out); status != 404 || out.Error.Code != "not_found" {
			t.Errorf("%s %s as another account: %d %+v", c.method, c.path, status, out.Error)
		}
	}
	// The owner's upload is untouched by all that.
	var res resultBody
	if status, _ := s.call(7, "GET", "/uploads/"+up.ID, nil, &res); status != 200 || res.State != "pending" {
		t.Errorf("the owner's upload: %d %+v", status, res)
	}
	if status, _ := s.call(7, "DELETE", "/uploads/"+up.ID, nil, nil); status != 204 {
		t.Errorf("cancel: %d", status)
	}
	if status, _ := s.call(7, "GET", "/uploads/"+up.ID, nil, nil); status != 404 {
		t.Errorf("after cancel: %d", status)
	}
}

func TestRequestsFromOtherSitesAreRefused(t *testing.T) {
	s := newSite(t)
	req, _ := http.NewRequest("POST", s.srv.URL+"/uploads", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Owner", "7")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := s.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("a cross-site POST got %d", res.StatusCode)
	}
}

func TestBadRequests(t *testing.T) {
	s := newSite(t)
	huge := `{"kind":"doc","name":"` + strings.Repeat("a", 70<<10) + `"}`
	cases := map[string]struct {
		body string
		want int
	}{
		"not JSON":        {`kind=doc`, 400},
		"unknown field":   {`{"kind":"doc","key":"my/own/key.pdf"}`, 400},
		"two documents":   {`{"kind":"doc"}{"kind":"doc"}`, 400},
		"over the cap":    {huge, 413},
		"head not base64": {`{"kind":"doc","head":"***"}`, 400},
	}
	for name, c := range cases {
		var out beginOut
		if status, _ := s.call(7, "POST", "/uploads", c.body, &out); status != c.want || out.Error.Code != "bad_request" {
			t.Errorf("%s: %d %+v, want %d", name, status, out.Error, c.want)
		}
	}
	// A form post, as a plain HTML form would send, is not accepted.
	req, _ := http.NewRequest("POST", s.srv.URL+"/uploads", strings.NewReader(`{"kind":"doc"}`))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("X-Test-Owner", "7")
	res, _ := s.srv.Client().Do(req)
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Errorf("a text/plain body got %d", res.StatusCode)
	}
}

func TestRefusalsAreExplained(t *testing.T) {
	s := newSite(t)
	cases := []struct {
		name, code, say string
		body            map[string]any
	}{
		{"wrong type", "type", "Choose PDF.", beginBody("doc", "page.pdf", []byte("<html><script>alert(1)</script></html>"))},
		{"picture kind", "type", "Choose JPEG, PNG, GIF or WebP.", beginBody("pic", "a.png", pdf(300))},
		{"too large", "too_large", "The limit is 1 MB.", map[string]any{"kind": "doc", "name": "big.pdf", "size": 1<<20 + 1, "head": pdf(300)}},
		{"empty", "empty", "The file is empty.", map[string]any{"kind": "doc", "name": "none.pdf", "size": 0}},
		{"unknown kind", "kind", "not accepted here", beginBody("nope", "a.pdf", pdf(300))},
	}
	for _, c := range cases {
		var out beginOut
		status, _ := s.call(7, "POST", "/uploads", c.body, &out)
		if status != 422 || out.Error.Code != c.code || !strings.Contains(out.Error.Message, c.say) {
			t.Errorf("%s: %d %+v, want 422 %s with %q", c.name, status, out.Error, c.code, c.say)
		}
	}
	var out beginOut
	var up beginOut
	s.call(7, "POST", "/uploads", beginBody("doc", "a.pdf", pdf(300)), &up)
	if status, _ := s.call(7, "POST", "/uploads/"+up.ID+"/parts", map[string]any{"numbers": []int{9}}, &out); status != 422 || out.Error.Code != "numbers" {
		t.Errorf("a part number past the end: %d %+v", status, out.Error)
	}
}

func TestStartingUploadsIsRateLimited(t *testing.T) {
	limiter := ratelimit.New(keeltest.NewRedis(t))
	s := newSite(t, func(c *Config) { c.Limiter, c.BeginsPerHour = limiter, 2 })
	for i := 0; i < 2; i++ {
		if status, _ := s.call(7, "POST", "/uploads", beginBody("doc", "a.pdf", pdf(300+i)), nil); status != 200 {
			t.Fatalf("upload %d: %d", i+1, status)
		}
	}
	var out beginOut
	status, h := s.call(7, "POST", "/uploads", beginBody("doc", "a.pdf", pdf(400)), &out)
	if status != 429 || out.Error.Code != "rate" || h.Get("Retry-After") == "" {
		t.Errorf("the third upload in an hour: %d %+v Retry-After=%q", status, out.Error, h.Get("Retry-After"))
	}
	// The limit is per account.
	if status, _ := s.call(8, "POST", "/uploads", beginBody("doc", "a.pdf", pdf(300)), nil); status != 200 {
		t.Errorf("another account: %d", status)
	}
}

func TestAskingToCompleteIsRateLimited(t *testing.T) {
	limiter := ratelimit.New(keeltest.NewRedis(t))
	s := newSite(t, func(c *Config) { c.Limiter, c.CompletesPerHour = limiter, 3 })
	var up beginOut
	s.call(7, "POST", "/uploads", beginBody("doc", "a.pdf", pdf(300)), &up)
	// Each of these makes the server ask the storage service for the parts,
	// which costs money on R2. An account cannot do it without limit.
	for i := 0; i < 3; i++ {
		if status, _ := s.call(7, "POST", "/uploads/"+up.ID+"/complete", nil, nil); status != 200 {
			t.Fatalf("complete %d: %d", i+1, status)
		}
	}
	var out beginOut
	status, h := s.call(7, "POST", "/uploads/"+up.ID+"/complete", nil, &out)
	if status != 429 || out.Error.Code != "rate" || h.Get("Retry-After") == "" {
		t.Errorf("the fourth complete in an hour: %d %+v", status, out.Error)
	}
	// Asking how far it has got costs nothing and is not limited.
	if status, _ := s.call(7, "GET", "/uploads/"+up.ID, nil, nil); status != 200 {
		t.Errorf("status after the limit: %d", status)
	}
}

func TestRefusedUploadsAreLogged(t *testing.T) {
	var logged bytes.Buffer
	s := newSite(t, func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&logged, nil)) })
	s.call(7, "POST", "/uploads", beginBody("doc", "page.pdf", []byte("<html><script>alert(1)</script></html>")), nil)
	line := logged.String()
	for _, want := range []string{"upload refused", "owner=7", "kind=doc", "reason=type"} {
		if !strings.Contains(line, want) {
			t.Errorf("the log lacks %q: %s", want, line)
		}
	}
	if strings.Contains(line, "page.pdf") || strings.Contains(line, "alert") {
		t.Errorf("the log holds what the visitor sent: %s", line)
	}
}

func TestWithoutAnOwnerFunctionTheLoggedInAccountIsUsed(t *testing.T) {
	s := newSite(t, func(c *Config) { c.Owner = nil })
	// No auth middleware ran, so nobody is logged in.
	if status, _ := s.call(7, "POST", "/uploads", beginBody("doc", "a.pdf", pdf(300)), nil); status != 401 {
		t.Errorf("status %d", status)
	}
}

func render(t *testing.T, p DropzoneProps, more ...DropzoneProps) string {
	t.Helper()
	var buf bytes.Buffer
	ctx := context.Background()
	for _, props := range append([]DropzoneProps{p}, more...) {
		if err := Dropzone(props).Render(ctx, &buf); err != nil {
			t.Fatal(err)
		}
	}
	return buf.String()
}

func TestDropzoneMarkup(t *testing.T) {
	s := newSite(t)
	assets, err := web.NewAssets(Assets)
	if err != nil {
		t.Fatal(err)
	}
	out := render(t, DropzoneProps{Files: s.files, Kind: "pic", Assets: assets, Multiple: true})
	for _, want := range []string{
		`<keel-upload`, `kind="pic"`, `endpoint="/uploads"`, `max-size="5242880"`, `max-files="10"`,
		`data-types="image/jpeg image/png image/gif image/webp"`,
		`<input id="upload-pic-input" data-input type="file"`, ` multiple`,
		`accept=".jpg,.jpeg,.png,.gif,.webp,image/jpeg,image/png,image/gif,image/webp"`,
		`<label for="upload-pic-input"`, `Choose files`, `JPEG, PNG, GIF or WebP, up to 5 MB each.`,
		`<template data-row>`, `<progress data-progress`, `data-action="pause"`, `data-action="resume"`, `data-action="retry"`, `data-action="remove"`,
		`role="status"`, `aria-live="polite"`, `<noscript>`, `Uploading needs JavaScript`,
		`data-msg-too_large="The file is too large. The limit is 5 MB."`, `data-msg-uploading="{done} of {total}"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the dropzone lacks %s", want)
		}
	}
	if !regexp.MustCompile(`<script src="/static/js/upload\.[0-9a-f]{12}\.js" defer></script>`).MatchString(out) {
		t.Errorf("the script tag is missing or not deferred")
	}
	for _, bad := range []string{" style=", " onclick=", " onchange=", "javascript:", "<script>"} {
		if strings.Contains(out, bad) {
			t.Errorf("the dropzone contains %q", bad)
		}
	}

	// A single-file dropzone, and the script once for two dropzones.
	var buf bytes.Buffer
	// A page is one component, so its dropzones share one context; Join is
	// not a component of its own, so the test sets that context up.
	ctx := templ.InitializeContext(context.Background())
	both := templ.Join(
		Dropzone(DropzoneProps{Files: s.files, Kind: "doc", Assets: assets}),
		Dropzone(DropzoneProps{Files: s.files, Kind: "pic", Assets: assets, ID: "second", Endpoint: "/api/uploads", Label: "Add a photo", Hint: "Any photo."}),
	)
	if err := both.Render(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	out = buf.String()
	if n := strings.Count(out, "<script"); n != 1 {
		t.Errorf("%d script tags for two dropzones", n)
	}
	for _, want := range []string{`max-files="1"`, `Choose a file`, `PDF, up to 1 MB.`, `id="second"`, `endpoint="/api/uploads"`, `Add a photo`, `Any photo.`} {
		if !strings.Contains(out, want) {
			t.Errorf("the pair lacks %s", want)
		}
	}
	if strings.Contains(out, `id="upload-doc-input" data-input type="file" class="sr-only" accept=".pdf,application/pdf" multiple`) {
		t.Error("a single-file dropzone lets several files be picked")
	}
}

func TestSizesAndTypeListsReadNaturally(t *testing.T) {
	for n, want := range map[int64]string{500: "500 bytes", 1 << 10: "1 KB", 5 << 20: "5 MB", 1536 << 20: "1.5 GB", 2 << 30: "2 GB"} {
		if got := sizeText(n); got != want {
			t.Errorf("sizeText(%d) = %q, want %q", n, got, want)
		}
	}
	ctx := context.Background()
	if got := typeList(ctx, storage.Video); got != "MP4, WebM or MOV" {
		t.Errorf("typeList(Video) = %q", got)
	}
	if got := typeList(ctx, storage.PDF); got != "PDF" {
		t.Errorf("typeList(PDF) = %q", got)
	}
}

// countingRouter notes every pattern mounted on it.
type countingRouter struct{ patterns []string }

func (c *countingRouter) Method(method, pattern string, _ http.Handler) {
	c.patterns = append(c.patterns, method+" "+pattern)
}

func TestASecondMountCanLeaveOutTheDiskRoutes(t *testing.T) {
	disk, err := storage.NewDisk(t.TempDir(), storage.DiskPath)
	if err != nil {
		t.Fatal(err)
	}
	files := storage.New(keeltest.NewDB(t, storage.Migrations), disk, nil, storage.Options{})
	t.Cleanup(files.Wait)
	var first, second countingRouter
	Mount(&first, Config{Files: files})
	Mount(&second, Config{Files: files, Path: "/api/v1/uploads", NoDisk: true})
	has := func(r countingRouter, part string) bool {
		for _, p := range r.patterns {
			if strings.Contains(p, part) {
				return true
			}
		}
		return false
	}
	if !has(first, storage.DiskPath+"/part") {
		t.Error("the first mount does not serve the disk stand-in")
	}
	if has(second, storage.DiskPath) {
		t.Errorf("the second mount serves the disk stand-in again: %v", second.patterns)
	}
	if !has(second, "/api/v1/uploads/{id}/complete") {
		t.Errorf("the second mount lacks the upload endpoints: %v", second.patterns)
	}
}
