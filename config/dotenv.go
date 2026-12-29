package config

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// ParseDotEnv reads KEY=VALUE lines in the usual .env form and returns them
// as a map. It is used by the dev runner; servers never read .env files.
//
// Rules:
//   - Blank lines and lines starting with # are ignored. A leading "export "
//     is allowed.
//   - An unquoted value runs to the end of the line. A # starts a comment
//     only when it follows whitespace, so "pa#ss" is kept whole.
//   - A double-quoted value may contain spaces and #, and understands the
//     escapes \n, \r, \t, \\ and \".
//   - A single-quoted value is taken exactly as written.
//   - Values are not expanded: $VAR stays as text.
//   - A byte-order mark at the start of the file is ignored.
//
// Errors name the line number and never include the value.
func ParseDotEnv(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		text := sc.Text()
		if lineNo == 1 {
			// Some Windows editors start a file with a byte-order mark.
			text = strings.TrimPrefix(text, "\uFEFF")
		}
		line := strings.TrimSpace(strings.TrimSuffix(text, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "export "); ok {
			line = strings.TrimSpace(rest)
		}
		key, rawValue, found := strings.Cut(line, "=")
		if !found {
			return nil, fmt.Errorf("line %d: expected KEY=VALUE", lineNo)
		}
		key = strings.TrimSpace(key)
		if !validEnvKey(key) {
			return nil, fmt.Errorf("line %d: invalid setting name", lineNo)
		}
		// "KEY= # note" is an empty value with a comment. "KEY=#abc" is the
		// value "#abc": a # counts as a comment only after whitespace.
		if trimmed := strings.TrimLeft(rawValue, " \t"); len(trimmed) < len(rawValue) && strings.HasPrefix(trimmed, "#") {
			rawValue = ""
		}
		value, err := parseDotEnvValue(strings.TrimSpace(rawValue))
		if err != nil {
			return nil, fmt.Errorf("line %d: %s: %w", lineNo, key, err)
		}
		out[key] = value
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// validEnvKey reports whether s is a legal environment variable name.
func validEnvKey(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		switch {
		case c == '_', c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// parseDotEnvValue parses the text after "KEY=".
func parseDotEnvValue(v string) (string, error) {
	if v == "" {
		return "", nil
	}
	switch v[0] {
	case '\'':
		end := strings.IndexByte(v[1:], '\'')
		if end < 0 {
			return "", fmt.Errorf("missing closing single quote")
		}
		if err := onlyCommentAfter(v[end+2:]); err != nil {
			return "", err
		}
		return v[1 : end+1], nil
	case '"':
		var b strings.Builder
		for i := 1; i < len(v); i++ {
			c := v[i]
			switch {
			case c == '\\' && i+1 < len(v):
				i++
				switch v[i] {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				case '\\', '"':
					b.WriteByte(v[i])
				default:
					b.WriteByte('\\')
					b.WriteByte(v[i])
				}
			case c == '"':
				if err := onlyCommentAfter(v[i+1:]); err != nil {
					return "", err
				}
				return b.String(), nil
			default:
				b.WriteByte(c)
			}
		}
		return "", fmt.Errorf("missing closing double quote")
	}
	// Unquoted: a comment starts at whitespace followed by #.
	for i := 1; i < len(v); i++ {
		if v[i] == '#' && (v[i-1] == ' ' || v[i-1] == '\t') {
			v = v[:i]
			break
		}
	}
	return strings.TrimSpace(v), nil
}

// onlyCommentAfter checks that nothing but whitespace or a comment follows a
// closing quote.
func onlyCommentAfter(rest string) error {
	rest = strings.TrimSpace(rest)
	if rest == "" || strings.HasPrefix(rest, "#") {
		return nil
	}
	return fmt.Errorf("unexpected text after closing quote")
}
