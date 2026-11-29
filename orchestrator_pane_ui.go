package main

import (
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

const orchestratorSplitPct float32 = 61.8

const orchestratorDefaultStepLimit = 30

type orchestratorPaneUIState struct {
	scroll    ui.ScrollState
	dismissed bool
	activeTab int // 0 = Active Plan, 1 = Handoff Log
}

func (a *app) ensureOrchestratorPaneUIState(sessionID string) *orchestratorPaneUIState {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.orchestratorPaneUI == nil {
		sv.schedUI.orchestratorPaneUI = &orchestratorPaneUIState{}
	}
	return sv.schedUI.orchestratorPaneUI
}

// findOrchestratorBlockInWindow returns an existing blockKindOrchestrator owned by sessionID in win.
func (a *app) findOrchestratorBlockInWindow(win *WorkspaceWindow, sessionID string) *UIBlock {
	if win == nil || sessionID == "" {
		return nil
	}
	wl := a.ensureLayout()
	var ids []string
	for _, layer := range win.Layers {
		collectLeafBlockIDs(layer.Layout, &ids)
	}
	for _, id := range ids {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindOrchestrator && (blk.OwnerSessionID == sessionID || blk.SessionID == sessionID) {
			return blk
		}
	}
	return nil
}

func (a *app) ensureCompanionSplitOpen(
	chatBlockID, sessionID string,
	kind string,
	splitPct float32,
	findExisting func(*WorkspaceWindow, string) *UIBlock,
	focusExisting bool,
	onOpened func(),
) string {
	if strings.TrimSpace(sessionID) == "" {
		return ""
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if chatBlockID != "" {
		for _, w := range wl.Windows {
			var wIDs []string
			for _, l := range w.Layers {
				collectLeafBlockIDs(l.Layout, &wIDs)
			}
			for _, id := range wIDs {
				if id == chatBlockID {
					win = w
					break
				}
			}
		}
	}
	if win == nil {
		return ""
	}
	if existing := findExisting(win, sessionID); existing != nil {
		if onOpened != nil {
			onOpened()
		}
		if focusExisting {
			win.FocusedBlockID = existing.ID
		}
		a.invalidateAllWindows()
		return existing.ID
	}
	targetChatID := chatBlockID
	if targetChatID == "" {
		var ids []string
		for _, layer := range win.Layers {
			collectLeafBlockIDs(layer.Layout, &ids)
		}
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
				targetChatID = blk.ID
				break
			}
		}
	}
	if targetChatID == "" {
		return ""
	}
	newID := wl.splitBlockSideWithPercent(targetChatID, "right", kind, splitPct)
	if newID == "" {
		return ""
	}
	if newBlk := wl.Blocks[newID]; newBlk != nil {
		newBlk.Companion = true
		newBlk.SessionID = sessionID
		newBlk.OwnerSessionID = sessionID
		newBlk.OwnerChatBlockID = targetChatID
		if chatBlk := wl.Blocks[targetChatID]; chatBlk != nil {
			newBlk.ServerID = chatBlk.ServerID
			newBlk.ProjectID = chatBlk.ProjectID
		}
	}
	if onOpened != nil {
		onOpened()
	}
	a.invalidateAllWindows()
	return newID
}

// ensureOrchestratorSplitOpen opens a blockKindOrchestrator beside chatBlockID at a 61.8% : 38.2% split.
func (a *app) ensureOrchestratorSplitOpen(chatBlockID, sessionID string) string {
	return a.ensureCompanionSplitOpen(chatBlockID, sessionID, blockKindOrchestrator, orchestratorSplitPct, a.findOrchestratorBlockInWindow, true, func() {
		st := a.ensureOrchestratorPaneUIState(sessionID)
		st.dismissed = false
	})
}

func (a *app) maybeAutoOpenOrchestratorSplit(sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	st := a.ensureOrchestratorPaneUIState(sessionID)
	if st.dismissed {
		return
	}
	wl := a.ensureLayout()
	for _, win := range wl.Windows {
		if a.findOrchestratorBlockInWindow(win, sessionID) != nil {
			return
		}
		var ids []string
		for _, layer := range win.Layers {
			collectLeafBlockIDs(layer.Layout, &ids)
		}
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && !blk.Companion && blk.SessionID == sessionID {
				a.ensureOrchestratorSplitOpen(blk.ID, sessionID)
				return
			}
		}
	}
}

