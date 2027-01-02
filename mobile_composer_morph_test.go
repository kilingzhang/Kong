//go:build !ios && !android

package main

import (
	"kong/internal/agentproto"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

func TestMobileComposerCompactMorphAndFloatingGlassCluster(t *testing.T) {
	a, _, _, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.material = 0
	a.prefs.Interface.Scheme = 1 // Light (Starlight Mist)
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Language = "zh-Hans"
	a.setLanguage("zh-Hans")
	tx := a.tx()

	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 16)
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.OpenAtNewest()

	dir := os.Getenv("KONG_RENDER_DIR")
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: false})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// 1. Resting unfocused empty phone composer starts as a compact single-line capsule:
	// [paperclip] and the chat's menu sit inline beside the text field, keeping composerH compact and
	// concentric, and the single-line placeholder never wraps/clips vertically.
	attachRest, ok := tt.AccessByRole(ui.RoleButton, tx.AgentAttachFiles())
	if !ok {
		t.Fatal("expected attach button in compact resting composer")
	}
	menuRest, ok := tt.AccessByRole(ui.RoleButton, tx.LayoutPaneActions())
	if !ok {
		t.Fatal("expected the chat's menu in compact resting composer")
	}
	if attachRest.Bounds.Y-menuRest.Bounds.Y > 2 || menuRest.Bounds.Y-attachRest.Bounds.Y > 2 {
		t.Fatalf("expected attach and the menu inline on single resting row: attach=%+v menu=%+v", attachRest.Bounds, menuRest.Bounds)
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
	tt.ClickAt(ui.Point{X: 200, Y: 140})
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
	pv.OpenAtNewest()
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
	pv.Scroll.ScrollTo(0, 0)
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
	tt.ClickAt(ui.Point{X: jumpBtn.Bounds.X + jumpBtn.Bounds.W/2, Y: jumpBtn.Bounds.Y + jumpBtn.Bounds.H/2})
	advanceAndFrame(tt, 24*time.Millisecond, 14)
	if !pv.Follows() {
		t.Fatal("expected tapping Jump-to-Latest pill to re-pin bottom")
	}

	// 5. With queued turns while pinned at bottom, the composer's own queue deck
	// already shows the queued turns, so no duplicate floating "1 条排队" pill appears.
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{{ID: "q1", Prompt: "follow up"}}
	advanceAndFrame(tt, 24*time.Millisecond, 12)
	qLabel := "1 条排队"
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
	pv.Scroll.ScrollTo(0, 0)
	advanceAndFrame(tt, 24*time.Millisecond, 12)
	saveMobileRenderPNG(t, dir, "06-light-subagent-scrolled-up", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	advanceAndFrame(tt, 24*time.Millisecond, 12)
	saveMobileRenderPNG(t, dir, "07-dark-subagent-scrolled-up", tt)
}

func TestMobileComposerSendTouchReliability(t *testing.T) {
	setup := func(t *testing.T, draft string, running bool) (*app, *ui.Tester, *UIBlock, *chat.SessionView, ui.AccessInfo) {
		t.Helper()
		a, _, _, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
		a.motion = int(kit.MotionSnappy)
		a.prefs.Interface.Language = "zh-Hans"
		a.setLanguage("zh-Hans")
		a.chatCtrl().SwitchBlockSession(blk, sess.ID)
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		pv.Draft = draft
		if running {
			sv.Status = "running"
			for i := range a.chatCtrl().State.Index.Sessions {
				if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
					a.chatCtrl().State.Index.Sessions[i].Status = "running"
				}
			}
		}
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: false})
		t.Cleanup(tt.Close)
		// Simulate iPhone portrait with software keyboard open (safeBottom >= KeyboardIMEThreshold).
		tt.SetInsets(59, 0, 336, 0)
		tt.Frame()
		tt.Frame()
		tx := a.tx()
		btnLabel := tx.AgentSend()
		if running {
			btnLabel = tx.AgentQueueButton()
			if a.gwMgr().DefaultFollowUpSteer() {
				btnLabel = tx.AgentSteerButton()
			}
		}
		btn, ok := tt.AccessByRole(ui.RoleButton, btnLabel)
		if !ok {
			t.Fatalf("expected %q button visible in mobile composer", btnLabel)
		}
		return a, tt, blk, sv, btn
	}

	t.Run("edge_tap_does_not_miss_due_to_press_scale", func(t *testing.T) {
		a, tt, blk, sv, btn := setup(t, "测试发送边缘点击", false)
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		before := len(sv.Items)
		// Tap 0.8pt inside the right edge of the send button and hold long enough for 0.92 press scale.
		x := btn.Bounds.X + btn.Bounds.W - 0.8
		y := btn.Bounds.Y + btn.Bounds.H/2
		tt.FingerDown(ui.Point{X: x, Y: y})
		advanceAndFrame(tt, 20*time.Millisecond, 5)
		tt.FingerUp(ui.Point{X: x, Y: y})
		advanceAndFrame(tt, 20*time.Millisecond, 3)
		if pv.Draft != "" || len(sv.Items) <= before {
			t.Fatalf("expected edge tap on send button to submit message (draft=%q items=%d->%d bounds=%+v)", pv.Draft, before, len(sv.Items), btn.Bounds)
		}
	})

	t.Run("thumb_drift_over_8pt_inside_button_still_sends", func(t *testing.T) {
		a, tt, blk, sv, btn := setup(t, "测试拇指轻微滑动发送", false)
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		before := len(sv.Items)
		x0 := btn.Bounds.X + btn.Bounds.W/2
		y0 := btn.Bounds.Y + btn.Bounds.H/2
		tt.FingerDown(ui.Point{X: x0, Y: y0})
		advanceAndFrame(tt, 20*time.Millisecond, 2)
		// Drift 10pt upward/right while staying inside the button (crosses MyGo's 8pt touchSlop).
		tt.FingerMove(ui.Point{X: x0 + 3, Y: y0 - 10})
		advanceAndFrame(tt, 20*time.Millisecond, 2)
		tt.FingerUp(ui.Point{X: x0 + 3, Y: y0 - 10})
		advanceAndFrame(tt, 20*time.Millisecond, 3)
		if pv.Draft != "" || len(sv.Items) <= before {
			t.Fatalf("expected 10pt thumb drift inside send button to still submit (draft=%q items=%d->%d)", pv.Draft, before, len(sv.Items))
		}
	})

	t.Run("thumb_roll_slightly_past_edge_on_lift_still_sends", func(t *testing.T) {
		a, tt, blk, sv, btn := setup(t, "测试抬手微偏边缘发送", false)
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		before := len(sv.Items)
		x0 := btn.Bounds.X + btn.Bounds.W - 4
		y0 := btn.Bounds.Y + btn.Bounds.H/2
		tt.FingerDown(ui.Point{X: x0, Y: y0})
		advanceAndFrame(tt, 20*time.Millisecond, 2)
		// Roll 8pt right onto the card's right padding (4pt past button edge) before lifting.
		tt.FingerMove(ui.Point{X: x0 + 8, Y: y0 + 2})
		advanceAndFrame(tt, 20*time.Millisecond, 1)
		tt.FingerUp(ui.Point{X: x0 + 8, Y: y0 + 2})
		advanceAndFrame(tt, 20*time.Millisecond, 3)
		if pv.Draft != "" || len(sv.Items) <= before {
			t.Fatalf("expected slight roll past send button edge to still submit (draft=%q items=%d->%d)", pv.Draft, before, len(sv.Items))
		}
	})

	t.Run("drag_far_away_cancels_send", func(t *testing.T) {
		a, tt, blk, sv, btn := setup(t, "测试拖远取消发送", false)
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		before := len(sv.Items)
		x0 := btn.Bounds.X + btn.Bounds.W/2
		y0 := btn.Bounds.Y + btn.Bounds.H/2
		tt.FingerDown(ui.Point{X: x0, Y: y0})
		advanceAndFrame(tt, 20*time.Millisecond, 2)
		tt.FingerMove(ui.Point{X: x0 - 70, Y: y0 - 70})
		advanceAndFrame(tt, 20*time.Millisecond, 1)
		tt.FingerUp(ui.Point{X: x0 - 70, Y: y0 - 70})
		advanceAndFrame(tt, 20*time.Millisecond, 3)
		if pv.Draft == "" || len(sv.Items) != before {
			t.Fatalf("expected dragging far away from send button to cancel send (draft=%q items=%d->%d)", pv.Draft, before, len(sv.Items))
		}
	})

	t.Run("near_miss_in_card_padding_reaches_send_button", func(t *testing.T) {
		a, tt, blk, sv, btn := setup(t, "测试边缘偏移吸附发送", false)
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		before := len(sv.Items)
		// Tap 5pt to the right of the send button inside the card's right padding.
		x := btn.Bounds.X + btn.Bounds.W + 5
		y := btn.Bounds.Y + btn.Bounds.H/2
		tt.FingerDown(ui.Point{X: x, Y: y})
		advanceAndFrame(tt, 20*time.Millisecond, 3)
		tt.FingerUp(ui.Point{X: x, Y: y})
		advanceAndFrame(tt, 20*time.Millisecond, 3)
		if pv.Draft != "" || len(sv.Items) <= before {
			t.Fatalf("expected near-miss tap 5pt right of send button to reach send via aimTouch (draft=%q items=%d->%d)", pv.Draft, before, len(sv.Items))
		}
	})

	t.Run("running_queue_button_survives_thumb_drift", func(t *testing.T) {
		a, tt, blk, sv, btn := setup(t, "测试运行中排队按钮", true)
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		beforeItems := len(sv.Items)
		beforeQueue := len(sv.Sched.QueuedTurns)
		x0 := btn.Bounds.X + btn.Bounds.W/2
		y0 := btn.Bounds.Y + btn.Bounds.H/2
		tt.FingerDown(ui.Point{X: x0, Y: y0})
		advanceAndFrame(tt, 20*time.Millisecond, 2)
		tt.FingerMove(ui.Point{X: x0 + 3, Y: y0 - 10})
		advanceAndFrame(tt, 20*time.Millisecond, 2)
		tt.FingerUp(ui.Point{X: x0 + 3, Y: y0 - 10})
		advanceAndFrame(tt, 20*time.Millisecond, 3)
		if pv.Draft != "" || (len(sv.Items) <= beforeItems && len(sv.Sched.QueuedTurns) <= beforeQueue) {
			t.Fatalf("expected running queue/steer button to submit after 10pt thumb drift (draft=%q items=%d->%d queue=%d->%d)", pv.Draft, beforeItems, len(sv.Items), beforeQueue, len(sv.Sched.QueuedTurns))
		}
	})
}
