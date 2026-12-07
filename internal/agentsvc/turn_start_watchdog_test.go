//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func newTurnStartWatchdogService(t *testing.T, stateDir string) (*Service, *crossEngineSteerMockDriver, agentproto.Session) {
	t.Helper()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	drv := &crossEngineSteerMockDriver{name: agentproto.DriverCodex}
	svc.RegisterDriver(drv)
	project, _, err := svc.AddProject("Watchdog", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID, Title: "Watchdog", Engine: agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, drv, sess
}

// A provider that never accepts the turn must not leave the session running with
// no turn; a turn it starts after the deadline is interrupted.
func TestProviderTurnStartTimeoutFailsSessionAndInterruptsLateTurn(t *testing.T) {
	svc, drv, sess := newTurnStartWatchdogService(t, t.TempDir())
	svc.turnRT.startTimeout = 150 * time.Millisecond
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	drv.onStartHook = func() {
		entered <- struct{}{}
		<-release
	}

	type startOutcome struct{ err error }
	done := make(chan startOutcome, 1)
	go func() {
		_, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "hello", agentproto.TurnOptions{})
		done <- startOutcome{err: err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("provider StartTurn was never called")
	}
	if inFlight, _, _ := svc.store.FindSession(sess.ID); inFlight.Status != "running" || !inFlight.TurnStartPending {
		t.Fatalf("session during start = status %q pending %v, want running and pending", inFlight.Status, inFlight.TurnStartPending)
	}

	var out startOutcome
	select {
	case out = <-done:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("StartTurnWithOptions did not return after the start timeout")
	}
	if !errors.Is(out.err, errProviderTurnStartTimeout) {
		t.Fatalf("start error = %v, want errProviderTurnStartTimeout", out.err)
	}
	failed, _, _ := svc.store.FindSession(sess.ID)
	if failed.Status != "error" || failed.TurnStartPending || failed.LastError != errProviderTurnStartTimeout.Error() {
		t.Fatalf("session after timeout = status %q pending %v error %q", failed.Status, failed.TurnStartPending, failed.LastError)
	}
	if svc.hasActiveOrStartingTurn(sess.ID) {
		t.Fatal("timed-out start still counts as an active or starting turn")
	}
	if isRL, isTrans := classifyFaultError(failed.LastError); isRL || isTrans {
		t.Fatal("start timeout must not be classified as a retryable provider fault")
	}

	close(release)
	waitUntilWake(t, 5*time.Second, func() bool {
		drv.mu.Lock()
		defer drv.mu.Unlock()
		return drv.interruptCalls == 1
	}, "late provider turn was not interrupted")
	waitUntilWake(t, 5*time.Second, func() bool {
		latest, _, _ := svc.store.FindSession(sess.ID)
		return latest.Status != "running" && !svc.hasActiveOrStartingTurn(sess.ID)
	}, "interrupted late turn left the session running")
}

func TestProviderTurnStartAcceptedClearsPendingStart(t *testing.T) {
	svc, _, sess := newTurnStartWatchdogService(t, t.TempDir())
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "hello", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	running, _, _ := svc.store.FindSession(sess.ID)
	if running.Status != "running" || running.TurnStartPending {
		t.Fatalf("accepted turn = status %q pending %v, want running and not pending", running.Status, running.TurnStartPending)
	}
}

// After a restart, a turn the provider never accepted fails with a resend hint
// instead of being marked for automatic "continue"; an accepted turn still is.
func TestRecoverRunningSessionsFailsTurnsThatNeverStarted(t *testing.T) {
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	project, _, err := svc.AddProject("Restart", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	makeRunning := func(title string, pending bool) string {
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: project.ID, Title: title, Engine: agentproto.EngineCodex,
		})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UnixMilli()
		if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
			st.Status = "running"
			st.TurnStartPending = pending
			st.TurnStartedAt = &now
		}); err != nil {
			t.Fatal(err)
		}
		return sess.ID
	}
	neverStarted := makeRunning("Never started", true)
	accepted := makeRunning("Accepted", false)
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}

	restarted, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restarted.Close() }()

	lost, _, ok := restarted.store.FindSession(neverStarted)
	if !ok {
		t.Fatal("never-started session missing after restart")
	}
	if lost.Status != "error" || lost.InterruptedByRestart || lost.TurnStartPending || lost.LastError != errTurnStartLostToRestart || lost.TurnStartedAt != nil {
		t.Fatalf("never-started session after restart = %+v, want error with resend hint and no restart continue", lost)
	}
	kept, _, ok := restarted.store.FindSession(accepted)
	if !ok {
		t.Fatal("accepted session missing after restart")
	}
	if kept.Status != "interrupted" || !kept.InterruptedByRestart || kept.LastError != "" {
		t.Fatalf("accepted session after restart = %+v, want interrupted by restart", kept)
	}
}
