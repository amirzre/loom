package core_test

import (
	"testing"

	"github.com/amirzre/loom/internal/core"
)

func BenchmarkFingerprintSQL(b *testing.B) {
	sql := "SELECT id, email FROM users WHERE id = $1 AND active = true /*traceparent='private-context'*/"
	b.ReportAllocs()
	for b.Loop() {
		_ = core.FingerprintSQL(sql)
	}
}
