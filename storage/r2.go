package storage

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/storage/internal/sigv4"
)

// R2Config is what the R2 driver needs to reach a Cloudflare R2 account.
type R2Config struct {
	// Endpoint is the account's S3 address, for example
	// https://<account>.r2.cloudflarestorage.com, or the jurisdiction form
	// such as https://<account>.eu.r2.cloudflarestorage.com.
	Endpoint string
	// AccessKeyID names an access key with "Object Read & Write" on the
	// buckets below and nothing else.
	AccessKeyID string
	// SecretAccessKey is the key's secret.
	SecretAccessKey config.Secret
	// Bucket is the private bucket. Every upload lands here.
	Bucket string
	// PublicBucket is the optional bucket served from PublicURL.
	PublicBucket string
	// PublicURL is the public bucket's own domain, for example
	// https://files.example.com. Required with PublicBucket.
	PublicURL string
	// HTTPClient replaces the default client. Tests use it to reach a
	// stand-in server.
	HTTPClient *http.Client
}

// R2 is the Driver for Cloudflare R2, through its S3 API. It is Keel's own
// small client: it signs requests with the standard library and knows only
// the calls the Driver interface needs.
type R2 struct {
	cfg      R2Config
	creds    sigv4.Credentials
	endpoint *url.URL
	client   *http.Client
	now      func() time.Time
	// listPage is how many parts are asked for at a time.
	listPage int
}

// plainOrigin reports whether s is an https address with a host and nothing
// after it.
func plainOrigin(s string) (*url.URL, bool) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.User != nil {
		return nil, false
	}
	u.Path = ""
	// Host names are not case-sensitive; the page's security policy wants
	// them in lower case.
	u.Host = strings.ToLower(u.Host)
	return u, true
}

// NewR2 returns the R2 driver, or an error that names what is wrong with
// the settings. It does not contact R2.
func NewR2(c R2Config) (*R2, error) {
	endpoint, ok := plainOrigin(c.Endpoint)
	if !ok {
		return nil, errors.New("storage: the R2 endpoint must be an https address with nothing after the host")
	}
	if c.AccessKeyID == "" || c.SecretAccessKey == "" {
		return nil, errors.New("storage: the R2 access key id and secret are required")
	}
	if c.Bucket == "" {
		return nil, errors.New("storage: the private bucket's name is required")
	}
	if (c.PublicBucket == "") != (c.PublicURL == "") {
		return nil, errors.New("storage: the public bucket and its address must be set together")
	}
	if c.PublicBucket == c.Bucket {
		return nil, errors.New("storage: the public bucket must not be the private bucket")
	}
	if c.PublicURL != "" {
		if _, err := url.Parse(c.PublicURL); err != nil || !strings.HasPrefix(c.PublicURL, "https://") {
			return nil, errors.New("storage: the public bucket's address must start with https://")
		}
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       90 * time.Second,
		}}
	}
	return &R2{
		cfg:      c,
		creds:    sigv4.Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey.Reveal(), Region: "auto", Service: "s3"},
		endpoint: endpoint,
		client:   client,
		now:      time.Now,
		listPage: 1000,
	}, nil
}

// bucket returns the name of b.
func (r *R2) bucket(b Bucket) string {
	if b == Public {
		return r.cfg.PublicBucket
	}
	return r.cfg.Bucket
}

// objectURL returns the address of key in b, with its decoded path.
func (r *R2) objectURL(b Bucket, key string, q url.Values) *url.URL {
	u := *r.endpoint
	u.Path = "/" + r.bucket(b) + "/" + key
	u.RawQuery = q.Encode()
	return &u
}

// apiError is an error answer from the storage service.
type apiError struct {
	Status  int
	Code    string
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("storage: the storage service answered %d %s: %s", e.Status, e.Code, e.Message)
}

