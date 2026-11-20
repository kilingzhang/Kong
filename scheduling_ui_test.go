package main

import (
	"fmt"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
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
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req protocol.Request) (protocol.Response, bool, error) {
		return protocol.Response{}, false, nil
	})
	_ = h
	tt.SetSize(1200, 760)
	tt.Frame()

	wl := a.ensureLayout()
	win := wl.activeWindow()
	if sb := a.findSwarmBoardBlockInWindow(win, sess.ID); sb != nil {
		t.Fatalf("expected no Swarm Board split in default single-model chat, found %s", sb.ID)
	}
	sv := a.agent.ensureSessionView(sess.ID)
	if a.effectiveSessionGoal(sv, sess) != nil {
		t.Fatalf("expected nil Goal in default session")
	}
	if orc := a.effectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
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
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)

	// Navigate settings directly to "integrations" where Execution Profiles live.
	for i, cat := range settingsCategories {
		if cat.id == "integrations" {
			a.settings.selected = i
			break
		}
	}

	ut := ui.NewTester(a.settingsView, 960, 720)
	ut.Frame()
	ut.Frame()

	tx := a.msg()
	// Verify all 5 built-in slots render.
	for _, slot := range []string{
		tx.SchedProfilesSlotInherit(),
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
	a.settings.profiles.pickerOpenID = agentsvc.ProfileSlotPlanner
	a.settings.profiles.pickerScope = agentsvc.DriverClaude
	ut.Frame()
	saveUITesterRenderSnapshot(t, ut, "02d-profiles-picker-zh")
	// Stage 2: drill into cross-engine model list and ensure Orchestration is NOT shown inside Settings -> Execution Profiles.
	a.settings.profiles.pickerListOpen = true
	ut.Frame()
	if _, ok := ut.Find(tx.ComposerPickerOrchestration()); ok {
		t.Fatalf("expected Orchestration scope hidden inside Settings Execution Profiles picker")
	}
	saveUITesterRenderSnapshot(t, ut, "02e-profiles-picker-stage2-zh")
	a.settings.profiles.closePicker()
	// Open Planner options drawer: Failover chain + collapsed Advanced (no Hetero switch on Planner).
	for _, prof := range a.executionProfilesList() {
		if prof.ID == agentsvc.ProfileSlotPlanner {
			a.settings.profiles.beginEdit(prof)
			break
		}
	}
	ut.Frame()
	saveUITesterRenderSnapshot(t, ut, "02f-profiles-drawer-zh")
	a.settings.profiles.cancelEdit()
	a.setLanguage("en")
	ut.Frame()

	// Verify Remote driver exposes localized ServerID input and editing preserves ServerID, DefaultSkills, AppendPrompt.
	seeded := agentsvc.ExecutionProfile{
		ID:                 "remote-gpu",
		ProviderInstanceID: "remote:gpu",
		Driver:             agentsvc.DriverRemote,
		ServerID:           "host:linux-gpu",
		Model:              "claude-opus-4-6",
		Effort:             "high",
		ServiceTier:        "standard",
		DefaultSkills:      []string{"test-value", "plain-language"},
		AppendPrompt:       "Keep diffs minimal.",
		FailoverChain:      []string{"planner"},
	}
	a.agentUpsertProfile(localServerID, seeded, nil)
	a.settings.profiles.beginEdit(seeded)
	ut.Frame()
	a.settings.profiles.draftModel = "claude-sonnet-4-6"
	a.commitExecutionProfileDraft()
	ut.Frame()
	var preserved *agentsvc.ExecutionProfile
	for _, prof := range a.executionProfilesList() {
		if prof.ID == "remote-gpu" {
			cp := prof
			preserved = &cp
			break
		}
	}
	if preserved == nil || preserved.ServerID != "host:linux-gpu" || len(preserved.DefaultSkills) != 2 || preserved.AppendPrompt != "Keep diffs minimal." || preserved.Model != "claude-sonnet-4-6" {
		t.Fatalf("expected edit/save to preserve ServerID, DefaultSkills, and AppendPrompt, got %+v", preserved)
	}
	a.agentDeleteProfile(localServerID, "remote-gpu", nil)

	// Create a custom profile via state & commit flow and verify CRUD.
	a.settings.profiles.beginCreate()
	a.settings.profiles.draftID = "fast-review"
	a.settings.profiles.draftDriver = agentsvc.DriverClaude
	a.settings.profiles.draftProvider = "claude:work"
	a.settings.profiles.draftModel = "claude-sonnet-4-6"
	a.settings.profiles.draftEffort = "high"
	a.settings.profiles.draftServiceTier = "fast"
	a.settings.profiles.draftHetero = true
	a.settings.profiles.draftFailover = "verifier, executor"
	ut.Frame()
	// Scroll Integrations settings down so Execution Profiles cards and editor are fully framed in snapshot.
	ut.Scroll(600, 360, 0, 1200)
	ut.Frame()

	saveUITesterRenderSnapshot(t, ut, "02-profiles-settings-en")

	a.commitExecutionProfileDraft()
	ut.Frame()

	foundCustom := false
	for _, prof := range a.executionProfilesList() {
		if prof.ID == "fast-review" {
			foundCustom = true
			if !prof.PreferHeteroAuthor {
				t.Fatalf("expected PreferHeteroAuthor=true on custom profile")
			}
			if len(prof.FailoverChain) != 2 || prof.FailoverChain[0] != "verifier" {
				t.Fatalf("unexpected FailoverChain: %+v", prof.FailoverChain)
			}
		}
	}
	if !foundCustom {
		t.Fatalf("expected created custom profile fast-review in executionProfilesList")
	}

	// Delete custom profile and verify removal.
	a.agentDeleteProfile(localServerID, "fast-review", nil)
	ut.Frame()
	for _, prof := range a.executionProfilesList() {
		if prof.ID == "fast-review" {
			t.Fatalf("expected custom profile fast-review to be deleted")
		}
	}
}