func (a *app) closeOrchestratorPaneBlock(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindOrchestrator {
		return
	}
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	if sessID != "" {
		st := a.ensureOrchestratorPaneUIState(sessID)
		st.dismissed = true
	}
}

func (a *app) orchestratorSlotProfileDetail(tx locales.Messages, slotID string) (modelLabel, effortLabel string) {
	want := strings.ToLower(strings.TrimSpace(slotID))
	if want == "" {
		want = agentproto.ProfileSlotPlanner
	}
	for _, prof := range a.settings.ExecutionProfilesList() {
		if strings.ToLower(strings.TrimSpace(prof.ID)) == want {
			modelLabel = a.settings.ProfileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
			if eff := strings.TrimSpace(prof.Effort); eff != "" {
				effortLabel = kit.AgentEffortLabel(tx, eff)
			}
			return modelLabel, effortLabel
		}
	}
	if want == agentproto.ProfileSlotExecutor {
		return tx.SchedProfilesSlotExecutor(), ""
	}
	return tx.SchedProfilesSlotPlanner(), ""
}

func orchestratorPhaseStageIndex(phase string) int {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "execute":
		return 1
	case "plan_review":
		return 2
	default:
		return 0
	}
}

func orchestratorPhaseTone(p kit.Palette, phase string) ui.Color {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "execute":
		return p.Success
	case "plan_review":
		return p.Warning
	default:
		return p.Accent
	}
}

func isInternalSchedulerHandoffPrompt(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if _, ok := extensionsui.ParseExtensionEventMessage(trimmed); ok {
		return false
	}
	return resourceDiagnosticPromptIncident(trimmed) != "" ||
		strings.HasPrefix(trimmed, "Execute the approved plan and verify your changes.") ||
		strings.HasPrefix(trimmed, "Executor handed back for planner review. Reason:") ||
		strings.HasPrefix(trimmed, "[plan review]") ||
		strings.HasPrefix(trimmed, "[plan review due]") ||
		strings.HasPrefix(trimmed, "Review the executor's changes") ||
		strings.HasPrefix(trimmed, "<kong_scheduler_context>") ||
		strings.HasPrefix(trimmed, "<kong_handoff_bundle>") ||
		strings.HasPrefix(trimmed, "Continue working on the active goal (") ||
		strings.HasPrefix(trimmed, "Goal review required (") ||
		strings.HasPrefix(trimmed, "Resume working on the active goal and call goal_complete(")
}

func humanizeOrchestratorSoftGateNotice(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isInternalPromptLeak(trimmed) ||
		trimmed == locales.In("en").SchedOrcSoftGateBanner() ||
		trimmed == locales.In("zh-Hans").SchedOrcSoftGateBanner() {
		return tx.SchedOrcSoftGateBanner()
	}
	return trimmed
}

func isInternalPromptLeak(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "[plan review due]") ||
		strings.Contains(lower, "reached review cadence") ||
		strings.Contains(lower, "orc_enter_plan_mode") ||
		strings.Contains(lower, "orc_exit_plan_mode") ||
		strings.Contains(lower, "handing back to planner") ||
		lower == "execution review requested"
}

func extractOneLineHeadline(raw string) string {
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#*-0123456789. "))
		if clean != "" {
			return clean
		}
	}
	return ""
}

func resourceMemoryLabel(n uint64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return fmt.Sprintf("%d B", n)
}