// do sends one signed request and returns the answer when it is a success.
// Network failures and 5xx answers are tried three times. The caller closes
// the body.
func (r *R2) do(ctx context.Context, method string, b Bucket, key string, q url.Values, h http.Header, body []byte) (*http.Response, error) {
	if b == Public && r.cfg.PublicBucket == "" {
		return nil, errors.New("storage: no public bucket is configured")
	}
	hash := sigv4.EmptySHA256
	if body != nil {
		hash = sigv4.SHA256Hex(body)
	}
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * 200 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, r.objectURL(b, key, q).String(), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		for name, vals := range h {
			req.Header[name] = vals
		}
		sigv4.SignRequest(r.creds, req, hash, r.now())
		res, err := r.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// The error text holds the address, never the secret: the
			// secret is only ever used as an HMAC key.
			last = fmt.Errorf("storage: reaching the storage service: %w", err)
			continue
		}
		if res.StatusCode < 300 {
			return res, nil
		}
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		apiErr := &apiError{Status: res.StatusCode}
		var doc struct {
			Code    string
			Message string
		}
		if xml.Unmarshal(raw, &doc) == nil {
			apiErr.Code, apiErr.Message = doc.Code, doc.Message
		}
		last = apiErr
		if res.StatusCode < 500 {
			break
		}
	}
	var apiErr *apiError
	if errors.As(last, &apiErr) && apiErr.Status == http.StatusNotFound {
		if apiErr.Code == "NoSuchUpload" {
			return nil, ErrNoUpload
		}
		if apiErr.Code == "NoSuchKey" || apiErr.Code == "" {
			return nil, ErrNotFound
		}
	}
	return nil, last
}

// drain reads and closes an answer nobody needs.
func drain(res *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	res.Body.Close()
}

// readXML decodes an answer's body into v and closes it. Some S3 calls
// answer 200 with an error document, so that is checked first.
func readXML(res *http.Response, v any) error {
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("storage: reading the storage service's answer: %w", err)
	}
	var probe struct {
		XMLName xml.Name
		Code    string
		Message string
	}
	if xml.Unmarshal(raw, &probe) == nil && probe.XMLName.Local == "Error" {
		return &apiError{Status: res.StatusCode, Code: probe.Code, Message: probe.Message}
	}
	if v == nil {
		return nil
	}
	if err := xml.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("storage: the storage service's answer could not be read: %w", err)
	}
	return nil
}

// CreateUpload implements Driver.
func (r *R2) CreateUpload(ctx context.Context, b Bucket, key, contentType string) (string, error) {
	res, err := r.do(ctx, http.MethodPost, b, key, url.Values{"uploads": {""}}, http.Header{"Content-Type": {contentType}}, nil)
	if err != nil {
		return "", err
	}
	var out struct {
		UploadId string
	}
	if err := readXML(res, &out); err != nil {
		return "", err
	}
	if out.UploadId == "" {
		return "", errors.New("storage: the storage service started an upload without an id")
	}
	return out.UploadId, nil
}

// SignPart implements Driver.
func (r *R2) SignPart(b Bucket, key, uploadID string, number int, size int64, ttl time.Duration) (string, error) {
	u := r.objectURL(b, key, url.Values{"partNumber": {strconv.Itoa(number)}, "uploadId": {uploadID}})
	signed := http.Header{"Content-Length": {strconv.FormatInt(size, 10)}}
	return sigv4.Presign(r.creds, http.MethodPut, u, signed, r.now(), ttl), nil
}

// ListParts implements Driver.
func (r *R2) ListParts(ctx context.Context, b Bucket, key, uploadID string) ([]Part, error) {
	var parts []Part
	marker := 0
	for {
		q := url.Values{"uploadId": {uploadID}, "max-parts": {strconv.Itoa(r.listPage)}}
		if marker > 0 {
			q.Set("part-number-marker", strconv.Itoa(marker))
		}
		res, err := r.do(ctx, http.MethodGet, b, key, q, nil, nil)
		if err != nil {
			return nil, err
		}
		var out struct {
			IsTruncated          bool
			NextPartNumberMarker int
			Part                 []struct {
				PartNumber int
				ETag       string
				Size       int64
			}
		}
		if err := readXML(res, &out); err != nil {
			return nil, err
		}
		for _, p := range out.Part {
			parts = append(parts, Part{Number: p.PartNumber, Size: p.Size, ETag: p.ETag})
		}
		if !out.IsTruncated || out.NextPartNumberMarker <= marker {
			return parts, nil
		}
		marker = out.NextPartNumberMarker
	}
}

