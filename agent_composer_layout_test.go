package main

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

func TestDesktopComposerFooterKeepsControlsAligned(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	if err := os.Mkdir(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const branch = "feature/desktop-composer-layout"
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.OnboardingCompleted = true
	a.motion = int(kit.MotionOff)
	const model = "GPT-6.2 Astra · routing group"
	const project = "Kong Workspace"
	sess := agentproto.Session{
		ID: "composer-layout", ProjectID: "workspace", Title: "调整窄窗口输入框底栏", Status: "idle", MessageCount: 1,
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex, Model: model, Effort: "xhigh"},
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: sess.ProjectID, Name: project, RootPath: root}},
		Sessions: []agentproto.Session{sess},
	})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "question", TurnID: "turn", Kind: "user", Text: "小窗口里，能不能把输入框底栏排整齐？", Completed: true},
		{ID: "answer", TurnID: "turn", Kind: "assistant", Phase: "final_answer", Text: "项目和分支靠左，模型、权限和用量靠右。", Completed: true},
	}
	limit := int64(100_000)
	sv.TokenUsage = &agentproto.TokenUsageSnapshot{LastTurnTotalTokens: 17_000, ModelContextWindow: &limit}

	tt := newTester(t, a)
	tt.SetDark(false)
	tx := a.tx()
	controls := []struct {
		role ui.AccessRole
		name string
	}{
		{ui.RoleButton, project}, // an existing chat's chip shows its device, it picks nothing
		{ui.RoleButton, branch},
		{ui.RoleButton, model + " · " + kit.AgentEffortLabel(tx, "xhigh")},
		{ui.RolePopUpButton, tx.AgentSandboxFullAccess()},
		{ui.RoleButton, tx.AgentContextTitle() + " " + tx.AgentContextUsedPct(17)},
	}
	layout := a.wsCtrl().EnsureLayout()
	win := layout.ActiveWindow()
	blk := layout.Blocks[win.FocusedBlockID]
	splitPane := func(t *testing.T, percent float32) {
		t.Helper()
		if parent := kit.FindSplitParent(win.Layers[0].Layout, blk.ID); parent != nil {
			parent.Percent = percent
		} else if id := layout.SplitBlockWithPercent(blk.ID, "horizontal", kit.BlockKindAgentChat, percent); id == "" {
			t.Fatal("could not split the chat pane")
		}
		win.FocusedBlockID = blk.ID
	}
	for _, tc := range []struct {
		name  string
		width float32
		split bool
	}{
		{name: "wide", width: 1432},
		{name: "narrow", width: 932},
		{name: "split", width: 1432, split: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.split {
				splitPane(t, 34)
			}
			tt.Resize(tc.width, 760)
			tt.Frame()
			saveSnapshot(t, tt, "composer-footer-"+tc.name)
			pane := blk.LastBounds
			if tc.split && pane.W > 400 {
				t.Fatalf("expected a narrow tiled chat pane, got %+v", pane)
			}
			var prev ui.Rect
			all := tt.AccessAll()
			for i, ctrl := range controls {
				var b ui.Rect
				for _, info := range all {
					if info.Role == ctrl.role && info.Name == ctrl.name && info.Bounds.X < pane.X+pane.W {
						b = info.Bounds
						break
					}
				}
				if b.W == 0 {
					t.Fatalf("missing %q in pane %+v, texts=%v", ctrl.name, pane, tt.Texts())
				}
				if b.W < 20 || b.X < pane.X || b.X+b.W > pane.X+pane.W {
					t.Errorf("%q is not fully available in the footer: %+v in pane %+v", ctrl.name, b, pane)
				}
				switch {
				case tc.split && i == 2:
					if b.Y < prev.Y+prev.H {
						t.Errorf("the full model group should move below the project group: %+v after %+v", b, prev)
					}
				case i > 0:
					if math.Abs(float64(b.Y-prev.Y)) > 1 || b.X < prev.X+prev.W-1 {
						t.Errorf("%q wrapped or overlaps the previous control: %+v after %+v", ctrl.name, b, prev)
					}
				}
				prev = b
			}
			if tc.split {
				tt.ClickAt(ui.Point{X: prev.X + prev.W/2, Y: prev.Y + prev.H/2})
				pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
				if !pv.ReqDeck.ContextPopoverOpen {
					t.Fatal("context usage button did not open the popover in the split pane")
				}
				tt.Key(0, ui.KeyEscape)
			}
		})
	}
	t.Run("overflow", func(t *testing.T) {
		splitPane(t, 22)
		tt.Resize(1360, 760)
		tt.Frame()
		pane := blk.LastBounds
		if pane.W > 260 {
			t.Fatalf("expected a very narrow pane, got %+v", pane)
		}
		modelControl, usageControl := controls[2], controls[4]
		modelBtn, ok := tt.AccessByRole(modelControl.role, modelControl.name)
		if !ok || modelBtn.Bounds.W < 32 {
			t.Fatalf("expected a usable model button at the leading edge: %+v", modelBtn.Bounds)
		}
		usageVisible := func() (ui.Rect, bool) {
			info, ok := tt.AccessByRole(usageControl.role, usageControl.name)
			b := info.Bounds
			return b, ok && b.W >= 32 && b.X >= pane.X && b.X+b.W <= pane.X+pane.W
		}
		if _, visible := usageVisible(); visible {
			t.Fatal("expected the last control to start beyond the scroll viewport")
		}
		x, y := pane.X+pane.W/2, modelBtn.Bounds.Y+modelBtn.Bounds.H/2
		tt.Scroll(ui.Point{X: x, Y: y}, 600, 0)
		b, visible := usageVisible()
		if !visible {
			t.Fatalf("horizontal scrolling did not reveal context usage: %+v in pane %+v", b, pane)
		}
		saveSnapshot(t, tt, "composer-footer-overflow-end")
		tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
		if !a.chatCtrl().State.EnsurePaneView(blk.ID).ReqDeck.ContextPopoverOpen {
			t.Fatal("context usage was visible but could not be opened after scrolling")
		}
		tt.Key(0, ui.KeyEscape)
		tt.Wheel(ui.Point{X: x, Y: y}, 0, -600, false, ui.Shift)
		tt.Advance(500 * time.Millisecond)
		startBtn, ok := tt.AccessByRole(modelControl.role, modelControl.name)
		if !ok || startBtn.Bounds != modelBtn.Bounds {
			t.Fatalf("Shift-wheel did not return to the leading controls: %+v, want %+v", startBtn.Bounds, modelBtn.Bounds)
		}
		saveSnapshot(t, tt, "composer-footer-overflow-start")
	})
}
