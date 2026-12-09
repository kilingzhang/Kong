package codex

import (
	"context"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestCodexRestartRuntimeRecyclesIdleProcessAndReportsNothingWithoutProcess(t *testing.T) {
	tr := &mockTransport{}
	svc, drv := newCodexDriverService(t, agentsvc.Options{StateDir: t.TempDir()}, tr, "")
	_ = svc
	ctx := context.Background()

	if restarted, deferred := drv.RestartRuntime(false); restarted || deferred {
		t.Fatalf("no process: RestartRuntime = (%v, %v), want (false, false)", restarted, deferred)
	}

	first, _, _, err := drv.ensureProcess(ctx)
	if err != nil {
		t.Fatalf("ensureProcess: %v", err)
	}
	if restarted, deferred := drv.RestartRuntime(false); !restarted || deferred {
		t.Fatalf("idle: RestartRuntime = (%v, %v), want (true, false)", restarted, deferred)
	}
	if _, _, live := drv.currentProc(); live {
		t.Fatal("idle restart must tear the app-server down")
	}
	if running, _, _ := drv.RunningProcessInfo(); running {
		t.Fatal("RunningProcessInfo must report no process after restart")
	}

	second, _, _, err := drv.ensureProcess(ctx)
	if err != nil {
		t.Fatalf("ensureProcess after restart: %v", err)
	}
	if second == first {
		t.Fatal("next use must spawn a fresh app-server")
	}

	if restarted, deferred := drv.RestartRuntime(true); !restarted || deferred {
		t.Fatalf("idle with force: RestartRuntime = (%v, %v), want (true, false)", restarted, deferred)
	}
	if _, _, live := drv.currentProc(); live {
		t.Fatal("forced idle restart must tear the app-server down")
	}
}

func TestCodexRestartRuntimeDefersWhileServiceListenerExists(t *testing.T) {
	tr := &mockTransport{}
	svc, drv := newCodexDriverService(t, agentsvc.Options{StateDir: t.TempDir()}, tr, "")
	if _, _, _, err := drv.ensureProcess(context.Background()); err != nil {
		t.Fatalf("ensureProcess: %v", err)
	}
	for _, state := range []agentsvc.ServiceProbeState{agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown} {
		t.Run(probeStateName(state), func(t *testing.T) {
			drv.mu.Lock()
			drv.procState.rootPID = 4242
			drv.serviceProbe = func(int) agentsvc.ServiceProbeState { return state }
			drv.mu.Unlock()

			restarted, deferred := drv.RestartRuntime(true)
			if restarted || !deferred {
				t.Fatalf("RestartRuntime = (%v, %v), want (false, true)", restarted, deferred)
			}
			if _, _, live := drv.currentProc(); !live {
				t.Fatal("service-owning app-server was recycled")
			}
		})
	}
	_ = svc
}

func TestCodexRetireWedgedProcessKeepsServiceOwner(t *testing.T) {
	tr := &mockTransport{}
	svc, drv := newCodexDriverService(t, agentsvc.Options{StateDir: t.TempDir()}, tr, "")
	proc, _, _, err := drv.ensureProcess(context.Background())
	if err != nil {
		t.Fatalf("ensureProcess: %v", err)
	}
	project, _, err := svc.AddProject("wedged service", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Title:     "wedged service owner",
		Engine:    agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	drv.mu.Lock()
	drv.procState.rootPID = 4242
	drv.serviceProbe = func(int) agentsvc.ServiceProbeState { return agentsvc.ServiceProbeFound }
	drv.mu.Unlock()

	drv.retireWedgedProcess(proc, "test")

	if _, _, live := drv.currentProc(); !live {
		t.Fatal("wedged app-server owning a service was retired")
	}
	stored, _, ok := svc.FindSessionAny(sess.ID)
	if !ok || !stored.PinnedByService {
		t.Fatalf("session pin = %+v, want PinnedByService", stored)
	}
}

func TestCodexServicePinRecheckRecyclesAfterListenerExits(t *testing.T) {
	tr := &mockTransport{}
	svc, drv := newCodexDriverService(t, agentsvc.Options{StateDir: t.TempDir()}, tr, "")
	_, _, _, err := drv.ensureProcess(context.Background())
	if err != nil {
		t.Fatalf("ensureProcess: %v", err)
	}
	project, _, err := svc.AddProject("recheck service", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Title:     "recheck service owner",
		Engine:    agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	drv.mu.Lock()
	drv.procState.rootPID = 4243
	drv.servicePinRecheckInterval = 10 * time.Millisecond
	drv.serviceProbe = func(int) agentsvc.ServiceProbeState { return agentsvc.ServiceProbeFound }
	drv.mu.Unlock()

	if restarted, deferred := drv.RestartRuntime(true); restarted || !deferred {
		t.Fatalf("RestartRuntime = (%v, %v), want (false, true)", restarted, deferred)
	}
	stored, _, ok := svc.FindSessionAny(sess.ID)
	if !ok || !stored.PinnedByService {
		t.Fatalf("session pin = %+v, want PinnedByService", stored)
	}
	if _, _, live := drv.currentProc(); !live {
		t.Fatal("service-owning app-server was recycled before its listener exited")
	}

	drv.mu.Lock()
	drv.serviceProbe = func(int) agentsvc.ServiceProbeState { return agentsvc.ServiceProbeNone }
	drv.mu.Unlock()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, _, live := drv.currentProc()
		stored, _, ok = svc.FindSessionAny(sess.ID)
		if !live && ok && !stored.PinnedByService {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, _, live := drv.currentProc()
	stored, _, ok = svc.FindSessionAny(sess.ID)
	t.Fatalf("after listener exit: live=%v session=%+v", live, stored)
}

func probeStateName(state agentsvc.ServiceProbeState) string {
	switch state {
	case agentsvc.ServiceProbeFound:
		return "found"
	case agentsvc.ServiceProbeUnknown:
		return "unknown"
	default:
		return "none"
	}
}
