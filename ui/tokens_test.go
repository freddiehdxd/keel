package ui

import (
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Tokens that are not a single colour.
var (
	// plainTokens hold a font, a length, a time or an easing curve.
	plainTokens = map[string]bool{
		"font-sans": true, "font-mono": true, "radius-control": true, "radius-card": true,
		"duration-fast": true, "duration-base": true, "ease-out": true,
	}
	// compositeTokens are built from several colours, each written with
	// light-dark().
	compositeTokens = map[string]bool{"shadow-card": true, "shadow-control": true, "shadow-pop": true, "overlay": true}
	// unmappedTokens are used by Keel's own CSS and not exposed as Tailwind
	// utilities.
	unmappedTokens = map[string]bool{"duration-fast": true, "duration-base": true}
)

// tokenCSS returns the token file.
func tokenCSS(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("css/keel.css")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// tokens returns every --keel-* declaration in the token file, by name
// without the prefix.
func tokens(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\s*--keel-([a-z-]+):\s*([^;]+);`).FindAllStringSubmatch(tokenCSS(t), -1) {
		if _, twice := out[m[1]]; twice {
			t.Errorf("--keel-%s is declared twice", m[1])
		}
		out[m[1]] = strings.TrimSpace(m[2])
	}
	if len(out) < 30 {
		t.Fatalf("only %d tokens found; the scan is broken", len(out))
	}
	return out
}

var colourPair = regexp.MustCompile(`^light-dark\((#[0-9a-f]{6}), (#[0-9a-f]{6})\)$`)

// Every colour token carries its light and its dark value on one line, so a
// site overrides it once and any element can be forced light or dark.
func TestEveryColourTokenHasLightAndDark(t *testing.T) {
	css := tokenCSS(t)
	start := strings.Index(css, "@theme inline {")
	if start < 0 {
		t.Fatal("no @theme block")
	}
	theme := css[start : start+strings.Index(css[start:], "\n}")]
	for name, value := range tokens(t) {
		switch {
		case plainTokens[name]:
			if strings.Contains(value, "light-dark(") {
				t.Errorf("--keel-%s is listed as plain but has a light and dark value", name)
			}
		case compositeTokens[name]:
			if !strings.Contains(value, "light-dark(") {
				t.Errorf("--keel-%s has no dark form: %s", name, value)
			}
		default:
			if !colourPair.MatchString(value) {
				t.Errorf("--keel-%s = %q, want light-dark(#rrggbb, #rrggbb)", name, value)
			}
		}
		want := 1
		if unmappedTokens[name] {
			want = 0
		}
		if got := strings.Count(theme, "var(--keel-"+name+")"); got != want {
			t.Errorf("--keel-%s is mapped onto Tailwind %d times, want %d", name, got, want)
		}
	}
	for _, want := range []string{
		"color-scheme: light dark",
		`[data-theme="light"]`, `[data-theme="dark"]`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("the token file lacks %q", want)
		}
	}
	if strings.Contains(css, "[data-look") || strings.Contains(css, "@font-face {") || strings.Contains(css, "prefers-color-scheme") {
		t.Error("the token file carries a second look, a web font or a second dark block")
	}
}

// luminance returns the WCAG relative luminance of #rrggbb.
func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	var c [3]float64
	for i := range c {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatalf("bad colour %q", hex)
		}
		x := float64(v) / 255
		if x <= 0.04045 {
			c[i] = x / 12.92
		} else {
			c[i] = math.Pow((x+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2]
}

// contrast returns the WCAG contrast ratio of two colours.
func contrast(t *testing.T, a, b string) float64 {
	la, lb := luminance(t, a), luminance(t, b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// Text must reach 4.5:1 on every surface it is used on, and focus rings and
// the borders of form controls 3:1, in light and in dark.
func TestTokenContrast(t *testing.T) {
	all := tokens(t)
	pair := func(name string) [2]string {
		m := colourPair.FindStringSubmatch(all[name])
		if m == nil {
			t.Fatalf("--keel-%s is not a colour pair: %q", name, all[name])
		}
		return [2]string{m[1], m[2]}
	}
	check := func(fg, bg string, min float64) {
		t.Helper()
		f, b := pair(fg), pair(bg)
		for i, form := range []string{"light", "dark"} {
			if got := contrast(t, f[i], b[i]); got < min {
				t.Errorf("%s on %s in %s is %.2f:1, want at least %.1f:1", fg, bg, form, got, min)
			}
		}
	}
	surfaces := []string{"surface", "surface-raised", "surface-sunken"}
	for _, text := range []string{"ink", "ink-muted", "ink-faint", "link", "danger", "success", "warning"} {
		for _, s := range surfaces {
			check(text, s, 4.5)
		}
	}
	for _, tint := range []string{"danger-surface", "success-surface", "notice-surface", "warning-surface"} {
		check("ink", tint, 4.5)
	}
	// Badges set coloured text on the matching tint.
	check("success", "success-surface", 4.5)
	check("warning", "warning-surface", 4.5)
	check("danger", "danger-surface", 4.5)
	check("link", "notice-surface", 4.5)
	check("accent-ink", "accent", 4.5)
	check("accent-ink", "accent-hover", 4.5)
	check("danger-ink", "danger", 4.5)
	check("danger-ink", "danger-hover", 4.5)
	for _, s := range []string{"surface", "surface-raised"} {
		check("focus", s, 3)
		check("control-line", s, 3)
	}
}

func TestPageNavigationDoesNotCrossFade(t *testing.T) {
	if regexp.MustCompile(`navigation\s*:\s*auto\b`).MatchString(tokenCSS(t)) {
		t.Fatal("the shared stylesheet must leave page transitions opt-in")
	}
}

// Every animation and transition Keel adds is switched off for visitors who
// ask for reduced motion.
func TestReducedMotionBlockExists(t *testing.T) {
	css := tokenCSS(t)
	i := strings.Index(css, "@media (prefers-reduced-motion: reduce)")
	if i < 0 {
		t.Fatal("no reduced-motion block")
	}
	block := css[i:]
	for _, want := range []string{"animation", "transition", "@view-transition"} {
		if !strings.Contains(block, want) {
			t.Errorf("the reduced-motion block does not deal with %q", want)
		}
	}
}