// resolveSchedulerEventCopy maps structured fixed-flow scheduler events (EventKind + ReasonCode +
// counters) to localized UI strings, keeping concise business summaries (e.g. plan headline or
// failure detail) while stripping internal LLM prompts and repetitive boilerplate.
func resolveSchedulerEventCopy(tx locales.Messages, meta *agentproto.SchedulerEventMeta, fallbackTitle, fallbackDetail string) (title, detail string) {
	title = strings.TrimSpace(fallbackTitle)
	detail = strings.TrimSpace(fallbackDetail)
	if meta != nil {
		if strings.TrimSpace(meta.Title) != "" {
			title = strings.TrimSpace(meta.Title)
		}
		if strings.TrimSpace(meta.Detail) != "" {
			detail = strings.TrimSpace(meta.Detail)
		}
		if meta.Module == "resource_protection" {
			title = tx.ResourceLimitExceeded()
			switch meta.EventKind {
			case "resource_paused":
				title = tx.ResourceLimitManual()
			case "resource_released":
				title = tx.ResourceLimitReleased()
			}
			if e := meta.ResourceUsage; e != nil {
				var readings []string
				if e.CPUExceeded {
					readings = append(readings, tx.ResourceCPUUsedFmt(fmt.Sprintf("%.1f", e.CPUPercent), fmt.Sprintf("%.1f", e.Limits.CPUPercent)))
				}
				if e.MemoryExceeded {
					readings = append(readings, tx.ResourceMemoryUsedFmt(resourceMemoryLabel(e.MemoryBytes), resourceMemoryLabel(e.Limits.MemoryBytes)))
				}
				detail = strings.Join(readings, " · ")
			}
			return title, detail
		}
		if isInternalPromptLeak(detail) {
			detail = ""
		}
		switch strings.ToLower(strings.TrimSpace(meta.ReasonCode)) {
		case "enabled":
			return tx.SchedOrcEventEnabledTitle(), ""
		case "disabled":
			return tx.SchedOrcEventDisabledTitle(), ""
		case "plan_to_execute":
			if strings.Contains(detail, "\n") {
				detail = extractOneLineHeadline(detail)
			}
			return tx.SchedOrcEventPlanToExecTitle(), detail
		case "execute_to_review":
			return tx.SchedOrcEventExecToReviewTitle(), detail
		case "review_cadence":
			return tx.SchedOrcEventCadenceTitle(), detail
		case "manual_review":
			return tx.SchedOrcEventManualReviewTitle(), detail
		case "user_interjection":
			return tx.SchedOrcEventUserFollowUpTitle(), detail
		case "two_failures":
			cnt := meta.FailureCount
			if cnt <= 0 {
				cnt = 2
			}
			return tx.SchedOrcEventTwoFailuresTitleFmt(cnt), detail
		}
		// Legacy persisted events (emitted before ReasonCode existed) and Goal lifecycle events.
		lowerTitle := strings.ToLower(title)
		switch strings.ToLower(strings.TrimSpace(meta.EventKind)) {
		case agentproto.EventKindProviderSwitch:
			fromLabel := providerSwitchEngineDisplayLabel(tx, meta.FromPhase)
			toLabel := providerSwitchEngineDisplayLabel(tx, meta.ToPhase)
			swTitle := title
			if fromLabel != "" && toLabel != "" {
				swTitle = tx.AgentProviderSwitchedFromToFmt(fromLabel, toLabel)
			} else if toLabel != "" {
				swTitle = tx.AgentProviderSwitchedFmt(toLabel)
			}
			swDetail := detail
			switch strings.ToLower(strings.TrimSpace(meta.ReasonCode)) {
			case "delta_since_target_last_seen":
				swDetail = tx.AgentProviderSwitchHandoffDelta()
			case "deferred_slash":
				swDetail = tx.AgentProviderSwitchHandoffDeferred()
			case "full_thread_summary", "agent_switch_handoff", "user_switch":
				swDetail = tx.AgentProviderSwitchHandoffFull()
			}
			return swTitle, swDetail
		case "goal_set":
			return tx.SchedGoalEventSetTitle(), localizeGoalStatusEventDetail(tx, detail)
		case "goal_resumed":
			return tx.SchedGoalEventResumedTitle(), localizeGoalStatusEventDetail(tx, detail)
		case "goal_paused":
			pausedTitle := tx.SchedGoalEventPausedTitle()
			if strings.Contains(lowerTitle, "budget") {
				pausedTitle = tx.SchedGoalEventPausedBudgetTitle()
			} else if strings.Contains(lowerTitle, "failed") {
				pausedTitle = tx.SchedGoalEventPausedFailedTitle()
			}
			return pausedTitle, localizeGoalPausedEventDetail(tx, detail)
		case "goal_cleared":
			if strings.EqualFold(detail, "goal removed from session.") || strings.EqualFold(detail, "goal cleared.") {
				detail = ""
			}
			return tx.SchedGoalEventClearedTitle(), detail
		case "goal_completed":
			return tx.SchedGoalEventCompletedTitle(), detail
		case "soft_gate":
			if isInternalPromptLeak(title) || strings.Contains(lowerTitle, "review cadence") {
				title = tx.SchedOrcEventCadenceTitle()
			}
		case "phase_handoff":
			if lowerTitle == "handoff to executor" {
				title = tx.SchedOrcEventPlanToExecTitle()
				if strings.Contains(detail, "\n") {
					detail = extractOneLineHeadline(detail)
				}
			} else if lowerTitle == "handoff to planner" || lowerTitle == "handoff to planner review" {
				title = tx.SchedOrcEventExecToReviewTitle()
			} else if lowerTitle == "goal guard routed to planner review" {
				title = tx.SchedGoalEventReviewRoutedTitle()
				if strings.Contains(strings.ToLower(detail), "goal_complete") {
					detail = tx.SchedGoalEventReviewDetail()
				}
			} else if lowerTitle == "goal guard planner review continuation" {
				title = tx.SchedGoalEventReviewContTitle()
				if strings.Contains(strings.ToLower(detail), "goal_complete") {
					detail = tx.SchedGoalEventReviewDetail()
				}
			}
		case "orchestrator_enabled":
			return tx.SchedOrcEventEnabledTitle(), ""
		case "orchestrator_disabled":
			return tx.SchedOrcEventDisabledTitle(), ""
		}
	} else if isInternalPromptLeak(detail) {
		detail = ""
	}
	return title, detail
}

