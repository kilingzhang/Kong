package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"slices"
	"sort"
	"strings"
	"time"
)

const hotSessionAttachLimit = 6

// recordHydrateTurnMeta persists authoritative per-turn status, raw server item
// count (before client-side compaction merges), timing metadata, and omitted
// item state from both initial hydrate and older-turn paging responses.
func (sv *SessionView) recordHydrateTurnMeta(t agentproto.HydrateTurn) {
	if sv == nil || t.TurnID == "" {
		return
	}
	if sv.TurnStatus == nil {
		sv.TurnStatus = make(map[string]string)
	}
	if t.Status != "" {
		sv.TurnStatus[t.TurnID] = t.Status
	}
	if sv.TurnServerItemCount == nil {
		sv.TurnServerItemCount = make(map[string]int)
	}
	sv.TurnServerItemCount[t.TurnID] = len(t.Items)
	if t.StartedAtMs > 0 {
		if sv.Disclosures.TurnStartedAtMs == nil {
			sv.Disclosures.TurnStartedAtMs = make(map[string]int64)
		}
		sv.Disclosures.TurnStartedAtMs[t.TurnID] = t.StartedAtMs
	}
	if t.DurationMs > 0 {
		if sv.Disclosures.TurnDurationMs == nil {
			sv.Disclosures.TurnDurationMs = make(map[string]int64)
		}
		sv.Disclosures.TurnDurationMs[t.TurnID] = t.DurationMs
	}
	if t.CompletedAtMs > 0 {
		if sv.Disclosures.TurnCompletedAtMs == nil {
			sv.Disclosures.TurnCompletedAtMs = make(map[string]int64)
		}
		sv.Disclosures.TurnCompletedAtMs[t.TurnID] = t.CompletedAtMs
	}
	sv.setTurnOmittedFromHydrateTurn(t)
}

// buildKnownTurnFingerprints summarizes completed turns already in memory so
// agent.session.attach can omit unchanged historical turns on re-hydration.
func BuildKnownTurnFingerprints(sv *SessionView) []agentproto.KnownTurnFingerprint {
	if sv == nil || len(sv.Items) == 0 || sv.historyRetention.source == sessionHistoryEvicted {
		return nil
	}
	type turnAcc struct {
		turnID       string
		itemCount    int
		allDone      bool
		maxOverlayMs int64
	}
	var order []*turnAcc
	byID := make(map[string]*turnAcc)
	for _, ri := range sv.Items {
		if ri == nil || ri.Optimistic || strings.TrimSpace(ri.TurnID) == "" {
			continue
		}
		acc, ok := byID[ri.TurnID]
		if !ok {
			acc = &turnAcc{turnID: ri.TurnID, allDone: true}
			byID[ri.TurnID] = acc
			order = append(order, acc)
		}
		acc.itemCount++
		itemActive := !ri.Completed || ri.Status == "running" || agentchat.ItemBackgroundRunning(ri)
		if !itemActive && ri.Kind == "subagent" {
			for _, sub := range ri.Subagents {
				if agentproto.IsSubagentActiveStatus(sub.Status) {
					itemActive = true
					break
				}
			}
		}
		if itemActive {
			acc.allDone = false
		}
		for _, ov := range ri.ExtensionOverlays {
			if ov == nil || gateway.TransientOverlayStatus(ov.Status) {
				continue
			}
			v := ov.UpdatedAtMs
			if v <= 0 {
				v = 1
			}
			if v > acc.maxOverlayMs {
				acc.maxOverlayMs = v
			}
		}
	}
	out := make([]agentproto.KnownTurnFingerprint, 0, len(order))
	for _, acc := range order {
		if sv.Hydration.RepairTurns[acc.turnID] {
			// Hold back turns whose cached overlays were discarded as transient so
			// the server re-sends them with authoritative overlay state.
			continue
		}
		omitted := 0
		if sv.OlderPull.TurnOmitted != nil && sv.OlderPull.TurnOmitted[acc.turnID] != nil && sv.OlderPull.TurnOmitted[acc.turnID].Count > 0 {
			omitted = sv.OlderPull.TurnOmitted[acc.turnID].Count
		}
		status := ""
		if acc.turnID == sv.ActiveTurnID || !acc.allDone {
			status = "inProgress"
		} else if sv.TurnStatus != nil {
			status = sv.TurnStatus[acc.turnID]
		}
		if status == "" {
			status = "completed"
		}
		itemCount := acc.itemCount
		if sv.TurnServerItemCount != nil && sv.TurnServerItemCount[acc.turnID] > 0 {
			itemCount = sv.TurnServerItemCount[acc.turnID]
		}
		ovVer := acc.maxOverlayMs
		out = append(out, agentproto.KnownTurnFingerprint{
			TurnID:         acc.turnID,
			Status:         status,
			ItemCount:      itemCount,
			OmittedItems:   omitted,
			OverlayVersion: &ovVer,
		})
	}
	return out
}

