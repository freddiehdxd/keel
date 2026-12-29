package storage

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DiskPath is where a site serves the disk driver's handler. storageweb
// mounts it there.
const DiskPath = "/_storage"

// Disk is the Driver that keeps files in a folder, for working offline and
// for tests. It follows the same steps as R2, with the site standing in for
// the storage service: a "signed link" is an address under DiskPath on the
// site itself, carrying an expiry time and an HMAC, and the bytes are
// received by Handler.
//
// It is for a developer's machine. Files pass through the Go server, which
// is exactly what the R2 driver avoids, so LoadConfig refuses it in
// production builds.
type Disk struct {
	dir  string
	base string
	key  []byte
	now  func() time.Time

	mu        sync.Mutex
	failParts int // test hook: answer this many part uploads with an error
}

// NewDisk returns a disk driver that keeps its files under dir, creating it
// if needed. base is what its links start with: DiskPath for a site, or a
// full address in tests. The key its links are signed with is kept in the
// folder, so links and unfinished uploads survive a restart.
func NewDisk(dir, base string) (*Disk, error) {
	for _, sub := range []string{"objects", "types", "uploads"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, fmt.Errorf("storage: creating the storage folder: %w", err)
		}
	}
	secretFile := filepath.Join(dir, ".secret")
	key, err := os.ReadFile(secretFile)
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(key) < 32) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		err = os.WriteFile(secretFile, key, 0o600)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: the storage folder's signing key: %w", err)
	}
	return &Disk{dir: dir, base: strings.TrimRight(base, "/"), key: key, now: time.Now}, nil
}

