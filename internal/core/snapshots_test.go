package core

import (
	"context"
	"testing"
	"time"
)

func TestHistoryReadDoesNotAcquireWriterLock(t *testing.T) {
	monitor := monitorForTest(t, QueryMonitorConfig{})
	monitor.Observe(baselineRecord("SELECT 1", "primary", time.Millisecond))

	monitor.history.mu.Lock()
	done := make(chan QueryHistory, 1)
	go func() { done <- monitor.Recent(context.Background(), 10) }()

	select {
	case rows := <-done:
		monitor.history.mu.Unlock()
		if len(rows) != 1 {
			t.Fatal("missing history")
		}
	case <-time.After(100 * time.Millisecond):
		monitor.history.mu.Unlock()
		<-done
		t.Fatal("reader waited for history writer lock")
	}
}

func TestPoolSnapshotDoesNotAcquireStateLock(t *testing.T) {
	pool := NewPool(
		timedDialer{&timedBackend{}},
		PoolConfig{MaxSize: 2},
		lifecycleLogger(),
	)
	defer func() { _ = pool.Close() }()

	backend, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	pool.mu.Lock()
	snapshot := pool.Snapshot()
	pool.mu.Unlock()

	if snapshot.MaxSize != 2 ||
		snapshot.InUse != 1 ||
		snapshot.Established != 1 ||
		snapshot.Idle != 0 {
		t.Fatalf("snapshot: %+v", snapshot)
	}

	pool.Release(backend, nil)
	if pool.Snapshot().Idle != 1 {
		t.Fatal("release not published")
	}

	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	if !pool.Snapshot().Closed || pool.Snapshot().Established != 0 {
		t.Fatal("close not published")
	}
}

func TestServerInitialSnapshot(t *testing.T) {
	server := NewServer(ServerConfig{}, lifecycleLogger())
	snapshot := server.Snapshot()

	if snapshot.Running || snapshot.ActiveClients != 0 || snapshot.UptimeSeconds < 0 {
		t.Fatalf("snapshot: %+v", snapshot)
	}
}
