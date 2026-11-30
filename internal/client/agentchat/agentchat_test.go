package agentchat

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
)

type stubGateway struct {
	hostID string
	calls  []string
}

func (s *stubGateway) CallNode(_ context.Context, nodeID, method string, params any, out any) (uint64, error) {
	raw, _ := json.Marshal(params)
	s.calls = append(s.calls, nodeID+":"+method+":"+string(raw))
	switch method {
	case "agent.session.attach":
		if ptr, ok := out.(*agentproto.HydrateResult); ok {
			*ptr = agentproto.HydrateResult{ActiveTurnID: "t-0"}
		}
	case "agent.turn.start":
		if ptr, ok := out.(*StartTurnResult); ok {
			*ptr = StartTurnResult{TurnID: "t-1"}
		}
	}
	return 1, nil
}

func (s *stubGateway) CallNodeRaw(context.Context, string, string, any) (json.RawMessage, uint64, error) {
	return nil, 0, nil
}
func (s *stubGateway) Bootstrap(context.Context) (kongrpc.BootstrapOutput, error) {
	return kongrpc.BootstrapOutput{}, nil
}
func (s *stubGateway) DialRaw(context.Context) (net.Conn, error) { return nil, nil }
func (s *stubGateway) PrepareExtensionHTTPRequest(*http.Request) {}
func (s *stubGateway) RawClient() *kongrpc.Client                { return nil }
func (s *stubGateway) HostID() string                            { return s.hostID }
func (s *stubGateway) Endpoint() string                          { return "stub://" }
func (s *stubGateway) Connected() bool                           { return true }
func (s *stubGateway) SupportsFeature(string) bool               { return true }
func (s *stubGateway) Close(context.Context) error               { return nil }

func TestProviderCatalogCapabilitiesAndOverrides(t *testing.T) {
	var cat ProviderCatalog
	if !cat.Capabilities("local", agentproto.EngineCodex).SupportsNativeReview {
		t.Fatal("expected codex default capabilities before snapshot")
	}

	cat.ApplyStatusSnapshot("self", agentproto.ProviderStatusSnapshot{
		Driver:          agentproto.EngineFake,
		HasCapabilities: true,
		Capabilities: agentproto.ProviderCapabilities{
			SupportsManualCompact: true,
			SupportsFastMode:      false,
		},
		Models: []agentproto.ModelOption{{
			ID:           "fake-1",
			Model:        "fake-1",
			DisplayName:  "Fake 1",
			IsDefault:    true,
			ServiceTiers: []string{"fast"},
		}},
		SlashCommands: []agentproto.ProviderSlashCommand{{
			Name:        "demo-all",
			Description: "Inspect all components",
		}},
		SupportedRuntimeModes: []string{agentproto.RuntimeModeFullAccess, agentproto.RuntimeModeAuto},
	})

	caps := cat.Capabilities("", agentproto.EngineFake)
	if !caps.SupportsManualCompact || caps.SupportsFastMode || caps.SupportsNativeReview {
		t.Fatalf("expected explicit capabilities override, got %+v", caps)
	}
	if cmds := cat.SlashCommands("local", agentproto.EngineFake); len(cmds) != 1 || cmds[0].Name != "demo-all" {
		t.Fatalf("expected cloned SlashCommands from ProviderCatalog, got %+v", cmds)
	}
	if modes := cat.SupportedRuntimeModes("local", agentproto.EngineFake); len(modes) != 2 || modes[1] != agentproto.RuntimeModeAuto {
		t.Fatalf("expected cloned SupportedRuntimeModes from ProviderCatalog, got %+v", modes)
	}
	if cat.SupportsFast("local", agentproto.EngineFake, "fake-1") {
		t.Fatal("expected SupportsFast to respect driver-level SupportsFastMode=false override")
	}
	mod, ok := cat.FindModel("local", agentproto.EngineFake, "")
	if !ok || mod.Model != "fake-1" {
		t.Fatalf("FindModel default = (%+v, %v), want fake-1", mod, ok)
	}
	mod.ServiceTiers[0] = "default"
	cat.Models("local", agentproto.EngineFake)[0].ServiceTiers[0] = "default"
	cat.SlashCommands("local", agentproto.EngineFake)[0].Name = "changed"
	cat.SupportedRuntimeModes("local", agentproto.EngineFake)[0] = "changed"
	snap, ok := cat.Snapshot("local", agentproto.EngineFake)
	if !ok || snap.Models[0].ServiceTiers[0] != "fast" || snap.SlashCommands[0].Name != "demo-all" || snap.SupportedRuntimeModes[0] != agentproto.RuntimeModeFullAccess {
		t.Fatal("caller mutated the stored provider catalog")
	}
}

func TestGatewayPortDispatch(t *testing.T) {
	gw := &stubGateway{hostID: "host:local"}
	port := NewGatewayPort(gw)

	hyd, _, err := port.AttachSession(context.Background(), "host:local", AttachRequest{
		SessionID: "s1",
		Hydrate:   true,
	})
	if err != nil || hyd.ActiveTurnID != "t-0" {
		t.Fatalf("AttachSession = (%+v, %v)", hyd, err)
	}
	res, _, err := port.StartTurn(context.Background(), "host:remote-1", StartTurnRequest{
		SessionID: "s1",
		Prompt:    "hello",
	})
	if err != nil || res.TurnID != "t-1" {
		t.Fatalf("StartTurn = (%+v, %v)", res, err)
	}
	if err := port.RespondRequest(context.Background(), "host:remote-1", "s1", "req-1", agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatalf("RespondRequest: %v", err)
	}
	if err := port.StopTask(context.Background(), "host:remote-1", agentproto.EngineFake, "@host:remote-1/s1", "bg-1"); err != nil {
		t.Fatalf("StopTask: %v", err)
	}
	if err := port.ExtendTurnStall(context.Background(), "host:remote-1", "s1", 30*time.Minute); err != nil {
		t.Fatalf("ExtendTurnStall: %v", err)
	}
	if len(gw.calls) != 5 ||
		!containsPrefix(gw.calls[0], ":agent.session.attach:") ||
		!containsPrefix(gw.calls[1], "host:remote-1:agent.turn.start:") ||
		!containsPrefix(gw.calls[2], "host:remote-1:agent.request.respond:") ||
		gw.calls[3] != `host:remote-1:provider.task.stop:{"driver":"fake","session_id":"s1","task_id":"bg-1"}` ||
		gw.calls[4] != `host:remote-1:agent.turn.extend_stall:{"duration_seconds":1800,"session_id":"s1"}` {
		t.Fatalf("unexpected gateway calls: %v", gw.calls)
	}
}

func containsPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
