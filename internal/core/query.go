package core

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Fingerprint describes one statement without literal or parameter values.
//
// Text is a bounded display shape, never SQL suitable for execution. Hash uses
// the full normalized shape, so display truncation cannot merge distinct shapes.
type Fingerprint struct {
	// Hash is a versioned SHA-256 shape identity, encoded as 64 hexadecimal digits.
	Hash string `json:"hash"`

	// Text contains normalized tokens with comments and values removed (at most
	// 1024 bytes).
	Text string `json:"text"`

	// Valid means the statement is lexically complete and supported. It does not
	// mean the SQL grammar was validated.
	Valid bool `json:"valid"`

	// Truncated indicates that the display text was shortened after hashing.
	Truncated bool `json:"truncated"`
}

// FingerprintSQL normalizes up to 128 statements from at most 64 KiB of SQL.
//
// It preserves identifiers and operators, replaces literal and parameter values
// with ?, and ignores comments. Ambiguous, incomplete, unsupported, or oversized
// input returns one constant safe fallback. It never returns raw input on
// failure. This bounded lexical normalizer is engine-neutral and is not a SQL
// validator.
func FingerprintSQL(sql string) []Fingerprint {
	if len(sql) > 65536 || !utf8.ValidString(sql) || strings.IndexByte(sql, 0) >= 0 {
		return fingerprintFallback()
	}

	var tokens []string
	var result []Fingerprint

	parens, brackets := 0, 0
	canEnd := false

	// finish commits the current token sequence as one statement.
	finish := func() bool {
		if len(tokens) == 0 {
			return true
		}
		if parens != 0 || brackets != 0 || !completeStatement(tokens) || len(result) >= 128 {
			return false
		}

		result = append(result, shapeFingerprint(strings.Join(tokens, " "), true))
		tokens = nil
		canEnd = false
		return true
	}

	for i := 0; i < len(sql); {
		c := sql[i]

		// Collapse all whitespace to token boundaries.
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' {
			i++
			continue
		}

		// Line comment. Stop at either CR or LF so a bare CR cannot hide a
		// following literal from normalization.
		if i+1 < len(sql) && sql[i:i+2] == "--" {
			j := strings.IndexAny(sql[i+2:], "\r\n")
			if j < 0 {
				i = len(sql)
			} else {
				i += j + 3
			}
			continue
		}

		// Nested block comment.
		if i+1 < len(sql) && sql[i:i+2] == "/*" {
			depth := 1
			i += 2

			for i < len(sql) && depth > 0 {
				switch {
				case i+1 < len(sql) && sql[i:i+2] == "/*":
					depth++
					i += 2
				case i+1 < len(sql) && sql[i:i+2] == "*/":
					depth--
					i += 2
				default:
					i++
				}
			}

			if depth != 0 {
				return fingerprintFallback()
			}
			continue
		}

		if c == ';' {
			if !finish() {
				return fingerprintFallback()
			}
			i++
			continue
		}

		// Single-quoted string literal.
		if c == '\'' {
			end, ok := quotedEnd(sql, i, '\'', false)
			if !ok {
				return fingerprintFallback()
			}

			tokens = append(tokens, "?")
			canEnd = true
			i = end
			continue
		}

		// Backticks are not valid PostgreSQL quoting. Treating them as quoted
		// identifiers would let a literal-looking payload survive normalization.
		if c == '`' {
			return fingerprintFallback()
		}

		// Double-quoted identifier.
		if c == '"' {
			end, ok := quotedEnd(sql, i, c, false)
			if !ok {
				return fingerprintFallback()
			}

			tokens = append(tokens, sql[i:end])
			canEnd = true
			i = end
			continue
		}

		// Positional parameter ($1) or dollar-quoted literal ($$...$$ / $tag$...$tag$).
		if c == '$' {
			if i+1 < len(sql) && digit(sql[i+1]) {
				i++
				for i < len(sql) && digit(sql[i]) {
					i++
				}
				if i < len(sql) && identifierStart(sql[i:]) {
					return fingerprintFallback()
				}
			} else {
				end := i + 1
				for end < len(sql) && end-i <= 64 && sql[end] != '$' {
					if !asciiTag(sql[end]) {
						return fingerprintFallback()
					}
					end++
				}
				if end >= len(sql) || sql[end] != '$' {
					return fingerprintFallback()
				}

				tag := sql[i : end+1]
				closeAt := strings.Index(sql[end+1:], tag)
				if closeAt < 0 {
					return fingerprintFallback()
				}
				i = end + 1 + closeAt + len(tag)
			}

			tokens = append(tokens, "?")
			canEnd = true
			continue
		}

		// Named parameter (:name, @name), but not PostgreSQL's :: cast operator.
		if (c == ':' || c == '@') &&
			i+1 < len(sql) &&
			identifierStart(sql[i+1:]) &&
			(i == 0 || sql[i-1] != ':') {
			i = identifierEnd(sql, i+1)
			tokens = append(tokens, "?")
			canEnd = true
			continue
		}

		// Numeric literal, including a leading sign that is not a binary operator.
		numberAt := i
		if (c == '-' || c == '+') && !canEnd {
			numberAt++
			for numberAt < len(sql) && (sql[numberAt] == ' ' || sql[numberAt] == '\t') {
				numberAt++
			}
		}

		if numberAt < len(sql) &&
			(digit(sql[numberAt]) ||
				(sql[numberAt] == '.' && numberAt+1 < len(sql) && digit(sql[numberAt+1]))) {
			end, ok := numberEnd(sql, numberAt)
			if !ok {
				return fingerprintFallback()
			}

			tokens = append(tokens, "?")
			canEnd = true
			i = end
			continue
		}

		// Identifier, keyword, or a typed string literal such as E'...' and U&'...'.
		if identifierStart(sql[i:]) {
			end := identifierEnd(sql, i)
			word := sql[i:end]
			upper := foldSQLWord(word, true)

			quoteAt := end
			if upper == "U" && end < len(sql) && sql[end] == '&' {
				quoteAt++
			}

			if quoteAt < len(sql) && sql[quoteAt] == '\'' {
				if upper != "E" && upper != "N" && upper != "B" && upper != "X" &&
					(upper != "U" || quoteAt != end+1) {
					return fingerprintFallback()
				}

				next, ok := quotedEnd(sql, quoteAt, '\'', upper == "E")
				if !ok {
					return fingerprintFallback()
				}

				tokens = append(tokens, "?")
				canEnd = true
				i = next
				continue
			}

			switch {
			case upper == "TRUE" || upper == "FALSE" || upper == "NULL":
				tokens = append(tokens, "?")
				canEnd = true
			case sqlKeyword(upper):
				tokens = append(tokens, upper)
				canEnd = false
			default:
				tokens = append(tokens, foldSQLWord(word, false))
				canEnd = true
			}
			i = end
			continue
		}

		switch c {
		case '(':
			parens++
			tokens = append(tokens, "(")
			canEnd = false
			i++

		case ')':
			parens--
			if parens < 0 {
				return fingerprintFallback()
			}
			tokens = append(tokens, ")")
			canEnd = true
			i++

		case '[':
			brackets++
			tokens = append(tokens, "[")
			canEnd = false
			i++

		case ']':
			brackets--
			if brackets < 0 {
				return fingerprintFallback()
			}
			tokens = append(tokens, "]")
			canEnd = true
			i++

		default:
			if !strings.ContainsRune(".,*+-/%=<>!~^|&#?:@", rune(c)) {
				return fingerprintFallback()
			}

			end := i + 1
			for _, op := range []string{
				"->>", "#>>", "::", "<=", ">=", "!=", "<>", "||", "&&",
				"->", "#>", "@>", "<@", "?|", "?&", ":=",
			} {
				if strings.HasPrefix(sql[i:], op) {
					end = i + len(op)
					break
				}
			}

			tokens = append(tokens, sql[i:end])
			canEnd = c == '?'
			i = end
		}
	}

	if !finish() || len(result) == 0 {
		return fingerprintFallback()
	}
	return result
}

