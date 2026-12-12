package postgres

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/amirzre/loom/internal/core"
)

// Bounds keep classification linear and cheap on the request path.
const (
	maxClassifyBytes  = 64 << 10
	maxClassifyTokens = 4096
)

// sqlToken is a normalized lexical token. Kind is one of:
//
//	'i' identifier or keyword (ASCII-uppercased)
//	'q' quoted identifier
//	'v' literal value (string, dollar-quoted string, or TRUE/FALSE/NULL)
//	'n' numeric literal
//	'p' parameter placeholder ($1)
//	'o' operator or punctuation
type sqlToken struct {
	text string
	kind byte
}

// Classify recognizes only the bounded plain-SELECT grammar that can be
// proven read-only. Everything else — CTEs, joins, function calls, casts,
// locking clauses, multi-statement strings — requires the primary.
//
// It never treats a privacy fingerprint as executable syntax and retains no
// SQL after returning.
func Classify(sql string) core.QueryClass {
	tokens, ok := readTokens(sql)
	if !ok || len(tokens) == 0 {
		return core.Unknown
	}

	switch tokens[0].text {
	case "INSERT", "UPDATE", "DELETE", "MERGE",
		"CREATE", "ALTER", "DROP", "TRUNCATE", "GRANT", "REVOKE":
		return core.Write
	}

	p := selectParser{tokens: tokens}

	if !p.take("SELECT") {
		return core.Unknown
	}
	p.take("DISTINCT")

	if !p.item() {
		return core.Unknown
	}
	for p.take(",") {
		if !p.item() {
			return core.Unknown
		}
	}

	if p.take("FROM") {
		if !p.name(false) {
			return core.Unknown
		}
		if p.take("AS") && !p.ident() {
			return core.Unknown
		}
	}

	if p.take("WHERE") {
		if !p.comparison() {
			return core.Unknown
		}
		for p.take("AND") || p.take("OR") {
			if !p.comparison() {
				return core.Unknown
			}
		}
	}

	if p.take("ORDER") {
		if !p.take("BY") || !p.order() {
			return core.Unknown
		}
		for p.take(",") {
			if !p.order() {
				return core.Unknown
			}
		}
	}

	if p.take("LIMIT") && !p.limit() {
		return core.Unknown
	}
	if p.take("OFFSET") && !p.limit() {
		return core.Unknown
	}

	p.take(";")
	if p.at != len(tokens) {
		return core.Unknown
	}
	return core.Read
}

// selectParser consumes tokens for the narrow supported grammar.
type selectParser struct {
	tokens []sqlToken
	at     int
}

func (p *selectParser) take(text string) bool {
	if p.at < len(p.tokens) && p.tokens[p.at].text == text {
		p.at++
		return true
	}
	return false
}

// reservedWords cannot be used as identifiers in the supported grammar.
var reservedWords = map[string]bool{
	"CURRENT_USER": true, "SESSION_USER": true, "CURRENT_ROLE": true,
	"USER": true, "CURRENT_SCHEMA": true, "CURRENT_CATALOG": true,
	"CURRENT_DATE": true, "CURRENT_TIME": true, "CURRENT_TIMESTAMP": true,
	"LOCALTIME": true, "LOCALTIMESTAMP": true,
	"SELECT": true, "DISTINCT": true, "FROM": true, "AS": true,
	"WHERE": true, "AND": true, "OR": true, "ORDER": true, "BY": true,
	"LIMIT": true, "OFFSET": true, "ASC": true, "DESC": true,
	"FOR": true, "INTO": true, "WITH": true, "UNION": true, "EXCEPT": true,
	"INTERSECT": true, "JOIN": true, "ON": true, "CALL": true,
	"NULL": true, "TRUE": true, "FALSE": true,
}

func (p *selectParser) ident() bool {
	if p.at >= len(p.tokens) {
		return false
	}
	token := p.tokens[p.at]
	if token.kind != 'i' && token.kind != 'q' {
		return false
	}
	if token.kind == 'i' && reservedWords[token.text] {
		return false
	}
	p.at++
	return true
}

// name accepts a dotted column/table reference, optionally ending in "*".
func (p *selectParser) name(star bool) bool {
	if star && p.take("*") {
		return true
	}
	if !p.ident() {
		return false
	}
	for p.take(".") {
		if star && p.take("*") {
			return true
		}
		if !p.ident() {
			return false
		}
	}
	return true
}

// value accepts a literal or a bound parameter.
func (p *selectParser) value() bool {
	if p.at >= len(p.tokens) {
		return false
	}
	switch p.tokens[p.at].kind {
	case 'v', 'n', 'p':
		p.at++
		return true
	default:
		return false
	}
}

// item accepts one select-list entry with an optional alias.
func (p *selectParser) item() bool {
	if !p.value() && !p.name(true) {
		return false
	}
	if p.take("AS") && !p.ident() {
		return false
	}
	return true
}

// comparison accepts "name <op> value".
func (p *selectParser) comparison() bool {
	if !p.name(false) {
		return false
	}
	operator := p.take("=") || p.take("<>") || p.take("!=") ||
		p.take("<=") || p.take(">=") || p.take("<") || p.take(">")
	if !operator {
		return false
	}
	return p.value()
}