// safeKey is what an object key may look like on disk. Keys are made by the
// service and always fit; the check is here so that no caller, and no
// request, can reach outside the folder.
var safeKey = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*(/[A-Za-z0-9_-][A-Za-z0-9._-]*)*$`)

// safeID is what an upload id looks like.
var safeID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func bucketName(b Bucket) string {
	if b == Public {
		return "public"
	}
	return "private"
}

// objectPath returns where an object's bytes and its type are kept.
func (d *Disk) objectPath(b Bucket, key string) (data, typ string, err error) {
	if !safeKey.MatchString(key) || len(key) > 512 {
		return "", "", errors.New("storage: the object key is not one the disk driver accepts")
	}
	rel := filepath.FromSlash(key)
	return filepath.Join(d.dir, "objects", bucketName(b), rel), filepath.Join(d.dir, "types", bucketName(b), rel), nil
}

// uploadDir returns the folder of an unfinished upload.
func (d *Disk) uploadDir(id string) (string, error) {
	if !safeID.MatchString(id) {
		return "", ErrNoUpload
	}
	return filepath.Join(d.dir, "uploads", id), nil
}

// sign returns the HMAC of the fields, in hex.
func (d *Disk) sign(fields ...string) string {
	h := hmac.New(sha256.New, d.key)
	for _, f := range fields {
		h.Write([]byte(strconv.Itoa(len(f))))
		h.Write([]byte{':'})
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CreateUpload implements Driver.
func (d *Disk) CreateUpload(_ context.Context, b Bucket, key, contentType string) (string, error) {
	if _, _, err := d.objectPath(b, key); err != nil {
		return "", err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(raw[:])
	dir, _ := d.uploadDir(id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("storage: starting an upload: %w", err)
	}
	meta := bucketName(b) + "\n" + key + "\n" + contentType
	if err := os.WriteFile(filepath.Join(dir, "meta"), []byte(meta), 0o600); err != nil {
		return "", fmt.Errorf("storage: starting an upload: %w", err)
	}
	return id, nil
}

// uploadMeta checks that the upload exists and is for this object, and
// returns its folder and stored type.
func (d *Disk) uploadMeta(b Bucket, key, id string) (dir, contentType string, err error) {
	dir, err = d.uploadDir(id)
	if err != nil {
		return "", "", err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "meta"))
	if err != nil {
		return "", "", ErrNoUpload
	}
	fields := strings.SplitN(string(raw), "\n", 3)
	if len(fields) != 3 || fields[0] != bucketName(b) || fields[1] != key {
		return "", "", ErrNoUpload
	}
	return dir, fields[2], nil
}

// SignPart implements Driver.
func (d *Disk) SignPart(b Bucket, key, uploadID string, number int, size int64, ttl time.Duration) (string, error) {
	if !safeID.MatchString(uploadID) {
		return "", ErrNoUpload
	}
	exp := strconv.FormatInt(d.now().Add(ttl).Unix(), 10)
	n, sz := strconv.Itoa(number), strconv.FormatInt(size, 10)
	sig := d.sign("PUT", uploadID, n, sz, exp)
	return d.base + "/part?uploadId=" + uploadID + "&partNumber=" + n + "&size=" + sz + "&exp=" + exp + "&sig=" + sig, nil
}

// ListParts implements Driver.
func (d *Disk) ListParts(_ context.Context, b Bucket, key, uploadID string) ([]Part, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dir, _, err := d.uploadMeta(b, key, uploadID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, ErrNoUpload
	}
	var parts []Part
	for _, e := range entries {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		tag, _ := os.ReadFile(filepath.Join(dir, e.Name()+".etag"))
		parts = append(parts, Part{Number: n, Size: info.Size(), ETag: string(tag)})
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].Number < parts[j].Number })
	return parts, nil
}

// CompleteUpload implements Driver. Like R2, it requires every part except
// the last to be the same size.
func (d *Disk) CompleteUpload(_ context.Context, b Bucket, key, uploadID string, parts []Part) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	dir, contentType, err := d.uploadMeta(b, key, uploadID)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return errors.New("storage: an upload cannot be finished without parts")
	}
	dataPath, typePath, err := d.objectPath(b, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dataPath), 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(typePath), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dataPath), ".joining-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	for i, p := range parts {
		name := filepath.Join(dir, strconv.Itoa(p.Number))
		tag, _ := os.ReadFile(name + ".etag")
		info, err := os.Stat(name)
		if err != nil || string(tag) != p.ETag || info.Size() != p.Size || (i > 0 && parts[i-1].Number >= p.Number) {
			return errors.New("storage: a listed part is missing, changed or out of order")
		}
		if i < len(parts)-1 && p.Size != parts[0].Size {
			return errors.New("storage: all parts except the last must be the same size")
		}
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(tmp, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.WriteFile(typePath, []byte(contentType), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), dataPath); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// AbortUpload implements Driver.
func (d *Disk) AbortUpload(_ context.Context, b Bucket, key, uploadID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	dir, _, err := d.uploadMeta(b, key, uploadID)
	if errors.Is(err, ErrNoUpload) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// Head implements Driver.
func (d *Disk) Head(_ context.Context, b Bucket, key string) (Object, error) {
	dataPath, typePath, err := d.objectPath(b, key)
	if err != nil {
		return Object{}, err
	}
	info, err := os.Stat(dataPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Object{}, ErrNotFound
		}
		return Object{}, err
	}
	typ, _ := os.ReadFile(typePath)
	return Object{Size: info.Size(), ContentType: string(typ)}, nil
}

// limitedFile reads part of a file and closes it.
type limitedFile struct {
	io.Reader
	f *os.File
}

func (l limitedFile) Close() error { return l.f.Close() }

// Read implements Driver.
func (d *Disk) Read(_ context.Context, b Bucket, key string, offset, length int64) (io.ReadCloser, error) {
	dataPath, _, err := d.objectPath(b, key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dataPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	if length < 0 {
		return f, nil
	}
	return limitedFile{Reader: io.LimitReader(f, length), f: f}, nil
}

// Put implements Driver.
func (d *Disk) Put(_ context.Context, b Bucket, key, contentType string, data []byte) error {
	dataPath, typePath, err := d.objectPath(b, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dataPath), 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(typePath), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(typePath, []byte(contentType), 0o600); err != nil {
		return err
	}
	return os.WriteFile(dataPath, data, 0o600)
}

// Copy implements Driver.
func (d *Disk) Copy(ctx context.Context, from Bucket, fromKey string, to Bucket, toKey string) error {
	obj, err := d.Head(ctx, from, fromKey)
	if err != nil {
		return err
	}
	src, err := d.Read(ctx, from, fromKey, 0, -1)
	if err != nil {
		return err
	}
	defer src.Close()
	dataPath, typePath, err := d.objectPath(to, toKey)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dataPath), 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(typePath), 0o700); err != nil {
		return err
	}
	dst, err := os.Create(dataPath)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	return os.WriteFile(typePath, []byte(obj.ContentType), 0o600)
}

// Delete implements Driver.
func (d *Disk) Delete(_ context.Context, b Bucket, key string) error {
	dataPath, typePath, err := d.objectPath(b, key)
	if err != nil {
		return err
	}
	_ = os.Remove(typePath)
	if err := os.Remove(dataPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SignGet implements Driver.
func (d *Disk) SignGet(b Bucket, key string, o GetOptions, ttl time.Duration) (string, error) {
	if !safeKey.MatchString(key) {
		return "", errors.New("storage: the object key is not one the disk driver accepts")
	}
	exp := strconv.FormatInt(d.now().Add(ttl).Unix(), 10)
	sig := d.sign("GET", bucketName(b), key, o.Download, o.ContentType, exp)
	q := url.Values{}
	if o.Download != "" {
		q.Set("dl", o.Download)
	}
	if o.ContentType != "" {
		q.Set("ct", o.ContentType)
	}
	q.Set("exp", exp)
	q.Set("sig", sig)
	// The key holds only characters that need no escaping.
	return d.base + "/object?b=" + bucketName(b) + "&k=" + key + "&" + q.Encode(), nil
}

// PublicURL implements Driver.
func (d *Disk) PublicURL(key string) string { return d.base + "/public?k=" + key }

// HasPublic implements Driver. The disk driver always has a public folder.
func (d *Disk) HasPublic() bool { return true }

// Policy implements Driver. Everything is on the site itself, which the
// policy already allows.
func (d *Disk) Policy() Policy { return Policy{} }

// Handler receives parts and serves files for the links this driver makes.
// Mount it at DiskPath for PUT and GET. It checks the link's signature and
// expiry itself, so it needs no login.
func (d *Disk) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch what := path.Base(r.URL.Path); {
		case what == "part" && r.Method == http.MethodPut:
			d.receivePart(w, r)
		case what == "object" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			d.serveObject(w, r, false)
		case what == "public" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			d.serveObject(w, r, true)
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	})
}

// fresh reports whether a link's expiry time has not passed.
func (d *Disk) fresh(exp string) bool {
	at, err := strconv.ParseInt(exp, 10, 64)
	return err == nil && d.now().Unix() <= at
}

func (d *Disk) receivePart(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, n, sz, exp := q.Get("uploadId"), q.Get("partNumber"), q.Get("size"), q.Get("exp")
	if !hmac.Equal([]byte(q.Get("sig")), []byte(d.sign("PUT", id, n, sz, exp))) || !d.fresh(exp) {
		http.Error(w, "the link is not valid or has expired", http.StatusForbidden)
		return
	}
	size, _ := strconv.ParseInt(sz, 10, 64)
	number, _ := strconv.Atoi(n)
	if r.ContentLength != size {
		http.Error(w, "the body is not the size the link was made for", http.StatusForbidden)
		return
	}
	dir, err := d.uploadDir(id)
	if err != nil {
		http.Error(w, "no such upload", http.StatusNotFound)
		return
	}
	if _, err := os.Stat(filepath.Join(dir, "meta")); err != nil {
		http.Error(w, "no such upload", http.StatusNotFound)
		return
	}
	d.mu.Lock()
	failing := d.failParts > 0
	if failing {
		d.failParts--
	}
	d.mu.Unlock()
	if failing {
		_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, size))
		http.Error(w, "a failure the test asked for", http.StatusInternalServerError)
		return
	}

	tmp, err := os.CreateTemp(dir, ".part-*")
	if err != nil {
		// The upload was finished or aborted while this part was on its way.
		http.Error(w, "no such upload", http.StatusNotFound)
		return
	}
	defer os.Remove(tmp.Name())
	sum := md5.New()
	got, err := io.Copy(io.MultiWriter(tmp, sum), http.MaxBytesReader(w, r.Body, size))
	closeErr := tmp.Close()
	if err != nil || closeErr != nil || got != size {
		http.Error(w, "the body ended early", http.StatusBadRequest)
		return
	}
	tag := `"` + hex.EncodeToString(sum.Sum(nil)) + `"`

	d.mu.Lock()
	defer d.mu.Unlock()
	name := filepath.Join(dir, strconv.Itoa(number))
	if err := os.WriteFile(name+".etag", []byte(tag), 0o600); err != nil {
		http.Error(w, "no such upload", http.StatusNotFound)
		return
	}
	if err := os.Rename(tmp.Name(), name); err != nil {
		http.Error(w, "no such upload", http.StatusNotFound)
		return
	}
	w.Header().Set("ETag", tag)
	w.WriteHeader(http.StatusOK)
}

func (d *Disk) serveObject(w http.ResponseWriter, r *http.Request, public bool) {
	q := r.URL.Query()
	key := q.Get("k")
	bucket := Public
	if !public {
		name, exp := q.Get("b"), q.Get("exp")
		if !hmac.Equal([]byte(q.Get("sig")), []byte(d.sign("GET", name, key, q.Get("dl"), q.Get("ct"), exp))) || !d.fresh(exp) {
			http.Error(w, "the link is not valid or has expired", http.StatusForbidden)
			return
		}
		if name == "private" {
			bucket = Private
		}
	}
	dataPath, typePath, err := d.objectPath(bucket, key)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	f, err := os.Open(dataPath)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	typ, _ := os.ReadFile(typePath)
	contentType := string(typ)
	if !public && q.Get("ct") != "" {
		contentType = q.Get("ct")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	// These files came from visitors and are served from the site's own
	// address, so a browser must never treat one as a page of the site.
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	if public {
		h.Set("Cache-Control", "public, max-age=3600")
	} else {
		h.Set("Cache-Control", "private, no-store")
	}
	if dl := q.Get("dl"); dl != "" && !public {
		h.Set("Content-Disposition", disposition(dl))
	}
	http.ServeContent(w, r, "", info.ModTime(), f)
}
