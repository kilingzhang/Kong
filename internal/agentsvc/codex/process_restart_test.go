package codex

import (
	"context"
	"testing"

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
