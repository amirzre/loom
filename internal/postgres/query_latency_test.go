package postgres

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

func receiveTimedQuery(t *testing.T, c *wireClient) {
	t.Helper()

	for {
		message, err := c.fe.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := message.(*pgproto3.ReadyForQuery); ok {
			return
		}
	}
}

func TestQueryClientReadTimeExcludesIdleAndCapturesPartialFrameDelay(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	wire, err := (&pgproto3.Query{String: "SELECT 1"}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}

	// The first byte starts the request; waiting for the rest is client time.
	if _, err := c.conn.Write(wire[:1]); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if _, err := c.conn.Write(wire[1:]); err != nil {
		t.Fatal(err)
	}

	receiveTimedQuery(t, c)
	qr := <-c.records
	if qr.ClientDuration < 25*time.Millisecond ||
		qr.BackendDuration >= qr.ClientDuration ||
		qr.Duration < qr.ClientDuration {
		t.Fatalf("client wait became database latency: %+v", qr)
	}
}

func TestQueryClientWriteBackpressureIsSeparate(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	c.fe.Send(&pgproto3.Query{String: "SELECT 1"})
	if err := c.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	time.Sleep(30 * time.Millisecond)
	receiveTimedQuery(t, c)

	qr := <-c.records
	if qr.ClientDuration < 25*time.Millisecond ||
		qr.BackendDuration >= qr.ClientDuration ||
		qr.Duration < qr.ClientDuration {
		t.Fatalf("client backpressure became database latency: %+v", qr)
	}
}

func TestIncompleteClientFrameStillProducesTiming(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	wire, err := (&pgproto3.Query{String: "SELECT 1"}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.conn.Write(wire[:2]); err != nil {
		t.Fatal(err)
	}

	time.Sleep(20 * time.Millisecond)
	_ = c.conn.Close()

	select {
	case qr := <-c.records:
		if qr.Err == nil || qr.ClientDuration < 15*time.Millisecond || qr.BackendDuration != 0 {
			t.Fatalf("partial frame lost timing: %+v", qr)
		}
	case <-time.After(time.Second):
		t.Fatal("incomplete request was not observed")
	}
}

// delayedFrameReader simulates an idle wait for the first byte followed by an
// active wait for the rest of the frame.
type delayedFrameReader struct{ first bool }

func (r *delayedFrameReader) Read(p []byte) (int, error) {
	if !r.first {
		r.first = true
		time.Sleep(30 * time.Millisecond)
		p[0] = 'Q'
		return 1, nil
	}

	time.Sleep(10 * time.Millisecond)
	return 0, io.EOF
}

func TestFrameReaderDoesNotChargeIdleFirstByteWait(t *testing.T) {
	reader := &queryReader{source: &delayedFrameReader{}}
	reader.beginFrame()

	buffer := make([]byte, 8)
	if _, err := reader.Read(buffer); err != nil {
		t.Fatal(err)
	}
	if reader.duration != 0 {
		t.Fatal("idle wait charged as client transfer")
	}

	if _, err := reader.Read(buffer); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if reader.duration < 8*time.Millisecond {
		t.Fatal("active frame wait was not measured")
	}
}

func TestExtendedPipelineUsesSuccessiveBackendIntervals(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	for _, name := range []string{"one", "two"} {
		c.fe.Send(&pgproto3.Parse{Name: name, Query: "SELECT delayed"})
		c.fe.Send(&pgproto3.Bind{PreparedStatement: name})
		c.fe.Send(&pgproto3.Execute{})
	}
	c.fe.Send(&pgproto3.Sync{})
	if err := c.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	receiveTimedQuery(t, c)
	first, second := <-c.records, <-c.records
	if first.BackendDuration < 25*time.Millisecond ||
		second.BackendDuration < 25*time.Millisecond ||
		second.BackendDuration > 50*time.Millisecond {
		t.Fatalf("pipeline timings are cumulative: first=%v second=%v",
			first.BackendDuration, second.BackendDuration)
	}
}

func TestPoolTimeoutStillProducesQueryTiming(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	first := pooledClient(t, a)
	second := pooledClient(t, a)

	if err := first.query("BEGIN"); err != nil {
		t.Fatal(err)
	}
	<-first.records

	second.fe.Send(&pgproto3.Query{String: "SELECT 1"})
	if err := second.fe.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := second.fe.Receive(); err != nil {
		t.Fatal(err)
	}

	qr := <-second.records
	if qr.Err == nil ||
		qr.QueueDuration < 900*time.Millisecond ||
		qr.BackendDuration != 0 ||
		qr.ClientDuration < 0 ||
		qr.Duration < qr.QueueDuration {
		t.Fatalf("timeout timing: %+v", qr)
	}
}

func TestSimpleBatchDoesNotDuplicateBackendLatency(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	if err := c.query("SELECT delayed; SELECT fast"); err != nil {
		t.Fatal(err)
	}

	first, second := <-c.records, <-c.records
	if len(first.Fingerprints) != 1 ||
		len(second.Fingerprints) != 1 ||
		first.BackendDuration < 35*time.Millisecond ||
		second.BackendDuration > 20*time.Millisecond {
		t.Fatalf("batch timing: first=%+v second=%+v", first, second)
	}
}

func TestBackendDisconnectStillProducesTiming(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	if err := c.query("SELECT disconnect"); err == nil {
		t.Fatal("expected backend disconnect")
	}

	select {
	case qr := <-c.records:
		if qr.Err == nil || qr.BackendDuration <= 0 {
			t.Fatalf("backend failure timing: %+v", qr)
		}
	case <-time.After(time.Second):
		t.Fatal("backend failure was not observed")
	}
}

func TestDatabaseErrorProducesOneRecord(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	if err := c.query("FAIL"); err == nil {
		t.Fatal("expected backend error")
	}

	qr := <-c.records
	if qr.Err == nil || qr.BackendDuration <= 0 {
		t.Fatalf("failed query timing: %+v", qr)
	}

	select {
	case extra := <-c.records:
		t.Fatalf("duplicate error observation: %+v", extra)
	default:
	}
}

func TestExtendedRequestReadIsNotCountedTwiceInTotal(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	c.fe.Send(&pgproto3.Parse{Query: "SELECT 1"})
	c.fe.Send(&pgproto3.Bind{})
	c.fe.Send(&pgproto3.Execute{})
	if err := c.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	time.Sleep(40 * time.Millisecond)

	c.fe.Send(&pgproto3.Sync{})
	if err := c.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	receiveTimedQuery(t, c)
	qr := <-c.records
	if qr.ClientDuration < 35*time.Millisecond ||
		qr.Duration-qr.ClientDuration > 25*time.Millisecond ||
		qr.Duration < qr.ClientDuration {
		t.Fatalf("request read double counted: %+v", qr)
	}
}

func TestSimpleBatchExcludesSynchronousObserverTime(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)

	first := true
	c := pooledClientObserved(t, a, func(_ core.QueryRecord) {
		if first {
			first = false
			time.Sleep(80 * time.Millisecond)
		}
	})

	if err := c.query("SELECT delayed; SELECT fast"); err != nil {
		t.Fatal(err)
	}

	<-c.records
	second := <-c.records
	if second.BackendDuration > 40*time.Millisecond {
		t.Fatalf("observer charged to backend: %v", second.BackendDuration)
	}
}

