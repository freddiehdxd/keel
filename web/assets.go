package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

// StaticPrefix is the URL prefix assets are served under. Mount
// Assets.Handler at this prefix.
const StaticPrefix = "/static/"

// hashLen is how many hex characters of the content hash go in a URL.
const hashLen = 12

// hashedName matches "dir/name.<hash>.ext" and "dir/name.<hash>".
var hashedName = regexp.MustCompile(`^(.*)\.([0-9a-f]{12})(\.[^./]+)?$`)

// contentTypes maps file extensions to content types. It is a fixed table
// because mime.TypeByExtension reads the Windows registry, which on some
// machines says JavaScript is text/plain.
var contentTypes = map[string]string{
	".css":         "text/css; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".json":        "application/json",
	".map":         "application/json",
	".webmanifest": "application/manifest+json",
	".html":        "text/html; charset=utf-8",
	".txt":         "text/plain; charset=utf-8",
	".xml":         "application/xml",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".gif":         "image/gif",
	".webp":        "image/webp",
	".avif":        "image/avif",
	".ico":         "image/x-icon",
	".woff2":       "font/woff2",
	".woff":        "font/woff",
	".mp4":         "video/mp4",
	".webm":        "video/webm",
}

// Assets serves static files under URLs that contain a hash of the file's
// contents, so browsers and Nginx can cache them for a year and still get a
// new file the moment it changes.
type Assets struct {
	layers []fs.FS
	live   bool
	hashes map[string]string // name -> hash; fixed at startup unless live
}

// NewAssets builds an Assets from one or more file systems, usually Keel's
// embedded assets followed by the site's. A file in a later layer replaces a
// file with the same name in an earlier one. Every file is hashed once, here.
// Files and directories whose names start with a dot are not served.
func NewAssets(layers ...fs.FS) (*Assets, error) {
	a := &Assets{layers: layers, hashes: map[string]string{}}
	for _, layer := range layers {
		err := fs.WalkDir(layer, ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if hidden(name) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			data, err := fs.ReadFile(layer, name)
			if err != nil {
				return err
			}
			a.hashes[name] = hashOf(data)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return a, nil
}

// NewLiveAssets is NewAssets for development: files are read and hashed
// again on every call, so an edited stylesheet shows without restarting the
// server. Do not use it in production.
func NewLiveAssets(layers ...fs.FS) (*Assets, error) {
	return &Assets{layers: layers, live: true}, nil
}

// hidden reports whether any element of name starts with a dot.
func hidden(name string) bool {
	if name == "." {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// hashOf returns the URL hash for file contents.
func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:hashLen]
}

// read returns a file's contents from the last layer that has it.
func (a *Assets) read(name string) ([]byte, error) {
	if !fs.ValidPath(name) || name == "." || hidden(name) {
		return nil, fs.ErrNotExist
	}
	for i := len(a.layers) - 1; i >= 0; i-- {
		data, err := fs.ReadFile(a.layers[i], name)
		if err == nil {
			return data, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			// A directory, or an unreadable file: treat as absent.
			continue
		}
	}
	return nil, fs.ErrNotExist
}

// lookup returns the current hash of name and, when live, its contents.
func (a *Assets) lookup(name string) (hash string, data []byte, ok bool) {
	if a.live {
		data, err := a.read(name)
		if err != nil {
			return "", nil, false
		}
		return hashOf(data), data, true
	}
	hash, ok = a.hashes[name]
	return hash, nil, ok
}

// Has reports whether an asset with this name exists. A site uses it at
// startup to refuse to run without a file it cannot work without, such as its
// stylesheet.
func (a *Assets) Has(name string) bool {
	_, _, ok := a.lookup(strings.TrimPrefix(name, "/"))
	return ok
}

// Path returns the URL for an asset, with its content hash inserted before
// the extension: Path("css/site.css") is "/static/css/site.3f2a9c1b77aa.css".
// Templates always go through Path instead of writing asset URLs by hand. A
// name that does not exist yields the plain URL, which responds 404.
func (a *Assets) Path(name string) string {
	name = strings.TrimPrefix(name, "/")
	hash, _, ok := a.lookup(name)
	if !ok {
		return StaticPrefix + name
	}
	ext := path.Ext(name)
	return StaticPrefix + strings.TrimSuffix(name, ext) + "." + hash + ext
}

// Handler serves the assets. Mount it at StaticPrefix. A URL carrying the
// file's current hash is served with a one-year immutable cache header; a URL
// carrying any other hash is 404, so a wrong file can never be cached under a
// permanent URL. A URL without a hash is served with "no-cache" and an ETag,
// which is what relative references inside CSS files get.
func (a *Assets) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		rest, ok := strings.CutPrefix(r.URL.Path, StaticPrefix)
		if !ok || rest == "" || strings.Contains(rest, `\`) || !fs.ValidPath(rest) {
			http.NotFound(w, r)
			return
		}

		name, immutable := rest, false
		hash, data, found := a.lookup(rest)
		if !found {
			m := hashedName.FindStringSubmatch(rest)
			if m == nil {
				http.NotFound(w, r)
				return
			}
			name = m[1] + m[3]
			hash, data, found = a.lookup(name)
			if !found || hash != m[2] {
				http.NotFound(w, r)
				return
			}
			immutable = true
		}
		if data == nil {
			var err error
			if data, err = a.read(name); err != nil {
				http.NotFound(w, r)
				return
			}
		}

		ctype := contentTypes[strings.ToLower(path.Ext(name))]
		if ctype == "" {
			ctype = mime.TypeByExtension(path.Ext(name))
		}
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		h := w.Header()
		h.Set("Content-Type", ctype)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("ETag", `"`+hash+`"`)
		if immutable {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	})
}
