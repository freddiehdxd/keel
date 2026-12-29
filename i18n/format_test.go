package i18n

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/ui"
)

func inSpanish(t *testing.T) context.Context { return ui.WithLang(t.Context(), "es") }

func TestDates(t *testing.T) {
	en, es := t.Context(), inSpanish(t)
	at := time.Date(2026, 12, 29, 15, 4, 59, 0, time.UTC)
	for _, c := range []struct{ got, want string }{
		{Date(en, at), "29 December 2026"},
		{Date(es, at), "29 de diciembre de 2026"},
		{ShortDate(en, at), "29 Dec 2026"},
		{ShortDate(es, at), "29 dic 2026"},
		{DateTime(en, at), "29 December 2026, 15:04 UTC"},
		{DateTime(es, at), "29 de diciembre de 2026, 15:04 UTC"},
		{Date(en, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)), "1 March 2026"},
		{Date(es, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)), "1 de marzo de 2026"},
		{DateTime(en, time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)), "2 January 2026, 03:04 UTC"},
		// A time in another zone is written in that zone, without a name:
		// the site knows whose clock it is showing.
		{DateTime(en, at.In(time.FixedZone("", -5*3600))), "29 December 2026, 10:04"},
		{Date(en, at.In(time.FixedZone("", 10*3600))), "30 December 2026"},
		{Month(en, time.March), "March"},
		{Month(es, time.March), "marzo"},
		{Weekday(en, time.Monday), "Monday"},
		{Weekday(es, time.Monday), "lunes"},
		{Weekday(es, time.Sunday), "domingo"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	// Every month and day has a name in both languages.
	for _, ctx := range []context.Context{en, es} {
		for m := time.January; m <= time.December; m++ {
			if name := Month(ctx, m); name == "" || strings.Contains(name, "i18n.") {
				t.Errorf("%s: month %d is %q", ui.Lang(ctx), m, name)
			}
			if name := ShortDate(ctx, time.Date(2026, m, 1, 0, 0, 0, 0, time.UTC)); strings.Contains(name, "i18n.") {
				t.Errorf("%s: short month %d is %q", ui.Lang(ctx), m, name)
			}
		}
		for d := time.Sunday; d <= time.Saturday; d++ {
			if name := Weekday(ctx, d); name == "" || strings.Contains(name, "i18n.") {
				t.Errorf("%s: day %d is %q", ui.Lang(ctx), d, name)
			}
		}
	}
	// Values outside the calendar do not panic or print a message key.
	if got := Month(en, 13) + Month(en, 0) + Weekday(en, 7) + Weekday(en, -1); got != "" {
		t.Errorf("months and days that do not exist: %q", got)
	}
}

func TestNumbers(t *testing.T) {
	en, es := t.Context(), inSpanish(t)
	for _, c := range []struct{ got, want string }{
		{Number(en, 0), "0"},
		{Number(en, 7), "7"},
		{Number(en, 999), "999"},
		{Number(en, 1000), "1,000"},
		{Number(en, 1234567), "1,234,567"},
		{Number(en, -1234), "-1,234"},
		{Number(en, -999), "-999"},
		{Number(en, math.MaxInt64), "9,223,372,036,854,775,807"},
		{Number(en, math.MinInt64), "-9,223,372,036,854,775,808"},
		{Number(es, 1234567), "1,234,567"},
		{Decimal(en, 1234.5, 2), "1,234.50"},
		{Decimal(es, 1234.5, 2), "1,234.50"},
		{Decimal(en, 1234.5678, 0), "1,235"},
		{Decimal(en, 0.5, 1), "0.5"},
		{Decimal(en, -1234.5, 1), "-1,234.5"},
		{Decimal(en, -0.004, 2), "0.00"},
		{Decimal(en, 3, -1), "3"},
		{Decimal(en, 3, 99), "3." + strings.Repeat("0", maxPlaces)},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e300} {
		if got := Decimal(en, f, 2); got == "" {
			t.Errorf("Decimal(%v) is empty", f)
		}
	}
}

