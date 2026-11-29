package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	"kong/locales"
	"strings"
)

type orchestratorPaneUIState = orchestratorui.PaneUIState
type swarmBoardUIState = orchestratorui.SwarmBoardUIState

type agentSessionHydrateState = agentchat.SessionHydrateState

func (a *app) ensureOrchestratorPaneUIState(sessionID string) *orchestratorPaneUIState {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.orchestratorPaneUI == nil {
		sv.orchestratorPaneUI = &orchestratorPaneUIState{}
	}
	return sv.orchestratorPaneUI
}

func (a *app) ensureSwarmBoardUIState(sessionID string) *swarmBoardUIState {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.swarmBoardUI == nil {
		sv.swarmBoardUI = orchestratorui.NewSwarmBoardUIState()
	}
	return sv.swarmBoardUI
}

func (a *app) swarmBoardJumpToSeq(sessionID string, seq int64) {
	if sessionID == "" || seq <= 0 {
		return
	}
	st := a.ensureSwarmBoardUIState(sessionID)
	st.HighlightSeq = seq
	st.PendingJumpSeq = seq
	st.PinnedBottom = false
	a.invalidateAllWindows()
}

func (a *app) effectiveSessionOrchestrator(sv *agentSessionView, sess agentproto.Session) *agentproto.OrchestratorState {
	if sv != nil && sv.Orchestrator != nil {
		return sv.Orchestrator
	}
	return sess.Schedulers.Orchestrator
}

func (a *app) availableComposerOrchestrations(tx locales.Messages) []composerModelRowItem {
	return []composerModelRowItem{
		{
			Engine:          composerScopeOrchestration,
			AgentLabel:      tx.ComposerPickerOrchestration(),
			AgentIcon:       kit.AgentPlanRunIcon,
			Value:           orchestrationIDOrchestrator,
			Label:           tx.SchedOrcCapsuleLabel(),
			Subtitle:        tx.SchedOrcPickerDesc(),
			IsOrchestration: true,
		},
	}
}

func (a *app) activePaneOrchestration(blk *UIBlock, pv *agentPaneView, sv *agentSessionView) (string, *agentproto.OrchestratorState) {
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
	if strings.ToLower(strings.TrimSpace(orchID)) == orchestrationIDOrchestrator {
		if blk != nil && blk.SessionID != "" {
			sv := a.agent.ensureSessionView(blk.SessionID)
			pv.pendingOrchestrationID = ""
			a.triggerOrchestratorEnable(blk.SessionID, sv, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor)
			a.ensureOrchestratorSplitOpen(blk.ID, blk.SessionID)
		} else {
			pv.pendingOrchestrationID = orchestrationIDOrchestrator
		}
	}
	pv.pickerUI.modelPickerQuery = ""
	pv.pickerUI.modelListOpen = false
	pv.pickerUI.modelPickerOpen = false
	_ = closePopover
	a.invalidateAllWindows()
}
