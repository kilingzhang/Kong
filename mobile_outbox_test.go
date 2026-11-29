//go:build !ios && !android

package main

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
	outboxui "kong/internal/ui/chat/outbox"
)

func TestMobileOfflineOutboxPersistenceOptimisticUIAndReconnectDrain(t *testing.T) {
	stateDir := t.TempDir()
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.chatCtrl().State.StateDir = stateDir
	a.setTestGateway(nil) // force disconnected state so offline outbox is exercised
	a.server.Connected = false
	a.server.Client = nil

	// 1. Submitting while disconnected queues durably into outbox instead of losing the prompt,
	// including when cached session status is still "running" and with attachments.
	pvInit := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pvInit.Attachments = []string{"/tmp/demo/plan.go"}
	a.chatCtrl().AgentSubmitPrompt(blk.ID, "Offline queued prompt 1", false)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "running"
	a.chatCtrl().AgentSubmitOrSteerMode(blk.ID, "Offline queued prompt 2", false)

	entries := a.outbox().EntriesForSession(sess.ID)
	if len(entries) != 2 {
		t.Fatalf("expected 2 queued outbox entries (including running-session offline send), got %d", len(entries))
	}
	if entries[0].State != outboxui.StateQueued || entries[1].Prompt != "Offline queued prompt 2" {
		t.Fatalf("unexpected outbox entries: %+v", entries)
	}
	if len(entries[0].Attachments) != 1 || entries[0].Attachments[0] != "/tmp/demo/plan.go" {
		t.Fatalf("expected attachment preserved in outbox entry 0, got %+v", entries[0].Attachments)
	}

	// 2. Render chat timeline and verify optimistic waiting bubble + attachment chip + Edit / Remove buttons appear.
	tx := a.msg()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	if _, ok := tt.Find(tx.MobileOutboxWaiting()); !ok {
		t.Fatalf("expected %q status in optimistic timeline outbox bubble", tx.MobileOutboxWaiting())
	}
	if _, ok := tt.Find("plan.go"); !ok {
		t.Fatal("expected attachment filename chip 'plan.go' rendered inside optimistic outbox bubble")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileOutboxEdit()); !ok {
		t.Fatal("expected Edit button on queued outbox item")
	}

	// 3. Edit restores entry 2 back into composer draft and removes it from outbox.
	if !a.outbox().EditEntry(entries[1].ID, blk.ID) {
		t.Fatal("expected editMobileOutboxEntry to succeed")
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	if pv.Draft != "Offline queued prompt 2" {
		t.Fatalf("expected edited outbox prompt restored to draft, got %q", pv.Draft)
	}
	if got := len(a.outbox().EntriesForSession(sess.ID)); got != 1 {
		t.Fatalf("expected 1 outbox entry left after editing entry 2, got %d", got)
	}

	// 4. Simulate cold app restart sharing the same StateDir -> entry 1 reloads intact.
	a2, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	a2.chatCtrl().State.StateDir = stateDir
	reloaded := a2.outbox().EntriesForSession(sess.ID)
	if len(reloaded) != 1 || reloaded[0].Prompt != "Offline queued prompt 1" {
		t.Fatalf("expected outbox entry persisted across restart, got %+v", reloaded)
	}

	// 5. Reconnect drain: transient network error re-queues cleanly; then success removes entry.
	calls := 0
	a2.outbox().TestSendHook = func(e outboxui.Entry) error {
		calls++
		if calls == 1 {
			return errors.New("connection reset by peer")
		}
		return nil
	}
	a2.outbox().DrainForServer(localServerID)
	if calls != 1 {
		t.Fatalf("expected 1 drain attempt on transient error, got %d", calls)
	}
	if got := a2.outbox().EntriesForSession(sess.ID); len(got) != 1 || got[0].State != outboxui.StateQueued {
		t.Fatalf("expected transient net error to re-queue entry, got %+v", got)
	}

	// Next reconnect drains cleanly and clears outbox file.
	a2.outbox().DrainForServer(localServerID)
	if calls != 2 {
		t.Fatalf("expected 2nd drain attempt on reconnect, got %d", calls)
	}
	if got := a2.outbox().EntriesForSession(sess.ID); len(got) != 0 {
		t.Fatalf("expected outbox empty after successful drain, got %+v", got)
	}
}

func TestMobileOutboxRendersOnFreshEmptySessionWithoutHeroFallback(t *testing.T) {
	stateDir := t.TempDir()
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.chatCtrl().State.StateDir = stateDir
	a.setTestGateway(nil)
	a.server.Connected = false
	a.server.Client = nil

	// Simulate a brand-new titled session whose first turn has not reached a
	// provider thread yet (0 threads, 0 server items, status=idle) and fell into
	// the mobile offline outbox.
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].Title = "我希望输入的图片支持编辑功能"
			a.chatCtrl().State.Index.Sessions[i].ProviderThreads = nil
			a.chatCtrl().State.Index.Sessions[i].ActiveThreadRef = ""
			a.chatCtrl().State.Index.Sessions[i].MessageCount = 0
			a.chatCtrl().State.Index.Sessions[i].Status = "idle"
		}
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = nil
	sv.Status = "idle"
	sv.TurnError = ""
	sv.Hydration.RetryNotice = ""
	sv.Truncated = false

	a.chatCtrl().AgentSubmitPrompt(blk.ID, "我希望输入的图片支持编辑功能", false)
	if got := len(a.outbox().EntriesForSession(sess.ID)); got != 1 {
		t.Fatalf("expected 1 outbox entry on empty session, got %d", got)
	}

	tx := a.msg()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	if _, ok := tt.Find(tx.MobileOutboxWaiting()); !ok {
		t.Fatalf("expected %q outbox indicator to render instead of empty hero; texts=%v", tx.MobileOutboxWaiting(), tt.Texts())
	}
	if tt.HasText(tx.AgentEmptySessionReady()) {
		t.Fatalf("expected empty new-session hero %q to stay hidden while outbox entry is pending; texts=%v", tx.AgentEmptySessionReady(), tt.Texts())
	}
}
