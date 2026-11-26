//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDefaultServiceRegistersUnifiedCodexAndAntigravityDrivers(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	for _, tc := range []struct {
		engine   string
		wantName string
		wantSteer bool
	}{
		{engine: EngineCodex, wantName: DriverCodex, wantSteer: true},
		{engine: EngineAntigravity, wantName: DriverAntigravity, wantSteer: false},
	} {
		drv, ok := svc.DriverForEngine(tc.engine)
		if !ok || drv == nil {
			t.Fatalf("DriverForEngine(%q) not registered", tc.engine)
		}
		if drv.Name() != tc.wantName {
			t.Fatalf("DriverForEngine(%q).Name() = %q, want %q", tc.engine, drv.Name(), tc.wantName)
		}
		caps := CapabilitiesForDriver(drv)
		if caps.SupportsNonDestructiveSteer != tc.wantSteer {
			t.Fatalf("engine %q SupportsNonDestructiveSteer = %v, want %v", tc.engine, caps.SupportsNonDestructiveSteer, tc.wantSteer)
		}
		if _, ok := drv.(StatusProvider); !ok {
			t.Fatalf("engine %q driver does not implement StatusProvider", tc.engine)
		}
		if _, ok := drv.(BinaryManagerProvider); !ok {
			t.Fatalf("engine %q driver does not implement BinaryManagerProvider", tc.engine)
		}
		if _, ok := drv.(HistoryProvider); !ok {
			t.Fatalf("engine %q driver does not implement HistoryProvider", tc.engine)
		}
		if _, ok := drv.(HandoffSampler); !ok {
			t.Fatalf("engine %q driver does not implement HandoffSampler", tc.engine)
		}
		if _, ok := drv.(CompactableDriver); !ok {
			t.Fatalf("engine %q driver does not implement CompactableDriver", tc.engine)
		}
		if _, ok := drv.(SessionInterruptDriver); !ok {
			t.Fatalf("engine %q driver does not implement SessionInterruptDriver", tc.engine)
		}
	}

	snap, err := svc.ProviderStatus(context.Background(), EngineAntigravity, ProviderStatusOptions{})
	if err != nil {
		t.Fatalf("ProviderStatus(antigravity): %v", err)
	}
	if snap.Driver != EngineAntigravity {
		t.Fatalf("snap.Driver = %q, want %q", snap.Driver, EngineAntigravity)
	}
	if _, ok := DecodeProviderStatusDetail[AntigravityStatus](snap); !ok {
		t.Fatalf("expected AntigravityStatus detail payload, got %s", string(snap.Detail))
	}

	binMap := svc.ProviderBinaryList(context.Background())
	if _, ok := binMap[EngineCodex]; !ok {
		t.Fatalf("ProviderBinaryList missing codex entry")
	}
	if _, ok := binMap[EngineAntigravity]; !ok {
		t.Fatalf("ProviderBinaryList missing antigravity entry")
	}
}

func TestProviderStatusSnapshotDetailRoundTrip(t *testing.T) {
	codexSnap := BuildCodexProviderStatusSnapshot(DaemonStatus{
		Running:       true,
		CodexPath:     "/usr/local/bin/codex",
		ServerVersion: "0.170.0",
		Account:       AccountStatus{SignedIn: true},
		Models:        []ModelOption{{Model: "gpt-5.4", DisplayName: "GPT-5.4"}},
	})
	if !codexSnap.Ready || !codexSnap.Authenticated || len(codexSnap.Models) != 1 {
		t.Fatalf("unexpected codex snapshot: %+v", codexSnap)
	}
	raw, err := json.Marshal(codexSnap)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ProviderStatusSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	detail, ok := DecodeProviderStatusDetail[DaemonStatus](decoded)
	if !ok || detail.CodexPath != "/usr/local/bin/codex" || len(detail.Models) != 1 {
		t.Fatalf("decoded codex detail mismatch: ok=%v detail=%+v", ok, detail)
	}

	claudeSnap := BuildClaudeProviderStatusSnapshot("claude:work", ClaudeStatus{
		Installed:  true,
		AuthStatus: ClaudeAuthStatusAuthenticated,
		Version:    "2.1.0",
	})
	if claudeSnap.Driver != EngineClaude || claudeSnap.InstanceID != "claude:work" || !claudeSnap.Ready {
		t.Fatalf("unexpected claude snapshot: %+v", claudeSnap)
	}
}
