package chat

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func agentPromptSuggestionDismissKey(sessionID, turnID string) string {
	return sessionID + "\x00" + turnID
}

func (a *Controller) agentIsPromptSuggestionDismissed(sessionID, turnID string) bool {
	if a == nil || sessionID == "" || turnID == "" || len(a.State.dismissedSuggestions) == 0 {
		return false
	}
	return a.State.dismissedSuggestions[agentPromptSuggestionDismissKey(sessionID, turnID)]
}

func (a *Controller) agentDismissPromptSuggestion(sessionID, turnID string) {
	if a == nil || sessionID == "" || turnID == "" {
		return
	}
	if a.State.dismissedSuggestions == nil {
		a.State.dismissedSuggestions = make(map[string]bool)
	}
	a.State.dismissedSuggestions[agentPromptSuggestionDismissKey(sessionID, turnID)] = true
}

func (a *Controller) agentOfferedPromptSuggestion(blk *kit.UIBlock, pv *PaneView, sv *SessionView, running, isDraft bool) string {
	if a == nil || isDraft || running || blk == nil || blk.SessionID == "" || pv == nil || sv == nil {
		return ""
	}
	if !a.gwMgr.PromptSuggestionsEnabledForSession(blk.SessionID) {
		return ""
	}
	if pv.Creating.CreatingSession || a.Host.Voice().IsActive(blk.ID) {
		return ""
	}
	if pv.Draft != "" || agentHasSendableContent(pv) || len(sv.PendingRequests) > 0 || len(sv.Sched.QueuedTurns) > 0 || len(sv.Sched.PendingSystemEvents) > 0 {
		return ""
	}
	if pv.PickerUI.Models.Open || pv.ReqDeck.ReviewPopoverOpen || pv.ReqDeck.HooksPopoverOpen || pv.ReqDeck.ContextPopoverOpen || pv.ReqDeck.CreationPopoverOpen || a.Host.TDBlockingOrMenuOpen(blk.ID) {
		return ""
	}
	if sv.ActiveTurnID != "" || sv.Status == "running" || sv.Interrupted || sv.Status == "interrupted" || sv.Status == "error" {
		return ""
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	if !ok || sess.IsCreation() || sess.HasActiveWork() {
		return ""
	}
	if sv.PromptSuggestion == nil {
		return ""
	}
	tid := strings.TrimSpace(sv.PromptSuggestion.TurnID)
	text := strings.TrimSpace(sv.PromptSuggestion.Text)
	if tid == "" || text == "" {
		return ""
	}
	if sv.LatestTurnID != "" && sv.LatestTurnID != tid {
		return ""
	}
	if a.agentIsPromptSuggestionDismissed(blk.SessionID, tid) {
		return ""
	}
	return text
}

func (a *Controller) applyAgentHydratePromptSuggestion(sv *SessionView, res agentproto.HydrateResult, statusAuthoritative bool) bool {
	if sv == nil {
		return false
	}
	if !a.gwMgr.PromptSuggestionsEnabledForSession(res.Session.ID) {
		if sv.PromptSuggestion != nil {
			sv.PromptSuggestion = nil
			return true
		}
		return false
	}
	if statusAuthoritative && (res.ActiveTurnID != "" || sv.Status == "running" || res.Session.HasActiveWork() || len(res.QueuedTurns) > 0 || len(res.PendingSystemEvents) > 0 || sv.Interrupted || sv.Status == "error") {
		if sv.PromptSuggestion != nil {
			sv.PromptSuggestion = nil
			return true
		}
		return false
	}
	if res.PromptSuggestion != nil &&
		strings.TrimSpace(res.PromptSuggestion.Text) != "" &&
		strings.TrimSpace(res.PromptSuggestion.TurnID) != "" {
		tid := strings.TrimSpace(res.PromptSuggestion.TurnID)
		txt := strings.TrimSpace(res.PromptSuggestion.Text)
		if len(res.Turns) == 0 || sv.LatestTurnID == "" || sv.LatestTurnID == tid {
			changed := sv.PromptSuggestion == nil || sv.PromptSuggestion.TurnID != tid || sv.PromptSuggestion.Text != txt
			sv.PromptSuggestion = &agentproto.PromptSuggestion{
				TurnID: tid,
				Text:   txt,
			}
			if len(res.Turns) == 0 && (sv.LatestTurnID == "" || statusAuthoritative) {
				sv.LatestTurnID = tid
			} else if sv.LatestTurnID == "" {
				sv.LatestTurnID = tid
			}
			return changed
		}
		return false
	}
	if sv.PromptSuggestion != nil {
		lastTurnID := ""
		if nTurns := len(res.Turns); nTurns > 0 {
			lastTurnID = strings.TrimSpace(res.Turns[nTurns-1].TurnID)
		}
		if (lastTurnID != "" && lastTurnID != sv.PromptSuggestion.TurnID) ||
			(sv.LatestTurnID != "" && sv.LatestTurnID != sv.PromptSuggestion.TurnID) {
			sv.PromptSuggestion = nil
			return true
		}
	}
	return false
}

func (a *Controller) clearAllPromptSuggestions() {
	if a == nil {
		return
	}
	for _, sv := range a.State.Sessions {
		if sv != nil {
			sv.PromptSuggestion = nil
		}
	}
}

func (a *Controller) SyncAgentExperimentalSettings() {
	if a == nil {
		return
	}
	a.State.settingSyncs.experimental++
	enabled := a.prefs.Developer.PromptSuggestions
	if !enabled {
		a.clearAllPromptSuggestions()
	}
	if !a.gwMgr.HasControlBackendFor(gateway.LocalServerID) {
		return
	}
	cfg := agentproto.ExperimentalConfig{PromptSuggestions: enabled}
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		_ = a.gwMgr.CallServerNode(ctx, gateway.LocalServerID, "agent.experimental.configure", cfg, nil)
	})
}

