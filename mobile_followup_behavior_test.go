//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/client/prefs"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func TestFollowUpBehaviorPreferenceAndKeyboardShortcuts(t *testing.T) {
	p := prefs.Default()
	if got := p.Interface.FollowUpBehavior; got != prefs.FollowUpBehaviorQueue {
		t.Fatalf("expected default follow-up behavior %q, got %q", prefs.FollowUpBehaviorQueue, got)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "preferences.json")
	p.Interface.FollowUpBehavior = prefs.FollowUpBehaviorSteer
	if err := writePreferences(path, p); err != nil {
		t.Fatalf("write preferences: %v", err)
	}
	loaded, err := readPreferences(path)
	if err != nil {
		t.Fatalf("read preferences: %v", err)
	}
	if loaded.Interface.FollowUpBehavior != prefs.FollowUpBehaviorSteer {
		t.Fatalf("expected persisted follow-up behavior %q, got %q", prefs.FollowUpBehaviorSteer, loaded.Interface.FollowUpBehavior)
	}

	if got := prefs.NormalizeFollowUpBehavior("STEER"); got != prefs.FollowUpBehaviorSteer {
		t.Fatalf("expected prefs.NormalizeFollowUpBehavior(STEER)=%q, got %q", prefs.FollowUpBehaviorSteer, got)
	}
	if got := prefs.NormalizeFollowUpBehavior("bogus"); got != prefs.FollowUpBehaviorQueue {
		t.Fatalf("expected invalid follow-up behavior to normalize to %q, got %q", prefs.FollowUpBehaviorQueue, got)
	}

	// Desktop: Cmd/Super+Enter triggers alternate follow-up mode; plain Enter does not.
	if !chat.AgentComposerAlternateSubmitKey(ui.TextKey{Key: ui.KeyEnter, Mods: ui.Cmd}, false) {
		t.Fatal("expected Cmd+Enter to trigger alternate submit on desktop")
	}
	if chat.AgentComposerAlternateSubmitKey(ui.TextKey{Key: ui.KeyEnter, Mods: 0}, false) {
		t.Fatal("expected plain Enter not to trigger alternate submit on desktop")
	}

	// Touch hardware keyboard: Cmd+Enter is primary submit, Cmd+Shift+Enter / Cmd+Alt+Enter trigger alternate.
	if chat.AgentComposerAlternateSubmitKey(ui.TextKey{Key: ui.KeyEnter, Mods: ui.Cmd}, true) {
		t.Fatal("expected Cmd+Enter on touch to stay primary submit, not alternate")
	}
	if !chat.AgentComposerAlternateSubmitKey(ui.TextKey{Key: ui.KeyEnter, Mods: ui.Cmd | ui.Shift}, true) {
		t.Fatal("expected Cmd+Shift+Enter on touch to trigger alternate submit")
	}
	if !chat.AgentComposerAlternateSubmitKey(ui.TextKey{Key: ui.KeyEnter, Mods: ui.Cmd | ui.Alt}, true) {
		t.Fatal("expected Cmd+Alt+Enter on touch to trigger alternate submit")
	}
}

func TestMobileSendLongPressFollowUpChoiceAndSettings(t *testing.T) {
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "en"
	a.wsCtrl().NavA.PhoneOnSessionList = false
	a.motion = int(kit.MotionSnappy)
	tx := a.msg()

	// Mark the active session running and put a draft in the composer.
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "running"
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].Status = "running"
		}
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Draft = "Adjust the test assertion"
	pv.CompFocus.ComposerFocused = true

	uiPrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: uiPrefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// Default follow-up behavior is Queue -> send button shows Queue label.
	sendBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueButton())
	if !ok {
		t.Fatalf("expected running composer send button labeled %q, texts=%v", tx.AgentQueueButton(), tt.Texts())
	}

	// Long-pressing the send button opens the single-shot Queue/Steer bottom sheet
	// without firing the default tap action.
	cx := sendBtn.Bounds.X + sendBtn.Bounds.W/2
	cy := sendBtn.Bounds.Y + sendBtn.Bounds.H/2
	tt.FingerDown(cx, cy)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.FingerUp(cx, cy)
	advanceAndFrame(tt, 24*time.Millisecond, 18)

	if pv.Draft != "Adjust the test assertion" {
		t.Fatalf("long-press on send button must not submit immediately; draft=%q", pv.Draft)
	}
	if _, ok := tt.AccessByRole(ui.RoleDialog, tx.AgentFollowUpMenuTitle()); !ok {
		t.Fatalf("expected follow-up choice bottom sheet %q, texts=%v", tx.AgentFollowUpMenuTitle(), tt.Texts())
	}
	steerOpt, ok := tt.AccessByRole(ui.RoleButton, tx.AgentFollowUpSteerNowAction())
	if !ok {
		t.Fatalf("expected %q action inside follow-up sheet, texts=%v", tx.AgentFollowUpSteerNowAction(), tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueButton()); !ok {
		t.Fatalf("expected %q action inside follow-up sheet, texts=%v", tx.AgentQueueButton(), tt.Texts())
	}

	// Choosing "Steer now" sends this single message without changing global default.
	tt.ClickAt(steerOpt.Bounds.X+steerOpt.Bounds.W/2, steerOpt.Bounds.Y+steerOpt.Bounds.H/2)
	advanceAndFrame(tt, 24*time.Millisecond, 24)

	if a.gwMgr().FollowUpBehavior() != prefs.FollowUpBehaviorQueue {
		t.Fatalf("single-shot long-press override must not change global default, got %q", a.gwMgr().FollowUpBehavior())
	}
	if pv.Draft != "" {
		t.Fatalf("expected draft cleared after choosing Steer now, got %q", pv.Draft)
	}

	// Switching the global preference in Workspace settings updates the send button to Steer.
	a.prefs.Interface.FollowUpBehavior = prefs.FollowUpBehaviorSteer
	pv.Draft = "Now follow up with steer default"
	tt.Frame()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSteerButton()); !ok {
		t.Fatalf("expected running composer send button labeled %q when default is steer, texts=%v", tx.AgentSteerButton(), tt.Texts())
	}

	// Verify Sessions settings renders the follow-up behavior choices and toggles preference.
	a.settings.Nav.Selected = settingsui.CategoryIndex("sessions")
	a.settings.Nav.Subpage = ""
	ttSet := ui.NewTesterWith(func(c *ui.Context) {
		p := a.themePalette(c.Theme().Dark, kit.Colors(c.Theme().Dark))
		ui.Scroll(c.Key("test-ws-settings")).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(16).Children(func() {
				a.settings.RenderBody(c, p, p.SurfaceRaised)
			})
		})
	}, 393, 852, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}, Dark: true})
	ttSet.Frame()
	if err := ttSet.Click(tx.AgentQueueButton()); err != nil {
		t.Fatalf("click Queue choice in Workspace settings: %v", err)
	}
	ttSet.Frame()
	if a.gwMgr().FollowUpBehavior() != prefs.FollowUpBehaviorQueue {
		t.Fatalf("expected Workspace settings click to set %q, got %q", prefs.FollowUpBehaviorQueue, a.gwMgr().FollowUpBehavior())
	}
}