func (a *Controller) isSessionVisibleInWorkspace(sessionID string) bool {
	if sessionID == "" || a.Host.WorkspaceLayout() == nil {
		return false
	}
	for _, win := range a.Host.WorkspaceLayout().Windows {
		if win == nil {
			continue
		}
		for _, layer := range win.Layers {
			if layer == nil || layer.Minimized {
				continue
			}
			var ids []string
			kit.CollectLeafBlockIDs(layer.Layout, &ids)
			for _, bid := range ids {
				blk := a.Host.WorkspaceLayout().Blocks[bid]
				if blk == nil {
					continue
				}
				if blk.SessionID == sessionID || slices.Contains(blk.SideChatTabs, sessionID) {
					return true
				}
			}
		}
	}
	return false
}

// agentSessionEventRequiresRedraw returns false for high-frequency streaming
// body events targeting background (non-visible) sessions so server pushes
// update in-memory state with zero wasted UI redraws.
func (a *Controller) AgentSessionEventRequiresRedraw(ev agentproto.SessionEvent) bool {
	if ev.SessionID == "" || a.isSessionVisibleInWorkspace(ev.SessionID) {
		return true
	}
	switch ev.Type {
	case "agent_delta",
		"reasoning_summary_delta",
		"reasoning_text_delta",
		"reasoning_summary_part",
		"command_output_delta",
		"file_change_delta",
		"plan_delta",
		"item_started",
		"item_completed",
		"turn_diff_updated",
		"token_usage_updated",
		"subagent_updated":
		return false
	default:
		return true
	}
}

// selectHotSessionsToDetach returns non-desired attached sessions that should be
// detached right now. Active running sessions and the MRU top hotSessionAttachLimit
// sessions per node stay subscribed in memory for fast switches.
func (a *Controller) selectHotSessionsToDetach(desired map[string]struct{}) []string {
	type candidate struct {
		sid        string
		lastViewed time.Time
	}
	byServer := make(map[string][]candidate)
	for sid := range a.State.Attached {
		if _, need := desired[sid]; need {
			continue
		}
		sv := a.State.EnsureSessionView(sid)
		if sv.Status == "running" || sv.ActiveTurnID != "" {
			continue
		}
		if sess, ok := a.AgentFindSession(sid); ok && (sess.Status == "running" || sess.HasActiveWork()) {
			continue
		}
		ownerSID, _ := kit.SplitServerEntityID(sid)
		byServer[ownerSID] = append(byServer[ownerSID], candidate{
			sid:        sid,
			lastViewed: sv.Hydration.LastViewedAt,
		})
	}
	var toDetach []string
	for _, list := range byServer {
		if len(list) <= hotSessionAttachLimit {
			continue
		}
		sort.Slice(list, func(i, j int) bool {
			return list[i].lastViewed.After(list[j].lastViewed)
		})
		for _, evict := range list[hotSessionAttachLimit:] {
			toDetach = append(toDetach, evict.sid)
		}
	}
	return toDetach
}
