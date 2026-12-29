// Package sigv4 signs and checks requests the way the S3 API expects
// ("AWS Signature Version 4"). Keel uses it to talk to Cloudflare R2 without
// the AWS SDK: it makes signed links a browser can upload to or download
// from, signs the server's own requests, and lets the stand-in S3 server
// used in tests check both.
//
// A signature is an HMAC-SHA256 over a description of the request: its
// method, path, query, some of its headers and the time. A mistake here
// makes the storage service refuse a request; it cannot make the service
// accept one it should not, because the service works the signature out for
// itself.
package sigv4

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Credentials are an access key and the scope it signs for.
type Credentials struct {
	// AccessKeyID names the key. It is not secret.
	AccessKeyID string
	// SecretAccessKey is the secret the signatures are made with.
	SecretAccessKey string
	// Region is the region name in the scope. R2 uses "auto".
	Region string
	// Service is the service name in the scope, "s3".
	Service string
}

const (
	algorithm = "AWS4-HMAC-SHA256"
	// Unsigned is the body hash of a request whose body is not covered by
	// the signature, as with every signed link.
	Unsigned = "UNSIGNED-PAYLOAD"
	// EmptySHA256 is the SHA-256 of an empty body, in hex.
	EmptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	// MaxSkew is how far a signed request's time may be from the checker's.
	MaxSkew = 15 * time.Minute

	timeFormat = "20060102T150405Z"
	dateFormat = "20060102"
)

var (
	// ErrSignature means the request is not signed, or its signature does
	// not match the request.
	ErrSignature = errors.New("the signature does not match the request")
	// ErrExpired means the signature was valid but its time has passed.
	ErrExpired = errors.New("the signed request has expired")
)

// SHA256Hex returns the SHA-256 of data in hex, the form a signed request
// states its body's hash in.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Escape encodes s the way the signature recipe requires: every byte except
// letters, digits and "-", "_", ".", "~" becomes %XX.
func Escape(s string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&15])
	}
	return b.String()
}

// EscapePath encodes a decoded URL path, keeping its slashes.
func EscapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = Escape(s)
	}
	return strings.Join(parts, "/")
}

// canonicalQuery writes query parameters sorted and escaped as the recipe
// requires. skip names one parameter to leave out.
func canonicalQuery(v url.Values, skip string) string {
	keys := make([]string, 0, len(v))
	for k := range v {
		if k != skip {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		vals := append([]string(nil), v[k]...)
		sort.Strings(vals)
		for _, val := range vals {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(Escape(k))
			b.WriteByte('=')
			b.WriteString(Escape(val))
		}
	}
	return b.String()
}

// signature computes the signature for a request described by its parts.
// headers maps lower-case header names to values; every one is signed.
func signature(c Credentials, method, path, query string, headers map[string]string, payload string, at time.Time) (sig, signedNames string) {
	names := make([]string, 0, len(headers))
	for n := range headers {
		names = append(names, n)
	}
	sort.Strings(names)
	var canon strings.Builder
	canon.WriteString(method)
	canon.WriteByte('\n')
	canon.WriteString(path)
	canon.WriteByte('\n')
	canon.WriteString(query)
	canon.WriteByte('\n')
	for _, n := range names {
		canon.WriteString(n)
		canon.WriteByte(':')
		canon.WriteString(strings.Join(strings.Fields(headers[n]), " "))
		canon.WriteByte('\n')
	}
	signedNames = strings.Join(names, ";")
	canon.WriteByte('\n')
	canon.WriteString(signedNames)
	canon.WriteByte('\n')
	canon.WriteString(payload)

	toSign := algorithm + "\n" + at.UTC().Format(timeFormat) + "\n" + scope(c, at) + "\n" + SHA256Hex([]byte(canon.String()))

	mac := func(key []byte, s string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(s))
		return h.Sum(nil)
	}
	key := mac([]byte("AWS4"+c.SecretAccessKey), at.UTC().Format(dateFormat))
	key = mac(key, c.Region)
	key = mac(key, c.Service)
	key = mac(key, "aws4_request")
	return hex.EncodeToString(mac(key, toSign)), signedNames
}

// scope is the date, region and service a signature is valid for.
func scope(c Credentials, at time.Time) string {
	return at.UTC().Format(dateFormat) + "/" + c.Region + "/" + c.Service + "/aws4_request"
}

