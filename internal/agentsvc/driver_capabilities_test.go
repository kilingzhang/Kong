//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"testing"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/agentsvc/codex"
)

func TestDefaultServiceRegistersUnifiedCodexAndAntigravityDrivers(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	svc.RegisterDriver(antigravity.NewDriver(antigravity.Options{Service: svc}))

	for _, tc := range []struct {
		engine    string
		wantName  string
		wantSteer bool
	}{
		{engine: agentproto.EngineCodex, wantName: agentproto.DriverCodex, wantSteer: true},
		{engine: agentproto.EngineAntigravity, wantName: agentsvc.DriverAntigravity, wantSteer: false},
	} {
		drv, ok := svc.DriverForEngine(tc.engine)
		if !ok || drv == nil {
			t.Fatalf("DriverForEngine(%q) not registered", tc.engine)
		}
		if drv.Name() != tc.wantName {
			t.Fatalf("DriverForEngine(%q).Name() = %q, want %q", tc.engine, drv.Name(), tc.wantName)
		}
		caps := agentsvc.CapabilitiesForDriver(drv)
		if caps.SupportsNonDestructiveSteer != tc.wantSteer {
			t.Fatalf("engine %q SupportsNonDestructiveSteer = %v, want %v", tc.engine, caps.SupportsNonDestructiveSteer, tc.wantSteer)
		}
		if _, ok := drv.(agentsvc.StatusProvider); !ok {
			t.Fatalf("engine %q driver does not implement StatusProvider", tc.engine)
		}
		if _, ok := drv.(agentsvc.BinaryManagerProvider); !ok {
			t.Fatalf("engine %q driver does not implement BinaryManagerProvider", tc.engine)
		}
		if _, ok := drv.(agentsvc.HistoryProvider); !ok {
			t.Fatalf("engine %q driver does not implement HistoryProvider", tc.engine)
		}
		if _, ok := drv.(agentsvc.HandoffSampler); !ok {
			t.Fatalf("engine %q driver does not implement HandoffSampler", tc.engine)
		}
		if _, ok := drv.(agentsvc.CompactableDriver); !ok {
			t.Fatalf("engine %q driver does not implement CompactableDriver", tc.engine)
		}
		if _, ok := drv.(agentsvc.SessionInterruptDriver); !ok {
			t.Fatalf("engine %q driver does not implement SessionInterruptDriver", tc.engine)
		}
	}

	snap, err := svc.ProviderStatus(context.Background(), agentproto.EngineAntigravity, agentproto.ProviderStatusOptions{})
	if err != nil {
		t.Fatalf("ProviderStatus(antigravity): %v", err)
	}
	if snap.Driver != agentproto.EngineAntigravity {
		t.Fatalf("snap.Driver = %q, want %q", snap.Driver, agentproto.EngineAntigravity)
	}
	if _, ok := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](snap); !ok {
		t.Fatalf("expected AntigravityStatus detail payload, got %s", string(snap.Detail))
	}

	binMap := svc.ProviderBinaryList(context.Background())
	if _, ok := binMap[agentproto.EngineCodex]; !ok {
		t.Fatalf("ProviderBinaryList missing codex entry")
	}
	if _, ok := binMap[agentproto.EngineAntigravity]; !ok {
		t.Fatalf("ProviderBinaryList missing antigravity entry")
	}
}

func TestProviderStatusSnapshotDetailRoundTrip(t *testing.T) {
	codexSnap := agentproto.BuildCodexProviderStatusSnapshot(agentproto.DaemonStatus{
		Running:       true,
		CodexPath:     "/usr/local/bin/codex",
		ServerVersion: "0.170.0",
		Account:       agentproto.AccountStatus{SignedIn: true},
		Models:        []agentproto.ModelOption{{Model: "gpt-5.4", DisplayName: "GPT-5.4"}},
	})
	if !codexSnap.Ready || !codexSnap.Authenticated || len(codexSnap.Models) != 1 {
		t.Fatalf("unexpected codex snapshot: %+v", codexSnap)
	}
	raw, err := json.Marshal(codexSnap)
	if err != nil {
		t.Fatal(err)
	}
	var decoded agentproto.ProviderStatusSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	detail, ok := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](decoded)
	if !ok || detail.CodexPath != "/usr/local/bin/codex" || len(detail.Models) != 1 {
		t.Fatalf("decoded codex detail mismatch: ok=%v detail=%+v", ok, detail)
	}

	claudeSnap := agentproto.BuildClaudeProviderStatusSnapshot("claude:work", agentproto.ClaudeStatus{
		Installed:  true,
		AuthStatus: agentproto.ClaudeAuthStatusAuthenticated,
		Version:    "2.1.0",
	})
	if claudeSnap.Driver != agentproto.EngineClaude || claudeSnap.InstanceID != "claude:work" || !claudeSnap.Ready {
		t.Fatalf("unexpected claude snapshot: %+v", claudeSnap)
	}
	if !codexSnap.HasCapabilities || !codexSnap.Capabilities.SupportsNativeReview || !claudeSnap.HasCapabilities || !claudeSnap.Capabilities.SupportsStopTask {
		t.Fatalf("expected explicit capabilities in provider status snapshots: codex=%+v claude=%+v", codexSnap.Capabilities, claudeSnap.Capabilities)
	}
}
