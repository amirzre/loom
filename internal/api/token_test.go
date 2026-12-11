package api

import (
	"strings"
	"testing"
)

func TestValidTokenGrammar(t *testing.T) {
	for _, token := range []string{
		"a",
		"test-token",
		"abc.DEF_123-~+/",
		"abcd==",
		strings.Repeat("x", 72),
	} {
		if !ValidToken(token) {
			t.Errorf("valid token rejected: %q", token)
		}
	}

	for _, token := range []string{
		"",
		"=",
		"=abcd",
		"ab=cd",
		"space token",
		"tab\ttoken",
		"control\x00token",
		"nonascii界",
		strings.Repeat("x", 73),
	} {
		if ValidToken(token) {
			t.Errorf("invalid token accepted: %q", token)
		}
	}
}
