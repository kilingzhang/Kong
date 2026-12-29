package chat

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

// SetSessionOverviewActive makes active-shelf sessions visible to the live
// overview. It also updates subscriptions immediately so newly opened cards do
// not wait for another workspace layout change.
func (a *Controller) SetSessionOverviewActive(active bool) {
	if a == nil || a.sessionOverviewOpen == active {
		return
	}
	if active {
		clear(a.sessionOverviewPanes)
	}
	a.sessionOverviewOpen = active
	if a.gwMgr != nil {
		a.SyncAgentAttachments()
	}
}

// SessionOverviewActive reports whether the session overview is open.
func (a *Controller) SessionOverviewActive() bool {
	return a != nil && a.sessionOverviewOpen
}

// SubmitOverviewPrompt sends or steers a quick message directly to sessionID
// from the session overview without binding it to a workspace pane.
func (a *Controller) SubmitOverviewPrompt(sessionID, prompt string) {
	prompt = strings.TrimSpace(prompt)
	if a == nil || sessionID == "" || prompt == "" {
		return
	}
	sess, ok := a.AgentFindSession(sessionID)
	if !ok || sess.IsProviderNativeSubagent() {
		return
	}
	sel := sess.EffectiveUserSelection()
	engine := agentproto.EngineForProfile(sel)
	sandbox := agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
	sv := a.State.Sessions[sessionID]
	if sv != nil {
		sv.PromptSuggestion = nil
	}
	if sess.HasActiveWork() || (sv != nil && sv.Status == "running") {
		var declined []string
		if sv != nil {
			declined = agentchat.RedirectableApprovals(sessionID, sv.PendingRequests)
		}
		steerNow := sess.IsBotChat() || len(declined) > 0 || (a.gwMgr != nil && a.gwMgr.DefaultFollowUpSteer())
		req := AgentTurnEnqueueReq{
			SessionID:         sessionID,
			Prompt:            prompt,
			Engine:            engine,
			Model:             sel.Model,
			Effort:            sel.Effort,
			sandboxMode:       sandbox,
			ServiceTier:       sel.ServiceTier,
			preserveDraft:     true,
			declineRequestIDs: declined,
		}
		if steerNow {
			a.agentSteerTurnWithOptions(req)
			return
		}
		a.agentEnqueueTurnWithEngine(req)
		return
	}
	a.SubmitAgentTurn(AgentTurnSubmitRequest{
		SessionID:     sessionID,
		Prompt:        prompt,
		PreserveDraft: true,
		Engine:        engine,
		Model:         sel.Model,
		Effort:        sel.Effort,
		SandboxMode:   sandbox,
		ServiceTier:   sel.ServiceTier,
	})
}

func (a *Controller) sessionOverviewDesired() map[string]struct{} {
	if a == nil || !a.sessionOverviewOpen {
		return nil
	}
	var desired map[string]struct{}
	for _, sess := range a.State.Index.Sessions {
		if sess.ArchivedAt != nil || sess.SettledAt != nil || sess.IsHiddenChild() || a.hiddenSession(sess) ||
			IsUntouchedEmptySession(sess) {
			continue
		}
		if desired == nil {
			desired = make(map[string]struct{})
		}
		desired[sess.ID] = struct{}{}
	}
	return desired
}

func (a *Controller) syncSessionOverviewAttachments() {
	if a != nil && a.sessionOverviewOpen && a.gwMgr != nil {
		a.SyncAgentAttachments()
	}
}
