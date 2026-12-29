// Package s3fake is a small stand-in for an S3 storage service such as
// Cloudflare R2, for tests. It runs inside the test process over HTTPS and
// keeps everything in memory.
//
// It is written from Cloudflare's and Amazon's documentation and enforces
// the rules Keel relies on: every request must be correctly signed and
// unexpired, a signed header such as Content-Length must match, parts of an
// upload must all be the same size except the last, and an upload's links
// die when it is finished or aborted. It also answers browsers' cross-origin
// questions the way a bucket's CORS rule does. It is not a full S3: it has
// only the calls Keel makes.
package s3fake

import (
	"bytes"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/freddiehdxd/keel/storage/internal/sigv4"
)

// Credentials are the access key the server accepts.
type Credentials struct {
	// AccessKeyID names the key.
	AccessKeyID string
	// SecretAccessKey is its secret.
	SecretAccessKey string
}

// Server is a running stand-in. Create one with New and Close it when done.
type Server struct {
	// URL is the server's address, the "endpoint" a client is given.
	URL string
	// MinPart is the smallest size a part other than the last may have.
	// It is 5 MiB, as on R2, unless a test lowers it.
	MinPart int64

	creds sigv4.Credentials
	ts    *httptest.Server

	mu       sync.Mutex
	buckets  map[string]map[string]object
	uploads  map[string]*upload
	origins  map[string]bool
	slow     time.Duration
	failNext int
	requests []string
}

type object struct {
	data        []byte
	contentType string
}

type upload struct {
	bucket, key, contentType string
	parts                    map[int][]byte
}

// New starts a server with these buckets that accepts requests signed with
// c for region "auto".
func New(c Credentials, buckets ...string) *Server {
	s := &Server{
		MinPart: 5 << 20,
		creds:   sigv4.Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, Region: "auto", Service: "s3"},
		buckets: map[string]map[string]object{},
		uploads: map[string]*upload{},
		origins: map[string]bool{},
	}
	for _, b := range buckets {
		s.buckets[b] = map[string]object{}
	}
	s.ts = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	s.URL = s.ts.URL
	return s
}

// Close stops the server.
func (s *Server) Close() { s.ts.Close() }

// Client returns an HTTP client that trusts the server's certificate.
func (s *Server) Client() *http.Client { return s.ts.Client() }

// AllowOrigin adds a CORS rule for a site's address, like the rule Keel's
// README tells the owner to put on a bucket: PUT, GET and HEAD, with the
// Content-Type header allowed.
func (s *Server) AllowOrigin(origin string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.origins[origin] = true
}

// Slow makes the server wait this long before taking each part, so a test
// can pause an upload while it is running. Zero turns it off.
func (s *Server) Slow(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.slow = d
}

// FailNextPart makes the server answer the next n part uploads with an
// error, to exercise retries.
func (s *Server) FailNextPart(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = n
}

// Object returns a stored object's bytes and type, for tests to look at.
func (s *Server) Object(bucket, key string) (data []byte, contentType string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.buckets[bucket][key]
	return o.data, o.contentType, ok
}

// Uploads returns how many unfinished uploads the server holds.
func (s *Server) Uploads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.uploads)
}

// Requests returns "METHOD /path" for every signed request received so far.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// PublicURL returns the address objects of bucket are readable at without a
// signature, standing in for a bucket's custom domain.
func (s *Server) PublicURL(bucket string) string { return s.URL + "/_public/" + bucket }

// fail writes an S3-style error document.
func fail(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, message)
}

// writeXML writes v as the answer.
func writeXML(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, xml.Header)
	_ = xml.NewEncoder(w).Encode(v)
}