func orchestratorSessionStatusSummary(tx locales.Messages, sv *agentSessionView, sess agentproto.Session, orc *agentproto.OrchestratorState) string {
	if orc == nil || !orc.Enabled {
		return tx.SchedOrcInactiveNotice()
	}
	if !isOrchestratorSessionRunning(sv, sess) {
		if orchestratorHasCompletedRound(sv, sess, orc) {
			return tx.SchedOrcStatusFinishedDesc()
		}
		return tx.SchedOrcStatusReadyDesc()
	}
	return orchestratorPhaseSummary(tx, orc)
}

func orchestratorPhaseSummary(tx locales.Messages, orc *agentproto.OrchestratorState) string {
	if orc == nil || !orc.Enabled {
		return tx.SchedOrcInactiveNotice()
	}
	switch strings.ToLower(strings.TrimSpace(orc.Phase)) {
	case "execute":
		return tx.SchedOrcStatusExecuteDescFmt(orc.InvocationsSinceHandoff)
	case "plan_review":
		return tx.SchedOrcStatusReviewDesc()
	default:
		return tx.SchedOrcStatusPlanDesc()
	}
}

func orchestratorEventKindLabel(tx locales.Messages, kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "phase_handoff":
		return tx.SchedEventPhaseHandoff()
	case "soft_gate":
		return tx.SchedEventSoftGate()
	case "two_failure_escalation", "scoped_edit_promote", "hot_promote":
		return tx.SchedEventHotPromote()
	case "failover":
		return tx.SchedEventFailover()
	default:
		return tx.SchedOrcCapsuleLabel()
	}
}

func orchestratorShortPhaseName(tx locales.Messages, phase string) string {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "plan":
		return tx.SchedOrcStagePlanShort()
	case "execute":
		return tx.SchedOrcStageExecuteShort()
	case "plan_review":
		return tx.SchedOrcStageReviewShort()
	default:
		return strings.TrimSpace(phase)
	}
}

