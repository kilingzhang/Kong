//go:build !ios && !android

package agentsvc

import (
	"testing"
	"time"
)

func TestTurnStepTimerAndParallelToolsUnit(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	proj, _, err := svc.AddProject("Workspace", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Timing", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	svc.turnRT.runtimeMu.Lock()
	svc.beginTurnStepTimerLocked(sess.ID, base)
	// finishTurnStart / onNotificationTurnStarted call ensureTurnStepTimerLocked, preserving earlier start.
	svc.ensureTurnStepTimerLocked(sess.ID, base.Add(800*time.Millisecond))
	svc.turnRT.runtimeMu.Unlock()
	if dur := svc.consumeStepDuration(sess.ID, base.Add(2*time.Second)); dur != 2*time.Second {
		t.Fatalf("expected ensureTurnStepTimerLocked to preserve earlier start (2s), got %v", dur)
	}

	// Parallel tools: activeTools keeps timer paused until both cmd-1 and cmd-2 finish.
	svc.turnRT.runtimeMu.Lock()
	svc.beginTurnStepTimerLocked(sess.ID, base)
	svc.turnRT.runtimeMu.Unlock()
	svc.onStepToolStarted(sess.ID, "cmd-1", base.Add(1*time.Second))
	svc.onStepToolStarted(sess.ID, "cmd-2", base.Add(2*time.Second))
	svc.onStepToolCompleted(sess.ID, "cmd-1", base.Add(4*time.Second)) // cmd-2 still running
	svc.onStepToolCompleted(sess.ID, "cmd-2", base.Add(6*time.Second))
	if dur := svc.consumeStepDuration(sess.ID, base.Add(6*time.Second)); dur != 1*time.Second {
		t.Fatalf("expected step 1 pendingClosedDur=1s preserved across parallel tools, got %v", dur)
	}
	// Step 2 started cleanly at cmd-2 completion (+6s).
	if dur := svc.consumeStepDuration(sess.ID, base.Add(8*time.Second)); dur != 2*time.Second {
		t.Fatalf("expected step 2 duration=2s from last parallel tool completion, got %v", dur)
	}

}
