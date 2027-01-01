package postgres

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

// routedFixture builds an adapter with one primary pool and one replica pool,
// both backed by the wire-level fake server.
func routedFixture(t *testing.T, eventual bool) (*Adapter, *core.Pool, *core.Pool) {
	t.Helper()

	adapter, _, primary := pooledFixture(t, 2, 0)
	_, _, replica := pooledFixture(t, 2, 0)

	router, err := core.NewRouter(core.RouterConfig{
		Targets: []core.Target{
			{Name: "main", Role: core.Primary, Pool: primary},
			{Name: "read1", Role: core.Replica, Pool: replica},
		},
		EventualReads: eventual,
	})
	if err != nil {
		t.Fatal(err)
	}

	adapter.cfg.Router = router
	return adapter, primary, replica
}

func TestRoutingSimpleReadWriteAndSticky(t *testing.T) {
	adapter, primary, replica := routedFixture(t, false)
	client := pooledClient(t, adapter)

	if err := client.query("SELECT 1"); err != nil {
		t.Fatal(err)
	}
	record := <-client.records
	if record.Backend != "read1" || replica.Snapshot().Idle != 1 {
		t.Fatalf("read not routed to the replica: %+v", record)
	}

	if err := client.query("INSERT INTO users VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if record = <-client.records; record.Backend != "main" {
		t.Fatalf("write not routed to the primary: %+v", record)
	}

	if err := client.query("SELECT 2"); err != nil {
		t.Fatal(err)
	}
	record = <-client.records
	if record.Backend != "main" || primary.Snapshot().Idle != 1 {
		t.Fatalf("read after write was not sticky: %+v", record)
	}
}

func TestRoutingPolicyChangeAppliesToExistingSession(t *testing.T) {
	adapter, _, _ := routedFixture(t, false)
	client := pooledClient(t, adapter)

	if err := client.query("INSERT INTO users VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	<-client.records

	if err := client.query("SELECT 1"); err != nil {
		t.Fatal(err)
	}
	if record := <-client.records; record.Backend != "main" {
		t.Fatalf("read after write was not sticky: %+v", record)
	}

	adapter.cfg.Router.SetPolicy(false, true)
	if err := client.query("SELECT 2"); err != nil {
		t.Fatal(err)
	}
	if record := <-client.records; record.Backend != "read1" {
		t.Fatalf("eventual policy was not applied live: %+v", record)
	}

	adapter.cfg.Router.SetPolicy(false, false)
	if err := client.query("SELECT 3"); err != nil {
		t.Fatal(err)
	}
	if record := <-client.records; record.Backend != "main" {
		t.Fatalf("sticky policy was not restored live: %+v", record)
	}
}

func TestRoutingCompleteExtendedChunkAndMixedBatch(t *testing.T) {
	adapter, _, _ := routedFixture(t, true)
	client := pooledClient(t, adapter)

	for _, sql := range []string{"SELECT 1", "INSERT INTO users VALUES (1)"} {
		client.fe.Send(&pgproto3.Parse{Query: sql})
		client.fe.Send(&pgproto3.Bind{})
		client.fe.Send(&pgproto3.Execute{})
	}
	client.fe.Send(&pgproto3.Sync{})
	if err := client.fe.Flush(); err != nil {
		t.Fatal(err)
	}
	receiveTimedQuery(t, client)

	for range 2 {
		if record := <-client.records; record.Backend != "main" {
			t.Fatalf("mixed chunk reached a replica: %+v", record)
		}
	}

	client.fe.Send(&pgproto3.Parse{Query: "SELECT 2"})
	client.fe.Send(&pgproto3.Bind{})
	client.fe.Send(&pgproto3.Execute{})
	client.fe.Send(&pgproto3.Sync{})
	if err := client.fe.Flush(); err != nil {
		t.Fatal(err)
	}
	receiveTimedQuery(t, client)

	if record := <-client.records; record.Backend != "read1" {
		t.Fatalf("complete read chunk was not routed: %+v", record)
	}
}

func TestRoutingPinningWins(t *testing.T) {
	adapter, _, _ := routedFixture(t, true)
	client := pooledClient(t, adapter)

	for _, sql := range []string{"BEGIN", "SELECT 1", "ROLLBACK"} {
		if err := client.query(sql); err != nil {
			t.Fatal(err)
		}
		if record := <-client.records; record.Backend != "main" {
			t.Fatalf("transaction migrated off the primary: %+v", record)
		}
	}

	if err := client.query("SELECT 2"); err != nil {
		t.Fatal(err)
	}
	if record := <-client.records; record.Backend != "read1" {
		t.Fatalf("idle read did not return to the replica: %+v", record)
	}
}

func TestRoutingDispatchDelayCountedOnce(t *testing.T) {
	adapter, _, _ := routedFixture(t, true)
	client := pooledClient(t, adapter)

	client.fe.Send(&pgproto3.Parse{Query: "SELECT 7"})
	if err := client.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	// The delay belongs to one chunk boundary, not to both statements.
	time.Sleep(80 * time.Millisecond)

	client.fe.Send(&pgproto3.Bind{})
	client.fe.Send(&pgproto3.Execute{})
	client.fe.Send(&pgproto3.Sync{})
	if err := client.fe.Flush(); err != nil {
		t.Fatal(err)
	}
	receiveTimedQuery(t, client)

	record := <-client.records
	if record.Duration-record.ClientDuration > 50*time.Millisecond {
		t.Fatalf("client wait counted twice: duration %s, client %s",
			record.Duration, record.ClientDuration)
	}
}

func TestRoutingPreparedReplayHasAdmissionDeadline(t *testing.T) {
	adapter, _, _ := routedFixture(t, true)
	adapter.cfg.DialTimeout = 25 * time.Millisecond

	stalled := parseDef{sql: "STALL_PARSE"}
	s := &session{
		cfg:              adapter.cfg,
		log:              adapter.log,
		prepared:         map[string]parseDef{"stalled": stalled},
		requiredPrepared: map[string]parseDef{"stalled": stalled},
		dispatchClass:    core.Read,
	}
	s.lease = core.NewSession(adapter.cfg.Pool, core.SessionConfig{}, adapter.log)
	s.lease.Authenticate()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	defer s.lease.Close(context.Background(), errors.New("test complete"))

	started := time.Now()
	if _, _, err := s.acquireWithTiming(ctx); err == nil {
		t.Fatal("stalled prepared replay succeeded")
	}
	if elapsed := time.Since(started); elapsed > 150*time.Millisecond {
		t.Fatalf("prepared replay exceeded its admission budget: %s", elapsed)
	}
}

func TestRoutingCapacityWaitUsesPoolBudget(t *testing.T) {
	adapter, _, replica := routedFixture(t, true)
	adapter.cfg.DialTimeout = 60 * time.Millisecond
	client := pooledClient(t, adapter)

	first, err := replica.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := replica.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		time.Sleep(120 * time.Millisecond)
		replica.Release(first, nil)
		replica.Release(second, nil)
	}()

	if err := client.query("SELECT 1"); err != nil {
		t.Fatalf("dial timeout replaced the pool wait budget: %v", err)
	}
}

