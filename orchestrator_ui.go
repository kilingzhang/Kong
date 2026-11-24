package main

import (
	"strings"

	"kong/internal/agentsvc"
	"kong/locales"
)

func (a *app) effectiveSessionOrchestrator(sv *agentSessionView, sess agentsvc.Session) *agentsvc.OrchestratorState {
	if sv != nil && sv.orchestrator != nil {
		return sv.orchestrator
	}
	return sess.Schedulers.Orchestrator
}

func isOrchestratorSessionRunning(sv *agentSessionView, sess agentsvc.Session) bool {
	if sv != nil && strings.TrimSpace(sv.status) != "" {
		return strings.EqualFold(strings.TrimSpace(sv.status), "running")
	}
	return strings.EqualFold(strings.TrimSpace(sess.Status), "running")
}

func orchestratorHasCompletedRound(sv *agentSessionView, sess agentsvc.Session, orc *agentsvc.OrchestratorState) bool {
	if orc != nil && strings.TrimSpace(orc.ActivePlan) != "" {
		return true
	}
	if sv != nil && (len(sv.items) > 0 || len(sv.schedulerEvents) > 0) {
		return true
	}
	return sess.MessageCount > 0
}

func orchestratorSessionStatusLabel(tx locales.Messages, sv *agentSessionView, sess agentsvc.Session, orc *agentsvc.OrchestratorState) string {
	if orc == nil || !orc.Enabled {
		return tx.SchedOrcPhaseInactive()
	}
	if !isOrchestratorSessionRunning(sv, sess) {
		if orchestratorHasCompletedRound(sv, sess, orc) {
			return tx.SchedOrcPhaseFinished()
		}
		return tx.SchedOrcPhaseReady()
	}
	return orchestratorPhaseLabel(tx, orc)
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

func (a *app) orchestratorGlobalSlotModels(tx locales.Messages) (plannerName, executorName string) {
	plannerName = tx.SchedProfilesSlotPlanner()
	executorName = tx.SchedProfilesSlotExecutor()
	for _, prof := range a.executionProfilesList() {
		switch strings.ToLower(strings.TrimSpace(prof.ID)) {
		case agentsvc.ProfileSlotPlanner:
			plannerName = a.profileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
		case agentsvc.ProfileSlotExecutor:
			executorName = a.profileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
		}
	}
	return plannerName, executorName
}

// availableComposerOrchestrations returns the registered multi-agent orchestration modes
// selectable under the "Orchestration" scope in the composer model picker.
func (a *app) availableComposerOrchestrations(tx locales.Messages) []composerModelRowItem {
	return []composerModelRowItem{
		{
			Engine:          composerScopeOrchestration,
			AgentLabel:      tx.ComposerPickerOrchestration(),
			AgentIcon:       agentPlanRunIcon,
			Value:           orchestrationIDOrchestrator,
			Label:           tx.SchedOrcCapsuleLabel(),
			Subtitle:        tx.SchedOrcPickerDesc(),
			IsOrchestration: true,
		},
	}
}

func (a *app) activePaneOrchestration(blk *UIBlock, pv *agentPaneView, sv *agentSessionView) (string, *agentsvc.OrchestratorState) {
	if blk != nil && blk.SessionID != "" {
		sess, _ := a.agentFindSession(blk.SessionID)
		if orc := a.effectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
			return orchestrationIDOrchestrator, orc
		}
		return "", nil
	}
	if pv != nil && pv.pendingOrchestrationID != "" {
		return pv.pendingOrchestrationID, nil
	}
	return "", nil
}

func (a *app) selectComposerOrchestration(blk *UIBlock, pv *agentPaneView, orchID string, closePopover bool) {
	if pv == nil {
		return
	}
	normID := strings.ToLower(strings.TrimSpace(orchID))
	switch normID {
	case orchestrationIDOrchestrator:
		if blk != nil && blk.SessionID != "" {
			sv := a.agent.ensureSessionView(blk.SessionID)
			pv.pendingOrchestrationID = ""
			a.triggerOrchestratorEnable(blk.SessionID, sv, agentsvc.ProfileSlotPlanner, agentsvc.ProfileSlotExecutor)
			a.ensureOrchestratorSplitOpen(blk.ID, blk.SessionID)
		} else {
			pv.pendingOrchestrationID = orchestrationIDOrchestrator
		}
	}
	pv.modelPickerQuery = ""
	pv.modelListOpen = false
	pv.modelPickerOpen = false
	_ = closePopover
	a.invalidateAllWindows()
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
		switch action {
		case "enable":
			pv.pendingOrchestrationID = orchestrationIDOrchestrator
		case "disable":
			pv.pendingOrchestrationID = ""
		case "status":
			pv.modelPickerOpen = true
			pv.modelListOpen = true
			pv.modelPickerScope = composerScopeOrchestration
		default:
			if pv.pendingOrchestrationID != "" {
				pv.pendingOrchestrationID = ""
			} else {
				pv.pendingOrchestrationID = orchestrationIDOrchestrator
			}
		}
		a.invalidateAllWindows()
		return
	}
	sv := a.agent.ensureSessionView(blk.SessionID)
	sess, _ := a.agentFindSession(blk.SessionID)
	orc := a.effectiveSessionOrchestrator(sv, sess)
	if plannerSlot == "" {
		plannerSlot = agentsvc.ProfileSlotPlanner
	}
	if executorSlot == "" {
		executorSlot = agentsvc.ProfileSlotExecutor
	}
	switch action {
	case "enable":
		a.triggerOrchestratorEnable(blk.SessionID, sv, plannerSlot, executorSlot)
		a.ensureOrchestratorSplitOpen(blockID, blk.SessionID)
	case "disable":
		a.triggerOrchestratorDisable(blk.SessionID, sv)
	case "force_review":
		a.triggerOrchestratorForceReview(blk.SessionID, sv)
		a.ensureOrchestratorSplitOpen(blockID, blk.SessionID)
	case "status":
		a.ensureOrchestratorSplitOpen(blockID, blk.SessionID)
	default:
		if orc != nil && orc.Enabled {
			a.triggerOrchestratorDisable(blk.SessionID, sv)
		} else {
			a.triggerOrchestratorEnable(blk.SessionID, sv, plannerSlot, executorSlot)
			a.ensureOrchestratorSplitOpen(blockID, blk.SessionID)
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
