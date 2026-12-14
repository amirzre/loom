package postgres

import (
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

func TestCacheRequestIdentity(t *testing.T) {
	policy, _ := NewCachePolicy([]string{"public.data"}, nil, nil, nil)
	s := session{
		cfg: AdapterConfig{
			Cache:    &ResultCache{policy: policy},
			User:     "u",
			Database: "d",
		},
		clientEncoding: "UTF8",
		prepared: map[string]parseDef{
			"s": {sql: "SELECT * FROM public.data WHERE id = $1", oids: []uint32{23}},
		},
	}
	s.lease = &core.Session{}

	bind := &pgproto3.Bind{PreparedStatement: "s", Parameters: [][]byte{nil}}
	batch := []pgproto3.FrontendMessage{
		bind,
		&pgproto3.Describe{ObjectType: 'P'},
		&pgproto3.Execute{},
		&pgproto3.Sync{},
	}

	request, ok := s.cacheRequest(batch[0], batch)
	if !ok {
		t.Fatal("prepared dispatch bypassed the cache")
	}

	bind.Parameters[0] = []byte{}
	other, _ := s.cacheRequest(batch[0], batch)
	if request == other {
		t.Fatal("NULL and empty parameters collided")
	}

	if _, ok := s.cacheRequest(batch[0], []pgproto3.FrontendMessage{bind, batch[2], batch[3]}); ok {
		t.Fatal("batch without portal description was eligible")
	}

	withParse := append(
		[]pgproto3.FrontendMessage{&pgproto3.Parse{Name: "s", Query: s.prepared["s"].sql}},
		batch...,
	)
	if _, ok := s.cacheRequest(batch[0], withParse); ok {
		t.Fatal("duplicate named parse was eligible")
	}

	if scopedKey(request, "primary") == scopedKey(request, "replica") {
		t.Fatal("target collision")
	}
}

func TestCacheAdmissionAndCapture(t *testing.T) {
	ctx := t.Context()
	cache := NewResultCache(
		core.NewMemoryCache(time.Hour, 10, 256, 128, nil),
		&CachePolicy{},
		128, 128,
	)
	s := session{cfg: AdapterConfig{Cache: cache}}
	key := [32]byte{1}

	for _, test := range []struct {
		name     string
		messages []pgproto3.BackendMessage
	}{
		{"partial", []pgproto3.BackendMessage{
			&pgproto3.DataRow{Values: [][]byte{[]byte("row")}},
		}},
		{"error", []pgproto3.BackendMessage{&pgproto3.ErrorResponse{}}},
		{"notice", []pgproto3.BackendMessage{&pgproto3.NoticeResponse{}}},
		{"setting", []pgproto3.BackendMessage{&pgproto3.ParameterStatus{}}},
		{"copy", []pgproto3.BackendMessage{&pgproto3.CopyOutResponse{}}},
		{"suspension", []pgproto3.BackendMessage{&pgproto3.PortalSuspended{}}},
		{"oversize", []pgproto3.BackendMessage{
			&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("v")}}},
			&pgproto3.DataRow{Values: [][]byte{make([]byte, 125)}},
		}},
		{"nonidle", []pgproto3.BackendMessage{
			&pgproto3.RowDescription{},
			&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")},
			&pgproto3.ReadyForQuery{TxStatus: 'T'},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s.beginCache(key)
			for _, msg := range test.messages {
				if s.cached == nil {
					break
				}
				s.captureResponse(msg)
			}
			s.endCache(ctx, true)

			if _, ok := cache.cache.Lookup(ctx, scopedKey(key, "")); ok || len(cache.slots) != 0 {
				t.Fatal("partial result admitted or work slot leaked")
			}
		})
	}

	s.beginCache(key)
	other := session{cfg: s.cfg}
	other.beginCache(key)
	if other.cached != nil {
		t.Fatal("overcommitted capture budget")
	}
	s.endCache(ctx, false)
}

func TestCachedReadWhileOnlyBackendPinned(t *testing.T) {
	adapter, wire, _ := pooledFixture(t, 1, 0)
	policy, _ := NewCachePolicy(nil, nil, []string{"SELECT 51"}, nil)
	adapter.cfg.Cache = NewResultCache(
		core.NewMemoryCache(time.Minute, 4, 4096, 1024, nil),
		policy,
		4096, 1024,
	)

	client := pooledClient(t, adapter)
	holder := pooledClient(t, adapter)

	if err := client.query("SELECT 51"); err != nil {
		t.Fatal(err)
	}
	if err := holder.query("BEGIN"); err != nil {
		t.Fatal(err)
	}
	if err := client.query("SELECT 51"); err != nil {
		t.Fatal("hit tried to acquire a held backend:", err)
	}

	wire.mu.Lock()
	defer wire.mu.Unlock()
	count := 0
	for _, sql := range wire.commands {
		if sql == "SELECT 51" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("backend received %d executions, want 1", count)
	}
}

func BenchmarkCacheRequestKey(b *testing.B) {
	policy, _ := NewCachePolicy(nil, nil, []string{"SELECT .*"}, nil)
	s := session{
		cfg:            AdapterConfig{Cache: &ResultCache{policy: policy}},
		lease:          &core.Session{},
		clientEncoding: "UTF8",
	}
	query := &pgproto3.Query{String: "SELECT id FROM public.items WHERE id = 51"}

	for b.Loop() {
		s.cacheRequest(query, nil)
	}
}

func TestCacheKeyVariesByIdentityAndWireShape(t *testing.T) {
	policy, _ := NewCachePolicy(nil, nil, []string{"SELECT .*"}, nil)
	s := session{
		cfg: AdapterConfig{
			Cache:    &ResultCache{policy: policy},
			User:     "u",
			Database: "db",
		},
		lease:          &core.Session{},
		clientEncoding: "UTF8",
	}

	simple := &pgproto3.Query{String: "SELECT 1"}
	first, _ := s.cacheRequest(simple, nil)
	simple.String = "SELECT 2"
	second, _ := s.cacheRequest(simple, nil)
	if first == second {
		t.Fatal("literal collision")
	}

	parse := &pgproto3.Parse{Query: "SELECT $1", ParameterOIDs: []uint32{25}}
	bind := &pgproto3.Bind{
		Parameters:           [][]byte{[]byte("123")},
		ParameterFormatCodes: []int16{0},
		ResultFormatCodes:    []int16{0},
	}
	execute := &pgproto3.Execute{}
	batch := []pgproto3.FrontendMessage{
		parse, bind,
		&pgproto3.Describe{ObjectType: 'P'},
		execute,
		&pgproto3.Sync{},
	}

	seen := make(map[[32]byte]bool)
	for _, change := range []func(){
		func() {},
		func() { s.cfg.User = "another" },
		func() { s.cfg.Database = "other" },
		func() { s.applicationName = "client" },
		func() { parse.ParameterOIDs[0] = 17 },
		func() { bind.ParameterFormatCodes[0] = 1 },
		func() { bind.ResultFormatCodes[0] = 1 },
		func() { bind.Parameters[0] = []byte("124") },
	} {
		change()
		key, ok := s.cacheRequest(parse, batch)
		if !ok || seen[key] {
			t.Fatal("cache key collision")
		}
		seen[key] = true
	}

	execute.MaxRows = 1
	if _, ok := s.cacheRequest(parse, batch); ok {
		t.Fatal("limited portal eligible")
	}
	execute.MaxRows = 0
	batch[4] = &pgproto3.Flush{}
	if _, ok := s.cacheRequest(parse, batch); ok {
		t.Fatal("Flush-terminated chunk eligible")
	}
}