func TestRoutingRejectHasExplicitWireError(t *testing.T) {
	adapter, _, _ := routedFixture(t, true)

	router, err := core.NewRouter(core.RouterConfig{
		Targets:           adapter.cfg.Router.Targets(),
		RejectUnavailable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	router.SetAvailable("read1", false)
	adapter.cfg.Router = router

	client := pooledClient(t, adapter)
	client.fe.Send(&pgproto3.Query{String: "SELECT 1"})
	if err := client.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	msg, err := client.fe.Receive()
	if err != nil {
		t.Fatal(err)
	}
	response, ok := msg.(*pgproto3.ErrorResponse)
	if !ok || response.Code != "08006" || response.Message != "no healthy replica available" {
		t.Fatalf("unclear rejection: %+v", msg)
	}

	record := <-client.records
	if record.Pool != "main" || record.Backend != "" {
		t.Fatalf("rejection identity invalid or falsely executed: pool=%q backend=%q",
			record.Pool, record.Backend)
	}
}

// encodingDialer rewrites the replica's reported client encoding.
type encodingDialer struct{ core.BackendDialer }

func (d encodingDialer) Dial(ctx context.Context) (core.Backend, error) {
	backend, err := d.BackendDialer.Dial(ctx)
	if err == nil {
		backend.(*BackendConn).parameterStatuses["client_encoding"] = "LATIN1"
	}
	return backend, err
}

func TestRoutingRejectsMismatchedReplicaEncoding(t *testing.T) {
	adapter, _, _ := routedFixture(t, true)

	wire := &wirePool{}
	latin := core.NewPool(encodingDialer{wire}, core.PoolConfig{Name: "latin"}, adapter.log)
	defer func() {
		_ = latin.Close()
		wire.workers.Wait()
	}()

	router, err := core.NewRouter(core.RouterConfig{Targets: []core.Target{
		{Name: "main", Role: core.Primary, Pool: adapter.cfg.Pool},
		{Name: "latin", Role: core.Replica, Pool: latin},
	}})
	if err != nil {
		t.Fatal(err)
	}
	adapter.cfg.Router = router

	s := &session{
		cfg:            adapter.cfg,
		log:            adapter.log,
		clientEncoding: "UTF8",
		dispatchClass:  core.Read,
	}
	s.lease = core.NewSession(adapter.cfg.Pool, core.SessionConfig{}, adapter.log)
	s.lease.Authenticate()
	defer s.lease.Close(context.Background(), errors.New("test complete"))

	if _, _, err := s.acquireWithTiming(context.Background()); err == nil {
		t.Fatal("incompatible replica encoding accepted")
	}
}

// policyFlipContext flips the routing policy the first time a decision observes
// its context. A consistent admission must keep the policy it captured.
type policyFlipContext struct {
	context.Context
	router *core.Router
	once   sync.Once
}

func (c *policyFlipContext) Err() error {
	c.once.Do(func() { c.router.SetPolicy(true, false) })
	return nil
}

func TestRoutingAdmissionKeepsPolicySnapshot(t *testing.T) {
	adapter, _, _ := routedFixture(t, true)
	adapter.cfg.Router.SetPolicy(false, true)
	adapter.cfg.Router.SetAvailable("read1", false)

	s := &session{
		cfg:           adapter.cfg,
		log:           adapter.log,
		wrote:         true,
		dispatchClass: core.Read,
	}
	s.lease = core.NewSession(adapter.cfg.Pool, core.SessionConfig{}, adapter.log)
	s.lease.Authenticate()
	defer s.lease.Close(context.Background(), nil)

	ctx := &policyFlipContext{Context: context.Background(), router: adapter.cfg.Router}
	backend, _, err := s.acquireWithTiming(ctx)
	if err != nil {
		t.Fatal("mixed routing policy rejected the client", err)
	}
	if backend == nil || s.target.Name != "main" {
		t.Fatal("written session did not use the primary")
	}
}