// renderAgentOrchestratorTopStrip renders a compact, always-visible status bar at the top of
// an Orchestrator-enabled chat pane with one-click access to the dedicated Orchestrator split pane.
func (a *app) renderAgentOrchestratorTopStrip(c *ui.Context, args orchestratorTopStripArgs) {
	p, tones, tx, blk, sv, sess, orc := args.p, args.tones, args.tx, args.blk, args.sv, args.sess, args.orc
	_ = tones
	if orc == nil || !orc.Enabled {
		return
	}
	running := isOrchestratorSessionRunning(sv, sess)
	phase := strings.ToLower(strings.TrimSpace(orc.Phase))
	phaseTone := orchestratorPhaseTone(p, phase)
	stripBorder := phaseTone.Alpha(0.32)
	badgeBg := phaseTone.Alpha(0.12)
	iconTone := phaseTone
	if !running {
		phaseTone = p.Muted
		stripBorder = p.Border
		badgeBg = p.Text.Alpha(0.06)
		iconTone = p.Muted
	}
	phaseLabel := orchestratorSessionStatusLabel(tx, sv, sess, orc)

	var roleSummary string
	if running {
		activeRoleLabel := tx.SchedOrcPlannerLabel()
		activeSlot := orc.PlannerSlot
		if phase == "execute" {
			activeRoleLabel = tx.SchedOrcExecutorLabel()
			activeSlot = orc.ExecutorSlot
		}
		activeModel, activeEffort := a.orchestratorSlotProfileDetail(tx, activeSlot)
		roleSummary = activeRoleLabel + " · " + activeModel
		if activeEffort != "" {
			roleSummary += " · " + activeEffort
		}
	} else {
		plannerModel, _ := a.orchestratorSlotProfileDetail(tx, orc.PlannerSlot)
		executorModel, _ := a.orchestratorSlotProfileDetail(tx, orc.ExecutorSlot)
		roleSummary = tx.SchedOrcRoleSummaryFmt(plannerModel, executorModel)
	}

	ui.Row(c.Key("orc-top-strip-"+blk.ID)).FillWidth().Padding(6, 10).Radius(8).Gap(8).
		Background(p.SurfaceSubtle).Border(0.5, stripBorder).AlignItems(ui.Center).Children(func() {
		ui.Row(c.Key("orc-strip-phase-"+blk.ID)).Padding(2, 7).Radius(5).Gap(5).Shrink(0).
			Background(badgeBg).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(phaseTone).Shrink(0)
			ui.Text(c, phaseLabel).FontSize(11).FontWeight(600).TextColor(phaseTone).SingleLine()
		})

		ui.Text(c, roleSummary).FontSize(11.5).FontWeight(500).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

		if running && phase == "execute" {
			stepsLabel := tx.SchedOrcStepsFmt(orc.InvocationsSinceHandoff)
			ui.Box(c.Key("orc-strip-steps-"+blk.ID)).Padding(2, 6).Radius(4).Shrink(0).
				Background(p.Hover).Children(func() {
				ui.Text(c, stepsLabel).FontSize(10.5).TextColor(p.Muted).SingleLine()
			})
		}

		openBtn := ui.ButtonBase(c.Key("orc-strip-open-"+blk.ID)).
			Height(24).Padding(0, 8).Radius(6).Center().Shrink(0).
			Label(tx.SchedOrcOpenPaneAction()).Tooltip(tx.SchedOrcPaneTitle())
		if openBtn.Pressed() {
			openBtn.Background(p.Pressed)
		} else if openBtn.Hovered() {
			openBtn.Background(p.Hover)
		} else {
			openBtn.Background(p.Text.Alpha(0.04))
		}
		openBtn.Border(0.5, p.Border)
		openBtn.Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				agentPlanRunIcon.StandardView(c, iconTone)
				ui.Text(c, tx.SchedOrcOpenPaneAction()).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
			})
		})
		openBtn.OnClick(func() {
			a.ensureOrchestratorSplitOpen(blk.ID, sess.ID)
			c.Services().Invalidate()
		})
	})
}

// renderOrchestratorPaneBlock renders the dedicated right-hand Orchestrator split pane.
// It keeps the live 3-step relay header pinned at top and reuses the shared chat Markdown
// renderer for both the active plan and handoff event details.
type orchestratorPaneHeaderArgs struct {
	p     kit.Palette
	blkID string
	sv    *agentSessionView
	sess  agentproto.Session
	orc   *agentproto.OrchestratorState
	st    *orchestratorPaneUIState
}

