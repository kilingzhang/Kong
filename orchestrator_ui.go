package main

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

func (a *app) effectiveSessionOrchestrator(sv *agentSessionView, sess agentsvc.Session) *agentsvc.OrchestratorState {
	if sv != nil && sv.orchestrator != nil {
		return sv.orchestrator
	}
	return sess.Schedulers.Orchestrator
}

func orchestratorPhaseLabel(tx locales.Messages, orc *agentsvc.OrchestratorState) string {
	if orc == nil || !orc.Enabled {
		return tx.SchedOrcPhaseInactive()
	}
	switch strings.ToLower(strings.TrimSpace(orc.Phase)) {
	case "execute":
		return tx.SchedOrcPhaseExecute()
	case "plan_review":
		return tx.SchedOrcPhaseReview()
	default:
		return tx.SchedOrcPhasePlan()
	}
}

func (a *app) renderAgentOrchestratorCapsule(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sv *agentSessionView, disableMotion bool,
) {
	if blk == nil || pv == nil {
		return
	}
	sess, _ := a.agentFindSession(blk.SessionID)
	orc := a.effectiveSessionOrchestrator(sv, sess)
	active := orc != nil && orc.Enabled
	compact := !active && !pv.orchestratorPopoverOpen

	label := tx.SchedOrcCapsuleLabel()
	if active {
		plannerSlot := strings.TrimSpace(orc.PlannerSlot)
		if plannerSlot == "" {
			plannerSlot = agentsvc.ProfileSlotPlanner
		}
		executorSlot := strings.TrimSpace(orc.ExecutorSlot)
		if executorSlot == "" {
			executorSlot = agentsvc.ProfileSlotExecutor
		}
		label = plannerSlot + " ⇄ " + executorSlot + " · " + orchestratorPhaseLabel(tx, orc)
	}

	ctrlH := workspaceControlSize(c, 26)
	btn := ui.ButtonBase(c.Key("composer-orchestrator-"+blk.ID)).
		Height(ctrlH).Radius(ctrlH/2).Center().Shrink(1).MinWidth(0).
		Label(label).Tooltip(tx.SchedOrcCapsuleTooltip()).AccessSelected(active || pv.orchestratorPopoverOpen)
	if compact {
		btn.Width(ctrlH)
	} else {
		btn.Padding(0, 8)
	}

	if active {
		btn.Background(p.Accent.Alpha(0.14)).Border(1, p.Accent.Alpha(0.35))
	} else if pv.orchestratorPopoverOpen {
		btn.Background(p.Hover).Border(1, p.Border)
	} else if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	}

	btn.Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
			dotColor := tones.Tertiary
			if active {
				dotColor = p.Accent
			}
			ui.Box(c).Size(6, 6).Radius(3).Background(dotColor).Shrink(0)
			if !compact {
				textColor := tones.Secondary
				weight := 400
				if active {
					textColor = p.Accent
					weight = 500
				}
				txt := ui.Text(c, label).FontSize(12).TextColor(textColor).SingleLine().Ellipsis("…").MinWidth(0)
				if weight != 400 {
					txt.FontWeight(weight)
				}
			}
		})
	})

	btn.OnClick(func() {
		pv.orchestratorPopoverOpen = !pv.orchestratorPopoverOpen
		if pv.orchestratorPopoverOpen {
			pv.orchestratorPopoverOpenedAt = c.Now()
			if pv.orchestratorPlannerSlot == "" {
				if orc != nil && orc.PlannerSlot != "" {
					pv.orchestratorPlannerSlot = orc.PlannerSlot
				} else {
					pv.orchestratorPlannerSlot = agentsvc.ProfileSlotPlanner
				}
			}
			if pv.orchestratorExecutorSlot == "" {
				if orc != nil && orc.ExecutorSlot != "" {
					pv.orchestratorExecutorSlot = orc.ExecutorSlot
				} else {
					pv.orchestratorExecutorSlot = agentsvc.ProfileSlotExecutor
				}
			}
			if pv.orchestratorVerifierSlot == "" {
				pv.orchestratorVerifierSlot = agentsvc.ProfileSlotVerifier
			}
			if pv.orchestratorResearcherSlot == "" {
				pv.orchestratorResearcherSlot = agentsvc.ProfileSlotResearcher
			}
		} else {
			pv.orchestratorPopoverOpenedAt = time.Time{}
		}
	})

	if !pv.orchestratorPopoverOpen {
		pv.orchestratorPopoverOpenedAt = time.Time{}
		return
	}

	a.renderAgentOrchestratorPopover(c, t, p, tones, tx, blk, pv, sv, sess, btn, disableMotion)
}

