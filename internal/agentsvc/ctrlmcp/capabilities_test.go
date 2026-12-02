//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"testing"
)

func TestGatewayCapabilitiesRegistryAndInvoke(t *testing.T) {
	gw, err := NewGateway(Options{DisableHTTP: true})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	all := gw.ListCapabilities(agentproto.CapabilityListRequest{})
	if len(all.Capabilities) != len(BuiltInToolDecls()) {
		t.Fatalf("expected %d built-in capabilities, got %d", len(BuiltInToolDecls()), len(all.Capabilities))
	}

	cliOnly := gw.ListCapabilities(agentproto.CapabilityListRequest{CLIOnly: true})
	for _, capDesc := range cliOnly.Capabilities {
		if !capDesc.CLIExposed {
			t.Fatalf("expected only CLI-exposed capabilities, got %q", capDesc.Name)
		}
		if capDesc.Name == ToolGoalComplete || capDesc.Name == ToolSwarmWait {
			t.Fatalf("MCP-only capability %q should not be CLI-exposed", capDesc.Name)
		}
	}

	devices := gw.ListCapabilities(agentproto.CapabilityListRequest{Domain: "device"})
	if len(devices.Capabilities) != 4 {
		t.Fatalf("expected 4 device capabilities, got %d", len(devices.Capabilities))
	}

	if err := gw.RegisterTool(ToolDecl{
		Name:       "demo_purge",
		Domain:     "demo",
		Action:     "purge",
		Risk:       agentproto.CapabilityRiskConfirm,
		CLIExposed: true,
	}, func(_ context.Context, caller CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	}); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	// Unconfirmed confirm-risk capability must fail closed.
	_, err = gw.InvokeCapability(context.Background(), agentproto.CapabilityInvokeRequest{
		Domain: "demo",
		Action: "purge",
	})
	if !IsConfirmationRequired(err) {
		t.Fatalf("expected confirmation_required error, got %v", err)
	}

	// Confirmed invocation succeeds.
	res, err := gw.InvokeCapability(context.Background(), agentproto.CapabilityInvokeRequest{
		Domain:    "demo",
		Action:    "purge",
		Confirmed: true,
	})
	if err != nil {
		t.Fatalf("confirmed InvokeCapability failed: %v", err)
	}
	if res.Name != "demo_purge" || res.Risk != agentproto.CapabilityRiskConfirm || string(res.Result) != `{"ok":true}` {
		t.Fatalf("unexpected invoke result: %+v", res)
	}

	// MCP-only capability cannot be invoked via CLI capability.invoke.
	_, err = gw.InvokeCapability(context.Background(), agentproto.CapabilityInvokeRequest{
		Name: ToolGoalComplete,
	})
	if !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied for MCP-only tool, got %v", err)
	}
}

func TestGatewaySessionPolicyAndConfirmDelegation(t *testing.T) {
	fullSess := &agentproto.Session{
		ID:          "sess-full",
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		Lineage:     agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
	}
	roSess := &agentproto.Session{
		ID:          "sess-ro",
		RuntimeMode: agentproto.RuntimeModeReadOnly,
		Lineage:     agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
	}
	sessions := map[string]*agentproto.Session{
		fullSess.ID: fullSess,
		roSess.ID:   roSess,
	}

	gw, err := NewGateway(Options{
		DisableHTTP: true,
		SessionLookup: func(id string) (*agentproto.Session, bool) {
			s, ok := sessions[id]
			return s, ok
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	// Cross-session session_update raising a read-only target resolves to confirm risk,
	// while targeting an already full-access target stays write risk.
	var sawPreconfirmed []bool
	_ = gw.SetToolHandler(ToolSessionUpdate, func(ctx context.Context, _ CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		sawPreconfirmed = append(sawPreconfirmed, agentsvc.IsCapabilityPreconfirmed(ctx))
		return json.RawMessage(`{"ok":true}`), nil
	})
	_ = gw.SetToolHandler("session_start", func(_ context.Context, _ CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	})

	// 1. Live session stdio MCP (SessionID != "", Confirmed=false) delegates confirmation to handler instead of failing upfront.
	res, err := gw.InvokeCapability(context.Background(), agentproto.CapabilityInvokeRequest{
		Name:      ToolSessionUpdate,
		SessionID: fullSess.ID,
		Confirmed: false,
		Args:      json.RawMessage(`{"session_id":"sess-ro","runtime_mode":"workspace-write"}`),
	})
	if err != nil || res.Risk != agentproto.CapabilityRiskConfirm || len(sawPreconfirmed) != 1 || sawPreconfirmed[0] {
		t.Fatalf("expected delegated confirm call without preconfirm marker, res=%+v err=%v saw=%v", res, err, sawPreconfirmed)
	}

	// 2. Confirmed CLI invocation carries WithPreconfirmedCapability(ctx).
	res, err = gw.InvokeCapability(context.Background(), agentproto.CapabilityInvokeRequest{
		Name:      ToolSessionUpdate,
		SessionID: fullSess.ID,
		Confirmed: true,
		Args:      json.RawMessage(`{"session_id":"sess-ro","runtime_mode":"full-access"}`),
	})
	if err != nil || len(sawPreconfirmed) != 2 || !sawPreconfirmed[1] {
		t.Fatalf("expected preconfirmed marker on confirmed call, res=%+v err=%v saw=%v", res, err, sawPreconfirmed)
	}

	// 3. Read-only caller can invoke session_update escalation and session_start proposal/offer, but not direct start.
	if _, _, err := gw.AttachSession(roSess); err != nil {
		t.Fatalf("AttachSession ro: %v", err)
	}
	if _, err := gw.CallTool(context.Background(), roSess.ID, ToolSessionUpdate, json.RawMessage(`{"runtime_mode":"workspace-write"}`)); err != nil {
		t.Fatalf("expected read-only mode elevation allowed to reach confirm handler, got %v", err)
	}
	if _, err := gw.CallTool(context.Background(), roSess.ID, "session_start", json.RawMessage(`{"offer":true,"title":"Check later"}`)); err != nil {
		t.Fatalf("expected read-only offer card allowed, got %v", err)
	}
	if _, err := gw.CallTool(context.Background(), roSess.ID, "session_start", json.RawMessage(`{"prompt":"Direct start"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied for direct start in read-only mode, got %v", err)
	}
}