func TestOrchestratorUIAndSchedulerEventCards(t *testing.T) {
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req protocol.Request) (protocol.Response, bool, error) {
		return protocol.Response{}, false, nil
	})
	_ = h
	tt.SetSize(1200, 780)
	a.motion = int(motionOff)

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydrated = true
	sv.status = "idle"
	pv := a.agent.ensurePaneView(blkID)

	// 1. Slash command autocomplete includes /goal, /orchestrator, /orc, /swarm.
	tx := a.msg()
	items := a.buildAgentComposerPopupItems(a.ensureLayout().Blocks[blkID], pv, agentsvc.Project{}, false, "gpt-5.4", "medium", tx, agentComposerTrigger{kind: "/", query: ""})
	seenSlash := map[agentSlashCmdID]bool{}
	for _, it := range items {
		seenSlash[it.slashID] = true
	}
	for _, want := range []agentSlashCmdID{agentSlashGoal, agentSlashOrchestrator, agentSlashOrc, agentSlashSwarm} {
		if !seenSlash[want] {
			t.Fatalf("expected slash command %q in autocomplete", want)
		}
	}

	// 2. Verify Orchestration lives inside the shared composer Model·Effort picker (no standalone capsule).
	tt.Frame()
	if _, ok := tt.Find(tx.SchedOrcCapsuleLabel()); ok {
		t.Fatalf("expected no standalone Orchestrator capsule in default single-model composer")
	}
	pv.modelPickerOpen = true
	pv.modelListOpen = true
	pv.modelPickerScope = composerScopeOrchestration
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
	a.toggleFavoriteEngineModel(composerScopeOrchestration, orchestrationIDOrchestrator)
	pv.modelPickerScope = composerScopeFavorites
	tt.Frame()
	if _, ok := tt.Find(a.msg().SchedOrcCapsuleLabel()); !ok {
		t.Fatalf("expected starred Orchestrator to appear in Favorites")
	}
	a.toggleFavoriteEngineModel(composerScopeOrchestration, orchestrationIDOrchestrator)
	pv.modelPickerScope = composerScopeOrchestration
	tt.Frame()
	orchRowR, ok = tt.Find(a.msg().SchedOrcCapsuleLabel())
	if !ok {
		t.Fatalf("expected Orchestrator row in zh-Hans")
	}
	// Click Orchestrator row -> enables Orchestrator immediately using global profiles,
	// closes popover directly, and auto-opens the dedicated Orchestrator split pane.
	tt.ClickAt(orchRowR.X+orchRowR.W/2, orchRowR.Y+orchRowR.H/2)
	tt.Frame()
	if sv.orchestrator == nil || !sv.orchestrator.Enabled {
		t.Fatalf("expected clicking Orchestrator row to enable session orchestrator")
	}
	if pv.modelPickerOpen {
		t.Fatalf("expected clicking Orchestrator row to close picker popover directly")
	}
	if a.findOrchestratorBlockInWindow(a.ensureLayout().activeWindow(), sess.ID) == nil {
		t.Fatalf("expected clicking Orchestrator row to auto-open blockKindOrchestrator split pane")
	}
	// Clicking the active Orchestrator composer pill opens Stage 2 picker directly (no intermediate status card).
	pillR, ok := tt.Find(a.msg().SchedOrcCapsuleLabel() + " · " + a.msg().SchedOrcPhasePlan())
	if !ok {
		t.Fatalf("expected active Orchestrator pill in composer")
	}
	tt.ClickAt(pillR.X+pillR.W/2, pillR.Y+pillR.H/2)
	tt.Frame()
	if !pv.modelPickerOpen || !pv.modelListOpen {
		t.Fatalf("expected clicking active Orchestrator pill to open Stage 2 picker directly")
	}
	a.setLanguage("en")
	tt.Frame()

	// Switching back to a single model automatically disables Orchestrator.
	a.selectComposerEngineAndModel(a.msg(), a.ensureLayout().Blocks[blkID], pv, localServerID, agentsvc.EngineCodex, "gpt-5.4", false)
	tt.Frame()
	if sv.orchestrator != nil && sv.orchestrator.Enabled {
		t.Fatalf("expected selecting single model to disable Orchestrator")
	}

	a.setLanguage("en")
	pv.modelPickerOpen = false
	pv.modelListOpen = false
	a.triggerOrchestratorEnable(sess.ID, sv, agentsvc.ProfileSlotPlanner, agentsvc.ProfileSlotExecutor)
	sv.orchestrator.Phase = "execute"
	sv.orchestrator.InvocationsSinceHandoff = 4
	sv.orchestrator.ActivePlan = "# Implementation Plan\n\n## 1. Host Permission Probe\n- Unify **Screen Recording** and **Accessibility** checks in `internal/kongd/hostcap.go`.\n- Expose live permission status via `hostcap.status` RPC.\n\n## 2. Verification\n1. Run headless `go test`.\n2. Verify in isolated `cua-pool` macOS VM."
	sv.orchestratorSoftGateNotice = a.msg().SchedOrcSoftGateBanner()
	sv.schedulerEvents = []agentsvc.SchedulerEventMeta{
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
	sv.items = []*agentRenderItem{
		{ID: "u-1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Refactor scheduling UI cleanly"},
		{ID: "th-1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Analyzing layout and profile slots."},
		{
			ID: "se-1", TurnID: "t1", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Planner handed off to Executor", Output: "Plan approved: 4 steps across native UI surfaces.",
			SchedulerEvent: &agentsvc.SchedulerEventMeta{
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
			SchedulerEvent: &agentsvc.SchedulerEventMeta{
				Module: "orchestrator", EventKind: "soft_gate",
				FromPhase: "execute", ToPhase: "plan_review",
				Title: "Soft gate: plan review requested", Detail: "Executor wrapping up before returning to Planner.",
			},
		},
		{
			ID: "se-3", TurnID: "t1", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Worker hot-promoted to plan review", Output: "2 consecutive verification failures triggered Orchestrator promotion.",
			SchedulerEvent: &agentsvc.SchedulerEventMeta{
				Module: "swarm", EventKind: "scoped_edit_promote",
				ToPhase: "plan_review",
				Title:   "Worker hot-promoted to plan review", Detail: "2 consecutive verification failures triggered Orchestrator promotion.",
			},
		},
		{
			ID: "se-4", TurnID: "t1", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Failover switched to executor", Output: "429 rate limit on primary slot; rotated along FailoverChain.",
			SchedulerEvent: &agentsvc.SchedulerEventMeta{
				Module: "switch", EventKind: "failover",
				FromSlot: "planner", ToSlot: "executor",
				Title: "Failover switched to executor", Detail: "429 rate limit on primary slot; rotated along FailoverChain.",
			},
		},
		{ID: "a-1", TurnID: "t1", Kind: "assistant", Completed: true, Status: "completed", Text: "Implemented native scheduling UI surfaces."},
	}
	for _, it := range sv.items {
		sv.indexRenderItem(it)
	}
	sv.contentSeq++
	tt.Frame()

	// Verify chronological grouping keeps thoughts/tools separate across scheduler_event.
	groups := buildAgentTimelineGroups(sv.items[1 : len(sv.items)-1])
	if len(groups) != 6 {
		t.Fatalf("expected 6 separate chronological groups (thought, se1, cmd, se2, se3, se4), got %d", len(groups))
	}
	if groups[0].kind != agentTimelineThinking || groups[1].kind != agentTimelineSchedulerEvent || groups[2].kind != agentTimelineTools || groups[3].kind != agentTimelineSchedulerEvent {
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

	a.setLanguage("zh-Hans")
	tt.Frame()
	if _, ok := tt.Find(a.msg().SchedOrcPlanSection()); !ok {
		t.Fatalf("expected Orchestrator split pane Active Plan section in zh-Hans")
	}
	saveSchedulingRenderSnapshot(t, tt, "03d-orchestrator-split-zh")

	tt.SetDark(true)
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "03e-orchestrator-split-zh-dark")
	tt.SetDark(false)
	a.setLanguage("en")
	tt.Frame()

	// Disable Orchestrator and verify clean return to single-model state.
	a.triggerOrchestratorDisable(sess.ID, sv)
	tt.Frame()
	if orc := a.effectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
		t.Fatalf("expected Orchestrator disabled after triggerOrchestratorDisable")
	}
}