func (a *app) renderAgentOrchestratorPopover(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sv *agentSessionView, sess agentsvc.Session,
	anchor ui.Element, disableMotion bool,
) {
	orc := a.effectiveSessionOrchestrator(sv, sess)
	active := orc != nil && orc.Enabled
	profiles := a.executionProfilesList()
	slotIDs := make([]string, 0, len(profiles))
	for _, prof := range profiles {
		slotIDs = append(slotIDs, prof.ID)
	}

	pop := ui.Popover(c.Key("orchestrator-popover-"+blk.ID), anchor, &pv.orchestratorPopoverOpen, func() {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.SchedOrcPopoverTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
					badgeBg := p.Text.Alpha(0.08)
					badgeFg := tones.Secondary
					if active {
						badgeBg = p.Accent.Alpha(0.15)
						badgeFg = p.Accent
					}
					ui.Box(c).Padding(2, 6).Radius(4).Background(badgeBg).Children(func() {
						ui.Text(c, orchestratorPhaseLabel(tx, orc)).FontSize(11).FontWeight(500).TextColor(badgeFg).SingleLine()
					})
				})
				ui.Text(c, tx.SchedOrcPopoverSubtitle()).FontSize(11.5).TextColor(tones.Secondary)
			})

			renderSlotRow := func(keySuffix, label string, current *string, onPick func(string)) {
				ui.Column(c.Key("orc-slot-row-"+keySuffix+"-"+blk.ID)).FillWidth().Gap(4).Children(func() {
					ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
					ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
						for _, id := range slotIDs {
							selected := strings.EqualFold(*current, id)
							chip := ui.ButtonBase(c.Key("orc-slot-"+keySuffix+"-"+id+"-"+blk.ID)).
								Height(22).Padding(0, 8).Radius(5).Center().Label(id).AccessSelected(selected)
							if selected {
								chip.Background(p.Accent.Alpha(0.18)).Border(1, p.Accent.Alpha(0.45))
							} else if chip.Hovered() {
								chip.Background(p.Hover).Border(1, p.Border)
							} else {
								chip.Border(1, p.Border)
							}
							chip.Children(func() {
								col := p.Text
								if selected {
									col = p.Accent
								}
								ui.Text(c, id).FontSize(11).TextColor(col).SingleLine()
							})
							picked := id
							chip.OnClick(func() {
								*current = picked
								if onPick != nil {
									onPick(picked)
								}
							})
						}
					})
				})
			}

			renderSlotRow("planner", tx.SchedOrcPlannerLabel(), &pv.orchestratorPlannerSlot, func(_ string) {
				if active {
					a.triggerOrchestratorEnable(sess.ID, sv, pv.orchestratorPlannerSlot, pv.orchestratorExecutorSlot)
				}
			})
			renderSlotRow("executor", tx.SchedOrcExecutorLabel(), &pv.orchestratorExecutorSlot, func(_ string) {
				if active {
					a.triggerOrchestratorEnable(sess.ID, sv, pv.orchestratorPlannerSlot, pv.orchestratorExecutorSlot)
				}
			})
			renderSlotRow("verifier", tx.SchedOrcVerifierLabel(), &pv.orchestratorVerifierSlot, func(picked string) {
				a.applyOrchestratorRoleSlotOverride(agentsvc.ProfileSlotVerifier, picked)
			})
			renderSlotRow("researcher", tx.SchedOrcResearcherLabel(), &pv.orchestratorResearcherSlot, func(picked string) {
				a.applyOrchestratorRoleSlotOverride(agentsvc.ProfileSlotResearcher, picked)
			})

			ui.Row(c.Key("orc-popover-actions-"+blk.ID)).FillWidth().Gap(6).Justify(ui.End).Padding(4, 0, 0, 0).Children(func() {
				if active {
					forceBtn := ui.Button(c.Key("orc-force-review-"+blk.ID), tx.SchedOrcForceReviewAction()).
						Height(26).Padding(0, 10).Radius(6).FontSize(12)
					forceBtn.OnClick(func() {
						a.triggerOrchestratorForceReview(sess.ID, sv)
						pv.orchestratorPopoverOpen = false
					})

					disableBtn := ui.Button(c.Key("orc-disable-"+blk.ID), tx.SchedOrcDisableAction()).
						Height(26).Padding(0, 10).Radius(6).FontSize(12)
					disableBtn.OnClick(func() {
						a.triggerOrchestratorDisable(sess.ID, sv)
						pv.orchestratorPopoverOpen = false
					})
				} else {
					enableBtn := ui.Button(c.Key("orc-enable-"+blk.ID), tx.SchedOrcEnableAction()).
						Height(26).Padding(0, 10).Radius(6).FontSize(12)
					enableBtn.OnClick(func() {
						a.triggerOrchestratorEnable(sess.ID, sv, pv.orchestratorPlannerSlot, pv.orchestratorExecutorSlot)
						pv.orchestratorPopoverOpen = false
					})
				}
			})
		})
	})
	pop.Label(tx.SchedOrcPopoverTitle()).Width(320).Padding(12).Radius(12).
		Background(p.SurfaceRaised).Border(1, p.Border).
		AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 6, 0)

	if !disableMotion && !pv.orchestratorPopoverOpenedAt.IsZero() {
		enterOp, enterSc, enterY, _ := agentPopoverEntrance(c.Now(), pv.orchestratorPopoverOpenedAt, disableMotion)
		pop.Opacity(enterOp).Scale(enterSc, enterSc).Translate(0, enterY)
	}
}

