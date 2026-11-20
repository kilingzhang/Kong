package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

const orchestratorSplitPct float32 = 61.8

const orchestratorDefaultStepLimit = 30

type orchestratorPaneUIState struct {
	scroll    ui.ScrollState
	dismissed bool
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
		// Phase status pill
		ui.Row(c.Key("orc-strip-phase-"+blk.ID)).Padding(2, 7).Radius(5).Gap(5).Shrink(0).
			Background(phaseTone.Alpha(0.12)).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(phaseTone).Shrink(0)
			ui.Text(c, phaseLabel).FontSize(11).FontWeight(600).TextColor(phaseTone).SingleLine()
		})

		// Active role + model
		ui.Text(c, roleSummary).FontSize(11.5).FontWeight(500).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

		// Step progress pill during execute
		if phase == "execute" {
			stepsLabel := tx.SchedOrcStepsFmt(orc.InvocationsSinceHandoff, orchestratorDefaultStepLimit)
			ui.Box(c.Key("orc-strip-steps-"+blk.ID)).Padding(2, 6).Radius(4).Shrink(0).
				Background(p.Hover).Children(func() {
				ui.Text(c, stepsLabel).FontSize(10.5).TextColor(p.Muted).SingleLine()
			})
		}

		// Open / Focus Orchestrator Split Pane button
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

	ui.Scroll(c.Key("orc-pane-scroll-"+blk.ID)).Fill().TrackScroll(&st.scroll).Children(func() {
		ui.Column(c.Key("orc-pane-body-"+blk.ID)).FillWidth().Padding(14, 16, 20, 16).Gap(14).Children(func() {
			if orc == nil || !orc.Enabled {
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
				return
			}

			phase := strings.ToLower(strings.TrimSpace(orc.Phase))
			phaseTone := orchestratorPhaseTone(p, phase)
			stageIdx := orchestratorPhaseStageIndex(phase)

			// 1. Live 3-Stage Phase Pipeline Card
			ui.Column(c.Key("orc-pane-pipeline-"+blk.ID)).FillWidth().Padding(12, 14).Radius(10).Gap(10).
				Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
				// Header row: icon + title + phase badge
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					agentPlanRunIcon.standardView(c, phaseTone)
					ui.Text(c, tx.SchedOrcCapsuleLabel()).FontSize(13.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0)
					ui.Row(c).Padding(2, 8).Radius(5).Gap(5).Shrink(0).
						Background(phaseTone.Alpha(0.14)).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(6, 6).Radius(3).Background(phaseTone).Shrink(0)
						ui.Text(c, orchestratorPhaseLabel(tx, orc)).FontSize(11).FontWeight(600).TextColor(phaseTone).SingleLine()
					})
				})

				// 3-step pipeline rail: 1. Plan -> 2. Execute -> 3. Review
				stages := []struct {
					num   string
					label string
				}{
					{"1", tx.SchedOrcStagePlanShort()},
					{"2", tx.SchedOrcStageExecuteShort()},
					{"3", tx.SchedOrcStageReviewShort()},
				}
				ui.Row(c.Key("orc-pane-steps-rail-"+blk.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					for i, stg := range stages {
						isActive := i == stageIdx
						isDone := i < stageIdx
						chipBg := p.Text.Alpha(0.04)
						chipBorder := p.Border
						badgeBg := p.Hover
						badgeFg := p.Muted
						labelFg := p.Muted
						weight := 500
						if isActive {
							chipBg = phaseTone.Alpha(0.12)
							chipBorder = phaseTone.Alpha(0.45)
							badgeBg = phaseTone
							badgeFg = ui.RGB(255, 255, 255)
							labelFg = p.Text
							weight = 600
						} else if isDone {
							chipBg = p.Success.Alpha(0.08)
							chipBorder = p.Success.Alpha(0.28)
							badgeBg = p.Success.Alpha(0.18)
							badgeFg = p.Success
							labelFg = p.Text
						}
						ui.Row(c.Key(fmt.Sprintf("orc-stage-%s-%d", blk.ID, i))).
							Grow(1).MinWidth(0).Padding(6, 8).Radius(7).Gap(6).
							Background(chipBg).Border(0.5, chipBorder).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							ui.Box(c).Size(16, 16).Radius(8).Background(badgeBg).Center().Shrink(0).Children(func() {
								ui.Text(c, stg.num).FontSize(10).FontWeight(600).TextColor(badgeFg).SingleLine()
							})
							ui.Text(c, stg.label).FontSize(11.5).FontWeight(weight).TextColor(labelFg).SingleLine().Ellipsis("…")
						})
					}
				})

				// Live execution counters (steps & consecutive failures)
				if phase == "execute" || orc.InvocationsSinceHandoff > 0 || orc.ConsecutiveCmdFailures > 0 {
					ui.Row(c.Key("orc-pane-metrics-"+blk.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Padding(3, 8).Radius(5).Background(p.Hover).Children(func() {
							ui.Text(c, tx.SchedOrcStepsFmt(orc.InvocationsSinceHandoff, orchestratorDefaultStepLimit)).
								FontSize(11).TextColor(p.Muted).SingleLine()
						})
						if orc.ConsecutiveCmdFailures > 0 {
							ui.Box(c).Padding(3, 8).Radius(5).Background(p.Warning.Alpha(0.14)).Children(func() {
								ui.Text(c, tx.SchedOrcFailuresFmt(orc.ConsecutiveCmdFailures)).
									FontSize(11).FontWeight(500).TextColor(p.Warning).SingleLine()
							})
						}
					})
				}

				// Soft-gate notice if active
				if notice := strings.TrimSpace(sv.orchestratorSoftGateNotice); notice != "" {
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
			})

			// 2. Active Role Roster Section (Planner & Executor)
			ui.Column(c.Key("orc-pane-roster-"+blk.ID)).FillWidth().Gap(6).Children(func() {
				ui.Text(c, tx.SchedOrcRosterSection()).FontSize(11.5).FontWeight(600).TextColor(p.Muted)

				plannerActive := phase != "execute"
				executorActive := phase == "execute"
				plannerModel, plannerEffort := a.orchestratorSlotProfileDetail(tx, orc.PlannerSlot)
				executorModel, executorEffort := a.orchestratorSlotProfileDetail(tx, orc.ExecutorSlot)

				renderRoleCard := func(keySuffix, roleName, modelName, effortName string, active bool, tone ui.Color) {
					borderColor := p.Border
					bgColor := p.SurfaceSubtle
					if active {
						borderColor = tone.Alpha(0.45)
						bgColor = tone.Alpha(0.06)
					}
					ui.Column(c.Key("orc-role-"+keySuffix+"-"+blk.ID)).FillWidth().Padding(9, 12).Radius(8).Gap(4).
						Background(bgColor).Border(0.5, borderColor).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, roleName).FontSize(12).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0)
							badgeText := tx.SchedOrcRoleStandbyBadge()
							badgeBg := p.Hover
							badgeFg := p.Muted
							if active {
								badgeText = tx.SchedOrcRoleActiveBadge()
								badgeBg = tone.Alpha(0.14)
								badgeFg = tone
							}
							ui.Row(c).Padding(1, 6).Radius(4).Gap(4).Shrink(0).
								Background(badgeBg).AlignItems(ui.Center).Children(func() {
								if active {
									ui.Box(c).Size(5, 5).Radius(2.5).Background(tone).Shrink(0)
								}
								ui.Text(c, badgeText).FontSize(10.5).FontWeight(600).TextColor(badgeFg).SingleLine()
							})
						})
						modelLine := modelName
						if effortName != "" {
							modelLine += " · " + effortName
						}
						ui.Text(c, modelLine).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
					})
				}

				renderRoleCard("planner", tx.SchedOrcPlannerLabel(), plannerModel, plannerEffort, plannerActive, p.Accent)
				renderRoleCard("executor", tx.SchedOrcExecutorLabel(), executorModel, executorEffort, executorActive, p.Success)
			})

			// 3. Active Plan Section
			ui.Column(c.Key("orc-pane-plan-"+blk.ID)).FillWidth().Gap(6).Children(func() {
				ui.Text(c, tx.SchedOrcPlanSection()).FontSize(11.5).FontWeight(600).TextColor(p.Muted)
				planText := strings.TrimSpace(orc.ActivePlan)
				ui.Column(c.Key("orc-pane-plan-card-"+blk.ID)).FillWidth().Padding(10, 12).Radius(8).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
					if planText == "" {
						ui.Text(c, tx.SchedOrcPlanEmpty()).FontSize(11.5).TextColor(p.Muted)
					} else {
						ui.Text(c, planText).FontSize(12).TextColor(p.Text)
					}
				})
			})

			// 4. Phase & Handoff Event Log
			ui.Column(c.Key("orc-pane-events-"+blk.ID)).FillWidth().Gap(6).Children(func() {
				ui.Text(c, tx.SchedOrcEventsSection()).FontSize(11.5).FontWeight(600).TextColor(p.Muted)
				if len(sv.schedulerEvents) == 0 {
					ui.Box(c.Key("orc-pane-events-empty-"+blk.ID)).FillWidth().Padding(10, 12).Radius(8).
						Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
						ui.Text(c, tx.SchedOrcEventsEmpty()).FontSize(11.5).TextColor(p.Muted)
					})
				} else {
					for i := len(sv.schedulerEvents) - 1; i >= 0; i-- {
						ev := sv.schedulerEvents[i]
						kindLabel := orchestratorEventKindLabel(tx, ev.EventKind)
						evTone := orchestratorPhaseTone(p, ev.ToPhase)
						if strings.EqualFold(ev.EventKind, "soft_gate") || strings.EqualFold(ev.EventKind, "two_failure_escalation") {
							evTone = p.Warning
						}
						transition := ""
						if strings.TrimSpace(ev.FromPhase) != "" && strings.TrimSpace(ev.ToPhase) != "" {
							transition = orchestratorShortPhaseName(tx, ev.FromPhase) + " → " + orchestratorShortPhaseName(tx, ev.ToPhase)
						}
						ts := ""
						if ev.CreatedAtMs > 0 {
							ts = time.UnixMilli(ev.CreatedAtMs).Format("15:04:05")
						}
						ui.Column(c.Key(fmt.Sprintf("orc-ev-%s-%d", blk.ID, i))).FillWidth().Padding(9, 11).Radius(8).Gap(4).
							Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Padding(1, 6).Radius(4).Background(evTone.Alpha(0.14)).Shrink(0).Children(func() {
									ui.Text(c, kindLabel).FontSize(10.5).FontWeight(600).TextColor(evTone).SingleLine()
								})
								if transition != "" {
									ui.Text(c, transition).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								} else {
									ui.Spacer(c)
								}
								if ts != "" {
									ui.Text(c, ts).FontSize(10.5).TextColor(p.Muted).SingleLine().Shrink(0)
								}
							})
							if title := strings.TrimSpace(ev.Title); title != "" {
								ui.Text(c, title).FontSize(11.5).FontWeight(500).TextColor(p.Text)
							}
							if detail := strings.TrimSpace(ev.Detail); detail != "" {
								ui.Text(c, detail).FontSize(11).TextColor(p.Muted)
							}
						})
					}
				}
			})
		})
	})
}
