//go:build !ios && !android

package acp

import (
	"context"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestACPIdleTimerIgnoresTurnStarting(t *testing.T) {
	fake := &fakeACPServer{}
	drv := NewDriver(Options{
		KongExecutable:   "/usr/local/bin/kong",
		TransportFactory: fake.factory,
		IdleTimeout:      150 * time.Millisecond,
	})
	defer drv.Close()

	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-starting-idle",
		ProviderInstanceID: "acp:kimi",
		Cwd:                "/tmp/work",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	sess := ps.(*Session)
	defer sess.Close()

	sess.mu.Lock()
	sess.stopIdleTimerLocked()
	sess.startingTurn = true
	sess.mu.Unlock()
	sess.armIdleTimer()

	time.Sleep(350 * time.Millisecond)
	if !sess.Alive() {
		t.Fatal("idle timer closed the session while a turn was starting")
	}

	sess.mu.Lock()
	sess.startingTurn = false
	reaper := sess.idleReaper()
	sess.mu.Unlock()
	reaper.ArmAfter(30 * time.Millisecond)

	deadline := time.Now().Add(2 * time.Second)
	for sess.Alive() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if sess.Alive() {
		t.Fatal("idle timer did not close the session after the starting guard cleared")
	}
}
