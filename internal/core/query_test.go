package core_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/amirzre/loom/internal/core"
)

func TestFingerprintNormalizesValuesAndComments(t *testing.T) {
	for _, sql := range []string{
		"SELECT * FROM users WHERE id=1",
		" select * from USERS where id = 2; ",
		"SELECT /*private-value*/ * FROM users WHERE id=$1",
		"SELECT * FROM users WHERE id=:user_id",
	} {
		got := core.FingerprintSQL(sql)
		if len(got) != 1 || !got[0].Valid || got[0].Text != "SELECT * FROM users WHERE id = ?" {
			t.Fatalf("shape: %+v", got)
		}
		if got[0].Hash != core.FingerprintSQL("SELECT * FROM users WHERE id=999")[0].Hash {
			t.Fatal("equivalent values split shape")
		}
	}

	for _, sql := range []string{
		"SELECT 'private-value'",
		"SELECT E'private-value'",
		"SELECT N'private-value'",
		"SELECT $tag$private-value$tag$",
		"SELECT $$private-value$$",
		"SELECT U&'private-value'",
		"SELECT 0xabcdef",
		"SELECT -3.14e+2",
		"SELECT $123",
		"SELECT TRUE",
		"SELECT NULL",
	} {
		got := core.FingerprintSQL(sql)
		if len(got) != 1 || !got[0].Valid || got[0].Text != "SELECT ?" {
			t.Fatalf("literal normalization for %q: %+v", sql, got)
		}
	}
}

func TestFingerprintSplitsOnlyRealStatements(t *testing.T) {
	got := core.FingerprintSQL(
		"SELECT ';private-value'; -- ; comment\nSELECT $$x;y$$; /* outer /* ; */ still */ SELECT 3",
	)
	if len(got) != 3 {
		t.Fatalf("statements=%d", len(got))
	}

	for _, fp := range got {
		if !fp.Valid || fp.Text != "SELECT ?" {
			t.Fatalf("shape: %+v", fp)
		}
	}

	same := core.FingerprintSQL("SELECT a FROM users")[0]
	different := core.FingerprintSQL("SELECT b FROM users")[0]
	if same.Hash == different.Hash {
		t.Fatal("structural difference collapsed")
	}

	quoted := core.FingerprintSQL(`SELECT "A" FROM "Users"`)[0]
	if quoted.Text != `SELECT "A" FROM "Users"` {
		t.Fatal("quoted identifiers changed")
	}
}

func TestFingerprintFailsClosedAndBoundsStorage(t *testing.T) {
	for _, sql := range []string{
		"",
		"not_sql private-value",
		"SELECT 'private-value",
		"SELECT (1",
		"SELECT 1 /*private-value",
		"SELECT $tag$private-value",
		"SELECT id =",
		"SELECT 'ambiguous\\'private-value'",
		"SELECT " + strings.Repeat("x", 65537),
		strings.Repeat("SELECT 1;", 129),
		"SELECT '\x00private-value'",
	} {
		got := core.FingerprintSQL(sql)
		if len(got) != 1 || got[0].Valid || got[0].Text != "<unparseable>" || len(got[0].Hash) != 64 {
			t.Fatalf("unsafe fallback for %q: %+v", sql[:min(len(sql), 80)], got)
		}
	}

	prefix := "SELECT " + strings.Repeat("a", 1500)
	first := core.FingerprintSQL(prefix + "x")[0]
	second := core.FingerprintSQL(prefix + "y")[0]
	if !first.Valid ||
		!first.Truncated ||
		len(first.Text) > 1024 ||
		first.Hash == second.Hash ||
		!utf8.ValidString(first.Text) {
		t.Fatal("display/hash bounds broken")
	}
}

func FuzzFingerprintSQL(f *testing.F) {
	for _, sql := range []string{
		"SELECT 1",
		"SELECT 'secret'",
		"SELECT $$a;b$$; SELECT $1",
		"/* malformed",
		"SELECT (",
	} {
		f.Add(sql)
	}

	f.Fuzz(func(t *testing.T, sql string) {
		shapes := core.FingerprintSQL(sql)
		if len(shapes) < 1 || len(shapes) > 128 {
			t.Fatal("unbounded statement count")
		}

		for _, shape := range shapes {
			if len(shape.Hash) != 64 ||
				len(shape.Text) > 1024 ||
				(!shape.Valid && shape.Text != "<unparseable>") {
				t.Fatal("unsafe fingerprint")
			}
		}
	})
}

func FuzzFingerprintLiteralPrivacy(f *testing.F) {
	f.Add("private-value")

	f.Fuzz(func(t *testing.T, value string) {
		if len(value) > 60000 {
			t.Skip()
		}

		sql := "SELECT '" + strings.ReplaceAll(value, "'", "''") + "'"
		for _, shape := range core.FingerprintSQL(sql) {
			if shape.Valid && shape.Text != "SELECT ?" {
				t.Fatal("literal content escaped normalization")
			}
		}
	})
}

func FuzzFingerprintLineCommentPrivacy(f *testing.F) {
	f.Add("private_boundary")

	f.Fuzz(func(t *testing.T, value string) {
		if len(value) > 60000 {
			t.Skip()
		}

		literal := strings.ReplaceAll(value, "'", "''")
		for _, ending := range []string{"\r", "\n", "\r\n"} {
			sql := "SELECT 1 --comment" + ending + ", 'start\n" + literal + " ' -- '\n"
			for _, shape := range core.FingerprintSQL(sql) {
				if shape.Valid && shape.Text != "SELECT ? , ?" {
					t.Fatal("line comment changed literal boundary")
				}
			}
		}
	})
}

func TestFingerprintPreservesNonASCIIIdentifierDistinctions(t *testing.T) {
	first := core.FingerprintSQL("SELECT Ä FROM users")[0]
	second := core.FingerprintSQL("SELECT ä FROM users")[0]
	if first.Hash == second.Hash {
		t.Fatal("non-ASCII identifier distinction was lost")
	}
}

func TestFingerprintFailsClosedForUnquotedSettingAndCredentialValues(t *testing.T) {
	for _, sql := range []string{
		"SET application_name TO private_value",
		"ALTER ROLE alice PASSWORD private_value",
		"CREATE SUBSCRIPTION example CONNECTION private_value PUBLICATION example",
	} {
		got := core.FingerprintSQL(sql)
		if len(got) != 1 || got[0].Valid || strings.Contains(got[0].Text, "private_value") {
			t.Fatalf("sensitive value retained: %+v", got)
		}
	}
}

func TestFingerprintPrivacyAcrossPostgresLexicalBoundaries(t *testing.T) {
	for _, sql := range []string{
		"SELECT 1 --x\r, 'start\nprivate_boundary ' -- '\n",
		"SELECT 1 ` 'private_boundary' ` 2",
		"SELECT U&'abc\\' UESCAPE '!', 'private_boundary ' -- '\n",
		"ALTER ROLE alice SET myapp.apikey TO private_boundary",
		"ALTER DATABASE app SET myapp.apikey TO private_boundary",
		"ALTER SYSTEM SET myapp.apikey TO private_boundary",
	} {
		t.Run(sql, func(t *testing.T) {
			for _, shape := range core.FingerprintSQL(sql) {
				if strings.Contains(shape.Text, "private_boundary") {
					t.Fatal("literal/setting value escaped normalization")
				}
			}
		})
	}
}
