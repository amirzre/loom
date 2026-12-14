package postgres

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"

	"github.com/amirzre/loom/internal/core"
)

// relation is a schema-qualified PostgreSQL name in canonical form.
type relation [2]string

type cacheRules struct {
	tables   map[relation]bool
	patterns []*regexp.Regexp
}

// CachePolicy contains immutable per-query allow and deny rules.
type CachePolicy struct {
	allow, deny cacheRules
}

// NewCachePolicy validates qualified PostgreSQL names and whole-query RE2
// patterns. Each list has at most 64 entries of up to 512 bytes.
func NewCachePolicy(
	allowTables, denyTables, allowPatterns, denyPatterns []string,
) (*CachePolicy, error) {
	rules := func(tables, patterns []string) (cacheRules, error) {
		r := cacheRules{tables: make(map[relation]bool)}

		if len(tables) > 64 || len(patterns) > 64 {
			return r, fmt.Errorf("cache: policy list exceeds 64 entries")
		}

		for _, name := range tables {
			tokens, ok := readTokens(name)
			rel, valid := qualified(tokens)
			if !ok || !valid || len(name) > 512 {
				return r, fmt.Errorf("cache: invalid qualified table")
			}
			r.tables[rel] = true
		}

		for _, pattern := range patterns {
			if len(pattern) == 0 || len(pattern) > 512 {
				return r, fmt.Errorf("cache: invalid pattern length")
			}

			// Parse the operator expression on its own; its grouping and
			// quoting must end before the whole-query anchors are added.
			expr, err := syntax.Parse(pattern, syntax.Perl)
			if err != nil {
				return r, fmt.Errorf("cache: invalid regular expression")
			}
			re, err := regexp.Compile(`\A(?:` + expr.String() + `)\z`)
			if err != nil {
				return r, fmt.Errorf("cache: invalid regular expression")
			}
			r.patterns = append(r.patterns, re)
		}

		return r, nil
	}

	allow, err := rules(allowTables, allowPatterns)
	if err != nil {
		return nil, err
	}
	deny, err := rules(denyTables, denyPatterns)
	if err != nil {
		return nil, err
	}
	return &CachePolicy{allow: allow, deny: deny}, nil
}

// qualified converts [schema, ., table] tokens into a canonical lowercase or
// case-preserved quoted relation name.
func qualified(tokens []sqlToken) (relation, bool) {
	if len(tokens) != 3 || tokens[1].text != "." {
		return relation{}, false
	}

	var name relation
	for i, index := range []int{0, 2} {
		token := tokens[index]
		switch token.kind {
		case 'q':
			name[i] = strings.ReplaceAll(token.text[1:len(token.text)-1], `""`, `"`)
		case 'i':
			name[i] = strings.Map(func(r rune) rune {
				if r >= 'A' && r <= 'Z' {
					return r + 32
				}
				return r
			}, token.text)
		default:
			return relation{}, false
		}
		if len(name[i]) == 0 || len(name[i]) > 63 {
			return relation{}, false
		}
	}
	return name, true
}

func (r cacheRules) matches(rel relation, sql string) bool {
	if r.tables[rel] {
		return true
	}
	for _, pattern := range r.patterns {
		if pattern.MatchString(sql) {
			return true
		}
	}
	return false
}

// allows reports whether sql is a classified read covered by the allow rules
// and not excluded by the deny rules or volatile/identity expressions.
func (p *CachePolicy) allows(sql string) bool {
	if Classify(sql) != core.Read {
		return false
	}

	tokens, _ := readTokens(sql)
	var rel relation

	for i, token := range tokens {
		switch token.text {
		case "SYSTEM_USER", "NOW", "RANDOM", "CLOCK_TIMESTAMP", "STATEMENT_TIMESTAMP",
			"TRANSACTION_TIMESTAMP", "TIMEOFDAY", "NEXTVAL", "CURRVAL", "LASTVAL", "SET_CONFIG":
			return false
		}

		if token.text == "FROM" {
			end := i + 2
			for end+1 < len(tokens) && tokens[end].text == "." {
				end += 2
			}
			var ok bool
			rel, ok = qualified(tokens[i+1 : end])
			if !ok && (len(p.deny.tables) > 0 || end-i > 2) {
				return false
			}
		}
	}

	return !p.deny.matches(rel, sql) && p.allow.matches(rel, sql)
}
