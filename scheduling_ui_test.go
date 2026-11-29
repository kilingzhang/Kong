package main

import (
	chat "kong/internal/ui/chat"
	"fmt"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	settingsui "kong/internal/ui/settings"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
)

func saveSchedulingRenderSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("create snapshot %s: %v", name, err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode snapshot %s: %v", name, err)
	}
}

func saveUITesterRenderSnapshot(t *testing.T, ut *ui.Tester, name string) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ut.Frame()
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("create snapshot %s: %v", name, err)
	}
	defer f.Close()
	if err := png.Encode(f, ut.Image()); err != nil {
		t.Fatalf("encode snapshot %s: %v", name, err)
	}
}

func TestSchedulingUIDefaultSingleModelUnchanged(t *testing.T) {
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h
	tt.SetSize(1200, 760)
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if sb := a.findSwarmBoardBlockInWindow(win, sess.ID); sb != nil {
		t.Fatalf("expected no Swarm Board split in default single-model chat, found %s", sb.ID)
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	if a.chatCtrl().EffectiveSessionGoal(sv, sess) != nil {
		t.Fatalf("expected nil Goal in default session")
	}
	if orc := a.chatCtrl().EffectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
		t.Fatalf("expected Orchestrator inactive in default session")
	}
	tx := a.msg()
	if _, found := tt.Find(tx.SwarmBoardNeedsYou()); found {
		t.Fatalf("expected no Swarm alerts in default chat")
	}
	if _, found := tt.Find(tx.AgentGoalPauseAction()); found {
		t.Fatalf("expected no Goal banner in default chat")
	}
	if _, found := tt.Find(tx.SchedOrcCapsuleLabel()); found {
		t.Fatalf("expected no standalone Orchestrator capsule in default single-model composer for block %s", blkID)
	}

	saveSchedulingRenderSnapshot(t, tt, "01-default-chat-en")
}

func TestProfilesSettingsUI(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	// Navigate settings to "agents" -> "agent_profiles" subpage where Execution Profiles live.
	for i, cat := range settingsui.Categories {
		if cat.ID == "agents" {
			a.settings.Nav.Selected = i
			break
		}
	}
	a.settings.NavigateSubpage("agent_profiles")

	ut := ui.NewTester(a.settingsView, 960, 720)
	ut.Frame()
	ut.Frame()

	tx := a.msg()
	// Verify the 4 configurable built-in slots render (read-only Inherit row is intentionally hidden).
	if _, ok := ut.Find(tx.SchedProfilesSlotInherit()); ok {
		t.Fatalf("unexpected read-only slot %q in settings UI", tx.SchedProfilesSlotInherit())
	}
	for _, slot := range []string{
		tx.SchedProfilesSlotPlanner(),
		tx.SchedProfilesSlotExecutor(),
		tx.SchedProfilesSlotVerifier(),
		tx.SchedProfilesSlotResearcher(),
	} {
		if _, ok := ut.Find(slot); !ok {
			t.Fatalf("expected built-in profile slot %q in settings UI", slot)
		}
	}
	// Verify localized Hetero badge for verifier and full-access inheritance note.
	if _, ok := ut.Find(tx.SchedProfilesHeteroBadge()); !ok {
		t.Fatalf("expected localized Hetero badge on default verifier profile")
	}
	if _, ok := ut.Find(tx.SchedProfilesPermissionNote()); !ok {
		t.Fatalf("expected full-access permission inheritance note")
	}
	// Capture Built-in Slots card in Light EN, Dark EN, Light zh-Hans, and signature Model·Effort popover open!
	ut.Scroll(600, 360, 0, 820)
	ut.Frame()
	saveUITesterRenderSnapshot(t, ut, "02a-profiles-builtin-en")
	ut.SetDark(true)
	ut.Frame()
	saveUITesterRenderSnapshot(t, ut, "02b-profiles-builtin-dark")
	ut.SetDark(false)
	a.setLanguage("zh-Hans")
	ut.Frame()
	saveUITesterRenderSnapshot(t, ut, "02c-profiles-builtin-zh")
	// Open signature Model·Effort pixel-art popover (Stage 1) on Planner in zh-Hans!
	a.settings.Profiles.PickerOpenID = agentproto.ProfileSlotPlanner
	a.settings.Profiles.PickerScope = agentproto.DriverClaude
	ut.Frame()
	saveUITesterRenderSnapshot(t, ut, "02d-profiles-picker-zh")
	// Stage 2: drill into cross-engine model list and ensure Orchestration is NOT shown inside Settings -> Execution Profiles.
	a.settings.Profiles.PickerListOpen = true
	ut.Frame()
	if _, ok := ut.Find(tx.ComposerPickerOrchestration()); ok {
		t.Fatalf("expected Orchestration scope hidden inside Settings Execution Profiles picker")
	}
	saveUITesterRenderSnapshot(t, ut, "02e-profiles-picker-stage2-zh")
	a.settings.Profiles.ClosePicker()
	a.setLanguage("en")
	ut.Frame()

	// Verify unused Custom Profiles section is removed and built-in slot updates persist cleanly.
	if _, ok := ut.Find(tx.SchedProfilesCustomHeading()); ok {
		t.Fatalf("expected unused Custom Profiles section to be removed from settings UI")
	}
	a.chatCtrl().AgentUpsertProfile(localServerID, agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotExecutor,
		Driver:             agentproto.DriverClaude,
		ProviderInstanceID: "claude:default",
		Model:              "claude-sonnet-4-6",
		Effort:             "high",
	}, nil)
	ut.Frame()
	saveUITesterRenderSnapshot(t, ut, "02-profiles-settings-en")
}

