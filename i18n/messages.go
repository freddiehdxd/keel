package i18n

import "github.com/freddiehdxd/keel/ui"

// The English words of this package: the switcher, the language hint, and
// everything the formatting functions need to know about how English writes
// dates, numbers, money and waits. A new language registers the same keys.
//
// In "i18n.date" and its relatives the parts in braces are filled in by the
// code and may be put in any order. "i18n.currency.XXX" exists only for
// currencies whose sign every reader of the language understands the same
// way; the others are written with their code.
func init() {
	ui.Register(ui.DefaultLang, map[string]string{
		"i18n.switcher.label": "Language",
		"i18n.hint.text":      "This page is also available in English.",
		"i18n.hint.action":    "Read it in English",

		"i18n.month.1":  "January",
		"i18n.month.2":  "February",
		"i18n.month.3":  "March",
		"i18n.month.4":  "April",
		"i18n.month.5":  "May",
		"i18n.month.6":  "June",
		"i18n.month.7":  "July",
		"i18n.month.8":  "August",
		"i18n.month.9":  "September",
		"i18n.month.10": "October",
		"i18n.month.11": "November",
		"i18n.month.12": "December",

		"i18n.month.short.1":  "Jan",
		"i18n.month.short.2":  "Feb",
		"i18n.month.short.3":  "Mar",
		"i18n.month.short.4":  "Apr",
		"i18n.month.short.5":  "May",
		"i18n.month.short.6":  "Jun",
		"i18n.month.short.7":  "Jul",
		"i18n.month.short.8":  "Aug",
		"i18n.month.short.9":  "Sep",
		"i18n.month.short.10": "Oct",
		"i18n.month.short.11": "Nov",
		"i18n.month.short.12": "Dec",

		// Day 0 is Sunday, as in Go's time.Weekday.
		"i18n.day.0": "Sunday",
		"i18n.day.1": "Monday",
		"i18n.day.2": "Tuesday",
		"i18n.day.3": "Wednesday",
		"i18n.day.4": "Thursday",
		"i18n.day.5": "Friday",
		"i18n.day.6": "Saturday",

		"i18n.date":       "{day} {month} {year}",
		"i18n.date.short": "{day} {month} {year}",
		"i18n.time":       "{hour}:{minute}",
		"i18n.datetime":   "{date}, {time}",

		"i18n.number.group":   ",",
		"i18n.number.decimal": ".",

		"i18n.money.sign":   "{minus}{sign}{amount}",
		"i18n.money.code":   "{minus}{amount} {code}",
		"i18n.currency.USD": "$",
		"i18n.currency.EUR": "€",
		"i18n.currency.GBP": "£",

		"i18n.duration.second.one":   "1 second",
		"i18n.duration.second.other": "%d seconds",
		"i18n.duration.minute.one":   "1 minute",
		"i18n.duration.minute.other": "%d minutes",
		"i18n.duration.hour.one":     "1 hour",
		"i18n.duration.hour.other":   "%d hours",
		"i18n.duration.day.one":      "1 day",
		"i18n.duration.day.other":    "%d days",
	})
}