func TestGoalUICrossEngine(t *testing.T) {
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req protocol.Request) (protocol.Response, bool, error) {
		return protocol.Response{}, false, nil
	})
	_ = h
	tt.SetSize(1160, 720)
	a.motion = int(motionOff)

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydrated = true
	sv.status = "idle"
	sv.goal = &agentsvc.GoalState{
		Status:          "active",
		Objective:       "Complete Wave 2b native UI and pass all Stage 1 checks",
		MaxTurns:        12,
		UsedTurns:       5,
		MaxTokens:       200000,
		UsedTokens:      84000,
		TimeUsedSeconds: 420,
	}
	sv.contentSeq++
	tt.Frame()

	tx := a.msg()
	if _, ok := tt.Find("Complete Wave 2b native UI and pass all Stage 1 checks"); !ok {
		t.Fatalf("expected goal objective in Goal banner")
	}
	if _, ok := tt.Find(tx.AgentGoalPauseAction()); !ok {
		t.Fatalf("expected Pause button while goal is active")
	}

	// Pause -> verify Resume appears and paused-for-budget notice shows when budget_limited.
	a.triggerAgentGoalPause(sess.ID, sv)
	tt.Frame()
	if sv.goal == nil || sv.goal.Status != "paused" {
		t.Fatalf("expected goal status paused, got %+v", sv.goal)
	}
	if _, ok := tt.Find(tx.AgentGoalResumeAction()); !ok {
		t.Fatalf("expected Resume button when goal is paused")
	}

	sv.goal.Status = "budget_limited"
	sv.goal.UsedTurns = 12
	sv.contentSeq++
	tt.Frame()
	if _, ok := tt.Find(tx.AgentGoalPausedForBudget()); !ok {
		t.Fatalf("expected paused-for-budget notice when budget_limited")
	}

	saveSchedulingRenderSnapshot(t, tt, "04-goal-banner-en")

	// Resume -> active, then Clear -> nil.
	a.triggerAgentGoalResume("", sess.ID, sv)
	tt.Frame()
	if sv.goal == nil || sv.goal.Status != "active" {
		t.Fatalf("expected goal status active after resume")
	}
	a.triggerAgentGoalClear("", sess.ID, sv)
	tt.Frame()
	if sv.goal != nil {
		t.Fatalf("expected nil goal after clear")
	}
}