// CompleteUpload implements Driver.
func (r *R2) CompleteUpload(ctx context.Context, b Bucket, key, uploadID string, parts []Part) error {
	type xmlPart struct {
		PartNumber int
		ETag       string
	}
	doc := struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Part    []xmlPart
	}{}
	for _, p := range parts {
		doc.Part = append(doc.Part, xmlPart{PartNumber: p.Number, ETag: p.ETag})
	}
	body, err := xml.Marshal(doc)
	if err != nil {
		return err
	}
	res, err := r.do(ctx, http.MethodPost, b, key, url.Values{"uploadId": {uploadID}}, http.Header{"Content-Type": {"application/xml"}}, body)
	if err != nil {
		return err
	}
	return readXML(res, nil)
}

// AbortUpload implements Driver.
func (r *R2) AbortUpload(ctx context.Context, b Bucket, key, uploadID string) error {
	res, err := r.do(ctx, http.MethodDelete, b, key, url.Values{"uploadId": {uploadID}}, nil, nil)
	if errors.Is(err, ErrNoUpload) || errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	drain(res)
	return nil
}

// Head implements Driver.
func (r *R2) Head(ctx context.Context, b Bucket, key string) (Object, error) {
	res, err := r.do(ctx, http.MethodHead, b, key, nil, nil, nil)
	if err != nil {
		return Object{}, err
	}
	drain(res)
	return Object{Size: res.ContentLength, ContentType: res.Header.Get("Content-Type")}, nil
}

// Read implements Driver.
func (r *R2) Read(ctx context.Context, b Bucket, key string, offset, length int64) (io.ReadCloser, error) {
	h := http.Header{}
	if length >= 0 {
		h.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
	} else if offset > 0 {
		h.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	res, err := r.do(ctx, http.MethodGet, b, key, nil, h, nil)
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// Put implements Driver.
func (r *R2) Put(ctx context.Context, b Bucket, key, contentType string, data []byte) error {
	if data == nil {
		data = []byte{}
	}
	res, err := r.do(ctx, http.MethodPut, b, key, nil, http.Header{"Content-Type": {contentType}}, data)
	if err != nil {
		return err
	}
	drain(res)
	return nil
}

// Copy implements Driver.
func (r *R2) Copy(ctx context.Context, from Bucket, fromKey string, to Bucket, toKey string) error {
	src := "/" + r.bucket(from) + "/" + sigv4.EscapePath(fromKey)
	res, err := r.do(ctx, http.MethodPut, to, toKey, nil, http.Header{"X-Amz-Copy-Source": {src}}, nil)
	if err != nil {
		return err
	}
	return readXML(res, nil)
}

// Delete implements Driver.
func (r *R2) Delete(ctx context.Context, b Bucket, key string) error {
	res, err := r.do(ctx, http.MethodDelete, b, key, nil, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	drain(res)
	return nil
}

// SignGet implements Driver.
func (r *R2) SignGet(b Bucket, key string, o GetOptions, ttl time.Duration) (string, error) {
	q := url.Values{}
	if o.Download != "" {
		q.Set("response-content-disposition", disposition(o.Download))
	}
	if o.ContentType != "" {
		q.Set("response-content-type", o.ContentType)
	}
	return sigv4.Presign(r.creds, http.MethodGet, r.objectURL(b, key, q), nil, r.now(), ttl), nil
}

// PublicURL implements Driver.
func (r *R2) PublicURL(key string) string {
	if r.cfg.PublicURL == "" {
		return ""
	}
	return strings.TrimRight(r.cfg.PublicURL, "/") + "/" + sigv4.EscapePath(key)
}

// HasPublic implements Driver.
func (r *R2) HasPublic() bool { return r.cfg.PublicBucket != "" }

// Policy implements Driver. Parts are sent to the S3 address; private files
// are shown from it through signed links, public ones from their own domain.
func (r *R2) Policy() Policy {
	s3 := r.endpoint.Scheme + "://" + r.endpoint.Host
	show := []string{s3}
	if u, err := url.Parse(r.cfg.PublicURL); err == nil && u.Host != "" {
		show = append(show, u.Scheme+"://"+strings.ToLower(u.Host))
	}
	return Policy{Connect: []string{s3}, Image: show, Media: append([]string(nil), show...)}
}
