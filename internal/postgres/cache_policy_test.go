package postgres

import (
	"testing"

	"github.com/amirzre/loom/internal/core"
)

func TestCachePolicy(t *testing.T) {
	policy, err := NewCachePolicy(
		[]string{"public.data", `public."Case"`},
		[]string{"public.private"},
		[]string{"SELECT 42", "SELECT .*private"},
		[]string{".*WHERE id = 9"},
	)
	if err != nil {
		t.Fatal(err)
	}

	for sql, want := range map[string]bool{
		"SELECT * FROM Public.Data":              true,
		`SELECT * FROM public."Case"`:            true,
		"SELECT * FROM public.case":              false,
		"SELECT * FROM public.private":           false,
		"SELECT * FROM public.data WHERE id = 9": false,
		"SELECT * FROM data":                     false,
		"SELECT random() FROM public.data":       false,
		"SELECT 42":                              true,
		"SELECT 420":                             false,
		"SELECT nextval('seq')":                  false,
	} {
		if got := policy.allows(sql); got != want {
			t.Errorf("%q eligible = %v, want %v", sql, got, want)
		}
	}
}

func FuzzCachePolicy(f *testing.F) {
	policy, _ := NewCachePolicy([]string{"public.data"}, nil, nil, nil)
	f.Add("SELECT * FROM public.data")

	f.Fuzz(func(t *testing.T, sql string) {
		if policy.allows(sql) && Classify(sql) != core.Read {
			t.Fatal("unsupported cacheable SQL")
		}
	})
}

func TestCachePatternSyntax(t *testing.T) {
	for _, tc := range []struct {
		name        string
		allow, deny []string
	}{
		{"allow", []string{"a)|(?:b"}, nil},
		{"deny", nil, []string{"a)|(?:b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewCachePolicy(nil, nil, tc.allow, tc.deny); err == nil {
				t.Fatal("accepted unbalanced pattern")
			}
		})
	}

	policy, err := NewCachePolicy(nil, nil, []string{`\QSELECT 17`}, nil)
	if err != nil || !policy.allows("SELECT 17") || policy.allows("SELECT 170") {
		t.Fatalf("expected a whole-query literal match: %v", err)
	}
}

func TestCachePolicySystemUser(t *testing.T) {
	policy, err := NewCachePolicy([]string{"public.data"}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		projection string
		want       bool
	}{
		{"system_user", false},
		{"SyStEm_UsEr", false},
		{`"system_user"`, true},
	} {
		if got := policy.allows("SELECT " + tc.projection + " FROM public.data"); got != tc.want {
			t.Errorf("projection %s: eligible=%t, want %t", tc.projection, got, tc.want)
		}
	}
}
