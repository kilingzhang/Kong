package aiprovider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestSystemOneBestEffortDoesNotOpenCircuit(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	now := time.Unix(1_700_000_000, 0)
	drv, err := NewSystemOneProvider(SystemOneDriverConfig{
		Endpoint:        srv.URL,
		Model:           kongproto.DefaultSystemOneModel,
		Timeout:         time.Second,
		CircuitCooldown: 5 * time.Minute,
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	req := NoulRequest{
		State:     "probe",
		Questions: map[string]NoulQuestion{"q1": {Type: "noul"}},
	}
	if _, err := drv.EvaluateNoulBestEffort(context.Background(), req); err == nil {
		t.Fatal("expected best-effort request to fail")
	}
	if !drv.CanEvaluate(now) {
		t.Fatal("best-effort failure must keep the shared circuit closed")
	}
	if _, err := drv.EvaluateNoul(context.Background(), req); err == nil {
		t.Fatal("expected normal request to fail")
	}
	if drv.CanEvaluate(now) {
		t.Fatal("normal failure must open the shared circuit")
	}
}
