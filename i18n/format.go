package i18n

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/ui"
)

// The functions below write dates, numbers, money and waits the way the
// request's language writes them. Nothing about a language is written in
// this file: the month names, the separators and the order of the parts are
// messages (see messages.go), so a new language needs a catalog and no code.

// fill replaces {name} placeholders in a message. pairs are names and
// values in turn.
func fill(text string, pairs ...string) string {
	args := make([]string, 0, len(pairs))
	for i := 0; i+1 < len(pairs); i += 2 {
		args = append(args, "{"+pairs[i]+"}", pairs[i+1])
	}
	return strings.NewReplacer(args...).Replace(text)
}

// Month returns a month's name: "March", "marzo". It returns "" for a value
// that is not a month.
func Month(ctx context.Context, m time.Month) string {
	if m < time.January || m > time.December {
		return ""
	}
	return ui.T(ctx, "i18n.month."+strconv.Itoa(int(m)))
}

// shortMonth returns a month's short name: "Mar", "mar".
func shortMonth(ctx context.Context, m time.Month) string {
	return ui.T(ctx, "i18n.month.short."+strconv.Itoa(int(m)))
}

// Weekday returns a day's name: "Monday", "lunes". It returns "" for a
// value that is not a day of the week.
func Weekday(ctx context.Context, d time.Weekday) string {
	if d < time.Sunday || d > time.Saturday {
		return ""
	}
	return ui.T(ctx, "i18n.day."+strconv.Itoa(int(d)))
}

// Date writes a day in full: "29 December 2026", "29 de diciembre de 2026".
// The day is the one in t's own time zone; convert t first to show another.
func Date(ctx context.Context, t time.Time) string {
	return fill(ui.T(ctx, "i18n.date"),
		"day", strconv.Itoa(t.Day()), "month", Month(ctx, t.Month()), "year", strconv.Itoa(t.Year()))
}

// ShortDate writes a day briefly, for tables and lists: "29 Dec 2026",
// "29 dic 2026".
func ShortDate(ctx context.Context, t time.Time) string {
	return fill(ui.T(ctx, "i18n.date.short"),
		"day", strconv.Itoa(t.Day()), "month", shortMonth(ctx, t.Month()), "year", strconv.Itoa(t.Year()))
}

// DateTime writes a day and a time to the minute, on the 24-hour clock:
// "29 December 2026, 15:04". The time is the one in t's own time zone. A
// time in UTC says so ("15:04 UTC"), because nobody reading it lives there;
// convert t to the visitor's or the site's zone to leave the name out.
func DateTime(ctx context.Context, t time.Time) string {
	clock := fill(ui.T(ctx, "i18n.time"), "hour", two(t.Hour()), "minute", two(t.Minute()))
	out := fill(ui.T(ctx, "i18n.datetime"), "date", Date(ctx, t), "time", clock)
	if t.Location() == time.UTC {
		out += " UTC"
	}
	return out
}