func TestOrchestratorUIAndSchedulerEventCards(t *testing.T) {
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h
	tt.SetSize(1200, 780)
	a.motion = int(kit.MotionOff)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	// 1. Slash command autocomplete includes /goal, /orchestrator (searchable via "orc"), /swarm.
	tx := a.msg()
	items := a.chatCtrl().BuildAgentComposerPopupItems(chat.AgentComposerTriggerArgs{Blk: a.wsCtrl().EnsureLayout().Blocks[blkID], Pv: pv, EffModel: "gpt-5.4", ShownEffort: "medium", Tx: tx, Trig: chat.AgentComposerTrigger{Kind: "/", Query: ""}})
	seenSlash := map[chat.AgentSlashCmdID]bool{}
	for _, it := range items {
		seenSlash[it.SlashID] = true
	}
	for _, want := range []chat.AgentSlashCmdID{chat.AgentSlashGoal, chat.AgentSlashOrchestrator, chat.AgentSlashSwarm} {
		if !seenSlash[want] {
			t.Fatalf("expected slash command %q in autocomplete", want)
		}
	}
	orcItems := a.chatCtrl().BuildAgentComposerPopupItems(chat.AgentComposerTriggerArgs{Blk: a.wsCtrl().EnsureLayout().Blocks[blkID], Pv: pv, EffModel: "gpt-5.4", ShownEffort: "medium", Tx: tx, Trig: chat.AgentComposerTrigger{Kind: "/", Query: "orc"}})
	foundOrc := false
	for _, it := range orcItems {
		if it.SlashID == chat.AgentSlashOrchestrator {
			foundOrc = true
			break
		}
	}
	if !foundOrc {
		t.Fatalf("expected /orc query to match /orchestrator in autocomplete, got %+v", orcItems)
	}

	// 2. Verify Orchestration lives inside the shared composer Model·Effort picker (no standalone capsule).
	tt.Frame()
	if _, ok := tt.Find(tx.SchedOrcCapsuleLabel()); ok {
		t.Fatalf("expected no standalone Orchestrator capsule in default single-model composer")
	}
	pv.PickerUI.ModelPickerOpen = true
	pv.PickerUI.ModelListOpen = true
	pv.PickerUI.ModelPickerScope = chat.ComposerScopeOrchestration
	tt.Frame()
	if _, ok := tt.Find(tx.ComposerPickerOrchestration()); !ok {
		t.Fatalf("expected Orchestration navigation tab in composer picker")
	}
	orchRowR, ok := tt.Find(tx.SchedOrcCapsuleLabel())
	if !ok {
		t.Fatalf("expected Orchestrator row under Orchestration tab")
	}
	saveSchedulingRenderSnapshot(t, tt, "03a-orchestration-picker-en")

	a.setLanguage("zh-Hans")
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "03a-orchestration-picker-zh")

	// Star Orchestrator -> verify it appears in Favorites -> then unstar to keep prefs clean.
	a.toggleFavoriteEngineModel(chat.ComposerScopeOrchestration, chat.OrchestrationIDOrchestrator)
	pv.PickerUI.ModelPickerScope = chat.ComposerScopeFavorites
	tt.Frame()
	if _, ok := tt.Find(a.msg().SchedOrcCapsuleLabel()); !ok {
		t.Fatalf("expected starred Orchestrator to appear in Favorites")
	}
	a.toggleFavoriteEngineModel(chat.ComposerScopeOrchestration, chat.OrchestrationIDOrchestrator)
	pv.PickerUI.ModelPickerScope = chat.ComposerScopeOrchestration
	tt.Frame()
	orchRowR, ok = tt.Find(a.msg().SchedOrcCapsuleLabel())
	if !ok {
		t.Fatalf("expected Orchestrator row in zh-Hans")
	}
	// Click Orchestrator row -> enables Orchestrator immediately using global profiles,
	// closes popover directly, and auto-opens the dedicated Orchestrator split pane.
	tt.ClickAt(orchRowR.X+orchRowR.W/2, orchRowR.Y+orchRowR.H/2)
	tt.Frame()
	if sv.Orchestrator == nil || !sv.Orchestrator.Enabled {
		t.Fatalf("expected clicking Orchestrator row to enable session orchestrator")
	}
	if pv.PickerUI.ModelPickerOpen {
		t.Fatalf("expected clicking Orchestrator row to close picker popover directly")
	}
	if a.findOrchestratorBlockInWindow(a.wsCtrl().EnsureLayout().ActiveWindow(), sess.ID) == nil {
		t.Fatalf("expected clicking Orchestrator row to auto-open blockKindOrchestrator split pane")
	}
	// Clicking the active Orchestrator composer pill opens Stage 2 picker directly (no intermediate status card).
	if _, ok := tt.Find(a.msg().SchedOrcCapsuleLabel() + " · " + a.msg().SchedOrcPhasePlan()); ok {
		t.Fatalf("expected active Orchestrator composer pill not to show live phase status")
	}
	pillInfo, ok := tt.AccessByRole(ui.RoleButton, a.msg().SchedOrcCapsuleLabel())
	if !ok {
		t.Fatalf("expected active Orchestrator pill in composer")
	}
	tt.ClickAt(pillInfo.Bounds.X+pillInfo.Bounds.W/2, pillInfo.Bounds.Y+pillInfo.Bounds.H/2)
	tt.Frame()
	if !pv.PickerUI.ModelPickerOpen || !pv.PickerUI.ModelListOpen {
		t.Fatalf("expected clicking active Orchestrator pill to open Stage 2 picker directly")
	}
	a.setLanguage("en")
	tt.Frame()

	// Switching back to a single model automatically disables Orchestrator.
	a.chatCtrl().SelectComposerEngineAndModel(a.msg(), a.wsCtrl().EnsureLayout().Blocks[blkID], pv, localServerID, agentproto.EngineCodex, "gpt-5.4", false)
	tt.Frame()
	if sv.Orchestrator != nil && sv.Orchestrator.Enabled {
		t.Fatalf("expected selecting single model to disable Orchestrator")
	}

	a.setLanguage("en")
	pv.PickerUI.ModelPickerOpen = false
	pv.PickerUI.ModelListOpen = false
	a.chatCtrl().TriggerOrchestratorEnable(sess.ID, sv, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor)
	sv.Orchestrator.Phase = "execute"
	sv.Orchestrator.InvocationsSinceHandoff = 4
	sv.Orchestrator.ActivePlan = "# Implementation Plan\n\n## 1. Host Permission Probe\n- Unify **Screen Recording** and **Accessibility** checks in `internal/kongd/remotehost.go`.\n- Expose live permission status via `remotehost.status` RPC.\n\n## 2. Verification\n1. Run headless `go test`.\n2. Verify in isolated `cua-pool` macOS VM."
	sv.Sched.OrchestratorSoftGateNotice = a.msg().SchedOrcSoftGateBanner()
	sv.Sched.SchedulerEvents = []agentproto.SchedulerEventMeta{
		{
			Module: "orchestrator", EventKind: "phase_handoff",
			FromPhase: "plan", ToPhase: "execute",
			FromSlot: "planner", ToSlot: "executor",
			Title:       "Planner handed off to Executor",
			Detail:      "Plan approved: 3 steps across daemon and UI.",
			CreatedAtMs: 1795104000000,
		},
		{
			Module: "orchestrator", EventKind: "soft_gate",
			FromPhase: "execute", ToPhase: "plan_review",
			Title:       "Soft gate: plan review requested",
			Detail:      "Executor wrapping up before returning to Planner.",
			CreatedAtMs: 1795104120000,
		},
	}
	a.ensureOrchestratorSplitOpen(blkID, sess.ID)

	// 3. Seed strictly interleaved chronological timeline items:
	// thought -> phase_handoff -> command -> soft_gate -> scoped_edit_promote -> failover -> assistant.
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Refactor scheduling UI cleanly"},
		{ID: "th-1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Analyzing layout and profile slots."},
		{
			ID: "se-1", TurnID: "t1", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Planner handed off to Executor", Output: "Plan approved: 4 steps across native UI surfaces.",
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: "orchestrator", EventKind: "phase_handoff",
				FromPhase: "plan", ToPhase: "execute",
				FromSlot: "planner", ToSlot: "executor",
				Title: "Planner handed off to Executor", Detail: "Plan approved: 4 steps across native UI surfaces.",
			},
		},
		{ID: "cmd-1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "go test ./...", Output: "PASS"},
		{
			ID: "se-2", TurnID: "t1", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Soft gate: plan review requested", Output: "Executor wrapping up before returning to Planner.",
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: "orchestrator", EventKind: "soft_gate",
				FromPhase: "execute", ToPhase: "plan_review",
				Title: "Soft gate: plan review requested", Detail: "Executor wrapping up before returning to Planner.",
			},
		},
		{
			ID: "se-3", TurnID: "t1", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Worker hot-promoted to plan review", Output: "2 consecutive verification failures triggered Orchestrator promotion.",
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: "swarm", EventKind: "scoped_edit_promote",
				ToPhase: "plan_review",
				Title:   "Worker hot-promoted to plan review", Detail: "2 consecutive verification failures triggered Orchestrator promotion.",
			},
		},
		{
			ID: "se-4", TurnID: "t1", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Failover switched to executor", Output: "429 rate limit on primary slot; rotated along FailoverChain.",
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: "switch", EventKind: "failover",
				FromSlot: "planner", ToSlot: "executor",
				Title: "Failover switched to executor", Detail: "429 rate limit on primary slot; rotated along FailoverChain.",
			},
		},
		{ID: "a-1", TurnID: "t1", Kind: "assistant", Completed: true, Status: "completed", Text: "Implemented native scheduling UI surfaces."},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()

	// Verify chronological grouping keeps thoughts/tools separate across scheduler_event.
	groups := chat.BuildAgentTimelineGroups(sv.Items[1 : len(sv.Items)-1])
	if len(groups) != 6 {
		t.Fatalf("expected 6 separate chronological groups (thought, se1, cmd, se2, se3, se4), got %d", len(groups))
	}
	if groups[0].Kind != chat.AgentTimelineThinking || groups[1].Kind != chat.AgentTimelineSchedulerEvent || groups[2].Kind != chat.AgentTimelineTools || groups[3].Kind != chat.AgentTimelineSchedulerEvent {
		t.Fatalf("unexpected group ordering: %+v", groups)
	}

	// Verify 26pt collapsible header height and expand/collapse toggle.
	se1R, ok := tt.Find("Planner handed off to Executor")
	if !ok {
		t.Fatalf("expected scheduler_event card header in timeline")
	}
	if math.Abs(float64(se1R.H-26)) > 2.5 {
		t.Fatalf("expected ~26pt scheduler_event card header height, got %.1f", se1R.H)
	}
	tt.ClickAt(se1R.X+se1R.W/2, se1R.Y+se1R.H/2)
	tt.Frame()
	if _, ok := tt.Find("Plan approved: 4 steps across native UI surfaces."); !ok {
		t.Fatalf("expected scheduler_event card details after click expand")
	}

	saveSchedulingRenderSnapshot(t, tt, "03c-orchestrator-split-en")

	// Verify removed Orchestrator pane action bar buttons are absent.
	if _, ok := tt.Find(a.msg().SchedOrcConfigureRolesAction()); ok {
		t.Fatalf("expected Configure Roles button removed from Orchestrator pane")
	}
	if _, ok := tt.Find(a.msg().SchedOrcDisableAction()); ok {
		t.Fatalf("expected Disable button removed from Orchestrator pane")
	}
	if _, ok := tt.Find(a.msg().SchedOrcForceReviewAction()); ok {
		t.Fatalf("expected Force Review button removed from Orchestrator pane")
	}

	// Verify active running state shows Executing, while settled idle round after completion shows Finished (not Planning).
	sv.Status = "running"
	sv.ContentSeq++
	tt.Frame()
	if _, ok := tt.Find(a.msg().SchedOrcPhaseExecute()); !ok {
		t.Fatalf("expected Executing badge while Orchestrator execute turn is running")
	}

	sv.Status = "idle"
	sv.Orchestrator.Phase = "plan"
	sv.ContentSeq++
	tt.Frame()
	if _, ok := tt.Find(a.msg().SchedOrcPhaseFinished()); !ok {
		t.Fatalf("expected Finished badge once Orchestrator round settles to idle")
	}
	if _, ok := tt.Find(a.msg().SchedOrcPhasePlan()); ok {
		t.Fatalf("expected idle completed Orchestrator round not to display Planning badge")
	}

	a.setLanguage("zh-Hans")
	tt.Frame()
	if _, ok := tt.Find(a.msg().SchedOrcPhaseFinished()); !ok {
		t.Fatalf("expected zh-Hans 已结束 badge once Orchestrator round settles to idle")
	}
	if _, ok := tt.Find(a.msg().SchedOrcPhasePlan()); ok {
		t.Fatalf("expected zh-Hans idle completed Orchestrator round not to display 规划中 badge")
	}
	if _, ok := tt.Find(a.msg().SchedOrcPlanSection()); !ok {
		t.Fatalf("expected Orchestrator split pane Active Plan section in zh-Hans")
	}
	saveSchedulingRenderSnapshot(t, tt, "03d-orchestrator-split-zh")

	// Also render Tab 1 (Handoff Log) with real legacy + structured events to verify zero raw English leak & crisp 1-line milestones!
	sv.Sched.SchedulerEvents = append(sv.Sched.SchedulerEvents, agentproto.SchedulerEventMeta{
		Module: "orchestrator", EventKind: "phase_handoff", ReasonCode: "execute_to_review",
		FromPhase: "execute", ToPhase: "plan_review",
		Title:       "Handoff to planner review",
		Detail:      "[plan review due] Reached review cadence (12/12 invocations since handoff). Finish reporting completed steps, checks run, and remaining work, then call orc_enter_plan_mode.",
		CreatedAtMs: 1795104240000,
	})
	a.ensureOrchestratorPaneUIState(sess.ID).ActiveTab = 1
	tt.Frame()
	if _, ok := tt.Find("orc_enter_plan_mode"); ok {
		t.Fatalf("expected internal English prompt marker never to leak into Handoff Log UI")
	}
	saveSchedulingRenderSnapshot(t, tt, "03f-orchestrator-handoff-log-zh")
	a.ensureOrchestratorPaneUIState(sess.ID).ActiveTab = 0

	tt.SetDark(true)
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "03e-orchestrator-split-zh-dark")
	tt.SetDark(false)
	a.setLanguage("en")
	tt.Frame()

	// Disable Orchestrator and verify clean return to single-model state.
	a.chatCtrl().TriggerOrchestratorDisable(sess.ID, sv)
	tt.Frame()
	if orc := a.chatCtrl().EffectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
		t.Fatalf("expected Orchestrator disabled after triggerOrchestratorDisable")
	}
}

