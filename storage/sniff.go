package storage

import "bytes"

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

// Detect works out a file's type from its first bytes (HeadSize of them is
// plenty). It returns "" when it does not recognise the file. Only formats
// with a fixed signature can be recognised, so plain text formats such as
// CSV, HTML and SVG are always "".
//
// The standard library's http.DetectContentType is not used because it does
// not know QuickTime, and because it guesses text types, which Keel must
// never accept on a guess.
func Detect(head []byte) string {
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
		// The MP4 family: the brand after "ftyp" says which member.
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
	case has(4, "moov"), has(4, "mdat"), has(4, "wide"), has(4, "free"), has(4, "skip"), has(4, "pnot"):
		// QuickTime files from before the "ftyp" box existed start
		// straight with one of these.
		return "video/quicktime"
	}
	return ""
}