// shapeFingerprint hashes the full normalized text, then applies the display cap.
func shapeFingerprint(text string, valid bool) Fingerprint {
	sum := sha256.Sum256([]byte("loom.query.v1:" + text))
	f := Fingerprint{Hash: hex.EncodeToString(sum[:]), Text: text, Valid: valid}

	if len(text) > 1024 {
		end := 1024
		for !utf8.RuneStart(text[end]) {
			end--
		}
		f.Text = strings.Clone(text[:end])
		f.Truncated = true
	}
	return f
}

// fingerprintFallback is the only failure shape. It never contains input text.
func fingerprintFallback() []Fingerprint {
	return []Fingerprint{shapeFingerprint("<unparseable>", false)}
}

// digit reports whether c is an ASCII decimal digit.
func digit(c byte) bool { return c >= '0' && c <= '9' }

// asciiTag reports whether c may appear in a dollar-quote tag.
func asciiTag(c byte) bool {
	return c == '_' ||
		c >= 'a' && c <= 'z' ||
		c >= 'A' && c <= 'Z' ||
		digit(c)
}

// identifierStart reports whether s starts with a letter or underscore.
func identifierStart(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return r == '_' || unicode.IsLetter(r)
}

// identifierEnd returns the first byte after an identifier beginning at i.
func identifierEnd(s string, i int) int {
	for i < len(s) {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r != '_' && r != '$' && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) {
			break
		}
		i += n
	}
	return i
}