func TestOrchestratorSteerReminderRendersDirectlyBelowSteerMessage(t *testing.T) {
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h
	tt.SetSize(1080, 720)
	a.motion = int(kit.MotionOff)
	a.prefs.Developer.MinimalStream = true
	a.setLanguage("zh-Hans")

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-exec"
	sv.Orchestrator = &agentproto.OrchestratorState{
		Enabled:      true,
		Phase:        "execute",
		PlannerSlot:  agentproto.ProfileSlotPlanner,
		ExecutorSlot: agentproto.ProfileSlotExecutor,
		ActivePlan:   "1. Fix discovery",
	}
	sv.Sched.OrchestratorSoftGateNotice = a.msg().SchedOrcSoftGateBanner()
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-exec", Kind: "user", Completed: true, Status: "completed", Text: "Execute the approved plan and verify your changes."},
		{ID: "cmd-1", TurnID: "t-exec", Kind: "command", Completed: true, Status: "completed", Command: "go test ./internal/kongd"},
		{ID: "u-steer", TurnID: "t-exec", Kind: "user", Phase: "steer", Completed: true, Status: "completed", Text: "先确认服务异常退出时的注销逻辑"},
		{
			ID: "se-steer", TurnID: "t-exec", Kind: "scheduler_event", Completed: true, Status: "completed",
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: "orchestrator", EventKind: "soft_gate", ReasonCode: "user_interjection",
				FromPhase: "execute", ToPhase: "plan_review",
			},
		},
		{ID: "c-after", TurnID: "t-exec", Kind: "commentary", Phase: "commentary", Completed: true, Status: "completed", Text: "收尾当前测试后交回规划者。"},
		{ID: "cmd-2", TurnID: "t-exec", Kind: "command", Completed: false, Status: "running", Command: "go test ./internal/kongd -run TestDiscovery"},
	}
	sv.ContentSeq++
	tt.Frame()

	steerR, ok := tt.Find("先确认服务异常退出时的注销逻辑")
	if !ok {
		t.Fatalf("expected steer user bubble rendered")
	}
	reminderR, ok := tt.Find(a.msg().SchedOrcEventUserFollowUpTitle())
	if !ok {
		t.Fatalf("expected inline steer reminder card rendered in MinimalStream live mode")
	}
	afterR, ok := tt.Find("收尾当前测试后交回规划者。")
	if !ok {
		t.Fatalf("expected subsequent commentary rendered")
	}
	if !(steerR.Y < reminderR.Y && reminderR.Y < afterR.Y) {
		t.Fatalf("expected reminder card directly below steer bubble and above later commentary: steerY=%.1f reminderY=%.1f afterY=%.1f", steerR.Y, reminderR.Y, afterR.Y)
	}
	if _, ok := tt.Find(a.msg().SchedOrcSoftGateBanner()); ok {
		t.Fatalf("expected detached bottom soft-gate banner not to render in chat pane")
	}
}

