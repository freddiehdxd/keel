package config

import (
	"fmt"
	"io"
	"log/slog"
)

// redacted is what a Secret prints as.
const redacted = "[redacted]"

// Secret is a setting that must never appear in logs or error messages, such
// as a database URL with a password or an API key. Every way of printing it
// (fmt verbs, slog, JSON and text encoding) yields "[redacted]". The real
// value is only available through Reveal. An empty Secret prints as empty, so
// a missing value is still visible when debugging.
type Secret string

// Reveal returns the real value. Call it only at the point of use, for
// example when opening a connection.
func (s Secret) Reveal() string { return string(s) }

// mask returns what the secret prints as.
func (s Secret) mask() string {
	if s == "" {
		return ""
	}
	return redacted
}

// String implements fmt.Stringer and never returns the real value.
func (s Secret) String() string { return s.mask() }

// GoString implements fmt.GoStringer and never returns the real value.
func (s Secret) GoString() string { return s.mask() }

// Format implements fmt.Formatter so that no verb, including %x and %q, can
// print the real value.
func (s Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, s.mask()) }

// LogValue implements slog.LogValuer and never returns the real value.
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.mask()) }

// MarshalText implements encoding.TextMarshaler, which encoding/json also
// uses, and never returns the real value.
func (s Secret) MarshalText() ([]byte, error) { return []byte(s.mask()), nil }