func (a *app) renderAgentOrchestratorSoftGateBanner(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	sv *agentSessionView, sess agentsvc.Session,
) {
	if sv == nil || strings.TrimSpace(sv.orchestratorSoftGateNotice) == "" {
		return
	}
	notice := strings.TrimSpace(sv.orchestratorSoftGateNotice)
	if notice == "" {
		notice = tx.SchedOrcSoftGateBanner()
	}
	ui.Row(c.Key("orc-soft-gate-"+sess.ID)).FillWidth().Padding(6, 10).Radius(6).Gap(6).
		Background(p.Warning.Alpha(0.10)).Border(1, p.Warning.Alpha(0.30)).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(p.Warning).Shrink(0)
		ui.Text(c, notice).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0)
	})
}

func (a *app) applyOrchestratorRoleSlotOverride(targetSlot, sourceProfileID string) {
	targetSlot = strings.TrimSpace(targetSlot)
	sourceProfileID = strings.TrimSpace(sourceProfileID)
	if targetSlot == "" || sourceProfileID == "" || strings.EqualFold(targetSlot, sourceProfileID) {
		return
	}
	var src, dst agentsvc.ExecutionProfile
	var foundSrc, foundDst bool
	for _, prof := range a.executionProfilesList() {
		if strings.EqualFold(prof.ID, sourceProfileID) {
			src = prof.Clone()
			foundSrc = true
		}
		if strings.EqualFold(prof.ID, targetSlot) {
			dst = prof.Clone()
			foundDst = true
		}
	}
	if !foundSrc {
		return
	}
	if !foundDst {
		dst = agentsvc.ExecutionProfile{ID: targetSlot}
	}
	dst.ID = targetSlot
	dst.ProviderInstanceID = src.ProviderInstanceID
	dst.Driver = src.Driver
	dst.ServerID = src.ServerID
	dst.Model = src.Model
	dst.Effort = src.Effort
	dst.ServiceTier = src.ServiceTier
	a.agentUpsertProfile(localServerID, dst, nil)
}

