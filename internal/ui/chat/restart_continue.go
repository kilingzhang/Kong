package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"time"
)

// agentAutoContinueRestartedSessions resumes top-level sessions that the server
// recovered after a restart. Continuation is determined by the persistent
// InterruptedByRestart marker; a reconnect to the same server process does not qualify.
func (a *Controller) AgentAutoContinueRestartedSessions(serverID string) {
	if !a.prefs.Interface.AutoContinueRestartedSessions {
		return
	}
	sessions := a.AgentRestartContinueCandidates(serverID, a.agentServerProcessStartedAt(serverID))
	for _, sess := range sessions {
		if a.State.BinCodex.RestartContinueSent == nil {
			a.State.BinCodex.RestartContinueSent = make(map[string]int64)
		}
		if a.State.BinCodex.RestartContinueSent[sess.ID] == sess.UpdatedAt {
			continue
		}
		a.State.BinCodex.RestartContinueSent[sess.ID] = sess.UpdatedAt
		a.SubmitAgentTurn(agentRestartContinueSubmitRequest(sess, a.Host.Msg().AgentContinuePrompt()))
	}
}

// agentRestartContinueSubmitRequest pins a server-initiated restart
// continuation to the session's persisted effective selection. Without the
// explicit fields, SubmitAgentTurn would resolve an arbitrary pane for the
// session and could reuse a stale picker override that no longer matches the
// selection every backend-driven continuation will use.
func agentRestartContinueSubmitRequest(sess agentproto.Session, prompt string) AgentTurnSubmitRequest {
	sel := sess.EffectiveUserSelection()
	return AgentTurnSubmitRequest{
		SessionID:     sess.ID,
		Prompt:        prompt,
		PreserveDraft: true,
		Engine:        agentproto.EngineForProfile(sel),
		Model:         sel.Model,
		Effort:        sel.Effort,
		SandboxMode:   agentproto.NormalizeRuntimeMode(sess.RuntimeMode),
		ServiceTier:   sel.ServiceTier,
	}
}

func (a *Controller) AgentRestartContinueCandidates(serverID string, serverStartedAt time.Time) []agentproto.Session {
	sid := pathfmt.NormalizeServerID(serverID)
	var out []agentproto.Session
	for _, sess := range a.State.Index.Sessions {
		ownerSID, _ := kit.SplitServerEntityID(sess.ID)
		if ownerSID != sid {
			continue
		}
		if !AgentSessionCanAutoContinueAfterRestart(sess, serverStartedAt) {
			continue
		}
		out = append(out, sess)
	}
	return out
}

func AgentSessionCanAutoContinueAfterRestart(sess agentproto.Session, serverStartedAt time.Time) bool {
	if sess.ResourcePaused() || sess.Status != "interrupted" || !sess.InterruptedByRestart {
		return false
	}
	if rec := sess.RestartRecovery; rec != nil {
		if rec.SettledOverride == "settled" || rec.ContinuationChain > 3 {
			return false
		}
	}
	if sess.ArchivedAt != nil || sess.IsHiddenChild() || sess.IsCreation() {
		return false
	}
	if sess.PendingCount > 0 || sess.PendingApprovalCount > 0 {
		return false
	}
	if sess.AwaitingInput {
		return false
	}
	// RecoverRunningSessions stamps UpdatedAt immediately after the server starts.
	// Ignore a marker left over from an older process if one is still on disk.
	if !serverStartedAt.IsZero() && sess.UpdatedAt > 0 && sess.UpdatedAt+5000 < serverStartedAt.UnixMilli() {
		return false
	}
	return true
}

func (a *Controller) agentServerProcessStartedAt(serverID string) time.Time {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID {
		return a.Host.ServerStartedAt()
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if st := a.gw.Nodes[sid]; st != nil {
		return st.Status.StartedAt
	}
	return time.Time{}
}
