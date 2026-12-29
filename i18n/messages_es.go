package i18n

import "github.com/freddiehdxd/keel/ui"

// The Spanish words of this package, in neutral Latin American Spanish.
// Numbers are written the way most of Latin America and the CLDR "es-419"
// data write them: a comma between thousands and a point before decimals.
func init() {
	ui.Register("es", map[string]string{
		"i18n.switcher.label": "Idioma",
		"i18n.hint.text":      "Esta página también está disponible en español.",
		"i18n.hint.action":    "Leerla en español",

		"i18n.month.1":  "enero",
		"i18n.month.2":  "febrero",
		"i18n.month.3":  "marzo",
		"i18n.month.4":  "abril",
		"i18n.month.5":  "mayo",
		"i18n.month.6":  "junio",
		"i18n.month.7":  "julio",
		"i18n.month.8":  "agosto",
		"i18n.month.9":  "septiembre",
		"i18n.month.10": "octubre",
		"i18n.month.11": "noviembre",
		"i18n.month.12": "diciembre",

		"i18n.month.short.1":  "ene",
		"i18n.month.short.2":  "feb",
		"i18n.month.short.3":  "mar",
		"i18n.month.short.4":  "abr",
		"i18n.month.short.5":  "may",
		"i18n.month.short.6":  "jun",
		"i18n.month.short.7":  "jul",
		"i18n.month.short.8":  "ago",
		"i18n.month.short.9":  "sep",
		"i18n.month.short.10": "oct",
		"i18n.month.short.11": "nov",
		"i18n.month.short.12": "dic",

		"i18n.day.0": "domingo",
		"i18n.day.1": "lunes",
		"i18n.day.2": "martes",
		"i18n.day.3": "miércoles",
		"i18n.day.4": "jueves",
		"i18n.day.5": "viernes",
		"i18n.day.6": "sábado",

		"i18n.date":       "{day} de {month} de {year}",
		"i18n.date.short": "{day} {month} {year}",
		"i18n.time":       "{hour}:{minute}",
		"i18n.datetime":   "{date}, {time}",

		"i18n.number.group":   ",",
		"i18n.number.decimal": ".",

		"i18n.money.sign": "{minus}{sign}{amount}",
		"i18n.money.code": "{minus}{amount} {code}",
		// A bare $ means the local peso in much of Latin America.
		"i18n.currency.USD": "US$",
		"i18n.currency.EUR": "€",
		"i18n.currency.GBP": "£",

		"i18n.duration.second.one":   "1 segundo",
		"i18n.duration.second.other": "%d segundos",
		"i18n.duration.minute.one":   "1 minuto",
		"i18n.duration.minute.other": "%d minutos",
		"i18n.duration.hour.one":     "1 hora",
		"i18n.duration.hour.other":   "%d horas",
		"i18n.duration.day.one":      "1 día",
		"i18n.duration.day.other":    "%d días",
	})
}
