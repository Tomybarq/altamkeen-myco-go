package migrator

import (
	"strings"
)

// SplitStatements splits a SQL migration file into executable statements.
// It understands line comments (--), block comments (/* */), single-quoted
// strings (where a quote is escaped by doubling it), double-quoted identifiers
// ("col"), and PostgreSQL dollar-quoted bodies ($tag$ ... $tag$), so
// semicolons inside function bodies or literals never terminate a statement.
func SplitStatements(src string) []string {
	var out []string
	var b strings.Builder
	n := len(src)
	flush := func() {
		s := strings.TrimSpace(b.String())
		b.Reset()
		if hasExecutableSQL(s) {
			out = append(out, s)
		}
	}
	i := 0
	for i < n {
		c := src[i]
		switch {
		case c == '-' && i+1 < n && src[i+1] == '-':
			if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
				b.WriteString(src[i : i+j+1])
				i += j + 1
			} else {
				b.WriteString(src[i:])
				i = n
			}
		case c == '/' && i+1 < n && src[i+1] == '*':
			if j := strings.Index(src[i+2:], "*/"); j >= 0 {
				end := i + 2 + j + 2
				b.WriteString(src[i:end])
				i = end
			} else {
				b.WriteString(src[i:])
				i = n
			}
		case c == '\'':
			end := scanQuoted(src, i, '\'')
			b.WriteString(src[i:end])
			i = end
		case c == '"':
			end := scanQuoted(src, i, '"')
			b.WriteString(src[i:end])
			i = end
		case c == '$':
			if tag, ok := dollarTag(src[i:]); ok {
				if j := strings.Index(src[i+len(tag):], tag); j >= 0 {
					end := i + len(tag) + j + len(tag)
					b.WriteString(src[i:end])
					i = end
				} else {
					b.WriteString(src[i:])
					i = n
				}
			} else {
				b.WriteByte(c)
				i++
			}
		case c == ';':
			flush()
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	flush()
	return out
}

// scanQuoted returns the index just past a quoted run starting at start. A
// doubled quote character is an escaped literal quote.
func scanQuoted(src string, start int, quote byte) int {
	for i := start + 1; i < len(src); i++ {
		if src[i] != quote {
			continue
		}
		if i+1 < len(src) && src[i+1] == quote {
			i++
			continue
		}
		return i + 1
	}
	return len(src)
}

// dollarTag recognises an opening dollar-quote delimiter ($1 is not one) and
// returns the full delimiter including both dollar signs.
func dollarTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '$' {
			return s[:i+1], true
		}
		isLetter := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if isLetter {
			continue
		}
		if isDigit && i > 1 {
			continue
		}
		return "", false
	}
	return "", false
}

// hasExecutableSQL reports whether s contains anything other than whitespace
// and comments.
func hasExecutableSQL(s string) bool {
	for {
		s = strings.TrimLeft(s, " \t\r\n")
		switch {
		case strings.HasPrefix(s, "--"):
			j := strings.IndexByte(s, '\n')
			if j < 0 {
				return false
			}
			s = s[j+1:]
		case strings.HasPrefix(s, "/*"):
			j := strings.Index(s[2:], "*/")
			if j < 0 {
				return false
			}
			s = s[2+j+2:]
		default:
			return s != ""
		}
	}
}
