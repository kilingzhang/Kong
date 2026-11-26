package main

import (
	"slices"
	"sort"
	"strings"
	"time"

	"kong/internal/agentsvc"
)

const hotSessionAttachLimit = 6

func (a *app) serverInstanceIDFor(serverID string) string {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return strings.TrimSpace(a.server.status.InstanceID)
	}
	if conn, ok := a.remoteConnSnapshot(sid); ok {
		return strings.TrimSpace(conn.status.InstanceID)
	}
	return ""
}

// buildKnownTurnFingerprints summarizes completed turns already in memory so
// agent.session.attach can omit unchanged historical turns on re-hydration.
func buildKnownTurnFingerprints(sv *agentSessionView) []agentsvc.KnownTurnFingerprint {
	if sv == nil || len(sv.items) == 0 {
		return nil
	}
	type turnAcc struct {
		turnID    string
		itemCount int
		allDone   bool
	}
	var order []*turnAcc
	byID := make(map[string]*turnAcc)
	for _, ri := range sv.items {
		if ri == nil || ri.optimistic || strings.TrimSpace(ri.TurnID) == "" {
			continue
		}
		acc, ok := byID[ri.TurnID]
		if !ok {
			acc = &turnAcc{turnID: ri.TurnID, allDone: true}
			byID[ri.TurnID] = acc
			order = append(order, acc)
		}
		acc.itemCount++
		if !ri.Completed || ri.Status == "running" || ri.DetailTruncated {
			acc.allDone = false
		}
	}
	out := make([]agentsvc.KnownTurnFingerprint, 0, len(order))
	for _, acc := range order {
		if sv.turnOmitted != nil && sv.turnOmitted[acc.turnID] != nil && sv.turnOmitted[acc.turnID].Count > 0 {
			continue
		}
		status := ""
		if sv.turnStatus != nil {
			status = sv.turnStatus[acc.turnID]
		}
		if status == "" {
			if acc.turnID == sv.activeTurnID || !acc.allDone {
				status = "inProgress"
			} else {
				status = "completed"
			}
		}
		out = append(out, agentsvc.KnownTurnFingerprint{
			TurnID:    acc.turnID,
			Status:    status,
			ItemCount: acc.itemCount,
		})
	}
	return out
}

func (a *app) isSessionVisibleInWorkspace(sessionID string) bool {
	if sessionID == "" || a.layout == nil {
		return false
	}
	for _, win := range a.layout.Windows {
		if win == nil {
			continue
		}
		for _, layer := range win.Layers {
			if layer == nil || layer.Minimized {
				continue
			}
			var ids []string
			collectLeafBlockIDs(layer.Layout, &ids)
			for _, bid := range ids {
				blk := a.layout.Blocks[bid]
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
func (a *app) agentSessionEventRequiresRedraw(ev agentsvc.SessionEvent) bool {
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
func (a *app) selectHotSessionsToDetach(desired map[string]struct{}) []string {
	type candidate struct {
		sid        string
		lastViewed time.Time
	}
	byServer := make(map[string][]candidate)
	for sid := range a.agent.attached {
		if _, need := desired[sid]; need {
			continue
		}
		sv := a.agent.ensureSessionView(sid)
		if sv.status == "running" || sv.activeTurnID != "" {
			continue
		}
		if sess, ok := a.agentFindSession(sid); ok && (sess.Status == "running" || sess.HasActiveWork()) {
			continue
		}
		ownerSID, _ := splitServerEntityID(sid)
		byServer[ownerSID] = append(byServer[ownerSID], candidate{
			sid:        sid,
			lastViewed: sv.lastViewedAt,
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
