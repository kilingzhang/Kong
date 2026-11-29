package main

import (
	"kong/internal/agentproto"
	"time"
)

// agentAutoContinueRestartedSessions resumes top-level sessions that the server
// recovered after a restart. Continuation is determined by the persistent
// InterruptedByRestart marker; a reconnect to the same server process does not qualify.
func (a *app) agentAutoContinueRestartedSessions(serverID string) {
	if !a.prefs.Interface.AutoContinueRestartedSessions {
		return
	}
	sessions := a.agentRestartContinueCandidates(serverID, a.agentServerProcessStartedAt(serverID))
	for _, sess := range sessions {
		if a.agent.binCodex.restartContinueSent == nil {
			a.agent.binCodex.restartContinueSent = make(map[string]int64)
		}
		if a.agent.binCodex.restartContinueSent[sess.ID] == sess.UpdatedAt {
			continue
		}
		a.agent.binCodex.restartContinueSent[sess.ID] = sess.UpdatedAt
		blk := &UIBlock{SessionID: sess.ID}
		model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, nil)
		a.submitAgentTurn(agentTurnSubmitRequest{
			SessionID:     sess.ID,
			Prompt:        a.msg().AgentContinuePrompt(),
			Model:         model,
			Effort:        effort,
			SandboxMode:   sandbox,
			ServiceTier:   serviceTier,
			PreserveDraft: true,
		})
	}
}

func (a *app) agentRestartContinueCandidates(serverID string, serverStartedAt time.Time) []agentproto.Session {
	sid := normalizeServerID(serverID)
	var out []agentproto.Session
	for _, sess := range a.agent.index.Sessions {
		ownerSID, _ := splitServerEntityID(sess.ID)
		if ownerSID != sid {
			continue
		}
		if !agentSessionCanAutoContinueAfterRestart(sess, serverStartedAt) {
			continue
		}
		out = append(out, sess)
	}
	return out
}

func agentSessionCanAutoContinueAfterRestart(sess agentproto.Session, serverStartedAt time.Time) bool {
	if sess.ResourcePaused() || sess.Status != "interrupted" || !sess.InterruptedByRestart {
		return false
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

func (a *app) agentServerProcessStartedAt(serverID string) time.Time {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.server.status.StartedAt
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if st := a.gw.nodes[sid]; st != nil {
		return st.status.StartedAt
	}
	return time.Time{}
}
