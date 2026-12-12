package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/core"
	"github.com/amirzre/loom/internal/logging"
)

// unusedDialer satisfies pool construction without ever connecting.
type unusedDialer struct{}

func (unusedDialer) Dial(context.Context) (core.Backend, error) {
	return nil, errors.New("unused")
}

func TestPoolsReportRolesAndAvailability(t *testing.T) {
	logger := logging.New(logging.Config{Level: "error"})

	primary := core.NewPool(unusedDialer{}, core.PoolConfig{Name: "main"}, logger)
	replica := core.NewPool(unusedDialer{}, core.PoolConfig{Name: "read1"}, logger)
	t.Cleanup(func() {
		_ = primary.Close()
		_ = replica.Close()
	})

	router, err := core.NewRouter(core.RouterConfig{Targets: []core.Target{
		{Name: "main", Role: core.Primary, Pool: primary},
		{Name: "read1", Role: core.Replica, Pool: replica},
	}})
	if err != nil {
		t.Fatal(err)
	}
	router.SetAvailable("read1", false)

	handler, err := New(Config{Router: router, Auth: testAuth{}}, logger)
	if err != nil {
		t.Fatal(err)
	}

	recorder := serve(t, handler, http.MethodGet, "/api/v1/pools", "test-token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("pools: %d %s", recorder.Code, recorder.Body.String())
	}

	var rows []struct {
		Name      string `json:"name"`
		Role      string `json:"role"`
		Available bool   `json:"available"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d pool rows", len(rows))
	}
	if rows[0].Name != "main" || rows[0].Role != "primary" || !rows[0].Available {
		t.Fatalf("primary row: %+v", rows[0])
	}
	if rows[1].Name != "read1" || rows[1].Role != "replica" || rows[1].Available {
		t.Fatalf("replica row: %+v", rows[1])
	}
	if !strings.Contains(recorder.Body.String(), `"recovery_successes":0`) {
		t.Fatalf("health snapshot missing from pools: %s", recorder.Body.String())
	}

	status := serve(t, handler, http.MethodGet, "/api/v1/status", "test-token")
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"pooling_enabled":true`) {
		t.Fatalf("status with router: %d %s", status.Code, status.Body.String())
	}
}
