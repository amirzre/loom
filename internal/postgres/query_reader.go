package postgres

import (
	"encoding/binary"
	"io"
	"time"
)

// queryReader is owned by the session receive goroutine. It limits reads to
// protocol frame boundaries so pgproto3 cannot hide a partial next frame in its
// read-ahead buffer.
//
// Waiting for a frame's first byte is session idle. Waiting for the header or
// body after that first byte is client transfer. The wrapped Conn owns
// cancellation and deadlines.
type queryReader struct {
	source     io.Reader
	startup    bool
	active     bool
	duration   time.Duration
	header     [5]byte
	headerUsed int
	bodyLeft   int64
}

// beginFrame marks the previous frame complete before the next receive.
func (r *queryReader) beginFrame() {
	r.active = false
}

// Read implements [io.Reader] while classifying idle and transfer time.
func (r *queryReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	headerSize := 5
	if r.startup {
		headerSize = 4
	}

	limit := len(p)
	first := r.headerUsed == 0 && r.bodyLeft == 0
	body := r.bodyLeft > 0

	switch {
	case body:
		if int64(limit) > r.bodyLeft {
			limit = int(r.bodyLeft)
		}
	case first:
		// Read only the first byte now; the rest of the frame is client transfer.
		limit = 1
	default:
		limit = min(limit, headerSize-r.headerUsed)
	}

	start := time.Now()
	n, err := r.source.Read(p[:limit])
	if !first {
		r.duration += time.Since(start)
	}

	if n > 0 {
		r.active = true

		if body {
			r.bodyLeft -= int64(n)
		} else {
			copy(r.header[r.headerUsed:], p[:n])
			r.headerUsed += n

			if r.headerUsed == headerSize {
				offset := 1
				if r.startup {
					offset = 0
				}
				length := binary.BigEndian.Uint32(r.header[offset:headerSize])
				if length >= 4 {
					r.bodyLeft = int64(length) - 4
				}
			}
		}

		if r.headerUsed == headerSize && r.bodyLeft == 0 {
			r.headerUsed = 0
		}
	}

	return n, err
}