func (a *app) triggerOrchestratorEnable(sessionID string, sv *agentSessionView, plannerSlot, executorSlot string) {
	if strings.TrimSpace(plannerSlot) == "" {
		plannerSlot = agentsvc.ProfileSlotPlanner
	}
	if strings.TrimSpace(executorSlot) == "" {
		executorSlot = agentsvc.ProfileSlotExecutor
	}
	if sv != nil {
		phase := "plan"
		if sv.orchestrator != nil && sv.orchestrator.Enabled && strings.TrimSpace(sv.orchestrator.Phase) != "" {
			phase = sv.orchestrator.Phase
		}
		sv.orchestrator = &agentsvc.OrchestratorState{
			Enabled:      true,
			Phase:        phase,
			PlannerSlot:  plannerSlot,
			ExecutorSlot: executorSlot,
		}
		if !strings.EqualFold(phase, "execute") {
			sv.orchestratorSoftGateNotice = ""
		}
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentOrchestratorEnable(sessionID, plannerSlot, executorSlot, nil)
	}
}

func (a *app) triggerOrchestratorDisable(sessionID string, sv *agentSessionView) {
	if sv != nil {
		sv.orchestrator = nil
		sv.orchestratorSoftGateNotice = ""
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentOrchestratorDisable(sessionID, nil)
	}
}

func (a *app) triggerOrchestratorForceReview(sessionID string, sv *agentSessionView) {
	if sv != nil {
		if sv.orchestrator == nil {
			sv.orchestrator = &agentsvc.OrchestratorState{
				Enabled:      true,
				Phase:        "plan_review",
				PlannerSlot:  agentsvc.ProfileSlotPlanner,
				ExecutorSlot: agentsvc.ProfileSlotExecutor,
			}
		} else {
			cp := sv.orchestrator.Clone()
			cp.Phase = "plan_review"
			sv.orchestrator = cp
		}
		sv.orchestratorSoftGateNotice = a.msg().SchedOrcSoftGateBanner()
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentOrchestratorForceReview(sessionID, nil)
	}
}

func parseAgentOrchestratorCommand(prompt string) (action, plannerSlot, executorSlot string, ok bool) {
	trimmed := strings.TrimSpace(prompt)
	lower := strings.ToLower(trimmed)
	var rest string
	switch {
	case lower == "/orchestrator" || lower == "/orc":
		return "toggle", "", "", true
	case strings.HasPrefix(lower, "/orchestrator "):
		rest = strings.TrimSpace(trimmed[len("/orchestrator "):])
	case strings.HasPrefix(lower, "/orc "):
		rest = strings.TrimSpace(trimmed[len("/orc "):])
	default:
		return "", "", "", false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "toggle", "", "", true
	}
	switch strings.ToLower(fields[0]) {
	case "on", "enable", "start":
		if len(fields) >= 2 {
			plannerSlot = fields[1]
		}
		if len(fields) >= 3 {
			executorSlot = fields[2]
		}
		return "enable", plannerSlot, executorSlot, true
	case "off", "disable", "stop":
		return "disable", "", "", true
	case "review", "force-review", "force_review":
		return "force_review", "", "", true
	case "status":
		return "status", "", "", true
	default:
		return "toggle", "", "", true
	}
}

