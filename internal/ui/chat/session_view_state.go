package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
)

type AgentSessionHydrateState = agentchat.SessionHydrateState

func (a *Controller) EffectiveSessionOrchestrator(sv *SessionView, sess agentproto.Session) *agentproto.OrchestratorState {
	if sv != nil && sv.Orchestrator != nil {
		return sv.Orchestrator
	}
	return sess.Schedulers.Orchestrator
}

func (a *Controller) availableComposerOrchestrations(blk *kit.UIBlock, tx locales.Messages) []composerModelRowItem {
	if !a.isRootChatPane(blk) {
		return nil
	}
	return []composerModelRowItem{
		{
			Engine:          ComposerScopeOrchestration,
			AgentLabel:      tx.ComposerPickerOrchestration(),
			AgentIcon:       kit.AgentPlanRunIcon,
			Value:           OrchestrationIDOrchestrator,
			Label:           tx.SchedOrcCapsuleLabel(),
			Subtitle:        tx.SchedOrcPickerDesc(),
			IsOrchestration: true,
		},
	}
}

// isRootChatPane reports whether blk can run Goal, Orchestrator, or a room.
// Side chats and subagents cannot.
func (a *Controller) isRootChatPane(blk *kit.UIBlock) bool {
	if kit.IsDraftSideChatBlock(blk) {
		return false
	}
	if blk == nil || blk.SessionID == "" {
		return true
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	return !ok || (!sess.IsSideChat() && !sess.IsSubagent())
}

func (a *Controller) ActivePaneOrchestration(blk *kit.UIBlock, pv *PaneView, sv *SessionView) (string, *agentproto.OrchestratorState) {
	if blk != nil && blk.SessionID != "" {
		sess, _ := a.AgentFindSession(blk.SessionID)
		if orc := a.EffectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
			return OrchestrationIDOrchestrator, orc
		}
		return "", nil
	}
	if pv != nil && pv.PendingOrchestrationID != "" {
		return pv.PendingOrchestrationID, nil
	}
	return "", nil
}

func (a *Controller) SelectComposerOrchestration(blk *kit.UIBlock, pv *PaneView, orchID string, closePopover bool) {
	if pv == nil {
		return
	}
	if strings.ToLower(strings.TrimSpace(orchID)) == OrchestrationIDOrchestrator {
		if blk != nil && blk.SessionID != "" {
			sv := a.State.EnsureSessionView(blk.SessionID)
			pv.PendingOrchestrationID = ""
			a.TriggerOrchestratorEnable(blk.SessionID, sv, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor)
			a.Host.EnsureOrchestratorSplitOpen(blk.ID, blk.SessionID)
		} else {
			pv.PendingOrchestrationID = OrchestrationIDOrchestrator
		}
	}
	pv.PickerUI.ModelPickerQuery = ""
	pv.PickerUI.ModelListOpen = false
	pv.PickerUI.ModelPickerOpen = false
	_ = closePopover
	a.Host.InvalidateAllWindows()
}
