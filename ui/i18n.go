package ui

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Every string a visitor reads in a Keel screen goes through T, so that a
// site can later be offered in more than one language without touching the
// components. Phase 2 ships English only; the translation machinery
// (language-prefixed URLs, more catalogs) arrives with the i18n package.

// DefaultLang is the language used when the request has none.
const DefaultLang = "en"

var (
	catalogMu sync.RWMutex
	catalogs  = map[string]map[string]string{DefaultLang: {}}
)

// Register adds messages to a language's catalog. Packages that render text
// call it from an init function with their own keys, prefixed by the package
// name ("auth.login.title"). Registering a key twice with different text
// panics, because that is a naming clash between packages.
func Register(lang string, messages map[string]string) {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	if catalogs[lang] == nil {
		catalogs[lang] = map[string]string{}
	}
	for key, text := range messages {
		if old, ok := catalogs[lang][key]; ok && old != text {
			panic("ui.Register: message key " + key + " is registered twice with different text")
		}
		catalogs[lang][key] = text
	}
}

// langKey is the context key for the request's language.
type langKey struct{}

// WithLang returns a context that makes T use lang.
func WithLang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, langKey{}, lang)
}

// Lang returns the language T uses for ctx.
func Lang(ctx context.Context) string {
	if lang, ok := ctx.Value(langKey{}).(string); ok && lang != "" {
		return lang
	}
	return DefaultLang
}

// T returns the message for key in the request's language, falling back to
// English and then to the key itself, so a missing translation is visible
// instead of blank. With args, the message is a fmt format string.
func T(ctx context.Context, key string, args ...any) string {
	catalogMu.RLock()
	text, ok := catalogs[Lang(ctx)][key]
	if !ok {
		text, ok = catalogs[DefaultLang][key]
	}
	catalogMu.RUnlock()
	if !ok {
		return key
	}
	if len(args) > 0 {
		return fmt.Sprintf(text, args...)
	}
	return text
}

// HasMessage reports whether lang's catalog has key. Tests use it to check
// that every key a template uses exists.
func HasMessage(lang, key string) bool {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	_, ok := catalogs[lang][key]
	return ok
}

// MessageKeys returns every key registered for lang, sorted.
func MessageKeys(lang string) []string {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	keys := make([]string, 0, len(catalogs[lang]))
	for k := range catalogs[lang] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func init() {
	Register(DefaultLang, map[string]string{
		"ui.turnstile.noscript": "This form is protected against automated sign-ups and needs JavaScript. Please turn JavaScript on and reload the page.",
		"ui.required":           "required",
	})
}
