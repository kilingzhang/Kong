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

func TestSessionTargetsEnrichedHardwareAndResources(t *testing.T) {
	srv, _, _ := newTestSchedulingServer(t, newScriptedMockDriver(agentproto.DriverCodex, nil), nil, nil)
	srv.hostID = "host-local"
	dir := t.TempDir()
	raw, err := srv.handleSessionTargetsCapability(context.Background(), dir)
	if err != nil {
		t.Fatalf("handleSessionTargetsCapability: %v", err)
	}
	var out struct {
		Targets []sessionTargetInfo `json:"targets"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Targets) != 1 {
		t.Fatalf("unexpected targets output: %s (%v)", string(raw), err)
	}
	if !out.Targets[0].Local || out.Targets[0].ProjectAccessible == nil || !*out.Targets[0].ProjectAccessible {
		t.Fatalf("expected local target with accessible project dir, got %+v", out.Targets[0])
	}
}

func TestDispatchRegisteredAgentProposalRPCs(t *testing.T) {
	srv := &Server{
		goMethods: make(map[string]goMethodEntry),
	}
	srv.registerSessionProposalRPCs()

	local := kongproto.Principal{Transport: "internal"}
	cc := newTestConn("local", local, nil).cl
	for _, method := range []string{"agent.session.start_proposal", "agent.session.dismiss_proposal"} {
		_, apiErr := srv.dispatchMethod(context.Background(), cc, local, method, json.RawMessage(`{"proposal_id":"prop-missing"}`))
		if apiErr == nil {
			t.Fatalf("%s unexpectedly succeeded without agent service", method)
		}
		// Must reach the registered Go handler (503 unavailable) rather than being
		// swallowed by the legacy "agent." prefix router with 404 method_not_found.
		if apiErr.Code == kongproto.ErrCodeMethodNotFound {
			t.Fatalf("%s was shadowed by agent.* prefix dispatch: %+v", method, apiErr)
		}
	}
}
