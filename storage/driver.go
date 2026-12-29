package storage

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"time"
)

// Bucket says which of the site's two buckets an object is in.
type Bucket int

const (
	// Private is the bucket nobody can read without a signed link. Every
	// upload lands here.
	Private Bucket = iota
	// Public is the optional bucket served from the site's own domain. Files
	// are copied into it only after they have been checked.
	Public
)

// Part is one part of an upload, as the storage service reports it.
type Part struct {
	// Number is the part's position, from 1.
	Number int
	// Size is the part's length in bytes.
	Size int64
	// ETag identifies the part's contents. It is handed back unchanged when
	// the upload is finished.
	ETag string
}

// Object is what the storage service says about a stored object.
type Object struct {
	// Size is the object's length in bytes.
	Size int64
	// ContentType is the type stored with the object.
	ContentType string
}

// GetOptions change how a signed download link answers.
type GetOptions struct {
	// Download, when set, makes browsers save the file under this name
	// instead of showing it.
	Download string
	// ContentType, when set, replaces the stored type in the answer.
	ContentType string
}

// Policy lists the origins a page's Content Security Policy must allow for
// uploads and stored files to work. Hand them to web.SecurityOptions.
type Policy struct {
	// Connect are the origins the upload script sends parts to.
	Connect []string
	// Image are the origins stored pictures are shown from.
	Image []string
	// Media are the origins stored video and audio are played from.
	Media []string
}

var (
	// ErrNotFound means there is no such object or file. The service also
	// returns it for a file that belongs to someone else, so a caller
	// cannot learn that the file exists.
	ErrNotFound = errors.New("storage: not found")
	// ErrNoUpload means the storage service has no such unfinished upload:
	// it was finished, aborted, or never started.
	ErrNoUpload = errors.New("storage: no such upload")
)

// Driver is a place files are kept: Cloudflare R2 through its S3 API, or a
// folder on disk for working offline. The steps are the same for both.
//
// An upload is always made in parts. The object does not exist until
// CompleteUpload, and a link from SignPart stops working at that moment or
// when the upload is aborted.
type Driver interface {
	// CreateUpload starts an upload of key and returns its id. contentType
	// is stored with the finished object.
	CreateUpload(ctx context.Context, b Bucket, key, contentType string) (uploadID string, err error)
	// SignPart returns a link a browser can PUT part number of the upload
	// to, valid for ttl. The body must be exactly size bytes.
	SignPart(b Bucket, key, uploadID string, number int, size int64, ttl time.Duration) (string, error)
	// ListParts returns the parts received so far, in order. It returns
	// ErrNoUpload when the upload does not exist.
	ListParts(ctx context.Context, b Bucket, key, uploadID string) ([]Part, error)
	// CompleteUpload joins exactly these parts into the object. It fails if
	// a part has changed since it was listed.
	CompleteUpload(ctx context.Context, b Bucket, key, uploadID string, parts []Part) error
	// AbortUpload discards an unfinished upload and its parts. An upload
	// that no longer exists is not an error.
	AbortUpload(ctx context.Context, b Bucket, key, uploadID string) error
	// Head describes an object, or returns ErrNotFound.
	Head(ctx context.Context, b Bucket, key string) (Object, error)
	// Read returns length bytes of an object from offset; a negative length
	// reads to the end. The caller closes the reader.
	Read(ctx context.Context, b Bucket, key string, offset, length int64) (io.ReadCloser, error)
	// Put stores data as an object, replacing any there. It is for small
	// objects the server makes itself, such as resized pictures.
	Put(ctx context.Context, b Bucket, key, contentType string, data []byte) error
	// Copy copies an object, keeping its type.
	Copy(ctx context.Context, from Bucket, fromKey string, to Bucket, toKey string) error
	// Delete removes an object. An object that does not exist is not an
	// error.
	Delete(ctx context.Context, b Bucket, key string) error
	// SignGet returns a link that reads the object for ttl.
	SignGet(b Bucket, key string, o GetOptions, ttl time.Duration) (string, error)
	// PublicURL returns the permanent address of an object in the public
	// bucket, or "" when there is no public bucket.
	PublicURL(key string) string
	// HasPublic reports whether a public bucket is configured.
	HasPublic() bool
	// Policy lists the origins pages must allow.
	Policy() Policy
}

// disposition builds a Content-Disposition value that makes a browser save
// a file under name. It carries a plain ASCII name for old software and the
// full name in the encoded form current browsers read.
func disposition(name string) string {
	var ascii strings.Builder
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' || r == '/' || r == '%' {
			ascii.WriteByte('_')
		} else {
			ascii.WriteRune(r)
		}
	}
	if ascii.Len() == 0 {
		ascii.WriteString("download")
	}
	// PathEscape leaves a few characters RFC 5987 does not allow; "+" is the
	// only one a file name is likely to hold that matters to some parsers.
	encoded := strings.ReplaceAll(url.PathEscape(name), "+", "%2B")
	encoded = strings.NewReplacer("'", "%27", "(", "%28", ")", "%29", "*", "%2A").Replace(encoded)
	return `attachment; filename="` + ascii.String() + `"; filename*=UTF-8''` + encoded
}