func (a *app) renderOrchestratorDisabledCard(c *ui.Context, p kit.Palette, blkID, sessID string, sv *agentSessionView) {
	tx := a.msg()
	ui.Column(c.Key("orc-pane-off-wrap-" + blkID)).Fill().Padding(16).Children(func() {
		ui.Column(c.Key("orc-pane-off-"+blkID)).FillWidth().Padding(16).Radius(10).Gap(10).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).AlignItems(ui.Start).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				agentPlanRunIcon.StandardView(c, p.Muted)
				ui.Text(c, tx.SchedOrcCapsuleLabel()).FontSize(13.5).FontWeight(600).TextColor(p.Text)
			})
			ui.Text(c, tx.SchedOrcInactiveNotice()).FontSize(12).TextColor(p.Muted)
			enableBtn := ui.ButtonBase(c.Key("orc-pane-enable-"+blkID)).
				Height(28).Padding(0, 12).Radius(6).Center().Label(tx.SchedOrcEnableAction())
			if enableBtn.Pressed() {
				enableBtn.Background(p.Accent.Alpha(0.85))
			} else if enableBtn.Hovered() {
				enableBtn.Background(p.Accent.Alpha(0.92))
			} else {
				enableBtn.Background(p.Accent)
			}
			enableBtn.Children(func() {
				ui.Text(c, tx.SchedOrcEnableAction()).FontSize(12).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
			})
			enableBtn.OnClick(func() {
				a.triggerOrchestratorEnable(sessID, sv, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor)
				c.Services().Invalidate()
			})
		})
	})
}

func (a *app) renderOrchestratorPaneHeader(c *ui.Context, args orchestratorPaneHeaderArgs) {
	p, blkID, sv, sess, orc, st := args.p, args.blkID, args.sv, args.sess, args.orc, args.st
	tx := a.msg()
	running := isOrchestratorSessionRunning(sv, sess)
	completedRound := !running && orchestratorHasCompletedRound(sv, sess, orc)
	phase := strings.ToLower(strings.TrimSpace(orc.Phase))
	phaseTone := orchestratorPhaseTone(p, phase)
	statusBadgeBg := phaseTone.Alpha(0.14)
	if !running {
		phaseTone = p.Muted
		statusBadgeBg = p.Text.Alpha(0.06)
	}
	stageIdx := orchestratorPhaseStageIndex(phase)
	plannerModel, _ := a.orchestratorSlotProfileDetail(tx, orc.PlannerSlot)
	executorModel, _ := a.orchestratorSlotProfileDetail(tx, orc.ExecutorSlot)

	ui.Column(c.Key("orc-pane-header-"+blkID)).FillWidth().Padding(12, 14, 10, 14).Gap(10).Shrink(0).Children(func() {
		// Status row: phase/idle badge + one-line plain summary
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Padding(2, 8).Radius(5).Gap(5).Shrink(0).
				Background(statusBadgeBg).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(phaseTone).Shrink(0)
				ui.Text(c, orchestratorSessionStatusLabel(tx, sv, sess, orc)).FontSize(11).FontWeight(600).TextColor(phaseTone).SingleLine()
			})
			ui.Text(c, orchestratorSessionStatusSummary(tx, sv, sess, orc)).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0)
		})

		// Unified 3-step relay cards: each step directly displays its stage, role, and model
		stages := []struct {
			num   string
			stage string
			role  string
			model string
		}{
			{"1", tx.SchedOrcStagePlanShort(), tx.SchedOrcPlannerLabel(), plannerModel},
			{"2", tx.SchedOrcStageExecuteShort(), tx.SchedOrcExecutorLabel(), executorModel},
			{"3", tx.SchedOrcStageReviewShort(), tx.SchedOrcPlannerLabel(), plannerModel},
		}
		ui.Row(c.Key("orc-pane-steps-rail-" + blkID)).FillWidth().Gap(6).AlignItems(ui.Stretch).Children(func() {
			for i, stg := range stages {
				isActive := running && i == stageIdx
				isDone := (running && i < stageIdx) || (completedRound && (i == 0 || strings.TrimSpace(orc.ActivePlan) != ""))
				chipBg := p.SurfaceSubtle
				chipBorder := p.Border
				badgeBg := p.Hover
				badgeFg := p.Muted
				titleFg := p.Muted
				weight := 500
				if isActive {
					chipBg = phaseTone.Alpha(0.10)
					chipBorder = phaseTone.Alpha(0.48)
					badgeBg = phaseTone
					badgeFg = ui.RGB(255, 255, 255)
					titleFg = p.Text
					weight = 600
				} else if isDone {
					chipBg = p.Success.Alpha(0.06)
					chipBorder = p.Success.Alpha(0.28)
					badgeBg = p.Success.Alpha(0.18)
					badgeFg = p.Success
					titleFg = p.Text
				}
				ui.Column(c.Key(fmt.Sprintf("orc-stage-%s-%d", blkID, i))).
					Grow(1).MinWidth(0).Padding(7, 8).Radius(8).Gap(3).
					Background(chipBg).Border(0.5, chipBorder).Children(func() {
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(15, 15).Radius(7.5).Background(badgeBg).Center().Shrink(0).Children(func() {
							ui.Text(c, stg.num).FontSize(9.5).FontWeight(600).TextColor(badgeFg).SingleLine()
						})
						ui.Text(c, stg.stage).FontSize(11.5).FontWeight(weight).TextColor(titleFg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					ui.Text(c, stg.role+" · "+stg.model).FontSize(10).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
			}
		})

		// Optional failure counter / soft-gate warning
		if running && orc.ConsecutiveCmdFailures > 0 {
			ui.Box(c).Padding(3, 8).Radius(5).Background(p.Warning.Alpha(0.14)).Children(func() {
				ui.Text(c, tx.SchedOrcFailuresFmt(orc.ConsecutiveCmdFailures)).
					FontSize(11).FontWeight(500).TextColor(p.Warning).SingleLine()
			})
		}
		if running {
			if notice := humanizeOrchestratorSoftGateNotice(tx, sv.schedUI.orchestratorSoftGateNotice); notice != "" {
				ui.Row(c.Key("orc-pane-softgate-"+blkID)).FillWidth().Padding(6, 8).Radius(6).Gap(6).
					Background(p.Warning.Alpha(0.10)).Border(0.5, p.Warning.Alpha(0.32)).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(p.Warning).Shrink(0)
					ui.Text(c, notice).FontSize(11).TextColor(p.Text).Grow(1).MinWidth(0)
				})
			}
		}

		// 2-Tab Switcher: Active Plan | Handoff Log (N)
		eventsTabLabel := tx.SchedOrcEventsSection()
		if len(sv.schedUI.schedulerEvents) > 0 {
			eventsTabLabel = tx.SchedOrcEventsTabCountFmt(len(sv.schedUI.schedulerEvents))
		}
		tabs := []string{tx.SchedOrcPlanSection(), eventsTabLabel}
		ui.Row(c.Key("orc-pane-tabs-"+blkID)).FillWidth().Padding(2).Radius(7).Gap(2).
			Background(p.Text.Alpha(0.04)).Border(0.5, p.Border).Children(func() {
			for idx, tabLabel := range tabs {
				tabIdx := idx
				selected := st.activeTab == tabIdx
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("orc-tab-%s-%d", blkID, tabIdx))).
					Grow(1).MinWidth(0).Height(25).Radius(5).Center().Label(tabLabel)
				fg := p.Muted
				weight := 500
				if selected {
					btn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
					fg = p.Text
					weight = 600
				} else if btn.Hovered() {
					btn.Background(p.Hover)
					fg = p.Text
				}
				btn.Children(func() {
					ui.Text(c, tabLabel).FontSize(11.5).FontWeight(weight).TextColor(fg).SingleLine().Ellipsis("…")
				})
				btn.OnClick(func() {
					st.activeTab = tabIdx
					st.scroll.Y = 0
					c.Services().Invalidate()
				})
			}
		})
	})
}

