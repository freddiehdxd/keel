package storage

import (
	"bytes"
	"encoding/binary"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// HeadSize is how many of a file's first bytes are looked at to work out
// its type.
const HeadSize = 4096

// Ready-made lists of types for Kind.Types. A type is always worked out
// from the file's own bytes, never from its name or from what the browser
// says. SVG and HTML are in no list because they can carry scripts.
var (
	// Images are the picture types browsers show and Keel can resize.
	Images = []string{"image/jpeg", "image/png", "image/gif", "image/webp"}
	// Video are the video types browsers commonly play.
	Video = []string{"video/mp4", "video/webm", "video/quicktime"}
	// PDF is the PDF type.
	PDF = []string{"application/pdf"}
)

// extensions maps every type Detect can return to the file extension its
// object key gets.
var extensions = map[string]string{
	"image/jpeg":       ".jpg",
	"image/png":        ".png",
	"image/gif":        ".gif",
	"image/webp":       ".webp",
	"image/heic":       ".heic",
	"image/avif":       ".avif",
	"application/pdf":  ".pdf",
	"video/mp4":        ".mp4",
	"video/quicktime":  ".mov",
	"video/webm":       ".webm",
	"video/x-matroska": ".mkv",
	"video/3gpp":       ".3gp",
	"video/x-msvideo":  ".avi",
	"audio/mp4":        ".m4a",
	"audio/mpeg":       ".mp3",
	"audio/wav":        ".wav",
	"application/ogg":  ".ogg",
	"application/zip":  ".zip",
}

// Extension returns the file extension for a type Detect can return, with
// its dot, or "" for any other type.
func Extension(contentType string) string { return extensions[contentType] }

// otherExtensions are extensions, besides the main one, that commonly name
// a type.
var otherExtensions = map[string][]string{
	"image/jpeg":      {".jpeg"},
	"video/mp4":       {".m4v"},
	"video/quicktime": {".qt"},
}

// Extensions returns every file extension that names a type Detect can
// return, the main one first.
func Extensions(contentType string) []string {
	main := extensions[contentType]
	if main == "" {
		return nil
	}
	return append([]string{main}, otherExtensions[contentType]...)
}

// fitName makes a file's name end in an extension that matches its real
// type, by adding the right one when it does not. The name is what a
// download is saved as, so a program that passed for a video must not keep
// a name ending in ".exe": it becomes "setup.exe.mp4", which opens in a
// video player and does nothing.
func fitName(name, contentType string) string {
	if slices.Contains(Extensions(contentType), strings.ToLower(path.Ext(name))) {
		return name
	}
	suffix := Extension(contentType)
	if keep := 200 - utf8.RuneCountInString(suffix); utf8.RuneCountInString(name) > keep {
		name = strings.TrimSpace(string([]rune(name)[:keep]))
	}
	return name + suffix
}

// Detect works out a file's type from its first bytes (HeadSize of them is
// plenty). It returns "" when it does not recognise the file. Only formats
// with a fixed signature can be recognised, so plain text formats such as
// CSV, HTML and SVG are always "".
//
// The standard library's http.DetectContentType is not used because it does
// not know QuickTime, and because it guesses text types, which Keel must
// never accept on a guess.
func Detect(head []byte) string { return detect(head, -1) }

// detect is Detect for a file whose length is known (size > 0). The length
// lets it turn down a "video" whose first box claims to be larger than the
// whole file.
func detect(head []byte, size int64) string {
	// first is the length the file's first box states for itself.
	var first int64 = -1
	if len(head) >= 8 {
		first = int64(binary.BigEndian.Uint32(head))
	}
	fits := func(least, most int64) bool {
		return first >= least && first <= most && (size <= 0 || first <= size)
	}
	has := func(offset int, sig string) bool {
		return len(head) >= offset+len(sig) && string(head[offset:offset+len(sig)]) == sig
	}
	switch {
	case has(0, "\xff\xd8\xff"):
		return "image/jpeg"
	case has(0, "\x89PNG\r\n\x1a\n"):
		return "image/png"
	case has(0, "GIF87a"), has(0, "GIF89a"):
		return "image/gif"
	case has(0, "%PDF-"):
		return "application/pdf"
	case has(0, "RIFF") && has(8, "WEBP"):
		return "image/webp"
	case has(0, "RIFF") && has(8, "WAVE"):
		return "audio/wav"
	case has(0, "RIFF") && has(8, "AVI "):
		return "video/x-msvideo"
	case has(0, "ID3"):
		return "audio/mpeg"
	case has(0, "OggS"):
		return "application/ogg"
	case has(0, "PK\x03\x04"):
		return "application/zip"
	case has(0, "\x1a\x45\xdf\xa3"):
		// Matroska and WebM share a container; the document type inside
		// the header says which.
		switch {
		case bytes.Contains(head, []byte("webm")):
			return "video/webm"
		case bytes.Contains(head, []byte("matroska")):
			return "video/x-matroska"
		}
		return ""
	case has(4, "ftyp") && len(head) >= 12:
		// The MP4 family: the brand after "ftyp" says which member. The box
		// is a short list of brands; anything else at this spot is another
		// kind of file that happens to hold these four letters, which a
		// Windows program can.
		if !fits(16, 4096) {
			return ""
		}
		switch brand := string(head[8:12]); {
		case brand == "qt  ":
			return "video/quicktime"
		case brand == "heic", brand == "heix", brand == "hevc", brand == "hevx", brand == "mif1", brand == "msf1":
			return "image/heic"
		case brand == "avif", brand == "avis":
			return "image/avif"
		case brand == "M4A ", brand == "M4B ":
			return "audio/mp4"
		case brand[:3] == "3gp", brand[:3] == "3g2":
			return "video/3gpp"
		default:
			return "video/mp4"
		}
	case has(4, "wide") && fits(8, 8),
		(has(4, "free") || has(4, "skip") || has(4, "pnot")) && fits(8, 1<<20),
		has(4, "moov") && fits(8, 256<<20),
		has(4, "mdat") && (fits(8, 1<<62) || (first == 1 && len(head) >= 16)):
		// QuickTime files from before the "ftyp" box existed start
		// straight with one of these boxes. Each must state a length such a
		// box can have: text that merely spells one of the names (a comment
		// in a script or a page) states a length of hundreds of megabytes.
		// A media box of length 1 carries its real length in the next eight
		// bytes.
		return "video/quicktime"
	}
	return ""
}
