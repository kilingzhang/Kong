//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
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
