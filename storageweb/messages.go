package storageweb

import (
	"context"
	"fmt"
	"strings"

	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/ui"
)

// Every string a visitor reads in the dropzone and in the answers of the
// upload endpoints.
func init() {
	ui.Register(ui.DefaultLang, map[string]string{
		"upload.drop_one":   "Drop a file here, or",
		"upload.drop_many":  "Drop files here, or",
		"upload.choose_one": "Choose a file",
		"upload.choose":     "Choose files",
		"upload.hint_one":   "%s, up to %s.",      // types, size
		"upload.hint_many":  "%s, up to %s each.", // types, size
		"upload.noscript":   "Uploading needs JavaScript, which is switched off in this browser.",
		"upload.files":      "Files",
		"upload.pause":      "Pause",
		"upload.resume":     "Resume",
		"upload.retry":      "Retry",
		"upload.remove":     "Remove",
		"upload.or":         "or",

		// What a file's row says. {done} and {total} are sizes; {name} is
		// the file's name.
		"upload.state.queued":    "Waiting",
		"upload.state.starting":  "Starting",
		"upload.state.uploading": "{done} of {total}",
		"upload.state.paused":    "Paused at {done} of {total}",
		"upload.state.checking":  "Checking the file",
		"upload.state.done":      "Uploaded",
		"upload.state.offline":   "Connection lost. It will carry on when you are back online.",
		"upload.state.failed":    "The upload did not finish. Try again.",

		// What the live region announces.
		"upload.say.started": "Uploading {name}",
		"upload.say.done":    "{name} uploaded",
		"upload.say.failed":  "{name} could not be uploaded",
		"upload.say.removed": "{name} removed",

		// Refusals. %s is the list of accepted types or the size limit.
		"upload.refused.kind":        "This kind of upload is not accepted here.",
		"upload.refused.empty":       "The file is empty.",
		"upload.refused.too_large":   "The file is too large. The limit is %s.",
		"upload.refused.type":        "That kind of file cannot be used here. Choose %s.",
		"upload.refused.too_many":    "Only %d file(s) can be added here.",
		"upload.refused.not_allowed": "You cannot upload this right now.",
		"upload.refused.gone":        "This account can no longer upload.",
		"upload.refused.numbers":     "The upload went wrong. Try again.",
		"upload.refused.size":        "What arrived was not the whole file. Try again.",
		"upload.refused.lost":        "The upload was lost before it finished. Try again.",
		"upload.refused.pixels":      "The picture is too large in pixels. Choose a smaller one.",
		"upload.refused.picture":     "The picture could not be read. It may be damaged.",
		"upload.refused.site":        "The file could not be accepted.",

		// Errors of the endpoints.
		"upload.error.login":       "Log in to upload.",
		"upload.error.bad_request": "The request could not be understood.",
		"upload.error.not_found":   "There is no such upload.",
		"upload.error.rate":        "Too many uploads started. Try again later.",
		"upload.error.server":      "Something went wrong on our side. Try again.",
	})
}

// typeNames are what visitors call the types Keel recognises.
var typeNames = map[string]string{
	"image/jpeg":       "JPEG",
	"image/png":        "PNG",
	"image/gif":        "GIF",
	"image/webp":       "WebP",
	"image/heic":       "HEIC",
	"image/avif":       "AVIF",
	"application/pdf":  "PDF",
	"video/mp4":        "MP4",
	"video/quicktime":  "MOV",
	"video/webm":       "WebM",
	"video/x-matroska": "MKV",
	"video/3gpp":       "3GP",
	"video/x-msvideo":  "AVI",
	"audio/mp4":        "M4A",
	"audio/mpeg":       "MP3",
	"audio/wav":        "WAV",
	"application/ogg":  "Ogg",
	"application/zip":  "ZIP",
}

// extraExtensions are file extensions, besides the main one, that commonly
// name a type. They only feed the file picker's filter and the browser's
// first, friendly check; the server never looks at a file's name.
var extraExtensions = map[string][]string{
	"image/jpeg":      {".jpeg"},
	"video/mp4":       {".m4v"},
	"video/quicktime": {".qt"},
}

// typeList writes a kind's types the way a sentence lists them: "JPEG, PNG
// or WebP".
func typeList(ctx context.Context, types []string) string {
	names := make([]string, 0, len(types))
	for _, t := range types {
		if n, ok := typeNames[t]; ok {
			names = append(names, n)
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " " + ui.T(ctx, "upload.or") + " " + names[len(names)-1]
}

// extensionsOf lists every file extension that names one of the types.
func extensionsOf(types []string) []string {
	var out []string
	for _, t := range types {
		if e := storage.Extension(t); e != "" {
			out = append(out, e)
		}
		out = append(out, extraExtensions[t]...)
	}
	return out
}

// sizeText writes a size the way people read one: "5 MB", "1.5 GB".
func sizeText(n int64) string {
	units := []string{"bytes", "KB", "MB", "GB", "TB"}
	v, u := float64(n), 0
	for v >= 1024 && u < len(units)-1 {
		v /= 1024
		u++
	}
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d %s", int64(v), units[u])
	}
	return fmt.Sprintf("%.1f %s", v, units[u])
}

// refusalText is the sentence shown for a refusal code, for this kind.
func refusalText(ctx context.Context, code string, k storage.Kind) string {
	key := "upload.refused." + code
	if !ui.HasMessage(ui.DefaultLang, key) {
		key = "upload.refused.site"
	}
	switch code {
	case storage.RefusedTooLarge:
		return ui.T(ctx, key, sizeText(k.MaxSize))
	case storage.RefusedType:
		return ui.T(ctx, key, typeList(ctx, k.Types))
	}
	return ui.T(ctx, key)
}