func TestGoalUICrossEngine(t *testing.T) {
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h
	tt.SetSize(1160, 720)
	a.motion = int(kit.MotionOff)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	if _, _, err := h.svc.UpdateSessionAny(sess.ID, false, func(s *agentproto.Session) bool {
		s.Schedulers.Goal = &agentproto.GoalState{
			Status:    "active",
			Objective: "Complete Wave 2b native UI and pass all Stage 1 checks",
			MaxTurns:  12,
			MaxTokens: 200000,
		}
		return true
	}); err != nil {
		t.Fatalf("seed active goal on test service: %v", err)
	}
	sv.Goal = &agentproto.GoalState{
		Status:          "active",
		Objective:       "Complete Wave 2b native UI and pass all Stage 1 checks",
		MaxTurns:        12,
		UsedTurns:       5,
		MaxTokens:       200000,
		UsedTokens:      84000,
		TimeUsedSeconds: 420,
	}
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	tx := a.msg()
	objR, ok := tt.Find("Complete Wave 2b native UI and pass all Stage 1 checks")
	if !ok {
		t.Fatalf("expected goal objective in Goal banner")
	}
	if _, ok := tt.Find(tx.AgentGoalPauseAction()); !ok {
		t.Fatalf("expected Pause button while goal is active")
	}
	// Sticky-bottom check: even on a short/empty transcript, the Goal card stays anchored
	// directly above the composer in the lower portion of the viewport (not floating near the top).
	if objR.Y < 420 {
		t.Fatalf("expected sticky-bottom Goal card anchored above composer (Y>=420 on 720pt viewport), got Y=%.1f", objR.Y)
	}
	composerR, ok := tt.Find(tx.AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("expected composer placeholder visible below Goal card")
	}
	if !(objR.Y < composerR.Y && composerR.Y-(objR.Y+objR.H) < 90) {
		t.Fatalf("expected Goal card anchored directly above composer: goal=(y=%.1f,h=%.1f) composerY=%.1f", objR.Y, objR.H, composerR.Y)
	}

	// Pause -> verify Resume appears in place and paused-for-budget notice shows when budget_limited.
	a.chatCtrl().TriggerAgentGoalPause(sess.ID, sv)
	tt.Frame()
	if sv.Goal == nil || sv.Goal.Status != "paused" {
		t.Fatalf("expected goal status paused, got %+v", sv.Goal)
	}
	if _, ok := tt.Find(tx.AgentGoalResumeAction()); !ok {
		t.Fatalf("expected Resume button when goal is paused")
	}

	sv.Goal.Status = "budget_limited"
	sv.Goal.UsedTurns = 12
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find(tx.AgentGoalPausedForBudget()); !ok {
		t.Fatalf("expected paused-for-budget notice when budget_limited")
	}

	saveSchedulingRenderSnapshot(t, tt, "04-goal-banner-en")

	// Completed Goal + timeline lifecycle cards via real applyAgentHydrateResult (simulating
	// post-restart session hydration in zh-Hans & light/dark mode):
	// verify "Active goal set..." restores cleanly to "/goal 测试下 goal", Goal milestone cards
	// survive hydration with localized titles/previews & structured Summary/Evidence expansion,
	// and the completed Goal status card adopts success styling while staying sticky at bottom.
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		Goal: &agentproto.GoalState{
			Status:    "completed",
			Objective: "测试下 goal",
			UsedTurns: 1,
		},
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:        "tg-1",
				Status:        "completed",
				StartedAtMs:   1050,
				CompletedAtMs: 2500,
				Items: []agentproto.TurnItem{
					{
						ID: "g-u-1", Kind: "user", Status: "completed",
						Text: "Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified: 测试下 goal",
					},
					{
						ID: "g-ev-set", Kind: "scheduler_event", Status: "completed",
						Text: "Goal activated", Output: "Goal (Status: active | Turns: 0): 测试下 goal",
						SchedulerEvent: &agentproto.SchedulerEventMeta{
							Module:      "goal",
							EventKind:   "goal_set",
							Title:       "Goal activated",
							Detail:      "Goal (Status: active | Turns: 0): 测试下 goal",
							CreatedAtMs: 1000,
						},
					},
					{ID: "g-cmd-1", Kind: "command", Status: "completed", Command: "git status --short", Output: ""},
					{
						ID: "g-ev-done", Kind: "scheduler_event", Status: "completed",
						Text: "Goal completed", Output: "Summary: 已完成 goal 功能验证并确认工作区干净。\nEvidence: git status --short 退出码 0，调用 goal_complete 返回 completed。",
						SchedulerEvent: &agentproto.SchedulerEventMeta{
							Module:      "goal",
							EventKind:   "goal_completed",
							Title:       "Goal completed",
							Detail:      "Summary: 已完成 goal 功能验证并确认工作区干净。\nEvidence: git status --short 退出码 0，调用 goal_complete 返回 completed。",
							CreatedAtMs: 1900,
						},
					},
					{ID: "g-a-1", Kind: "assistant", Status: "completed", Text: "已完成 goal 功能测试，所有检查通过。"},
				},
			},
		},
	})
	a.setLanguage("zh-Hans")
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	zhTx := a.msg()
	if _, ok := tt.Find("Active goal set."); ok {
		t.Fatalf("expected internal Goal start prompt not to leak raw English in hydrated timeline")
	}
	if _, ok := tt.Find("/goal 测试下 goal"); !ok {
		t.Fatalf("expected hydrated Goal start prompt normalized back to /goal 测试下 goal")
	}
	if len(sv.Sched.SchedulerEvents) != 2 {
		t.Fatalf("expected hydrated schedulerEvents preserved on session view, got %d", len(sv.Sched.SchedulerEvents))
	}
	if _, ok := tt.Find(zhTx.SchedGoalEventSetTitle()); ok {
		t.Fatalf("expected redundant Goal activated strip not to render in timeline")
	}
	if _, ok := tt.Find("Goal activated"); ok {
		t.Fatalf("expected no raw English Goal activated title in zh-Hans mode")
	}
	if _, ok := tt.Find("Goal completed"); ok {
		t.Fatalf("expected no raw English Goal completed title in zh-Hans mode")
	}
	saveSchedulingRenderSnapshot(t, tt, "04b-goal-complete-zh-dark")

	// Also verify Light mode (matching default light Starlight Mist theme).
	tt.SetDark(false)
	a.prefs.Interface.Scheme = 1
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "04b-goal-complete-zh-light")

	// Goal completed summary & evidence are merged directly into the sticky bottom Goal card:
	// verify the merged Summary disclosure row is present and expands Evidence in place.
	summaryRow, ok := tt.Find(zhTx.SchedGoalEventSummaryLabel())
	if !ok {
		t.Fatalf("expected merged Summary disclosure row inside completed Goal card")
	}
	if summaryRow.Y < 420 {
		t.Fatalf("expected completed Goal card anchored at bottom above composer, got summaryRow.Y=%.1f", summaryRow.Y)
	}
	if _, ok := tt.Find(zhTx.SchedGoalEventEvidenceLabel()); ok {
		t.Fatalf("expected Evidence collapsed by default inside merged Goal card")
	}
	collapsedComposerH := pv.ComposerH
	tt.ClickAt(summaryRow.X+summaryRow.W/2, summaryRow.Y+summaryRow.H/2)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find(zhTx.SchedGoalEventEvidenceLabel()); !ok {
		t.Fatalf("expected localized Evidence label after expanding merged Goal card")
	}
	if pv.ComposerH <= collapsedComposerH+20 {
		t.Fatalf("expected sticky composer dock height to grow on Goal summary expand: before=%.1f after=%.1f", collapsedComposerH, pv.ComposerH)
	}
	saveSchedulingRenderSnapshot(t, tt, "04c-goal-complete-expanded-zh-light")

	// Active pursuing goal in light & dark mode (clean timeline without stale previous goal_completed strip),
	// plus long-transcript scroll check ensuring the Goal card remains sticky at bottom when scrolled to top.
	longItems := make([]*chat.AgentRenderItem, 0, 24)
	for i := 1; i <= 10; i++ {
		turnID := fmt.Sprintf("long-t-%d", i)
		longItems = append(longItems,
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("lu-%d", i), TurnID: turnID, Kind: "user", Completed: true, Status: "completed",
				Text: fmt.Sprintf("检查第 %d 步：确认长对话滚动时底部 Goal 卡片始终吸底固定。", i),
			},
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("la-%d", i), TurnID: turnID, Kind: "assistant", Completed: true, Status: "completed",
				Text: fmt.Sprintf("已完成第 %d 步分析与验证，下面继续下一阶段检查并保持上下文完整。", i),
			},
		)
	}
	sv.Items = longItems
	sv.Sched.SchedulerEvents = nil
	sv.ItemByID = nil
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.Goal = &agentproto.GoalState{
		Status:          "active",
		Objective:       "优化 Goal 卡片布局并补齐阶段回归验证",
		UsedTurns:       5,
		TimeUsedSeconds: 420,
	}
	sv.Status = "running"
	sv.ActiveTurnID = "long-t-10"
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	activeAtBottom, ok := tt.Find("优化 Goal 卡片布局并补齐阶段回归验证")
	if !ok {
		t.Fatalf("expected active Goal objective rendered")
	}
	if pv.Scroll.MaxY <= 80 {
		t.Fatalf("expected long transcript to overflow viewport, got MaxY=%.1f", pv.Scroll.MaxY)
	}
	// Scroll all the way up to the top of the transcript: sticky Goal card must remain at the exact same Y!
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = 0
	tt.Frame()
	tt.Frame()
	activeAtTop, ok := tt.Find("优化 Goal 卡片布局并补齐阶段回归验证")
	if !ok {
		t.Fatalf("expected sticky Goal card to remain visible when scrolled to top of long transcript")
	}
	if math.Abs(float64(activeAtTop.Y-activeAtBottom.Y)) > 1.0 {
		t.Fatalf("expected sticky Goal card Y unchanged across transcript scroll: bottomY=%.1f topY=%.1f", activeAtBottom.Y, activeAtTop.Y)
	}

	// Clean short timeline snapshots for active state (light & dark).
	sv.Items = []*chat.AgentRenderItem{
		{ID: "ga-u-1", TurnID: "ga-1", Kind: "user", Completed: true, Status: "completed", Text: "/goal 优化 Goal 卡片布局并补齐阶段回归验证"},
		{ID: "ga-cmd-1", TurnID: "ga-1", Kind: "command", Completed: true, Status: "completed", Command: "git status --short"},
	}
	sv.ItemByID = nil
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	pv.Creating.PinnedBottom = true
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "04d-goal-active-light-zh")

	tt.SetDark(true)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "04d-goal-active-dark-zh")

	tt.SetDark(false)
	a.prefs.Interface.Scheme = 0
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	a.setLanguage("en")
	tt.Frame()

	// Resume -> active, then Clear -> nil (and composerH shrinks back).
	sv.Goal.Status = "paused"
	sv.ContentSeq++
	tt.Frame()
	a.chatCtrl().TriggerAgentGoalResume("", sess.ID, sv)
	tt.Frame()
	if sv.Goal == nil || sv.Goal.Status != "active" {
		t.Fatalf("expected goal status active after resume")
	}
	withGoalComposerH := pv.ComposerH
	a.chatCtrl().TriggerAgentGoalClear("", sess.ID, sv)
	tt.Frame()
	tt.Frame()
	if sv.Goal != nil {
		t.Fatalf("expected nil goal after clear")
	}
	if pv.ComposerH >= withGoalComposerH-20 {
		t.Fatalf("expected sticky composer dock height to shrink after clearing Goal: before=%.1f after=%.1f", withGoalComposerH, pv.ComposerH)
	}
	if tt.FramePending() {
		t.Fatalf("expected zero idle FramePending with motionOff after clearing Goal")
	}
}

