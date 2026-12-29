package i18n

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/freddiehdxd/keel/ui"
)

// MissingKeys lists the message keys that English has and lang lacks: the
// messages a visitor reading lang would see in English. Only the packages
// linked into the program are known, so call it from a test that imports
// the packages it is about.
func MissingKeys(lang string) []string {
	return without(ui.MessageKeys(ui.DefaultLang), ui.MessageKeys(lang))
}

// ExtraKeys lists the message keys that lang has and English lacks: usually
// a key that was renamed or removed in English and left behind.
func ExtraKeys(lang string) []string {
	return without(ui.MessageKeys(lang), ui.MessageKeys(ui.DefaultLang))
}

// without returns the keys of a that are not in b. Both are sorted.
func without(a, b []string) []string {
	have := make(map[string]bool, len(b))
	for _, k := range b {
		have[k] = true
	}
	var out []string
	for _, k := range a {
		if !have[k] {
			out = append(out, k)
		}
	}
	return out
}

// keysWith returns the keys that start with one of the prefixes, or all of
// them when there are no prefixes.
func keysWith(keys, prefixes []string) []string {
	if len(prefixes) == 0 {
		return keys
	}
	var out []string
	for _, k := range keys {
		for _, p := range prefixes {
			if strings.HasPrefix(k, p) {
				out = append(out, k)
				break
			}
		}
	}
	return out
}

// verbPattern finds the fmt verbs in a message, such as %s and %d. "%%" is
// a percent sign and not a verb.
var verbPattern = regexp.MustCompile(`%(?:%|[+\-# 0]*(?:\[[0-9]+\])?[0-9*]*(?:\.[0-9*]+)?[a-zA-Z])`)

// namePattern finds the {name} placeholders in a message.
var namePattern = regexp.MustCompile(`\{[a-z_]+\}`)

// verbs returns a message's fmt verbs in order.
func verbs(text string) []string {
	var out []string
	for _, v := range verbPattern.FindAllString(text, -1) {
		if v != "%%" {
			out = append(out, v)
		}
	}
	return out
}

// names returns a message's {name} placeholders, sorted, each once.
func names(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range namePattern.FindAllString(text, -1) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// CheckCatalog compares lang's messages with the English ones and returns
// one line for each problem, or nothing when the translation is complete:
//
//   - a key English has and lang lacks, or the other way round;
//   - a message whose fmt verbs (%s, %d) differ from the English ones in
//     number, kind or order, which would print the wrong value or garbage;
//   - a message whose {name} placeholders differ. Their order may change.
//
// prefixes limit the check to keys that start with one of them, such as
// "auth." for one package's messages; with none, every key is checked. Each
// package with a catalog has a test that calls this, so a message added in
// one language and forgotten in the other fails that test by name.
func CheckCatalog(lang string, prefixes ...string) []string {
	var problems []string
	base := ui.DefaultLang
	for _, k := range keysWith(MissingKeys(lang), prefixes) {
		problems = append(problems, k+": there is no "+lang+" message for this key")
	}
	for _, k := range keysWith(ExtraKeys(lang), prefixes) {
		problems = append(problems, k+": there is a "+lang+" message but no "+base+" one")
	}
	english, other := ui.WithLang(context.Background(), base), ui.WithLang(context.Background(), lang)
	for _, k := range keysWith(ui.MessageKeys(base), prefixes) {
		if !ui.HasMessage(lang, k) {
			continue
		}
		// T without arguments returns the message as it was registered.
		want, got := ui.T(english, k), ui.T(other, k)
		if a, b := verbs(want), verbs(got); !slices.Equal(a, b) {
			problems = append(problems, fmt.Sprintf("%s: the %s message has the values %v, the %s one has %v", k, base, a, lang, b))
		}
		if a, b := names(want), names(got); !slices.Equal(a, b) {
			problems = append(problems, fmt.Sprintf("%s: the %s message has the placeholders %v, the %s one has %v", k, base, a, lang, b))
		}
	}
	return problems
}