func (p *selectParser) order() bool {
	if !p.name(false) {
		return false
	}
	if !p.take("ASC") {
		p.take("DESC")
	}
	return true
}

func (p *selectParser) limit() bool {
	if p.at >= len(p.tokens) {
		return false
	}
	token := p.tokens[p.at]
	if token.kind == 'p' {
		p.at++
		return true
	}
	if token.kind != 'n' || strings.Contains(token.text, ".") {
		return false
	}
	p.at++
	return true
}

// readTokens tokenizes a bounded SQL string. It returns false for anything it
// cannot lex confidently, which the caller treats as non-routable.
func readTokens(sql string) ([]sqlToken, bool) {
	if len(sql) > maxClassifyBytes || !utf8.ValidString(sql) || strings.IndexByte(sql, 0) >= 0 {
		return nil, false
	}

	tokens := make([]sqlToken, 0, 32)

	for i := 0; i < len(sql); {
		if len(tokens) >= maxClassifyTokens {
			return nil, false
		}

		c := sql[i]

		if c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' {
			i++
			continue
		}

		if strings.HasPrefix(sql[i:], "--") {
			end := strings.IndexAny(sql[i+2:], "\r\n")
			if end < 0 {
				break
			}
			i += end + 3
			continue
		}

		if strings.HasPrefix(sql[i:], "/*") {
			depth := 1
			i += 2
			for i < len(sql) && depth > 0 {
				switch {
				case strings.HasPrefix(sql[i:], "/*"):
					depth++
					i += 2
				case strings.HasPrefix(sql[i:], "*/"):
					depth--
					i += 2
				default:
					i++
				}
			}
			if depth != 0 {
				return nil, false
			}
			continue
		}

		if c == '\'' || c == '"' {
			token, next, ok := readQuoted(sql, i)
			if !ok {
				return nil, false
			}
			tokens = append(tokens, token)
			i = next
			continue
		}

		if c == '$' {
			token, next, ok := readDollar(sql, i)
			if !ok {
				return nil, false
			}
			tokens = append(tokens, token)
			i = next
			continue
		}

		if c >= '0' && c <= '9' {
			start := i
			for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
				i++
			}
			if i < len(sql) && sql[i] == '.' {
				i++
				for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
					i++
				}
			}
			tokens = append(tokens, sqlToken{sql[start:i], 'n'})
			continue
		}

		r, n := utf8.DecodeRuneInString(sql[i:])
		if r == '_' || unicode.IsLetter(r) {
			start := i
			i += n
			for i < len(sql) {
				r, n = utf8.DecodeRuneInString(sql[i:])
				if r != '_' && r != '$' && !unicode.IsLetter(r) &&
					!unicode.IsDigit(r) && !unicode.IsMark(r) {
					break
				}
				i += n
			}

			word := asciiUpper(sql[start:i])
			kind := byte('i')
			if word == "TRUE" || word == "FALSE" || word == "NULL" {
				kind = 'v'
			}
			tokens = append(tokens, sqlToken{word, kind})
			continue
		}

		if strings.ContainsRune(",.*;=<>!", r) {
			end := i + 1
			for _, operator := range []string{"<=", ">=", "!=", "<>"} {
				if strings.HasPrefix(sql[i:], operator) {
					end = i + 2
					break
				}
			}
			tokens = append(tokens, sqlToken{sql[i:end], 'o'})
			i = end
			continue
		}

		return nil, false
	}

	return tokens, true
}

// readQuoted lexes a single- or double-quoted token starting at i. Doubled
// quotes are escapes; backslashes are rejected because their meaning depends
// on server settings.
func readQuoted(sql string, i int) (sqlToken, int, bool) {
	quote := sql[i]
	start := i
	i++

	for i < len(sql) {
		if sql[i] == '\\' {
			return sqlToken{}, 0, false
		}
		if sql[i] == quote {
			if i+1 < len(sql) && sql[i+1] == quote {
				i += 2
				continue
			}
			i++
			if quote == '\'' {
				return sqlToken{"?", 'v'}, i, true
			}
			return sqlToken{sql[start:i], 'q'}, i, true
		}
		i++
	}
	return sqlToken{}, 0, false
}

// readDollar lexes either a positional parameter ($1) or a dollar-quoted
// string ($$...$$ / $tag$...$tag$).
func readDollar(sql string, i int) (sqlToken, int, bool) {
	start := i
	i++

	if i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
		for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
			i++
		}
		return sqlToken{"?", 'p'}, i, true
	}

	for i < len(sql) && i-start <= 64 && sql[i] != '$' {
		x := sql[i]
		valid := x == '_' ||
			(x >= 'a' && x <= 'z') ||
			(x >= 'A' && x <= 'Z') ||
			(i > start+1 && x >= '0' && x <= '9')
		if !valid {
			return sqlToken{}, 0, false
		}
		i++
	}
	if i >= len(sql) || sql[i] != '$' {
		return sqlToken{}, 0, false
	}

	tag := sql[start : i+1]
	end := strings.Index(sql[i+1:], tag)
	if end < 0 {
		return sqlToken{}, 0, false
	}

	i += 1 + end + len(tag)
	return sqlToken{"?", 'v'}, i, true
}

// asciiUpper upper-cases ASCII letters only, so a Unicode look-alike can never
// become a SQL keyword.
func asciiUpper(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		return r
	}, s)
}
