package main

import (
	"kong/internal/agentproto"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestSideChatComposerKeepsControlsOnOneRow(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.material = 1
	a.prefs.Interface.Material = 1
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Workspace", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "Main thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Progress"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	gitDir := filepath.Join(h.repoDir, ".git")
	if err := os.Mkdir(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/develop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wl := a.wsCtrl().EnsureLayout()
	parentBlock := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	parentBlock.SessionID = parent.ID
	sideBlockID := a.companion().OpenSideChatPane(side.ID, parentBlock.ID)
	if sideBlockID == "" {
		t.Fatal("could not open side chat panel")
	}
	const model = "DeepSeek V4.1 Flash 1017 · CodeMaker"
	pv := a.chatCtrl().State.EnsurePaneView(sideBlockID)
	pv.PickerUI.ModelOverride = model
	pv.PickerUI.EffortOverride = "xhigh"
	pv.PickerUI.SandboxOverride = agentproto.RuntimeModeFullAccess
	ctxWindow := int64(100000)
	sv := a.chatCtrl().State.EnsureSessionView(side.ID)
	sv.TokenUsage = &agentproto.TokenUsageSnapshot{
		TotalTokens: 4000, LastTurnTotalTokens: 4000, ModelContextWindow: &ctxWindow,
	}

	tt := newTester(t, a)
	for _, tc := range []struct {
		name, locale string
		width        int
	}{
		{name: "narrow", locale: "zh-Hans", width: 1024},
		{name: "narrow-en", locale: "en", width: 1024},
		{name: "medium", locale: "zh-Hans", width: 1300},
		{name: "wide", locale: "zh-Hans", width: 1600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.prefs.Interface.Language = tc.locale
			tt.SetSize(tc.width, 740)
			tt.Frame()
			saveWorkspaceSnapshot(t, tt, "sidechat-composer-"+tc.name)

			tx := a.msg()
			modelName := model + " · " + kit.AgentEffortLabel(tx, "xhigh")
			modelButton, ok := tt.AccessByRole(ui.RoleButton, modelName)
			if !ok {
				t.Fatalf("model picker %q missing", modelName)
			}
			if tc.name == "wide" {
				effortText, ok := tt.Find(kit.AgentEffortLabel(tx, "xhigh"))
				if !ok || effortText.W < 23 || effortText.X < modelButton.Bounds.X {
					t.Fatalf("reasoning effort clipped in wide footer: %+v", effortText)
				}
			}
			for _, name := range []string{tx.AgentSandboxFullAccess(), tx.AgentContextTitle() + " " + tx.AgentContextUsedPct(4)} {
				var control ui.Rect
				for _, info := range tt.AccessAll() {
					if info.Name == name && info.Bounds.X > modelButton.Bounds.X {
						control = info.Bounds
						break
					}
				}
				if control.W <= 0 || control.H <= 0 {
					t.Fatalf("%q missing beside model picker at %+v", name, modelButton.Bounds)
				}
				modelCenterY := modelButton.Bounds.Y + modelButton.Bounds.H/2
				if math.Abs(float64(control.Y+control.H/2-modelCenterY)) > 1 || control.X < modelButton.Bounds.X+modelButton.Bounds.W-1 {
					t.Fatalf("%q at %+v must sit beside model picker at %+v", name, control, modelButton.Bounds)
				}
				if tc.name == "narrow" {
					tt.ClickAt(control.X+control.W/2, control.Y+control.H/2)
					if name == tx.AgentSandboxFullAccess() && !tt.HasText(tx.AgentSandboxReadOnly()) {
						t.Fatal("compact permission picker did not show its options")
					}
					if name != tx.AgentSandboxFullAccess() && !pv.ReqDeck.ContextPopoverOpen {
						t.Fatal("context usage button did not open its popover")
					}
					tt.Key(0, ui.KeyEscape)
					tt.Frame()
				}
			}
		})
	}
}
