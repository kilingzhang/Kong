package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func hoverCardPopupContainsText(tt *testpreview.Tester, card ui.AccessInfo, text string) bool {
	for _, info := range tt.AccessAll() {
		if info.Name != text || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		if info.Bounds.X >= card.Bounds.X-1 &&
			info.Bounds.X+info.Bounds.W <= card.Bounds.X+card.Bounds.W+1 &&
			info.Bounds.Y >= card.Bounds.Y-1 &&
			info.Bounds.Y+info.Bounds.H <= card.Bounds.Y+card.Bounds.H+1 {
			return true
		}
	}
	return false
}

func TestSidebarHoverPreviewUpdatesAfterModelAndAgentSwitch(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	gw := a.setTestAgentService(h.svc)

	gw.Handle("agent.session.set_selection", func(context.Context, string, json.RawMessage) (any, error) {
		return nil, errors.New("simulated pending rpc")
	})
	gw.Handle("agent.orchestrator.enable", func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{
			"orchestrator": map[string]any{
				"enabled":       true,
				"phase":         "plan",
				"planner_slot":  agentproto.ProfileSlotPlanner,
				"executor_slot": agentproto.ProfileSlotExecutor,
			},
		}, nil
	})

	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentproto.ModelOption{
			{
				Model:                  "auto/deepseek-v4.1-flash",
				DisplayName:            "auto/deepseek-v4.1-flash",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high", "max"},
			},
			{
				Model:                  "gpt-5.4",
				DisplayName:            "GPT-5.4",
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	}
	a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{
		Installed: true,
		Account:   agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		Models: []agentproto.ModelOption{
			{
				Model:       "gemini-pro-orchestrator-neon",
				DisplayName: "Orchestrator (Neon)",
			},
		},
	})

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	const s1Title = "Device Connection Status and Metrics"
	const s2Title = "Add Working Filter Icon"
	s1, _, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           s1Title,
		Engine:          agentproto.EngineCodex,
		Model:           "auto/deepseek-v4.1-flash",
		ReasoningEffort: "max",
	})
	if err != nil {
		t.Fatal(err)
	}
	s2, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     s2Title,
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatal(err)
	}
	nowMs := time.Now().UnixMilli()
	startedMs := nowMs - int64(27*time.Minute/time.Millisecond)
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == s1.ID {
			snap.Sessions[i].Status = "running"
			snap.Sessions[i].MessageCount = 12
			snap.Sessions[i].TurnStartedAt = &startedMs
			snap.Sessions[i].UpdatedAt = nowMs
		} else if snap.Sessions[i].ID == s2.ID {
			snap.Sessions[i].MessageCount = 1
			snap.Sessions[i].UpdatedAt = nowMs - 1000
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true

	sv1 := a.chatCtrl().State.EnsureSessionView(s1.ID)
	sv1.Hydration.Hydrated = true
	sv2 := a.chatCtrl().State.EnsureSessionView(s2.ID)
	sv2.Hydration.Hydrated = true

	tt := newTester(t, a)
	tt.SetSize(1180, 760)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	tx := a.msg()
	codexLabel := a.settingsCtrl().EngineDisplayLabel(tx, agentproto.EngineCodex)
	agyLabel := a.settingsCtrl().EngineDisplayLabel(tx, agentproto.EngineAntigravity)
	initialModelText := "auto/deepseek-v4.1-flash · " + kit.AgentEffortLabel(tx, "max")

	hoverRow := func() ui.AccessInfo {
		t.Helper()
		var row ui.AccessInfo
		foundRow := false
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == s1Title && info.Bounds.X < 300 && info.Bounds.H > 0 {
				row, foundRow = info, true
				break
			}
		}
		if !foundRow {
			t.Fatalf("missing sidebar row %q; texts=%v", s1Title, tt.Texts())
		}
		tt.Move(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		card, ok := tt.AccessByRole(ui.RolePopup, s1Title)
		if !ok {
			t.Fatalf("missing hover card popup for %q; texts=%v", s1Title, tt.Texts())
		}
		return card
	}

	// 1. Initial hover shows Codex + auto/deepseek-v4.1-flash · 最高.
	card := hoverRow()
	if !hoverCardPopupContainsText(tt, card, codexLabel) || !hoverCardPopupContainsText(tt, card, initialModelText) {
		t.Fatalf("expected initial hover card %q / %q; texts=%v", codexLabel, initialModelText, tt.Texts())
	}

	// 2. Cross-engine switch on started running session to Antigravity Orchestrator (Neon) updates preview immediately.
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	blk := a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	a.chatCtrl().SelectComposerEngineAndModel(tx, blk, pv, localServerID, agentproto.EngineAntigravity, "gemini-pro-orchestrator-neon", true)
	tt.Frame()
	click(t, tt, tx.AgentSwitchConfirmAction())
	tt.Frame()

	card = hoverRow()
	if !hoverCardPopupContainsText(tt, card, agyLabel) || !hoverCardPopupContainsText(tt, card, "Orchestrator (Neon)") {
		t.Fatalf("expected updated hover card %q / %q after cross-engine switch; texts=%v", agyLabel, "Orchestrator (Neon)", tt.Texts())
	}
	if hoverCardPopupContainsText(tt, card, "auto/deepseek-v4.1-flash") || hoverCardPopupContainsText(tt, card, initialModelText) || hoverCardPopupContainsText(tt, card, kit.AgentEffortLabel(tx, "max")) {
		t.Fatalf("stale Codex model/effort remained in hover card after switch; access=%+v", tt.AccessAll())
	}

	// 3. Switch active pane to s2 (persisting s1 overrides in SavedPane) and hover s1: still shows Orchestrator (Neon).
	a.chatCtrl().BindActivePaneToSession(s2.ID)
	tt.Frame()

	card = hoverRow()
	if !hoverCardPopupContainsText(tt, card, agyLabel) || !hoverCardPopupContainsText(tt, card, "Orchestrator (Neon)") {
		t.Fatalf("expected saved pane overrides for s1 to persist in hover card while s2 is active; texts=%v", tt.Texts())
	}

	// 4. Switch back to s1 and stage a same-engine model/effort override; card updates immediately before RPC returns.
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	win = a.wsCtrl().EnsureLayout().ActiveWindow()
	blk = a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID]
	pv = a.chatCtrl().State.EnsurePaneView(blk.ID)
	a.chatCtrl().SelectComposerEngineAndModel(tx, blk, pv, localServerID, agentproto.EngineCodex, "gpt-5.4", true)
	tt.Frame()
	click(t, tt, tx.AgentSwitchConfirmAction())
	pv.PickerUI.EffortOverride = "low"
	tt.Frame()

	wantSameEngineModel := "GPT-5.4 · " + kit.AgentEffortLabel(tx, "low")
	card = hoverRow()
	if !hoverCardPopupContainsText(tt, card, codexLabel) || !hoverCardPopupContainsText(tt, card, wantSameEngineModel) {
		t.Fatalf("expected immediate same-engine preview update %q / %q before RPC returns; texts=%v", codexLabel, wantSameEngineModel, tt.Texts())
	}

	// 5. Enabling Orchestrator updates hover preview card to Orchestrator capsule label.
	a.chatCtrl().SelectComposerOrchestration(blk, pv, "orchestrator", true)
	tt.Frame()

	card = hoverRow()
	if !hoverCardPopupContainsText(tt, card, tx.SchedOrcCapsuleLabel()) {
		t.Fatalf("expected orchestrator label %q in hover card; texts=%v", tx.SchedOrcCapsuleLabel(), tt.Texts())
	}
	if hoverCardPopupContainsText(tt, card, wantSameEngineModel) {
		t.Fatalf("stale model label remained in hover card after enabling orchestrator")
	}
}