func TestMoney(t *testing.T) {
	en, es := t.Context(), inSpanish(t)
	for _, c := range []struct{ got, want string }{
		{Money(en, 1250, "USD"), "$12.50"},
		{Money(es, 1250, "USD"), "US$12.50"},
		{Money(en, 123456789, "EUR"), "€1,234,567.89"},
		{Money(es, 999, "EUR"), "€9.99"},
		{Money(en, 5, "GBP"), "£0.05"},
		{Money(en, 0, "USD"), "$0.00"},
		{Money(en, -1250, "USD"), "-$12.50"},
		{Money(es, -5, "USD"), "-US$0.05"},
		{Money(en, 5, "usd"), "$0.05"},
		// A currency without a sign that everyone reads the same way is
		// written with its code.
		{Money(en, 1500000, "MXN"), "15,000.00 MXN"},
		{Money(es, 1500000, "MXN"), "15,000.00 MXN"},
		{Money(en, -1050, "CHF"), "-10.50 CHF"},
		// Currencies without cents, and with three decimals.
		{Money(en, 500, "JPY"), "500 JPY"},
		{Money(en, 1500000, "CLP"), "1,500,000 CLP"},
		{Money(es, 1500, "PYG"), "1,500 PYG"},
		{Money(en, 1500, "KRW"), "1,500 KRW"},
		{Money(en, 1234, "KWD"), "1.234 KWD"},
		{Money(en, 5, "BHD"), "0.005 BHD"},
		// Not a currency code: the amount alone, never the odd value.
		{Money(en, 1250, "US"), "12.50"},
		{Money(en, 1250, ""), "12.50"},
		{Money(en, 1250, "<b>"), "12.50"},
		{Money(en, 1250, "DOLLARS"), "12.50"},
		{Money(en, math.MaxInt64, "USD"), "$92,233,720,368,547,758.07"},
		{Money(en, math.MinInt64, "USD"), "-$92,233,720,368,547,758.08"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

func TestDuration(t *testing.T) {
	en, es := t.Context(), inSpanish(t)
	for _, c := range []struct {
		d      time.Duration
		en, es string
	}{
		{-time.Hour, "1 second", "1 segundo"},
		{0, "1 second", "1 segundo"},
		{500 * time.Millisecond, "1 second", "1 segundo"},
		{time.Second, "1 second", "1 segundo"},
		{30 * time.Second, "30 seconds", "30 segundos"},
		{59200 * time.Millisecond, "60 seconds", "60 segundos"},
		{time.Minute, "1 minute", "1 minuto"},
		{61 * time.Second, "2 minutes", "2 minutos"},
		{5 * time.Minute, "5 minutes", "5 minutos"},
		{time.Hour, "60 minutes", "60 minutos"},
		{90 * time.Minute, "90 minutes", "90 minutos"},
		{91 * time.Minute, "2 hours", "2 horas"},
		{2 * time.Hour, "2 hours", "2 horas"},
		{2*time.Hour + time.Second, "3 hours", "3 horas"},
		{48 * time.Hour, "48 hours", "48 horas"},
		{49 * time.Hour, "3 days", "3 días"},
		{24 * 30 * time.Hour, "30 days", "30 días"},
	} {
		if got := Duration(en, c.d); got != c.en {
			t.Errorf("Duration(en, %s) = %q, want %q", c.d, got, c.en)
		}
		if got := Duration(es, c.d); got != c.es {
			t.Errorf("Duration(es, %s) = %q, want %q", c.d, got, c.es)
		}
	}
}

// A language without a catalog of its own is written the English way, like
// every other message.
func TestFormatsFallBackToEnglish(t *testing.T) {
	fr := ui.WithLang(t.Context(), "fr")
	at := time.Date(2026, 12, 29, 15, 4, 0, 0, time.UTC)
	if got := Date(fr, at) + " | " + Money(fr, 1250, "USD") + " | " + Duration(fr, time.Minute); got != "29 December 2026 | $12.50 | 1 minute" {
		t.Errorf("got %q", got)
	}
}

func TestSpanishCatalogIsComplete(t *testing.T) {
	for _, problem := range CheckCatalog("es", "i18n.") {
		t.Error(problem)
	}
	if n := len(keysWith(ui.MessageKeys("es"), []string{"i18n."})); n < 50 {
		t.Errorf("only %d Spanish messages; the check did not look at the catalog", n)
	}
}

func TestCheckCatalogFindsWhatIsWrong(t *testing.T) {
	ui.Register("en", map[string]string{
		"i18ntest.same":    "Hello %s, you have %d items",
		"i18ntest.missing": "Only in English",
		"i18ntest.verbs":   "Hello %s, you have %d items",
		"i18ntest.fewer":   "From %s to %s",
		"i18ntest.names":   "{done} of {total}",
		"i18ntest.percent": "100%% of %s",
		"i18ntest.reorder": "{name} uploaded {done}",
		"other.missing":    "Another package",
	})
	ui.Register("xx", map[string]string{
		"i18ntest.same":    "Hola %s, tienes %d cosas",
		"i18ntest.verbs":   "Tienes %d cosas, %s",
		"i18ntest.fewer":   "Desde %s",
		"i18ntest.names":   "{done} de {all}",
		"i18ntest.percent": "100%% de %s",
		"i18ntest.reorder": "{done} subido: {name}",
		"i18ntest.extra":   "Only in the other language",
	})
	has := func(list []string, key string) bool {
		for _, k := range list {
			if k == key {
				return true
			}
		}
		return false
	}
	if missing := MissingKeys("xx"); !has(missing, "i18ntest.missing") || !has(missing, "other.missing") || has(missing, "i18ntest.same") {
		t.Errorf("MissingKeys: %v", missing)
	}
	if extra := ExtraKeys("xx"); len(extra) != 1 || extra[0] != "i18ntest.extra" {
		t.Errorf("ExtraKeys: %v", extra)
	}
	problems := CheckCatalog("xx", "i18ntest.")
	all := strings.Join(problems, "\n")
	for _, key := range []string{"i18ntest.missing", "i18ntest.verbs", "i18ntest.fewer", "i18ntest.names", "i18ntest.extra"} {
		if !strings.Contains(all, key) {
			t.Errorf("no problem reported for %s:\n%s", key, all)
		}
	}
	for _, key := range []string{"i18ntest.same", "i18ntest.percent", "i18ntest.reorder", "other.missing"} {
		if strings.Contains(all, key) {
			t.Errorf("a problem reported for %s, which is fine or not asked about:\n%s", key, all)
		}
	}
	if len(problems) != 5 {
		t.Errorf("%d problems, want 5:\n%s", len(problems), all)
	}
	// With no prefix every key is checked.
	if all := strings.Join(CheckCatalog("xx"), "\n"); !strings.Contains(all, "other.missing") {
		t.Error("without a prefix, another package's key was not checked")
	}
	// A language with no catalog at all is missing everything.
	if n := len(CheckCatalog("yy", "i18ntest.")); n != 7 {
		t.Errorf("a language with no catalog: %d problems, want 7", n)
	}
}
