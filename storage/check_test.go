package storage

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestCheckExercisesStorageAndTheCORSRule(t *testing.T) {
	d, srv := fakeR2(t)
	ctx := context.Background()
	const origin = "https://www.example.com"

	// No CORS rule yet: everything else works, the browser's question does
	// not, and the output says exactly what to paste.
	var out bytes.Buffer
	err := Check(ctx, d, origin, srv.Client(), &out)
	if err == nil || !strings.Contains(err.Error(), "CORS") {
		t.Fatalf("without a CORS rule: %v\n%s", err, out.String())
	}
	for _, want := range []string{`"AllowedOrigins": ["https://www.example.com"]`, `"AllowedMethods": ["PUT"]`, "upload a part", "ok"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}

	srv.AllowOrigin(origin)
	out.Reset()
	if err := Check(ctx, d, origin, srv.Client(), &out); err != nil {
		t.Fatalf("with the rule in place: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "FAILED") || !strings.Contains(out.String(), "browsers at "+origin+" may upload") {
		t.Errorf("output:\n%s", out.String())
	}
	if n := srv.Uploads(); n != 0 {
		t.Errorf("%d unfinished upload(s) left behind", n)
	}
	for _, req := range srv.Requests() {
		if strings.Contains(req, "keel-check/") {
			if _, _, found := srv.Object("private", strings.TrimPrefix(strings.SplitN(req, " ", 2)[1], "/private/")); found {
				t.Fatalf("the check left an object behind: %s", req)
			}
		}
	}

	// A wrong secret is reported at the first step, without quoting it.
	d.creds.SecretAccessKey = "not-the-secret"
	out.Reset()
	err = Check(ctx, d, origin, srv.Client(), &out)
	if err == nil || strings.Contains(out.String()+err.Error(), "not-the-secret") || !strings.Contains(out.String(), "FAILED") {
		t.Errorf("with a wrong secret: %v\n%s", err, out.String())
	}
}

func TestCheckWithTheDiskDriver(t *testing.T) {
	d, _ := newDisk(t)
	var out bytes.Buffer
	if err := Check(context.Background(), d, "http://127.0.0.1:8080", nil, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "disk") {
		t.Errorf("output:\n%s", out.String())
	}
}
