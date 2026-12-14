package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"io"
	"strings"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

// ResultCache shares one policy and nonblocking capture/replay budget across
// all sessions of an adapter.
type ResultCache struct {
	cache      core.Cache
	policy     *CachePolicy
	entryBytes int
	slots      chan struct{}
}

// NewResultCache binds an opaque result store and policy to one adapter. Each
// active capture or replay reserves an entire entry's working capacity.
func NewResultCache(cache core.Cache, policy *CachePolicy, bytes, entryBytes int) *ResultCache {
	if cache == nil || policy == nil || entryBytes <= 0 || bytes < entryBytes {
		panic("postgres: invalid result cache")
	}

	return &ResultCache{
		cache:      cache,
		policy:     policy,
		entryBytes: entryBytes,
		slots:      make(chan struct{}, min(1024, bytes/entryBytes)),
	}
}

// cacheCycle tracks one request's capture or replay. Only one cycle is active
// per session at a time.
type cacheCycle struct {
	request   [32]byte
	capture   []byte
	replay    *pgproto3.Frontend
	described bool
	columns   int
	completed bool
	idle      bool
}

func writeField(h hash.Hash, b []byte) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(b)))
	h.Write(n[:])
	h.Write(b)
}

// scopedKey binds a request digest to the database target that served it, so
// primary and replica results never mix.
func scopedKey(request [32]byte, target string) [32]byte {
	h := sha256.New()
	h.Write(request[:])
	writeField(h, []byte(target))
	return [32]byte(h.Sum(nil))
}

// cacheRequest derives an opaque cache key for a message (simple query or a
// complete extended-protocol chunk), or reports that the request is ineligible.
func (s *session) cacheRequest(
	first pgproto3.FrontendMessage,
	batch []pgproto3.FrontendMessage,
) (key [32]byte, ok bool) {
	if s.cfg.Cache == nil ||
		s.lease == nil ||
		s.lease.State() != core.TransactionIdle ||
		s.current != nil ||
		s.dirty ||
		s.extendedFailed ||
		s.clientEncoding != "UTF8" {
		return key, false
	}

	var sql string
	h := sha256.New()

	if q, simple := first.(*pgproto3.Query); simple {
		sql = q.String
		h.Write([]byte{1})
	} else {
		// A full portal description travels with cached rows. A bare Execute may
		// refer to a decoder prepared against a newer schema.
		if len(batch) < 4 || len(batch) > 5 {
			return key, false
		}

		i := 0
		var def parseDef
		var name string

		parse, hasParse := batch[0].(*pgproto3.Parse)
		if hasParse {
			i++
			name = parse.Name
			if _, exists := s.prepared[name]; name != "" && exists {
				return key, false
			}
			def = parseDef{parse.Query, parse.ParameterOIDs}
		}
		if len(batch) != i+4 {
			return key, false
		}

		bind, b := batch[i].(*pgproto3.Bind)
		describe, d := batch[i+1].(*pgproto3.Describe)
		execute, e := batch[i+2].(*pgproto3.Execute)
		_, sync := batch[i+3].(*pgproto3.Sync)

		if !b || !d || !e || !sync ||
			describe.ObjectType != 'P' ||
			describe.Name != bind.DestinationPortal ||
			execute.Portal != bind.DestinationPortal ||
			execute.MaxRows != 0 {
			return key, false
		}

		if hasParse {
			if bind.PreparedStatement != name {
				return key, false
			}
			h.Write([]byte{2})
		} else {
			var exists bool
			def, exists = s.prepared[bind.PreparedStatement]
			if !exists {
				return key, false
			}
			h.Write([]byte{3})
		}
		sql = def.sql

		writeField(h, []byte(bind.PreparedStatement))
		writeField(h, []byte(bind.DestinationPortal))

		var n [8]byte
		count := func(v int) {
			h.Write(binary.AppendVarint(nil, int64(v)))
		}

		count(len(def.oids))
		for _, oid := range def.oids {
			binary.BigEndian.PutUint32(n[:4], oid)
			h.Write(n[:4])
		}

		formats := func(v []int16) bool {
			count(len(v))
			for _, format := range v {
				if format != 0 && format != 1 {
					return false
				}
				binary.BigEndian.PutUint16(n[:2], uint16(format))
				h.Write(n[:2])
			}
			return true
		}
		if !formats(bind.ParameterFormatCodes) || !formats(bind.ResultFormatCodes) {
			return key, false
		}

		count(len(bind.Parameters))
		for _, value := range bind.Parameters {
			if value == nil {
				h.Write([]byte{0})
			} else {
				h.Write([]byte{1})
				writeField(h, value)
			}
		}
	}

	if !s.cfg.Cache.policy.allows(sql) {
		return key, false
	}

	shapes := core.FingerprintSQL(sql)
	if len(shapes) != 1 || !shapes[0].Valid {
		return key, false
	}

	for _, field := range []string{
		"loom-pg-result-v1",
		s.cfg.User,
		s.cfg.Database,
		s.clientEncoding,
		s.applicationName,
		shapes[0].Hash,
		sql,
	} {
		writeField(h, []byte(field))
	}

	return [32]byte(h.Sum(nil)), true
}

