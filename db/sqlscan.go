package db

import "strings"

// statementStarts returns the first two keywords, lower-cased, of every
// top-level statement in sql. It understands just enough SQL to skip the
// places where a semicolon or a keyword is not what it seems: line and block
// comments (block comments nest), single-quoted strings (with ” and, for
// E” strings, backslash escapes), double-quoted identifiers, and
// dollar-quoted bodies such as function definitions.
func statementStarts(sql string) [][2]string {
	var out [][2]string
	var words []string // keywords of the current statement, at most two
	var word strings.Builder
	atWordStart := true

	flushWord := func() {
		if word.Len() > 0 {
			if len(words) < 2 {
				words = append(words, strings.ToLower(word.String()))
			}
			word.Reset()
		}
	}
	endStatement := func() {
		flushWord()
		if len(words) > 0 {
			var pair [2]string
			copy(pair[:], words)
			out = append(out, pair)
		}
		words = nil
	}

	n := len(sql)
	for i := 0; i < n; {
		c := sql[i]
		switch {
		case c == '-' && i+1 < n && sql[i+1] == '-':
			flushWord()
			for i < n && sql[i] != '\n' {
				i++
			}
			atWordStart = true

		case c == '/' && i+1 < n && sql[i+1] == '*':
			flushWord()
			depth := 1
			i += 2
			for i < n && depth > 0 {
				switch {
				case sql[i] == '/' && i+1 < n && sql[i+1] == '*':
					depth++
					i += 2
				case sql[i] == '*' && i+1 < n && sql[i+1] == '/':
					depth--
					i += 2
				default:
					i++
				}
			}
			atWordStart = true

		case c == '\'':
			// An E or e directly before the quote enables backslash escapes.
			escapes := word.Len() == 1 && (word.String() == "E" || word.String() == "e")
			if escapes {
				word.Reset()
			} else {
				flushWord()
			}
			i++
			for i < n {
				if escapes && sql[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if sql[i] == '\'' {
					if i+1 < n && sql[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			// A string is an operand, never a statement keyword.
			if len(words) < 2 {
				words = append(words, "'")
			}
			atWordStart = true

		case c == '"':
			flushWord()
			i++
			for i < n {
				if sql[i] == '"' {
					if i+1 < n && sql[i+1] == '"' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			if len(words) < 2 {
				words = append(words, `"`)
			}
			atWordStart = true

		case c == '$' && atWordStart:
			// $tag$ ... $tag$, where tag may be empty. "$1" is a parameter.
			end := i + 1
			for end < n && isIdentByte(sql[end]) {
				end++
			}
			if end < n && sql[end] == '$' && !(i+1 < n && sql[i+1] >= '0' && sql[i+1] <= '9') {
				tag := sql[i : end+1]
				flushWord()
				closing := strings.Index(sql[end+1:], tag)
				if closing < 0 {
					i = n
				} else {
					i = end + 1 + closing + len(tag)
				}
				if len(words) < 2 {
					words = append(words, "$")
				}
				atWordStart = true
				continue
			}
			flushWord()
			i++
			atWordStart = false

		case c == ';':
			endStatement()
			i++
			atWordStart = true

		case isIdentByte(c):
			word.WriteByte(c)
			i++
			atWordStart = false

		default:
			flushWord()
			i++
			atWordStart = true
		}
	}
	endStatement()
	return out
}

// isIdentByte reports whether c can be part of an unquoted SQL identifier or
// keyword.
func isIdentByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

// transactionControl returns the first statement in sql that would begin or
// end a transaction, or "" if there is none. Migrate manages the transaction
// around each file; a file that commits on its own would be half-applied if a
// later statement failed.
func transactionControl(sql string) string {
	atomicBodies := 0 // "begin atomic ... end" function bodies seen so far
	lower := strings.ToLower(sql)
	if strings.Contains(lower, "begin atomic") {
		atomicBodies = strings.Count(lower, "begin atomic")
	}
	for _, s := range statementStarts(sql) {
		switch s[0] {
		case "begin", "commit", "abort":
			return strings.ToUpper(s[0])
		case "start":
			if s[1] == "transaction" {
				return "START TRANSACTION"
			}
		case "rollback":
			// ROLLBACK TO SAVEPOINT stays inside the transaction.
			if s[1] != "to" {
				return "ROLLBACK"
			}
		case "end":
			// The tail of a "begin atomic" function body reads as a statement
			// that starts with END once the body is split at semicolons.
			if atomicBodies > 0 {
				atomicBodies--
				continue
			}
			return "END"
		}
	}
	return ""
}