func TestSwarmBoardSplitTrackScrollAndSlider(t *testing.T) {
	h, a, tt, proj, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req protocol.Request) (protocol.Response, bool, error) {
		return protocol.Response{}, false, nil
	})
	_ = h
	tt.SetSize(1280, 800)
	a.motion = int(motionOff)

	// Create two real PNG screenshots for the interactive before/after slider.
	beforePath := filepath.Join(proj.RootPath, "before-ui.png")
	afterPath := filepath.Join(proj.RootPath, "after-ui.png")
	_ = os.WriteFile(beforePath, makeM2TestPNG(120, 72, color.RGBA{R: 210, G: 130, B: 60, A: 255}), 0o644)
	_ = os.WriteFile(afterPath, makeM2TestPNG(120, 72, color.RGBA{R: 64, G: 162, B: 232, A: 255}), 0o644)

	msgs := make([]agentsvc.SwarmBoardMessage, 0, 26)
	for i := 1; i <= 24; i++ {
		text := fmt.Sprintf("Board update #%02d: verified module slice %d and synced cursor delta.", i, i)
		if i == 3 {
			text += "\nScreenshot: " + beforePath + " | Before layout fix"
		}
		if i == 18 {
			text += "\nScreenshot: " + afterPath + " | After 61.8% split polish"
		}
		msgs = append(msgs, agentsvc.SwarmBoardMessage{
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
	a.applyAgentSwarmBoardDelta(sess.ID, agentsvc.SwarmBoardDelta{
		SwarmID:              "swarm-w2b",
		LastSeq:              24,
		NeedsYouReason:       "Confirm release tag before pushing build",
		WaitingOnCoordinator: []string{"ui-builder", "verifier"},
		Plan: &agentsvc.SwarmPlan{
			Goal: "Wave 2b Multi-Engine Native UI",
			Mode: "adaptive",
		},
		Members: []agentsvc.SwarmMemberStatus{
			{Name: "coordinator", Role: "coordinator", DerivedStatus: "idle", Profile: agentsvc.ExecutionProfile{ID: "planner", Model: "claude-opus-4-6"}},
			{Name: "ui-builder", Role: "worker", Archetype: "complex_module", DerivedStatus: "working", Profile: agentsvc.ExecutionProfile{ID: "executor", Model: "gpt-5.3-codex-spark"}},
			{Name: "verifier", Role: "verifier", Archetype: "verify", DerivedStatus: "waiting_on_coordinator", Profile: agentsvc.ExecutionProfile{ID: "verifier", Model: "claude-sonnet-4-6", PreferHeteroAuthor: true}},
		},
		Messages: msgs,
	})
	tt.Frame()
	tt.Frame()

	// 1. Verify blockKindSwarmBoard opened automatically beside blockKindAgentChat at 61.8% : 38.2%.
	wl := a.ensureLayout()
	win := wl.activeWindow()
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
	sv := a.agent.ensureSessionView(sess.ID)
	if sv.swarmBoard.Plan.Mode != "strict" {
		t.Fatalf("expected mode=strict after click, got %q", sv.swarmBoard.Plan.Mode)
	}
	adaptR, _ := tt.Find(tx.SwarmBoardModeAdaptive())
	tt.ClickAt(adaptR.X+adaptR.W/2, adaptR.Y+adaptR.H/2)
	tt.Frame()
	if sv.swarmBoard.Plan.Mode != "adaptive" {
		t.Fatalf("expected mode=adaptive after click, got %q", sv.swarmBoard.Plan.Mode)
	}

	// 4. Test Screenshot interactive drag comparison slider (1:1 travel, no 2x doubling).
	st := a.ensureSwarmBoardUIState(sess.ID)
	sliderR, ok := tt.Find(tx.SwarmBoardSliderCompare())
	if !ok {
		t.Fatalf("expected Screenshot comparison slider")
	}
	origPos := st.sliderPos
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
	gotDelta := st.sliderPos - origPos
	if gotDelta <= 0.05 || math.Abs(float64(gotDelta-expectedDelta)) > 0.08 {
		t.Fatalf("expected ~1:1 slider drag delta %.2f, got %.2f (orig=%.2f now=%.2f sliderW=%.1f)", expectedDelta, gotDelta, origPos, st.sliderPos, sliderR.W)
	}

	saveSchedulingRenderSnapshot(t, tt, "05-swarm-board-split-en")

	// 5. Test TrackScroll frame-zero unpinning on Swarm Board across all 3 inputs:
	// mouse wheel up, small trackpad swipe up, and scrollbar drag up.
	if st.scroll.MaxY < 60 {
		t.Fatalf("expected scrollable Swarm Board log MaxY >= 60, got %.1f", st.scroll.MaxY)
	}
	if !st.pinnedBottom {
		t.Fatalf("expected Swarm Board initially pinned to bottom")
	}
	sbBounds := sbBlk.lastBounds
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
	if st.pinnedBottom {
		t.Fatalf("Swarm Board wheel up failed to unpin at frame zero")
	}
	tt.Wheel(scrollX, scrollY, 0, st.scroll.MaxY+600)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !st.pinnedBottom {
		t.Fatalf("Swarm Board wheel down failed to re-pin")
	}

	// 5b. Small trackpad swipe up.
	for i := 0; i < 5; i++ {
		tt.Scroll(scrollX, scrollY, 0, -8)
		tt.Frame()
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if st.pinnedBottom {
		t.Fatalf("Swarm Board small trackpad swipe up failed to unpin")
	}
	tt.Scroll(scrollX, scrollY, 0, st.scroll.MaxY+600)
	tt.Frame()
	if !st.pinnedBottom {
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
	if st.pinnedBottom {
		t.Fatalf("Swarm Board scrollbar drag up failed to unpin")
	}

	// 6. Test #seq jump actually scrolls to #2 and clears pendingJumpSeq.
	st.pinnedBottom = true
	st.scroll.Y = st.scroll.MaxY
	tt.Frame()
	beforeJumpY := st.scroll.Y
	a.swarmBoardJumpToSeq(sess.ID, 2)
	tt.Frame()
	tt.Frame()
	if st.highlightSeq != 2 {
		t.Fatalf("expected highlightSeq=2 after jump, got %d", st.highlightSeq)
	}
	if st.pendingJumpSeq != 0 {
		t.Fatalf("expected pendingJumpSeq cleared after jump resolution, got %d", st.pendingJumpSeq)
	}
	if st.scroll.Y >= beforeJumpY-40 {
		t.Fatalf("expected scroll.Y to jump upward toward #2, before=%.1f after=%.1f", beforeJumpY, st.scroll.Y)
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
	wl.closeBlock(sbBlk.ID)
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
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req protocol.Request) (protocol.Response, bool, error) {
		return protocol.Response{}, false, nil
	})
	_ = h
	tt.SetSize(1280, 800)
	a.motion = int(motionOff)

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydrated = true
	sv.status = "idle"
	sv.goal = &agentsvc.GoalState{
		Status:     "active",
		Objective:  "Verify zero idle timers with Animation Style Off",
		MaxTurns:   8,
		UsedTurns:  3,
		MaxTokens:  100000,
		UsedTokens: 32000,
	}
	a.triggerOrchestratorEnable(sess.ID, sv, agentsvc.ProfileSlotPlanner, agentsvc.ProfileSlotExecutor)
	sv.items = []*agentRenderItem{
		{ID: "u-off", TurnID: "t-off", Kind: "user", Completed: true, Status: "completed", Text: "Run motion-off check"},
		{
			ID: "se-off", TurnID: "t-off", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Phase handoff", Output: "Zero timers expected.",
			SchedulerEvent: &agentsvc.SchedulerEventMeta{
				Module: "orchestrator", EventKind: "phase_handoff",
				FromPhase: "plan", ToPhase: "execute",
				Title: "Phase handoff", Detail: "Zero timers expected.",
			},
		},
		{ID: "a-off", TurnID: "t-off", Kind: "assistant", Completed: true, Status: "completed", Text: "Verified."},
	}
	for _, it := range sv.items {
		sv.indexRenderItem(it)
	}
	a.applyAgentSwarmBoardDelta(sess.ID, agentsvc.SwarmBoardDelta{
		SwarmID: "swarm-off",
		LastSeq: 2,
		Plan:    &agentsvc.SwarmPlan{Goal: "Zero-timer Swarm check", Mode: "adaptive"},
		Members: []agentsvc.SwarmMemberStatus{
			{Name: "coordinator", Role: "coordinator", DerivedStatus: "working", Profile: agentsvc.ExecutionProfile{ID: "planner"}},
			{Name: "worker-1", Role: "worker", Archetype: "scoped_edit", DerivedStatus: "working", Profile: agentsvc.ExecutionProfile{ID: "executor"}},
		},
		Messages: []agentsvc.SwarmBoardMessage{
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
	h, a, tt, proj, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req protocol.Request) (protocol.Response, bool, error) {
		return protocol.Response{}, false, nil
	})
	_ = h
	tt.SetSize(1200, 760)
	a.motion = int(motionOff)

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydrated = true
	a.triggerOrchestratorEnable(sess.ID, sv, agentsvc.ProfileSlotPlanner, agentsvc.ProfileSlotExecutor)
	tt.Frame()

	// 1. applyAgentIndex updates live Orchestrator phase from backend snapshot (plan -> execute).
	updated := sess
	updated.Schedulers.Orchestrator = &agentsvc.OrchestratorState{
		Enabled:      true,
		Phase:        "execute",
		PlannerSlot:  agentsvc.ProfileSlotPlanner,
		ExecutorSlot: agentsvc.ProfileSlotExecutor,
	}
	a.applyAgentIndex(agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{proj},
		Sessions: []agentsvc.Session{updated},
	})
	tt.Frame()
	if sv.orchestrator == nil || sv.orchestrator.Phase != "execute" {
		t.Fatalf("expected applyAgentIndex to sync phase=execute, got %+v", sv.orchestrator)
	}

	// 2. Updating Planner/Executor slot while active preserves live phase=execute.
	a.triggerOrchestratorEnable(sess.ID, sv, agentsvc.ProfileSlotVerifier, agentsvc.ProfileSlotExecutor)
	if sv.orchestrator == nil || sv.orchestrator.Phase != "execute" || sv.orchestrator.PlannerSlot != agentsvc.ProfileSlotVerifier {
		t.Fatalf("expected active slot override to keep phase=execute and update planner slot, got %+v", sv.orchestrator)
	}

	// 3. Backend soft_gate scheduler_event sets soft-gate notice; phase_handoff -> plan_review clears it.
	a.applyAgentSchedulerEvent(sv, agentsvc.SessionEvent{
		Type:      "scheduler_event",
		SessionID: sess.ID,
		TurnID:    "t-sync",
		ItemID:    "se-sg",
		SchedulerEvent: &agentsvc.SchedulerEventMeta{
			Module:    "orchestrator",
			EventKind: "soft_gate",
			Title:     "Soft gate active",
			Detail:    "Finish tests then hand back to planner.",
		},
	})
	if sv.orchestratorSoftGateNotice != "Finish tests then hand back to planner." {
		t.Fatalf("expected soft-gate notice from scheduler_event, got %q", sv.orchestratorSoftGateNotice)
	}
	a.applyAgentSchedulerEvent(sv, agentsvc.SessionEvent{
		Type:      "scheduler_event",
		SessionID: sess.ID,
		TurnID:    "t-sync",
		ItemID:    "se-handoff",
		SchedulerEvent: &agentsvc.SchedulerEventMeta{
			Module:    "orchestrator",
			EventKind: "phase_handoff",
			FromPhase: "execute",
			ToPhase:   "plan_review",
			Title:     "Returned to planner",
		},
	})
	if sv.orchestrator == nil || sv.orchestrator.Phase != "plan_review" {
		t.Fatalf("expected phase_handoff to update phase=plan_review, got %+v", sv.orchestrator)
	}
	if sv.orchestratorSoftGateNotice != "" {
		t.Fatalf("expected soft-gate notice cleared on leaving execute, got %q", sv.orchestratorSoftGateNotice)
	}

	// 4. applyAgentHydrateResult with Orchestrator disabled clears sv.orchestrator.
	cleared := updated
	cleared.Schedulers.Orchestrator = nil
	a.applyAgentHydrateResult(agentsvc.HydrateResult{Session: cleared})
	if sv.orchestrator != nil {
		t.Fatalf("expected applyAgentHydrateResult to clear disabled orchestrator, got %+v", sv.orchestrator)
	}

	// 5. Global planner/executor ExecutionProfile edits feed availableComposerOrchestrations directly,
	// and draft panes carry pendingOrchestrationID until bound or switched back to a single model.
	pName, eName := a.orchestratorGlobalSlotModels(a.msg())
	if pName == "" || eName == "" {
		t.Fatalf("expected non-empty global slot model names, got planner=%q executor=%q", pName, eName)
	}
	draftBlk := &UIBlock{ID: "draft-orch-test"}
	draftPV := a.agent.ensurePaneView(draftBlk.ID)
	a.selectComposerOrchestration(draftBlk, draftPV, orchestrationIDOrchestrator, true)
	if id, _ := a.activePaneOrchestration(draftBlk, draftPV, nil); id != orchestrationIDOrchestrator {
		t.Fatalf("expected draft pane to retain pendingOrchestrationID=%q, got %q", orchestrationIDOrchestrator, id)
	}
	a.selectComposerEngineAndModel(a.msg(), draftBlk, draftPV, localServerID, agentsvc.EngineCodex, "gpt-5.4", true)
	if id, _ := a.activePaneOrchestration(draftBlk, draftPV, nil); id != "" {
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
		act, arg, mode, ok := parseAgentSwarmCommand(tc.prompt)
		if !ok || act != tc.wantAction || arg != tc.wantArg || mode != tc.wantMode {
			t.Fatalf("parseAgentSwarmCommand(%q) = (%q,%q,%q,%v), want (%q,%q,%q,true)", tc.prompt, act, arg, mode, ok, tc.wantAction, tc.wantArg, tc.wantMode)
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
		act, pl, ex, ok := parseAgentOrchestratorCommand(tc.prompt)
		if !ok || act != tc.wantAction || pl != tc.wantPlan || ex != tc.wantExec {
			t.Fatalf("parseAgentOrchestratorCommand(%q) = (%q,%q,%q,%v), want (%q,%q,%q,true)", tc.prompt, act, pl, ex, ok, tc.wantAction, tc.wantPlan, tc.wantExec)
		}
	}
}

func TestSwarmBoardHydrateDeltaAndCursorPaging(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)

	// Verify single-in-flight cursor-paging guard and monotonic after_seq tracking.
	sv := a.agent.ensureSessionView("sess-page")
	a.applyAgentSwarmBoardDelta("sess-page", agentsvc.SwarmBoardDelta{
		SwarmID: "swarm-page",
		LastSeq: 2,
		HasMore: true,
		Plan:    &agentsvc.SwarmPlan{Goal: "Paged board", Mode: "adaptive"},
		Messages: []agentsvc.SwarmBoardMessage{
			{Seq: 1, SwarmID: "swarm-page", Sender: "coordinator", Text: "msg 1"},
			{Seq: 2, SwarmID: "swarm-page", Sender: "worker-1", Text: "msg 2"},
		},
	})
	if sv.swarmBoard == nil || !sv.swarmBoard.HasMore || sv.swarmBoard.LastSeq != 2 {
		t.Fatalf("expected first cursor page merged with HasMore=true LastSeq=2, got %+v", sv.swarmBoard)
	}

	// Second cursor page merges cleanly and clears HasMore.
	a.applyAgentSwarmBoardDelta("sess-page", agentsvc.SwarmBoardDelta{
		SwarmID:  "swarm-page",
		AfterSeq: 2,
		LastSeq:  3,
		HasMore:  false,
		Messages: []agentsvc.SwarmBoardMessage{
			{Seq: 3, SwarmID: "swarm-page", Sender: "verifier", Text: "msg 3", Done: true},
		},
	})
	if sv.swarmBoard.HasMore || sv.swarmBoard.LastSeq != 3 || len(sv.swarmBoard.Messages) != 3 {
		t.Fatalf("expected second cursor page merged cleanly, got HasMore=%v LastSeq=%d len=%d", sv.swarmBoard.HasMore, sv.swarmBoard.LastSeq, len(sv.swarmBoard.Messages))
	}

	// Verify single-in-flight guard blocks duplicate concurrent delta fetches.
	sv.swarmDeltaInFlight = true
	sv.swarmDeltaLastAfterSeq = 3
	a.requestSwarmBoardDeltaOnce("sess-page", "swarm-page", 3)
	if sv.swarmDeltaLastAfterSeq != 3 {
		t.Fatalf("expected in-flight guard to keep cursor unchanged")
	}
}