func TestGoalLifecycleVideo(t *testing.T) {
	outPath := strings.TrimSpace(os.Getenv("KONG_GOAL_VIDEO_OUT"))
	if outPath == "" {
		t.Skip("set KONG_GOAL_VIDEO_OUT to record Goal lifecycle video")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Fatalf("ffmpeg required: %v", err)
	}

	h, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h

	const (
		logicalW = 1120
		logicalH = 720
		scale    = float32(1.5)
		fps      = 30
	)
	tt.SetSize(logicalW, logicalH)
	tt.SetScale(scale)
	tt.SetDark(false)
	a.prefs.Interface.Scheme = 1
	a.motion = int(kit.MotionSnappy)
	a.setLanguage("zh-Hans")

	pw := int(math.Round(float64(logicalW) * float64(scale)))
	ph := int(math.Round(float64(logicalH) * float64(scale)))
	if pw%2 != 0 {
		pw++
	}
	if ph%2 != 0 {
		ph++
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("ffmpeg",
		"-y", "-loglevel", "error",
		"-f", "rawvideo", "-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", pw, ph),
		"-r", fmt.Sprintf("%d", fps),
		"-i", "pipe:0",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "19",
		"-pix_fmt", "yuv420p", "-movflags", "+faststart",
		outPath,
	)
	pipeR, pipeW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = pipeR
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		_ = pipeR.Close()
		_ = pipeW.Close()
		t.Fatal(err)
	}
	_ = pipeR.Close()

	frameBuf := make([]byte, pw*ph*4)
	writeFrame := func() {
		rgba := tt.Image()
		b := rgba.Bounds()
		clear(frameBuf)
		copyW := min(pw, b.Dx())
		copyH := min(ph, b.Dy())
		for y := 0; y < copyH; y++ {
			srcOff := y * rgba.Stride
			dstOff := y * pw * 4
			copy(frameBuf[dstOff:dstOff+copyW*4], rgba.Pix[srcOff:srcOff+copyW*4])
		}
		if _, wErr := pipeW.Write(frameBuf); wErr != nil {
			t.Fatalf("write video frame: %v", wErr)
		}
	}
	stepFrames := func(n int) {
		dt := time.Second / fps
		for i := 0; i < n; i++ {
			tt.Advance(dt)
			tt.Frame()
			writeFrame()
		}
	}

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "tg-v1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "gv-u-1", TurnID: "tg-v1", Kind: "user", Completed: true, Status: "completed", Text: "/goal 优化 Goal 卡片样式并验证渲染"},
		{ID: "gv-cmd-1", TurnID: "tg-v1", Kind: "command", Completed: true, Status: "completed", Command: "git status --short", Output: ""},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.Goal = &agentproto.GoalState{
		Status:          "active",
		Objective:       "优化 Goal 卡片样式并验证渲染",
		UsedTurns:       1,
		TimeUsedSeconds: 45,
	}
	sv.ContentSeq++
	tt.Frame()

	// 1. Active pursuing state with live orbit spinner & elapsed turns/time (no fake progress bar or token budget).
	stepFrames(35)
	sv.Goal.UsedTurns = 3
	sv.Goal.TimeUsedSeconds = 135
	sv.ContentSeq++
	stepFrames(40)

	// 2. Hover & click Pause -> paused state.
	if pauseR, ok := tt.Find(a.msg().AgentGoalPauseAction()); ok {
		tt.Move(pauseR.X+pauseR.W/2, pauseR.Y+pauseR.H/2)
		stepFrames(15)
		tt.ClickAt(pauseR.X+pauseR.W/2, pauseR.Y+pauseR.H/2)
		sv.Status = "idle"
		sv.ActiveTurnID = ""
		sv.ContentSeq++
	}
	stepFrames(50)

	// 3. Completed Goal with merged Summary & Evidence (collapsed).
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		Goal: &agentproto.GoalState{
			Status:    "completed",
			Objective: "测试下 goal",
			UsedTurns: 1,
		},
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:        "tg-done",
				Status:        "completed",
				StartedAtMs:   1795280700000,
				CompletedAtMs: 1795280768000,
				Items: []agentproto.TurnItem{
					{
						ID: "gd-u-1", Kind: "user", Status: "completed",
						Text: "Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified: 测试下 goal",
					},
					{
						ID: "gd-ev-set", Kind: "scheduler_event", Status: "completed",
						SchedulerEvent: &agentproto.SchedulerEventMeta{
							Module: "goal", EventKind: "goal_set", Title: "Goal activated",
							Detail: "Goal (Status: active | Turns: 0): 测试下 goal", CreatedAtMs: 1795280699000,
						},
					},
					{ID: "gd-cmd-1", Kind: "command", Status: "completed", Command: "git status --short"},
					{
						ID: "gd-ev-done", Kind: "scheduler_event", Status: "completed",
						SchedulerEvent: &agentproto.SchedulerEventMeta{
							Module: "goal", EventKind: "goal_completed", Title: "Goal completed",
							Detail:      "Summary: 已完成 goal 功能验证并确认工作区干净。\nEvidence: git status --short 退出码 0，调用 goal_complete 返回 completed。",
							CreatedAtMs: 1795280750000,
						},
					},
					{ID: "gd-a-1", Kind: "assistant", Status: "completed", Text: "已完成本次 goal 测试：\n\n1. 工具注册正常，单次调用 `goal_complete` 成功返回 `completed`。\n2. 工作区无多余改动，所有检查通过。"},
				},
			},
		},
	})
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.ContentSeq++
	stepFrames(55)

	// 5. Hover & click merged Summary row -> expand Summary + Evidence.
	if sumR, ok := tt.Find(a.msg().SchedGoalEventSummaryLabel()); ok {
		tt.Move(sumR.X+sumR.W/2, sumR.Y+sumR.H/2)
		stepFrames(15)
		tt.ClickAt(sumR.X+sumR.W/2, sumR.Y+sumR.H/2)
		stepFrames(65)
		// Collapse back.
		if sumR2, ok := tt.Find(a.msg().SchedGoalEventSummaryLabel()); ok {
			tt.ClickAt(sumR2.X+sumR2.W/2, sumR2.Y+sumR2.H/2)
		}
		tt.Move(40, 40)
		stepFrames(35)
	}

	// 6. Dark mode showcase (completed expanded, then clean active state in place).
	tt.SetDark(true)
	a.prefs.Interface.Scheme = 2
	if sumR, ok := tt.Find(a.msg().SchedGoalEventSummaryLabel()); ok {
		tt.ClickAt(sumR.X+sumR.W/2, sumR.Y+sumR.H/2)
	}
	stepFrames(55)

	sv.Items = []*chat.AgentRenderItem{
		{ID: "gv-dark-u-1", TurnID: "tg-dark", Kind: "user", Completed: true, Status: "completed", Text: "/goal 优化 Goal 卡片样式并验证渲染"},
		{ID: "gv-dark-cmd-1", TurnID: "tg-dark", Kind: "command", Completed: true, Status: "completed", Command: "git status --short"},
	}
	sv.Sched.SchedulerEvents = nil
	sv.ItemByID = nil
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.Goal = &agentproto.GoalState{
		Status:          "active",
		Objective:       "优化 Goal 卡片样式并验证渲染",
		UsedTurns:       4,
		TimeUsedSeconds: 185,
	}
	sv.Status = "running"
	sv.ActiveTurnID = "tg-dark"
	sv.ContentSeq++
	stepFrames(55)

	_ = pipeW.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("ffmpeg finish: %v", err)
	}
}

