package i18n

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/freddiehdxd/keel/ui"
)

// Limits on the Accept-Language header. Browsers send a handful of
// languages; anything longer is not a browser's.
const (
	acceptMaxBytes = 1024
	acceptMaxLangs = 20
)

// Suggest returns the language to offer the visitor: the one of the site's
// languages their browser asks for first, when the page is not already in
// it. It returns "" when there is nothing to offer, and also once the
// visitor has chosen a language with the switcher, because they have
// answered the question.
//
// Nothing is redirected. Show the suggestion as a line on the page, as Hint
// does, and let the visitor decide.
func (b *Bundle) Suggest(r *http.Request) string {
	return b.suggest(r.Context(), r.Header.Get("Accept-Language"), b.chosen(r))
}

// suggest is Suggest for values Localize has already read.
func (b *Bundle) suggest(ctx context.Context, accept, chosen string) string {
	if chosen != "" {
		return ""
	}
	best := b.match(accept)
	if best == "" || best == ui.Lang(ctx) {
		return ""
	}
	return best
}

// match returns the first of the browser's languages that the site offers,
// or "". A language matches by its whole tag, or failing that by its first
// part: a browser asking for "es-AR" is offered "es", and one asking for
// "pt" is offered "pt-BR".
func (b *Bundle) match(accept string) string {
	if len(accept) > acceptMaxBytes {
		accept = accept[:acceptMaxBytes]
	}
	type want struct {
		tag string
		q   float64
	}
	var wants []want
	for i, part := range strings.Split(accept, ",") {
		if i >= acceptMaxLangs {
			break
		}
		tag, params, _ := strings.Cut(part, ";")
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" || tag == "*" {
			continue
		}
		q := 1.0
		if params = strings.TrimSpace(params); params != "" {
			value, ok := strings.CutPrefix(params, "q=")
			if !ok {
				continue
			}
			var err error
			if q, err = strconv.ParseFloat(strings.TrimSpace(value), 64); err != nil || q < 0 || q > 1 {
				continue
			}
		}
		if q > 0 {
			wants = append(wants, want{tag, q})
		}
	}
	sort.SliceStable(wants, func(i, j int) bool { return wants[i].q > wants[j].q })
	for _, w := range wants {
		if lang, ok := b.byPrefix[w.tag]; ok {
			return lang
		}
		first, _, _ := strings.Cut(w.tag, "-")
		if lang, ok := b.byPrefix[first]; ok {
			return lang
		}
		for _, lang := range b.langs {
			if own, _, _ := strings.Cut(b.prefix[lang], "-"); own == first {
				return lang
			}
		}
	}
	return ""
}
