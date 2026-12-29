package sigv4

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// amazon holds the credentials Amazon's S3 documentation uses in its
// worked signing examples.
var amazon = Credentials{
	AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
	SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
	Region:          "us-east-1",
	Service:         "s3",
}

// sdk holds the credentials the vectors below were produced with, using
// aws-sdk-go-v2's own signer (aws/signer/v4, module version v1.51.3) in a
// scratch program, with the path rule S3 uses (the path is escaped once,
// not twice). They are an independent check on this package.
var sdk = Credentials{
	AccessKeyID:     "AKIDEXAMPLE",
	SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
	Region:          "auto",
	Service:         "s3",
}

var sdkTime = time.Date(2026, 12, 28, 10, 20, 30, 0, time.UTC)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestPresignMatchesAmazonsDocumentedExample(t *testing.T) {
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	got := Presign(amazon, "GET", mustURL(t, "https://examplebucket.s3.amazonaws.com/test.txt"), nil, at, 86400*time.Second)
	want := "https://examplebucket.s3.amazonaws.com/test.txt?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIAIOSFODNN7EXAMPLE%2F20130524%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20130524T000000Z&X-Amz-Expires=86400&X-Amz-SignedHeaders=host&X-Amz-Signature=aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestSignRequestMatchesAmazonsDocumentedExample(t *testing.T) {
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	r, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	r.Header.Set("Range", "bytes=0-9")
	SignRequest(amazon, r, EmptySHA256, at)
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=host;range;x-amz-content-sha256;x-amz-date,Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := strings.ReplaceAll(r.Header.Get("Authorization"), ", ", ","); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestPresignMatchesTheSDK(t *testing.T) {
	// A part of an upload, with the body's length fixed. The key and the
	// upload id hold characters that must be escaped Amazon's way.
	u := &url.URL{Scheme: "https", Host: "0123abcd.r2.cloudflarestorage.com", Path: "/dev/video/2026/12/abc d+f.mp4",
		RawQuery: url.Values{"partNumber": {"3"}, "uploadId": {"AB+cd/ef==_-~x"}}.Encode()}
	got := Presign(sdk, "PUT", u, http.Header{"Content-Length": {"8388608"}}, sdkTime, 900*time.Second)
	want := "https://0123abcd.r2.cloudflarestorage.com/dev/video/2026/12/abc%20d%2Bf.mp4?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIDEXAMPLE%2F20261228%2Fauto%2Fs3%2Faws4_request&X-Amz-Date=20261228T102030Z&X-Amz-Expires=900&X-Amz-SignedHeaders=content-length%3Bhost&partNumber=3&uploadId=AB%2Bcd%2Fef%3D%3D_-~x&X-Amz-Signature=e7fee4cfbdd17750002e4a9094e1d0ab5a6545dcc8be0cdfeb99c08c73bc4e15"
	if got != want {
		t.Errorf("part link\ngot  %s\nwant %s", got, want)
	}

	// A download with the answer's headers overridden.
	u = &url.URL{Scheme: "https", Host: "0123abcd.r2.cloudflarestorage.com", Path: "/dev/file/2026/12/k.pdf",
		RawQuery: url.Values{
			"response-content-disposition": {`attachment; filename="a b.pdf"; filename*=UTF-8''a%20b.pdf`},
			"response-content-type":        {"application/pdf"},
		}.Encode()}
	got = Presign(sdk, "GET", u, nil, sdkTime, 300*time.Second)
	want = "https://0123abcd.r2.cloudflarestorage.com/dev/file/2026/12/k.pdf?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIDEXAMPLE%2F20261228%2Fauto%2Fs3%2Faws4_request&X-Amz-Date=20261228T102030Z&X-Amz-Expires=300&X-Amz-SignedHeaders=host&response-content-disposition=attachment%3B%20filename%3D%22a%20b.pdf%22%3B%20filename%2A%3DUTF-8%27%27a%2520b.pdf&response-content-type=application%2Fpdf&X-Amz-Signature=717df51055d63396f26c74a5c4666e0b4452ca60180a4d94d43e4141a6e962ed"
	if got != want {
		t.Errorf("download link\ngot  %s\nwant %s", got, want)
	}
}

func TestSignRequestMatchesTheSDK(t *testing.T) {
	r, _ := http.NewRequest("POST", "https://0123abcd.r2.cloudflarestorage.com/dev/video/2026/12/abc.mp4?uploads=", nil)
	r.Header.Set("Content-Type", "video/mp4")
	SignRequest(sdk, r, EmptySHA256, sdkTime)
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20261228/auto/s3/aws4_request, SignedHeaders=content-type;host;x-amz-content-sha256;x-amz-date, Signature=2890cae14d384edd26809afdfffd6006fb1b8c1e03febc2c61d6c145be65c9a9"
	if got := r.Header.Get("Authorization"); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := r.Header.Get("X-Amz-Date"); got != "20261228T102030Z" {
		t.Errorf("X-Amz-Date = %q", got)
	}
}

// incoming turns a link into the request a server would receive for it.
func incoming(t *testing.T, method, link string, h http.Header) *http.Request {
	t.Helper()
	u := mustURL(t, link)
	r := &http.Request{Method: method, URL: u, Host: u.Host, Header: http.Header{}}
	for k, v := range h {
		r.Header[k] = v
	}
	return r
}

func TestVerifyAcceptsWhatPresignMade(t *testing.T) {
	u := &url.URL{Scheme: "https", Host: "h.example", Path: "/b/a key.bin", RawQuery: "partNumber=1&uploadId=u%2B1"}
	link := Presign(sdk, "PUT", u, http.Header{"Content-Length": {"5"}}, sdkTime, time.Minute)
	ok := http.Header{"Content-Length": {"5"}}
	if err := Verify(sdk, incoming(t, "PUT", link, ok), sdkTime.Add(30*time.Second)); err != nil {
		t.Fatalf("a fresh link was refused: %v", err)
	}

	cases := map[string]struct {
		method string
		link   string
		h      http.Header
		at     time.Time
		creds  Credentials
		want   error
	}{
		"expired":              {"PUT", link, ok, sdkTime.Add(61 * time.Second), sdk, ErrExpired},
		"another method":       {"GET", link, ok, sdkTime, sdk, ErrSignature},
		"another object":       {"PUT", strings.Replace(link, "a%20key", "b%20key", 1), ok, sdkTime, sdk, ErrSignature},
		"another part":         {"PUT", strings.Replace(link, "partNumber=1", "partNumber=2", 1), ok, sdkTime, sdk, ErrSignature},
		"another length":       {"PUT", link, http.Header{"Content-Length": {"6"}}, sdkTime, sdk, ErrSignature},
		"no length":            {"PUT", link, nil, sdkTime, sdk, ErrSignature},
		"a longer life":        {"PUT", strings.Replace(link, "X-Amz-Expires=60", "X-Amz-Expires=6000", 1), ok, sdkTime, sdk, ErrSignature},
		"another secret":       {"PUT", link, ok, sdkTime, Credentials{AccessKeyID: sdk.AccessKeyID, SecretAccessKey: "x", Region: "auto", Service: "s3"}, ErrSignature},
		"another key id":       {"PUT", link, ok, sdkTime, Credentials{AccessKeyID: "OTHER", SecretAccessKey: sdk.SecretAccessKey, Region: "auto", Service: "s3"}, ErrSignature},
		"no signature":         {"PUT", strings.Split(link, "&X-Amz-Signature")[0], ok, sdkTime, sdk, ErrSignature},
		"host no longer named": {"PUT", strings.Replace(link, "content-length%3Bhost", "content-length", 1), ok, sdkTime, sdk, ErrSignature},
	}
	for name, c := range cases {
		err := Verify(c.creds, incoming(t, c.method, c.link, c.h), c.at)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

func TestVerifyAcceptsWhatSignRequestMade(t *testing.T) {
	r, _ := http.NewRequest("POST", "https://h.example/b/k.bin?uploadId=a%2Fb", strings.NewReader("<x/>"))
	r.Header.Set("Content-Type", "application/xml")
	SignRequest(sdk, r, SHA256Hex([]byte("<x/>")), sdkTime)
	in := &http.Request{Method: r.Method, URL: r.URL, Host: r.URL.Host, Header: r.Header.Clone()}
	if err := Verify(sdk, in, sdkTime.Add(time.Minute)); err != nil {
		t.Fatalf("a signed request was refused: %v", err)
	}
	if err := Verify(sdk, in, sdkTime.Add(20*time.Minute)); !errors.Is(err, ErrExpired) {
		t.Errorf("a request signed 20 minutes ago: %v", err)
	}
	in.Header.Set("Content-Type", "text/html")
	if err := Verify(sdk, in, sdkTime); !errors.Is(err, ErrSignature) {
		t.Errorf("a changed signed header: %v", err)
	}
	in = &http.Request{Method: "DELETE", URL: r.URL, Host: r.URL.Host, Header: r.Header.Clone()}
	if err := Verify(sdk, in, sdkTime); !errors.Is(err, ErrSignature) {
		t.Errorf("another method: %v", err)
	}
	if err := Verify(sdk, &http.Request{Method: "GET", URL: r.URL, Host: "h.example", Header: http.Header{}}, sdkTime); !errors.Is(err, ErrSignature) {
		t.Errorf("an unsigned request: %v", err)
	}
}

func TestEscape(t *testing.T) {
	if got := Escape("a b+c/d~e*f'g=h"); got != "a%20b%2Bc%2Fd~e%2Af%27g%3Dh" {
		t.Errorf("Escape = %q", got)
	}
	if got := EscapePath("/b/a b/ü.txt"); got != "/b/a%20b/%C3%BC.txt" {
		t.Errorf("EscapePath = %q", got)
	}
}