func TestSwarmBoardSplitTrackScrollAndSlider(t *testing.T) {
	h, a, tt, proj, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h
	tt.SetSize(1280, 800)
	a.motion = int(kit.MotionOff)

	// Create two real PNG screenshots for the interactive before/after slider.
	beforePath := filepath.Join(proj.RootPath, "before-ui.png")
	afterPath := filepath.Join(proj.RootPath, "after-ui.png")
	_ = os.WriteFile(beforePath, makeM2TestPNG(120, 72, color.RGBA{R: 210, G: 130, B: 60, A: 255}), 0o644)
	_ = os.WriteFile(afterPath, makeM2TestPNG(120, 72, color.RGBA{R: 64, G: 162, B: 232, A: 255}), 0o644)

	msgs := make([]agentproto.SwarmBoardMessage, 0, 26)
	for i := 1; i <= 24; i++ {
		text := fmt.Sprintf("Board update #%02d: verified module slice %d and synced cursor delta.", i, i)
		if i == 3 {
			text += "\nScreenshot: " + beforePath + " | Before layout fix"
		}
		if i == 18 {
			text += "\nScreenshot: " + afterPath + " | After 61.8% split polish"
		}
		msgs = append(msgs, agentproto.SwarmBoardMessage{
			Seq:         int64(i),
			SwarmID:     "swarm-w2b",
			Sender:      "ui-builder",
			Kind:        "message",
			Text:        text,
			Done:        i == 24,
			CreatedAtMs: time.Now().Add(-time.Duration(25-i) * time.Second).UnixMilli(),
		})
	}

	// Apply incremental SwarmBoardDelta (auto-opens 61.8% : 38.2% split).
	a.chatCtrl().ApplyAgentSwarmBoardDelta(sess.ID, agentproto.SwarmBoardDelta{
		SwarmID:              "swarm-w2b",
		LastSeq:              24,
		NeedsYouReason:       "Confirm release tag before pushing build",
		WaitingOnCoordinator: []string{"ui-builder", "verifier"},
		Plan: &agentproto.SwarmPlan{
			Goal: "Wave 2b Multi-Engine Native UI",
			Mode: "adaptive",
		},
		Members: []agentproto.SwarmMemberStatus{
			{Name: "coordinator", Role: "coordinator", DerivedStatus: "idle", Profile: agentproto.ExecutionProfile{ID: "planner", Model: "claude-opus-4-6"}},
			{Name: "ui-builder", Role: "worker", Archetype: "complex_module", DerivedStatus: "working", Profile: agentproto.ExecutionProfile{ID: "executor", Model: "gpt-5.3-codex-spark"}},
			{Name: "verifier", Role: "verifier", Archetype: "verify", DerivedStatus: "waiting_on_coordinator", Profile: agentproto.ExecutionProfile{ID: "verifier", Model: "claude-sonnet-4-6", PreferHeteroAuthor: true}},
		},
		Messages: msgs,
	})
	tt.Frame()
	tt.Frame()

	// 1. Verify blockKindSwarmBoard opened automatically beside blockKindAgentChat at 61.8% : 38.2%.
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	sbBlk := a.findSwarmBoardBlockInWindow(win, sess.ID)
	if sbBlk == nil {
		t.Fatalf("expected blockKindSwarmBoard to open automatically on active Swarm delta")
	}
	rootLayout := win.Layers[0].Layout
	if rootLayout == nil || rootLayout.Direction != "horizontal" || math.Abs(float64(rootLayout.Percent-61.8)) > 0.2 {
		t.Fatalf("expected 61.8%% : 38.2%% horizontal split, got dir=%q pct=%.2f", rootLayout.Direction, rootLayout.Percent)
	}

	tx := a.msg()
	// 2. Verify Needs you banner & calm Waiting on @coordinator indicator both render distinctly.
	if _, ok := tt.Find(tx.SwarmBoardNeedsYou()); !ok {
		t.Fatalf("expected Needs you banner")
	}
	if _, ok := tt.Find("Confirm release tag before pushing build"); !ok {
		t.Fatalf("expected NeedsYouReason text")
	}
	if _, ok := tt.Find(tx.SwarmBoardWaitingCoordFmt("ui-builder, verifier")); !ok {
		t.Fatalf("expected calm Waiting on @coordinator indicator")
	}

	// 3. Test Adaptive / Strict mode toggle.
	strictR, ok := tt.Find(tx.SwarmBoardModeStrict())
	if !ok {
		t.Fatalf("expected Strict mode button")
	}
	tt.ClickAt(strictR.X+strictR.W/2, strictR.Y+strictR.H/2)
	tt.Frame()
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	if sv.SwarmBoard.Plan.Mode != "strict" {
		t.Fatalf("expected mode=strict after click, got %q", sv.SwarmBoard.Plan.Mode)
	}
	adaptR, _ := tt.Find(tx.SwarmBoardModeAdaptive())
	tt.ClickAt(adaptR.X+adaptR.W/2, adaptR.Y+adaptR.H/2)
	tt.Frame()
	if sv.SwarmBoard.Plan.Mode != "adaptive" {
		t.Fatalf("expected mode=adaptive after click, got %q", sv.SwarmBoard.Plan.Mode)
	}

	// 4. Test Screenshot interactive drag comparison slider (1:1 travel, no 2x doubling).
	st := a.ensureSwarmBoardUIState(sess.ID)
	sliderR, ok := tt.Find(tx.SwarmBoardSliderCompare())
	if !ok {
		t.Fatalf("expected Screenshot comparison slider")
	}
	origPos := st.SliderPos
	midX := sliderR.X + sliderR.W*0.5
	midY := sliderR.Y + sliderR.H*0.5
	dragDX := float32(60)
	tt.Move(midX, midY)
	tt.Press(midX, midY)
	tt.Frame()
	tt.Move(midX+dragDX, midY)
	tt.Frame()
	tt.Release(midX+dragDX, midY)
	tt.Frame()
	expectedDelta := dragDX / sliderR.W
	gotDelta := st.SliderPos - origPos
	if gotDelta <= 0.05 || math.Abs(float64(gotDelta-expectedDelta)) > 0.08 {
		t.Fatalf("expected ~1:1 slider drag delta %.2f, got %.2f (orig=%.2f now=%.2f sliderW=%.1f)", expectedDelta, gotDelta, origPos, st.SliderPos, sliderR.W)
	}

	saveSchedulingRenderSnapshot(t, tt, "05-swarm-board-split-en")

	// 5. Test TrackScroll frame-zero unpinning on Swarm Board across all 3 inputs:
	// mouse wheel up, small trackpad swipe up, and scrollbar drag up.
	if st.Scroll.MaxY < 60 {
		t.Fatalf("expected scrollable Swarm Board log MaxY >= 60, got %.1f", st.Scroll.MaxY)
	}
	if !st.PinnedBottom {
		t.Fatalf("expected Swarm Board initially pinned to bottom")
	}
	sbBounds := sbBlk.LastBounds
	scrollX := sbBounds.X + sbBounds.W*0.5
	scrollY := sbBounds.Y + sbBounds.H - 120
	if sbBounds.W <= 0 {
		scrollX = 1040
		scrollY = 620
	}

	// 5a. Mouse wheel up.
	tt.Wheel(scrollX, scrollY, 0, -140)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if st.PinnedBottom {
		t.Fatalf("Swarm Board wheel up failed to unpin at frame zero")
	}
	tt.Wheel(scrollX, scrollY, 0, st.Scroll.MaxY+600)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !st.PinnedBottom {
		t.Fatalf("Swarm Board wheel down failed to re-pin")
	}

	// 5b. Small trackpad swipe up.
	for i := 0; i < 5; i++ {
		tt.Scroll(scrollX, scrollY, 0, -8)
		tt.Frame()
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if st.PinnedBottom {
		t.Fatalf("Swarm Board small trackpad swipe up failed to unpin")
	}
	tt.Scroll(scrollX, scrollY, 0, st.Scroll.MaxY+600)
	tt.Frame()
	if !st.PinnedBottom {
		t.Fatalf("Swarm Board trackpad swipe down failed to re-pin")
	}

	// 5c. Scrollbar drag up.
	trackX := sbBounds.X + sbBounds.W - 6
	if sbBounds.W <= 0 {
		trackX = 1280 - 6
	}
	thumbY := scrollY + 20
	tt.Move(trackX, thumbY)
	tt.Frame()
	tt.Press(trackX, thumbY)
	tt.Frame()
	tt.Move(trackX, thumbY-110)
	tt.Frame()
	tt.Release(trackX, thumbY-110)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if st.PinnedBottom {
		t.Fatalf("Swarm Board scrollbar drag up failed to unpin")
	}

	// 6. Test #seq jump actually scrolls to #2 and clears PendingJumpSeq.
	st.PinnedBottom = true
	st.Scroll.Y = st.Scroll.MaxY
	tt.Frame()
	beforeJumpY := st.Scroll.Y
	a.chatCtrl().SwarmBoardJumpToSeq(sess.ID, 2)
	tt.Frame()
	tt.Frame()
	if st.HighlightSeq != 2 {
		t.Fatalf("expected highlightSeq=2 after jump, got %d", st.HighlightSeq)
	}
	if st.PendingJumpSeq != 0 {
		t.Fatalf("expected pendingJumpSeq cleared after jump resolution, got %d", st.PendingJumpSeq)
	}
	if st.Scroll.Y >= beforeJumpY-40 {
		t.Fatalf("expected scroll.Y to jump upward toward #2, before=%.1f after=%.1f", beforeJumpY, st.Scroll.Y)
	}

	// 7. Test bilingual zh-Hans rendering and export PNG snapshot.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	zhTx := a.msg()
	if _, ok := tt.Find(zhTx.SwarmBoardNeedsYou()); !ok {
		t.Fatalf("expected zh-Hans Needs you label %q", zhTx.SwarmBoardNeedsYou())
	}
	saveSchedulingRenderSnapshot(t, tt, "06-swarm-board-split-zh")

	// 8. Test close & reopen cleanliness.
	a.closeSwarmBoardBlock(sbBlk)
	wl.CloseBlock(sbBlk.ID)
	tt.Frame()
	if a.findSwarmBoardBlockInWindow(win, sess.ID) != nil {
		t.Fatalf("expected Swarm Board closed")
	}
	reopenedID := a.ensureSwarmBoardSplitOpen(blkID, sess.ID)
	if reopenedID == "" || a.findSwarmBoardBlockInWindow(win, sess.ID) == nil {
		t.Fatalf("expected Swarm Board to reopen cleanly")
	}
}

func TestSchedulingUIAnimationStyleOffZeroTimers(t *testing.T) {
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h
	tt.SetSize(1280, 800)
	a.motion = int(kit.MotionOff)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Goal = &agentproto.GoalState{
		Status:     "active",
		Objective:  "Verify zero idle timers with Animation Style Off",
		MaxTurns:   8,
		UsedTurns:  3,
		MaxTokens:  100000,
		UsedTokens: 32000,
	}
	a.chatCtrl().TriggerOrchestratorEnable(sess.ID, sv, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-off", TurnID: "t-off", Kind: "user", Completed: true, Status: "completed", Text: "Run motion-off check"},
		{
			ID: "se-off", TurnID: "t-off", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Phase handoff", Output: "Zero timers expected.",
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: "orchestrator", EventKind: "phase_handoff",
				FromPhase: "plan", ToPhase: "execute",
				Title: "Phase handoff", Detail: "Zero timers expected.",
			},
		},
		{ID: "a-off", TurnID: "t-off", Kind: "assistant", Completed: true, Status: "completed", Text: "Verified."},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	a.chatCtrl().ApplyAgentSwarmBoardDelta(sess.ID, agentproto.SwarmBoardDelta{
		SwarmID: "swarm-off",
		LastSeq: 2,
		Plan:    &agentproto.SwarmPlan{Goal: "Zero-timer Swarm check", Mode: "adaptive"},
		Members: []agentproto.SwarmMemberStatus{
			{Name: "coordinator", Role: "coordinator", DerivedStatus: "working", Profile: agentproto.ExecutionProfile{ID: "planner"}},
			{Name: "worker-1", Role: "worker", Archetype: "scoped_edit", DerivedStatus: "working", Profile: agentproto.ExecutionProfile{ID: "executor"}},
		},
		Messages: []agentproto.SwarmBoardMessage{
			{Seq: 1, SwarmID: "swarm-off", Sender: "coordinator", Text: "Working on motion-off test"},
			{Seq: 2, SwarmID: "swarm-off", Sender: "worker-1", Text: "Checking zero timers"},
		},
	})

	// Settle initial layout frames.
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if tt.FramePending() {
		t.Fatalf("expected zero active animation timers and zero idle redraws (FramePending==false) when Animation Style is Off")
	}
}

func TestOrchestratorLiveSyncAndActiveSlotOverrides(t *testing.T) {
	h, a, tt, proj, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h
	tt.SetSize(1200, 760)
	a.motion = int(kit.MotionOff)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	a.chatCtrl().TriggerOrchestratorEnable(sess.ID, sv, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor)
	tt.Frame()

	// 1. applyAgentIndex updates live Orchestrator phase from backend snapshot (plan -> execute).
	updated, err := h.svc.UpdateSession(sess.ID, func(cur *agentproto.Session) {
		cur.Schedulers.Orchestrator = &agentproto.OrchestratorState{
			Enabled:      true,
			Phase:        "execute",
			PlannerSlot:  agentproto.ProfileSlotPlanner,
			ExecutorSlot: agentproto.ProfileSlotExecutor,
		}
	})
	if err != nil {
		t.Fatalf("update backend orchestrator phase: %v", err)
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{proj},
		Sessions: []agentproto.Session{updated},
	})
	tt.Frame()
	if sv.Orchestrator == nil || sv.Orchestrator.Phase != "execute" {
		t.Fatalf("expected applyAgentIndex to sync phase=execute, got %+v", sv.Orchestrator)
	}

	// 2. Updating Planner/Executor slot while active preserves live phase=execute.
	a.chatCtrl().TriggerOrchestratorEnable(sess.ID, sv, agentproto.ProfileSlotVerifier, agentproto.ProfileSlotExecutor)
	if sv.Orchestrator == nil || sv.Orchestrator.Phase != "execute" || sv.Orchestrator.PlannerSlot != agentproto.ProfileSlotVerifier {
		t.Fatalf("expected active slot override to keep phase=execute and update planner slot, got %+v", sv.Orchestrator)
	}

	// 3. Backend soft_gate scheduler_event sets soft-gate notice; phase_handoff -> plan_review clears it.
	a.chatCtrl().ApplyAgentSchedulerEvent(sv, agentproto.SessionEvent{
		Type:      "scheduler_event",
		SessionID: sess.ID,
		TurnID:    "t-sync",
		ItemID:    "se-sg",
		SchedulerEvent: &agentproto.SchedulerEventMeta{
			Module:    "orchestrator",
			EventKind: "soft_gate",
			Title:     "Soft gate active",
			Detail:    "Finish tests then hand back to planner.",
		},
	})
	if sv.Sched.OrchestratorSoftGateNotice != "Finish tests then hand back to planner." {
		t.Fatalf("expected soft-gate notice from scheduler_event, got %q", sv.Sched.OrchestratorSoftGateNotice)
	}
	a.chatCtrl().ApplyAgentSchedulerEvent(sv, agentproto.SessionEvent{
		Type:      "scheduler_event",
		SessionID: sess.ID,
		TurnID:    "t-sync",
		ItemID:    "se-handoff",
		SchedulerEvent: &agentproto.SchedulerEventMeta{
			Module:    "orchestrator",
			EventKind: "phase_handoff",
			FromPhase: "execute",
			ToPhase:   "plan_review",
			Title:     "Returned to planner",
		},
	})
	if sv.Orchestrator == nil || sv.Orchestrator.Phase != "plan_review" {
		t.Fatalf("expected phase_handoff to update phase=plan_review, got %+v", sv.Orchestrator)
	}
	if sv.Sched.OrchestratorSoftGateNotice != "" {
		t.Fatalf("expected soft-gate notice cleared on leaving execute, got %q", sv.Sched.OrchestratorSoftGateNotice)
	}

	// 4. applyAgentHydrateResult with Orchestrator disabled clears sv.Orchestrator.
	cleared := updated
	cleared.Schedulers.Orchestrator = nil
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{Session: cleared})
	if sv.Orchestrator != nil {
		t.Fatalf("expected applyAgentHydrateResult to clear disabled orchestrator, got %+v", sv.Orchestrator)
	}

	// 5. Global planner/executor ExecutionProfile edits feed availableComposerOrchestrations directly,
	// and draft panes carry pendingOrchestrationID until bound or switched back to a single model.
	pName, eName := a.orchestratorGlobalSlotModels(a.msg())
	if pName == "" || eName == "" {
		t.Fatalf("expected non-empty global slot model names, got planner=%q executor=%q", pName, eName)
	}
	draftBlk := &UIBlock{ID: "draft-orch-test"}
	draftPV := a.chatCtrl().State.EnsurePaneView(draftBlk.ID)
	a.chatCtrl().SelectComposerOrchestration(draftBlk, draftPV, chat.OrchestrationIDOrchestrator, true)
	if id, _ := a.chatCtrl().ActivePaneOrchestration(draftBlk, draftPV, nil); id != chat.OrchestrationIDOrchestrator {
		t.Fatalf("expected draft pane to retain pendingOrchestrationID=%q, got %q", chat.OrchestrationIDOrchestrator, id)
	}
	a.chatCtrl().SelectComposerEngineAndModel(a.msg(), draftBlk, draftPV, localServerID, agentproto.EngineCodex, "gpt-5.4", true)
	if id, _ := a.chatCtrl().ActivePaneOrchestration(draftBlk, draftPV, nil); id != "" {
		t.Fatalf("expected single-model switch to clear pendingOrchestrationID, got %q", id)
	}
	_ = blkID
}

