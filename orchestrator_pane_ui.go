package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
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
	if sv.orchestratorPaneUI == nil {
		sv.orchestratorPaneUI = &orchestratorPaneUIState{}
	}
	return sv.orchestratorPaneUI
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

// ensureOrchestratorSplitOpen opens a blockKindOrchestrator beside chatBlockID at a 61.8% : 38.2% split.
func (a *app) ensureOrchestratorSplitOpen(chatBlockID, sessionID string) string {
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
	if existing := a.findOrchestratorBlockInWindow(win, sessionID); existing != nil {
		st := a.ensureOrchestratorPaneUIState(sessionID)
		st.dismissed = false
		win.FocusedBlockID = existing.ID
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
	newID := wl.splitBlockSideWithPercent(targetChatID, "right", blockKindOrchestrator, orchestratorSplitPct)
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
	st := a.ensureOrchestratorPaneUIState(sessionID)
	st.dismissed = false
	a.invalidateAllWindows()
	return newID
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
		want = agentsvc.ProfileSlotPlanner
	}
	for _, prof := range a.executionProfilesList() {
		if strings.ToLower(strings.TrimSpace(prof.ID)) == want {
			modelLabel = a.profileModelDisplayName(tx, prof.Driver, prof.Model)
			if eff := strings.TrimSpace(prof.Effort); eff != "" {
				effortLabel = agentEffortLabel(tx, eff)
			}
			return modelLabel, effortLabel
		}
	}
	if want == agentsvc.ProfileSlotExecutor {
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

func orchestratorPhaseTone(p uiPalette, phase string) ui.Color {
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
	return strings.HasPrefix(trimmed, "Execute the approved plan and verify your changes.") ||
		strings.HasPrefix(trimmed, "Executor handed back for planner review. Reason:") ||
		strings.HasPrefix(trimmed, "Review the executor's changes") ||
		strings.HasPrefix(trimmed, "<kong_scheduler_context>")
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

// resolveSchedulerEventCopy maps structured fixed-flow scheduler events (EventKind + ReasonCode +
// counters) to localized UI strings, keeping concise business summaries (e.g. plan headline or
// failure detail) while stripping internal LLM prompts and repetitive boilerplate.
func resolveSchedulerEventCopy(tx locales.Messages, meta *agentsvc.SchedulerEventMeta, fallbackTitle, fallbackDetail string) (title, detail string) {
	title = strings.TrimSpace(fallbackTitle)
	detail = strings.TrimSpace(fallbackDetail)
	if meta != nil {
		if strings.TrimSpace(meta.Title) != "" {
			title = strings.TrimSpace(meta.Title)
		}
		if strings.TrimSpace(meta.Detail) != "" {
			detail = strings.TrimSpace(meta.Detail)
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
		// Legacy persisted events (emitted before ReasonCode existed).
		lowerTitle := strings.ToLower(title)
		switch strings.ToLower(strings.TrimSpace(meta.EventKind)) {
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

func orchestratorPhaseSummary(tx locales.Messages, orc *agentsvc.OrchestratorState) string {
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
func (a *app) renderAgentOrchestratorTopStrip(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, sv *agentSessionView, sess agentsvc.Session, orc *agentsvc.OrchestratorState,
) {
	if orc == nil || !orc.Enabled {
		return
	}
	phase := strings.ToLower(strings.TrimSpace(orc.Phase))
	phaseTone := orchestratorPhaseTone(p, phase)
	phaseLabel := orchestratorPhaseLabel(tx, orc)

	activeRoleLabel := tx.SchedOrcPlannerLabel()
	activeSlot := orc.PlannerSlot
	if phase == "execute" {
		activeRoleLabel = tx.SchedOrcExecutorLabel()
		activeSlot = orc.ExecutorSlot
	}
	activeModel, activeEffort := a.orchestratorSlotProfileDetail(tx, activeSlot)
	roleSummary := activeRoleLabel + " · " + activeModel
	if activeEffort != "" {
		roleSummary += " · " + activeEffort
	}

	ui.Row(c.Key("orc-top-strip-"+blk.ID)).FillWidth().Padding(6, 10).Radius(8).Gap(8).
		Background(p.SurfaceSubtle).Border(0.5, phaseTone.Alpha(0.32)).AlignItems(ui.Center).Children(func() {
		ui.Row(c.Key("orc-strip-phase-"+blk.ID)).Padding(2, 7).Radius(5).Gap(5).Shrink(0).
			Background(phaseTone.Alpha(0.12)).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(phaseTone).Shrink(0)
			ui.Text(c, phaseLabel).FontSize(11).FontWeight(600).TextColor(phaseTone).SingleLine()
		})

		ui.Text(c, roleSummary).FontSize(11.5).FontWeight(500).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

		if phase == "execute" {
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
				agentPlanRunIcon.standardView(c, phaseTone)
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
func (a *app) renderOrchestratorPaneBlock(
	c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, blk *UIBlock, fadeContent bool, paneW float32,
) {
	tx := a.msg()
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	if sessID == "" {
		ui.Column(c.Key("orc-pane-empty-"+blk.ID)).Fill().Center().Padding(20).Children(func() {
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
		ui.Column(c.Key("orc-pane-off-wrap-"+blk.ID)).Fill().Padding(16).Children(func() {
			ui.Column(c.Key("orc-pane-off-"+blk.ID)).FillWidth().Padding(16).Radius(10).Gap(10).
				Background(p.SurfaceSubtle).Border(0.5, p.Border).AlignItems(ui.Start).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					agentPlanRunIcon.standardView(c, p.Muted)
					ui.Text(c, tx.SchedOrcCapsuleLabel()).FontSize(13.5).FontWeight(600).TextColor(p.Text)
				})
				ui.Text(c, tx.SchedOrcInactiveNotice()).FontSize(12).TextColor(p.Muted)
				enableBtn := ui.ButtonBase(c.Key("orc-pane-enable-"+blk.ID)).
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
					a.triggerOrchestratorEnable(sessID, sv, agentsvc.ProfileSlotPlanner, agentsvc.ProfileSlotExecutor)
					c.Services().Invalidate()
				})
			})
		})
		return
	}

	phase := strings.ToLower(strings.TrimSpace(orc.Phase))
	phaseTone := orchestratorPhaseTone(p, phase)
	stageIdx := orchestratorPhaseStageIndex(phase)
	plannerModel, _ := a.orchestratorSlotProfileDetail(tx, orc.PlannerSlot)
	executorModel, _ := a.orchestratorSlotProfileDetail(tx, orc.ExecutorSlot)

	ui.Column(c.Key("orc-pane-root-"+blk.ID)).Fill().MinHeight(0).Children(func() {
		// Pinned Top Header: plain-language status + unified 3-step relay (step + owner + model) + actions + tab bar
		ui.Column(c.Key("orc-pane-header-"+blk.ID)).FillWidth().Padding(12, 14, 10, 14).Gap(10).Shrink(0).Children(func() {
			// Status row: phase badge + one-line plain summary
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Row(c).Padding(2, 8).Radius(5).Gap(5).Shrink(0).
					Background(phaseTone.Alpha(0.14)).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(phaseTone).Shrink(0)
					ui.Text(c, orchestratorPhaseLabel(tx, orc)).FontSize(11).FontWeight(600).TextColor(phaseTone).SingleLine()
				})
				ui.Text(c, orchestratorPhaseSummary(tx, orc)).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0)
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
			ui.Row(c.Key("orc-pane-steps-rail-"+blk.ID)).FillWidth().Gap(6).AlignItems(ui.Stretch).Children(func() {
				for i, stg := range stages {
					isActive := i == stageIdx
					isDone := i < stageIdx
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
					ui.Column(c.Key(fmt.Sprintf("orc-stage-%s-%d", blk.ID, i))).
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
			if orc.ConsecutiveCmdFailures > 0 {
				ui.Box(c).Padding(3, 8).Radius(5).Background(p.Warning.Alpha(0.14)).Children(func() {
					ui.Text(c, tx.SchedOrcFailuresFmt(orc.ConsecutiveCmdFailures)).
						FontSize(11).FontWeight(500).TextColor(p.Warning).SingleLine()
				})
			}
			if notice := humanizeOrchestratorSoftGateNotice(tx, sv.orchestratorSoftGateNotice); notice != "" {
				ui.Row(c.Key("orc-pane-softgate-"+blk.ID)).FillWidth().Padding(6, 8).Radius(6).Gap(6).
					Background(p.Warning.Alpha(0.10)).Border(0.5, p.Warning.Alpha(0.32)).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(p.Warning).Shrink(0)
					ui.Text(c, notice).FontSize(11).TextColor(p.Text).Grow(1).MinWidth(0)
				})
			}

			// Action bar: Force Review (when executing), Configure Roles, Disable
			ui.Row(c.Key("orc-pane-actions-"+blk.ID)).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				if phase == "execute" {
					revBtn := ui.ButtonBase(c.Key("orc-pane-review-"+blk.ID)).
						Height(26).Padding(0, 8).Radius(6).Center().Shrink(0).Label(tx.SchedOrcForceReviewAction())
					if revBtn.Pressed() {
						revBtn.Background(p.Accent.Alpha(0.85))
					} else if revBtn.Hovered() {
						revBtn.Background(p.Accent.Alpha(0.92))
					} else {
						revBtn.Background(p.Accent)
					}
					revBtn.Children(func() {
						ui.Text(c, tx.SchedOrcForceReviewAction()).FontSize(11).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
					})
					revBtn.OnClick(func() {
						a.triggerOrchestratorForceReview(sessID, sv)
						c.Services().Invalidate()
					})
				}

				cfgBtn := ui.ButtonBase(c.Key("orc-pane-config-"+blk.ID)).
					Height(26).Padding(0, 8).Radius(6).Center().Shrink(0).Label(tx.SchedOrcConfigureRolesAction())
				if cfgBtn.Pressed() {
					cfgBtn.Background(p.Pressed)
				} else if cfgBtn.Hovered() {
					cfgBtn.Background(p.Hover)
				} else {
					cfgBtn.Background(p.Text.Alpha(0.04))
				}
				cfgBtn.Border(0.5, p.Border)
				cfgBtn.Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						settingsIcon.standardView(c, p.Muted)
						ui.Text(c, tx.SchedOrcConfigureRolesAction()).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
					})
				})
				cfgBtn.OnClick(func() {
					a.openSettingsCategory("integrations")
					c.Services().Invalidate()
				})

				ui.Spacer(c)

				stopBtn := ui.ButtonBase(c.Key("orc-pane-stop-"+blk.ID)).
					Height(26).Padding(0, 8).Radius(6).Center().Shrink(0).Label(tx.SchedOrcDisableAction())
				if stopBtn.Pressed() {
					stopBtn.Background(p.Danger.Alpha(0.20))
				} else if stopBtn.Hovered() {
					stopBtn.Background(p.Danger.Alpha(0.14))
				} else {
					stopBtn.Background(p.Danger.Alpha(0.08))
				}
				stopBtn.Children(func() {
					ui.Text(c, tx.SchedOrcDisableAction()).FontSize(11).FontWeight(500).TextColor(p.Danger).SingleLine()
				})
				stopBtn.OnClick(func() {
					a.triggerOrchestratorDisable(sessID, sv)
					c.Services().Invalidate()
				})
			})

			// 2-Tab Switcher: Active Plan | Handoff Log (N)
			eventsTabLabel := tx.SchedOrcEventsSection()
			if len(sv.schedulerEvents) > 0 {
				eventsTabLabel = tx.SchedOrcEventsTabCountFmt(len(sv.schedulerEvents))
			}
			tabs := []string{tx.SchedOrcPlanSection(), eventsTabLabel}
			ui.Row(c.Key("orc-pane-tabs-"+blk.ID)).FillWidth().Padding(2).Radius(7).Gap(2).
				Background(p.Text.Alpha(0.04)).Border(0.5, p.Border).Children(func() {
				for idx, tabLabel := range tabs {
					tabIdx := idx
					selected := st.activeTab == tabIdx
					btn := ui.ButtonBase(c.Key(fmt.Sprintf("orc-tab-%s-%d", blk.ID, tabIdx))).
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
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)

		// Scrollable Body: either rich Markdown-rendered Active Plan OR Markdown-rendered Handoff Log
		ui.Scroll(c.Key("orc-pane-scroll-"+blk.ID)).Grow(1).MinHeight(0).FillWidth().TrackScroll(&st.scroll).Children(func() {
			ui.Column(c.Key("orc-pane-body-"+blk.ID)).FillWidth().Padding(14, 16, 24, 16).Gap(10).Children(func() {
				if st.activeTab == 0 {
					planText := strings.TrimSpace(orc.ActivePlan)
					if planText == "" {
						ui.Column(c.Key("orc-pane-plan-empty-"+blk.ID)).FillWidth().Padding(16).Radius(8).
							Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
							ui.Text(c, tx.SchedOrcPlanEmpty()).FontSize(12).TextColor(p.Muted)
						})
					} else {
						ui.Column(c.Key("orc-pane-plan-md-"+blk.ID)).FillWidth().MinWidth(0).Children(func() {
							workbench.RenderMarkdown(c, planText, mdOpts, false)
						})
					}
					return
				}

				// Tab 1: Handoff Log
				if len(sv.schedulerEvents) == 0 {
					ui.Box(c.Key("orc-pane-events-empty-"+blk.ID)).FillWidth().Padding(16).Radius(8).
						Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
						ui.Text(c, tx.SchedOrcEventsEmpty()).FontSize(12).TextColor(p.Muted)
					})
					return
				}
				for i := len(sv.schedulerEvents) - 1; i >= 0; i-- {
					ev := sv.schedulerEvents[i]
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
					ui.Column(c.Key(fmt.Sprintf("orc-ev-%s-%d", blk.ID, i))).FillWidth().Padding(9, 12).Radius(8).Gap(4).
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
			})
		})
	})
}