// two writes a number in two digits.
func two(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// group writes a run of digits with the language's separator between
// thousands.
func group(ctx context.Context, digits string) string {
	if len(digits) <= 3 {
		return digits
	}
	sep := ui.T(ctx, "i18n.number.group")
	var b strings.Builder
	lead := len(digits) % 3
	if lead == 0 {
		lead = 3
	}
	b.WriteString(digits[:lead])
	for i := lead; i < len(digits); i += 3 {
		b.WriteString(sep)
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}

// magnitude returns n without its sign. It is right for the smallest int64
// too, which has no positive counterpart.
func magnitude(n int64) uint64 {
	if n < 0 {
		return uint64(-(n + 1)) + 1
	}
	return uint64(n)
}

// Number writes a whole number with thousands separated: "1,234,567".
func Number(ctx context.Context, n int64) string {
	out := group(ctx, strconv.FormatUint(magnitude(n), 10))
	if n < 0 {
		return "-" + out
	}
	return out
}

// maxPlaces is the most decimal places Decimal writes.
const maxPlaces = 12

// Decimal writes a number with a fixed count of decimal places, rounded:
// Decimal(ctx, 1234.5, 2) is "1,234.50". places is kept between 0 and 12.
func Decimal(ctx context.Context, f float64, places int) string {
	places = max(0, min(places, maxPlaces))
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	text := strconv.FormatFloat(math.Abs(f), 'f', places, 64)
	whole, frac, _ := strings.Cut(text, ".")
	out := group(ctx, whole)
	if frac != "" {
		out += ui.T(ctx, "i18n.number.decimal") + frac
	}
	// A value that rounds to nothing has no sign: "0.00", not "-0.00".
	if f < 0 && strings.Trim(text, "0.") != "" {
		return "-" + out
	}
	return out
}

// Currencies whose smallest unit is not a hundredth. They follow the list
// payment providers use: for these, an amount in the smallest unit is the
// amount itself, or has three decimals.
var (
	zeroDecimal = map[string]bool{
		"BIF": true, "CLP": true, "DJF": true, "GNF": true, "JPY": true, "KMF": true, "KRW": true, "MGA": true,
		"PYG": true, "RWF": true, "UGX": true, "VND": true, "VUV": true, "XAF": true, "XOF": true, "XPF": true,
	}
	threeDecimal = map[string]bool{"BHD": true, "JOD": true, "KWD": true, "OMR": true, "TND": true}
)

// MinorUnits returns how many decimal places a currency's amounts have: 2
// for most, 0 for currencies without cents such as JPY and CLP, 3 for a few
// such as KWD. The code is three letters in either case.
func MinorUnits(currency string) int {
	code := strings.ToUpper(currency)
	switch {
	case zeroDecimal[code]:
		return 0
	case threeDecimal[code]:
		return 3
	}
	return 2
}

// isCurrency reports whether code looks like a currency code: three capital
// letters.
func isCurrency(code string) bool {
	if len(code) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if code[i] < 'A' || code[i] > 'Z' {
			return false
		}
	}
	return true
}

// Money writes an amount of money. amount is in the currency's smallest
// unit, the way payment providers count: 1250 is twelve dollars fifty for
// "USD" and 1250 yen for "JPY" (see MinorUnits). currency is the
// three-letter code.
//
// A currency whose sign means the same to every reader of the language gets
// its sign: "$12.50" in English, "US$12.50" in Spanish, where a bare $
// usually means the local peso. Any other is written with its code, which
// cannot be misread: "15,000.00 MXN". A currency that is not three letters
// is left out and the amount is written alone.
func Money(ctx context.Context, amount int64, currency string) string {
	code := strings.ToUpper(currency)
	places := MinorUnits(code)
	digits := strconv.FormatUint(magnitude(amount), 10)
	if len(digits) <= places {
		digits = strings.Repeat("0", places-len(digits)+1) + digits
	}
	number := group(ctx, digits[:len(digits)-places])
	if places > 0 {
		number += ui.T(ctx, "i18n.number.decimal") + digits[len(digits)-places:]
	}
	sign := ""
	if amount < 0 {
		sign = "-"
	}
	if !isCurrency(code) {
		return sign + number
	}
	if key := "i18n.currency." + code; ui.HasMessage(ui.Lang(ctx), key) || ui.HasMessage(ui.DefaultLang, key) {
		return fill(ui.T(ctx, "i18n.money.sign"), "minus", sign, "sign", ui.T(ctx, key), "amount", number)
	}
	return fill(ui.T(ctx, "i18n.money.code"), "minus", sign, "amount", number, "code", code)
}

// Duration writes how long a wait is, in one unit, rounded up so that it
// never promises less than the wait: "30 seconds", "5 minutes", "2 hours",
// "3 days". It is the wording for "try again in ...". Anything up to a
// second is "1 second".
func Duration(ctx context.Context, d time.Duration) string {
	up := func(unit time.Duration) int64 { return int64((d + unit - 1) / unit) }
	switch {
	case d < time.Minute:
		return count(ctx, "second", max(1, up(time.Second)))
	case d <= 90*time.Minute:
		return count(ctx, "minute", up(time.Minute))
	case d <= 48*time.Hour:
		return count(ctx, "hour", up(time.Hour))
	}
	return count(ctx, "day", up(24*time.Hour))
}

// count writes a number of units: "1 minute" or "5 minutes".
func count(ctx context.Context, unit string, n int64) string {
	if n == 1 {
		return ui.T(ctx, "i18n.duration."+unit+".one")
	}
	return ui.T(ctx, "i18n.duration."+unit+".other", n)
}