// agentExperimentalStatusFetch is swapped in tests to make the pull-on-connect
// race deterministic; it always targets the local server client.
var AgentExperimentalStatusFetch = func(ctx context.Context, client *kongrpc.Client) (agentproto.ExperimentalState, error) {
	var st agentproto.ExperimentalState
	err := client.Call(ctx, "agent.experimental.status", nil, &st)
	return st, err
}

var AgentExperimentalRunOnMain = mygo.RunOnMain

// refreshAgentExperimentalStatusAsync pulls the local server's experimental
// switches. The server stays authoritative across reconnects; a stale response
// is dropped when the user has toggled a switch in the meantime.
func (a *Controller) RefreshAgentExperimentalStatusAsync() {
	if a == nil {
		return
	}
	if !a.gwMgr.HasControlBackendFor(gateway.LocalServerID) && !a.Host.ServerConnected() {
		return
	}
	client := a.Host.ActiveKongdClient()
	seq := a.State.settingSyncs.experimental
	gen := a.Host.ServerGen()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			st  agentproto.ExperimentalState
			err error
		)
		if client != nil {
			st, err = AgentExperimentalStatusFetch(ctx, client)
		} else {
			err = a.gwMgr.CallServerNode(ctx, gateway.LocalServerID, "agent.experimental.status", nil, &st)
		}
		if err != nil {
			return
		}
		AgentExperimentalRunOnMain(func() {
			if a.Host.ServerGen() != gen || a.State.settingSyncs.experimental != seq {
				return
			}
			a.applyAgentExperimentalState(st)
		})
	}()
}

func (a *Controller) applyAgentExperimentalState(st agentproto.ExperimentalState) {
	if a == nil {
		return
	}
	a.State.settingSyncs.experimental++
	if !st.Config.PromptSuggestions {
		a.clearAllPromptSuggestions()
	}
	if a.prefs.Developer.PromptSuggestions != st.Config.PromptSuggestions {
		a.prefs.Developer.PromptSuggestions = st.Config.PromptSuggestions
		a.Host.InvalidateAllWindows()
	}
}

func (a *Controller) SyncAgentArchivePolicySettings() {
	if a == nil {
		return
	}
	a.State.settingSyncs.archivePolicy++
	cfg := agentproto.NormalizeArchivePolicyConfig(agentproto.ArchivePolicyConfig{
		SettledAfter: a.prefs.Archive.AutoArchiveSettledAfter,
	})
	if !a.gwMgr.HasControlBackendFor(gateway.LocalServerID) {
		return
	}
	a.gwMgr.RunAgentRPC(func() {
		// The chats it archives leave the list by the server's own events.
		_ = a.gwMgr.CallServerNode(context.Background(), gateway.LocalServerID, "agent.archive_policy.configure", cfg, nil)
	})
}

var agentArchivePolicyFetch = func(ctx context.Context, client *kongrpc.Client) (agentproto.ArchivePolicyConfig, error) {
	var cfg agentproto.ArchivePolicyConfig
	err := client.Call(ctx, "agent.archive_policy.status", nil, &cfg)
	return cfg, err
}

func (a *Controller) RefreshAgentArchivePolicyAsync() {
	if a == nil {
		return
	}
	if !a.gwMgr.HasControlBackendFor(gateway.LocalServerID) && !a.Host.ServerConnected() {
		return
	}
	client := a.Host.ActiveKongdClient()
	seq := a.State.settingSyncs.archivePolicy
	gen := a.Host.ServerGen()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			cfg agentproto.ArchivePolicyConfig
			err error
		)
		if client != nil {
			cfg, err = agentArchivePolicyFetch(ctx, client)
		} else {
			err = a.gwMgr.CallServerNode(ctx, gateway.LocalServerID, "agent.archive_policy.status", nil, &cfg)
		}
		if err != nil {
			return
		}
		AgentExperimentalRunOnMain(func() {
			if a.Host.ServerGen() != gen || a.State.settingSyncs.archivePolicy != seq {
				return
			}
			a.ApplyAgentArchivePolicy(cfg)
		})
	}()
}

func (a *Controller) ApplyAgentArchivePolicy(cfg agentproto.ArchivePolicyConfig) {
	if a == nil {
		return
	}
	a.State.settingSyncs.archivePolicy++
	norm := agentproto.NormalizeArchivePolicyConfig(cfg)
	if a.prefs.Archive.AutoArchiveSettledAfter != norm.SettledAfter {
		a.prefs.Archive.AutoArchiveSettledAfter = norm.SettledAfter
		a.Host.InvalidateAllWindows()
	}
}
