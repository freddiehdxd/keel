package payments

import (
	"strconv"
	"strings"
)

// zeroDecimal lists the currencies that have no minor unit: an amount of 900
// is 900 yen, not 9.00.
var zeroDecimal = map[string]bool{
	"bif": true, "clp": true, "djf": true, "gnf": true, "jpy": true, "kmf": true,
	"krw": true, "mga": true, "pyg": true, "rwf": true, "ugx": true, "vnd": true,
	"vuv": true, "xaf": true, "xof": true, "xpf": true,
}

// threeDecimal lists the currencies whose minor unit is a thousandth.
var threeDecimal = map[string]bool{"bhd": true, "jod": true, "kwd": true, "omr": true, "tnd": true}

// symbols are the currencies written with a sign in front. Every other
// currency is written as the number followed by its code.
var symbols = map[string]string{"usd": "$", "eur": "€", "gbp": "£", "jpy": "¥"}

// Decimals returns how many digits follow the decimal point in amounts of a
// currency: 2 for most, 0 for currencies such as the yen, 3 for a few.
func Decimals(currency string) int {
	c := strings.ToLower(currency)
	switch {
	case zeroDecimal[c]:
		return 0
	case threeDecimal[c]:
		return 3
	}
	return 2
}

// FormatMoney writes an amount of whole minor units for people to read:
// FormatMoney(900, "usd") is "$9.00" and FormatMoney(900, "jpy") is "¥900".
// Dollars, euros, pounds and yen get their sign; other currencies are
// written as the number followed by the code, such as "15.00 CHF".
func FormatMoney(amount int64, currency string) string {
	c := strings.ToLower(currency)
	negative := amount < 0
	// The magnitude as an unsigned number, so the smallest int64 works too.
	n := uint64(amount)
	if negative {
		n = -n
	}
	digits := strconv.FormatUint(n, 10)
	decimals := Decimals(c)
	for len(digits) <= decimals {
		digits = "0" + digits
	}
	whole, fraction := digits[:len(digits)-decimals], digits[len(digits)-decimals:]

	var b strings.Builder
	if negative {
		b.WriteByte('-')
	}
	symbol, signed := symbols[c]
	if signed {
		b.WriteString(symbol)
	}
	for i, d := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	if decimals > 0 {
		b.WriteByte('.')
		b.WriteString(fraction)
	}
	if !signed {
		b.WriteByte(' ')
		b.WriteString(strings.ToUpper(c))
	}
	return b.String()
}
