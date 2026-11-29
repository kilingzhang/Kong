//go:build !ios && !android

package main

import (
	"kong/internal/agentproto"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestMobileComposerCompactMorphAndFloatingGlassCluster(t *testing.T) {
	a, _, _, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.material = 0
	a.prefs.Interface.Scheme = 1 // Light (Starlight Mist)
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Language = "zh-Hans"
	a.setLanguage("zh-Hans")
	tx := a.msg()

	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 16)
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = true

	dir := os.Getenv("KONG_RENDER_DIR")
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: false})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// 1. Resting unfocused empty phone composer starts as a compact single-line capsule:
	// [paperclip] and Send sit inline beside the text field, keeping composerH compact and
	// concentric, and the single-line placeholder never wraps/clips vertically.
	attachRest, ok := tt.AccessByRole(ui.RoleButton, tx.AgentAttachFiles())
	if !ok {
		t.Fatal("expected attach button in compact resting composer")
	}
	sendRest, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSend())
	if !ok {
		t.Fatal("expected Send button in compact resting composer")
	}
	if attachRest.Bounds.Y-sendRest.Bounds.Y > 2 || sendRest.Bounds.Y-attachRest.Bounds.Y > 2 {
		t.Fatalf("expected attach and Send inline on single resting row: attach=%+v send=%+v", attachRest.Bounds, sendRest.Bounds)
	}
	restingH := pv.ComposerH
	saveMobileRenderPNG(t, dir, "01-light-resting-idle", tt)

	// 2. Focusing / typing morphs smoothly over 220ms into the expanded multi-row composer
	// without losing focus, increasing composerH to expose the full bottom toolbar.
	if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
		t.Fatalf("focus compact composer: %v", err)
	}
	advanceAndFrame(tt, 24*time.Millisecond, 14)
	if !pv.CompFocus.ComposerFocused {
		t.Fatal("expected composer to keep focus across compact -> expanded morph")
	}
	if pv.ComposerH <= restingH+12 {
		t.Fatalf("expected expanded composer taller than compact resting capsule (rest=%.1f expanded=%.1f)", restingH, pv.ComposerH)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentAttachFiles()); !ok {
		t.Fatal("expected expanded toolbar Attach button visible after focus morph")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentComposerActionsLabel()); !ok {
		t.Fatal("expected expanded toolbar Quick Insert button visible after focus morph")
	}
	saveMobileRenderPNG(t, dir, "02-light-expanded", tt)

	// Blur by tapping chat canvas -> morphs smoothly back to compact resting capsule.
	tt.ClickAt(200, 140)
	advanceAndFrame(tt, 24*time.Millisecond, 14)
	if pv.CompFocus.ComposerFocused {
		t.Fatal("expected tapping chat canvas to blur composer")
	}
	if pv.ComposerH >= restingH+10 {
		t.Fatalf("expected composer to collapse back to compact resting height (rest=%.1f afterBlur=%.1f)", restingH, pv.ComposerH)
	}

	// 3. While streaming and pinned at bottom (no queued turns / subagents / pending ops),
	// the composer shows the single Stop button and no redundant floating "Streaming | Stop"
	// pill overlaps the bottom of the transcript.
	sv.Status = "running"
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].Status = "running"
		}
	}
	pv.Creating.PinnedBottom = true
	advanceAndFrame(tt, 24*time.Millisecond, 12)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStop()); !ok {
		t.Fatal("expected Stop button inside mobile composer while streaming")
	}
	if tt.HasText(tx.AgentStreamingLivePill()) {
		t.Fatalf("expected no redundant floating %q pill while pinned at bottom", tx.AgentStreamingLivePill())
	}
	saveMobileRenderPNG(t, dir, "03-light-streaming-pinned", tt)

	// 4. Scroll up while streaming -> single unified live-streaming Jump-to-Latest pill
	// appears cleanly with rounded glass + shadow and re-pins to bottom on tap.
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = 0
	advanceAndFrame(tt, 24*time.Millisecond, 12)

	jumpBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentJumpToLatest())
	if !ok {
		t.Fatal("expected Jump-to-Latest pill while streaming and scrolled up")
	}
	if !tt.HasText(tx.AgentStreamingLivePill()) {
		t.Fatalf("expected unified live-streaming label %q inside scrolled-up jump pill", tx.AgentStreamingLivePill())
	}
	saveMobileRenderPNG(t, dir, "04-light-streaming-scrolled-up", tt)

	// Clicking Jump-to-Latest re-pins to bottom smoothly.
	tt.ClickAt(jumpBtn.Bounds.X+jumpBtn.Bounds.W/2, jumpBtn.Bounds.Y+jumpBtn.Bounds.H/2)
	advanceAndFrame(tt, 24*time.Millisecond, 14)
	if !pv.Creating.PinnedBottom {
		t.Fatal("expected tapping Jump-to-Latest pill to re-pin bottom")
	}

	// 5. With queued turns while pinned at bottom, the composer's own queue deck
	// already shows the queued turns, so no duplicate floating "1 条排队" pill appears.
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{{ID: "q1", Prompt: "follow up"}}
	advanceAndFrame(tt, 24*time.Millisecond, 12)
	qLabel := tx.MobileFloatingQueuedCount("1")
	if _, ok := tt.AccessByRole(ui.RoleButton, qLabel); ok {
		t.Fatalf("expected no duplicate floating queued pill %q while composer queue deck is shown", qLabel)
	}
	saveMobileRenderPNG(t, dir, "05-light-queued-pinned", tt)

	// 6. Active subagent count + scrolled-up Jump-to-Latest renders two distinct
	// rounded glass capsules in both Light and Dark themes.
	sv.Sched.QueuedTurns = nil
	a.chatCtrl().State.Index.Sessions = append(a.chatCtrl().State.Index.Sessions, agentproto.Session{
		ID:      "sub-1",
		Status:  "running",
		Lineage: agentproto.SessionLineage{ParentSessionID: sess.ID, Kind: agentproto.LineageKindSubagent},
	})
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = 0
	advanceAndFrame(tt, 24*time.Millisecond, 12)
	saveMobileRenderPNG(t, dir, "06-light-subagent-scrolled-up", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	advanceAndFrame(tt, 24*time.Millisecond, 12)
	saveMobileRenderPNG(t, dir, "07-dark-subagent-scrolled-up", tt)
}