// Presign returns a link that lets its holder make one request without
// credentials: method on u, within ttl of now. u's Path is the decoded path
// and its query the request's own parameters. signed lists headers the
// request must carry with exactly these values, for example Content-Length
// to fix the size of an upload; the host is always signed. The body is not
// signed.
func Presign(c Credentials, method string, u *url.URL, signed http.Header, now time.Time, ttl time.Duration) string {
	headers := map[string]string{"host": u.Host}
	for name, vals := range signed {
		if len(vals) > 0 {
			headers[strings.ToLower(name)] = vals[0]
		}
	}
	names := make([]string, 0, len(headers))
	for n := range headers {
		names = append(names, n)
	}
	sort.Strings(names)

	q := u.Query()
	q.Set("X-Amz-Algorithm", algorithm)
	q.Set("X-Amz-Credential", c.AccessKeyID+"/"+scope(c, now))
	q.Set("X-Amz-Date", now.UTC().Format(timeFormat))
	q.Set("X-Amz-Expires", strconv.Itoa(int(ttl/time.Second)))
	q.Set("X-Amz-SignedHeaders", strings.Join(names, ";"))
	query := canonicalQuery(q, "")
	path := EscapePath(u.Path)
	sig, _ := signature(c, method, path, query, headers, Unsigned, now)
	return u.Scheme + "://" + u.Host + path + "?" + query + "&X-Amz-Signature=" + sig
}

// SignRequest signs r in place with an Authorization header, for requests
// the server makes itself. Every header already set on r is signed, along
// with the host, the time and the body's hash; payloadSHA256 is that hash in
// hex (EmptySHA256 for no body). The request's path and query are rewritten
// in the escaped form that was signed, so what is sent is what was signed.
func SignRequest(c Credentials, r *http.Request, payloadSHA256 string, now time.Time) {
	r.Header.Set("X-Amz-Date", now.UTC().Format(timeFormat))
	r.Header.Set("X-Amz-Content-Sha256", payloadSHA256)
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	headers := map[string]string{"host": host}
	for name, vals := range r.Header {
		if len(vals) > 0 && name != "Authorization" {
			headers[strings.ToLower(name)] = vals[0]
		}
	}
	path := EscapePath(r.URL.Path)
	query := canonicalQuery(r.URL.Query(), "")
	r.URL.RawPath = path
	r.URL.RawQuery = query
	sig, names := signature(c, r.Method, path, query, headers, payloadSHA256, now)
	r.Header.Set("Authorization", algorithm+" Credential="+c.AccessKeyID+"/"+scope(c, now)+", SignedHeaders="+names+", Signature="+sig)
}

// Verify checks a request a server received against c, as the storage
// service would: a signed link (signature in the query) or a signed request
// (Authorization header). It returns ErrSignature when the request is
// unsigned, signed by another key, or differs from what was signed, and
// ErrExpired when the signature's time has passed.
func Verify(c Credentials, r *http.Request, now time.Time) error {
	q := r.URL.Query()
	var (
		given, credential, payload string
		names                      []string
		at                         time.Time
		life                       time.Duration
		err                        error
		query                      string
	)
	if auth := r.Header.Get("Authorization"); auth != "" {
		rest, ok := strings.CutPrefix(auth, algorithm+" ")
		if !ok {
			return ErrSignature
		}
		for _, field := range strings.Split(rest, ",") {
			k, v, _ := strings.Cut(strings.TrimSpace(field), "=")
			switch k {
			case "Credential":
				credential = v
			case "SignedHeaders":
				names = strings.Split(v, ";")
			case "Signature":
				given = v
			}
		}
		at, err = time.Parse(timeFormat, r.Header.Get("X-Amz-Date"))
		if err != nil {
			return ErrSignature
		}
		payload = r.Header.Get("X-Amz-Content-Sha256")
		life = MaxSkew
		query = canonicalQuery(q, "")
	} else {
		given = q.Get("X-Amz-Signature")
		credential = q.Get("X-Amz-Credential")
		names = strings.Split(q.Get("X-Amz-SignedHeaders"), ";")
		at, err = time.Parse(timeFormat, q.Get("X-Amz-Date"))
		if err != nil || q.Get("X-Amz-Algorithm") != algorithm {
			return ErrSignature
		}
		secs, err := strconv.Atoi(q.Get("X-Amz-Expires"))
		if err != nil || secs < 1 || secs > 604800 {
			return ErrSignature
		}
		life = time.Duration(secs) * time.Second
		payload = Unsigned
		query = canonicalQuery(q, "X-Amz-Signature")
	}
	if given == "" || credential != c.AccessKeyID+"/"+scope(c, at) {
		return ErrSignature
	}

	headers := make(map[string]string, len(names))
	hostSigned := false
	for _, n := range names {
		var v string
		switch n {
		case "host":
			v, hostSigned = r.Host, true
		case "content-length":
			v = r.Header.Get("Content-Length")
			if v == "" && r.ContentLength > 0 {
				v = strconv.FormatInt(r.ContentLength, 10)
			}
		default:
			v = r.Header.Get(n)
		}
		if v == "" {
			return ErrSignature
		}
		headers[n] = v
	}
	if !hostSigned {
		return ErrSignature
	}
	want, _ := signature(c, r.Method, EscapePath(r.URL.Path), query, headers, payload, at)
	if !hmac.Equal([]byte(want), []byte(given)) {
		return ErrSignature
	}
	if now.After(at.Add(life)) || now.Before(at.Add(-MaxSkew)) {
		return ErrExpired
	}
	return nil
}