// beginCache reserves one capture/replay slot for the current request.
func (s *session) beginCache(key [32]byte) {
	select {
	case s.cfg.Cache.slots <- struct{}{}:
		s.cached = &cacheCycle{request: key}
	default:
	}
}

// lookup tries to replay a cached response for the current cycle.
func (s *session) lookup(ctx context.Context) bool {
	if s.cached == nil {
		return false
	}

	data, ok := s.cfg.Cache.cache.Lookup(ctx, scopedKey(s.cached.request, s.target.Name))
	if ok {
		s.cached.replay = pgproto3.NewFrontend(strings.NewReader(data), io.Discard)
		s.cached.replay.SetMaxBodyLen(s.cfg.Cache.entryBytes)
	}
	return ok
}

// endCache either stores a complete idle result or drops the cycle and frees
// its work slot.
func (s *session) endCache(ctx context.Context, store bool) {
	c := s.cached
	if c == nil {
		return
	}

	if store && c.idle && c.completed && c.capture != nil {
		s.cfg.Cache.cache.Store(ctx, scopedKey(c.request, s.target.Name), c.capture)
	}
	s.discardCache()
}

func (s *session) discardCache() {
	s.cached = nil
	<-s.cfg.Cache.slots
}

func (s *session) cacheHit() bool {
	return s.cached != nil && s.cached.replay != nil
}

// receiveResponse reads the next response message from the replay stream or
// the backend, capturing it when a cycle is active.
func (s *session) receiveResponse() (pgproto3.BackendMessage, error) {
	if s.cacheHit() {
		return s.cached.replay.Receive()
	}

	msg, err := s.current.Frontend().Receive()
	if err == nil && s.cached != nil {
		s.captureResponse(msg)
	}
	return msg, err
}

// captureResponse appends one wire message to the capture buffer while it fits
// the entry budget and matches a plain idle SELECT response shape.
func (s *session) captureResponse(msg pgproto3.BackendMessage) {
	c := s.cached

	// Compute wire size before encoding; a single large row must never allocate
	// a cache-sized copy after it has already exceeded the budget.
	size := 5

	switch m := msg.(type) {
	case *pgproto3.ParseComplete, *pgproto3.BindComplete:

	case *pgproto3.RowDescription:
		if c.described {
			s.discardCache()
			return
		}
		c.described = true
		c.columns = len(m.Fields)
		size += 2
		for _, field := range m.Fields {
			size += 19 + len(field.Name)
		}

	case *pgproto3.DataRow:
		if !c.described || c.completed || len(m.Values) != c.columns {
			s.discardCache()
			return
		}
		size += 2
		for _, value := range m.Values {
			size += 4 + len(value)
		}

	case *pgproto3.CommandComplete:
		if !c.described || c.completed || !bytes.HasPrefix(m.CommandTag, []byte("SELECT ")) {
			s.discardCache()
			return
		}
		c.completed = true
		size += len(m.CommandTag) + 1

	case *pgproto3.ReadyForQuery:
		c.idle = m.TxStatus == 'I'
		size++

	default:
		s.discardCache()
		return
	}

	if size > s.cfg.Cache.entryBytes-len(c.capture) {
		s.discardCache()
		return
	}

	if needed := len(c.capture) + size; needed > cap(c.capture) {
		capacity := min(s.cfg.Cache.entryBytes, max(512, needed, 2*cap(c.capture)))
		next := make([]byte, len(c.capture), capacity)
		copy(next, c.capture)
		c.capture = next
	}

	var err error
	if c.capture, err = msg.Encode(c.capture); err != nil {
		s.discardCache()
	}
}