func TestSchedulingSlashCommandParsingAndForwarding(t *testing.T) {
	// Verify /swarm subcommands never misparse status/post as start.
	casesSwarm := []struct {
		prompt     string
		wantAction string
		wantArg    string
		wantMode   string
	}{
		{"/swarm", "open", "", "adaptive"},
		{"/swarm status", "status", "", ""},
		{"/swarm post @verifier please run race tests", "post", "@verifier please run race tests", ""},
		{"/swarm stop", "stop", "", ""},
		{"/swarm mode strict", "mode", "", "strict"},
		{"/swarm refactor storage --strict", "start", "refactor storage", "strict"},
	}
	for _, tc := range casesSwarm {
		act, arg, mode, ok := orchestratorui.ParseSwarmCommand(tc.prompt)
		if !ok || act != tc.wantAction || arg != tc.wantArg || mode != tc.wantMode {
			t.Fatalf("ParseSwarmCommand(%q) = (%q,%q,%q,%v), want (%q,%q,%q,true)", tc.prompt, act, arg, mode, ok, tc.wantAction, tc.wantArg, tc.wantMode)
		}
	}

	// Verify /orc and /orchestrator subcommands never misparse status or explicit slots.
	casesOrc := []struct {
		prompt     string
		wantAction string
		wantPlan   string
		wantExec   string
	}{
		{"/orc", "toggle", "", ""},
		{"/orc status", "status", "", ""},
		{"/orc on planner executor", "enable", "planner", "executor"},
		{"/orchestrator off", "disable", "", ""},
		{"/orc review", "force_review", "", ""},
	}
	for _, tc := range casesOrc {
		act, pl, ex, ok := orchestratorui.ParseOrchestratorCommand(tc.prompt)
		if !ok || act != tc.wantAction || pl != tc.wantPlan || ex != tc.wantExec {
			t.Fatalf("ParseOrchestratorCommand(%q) = (%q,%q,%q,%v), want (%q,%q,%q,true)", tc.prompt, act, pl, ex, ok, tc.wantAction, tc.wantPlan, tc.wantExec)
		}
	}
}

