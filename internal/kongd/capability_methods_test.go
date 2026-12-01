//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
	"testing"
)

func TestCapabilityListAndInvokeRPC(t *testing.T) {
	gw, err := ctrlmcp.NewGateway(ctrlmcp.Options{DisableHTTP: true})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	srv := &Server{
		goMethods: make(map[string]goMethodEntry),
		sched:     &SchedulingRuntime{Gateway: gw},
	}
	srv.registerCapabilityMethods()

	local := kongproto.Principal{Transport: "internal"}

	resAny, apiErr := srv.goMethods["capability.list"].handler(context.Background(), local, json.RawMessage(`{"cli_only":true}`))
	if apiErr != nil {
		t.Fatalf("capability.list failed: %v", apiErr)
	}
	list, ok := resAny.(agentproto.CapabilityListResult)
	if !ok || len(list.Capabilities) == 0 {
		t.Fatalf("expected non-empty CapabilityListResult, got %#v", resAny)
	}

	if _, apiErr := srv.goMethods["capability.list"].handler(context.Background(), kongproto.Principal{}, nil); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("expected 403 for unauthenticated principal, got %+v", apiErr)
	}

	if _, apiErr := srv.goMethods["capability.invoke"].handler(context.Background(), local, json.RawMessage(`{"name":"nonexistent_cap"}`)); apiErr == nil || apiErr.Status != 404 {
		t.Fatalf("expected 404 for unknown capability, got %+v", apiErr)
	}
}