// quotedEnd returns the first byte after a quoted token. When escapes is false,
// a backslash inside the token is ambiguous and rejected.
func quotedEnd(s string, i int, quote byte, escapes bool) (int, bool) {
	for i = i + 1; i < len(s); i++ {
		if s[i] == '\\' {
			if !escapes {
				return 0, false
			}
			i++
			if i >= len(s) {
				return 0, false
			}
			continue
		}

		if s[i] == quote {
			if i+1 < len(s) && s[i+1] == quote {
				i++
				continue
			}
			return i + 1, true
		}
	}
	return 0, false
}

// numberEnd returns the first byte after a numeric literal beginning at i.
func numberEnd(s string, i int) (int, bool) {
	if i+1 < len(s) && s[i] == '0' && strings.ContainsRune("xXbBoO", rune(s[i+1])) {
		base := s[i+1]
		i += 2
		start := i

		for i < len(s) {
			c := s[i]
			valid := digit(c) ||
				c == '_' ||
				(base == 'x' || base == 'X') && (c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F')
			if !valid {
				break
			}
			i++
		}

		return i, i > start && (i == len(s) || !identifierStart(s[i:]))
	}

	for i < len(s) && (digit(s[i]) || s[i] == '_') {
		i++
	}

	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && (digit(s[i]) || s[i] == '_') {
			i++
		}
	}

	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}

		start := i
		for i < len(s) && digit(s[i]) {
			i++
		}
		if i == start {
			return 0, false
		}
	}

	return i, i == len(s) || !identifierStart(s[i:])
}

// completeStatement rejects shapes whose tokens could still contain an
// unquoted setting or credential value.
func completeStatement(t []string) bool {
	if t[0] == "CREATE" || t[0] == "ALTER" {
		for i, token := range t {
			switch foldSQLWord(strings.Trim(token, "\"`"), true) {
			case "PASSWORD", "CONNECTION", "SECRET", "TOKEN":
				next := i + 1
				if next < len(t) && t[next] == "=" {
					next++
				}
				if next >= len(t) || t[next] != "?" {
					return false
				}
			}
		}
	}

	settingStart := -1
	switch t[0] {
	case "SET":
		settingStart = 0
	case "ALTER":
		for i, token := range t {
			if token == "SET" {
				settingStart = i
				break
			}
		}
	}

	if settingStart >= 0 {
		assignment := t[settingStart:]
		separator := -1

		for i, token := range assignment {
			if token == "=" || token == "TO" {
				separator = i
				break
			}
		}

		if separator < 0 || separator == len(assignment)-1 {
			return false
		}
		for _, token := range assignment[separator+1:] {
			if token != "?" && token != "," {
				return false
			}
		}
	}

	switch t[0] {
	case "SELECT", "WITH", "INSERT", "UPDATE", "DELETE", "MERGE", "VALUES",
		"TABLE", "CREATE", "ALTER", "DROP", "TRUNCATE", "EXPLAIN", "ANALYZE",
		"VACUUM", "START", "SAVEPOINT", "RELEASE", "SET", "RESET", "SHOW",
		"DISCARD", "PREPARE", "EXECUTE", "DEALLOCATE", "GRANT", "REVOKE",
		"COMMENT", "COPY", "DO", "CALL", "LISTEN", "UNLISTEN", "NOTIFY",
		"LOCK", "REFRESH", "CLUSTER", "REINDEX", "SECURITY", "IMPORT", "LOAD",
		"MOVE", "FETCH", "CLOSE", "DECLARE":
		if len(t) == 1 {
			return false
		}

	case "BEGIN", "COMMIT", "END", "ROLLBACK", "ABORT", "CHECKPOINT":

	default:
		return false
	}

	switch t[len(t)-1] {
	case "=", "+", "-", "/", "%", "<", ">", "<=", ">=", "!=", "<>", "(", "[",
		",", ".", "::", "FROM", "WHERE", "HAVING", "BY", "AND", "OR", "AS",
		"JOIN", "ON", "INTO", "SET", "LIMIT", "OFFSET", "RETURNING":
		return false
	}

	return true
}