func etag(data []byte) string {
	sum := md5.Sum(data)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	// A browser's cross-origin rules, as a bucket's CORS rule answers them.
	if origin := r.Header.Get("Origin"); origin != "" {
		s.mu.Lock()
		allowed := s.origins[origin]
		s.mu.Unlock()
		if allowed {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		if r.Method == http.MethodOptions {
			method := r.Header.Get("Access-Control-Request-Method")
			if !allowed || (method != "PUT" && method != "GET" && method != "HEAD") {
				fail(w, http.StatusForbidden, "AccessDenied", "CORS does not allow this request")
				return
			}
			for _, h := range strings.Split(r.Header.Get("Access-Control-Request-Headers"), ",") {
				if h = strings.ToLower(strings.TrimSpace(h)); h != "" && h != "content-type" {
					fail(w, http.StatusForbidden, "AccessDenied", "CORS does not allow the header "+h)
					return
				}
			}
			w.Header().Set("Access-Control-Allow-Methods", "PUT, GET, HEAD")
			w.Header().Set("Access-Control-Allow-Headers", "content-type")
			w.Header().Set("Access-Control-Max-Age", "3600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	path := strings.TrimPrefix(r.URL.Path, "/")
	if rest, ok := strings.CutPrefix(path, "_public/"); ok {
		bucket, key, _ := strings.Cut(rest, "/")
		s.mu.Lock()
		o, found := s.buckets[bucket][key]
		s.mu.Unlock()
		if !found || r.Method != http.MethodGet {
			fail(w, http.StatusNotFound, "NoSuchKey", "no such object")
			return
		}
		w.Header().Set("Content-Type", o.contentType)
		_, _ = w.Write(o.data)
		return
	}

	switch err := sigv4.Verify(s.creds, r, time.Now()); {
	case errors.Is(err, sigv4.ErrExpired):
		fail(w, http.StatusForbidden, "ExpiredRequest", "the request has expired")
		return
	case err != nil:
		fail(w, http.StatusForbidden, "SignatureDoesNotMatch", "the signature does not match")
		return
	}

	bucket, key, _ := strings.Cut(path, "/")
	q := r.URL.Query()
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" /"+path)
	_, known := s.buckets[bucket]
	slow := s.slow
	s.mu.Unlock()
	if !known || key == "" {
		fail(w, http.StatusNotFound, "NoSuchBucket", "no such bucket")
		return
	}

	uploadID := q.Get("uploadId")
	switch {
	case r.Method == http.MethodPost && q.Has("uploads"):
		s.create(w, r, bucket, key)
	case r.Method == http.MethodPut && uploadID != "":
		if slow > 0 {
			time.Sleep(slow)
		}
		s.putPart(w, r, bucket, key, uploadID, q.Get("partNumber"))
	case r.Method == http.MethodGet && uploadID != "":
		s.listParts(w, bucket, key, uploadID, q.Get("max-parts"), q.Get("part-number-marker"))
	case r.Method == http.MethodPost && uploadID != "":
		s.complete(w, r, bucket, key, uploadID)
	case r.Method == http.MethodDelete && uploadID != "":
		s.mu.Lock()
		_, ok := s.find(bucket, key, uploadID)
		delete(s.uploads, uploadID)
		s.mu.Unlock()
		if !ok {
			fail(w, http.StatusNotFound, "NoSuchUpload", "no such upload")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut:
		s.put(w, r, bucket, key)
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		s.get(w, r, bucket, key)
	case r.Method == http.MethodDelete:
		s.mu.Lock()
		delete(s.buckets[bucket], key)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "not supported")
	}
}

// find returns the upload with this id if it is for this bucket and key.
// The caller holds the lock.
func (s *Server) find(bucket, key, id string) (*upload, bool) {
	u, ok := s.uploads[id]
	if !ok || u.bucket != bucket || u.key != key {
		return nil, false
	}
	return u, true
}

func (s *Server) create(w http.ResponseWriter, r *http.Request, bucket, key string) {
	var b [12]byte
	_, _ = rand.Read(b[:])
	// Real upload ids hold characters that need escaping in a URL; so does
	// this one, so the client's escaping is exercised.
	id := "U+" + hex.EncodeToString(b[:]) + "/=="
	s.mu.Lock()
	s.uploads[id] = &upload{bucket: bucket, key: key, contentType: r.Header.Get("Content-Type"), parts: map[int][]byte{}}
	s.mu.Unlock()
	writeXML(w, struct {
		XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
		Bucket   string
		Key      string
		UploadId string
	}{Bucket: bucket, Key: key, UploadId: id})
}

func (s *Server) putPart(w http.ResponseWriter, r *http.Request, bucket, key, id, number string) {
	n, err := strconv.Atoi(number)
	if err != nil || n < 1 || n > 10000 {
		fail(w, http.StatusBadRequest, "InvalidArgument", "part number must be 1 to 10000")
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "IncompleteBody", "the body ended early")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.find(bucket, key, id)
	if !ok {
		fail(w, http.StatusNotFound, "NoSuchUpload", "no such upload")
		return
	}
	// Only a part that would otherwise have been stored uses up a failure
	// the test asked for; a stray part of a cancelled upload does not.
	if s.failNext > 0 {
		s.failNext--
		fail(w, http.StatusInternalServerError, "InternalError", "a failure the test asked for")
		return
	}
	u.parts[n] = data
	w.Header().Set("ETag", etag(data))
	w.WriteHeader(http.StatusOK)
}

type xmlPart struct {
	PartNumber int
	ETag       string
	Size       int64 `xml:",omitempty"`
}

func (s *Server) listParts(w http.ResponseWriter, bucket, key, id, maxParts, marker string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.find(bucket, key, id)
	if !ok {
		fail(w, http.StatusNotFound, "NoSuchUpload", "no such upload")
		return
	}
	limit, _ := strconv.Atoi(maxParts)
	if limit < 1 || limit > 1000 {
		limit = 1000
	}
	after, _ := strconv.Atoi(marker)
	numbers := make([]int, 0, len(u.parts))
	for n := range u.parts {
		if n > after {
			numbers = append(numbers, n)
		}
	}
	sort.Ints(numbers)
	out := struct {
		XMLName              xml.Name `xml:"ListPartsResult"`
		IsTruncated          bool
		NextPartNumberMarker int
		Part                 []xmlPart
	}{}
	if len(numbers) > limit {
		numbers = numbers[:limit]
		out.IsTruncated = true
		out.NextPartNumberMarker = numbers[limit-1]
	}
	for _, n := range numbers {
		out.Part = append(out.Part, xmlPart{PartNumber: n, ETag: etag(u.parts[n]), Size: int64(len(u.parts[n]))})
	}
	writeXML(w, out)
}

func (s *Server) complete(w http.ResponseWriter, r *http.Request, bucket, key, id string) {
	var in struct {
		Part []xmlPart
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if got := r.Header.Get("X-Amz-Content-Sha256"); got != sigv4.SHA256Hex(body) {
		fail(w, http.StatusBadRequest, "XAmzContentSHA256Mismatch", "the body does not match its stated hash")
		return
	}
	if err := xml.Unmarshal(body, &in); err != nil || len(in.Part) == 0 {
		fail(w, http.StatusBadRequest, "MalformedXML", "the part list could not be read")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.find(bucket, key, id)
	if !ok {
		fail(w, http.StatusNotFound, "NoSuchUpload", "no such upload")
		return
	}
	var whole bytes.Buffer
	for i, p := range in.Part {
		data, ok := u.parts[p.PartNumber]
		if !ok || etag(data) != p.ETag || (i > 0 && in.Part[i-1].PartNumber >= p.PartNumber) {
			fail(w, http.StatusBadRequest, "InvalidPart", "a listed part is missing, changed or out of order")
			return
		}
		if i < len(in.Part)-1 {
			if int64(len(data)) < s.MinPart {
				fail(w, http.StatusBadRequest, "EntityTooSmall", "a part other than the last is too small")
				return
			}
			if len(data) != len(u.parts[in.Part[0].PartNumber]) {
				fail(w, http.StatusBadRequest, "InvalidPart", "all parts except the last must be the same size")
				return
			}
		}
		whole.Write(data)
	}
	s.buckets[bucket][key] = object{data: whole.Bytes(), contentType: u.contentType}
	delete(s.uploads, id)
	writeXML(w, struct {
		XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
		Bucket  string
		Key     string
		ETag    string
	}{Bucket: bucket, Key: key, ETag: etag(whole.Bytes())})
}

func (s *Server) put(w http.ResponseWriter, r *http.Request, bucket, key string) {
	if src := r.Header.Get("X-Amz-Copy-Source"); src != "" {
		srcBucket, srcKey, _ := strings.Cut(strings.TrimPrefix(src, "/"), "/")
		s.mu.Lock()
		o, ok := s.buckets[srcBucket][srcKey]
		if ok {
			s.buckets[bucket][key] = o
		}
		s.mu.Unlock()
		if !ok {
			fail(w, http.StatusNotFound, "NoSuchKey", "no such object to copy")
			return
		}
		writeXML(w, struct {
			XMLName xml.Name `xml:"CopyObjectResult"`
			ETag    string
		}{ETag: etag(o.data)})
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "IncompleteBody", "the body ended early")
		return
	}
	if got := r.Header.Get("X-Amz-Content-Sha256"); got != sigv4.Unsigned && got != sigv4.SHA256Hex(data) {
		fail(w, http.StatusBadRequest, "XAmzContentSHA256Mismatch", "the body does not match its stated hash")
		return
	}
	s.mu.Lock()
	s.buckets[bucket][key] = object{data: data, contentType: r.Header.Get("Content-Type")}
	s.mu.Unlock()
	w.Header().Set("ETag", etag(data))
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, bucket, key string) {
	s.mu.Lock()
	o, ok := s.buckets[bucket][key]
	s.mu.Unlock()
	if !ok {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fail(w, http.StatusNotFound, "NoSuchKey", "no such object")
		return
	}
	q := r.URL.Query()
	ct := o.contentType
	if v := q.Get("response-content-type"); v != "" {
		ct = v
	}
	w.Header().Set("Content-Type", ct)
	if v := q.Get("response-content-disposition"); v != "" {
		w.Header().Set("Content-Disposition", v)
	}
	w.Header().Set("ETag", etag(o.data))
	// ServeContent answers Range requests and HEAD.
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(o.data))
}
