//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"testing"

	"kong/internal/agentsvc"
)

func TestDriverLifecycleAndSessionDefaults(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	drv := NewDriver(Options{Service: svc})
	if drv.Name() != agentsvc.DriverAntigravity {
		t.Fatalf("Name() = %q, want %q", drv.Name(), agentsvc.DriverAntigravity)
	}
	caps := drv.Capabilities()
	if !caps.SupportsDynamicMCP || !caps.SupportsInSessionModelSwitch {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}

	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:   "sess-agy-1",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeAuto,
		Profile: agentproto.ExecutionProfile{
			Model:  "gemini-2.5-pro",
			Effort: "high",
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	if ps.Driver() != agentproto.DriverACP || ps.ProviderInstanceID() != "acp:antigravity" || !ps.Alive() {
		t.Fatalf("unexpected session defaults: driver=%q inst=%q alive=%t", ps.Driver(), ps.ProviderInstanceID(), ps.Alive())
	}
	if err := ps.SwitchModelInSession(context.Background(), "gemini-2.5-flash", "low", ""); err != nil {
		t.Fatalf("SwitchModelInSession: %v", err)
	}
	if ps.CurrentModel() != "gemini-2.5-flash" || ps.CurrentEffort() != "low" {
		t.Fatalf("unexpected switched model/effort: %q / %q", ps.CurrentModel(), ps.CurrentEffort())
	}
	// The third value is a service tier, never the permission mode.
	if err := ps.SwitchModelInSession(context.Background(), "gemini-2.5-flash", "low", "fast"); err != nil {
		t.Fatalf("SwitchModelInSession with a tier: %v", err)
	}
	if got := ps.(*session).mode; got != agentproto.RuntimeModeAuto {
		t.Fatalf("a service tier changed the permission mode to %q", got)
	}
	if _, err := ps.ForkSession(context.Background(), agentsvc.ProviderForkOptions{}); !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability on ForkSession, got %v", err)
	}
	if err := ps.Close(); err != nil || ps.Alive() {
		t.Fatalf("expected session closed cleanly, err=%v alive=%t", err, ps.Alive())
	}

	limits, err := drv.RuntimeModeLimits(context.Background(), "", "/tmp")
	if err != nil || limits.Driver != agentproto.EngineAntigravity || len(limits.SupportedModes) == 0 {
		t.Fatalf("unexpected RuntimeModeLimits: %+v err=%v", limits, err)
	}

	if err := drv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{}); err == nil {
		t.Fatal("expected OpenSession after Close to fail")
	}
}
