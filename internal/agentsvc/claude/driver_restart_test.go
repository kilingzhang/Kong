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

func TestClaudeForcedRestartDefersWhileServiceListenerExists(t *testing.T) {
	for _, state := range []agentsvc.ServiceProbeState{agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown} {
		t.Run(serviceProbeStateName(state), func(t *testing.T) {
			fp := newAlignmentFakeProc()
			drv := NewDriver(Options{
				ExecutablePath: "/fake/claude",
				ProcessFactory: fp.factory,
			})
			defer drv.Close()
			ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
				SessionID:   "sess-restart-service",
				Cwd:         t.TempDir(),
				RuntimeMode: agentproto.RuntimeModeFullAccess,
				OnEvent:     func(agentproto.SessionEvent) {},
			})
			if err != nil {
				t.Fatalf("OpenSession: %v", err)
			}
			cs := ps.(*Session)
			drv.serviceProbe = func(int) agentsvc.ServiceProbeState { return state }

			restarted, deferred := drv.RestartRuntime(true)
			if restarted || !deferred {
				t.Fatalf("RestartRuntime = (%v, %v), want (false, true)", restarted, deferred)
			}
			cs.mu.Lock()
			kept := cs.proc != nil
			pinned := cs.procState.servicePinned
			cs.mu.Unlock()
			if !kept {
				t.Fatal("service-owning Claude process was closed")
			}
			if !pinned {
				t.Fatal("service-owning Claude session was not pinned")
			}
		})
	}
}

func TestClaudeSelectionRestartDefersWhileServiceListenerExists(t *testing.T) {
	fp := newAlignmentFakeProc()
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude",
		ProcessFactory: fp.factory,
	})
	defer drv.Close()
	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:   "sess-selection-service",
		Cwd:         t.TempDir(),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent:     func(agentproto.SessionEvent) {},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	cs := ps.(*Session)
	drv.serviceProbe = func(int) agentsvc.ServiceProbeState { return agentsvc.ServiceProbeFound }

	if err := cs.restartClaudeSessionForSelection(context.Background(), claudeSelectionSwitchSpec{}); err == nil {
		t.Fatal("selection restart succeeded while a service listener was running")
	}
	cs.mu.Lock()
	kept := cs.proc != nil
	pinned := cs.procState.servicePinned
	cs.mu.Unlock()
	if !kept {
		t.Fatal("selection restart closed a service-owning Claude process")
	}
	if !pinned {
		t.Fatal("selection restart did not pin the service-owning session")
	}
}

func serviceProbeStateName(state agentsvc.ServiceProbeState) string {
	switch state {
	case agentsvc.ServiceProbeFound:
		return "found"
	case agentsvc.ServiceProbeUnknown:
		return "unknown"
	default:
		return "none"
	}
}
