package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/storageweb"
	"github.com/freddiehdxd/keel/web"
)

// apiRoutes adapts http.ServeMux to storageweb.Router the way a site's API
// group does: every route goes under prefix, behind wrap. The disk driver's
// stand-in for the storage service is the exception; its links carry their
// own signature and are not part of the API.
type apiRoutes struct {
	mux    *http.ServeMux
	prefix string
	wrap   func(http.Handler) http.Handler
}

func (a apiRoutes) Method(method, pattern string, h http.Handler) {
	if strings.HasPrefix(pattern, storage.DiskPath) {
		a.mux.Handle(method+" "+pattern, h)
		return
	}
	a.mux.Handle(method+" "+a.prefix+pattern, a.wrap(h))
}

// The upload endpoints are written for the HTML site: they ask auth who is
// logged in. Mounted a second time under the API, behind the bearer check,
// they work for a token with no change, because the token's account is in
// the context where the session's would be.
func TestStoragewebWorksBehindTheBearerCheck(t *testing.T) {
	h := newHarnessWith(t, []db.Source{storage.Migrations})
	ctx := context.Background()
	pool := h.pool

	ana, ben := h.user("ana@example.com"), h.user("ben@example.com")
	writer, _ := h.token(ana.ID, "files:write")
	reader, _ := h.token(ana.ID, "files:read")
	benWriter, _ := h.token(ben.ID, "files:write")

	mux := http.NewServeMux()
	// The whole site, as the example builds it: the cross-site check and the
	// session for every route, and the API behind the bearer check.
	srv := httptest.NewServer(web.ClientIP(web.CSRF(h.auth.LoadUser(mux))))
	t.Cleanup(srv.Close)
	disk, err := storage.NewDisk(t.TempDir(), srv.URL+storage.DiskPath)
	if err != nil {
		t.Fatal(err)
	}
	const part = 1 << 10
	files := storage.New(pool, disk, h.log, storage.Options{PartSize: part})
	t.Cleanup(files.Wait)
	files.Register(storage.Kind{Name: "doc", MaxSize: 1 << 20, Types: storage.PDF})

	storageweb.Mount(apiRoutes{mux: mux, prefix: "/api/v1", wrap: func(next http.Handler) http.Handler {
		return h.tokens.Authenticate(RequireScope("files:write")(next))
	}}, storageweb.Config{Files: files, Log: h.log})

	// send makes one JSON request with the given headers and no cookie jar.
	type reply struct {
		status int
		header http.Header
		raw    []byte
	}
	send := func(method, path string, body any, headers ...string) reply {
		t.Helper()
		var rd io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Add(headers[i], headers[i+1])
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return reply{res.StatusCode, res.Header, raw}
	}
	code := func(r reply) string {
		var out struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(r.raw, &out)
		return out.Error.Code
	}

	data := []byte("%PDF-1.7\n")
	for len(data) < 2*part+100 {
		data = append(data, "keel "...)
	}
	begin := map[string]any{"kind": "doc", "name": "report.pdf", "size": len(data), "head": data[:min(len(data), storage.HeadSize)], "resume": ""}

	// Nobody gets in without a token, and the refusal is the API's.
	r := send("POST", "/api/v1/uploads", begin)
	if r.status != 401 || code(r) != "unauthorized" || r.header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("an upload with no token: %d %s", r.status, r.raw)
	}
	// A browser session is not a token.
	login, err := h.auth.Login(ctx, "ana@example.com", password, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	cookie := []string{"Cookie", h.auth.SessionCookieName() + "=" + login.SessionToken}
	if r := send("POST", "/api/v1/uploads", begin, cookie...); r.status != 401 || code(r) != "unauthorized" {
		t.Fatalf("an upload with a session cookie and no token: %d %s", r.status, r.raw)
	}
	// A token without the scope the route asks for is turned away.
	if r := send("POST", "/api/v1/uploads", begin, bearer(reader)...); r.status != 403 || code(r) != "insufficient_scope" {
		t.Fatalf("an upload with a read-only token: %d %s", r.status, r.raw)
	}

	// With a token, and no cookie, the upload begins. The request carries
	// neither Sec-Fetch-Site nor Origin, as a script's does, and the
	// cross-site check lets it through.
	r = send("POST", "/api/v1/uploads", begin, bearer(writer)...)
	var up struct {
		ID    string `json:"id"`
		Parts int    `json:"parts"`
	}
	if err := json.Unmarshal(r.raw, &up); err != nil || r.status != 200 || up.ID == "" || up.Parts != 3 {
		t.Fatalf("begin with a token: %d %s", r.status, r.raw)
	}
	if len(r.header.Values("Set-Cookie")) != 0 {
		t.Errorf("the API set a cookie: %v", r.header.Values("Set-Cookie"))
	}

	// The rest of the upload, the same way.
	r = send("POST", "/api/v1/uploads/"+up.ID+"/parts", map[string]any{"numbers": []int{1, 2, 3}}, bearer(writer)...)
	var links struct {
		Links map[string]string `json:"links"`
	}
	if err := json.Unmarshal(r.raw, &links); err != nil || r.status != 200 || len(links.Links) != 3 {
		t.Fatalf("parts: %d %s", r.status, r.raw)
	}
	for n := 1; n <= 3; n++ {
		start := (n - 1) * part
		req, _ := http.NewRequest("PUT", links.Links[strconv.Itoa(n)], bytes.NewReader(data[start:min(start+part, len(data))]))
		put, err := srv.Client().Do(req)
		if err != nil || put.StatusCode != 200 {
			t.Fatalf("part %d: %v %v", n, put, err)
		}
		put.Body.Close()
	}
	r = send("POST", "/api/v1/uploads/"+up.ID+"/complete", nil, bearer(writer)...)
	var done struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(r.raw, &done); err != nil || r.status != 200 || done.State != "ready" {
		t.Fatalf("complete: %d %s", r.status, r.raw)
	}
	// The file belongs to the token's account.
	f, err := files.File(ctx, up.ID)
	if err != nil || f.Owner != ana.ID || f.Size != int64(len(data)) {
		t.Fatalf("the stored file: %+v %v", f, err)
	}

	// Another account's token cannot see the upload.
	if r := send("GET", "/api/v1/uploads/"+up.ID, nil, bearer(benWriter)...); r.status != 404 || code(r) != "not_found" {
		t.Errorf("another account's token asking about the upload: %d %s", r.status, r.raw)
	}
	// A page on another site cannot use a token it somehow holds: the
	// browser says where the request comes from and the site refuses it.
	if r := send("POST", "/api/v1/uploads", begin, append(bearer(writer), "Sec-Fetch-Site", "cross-site")...); r.status != 403 {
		t.Errorf("a cross-site browser request with a token: %d", r.status)
	}
	// The HTML site's own address for uploads is not mounted here at all.
	if r := send("POST", "/uploads", begin, bearer(writer)...); r.status != 404 {
		t.Errorf("POST /uploads: %d", r.status)
	}
}