func (a *app) renderOrchestratorHandoffLog(c *ui.Context, p kit.Palette, blkID string, sv *agentSessionView) {
	tx := a.msg()
	if len(sv.schedUI.schedulerEvents) == 0 {
		ui.Box(c.Key("orc-pane-events-empty-"+blkID)).FillWidth().Padding(16).Radius(8).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
			ui.Text(c, tx.SchedOrcEventsEmpty()).FontSize(12).TextColor(p.Muted)
		})
		return
	}
	for i := len(sv.schedUI.schedulerEvents) - 1; i >= 0; i-- {
		ev := sv.schedUI.schedulerEvents[i]
		evTone := orchestratorPhaseTone(p, ev.ToPhase)
		if strings.EqualFold(ev.EventKind, "soft_gate") || strings.EqualFold(ev.EventKind, "two_failure_escalation") {
			evTone = p.Warning
		}
		transition := ""
		if !strings.EqualFold(ev.EventKind, "soft_gate") && strings.TrimSpace(ev.FromPhase) != "" && strings.TrimSpace(ev.ToPhase) != "" {
			transition = orchestratorShortPhaseName(tx, ev.FromPhase) + " → " + orchestratorShortPhaseName(tx, ev.ToPhase)
		}
		evCopy := ev
		evTitle, evDetail := resolveSchedulerEventCopy(tx, &evCopy, ev.Title, ev.Detail)
		if evTitle == "" {
			evTitle = orchestratorEventKindLabel(tx, ev.EventKind)
		}
		ts := ""
		if ev.CreatedAtMs > 0 {
			ts = time.UnixMilli(ev.CreatedAtMs).Format("15:04:05")
		}
		ui.Column(c.Key(fmt.Sprintf("orc-ev-%s-%d", blkID, i))).FillWidth().Padding(9, 12).Radius(8).Gap(4).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(evTone).Shrink(0)
				ui.Text(c, evTitle).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if transition != "" {
					ui.Box(c).Padding(1, 6).Radius(4).Background(evTone.Alpha(0.12)).Shrink(0).Children(func() {
						ui.Text(c, transition).FontSize(10.5).FontWeight(500).TextColor(evTone).SingleLine()
					})
				}
				if ts != "" {
					ui.Text(c, ts).FontSize(10.5).TextColor(p.Muted).SingleLine().Shrink(0)
				}
			})
			if evDetail != "" {
				ui.Text(c, evDetail).FontSize(11.5).TextColor(p.Muted).Padding(0, 0, 0, 12)
			}
		})
	}
}