func parseAgentSwarmCommand(prompt string) (action, argText, mode string, ok bool) {
	trimmed := strings.TrimSpace(prompt)
	lower := strings.ToLower(trimmed)
	if lower == "/swarm" {
		return "open", "", "adaptive", true
	}
	if !strings.HasPrefix(lower, "/swarm ") {
		return "", "", "", false
	}
	rest := strings.TrimSpace(trimmed[len("/swarm "):])
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "open", "", "adaptive", true
	}
	first := strings.ToLower(fields[0])
	switch first {
	case "stop", "end":
		return "stop", "", "", true
	case "status":
		return "status", "", "", true
	case "post":
		return "post", strings.TrimSpace(rest[len(fields[0]):]), "", true
	case "mode":
		if len(fields) >= 2 && strings.EqualFold(fields[1], "strict") {
			return "mode", "", "strict", true
		}
		return "mode", "", "adaptive", true
	case "--strict":
		if len(fields) == 1 {
			return "mode", "", "strict", true
		}
	case "--adaptive", "--auto":
		if len(fields) == 1 {
			return "mode", "", "adaptive", true
		}
	}
	mode = "adaptive"
	goalWords := make([]string, 0, len(fields))
	for _, tok := range fields {
		switch strings.ToLower(tok) {
		case "--strict":
			mode = "strict"
		case "--adaptive", "--auto":
			mode = "adaptive"
		default:
			goalWords = append(goalWords, tok)
		}
	}
	return "start", strings.TrimSpace(strings.Join(goalWords, " ")), mode, true
}

func (a *app) handleAgentOrchestratorCommand(blockID, action, plannerSlot, executorSlot string) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	pv.draft = ""
	if blk.SessionID == "" {
		pv.orchestratorPopoverOpen = true
		return
	}
	sv := a.agent.ensureSessionView(blk.SessionID)
	sess, _ := a.agentFindSession(blk.SessionID)
	orc := a.effectiveSessionOrchestrator(sv, sess)
	if plannerSlot == "" {
		plannerSlot = pv.orchestratorPlannerSlot
	}
	if executorSlot == "" {
		executorSlot = pv.orchestratorExecutorSlot
	}
	switch action {
	case "enable":
		a.triggerOrchestratorEnable(blk.SessionID, sv, plannerSlot, executorSlot)
	case "disable":
		a.triggerOrchestratorDisable(blk.SessionID, sv)
	case "force_review":
		a.triggerOrchestratorForceReview(blk.SessionID, sv)
	case "status":
		a.queueToast("info", orchestratorPhaseLabel(a.msg(), orc), "")
	default:
		if orc != nil && orc.Enabled {
			a.triggerOrchestratorDisable(blk.SessionID, sv)
		} else {
			a.triggerOrchestratorEnable(blk.SessionID, sv, plannerSlot, executorSlot)
		}
	}
}

func (a *app) handleAgentSwarmCommand(blockID, action, argText, mode string) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	pv.draft = ""
	sessionID := blk.SessionID
	if sessionID == "" {
		return
	}
	switch action {
	case "stop":
		a.triggerSwarmStop(sessionID)
	case "mode":
		a.triggerSwarmSetMode(sessionID, mode)
	case "status":
		a.ensureSwarmBoardSplitOpen(blockID, sessionID)
	case "post":
		a.triggerSwarmPost(sessionID, argText)
	case "open":
		a.ensureSwarmBoardSplitOpen(blockID, sessionID)
	case "start":
		if mode == "" {
			mode = "adaptive"
		}
		if a.hasAttachedServerForSession(sessionID) {
			a.agentSwarmStart(sessionID, argText, mode, func(res AgentSwarmStartResult, err error) {
				if err == nil {
					a.ensureSwarmBoardSplitOpen(blockID, sessionID)
				}
			})
		} else {
			a.applyAgentSwarmBoardDelta(sessionID, agentsvc.SwarmBoardDelta{
				SwarmID: "swarm-" + sessionID,
				Plan: &agentsvc.SwarmPlan{
					Goal: argText,
					Mode: mode,
				},
			})
			a.ensureSwarmBoardSplitOpen(blockID, sessionID)
		}
	}
}
