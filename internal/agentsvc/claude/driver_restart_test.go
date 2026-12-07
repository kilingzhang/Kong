package claude

import (
	"context"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestClaudeRestartRuntimeDefersWhenBusyAndForcesOnDemand(t *testing.T) {
	fp := newAlignmentFakeProc()
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()
	ctx := context.Background()

	if restarted, deferred := drv.RestartRuntime(false); restarted || deferred {
		t.Fatalf("no session: RestartRuntime = (%v, %v), want (false, false)", restarted, deferred)
	}

	ps, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "sess-restart-1",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent:     func(agentproto.SessionEvent) {},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	cs := ps.(*Session)

	if restarted, deferred := drv.RestartRuntime(false); !restarted || deferred {
		t.Fatalf("idle: RestartRuntime = (%v, %v), want (true, false)", restarted, deferred)
	}
	cs.mu.Lock()
	procGone := cs.proc == nil
	cs.mu.Unlock()
	if !procGone {
		t.Fatal("idle restart must close the warm process")
	}

	if _, err := cs.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "hello"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	if restarted, deferred := drv.RestartRuntime(false); restarted || !deferred {
		t.Fatalf("busy without force: RestartRuntime = (%v, %v), want (false, true)", restarted, deferred)
	}
	cs.mu.Lock()
	kept := cs.proc != nil
	cs.mu.Unlock()
	if !kept {
		t.Fatal("deferred restart must keep the busy process")
	}

	if restarted, deferred := drv.RestartRuntime(true); !restarted || deferred {
		t.Fatalf("busy with force: RestartRuntime = (%v, %v), want (true, false)", restarted, deferred)
	}
	cs.mu.Lock()
	procGone = cs.proc == nil
	cs.mu.Unlock()
	if !procGone {
		t.Fatal("forced restart must close the busy process")
	}
}