func (a *app) renderOrchestratorPaneBlock(
	c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *UIBlock, fadeContent bool, paneW float32,
) {
	tx := a.msg()
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	if sessID == "" {
		ui.Column(c.Key("orc-pane-empty-" + blk.ID)).Fill().Center().Padding(20).Children(func() {
			ui.Text(c, tx.SchedOrcInactiveNotice()).FontSize(12.5).TextColor(p.Muted)
		})
		return
	}

	sv := a.agent.ensureSessionView(sessID)
	sess, _ := a.agentFindSession(sessID)
	orc := a.effectiveSessionOrchestrator(sv, sess)
	st := a.ensureOrchestratorPaneUIState(sessID)
	pv := a.agent.ensurePaneView(blk.ID)
	projectRoot := ""
	if proj, ok := a.agentFindProject(sess.ProjectID); ok {
		projectRoot = proj.RootPath
	}
	mdOpts := a.agentMarkdownOptions(c, t, pv, blk.ID, projectRoot, tx, agentMarkdownChatStyle)

	if orc == nil || !orc.Enabled {
		a.renderOrchestratorDisabledCard(c, p, blk.ID, sessID, sv)
		return
	}

	ui.Column(c.Key("orc-pane-root-" + blk.ID)).Fill().MinHeight(0).Children(func() {
		// Pinned Top Header: plain-language status + unified 3-step relay (step + owner + model) + tab bar
		a.renderOrchestratorPaneHeader(c, orchestratorPaneHeaderArgs{
			p: p, blkID: blk.ID, sv: sv, sess: sess, orc: orc, st: st,
		})
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)

		// Scrollable Body: either rich Markdown-rendered Active Plan OR Markdown-rendered Handoff Log
		ui.Scroll(c.Key("orc-pane-scroll-" + blk.ID)).Grow(1).MinHeight(0).FillWidth().TrackScroll(&st.scroll).Children(func() {
			ui.Column(c.Key("orc-pane-body-"+blk.ID)).FillWidth().Padding(14, 16, 24, 16).Gap(10).Children(func() {
				if st.activeTab == 0 {
					planText := strings.TrimSpace(orc.ActivePlan)
					if planText == "" {
						ui.Column(c.Key("orc-pane-plan-empty-"+blk.ID)).FillWidth().Padding(16).Radius(8).
							Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
							ui.Text(c, tx.SchedOrcPlanEmpty()).FontSize(12).TextColor(p.Muted)
						})
					} else {
						ui.Column(c.Key("orc-pane-plan-md-" + blk.ID)).FillWidth().MinWidth(0).Children(func() {
							workbench.RenderMarkdown(c, planText, mdOpts, false)
						})
					}
					return
				}

				// Tab 1: Handoff Log
				a.renderOrchestratorHandoffLog(c, p, blk.ID, sv)
			})
		})
	})
}