func TestSimpleBatchDisconnectAttributesPendingStatement(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	if err := c.query("SELECT 1; SELECT disconnect"); err == nil {
		t.Fatal("expected disconnect")
	}

	first := <-c.records
	if first.Err != nil {
		t.Fatal("completed statement was marked failed")
	}

	select {
	case second := <-c.records:
		if second.Err == nil ||
			second.BackendDuration < 25*time.Millisecond ||
			second.Fingerprints[0].Text != "SELECT disconnect" {
			t.Fatalf("pending failure: %+v", second)
		}
	case <-time.After(time.Second):
		t.Fatal("pending statement failure omitted")
	}
}

func TestReadAheadPartialFrameDisconnectIsObserved(t *testing.T) {
	testReadAheadPartialFrame(t, true)
}

func TestReadAheadPartialFrameCompletionIsTimed(t *testing.T) {
	testReadAheadPartialFrame(t, false)
}

func testReadAheadPartialFrame(t *testing.T, disconnect bool) {
	t.Helper()

	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	first, _ := (&pgproto3.Query{String: "SELECT 1"}).Encode(nil)
	second, _ := (&pgproto3.Query{String: "SELECT 2"}).Encode(nil)

	done := make(chan struct{})
	errs := make(chan error, 1)
	go func() {
		defer close(done)
		_, err := c.conn.Write(append(first, second[:6]...))
		errs <- err
	}()
	defer func() { _ = c.conn.Close(); <-done }()

	receiveTimedQuery(t, c)
	<-done
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	<-c.records

	time.Sleep(30 * time.Millisecond)
	if disconnect {
		_ = c.conn.Close()
	} else {
		if _, err := c.conn.Write(second[6:]); err != nil {
			t.Fatal(err)
		}
		receiveTimedQuery(t, c)
	}

	select {
	case qr := <-c.records:
		if (qr.Err != nil) != disconnect || qr.ClientDuration < 25*time.Millisecond {
			t.Fatalf("partial read-ahead lost timing: %+v", qr)
		}
	case <-time.After(time.Second):
		t.Fatal("partial read-ahead failure omitted")
	}
}

func TestBatchAbortThenDisconnectDoesNotInventSkippedQuery(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	if err := c.query("SELECT 1/0; SELECT 2"); err == nil {
		t.Fatal("expected failure")
	}

	first := <-c.records
	if first.Err == nil {
		t.Fatal("missing database error")
	}

	select {
	case qr := <-c.records:
		t.Fatalf("invented skipped query: %+v", qr)
	default:
	}
}

func TestFailedExecutePreservesPartialRows(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	c.fe.Send(&pgproto3.Parse{Query: "SELECT fail_rows"})
	c.fe.Send(&pgproto3.Bind{})
	c.fe.Send(&pgproto3.Execute{})
	c.fe.Send(&pgproto3.Sync{})
	if err := c.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	receiveTimedQuery(t, c)
	qr := <-c.records
	if qr.Err == nil || qr.RowCount != 1 {
		t.Fatalf("failed Execute lost rows: %+v", qr)
	}
}

func BenchmarkQueryFrameReader(b *testing.B) {
	wire, err := (&pgproto3.Query{String: "SELECT 1"}).Encode(nil)
	if err != nil {
		b.Fatal(err)
	}

	source := bytes.NewReader(wire)
	reader := &queryReader{source: source}
	backend := pgproto3.NewBackend(reader, io.Discard)

	b.ReportAllocs()
	b.SetBytes(int64(len(wire)))
	b.ResetTimer()

	for b.Loop() {
		source.Reset(wire)
		reader.beginFrame()
		if _, err := backend.Receive(); err != nil {
			b.Fatal(err)
		}
	}
}
