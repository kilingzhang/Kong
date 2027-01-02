package main

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestDesktopQueuedTurnsDeckManualCollapseExpand(t *testing.T) {
	for _, reduceMotion := range []bool{false, true} {
		modeName := "animated"
		if reduceMotion {
			modeName = "reduced-motion"
		}
		t.Run(modeName, func(t *testing.T) {
			a, _, sess, blk, sv, _ := seedLongStreamingMobileApp(t, "zh-Hans")
			if reduceMotion {
				a.motion = int(kit.MotionOff)
				a.prefs.Interface.Motion = int(kit.MotionOff)
			}
			tx := a.tx()
			tt := testpreview.NewTester(t, a.inWindow(), 1280, 860)

			longPrompt := strings.Join([]string{
				"自动审查的实际表现只在协议层验证过，先保留这套处理。",
				"如何处理更合理：第二段补充说明，确保排队卡片足够高，能够明显拉开展开与收起后的高度差。",
				"什么意思：第三段补充说明，用来验证收起后列表区域被折叠并把阅读空间还给对话流。",
				"第四段补充说明：收起后在单行预览条上依然可以直接点击引导，也可以再次点击展开。",
				"第五段补充说明：继续拉长高度以验证桌面端展开和收回的视觉表现。",
				"第六段补充说明：最后一段排队内容，用来确认滚动与淡出边界。",
			}, "\n\n")
			sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
				{ID: "q-long-1", Prompt: longPrompt},
			}
			sv.ContentSeq++

			settleFrames := func() {
				for range 24 {
					tt.Advance(25 * time.Millisecond)
					tt.Frame()
				}
			}
			settleFrames()

			pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
			if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
				t.Fatalf("focus composer: %v", err)
			}
			pv.CompFocus.ComposerFocused = true
			tt.Frame()

			expandedComposerH := pv.ComposerH
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); !ok {
				t.Fatalf("expected expanded desktop queue row edit button, texts=%v", tt.Texts())
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSteerButton()); !ok {
				t.Fatalf("expected expanded desktop queue steer button, texts=%v", tt.Texts())
			}
			if !reduceMotion {
				saveSnapshot(t, tt, "queue-deck-desktop-dark-expanded")
			}

			// Collapse the queued turns deck manually via the header toggle.
			if err := tt.Click(tx.AgentQueueDeckTitle(1)); err != nil {
				t.Fatalf("collapse desktop queue deck: %v", err)
			}
			settleFrames()

			if !pv.CompFocus.ComposerFocused {
				t.Fatal("collapsing desktop queue deck should preserve composer focus")
			}
			collapsedComposerH := pv.ComposerH
			if collapsedComposerH >= expandedComposerH-60 {
				t.Fatalf("expected collapsing tall desktop queue deck to shrink composerH significantly: expanded=%.1f collapsed=%.1f", expandedComposerH, collapsedComposerH)
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); ok {
				t.Fatal("did not expect expanded row edit button while queue deck is collapsed")
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSteerButton()); !ok {
				t.Fatalf("expected quick Steer button in collapsed desktop queue bar, texts=%v", tt.Texts())
			}
			if !reduceMotion {
				saveSnapshot(t, tt, "queue-deck-desktop-dark-collapsed")
			}

			// When idle with queued turns, collapsed bar offers Send now.
			sv.Status = "idle"
			sess.Status = "idle"
			a.chatCtrl().SetAgentSessionStatus(sess.ID, "idle", "")
			sv.ContentSeq++
			tt.Frame()
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueSendNowButton()); !ok {
				t.Fatalf("expected Send now button in collapsed idle desktop queue bar, texts=%v", tt.Texts())
			}

			// Restore running and expand back manually.
			sv.Status = "running"
			sess.Status = "running"
			a.chatCtrl().SetAgentSessionStatus(sess.ID, "running", "")
			sv.ContentSeq++
			tt.Frame()

			if err := tt.Click(tx.AgentQueueDeckTitle(1)); err != nil {
				t.Fatalf("expand desktop queue deck: %v", err)
			}
			settleFrames()

			if !pv.CompFocus.ComposerFocused {
				t.Fatal("expanding desktop queue deck should preserve composer focus")
			}
			if pv.ComposerH < expandedComposerH-10 {
				t.Fatalf("expected re-expanded desktop queue deck to restore composerH: want>=%.1f got=%.1f", expandedComposerH-10, pv.ComposerH)
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); !ok {
				t.Fatal("expected edit button visible again after expanding desktop queue deck")
			}

			// Multi-item light-mode visual check (expanded & collapsed).
			if !reduceMotion {
				tt.SetDark(false)
				a.prefs.Interface.Scheme = 1
				sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
					{ID: "q-light-1", Prompt: "先保留自动审查逻辑，顺便把单元测试补齐。\n\n如果有兼容边界一并说明一下。"},
					{ID: "q-light-2", Prompt: "跑完单测后顺手把文档里的配置项也更新一下。"},
				}
				sv.ContentSeq++
				settleFrames()
				saveSnapshot(t, tt, "queue-deck-desktop-light-expanded")

				if err := tt.Click(tx.AgentQueueDeckTitle(2)); err != nil {
					t.Fatalf("collapse light desktop queue deck: %v", err)
				}
				settleFrames()
				saveSnapshot(t, tt, "queue-deck-desktop-light-collapsed")
			} else {
				if err := tt.Click(tx.AgentQueueDeckTitle(1)); err != nil {
					t.Fatalf("re-collapse desktop queue deck: %v", err)
				}
				settleFrames()
			}

			// Drain queue to empty, then enqueue a fresh turn: desktop should default back to expanded.
			sv.Sched.QueuedTurns = nil
			sv.ContentSeq++
			settleFrames()

			sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
				{ID: "q-fresh-2", Prompt: "Fresh queued turn after queue drained"},
			}
			sv.ContentSeq++
			settleFrames()
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); !ok {
				t.Fatalf("expected fresh queue after draining to default back to expanded on desktop, texts=%v", tt.Texts())
			}
		})
	}
}

func TestMobileTallPortraitQueuedDeckManualCollapseExpand(t *testing.T) {
	a, _, _, blk, sv, _ := seedLongStreamingMobileApp(t, "en")
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	tx := a.tx()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)

	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
		{ID: "q-m-1", Prompt: "First queued message on tall portrait phone without keyboard."},
		{ID: "q-m-2", Prompt: "Second queued message on tall portrait phone without keyboard."},
	}
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	expandedH := pv.ComposerH
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); !ok {
		t.Fatalf("expected tall mobile without keyboard to start expanded, texts=%v", tt.Texts())
	}

	if err := tt.Click(tx.AgentQueueDeckTitle(2)); err != nil {
		t.Fatalf("collapse tall mobile queue deck: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if pv.ComposerH >= expandedH-30 {
		t.Fatalf("expected collapsing tall mobile queue deck to shrink composerH: expanded=%.1f collapsed=%.1f", expandedH, pv.ComposerH)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); ok {
		t.Fatal("did not expect row edit button while mobile queue deck is collapsed")
	}

	if err := tt.Click(tx.AgentQueueDeckTitle(2)); err != nil {
		t.Fatalf("re-expand tall mobile queue deck: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); !ok {
		t.Fatal("expected row edit button after re-expanding tall mobile queue deck")
	}
}
