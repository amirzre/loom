package postgres

import (
	"testing"

	"github.com/amirzre/loom/internal/core"
)

func TestConservativeReadClassification(t *testing.T) {
	reads := []string{
		"SELECT 1",
		"SELECT * FROM users WHERE id=$1",
		"select id, name AS label from public.users where id >= 4 AND name = 'x' order by id desc limit 2 offset 1;",
		`SELECT "id" FROM "users" WHERE "id" = 2`,
		"SELECT 'FOR UPDATE; INSERT' -- safe\r",
		"SELECT $$a;b$$",
	}

	for _, sql := range reads {
		if got := Classify(sql); got != core.Read {
			t.Errorf("supported read %q classified as %v", sql, got)
		}
	}

	primary := []string{
		"SELECT * FROM users FOR UPDATE",
		"SELECT nextval('s')",
		"SELECT count(*) FROM users",
		"WITH x AS (DELETE FROM users RETURNING *) SELECT * FROM x",
		"SELECT 1 INTO users",
		"SELECT 1; SELECT 2",
		"SELECT a::customtype FROM users",
		"SELECT (1)",
		"SELECT * FROM x JOIN y ON x.id=y.id",
		"SELECT U&'abc\\' UESCAPE '!', 'secret ' -- '\n",
		"SELECT 1 /*",
		"SELECT x 'literal'",
		"CALL proc()",
		"BEGIN",
		"SELECT * FROM users WHERE customtype 'x' = 1",
	}

	for _, sql := range primary {
		if got := Classify(sql); got == core.Read {
			t.Errorf("unsafe replica eligibility: %q", sql)
		}
	}
}

func TestWritesAreRecognized(t *testing.T) {
	for _, sql := range []string{
		"UPDATE users SET name = 'x'",
		"DELETE FROM users",
		"MERGE INTO users USING staging ON true WHEN MATCHED THEN DO NOTHING",
		"ALTER TABLE t ADD COLUMN c int",
		"DROP TABLE t",
		"TRUNCATE t",
		"GRANT SELECT ON t TO someone",
		"REVOKE SELECT ON t FROM someone",
	} {
		if got := Classify(sql); got != core.Write {
			t.Errorf("%q classified as %v; want write", sql, got)
		}
	}

	// Punctuation outside the recognized grammar stays Unknown, which is still
	// primary-only; it simply is not labeled as a known write.
	for _, sql := range []string{
		"INSERT INTO users VALUES (1)",
		"CREATE TABLE t (id int)",
	} {
		if got := Classify(sql); got == core.Read {
			t.Errorf("%q must not be replica-eligible", sql)
		}
	}
}

func TestClassificationDoesNotFoldUnicodeIntoSQLKeywords(t *testing.T) {
	// The long s (U+017F) uppercases to 'S' under Unicode rules but must not
	// become part of the SELECT keyword.
	if Classify("\u017felect 1") == core.Read {
		t.Fatal("non-ASCII identifier became a SQL keyword")
	}
}

func TestSessionIdentityExpressionsRequirePrimary(t *testing.T) {
	for _, sql := range []string{
		"SELECT CURRENT_USER",
		"SELECT SESSION_USER",
		"SELECT CURRENT_ROLE",
		"SELECT USER",
		"SELECT CURRENT_SCHEMA",
		"SELECT CURRENT_CATALOG",
	} {
		if Classify(sql) != core.Unknown {
			t.Errorf("%q could be routed to a different credential", sql)
		}
	}
}

func FuzzClassify(f *testing.F) {
	for _, seed := range []string{"SELECT 1", "SELECT 'x'", "/*", "SELECT nextval('s')"} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, sql string) {
		class := Classify(sql)
		if class != core.Read && class != core.Unknown && class != core.Write {
			t.Fatal("invalid class")
		}
	})
}

func BenchmarkClassify(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		Classify("SELECT id, name FROM users WHERE id = $1 ORDER BY id LIMIT 10")
	}
}