func TestSwarmBoardHydrateDeltaAndCursorPaging(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	// Verify single-in-flight cursor-paging guard and monotonic after_seq tracking.
	sv := a.chatCtrl().State.EnsureSessionView("sess-page")
	a.chatCtrl().ApplyAgentSwarmBoardDelta("sess-page", agentproto.SwarmBoardDelta{
		SwarmID: "swarm-page",
		LastSeq: 2,
		HasMore: true,
		Plan:    &agentproto.SwarmPlan{Goal: "Paged board", Mode: "adaptive"},
		Messages: []agentproto.SwarmBoardMessage{
			{Seq: 1, SwarmID: "swarm-page", Sender: "coordinator", Text: "msg 1"},
			{Seq: 2, SwarmID: "swarm-page", Sender: "worker-1", Text: "msg 2"},
		},
	})
	if sv.SwarmBoard == nil || !sv.SwarmBoard.HasMore || sv.SwarmBoard.LastSeq != 2 {
		t.Fatalf("expected first cursor page merged with HasMore=true LastSeq=2, got %+v", sv.SwarmBoard)
	}

	// Second cursor page merges cleanly and clears HasMore.
	a.chatCtrl().ApplyAgentSwarmBoardDelta("sess-page", agentproto.SwarmBoardDelta{
		SwarmID:  "swarm-page",
		AfterSeq: 2,
		LastSeq:  3,
		HasMore:  false,
		Messages: []agentproto.SwarmBoardMessage{
			{Seq: 3, SwarmID: "swarm-page", Sender: "verifier", Text: "msg 3", Done: true},
		},
	})
	if sv.SwarmBoard.HasMore || sv.SwarmBoard.LastSeq != 3 || len(sv.SwarmBoard.Messages) != 3 {
		t.Fatalf("expected second cursor page merged cleanly, got HasMore=%v LastSeq=%d len=%d", sv.SwarmBoard.HasMore, sv.SwarmBoard.LastSeq, len(sv.SwarmBoard.Messages))
	}

	// Verify single-in-flight guard blocks duplicate concurrent delta fetches.
	sv.Sched.SwarmDeltaInFlight = true
	sv.Sched.SwarmDeltaLastAfterSeq = 3
	a.chatCtrl().RequestSwarmBoardDeltaOnce("sess-page", "swarm-page", 3)
	if sv.Sched.SwarmDeltaLastAfterSeq != 3 {
		t.Fatalf("expected in-flight guard to keep cursor unchanged")
	}
}
