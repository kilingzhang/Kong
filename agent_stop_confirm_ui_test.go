package main

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
)

func TestAgentComposerStopRequiresConfirmation(t *testing.T) {
	var (
		mu             sync.Mutex
		interruptCalls int
	)
	startedCh := make(chan struct{}, 1)
	harness := newFakeAgentServiceHarness(t, fakeagent.ClientConfig{})
	harness.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		startedCh <- struct{}{}
		_ = ctrl.AwaitInterrupt(ctx)
		mu.Lock()
		interruptCalls++
		mu.Unlock()
		ctrl.CompleteInterrupted()
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	harness.bindApp(t, a)
	proj, _, err := harness.svc.AddProject("stop-confirm-proj", harness.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap := harness.createSession(t, proj.ID, "Stop Confirm Session", "", "")
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	if sv := a.chatCtrl().State.EnsureSessionView(sess.ID); sv != nil {
		sv.Hydration.Hydrated = true
	}

	tt := newTester(t, a)
	tt.Frame()
	tx := a.tx()

	input, ok := tt.Find(tx.AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("missing composer input, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: input.X + 20, Y: input.Y + input.H/2})
	tt.Type("start a stoppable task")
	tt.Key(0, ui.KeyEnter)
	<-startedCh
	harness.waitForEvent(t, a, tt, "turn_started")

	if !tt.HasText(tx.AgentStop()) {
		t.Fatalf("expected Stop button while turn is running, texts=%v", tt.Texts())
	}
	click(t, tt, tx.AgentStop())
	tt.Frame()

	mu.Lock()
	calls := interruptCalls
	mu.Unlock()
	if calls != 0 {
		t.Fatalf("Stop button interrupted before confirmation, calls=%d", calls)
	}
	if !a.chatCtrl().State.MediaModals.StopConfirm.Open {
		t.Fatal("expected Stop confirmation to open")
	}
	if !tt.HasText(tx.AgentStopConfirmTitle()) || !tt.HasText(tx.AgentStopConfirmBody()) {
		t.Fatalf("missing Stop confirmation copy, texts=%v", tt.Texts())
	}

	click(t, tt, tx.AgentStopConfirmCancel())
	tt.Frame()
	mu.Lock()
	calls = interruptCalls
	mu.Unlock()
	if calls != 0 {
		t.Fatalf("Keep running interrupted the turn, calls=%d", calls)
	}
	if a.chatCtrl().State.MediaModals.StopConfirm.Open {
		t.Fatal("Keep running left the confirmation open")
	}
	if !tt.HasText(tx.AgentStop()) {
		t.Fatalf("expected Stop button after dismissing confirmation, texts=%v", tt.Texts())
	}

	click(t, tt, tx.AgentStop())
	tt.Frame()
	click(t, tt, tx.AgentStopConfirmAction())
	harness.waitForEvent(t, a, tt, "turn_completed")

	mu.Lock()
	calls = interruptCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected confirmation to interrupt once, calls=%d", calls)
	}
}

func TestAgentMobileComposerStopOpensConfirmation(t *testing.T) {
	a, _, _, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	idx := a.chatCtrl().State.Index
	for i := range idx.Sessions {
		if idx.Sessions[i].ID == sess.ID {
			idx.Sessions[i].Status = "running"
		}
	}
	a.chatCtrl().State.Index = idx
	sv.Status = "running"
	sv.ActiveTurnID = "turn-mobile"
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)

	mobilePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: mobilePrefs, Dark: false})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	tx := a.tx()

	if !tt.HasText(tx.AgentStop()) {
		t.Fatalf("expected mobile Stop button while running, texts=%v", tt.Texts())
	}
	if err := tt.Click(tx.AgentStop()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.chatCtrl().State.MediaModals.StopConfirm.Open {
		t.Fatal("expected mobile Stop confirmation to open")
	}
	if !tt.HasText(tx.AgentStopConfirmTitle()) || !tt.HasText(tx.AgentStopConfirmBody()) {
		t.Fatalf("missing mobile Stop confirmation copy, texts=%v", tt.Texts())
	}
	saveMobileRenderPNG(t, os.Getenv("KONG_RENDER_DIR"), "agent-stop-confirm-mobile", tt)
	if err := tt.Click(tx.AgentStopConfirmCancel()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.chatCtrl().State.MediaModals.StopConfirm.Open {
		t.Fatal("mobile Keep running left the confirmation open")
	}
	if !tt.HasText(tx.AgentStop()) {
		t.Fatalf("expected mobile Stop button after cancel, texts=%v", tt.Texts())
	}
}
