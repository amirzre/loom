package postgres

import (
	"fmt"
	"io"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

// collectDispatch buffers one complete extended-protocol chunk, from the first
// message through the terminating Flush or Sync. No backend is acquired until
// every statement in the chunk has been classified, because a mixed chunk must
// run entirely on the primary.
//
// It also records which named prepared statements the chunk needs so a lease
// on another target can be prepared before the chunk is sent.
func (s *session) collectDispatch(
	first pgproto3.FrontendMessage,
) (messages []pgproto3.FrontendMessage, sync bool, class core.QueryClass, err error) {
	msg := first
	total := 0
	class = core.Read

	s.requiredPrepared = make(map[string]parseDef)
	defined := make(map[string]bool)

	require := func(name string) {
		if defined[name] {
			return
		}
		if def, ok := s.prepared[name]; ok {
			s.requiredPrepared[name] = def
		}
	}

	for {
		wire, err := msg.Encode(nil)
		if err != nil {
			return nil, false, core.Unknown, fmt.Errorf("postgres: encode dispatch: %w", err)
		}

		total += len(wire)
		if total > s.cfg.MaxMessageSize || len(messages) >= 1024 {
			return nil, false, core.Unknown, fmt.Errorf("postgres: dispatch limit exceeded")
		}

		copied, err := decodeDispatch(wire)
		if err != nil {
			return nil, false, core.Unknown, err
		}

		switch m := copied.(type) {
		case *pgproto3.Parse:
			if m.Name != "" {
				require(m.Name)
			}
			defined[m.Name] = true
		case *pgproto3.Bind:
			require(m.PreparedStatement)
		case *pgproto3.Describe:
			if m.ObjectType == 'S' {
				require(m.Name)
			}
		case *pgproto3.Close:
			if m.ObjectType == 'S' {
				require(m.Name)
			}
		}

		if err := s.trackOperation(copied); err != nil {
			return nil, false, core.Unknown, err
		}
		messages = append(messages, copied)

		switch copied.(type) {
		case *pgproto3.Sync:
			// A chunk with no executable statement is not a proven read.
			if len(s.pending) == 0 {
				class = core.Unknown
			}
			for _, op := range s.pending {
				c := Classify(op.sql)
				if c == core.Read {
					continue
				}
				class = core.Unknown
				if c == core.Write {
					class = core.Write
				}
				break
			}
			return messages, true, class, nil

		case *pgproto3.Flush:
			// A flushed chunk has no Sync boundary yet, so it cannot be proven
			// complete for routing purposes.
			return messages, false, core.Unknown, nil
		}

		_ = s.clientConn.SetReadDeadline(time.Now().Add(s.cfg.DialTimeout))
		start := time.Now()
		before := s.clientReader.duration
		s.clientReader.beginFrame()
		msg, err = s.clientBackend.Receive()
		s.clientReader.duration = before + time.Since(start)
		_ = s.clientConn.SetReadDeadline(time.Time{})

		if err != nil {
			return nil, false, core.Unknown, fmt.Errorf("postgres: dispatch receive: %w", err)
		}
		if _, ok := msg.(*pgproto3.Terminate); ok {
			return nil, false, core.Unknown, io.EOF
		}
	}
}

// decodeDispatch decodes one buffered wire message. Only the extended-protocol
// message types a client may send mid-chunk are accepted.
func decodeDispatch(wire []byte) (pgproto3.FrontendMessage, error) {
	var message pgproto3.FrontendMessage

	switch wire[0] {
	case 'P':
		message = &pgproto3.Parse{}
	case 'B':
		message = &pgproto3.Bind{}
	case 'E':
		message = &pgproto3.Execute{}
	case 'D':
		message = &pgproto3.Describe{}
	case 'C':
		message = &pgproto3.Close{}
	case 'S':
		message = &pgproto3.Sync{}
	case 'H':
		message = &pgproto3.Flush{}
	default:
		return nil, fmt.Errorf("postgres: unsupported dispatch message")
	}

	if err := message.Decode(wire[5:]); err != nil {
		return nil, fmt.Errorf("postgres: decode dispatch: %w", err)
	}
	return message, nil
}
