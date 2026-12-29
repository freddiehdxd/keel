package storageweb

import (
	"context"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// DropzoneProps describes a dropzone.
type DropzoneProps struct {
	// Files is the storage service; the dropzone reads the kind's size
	// limit and types from it. Required.
	Files *storage.Service
	// Kind names the registered kind this dropzone uploads. Required.
	Kind string
	// Assets finds the dropzone's script. It must include
	// storageweb.Assets. Required.
	Assets *web.Assets
	// Endpoint is where the upload endpoints are mounted. Default
	// DefaultPath.
	Endpoint string
	// Multiple lets several files be added.
	Multiple bool
	// MaxFiles is how many files the list may hold. Default 1, or 10 with
	// Multiple.
	MaxFiles int
	// Label is the text of the button. The default depends on Multiple.
	Label string
	// Hint is the line under the button. The default names the kind's
	// types and size limit.
	Hint string
	// ID is the element's id. Default "upload-" and the kind's name. Set
	// it when a page has two dropzones of the same kind.
	ID string
}

// view is DropzoneProps with its defaults filled in.
type view struct {
	DropzoneProps
	kind     storage.Kind
	known    bool
	drop     string
	accept   string
	maxFiles int
}

func (p DropzoneProps) view(ctx context.Context) view {
	v := view{DropzoneProps: p}
	if p.Files != nil {
		v.kind, v.known = p.Files.Kind(p.Kind)
	}
	if v.Endpoint == "" {
		v.Endpoint = DefaultPath
	}
	if v.ID == "" {
		v.ID = "upload-" + p.Kind
	}
	v.maxFiles = p.MaxFiles
	if v.maxFiles <= 0 {
		v.maxFiles = 1
		if p.Multiple {
			v.maxFiles = 10
		}
	}
	one := !p.Multiple
	if v.Label == "" {
		v.Label = ui.T(ctx, map[bool]string{true: "upload.choose_one", false: "upload.choose"}[one])
	}
	v.drop = ui.T(ctx, map[bool]string{true: "upload.drop_one", false: "upload.drop_many"}[one])
	if v.Hint == "" && v.known {
		v.Hint = ui.T(ctx, map[bool]string{true: "upload.hint_one", false: "upload.hint_many"}[one], typeList(ctx, v.kind.Types), sizeText(v.kind.MaxSize))
	}
	// The picker's filter lists both extensions and types; browsers differ
	// in which they honour.
	v.accept = strings.Join(append(extensionsOf(v.kind.Types), v.kind.Types...), ",")
	return v
}

// attrs are the attributes of the <keel-upload> element. Everything the
// script shows is rendered here, by the server, so it can be translated and
// the script holds no text of its own.
func (v view) attrs(ctx context.Context) templ.Attributes {
	a := templ.Attributes{
		"id":                 v.ID,
		"class":              "block",
		"kind":               v.Kind,
		"endpoint":           v.Endpoint,
		"max-size":           strconv.FormatInt(v.kind.MaxSize, 10),
		"max-files":          strconv.Itoa(v.maxFiles),
		"data-types":         strings.Join(v.kind.Types, " "),
		"data-extensions":    strings.Join(extensionsOf(v.kind.Types), " "),
		"data-msg-too_large": ui.T(ctx, "upload.refused.too_large", sizeText(v.kind.MaxSize)),
		"data-msg-type":      ui.T(ctx, "upload.refused.type", typeList(ctx, v.kind.Types)),
		"data-msg-too_many":  ui.T(ctx, "upload.refused.too_many", v.maxFiles),
		"data-msg-empty":     ui.T(ctx, "upload.refused.empty"),
	}
	for _, key := range []string{"queued", "starting", "uploading", "paused", "checking", "done", "offline", "failed"} {
		a["data-msg-"+key] = ui.T(ctx, "upload.state."+key)
	}
	for _, key := range []string{"started", "done", "failed", "removed"} {
		a["data-say-"+key] = ui.T(ctx, "upload.say."+key)
	}
	return a
}

// scriptAttrs are the attributes of the script tag: the nonce the page's
// Content Security Policy asks for, when there is one.
func scriptAttrs(ctx context.Context) templ.Attributes {
	if nonce := web.Nonce(ctx); nonce != "" {
		return templ.Attributes{"nonce": nonce}
	}
	return nil
}

// scriptOnce makes the script tag appear once however many dropzones a page
// has.
var scriptOnce = templ.NewOnceHandle()

// rowButton is the look of the small buttons in a file's row.
const rowButton = "inline-flex size-9 shrink-0 cursor-pointer items-center justify-center rounded-control text-ink-muted " +
	"hover:bg-surface-sunken hover:text-ink focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus"
