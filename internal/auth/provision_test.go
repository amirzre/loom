package auth

import (
	"bytes"
	"strings"
	"testing"
)

func TestProvisionTokenFromStdin(t *testing.T) {
	var out bytes.Buffer
	if err := HashToken(strings.NewReader("fixture-token\n"), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "fixture-token") {
		t.Fatal("raw token emitted")
	}
	if _, err := New(strings.TrimSpace(out.String())); err != nil {
		t.Fatal(err)
	}

	for _, raw := range []string{"", strings.Repeat("x", 73), "a\nb"} {
		if err := HashToken(strings.NewReader(raw), &bytes.Buffer{}); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
}

func TestProvisionRejectsUnusableBearerTokens(t *testing.T) {
	for _, raw := range []string{"space token", "tab\ttoken", "control\x00token", "nonascii界", "a=b"} {
		if err := HashToken(strings.NewReader(raw), &bytes.Buffer{}); err == nil {
			t.Errorf("unusable token accepted: %q", raw)
		}
	}
}