// sqlKeyword reports whether s is a keyword whose canonical form is uppercase.
func sqlKeyword(s string) bool {
	switch s {
	case "SELECT", "WITH", "RECURSIVE", "INSERT", "UPDATE", "DELETE", "MERGE",
		"VALUES", "TABLE", "CREATE", "ALTER", "DROP", "TRUNCATE", "EXPLAIN",
		"ANALYZE", "VACUUM", "BEGIN", "START", "COMMIT", "END", "ROLLBACK",
		"ABORT", "SAVEPOINT", "RELEASE", "CHECKPOINT", "SET", "RESET", "SHOW",
		"DISCARD", "PREPARE", "EXECUTE", "DEALLOCATE", "GRANT", "REVOKE",
		"COMMENT", "COPY", "DO", "CALL", "LISTEN", "UNLISTEN", "NOTIFY", "LOCK",
		"REFRESH", "CLUSTER", "REINDEX", "SECURITY", "IMPORT", "LOAD", "MOVE",
		"FETCH", "CLOSE", "DECLARE", "FROM", "WHERE", "HAVING", "GROUP", "ORDER",
		"BY", "AND", "OR", "NOT", "AS", "JOIN", "INNER", "LEFT", "RIGHT", "FULL",
		"OUTER", "CROSS", "NATURAL", "ON", "USING", "INTO", "LIMIT", "OFFSET",
		"RETURNING", "DISTINCT", "ALL", "UNION", "INTERSECT", "EXCEPT", "IN",
		"IS", "LIKE", "ILIKE", "BETWEEN", "EXISTS", "CASE", "WHEN", "THEN",
		"ELSE", "ASC", "DESC", "NULLS", "FIRST", "LAST", "OVER", "PARTITION",
		"FILTER", "WINDOW", "TO", "TRANSACTION", "READ", "WRITE", "ONLY", "OF",
		"IF", "CASCADE", "RESTRICT", "PASSWORD", "ROLE", "USER", "INDEX", "VIEW",
		"MATERIALIZED", "DATABASE", "SCHEMA", "ADD", "COLUMN", "CONSTRAINT",
		"DEFAULT", "PRIMARY", "KEY", "FOREIGN", "REFERENCES", "UNIQUE", "CHECK",
		"CONFLICT", "NOTHING", "FOR", "SHARE", "NOWAIT", "SKIP", "LOCKED",
		"ISOLATION", "LEVEL", "REPEATABLE", "COMMITTED", "SERIALIZABLE",
		"DEFERRABLE":
		return true
	}
	return false
}

// foldSQLWord canonicalizes ASCII case only, preserving non-ASCII identifier
// distinctions.
func foldSQLWord(word string, upper bool) string {
	return strings.Map(func(r rune) rune {
		if upper && r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		if !upper && r >= 'A' && r <= 'Z' {
			return r - 'A' + 'a'
		}
		return r
	}, word)
}
