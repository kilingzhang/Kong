package chat

import (
	"context"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"maps"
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
	sv.recordHydrateTurnMetaWithForce(t, true)
}

func (sv *SessionView) recordHydrateTurnMetaWithForce(t agentproto.HydrateTurn, force bool) {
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
	sv.TurnServerItemCount[t.TurnID] = t.WholeCount()
	if t.EarlierStepsBefore != "" && t.ItemCount == 0 {
		delete(sv.TurnServerItemCount, t.TurnID) // a server that does not say how many there are
	}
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
}

// buildKnownTurnFingerprints summarizes completed turns already in memory so
// agent.session.attach can omit unchanged historical turns on re-hydration.
func BuildKnownTurnFingerprints(sv *SessionView) []agentproto.KnownTurnFingerprint {
	if sv == nil || !sv.Hydration.Hydrated || len(sv.Items) == 0 || sv.historyRetention.source == sessionHistoryEvicted {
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
		if sv.OlderPull.EarlierSteps[acc.turnID] != nil && sv.TurnServerItemCount[acc.turnID] == 0 {
			continue // held in part, so there is nothing to compare
		}
		if sv.Hydration.RepairTurns[acc.turnID] {
			// Hold back turns whose cached overlays were discarded as transient so
			// the server re-sends them with authoritative overlay state.
			continue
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
	if ev.SessionID == "" || a.sessionOverviewOpen || a.workPreviewSession == ev.SessionID || a.isSessionVisibleInWorkspace(ev.SessionID) {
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

func (a *Controller) collectPendingMetaDesired(paneDesired map[string]struct{}) map[string]struct{} {
	if a == nil || (a.Host.IsDesktopPlatform() && !a.Host.UsesPhoneSessionRoot()) {
		return nil
	}
	var pending map[string]struct{}
	for _, sess := range a.State.Index.Sessions {
		if sess.ArchivedAt != nil || sess.SettledAt != nil || sess.IsHiddenChild() || a.hiddenSession(sess) || sess.PendingCount <= 0 {
			continue
		}
		if _, inPane := paneDesired[sess.ID]; inPane {
			continue
		}
		if pending == nil {
			pending = make(map[string]struct{})
		}
		pending[sess.ID] = struct{}{}
	}
	return pending
}

func mergeDesiredSessionSets(primary, extra map[string]struct{}) map[string]struct{} {
	if len(extra) == 0 {
		return primary
	}
	merged := make(map[string]struct{}, len(primary)+len(extra))
	maps.Copy(merged, primary)
	maps.Copy(merged, extra)
	return merged
}

func (a *Controller) syncPendingMetaAttachments(pendingMeta map[string]struct{}) {
	for sid := range pendingMeta {
		sv := a.State.EnsureSessionView(sid)
		sv.StopDetachTimer()
		if a.State.Attached[sid] {
			if len(sv.PendingRequests) > 0 || sv.Hydration.AttachInFlight || sv.Hydration.Hydrating || sv.Hydration.AttachDebounceTimer != nil || sv.Hydration.HydrateError {
				continue
			}
			ownerSID, _ := kit.SplitServerEntityID(sid)
			if !a.gwMgr.HasControlBackendFor(ownerSID) {
				continue
			}
			a.AgentAttachSessionMetadata(sid)
			continue
		}
		ownerSID, _ := kit.SplitServerEntityID(sid)
		if !a.gwMgr.HasControlBackendFor(ownerSID) {
			continue
		}
		a.State.Attached[sid] = true
		sv.Hydration.AttachSeq++
		a.AgentAttachSessionMetadata(sid)
	}
}

func (a *Controller) hasInFlightRemoteAttachForServer(ownerSID, excludeSessionID string) bool {
	if pathfmt.NormalizeServerID(ownerSID) == gateway.LocalServerID {
		return false
	}
	for id, view := range a.State.Sessions {
		if view == nil || id == excludeSessionID || !view.Hydration.AttachInFlight {
			continue
		}
		if sid, _ := kit.SplitServerEntityID(id); sid == ownerSID {
			return true
		}
	}
	return false
}

func (a *Controller) SyncAgentAttachments() {
	wl := a.Host.EnsureLayout()
	pinsReleased := a.syncWorkspaceHistoryPins(wl)
	if pinsReleased {
		defer a.pruneDetachedSessionHistory(detachedHistoryBudget)
	}
	desired := make(map[string]struct{})
	for _, blk := range wl.Blocks {
		if blk != nil && blk.SessionID != "" {
			if _, ok := a.AgentFindSession(blk.SessionID); ok {
				desired[blk.SessionID] = struct{}{}
			}
		}
	}
	desired = mergeDesiredSessionSets(desired, a.sessionOverviewDesired())
	desired = mergeDesiredSessionSets(desired, a.workPreviewDesired())
	pendingMetaDesired := a.collectPendingMetaDesired(desired)
	keepAttached := mergeDesiredSessionSets(desired, pendingMetaDesired)

	if a.gwMgr.IsInlineTestGateway() {
		if a.syncInlineTestAttachments(desired, pendingMetaDesired, keepAttached, pinsReleased) {
			defer a.pruneDetachedSessionHistory(detachedHistoryBudget)
		}
		return
	}

	if a.Host.RuntimeReady() {
		for _, sid := range a.selectHotSessionsToDetach(keepAttached) {
			sv := a.State.EnsureSessionView(sid)
			sv.StopDetachTimer()
			delete(a.State.Attached, sid)
			sv.Hydration.AttachSeq++
			a.agentDetachSession(sid)
		}
	} else {
		for sid := range a.State.Attached {
			if _, need := keepAttached[sid]; !need {
				sv := a.State.EnsureSessionView(sid)
				sv.StopDetachTimer()
				delete(a.State.Attached, sid)
				sv.Hydration.AttachSeq++
				a.agentDetachSession(sid)
			}
		}
	}

	now := time.Now()
	for sid := range desired {
		sv := a.State.EnsureSessionView(sid)
		sv.Hydration.LastViewedAt = now
		sv.StopDetachTimer()
		useAsyncCache := a.Host.RuntimeReady() && !a.gwMgr.IsInlineTestGateway() && !sv.Hydration.Hydrated && a.gwMgr.HasClientCacheStore()
		if !sv.Hydration.Hydrated && !useAsyncCache {
			a.gwMgr.HydrateSessionFromClientCache(sid)
		}
		if a.State.Attached[sid] {
			if !sv.needsHistoryHydrate() {
				if sv.Hydration.Hydrated && !sv.Hydration.Hydrating {
					a.agentScheduleAutoItemPulls(sid, sv)
				}
				continue
			}
			if sv.Hydration.AttachInFlight || sv.Hydration.Hydrating || sv.Hydration.AttachDebounceTimer != nil || sv.Hydration.HydrateError {
				continue
			}
			ownerSID, _ := kit.SplitServerEntityID(sid)
			if !a.gwMgr.HasControlBackendFor(ownerSID) {
				if a.Host.RuntimeReady() && ownerSID != gateway.LocalServerID {
					a.gwMgr.WakeIdleRemoteHostConnect(ownerSID)
				}
				continue
			}
			a.AgentAttachSession(sid, true)
			continue
		}
		ownerSID, _ := kit.SplitServerEntityID(sid)
		if !a.gwMgr.HasControlBackendFor(ownerSID) {
			if a.Host.RuntimeReady() && ownerSID != gateway.LocalServerID {
				a.gwMgr.WakeIdleRemoteHostConnect(ownerSID)
			}
			if useAsyncCache {
				if sv.Hydration.Hydrating {
					continue
				}
				// Loading, not empty, until the copy on disk is read. One
				// known to be missing is only looked for again quietly.
				sessionID := sid
				seq := sv.Hydration.AttachSeq
				sv.Hydration.Hydrating = !sv.Hydration.CacheMissed
				a.gwMgr.HydrateSessionFromClientCacheAsync(sessionID, func(hydrated bool) {
					view := a.State.EnsureSessionView(sessionID)
					if view.Hydration.AttachSeq != seq {
						return
					}
					view.Hydration.Hydrating = false
					view.Hydration.CacheMissed = !hydrated
					a.Host.InvalidateAllWindows()
				})
			}
			continue
		}
		a.State.Attached[sid] = true
		sv.Hydration.AttachSeq++
		if useAsyncCache {
			sessionID := sid
			seq := sv.Hydration.AttachSeq
			sv.Hydration.Hydrating = true
			a.Host.InvalidateAllWindows()
			a.gwMgr.HydrateSessionFromClientCacheAsync(sessionID, func(hydrated bool) {
				view := a.State.EnsureSessionView(sessionID)
				if !a.State.Attached[sessionID] || view.Hydration.AttachSeq != seq {
					return
				}
				view.Hydration.Hydrating = false
				if hydrated {
					a.Host.InvalidateAllWindows()
				}
				a.finishSessionAttachAfterCache(sessionID, ownerSID, view, seq)
			})
			continue
		}
		a.finishSessionAttachAfterCache(sid, ownerSID, sv, sv.Hydration.AttachSeq)
	}
	a.syncPendingMetaAttachments(pendingMetaDesired)
}

func (a *Controller) finishSessionAttachAfterCache(sid, ownerSID string, sv *SessionView, seq uint64) {
	hydrate := sv.needsHistoryHydrate()
	if a.Host.RuntimeReady() && ownerSID != gateway.LocalServerID && hydrate && a.hasInFlightRemoteAttachForServer(ownerSID, sid) {
		sessionID := sid
		gen := a.gwMgr.ServerGenFor(ownerSID)
		if !sv.Hydration.Hydrated {
			sv.Hydration.Hydrating = true
			sv.ContentSeq++
			a.Host.InvalidateAllWindows()
		}
		sv.Hydration.AttachDebounceTimer = time.AfterFunc(remoteAgentSwitchDebounce, func() {
			mygo.RunOnMain(func() {
				view := a.State.EnsureSessionView(sessionID)
				view.Hydration.AttachDebounceTimer = nil
				if a.gwMgr.ServerGenFor(ownerSID) != gen || !a.State.Attached[sessionID] || view.Hydration.AttachSeq != seq {
					return
				}
				a.AgentAttachSession(sessionID, view.needsHistoryHydrate())
			})
		})
		return
	}
	a.AgentAttachSession(sid, hydrate)
}

func (a *Controller) syncInlineTestAttachments(desired, pendingMetaDesired, keepAttached map[string]struct{}, pinsReleased bool) bool {
	detached := false
	for sid := range a.State.Attached {
		if _, need := keepAttached[sid]; !need {
			sv := a.State.EnsureSessionView(sid)
			sv.StopDetachTimer()
			delete(a.State.Attached, sid)
			sv.Hydration.AttachSeq++
			detached = true
		}
	}
	now := time.Now()
	for sid := range desired {
		sv := a.State.EnsureSessionView(sid)
		sv.Hydration.LastViewedAt = now
		sv.StopDetachTimer()
		ownerSID, _ := kit.SplitServerEntityID(sid)
		if !a.gwMgr.HasControlBackendFor(ownerSID) {
			continue
		}
		a.State.Attached[sid] = true
		if sv.needsHistoryHydrate() {
			if hyd, _, err := a.chatPort().AttachSession(context.Background(), ownerSID, agentchat.AttachRequest{
				SessionID: sid,
				Hydrate:   true,
			}); err == nil {
				a.ApplyAgentHydrateResult(hyd)
			} else {
				sv.Hydration.HydrateError = true
				sv.SetTurnError(err.Error(), "", "")
				sv.ContentSeq++
				a.Host.InvalidateAllWindows()
			}
		}
	}
	for sid := range pendingMetaDesired {
		sv := a.State.EnsureSessionView(sid)
		sv.StopDetachTimer()
		ownerSID, _ := kit.SplitServerEntityID(sid)
		if !a.gwMgr.HasControlBackendFor(ownerSID) {
			continue
		}
		a.State.Attached[sid] = true
		if len(sv.PendingRequests) == 0 {
			if hyd, _, err := a.chatPort().AttachSession(context.Background(), ownerSID, agentchat.AttachRequest{
				SessionID: sid,
				Hydrate:   false,
			}); err == nil {
				if a.ApplyAgentAttachResult(sid, hyd) {
					a.Host.InvalidateAllWindows()
				}
			}
		}
	}
	return detached && !pinsReleased
}

// handleAgentSessionSeqGap detects missing session events on an attached,
// hydrated live stream instead of silently advancing LastSeq across a gap.
// While an attach/refresh is already in flight, newer gapped events record
// DeferredLiveSeq so completion replays any tail emitted past the snapshot.
func (a *Controller) handleAgentSessionSeqGap(sv *SessionView, ev agentproto.SessionEvent) bool {
	if sv == nil || ev.Seq <= sv.LastSeq+1 {
		return false
	}
	if a.State.ReplayingEvents > 0 || sv.RewindInFlight > 0 {
		return false
	}
	if ev.Type == "thread_reverted" || ev.Type == "session_history_refreshed" {
		return false
	}
	if !sv.Hydration.Hydrated || !a.State.Attached[ev.SessionID] || a.gwMgr.IsInlineTestGateway() {
		return false
	}
	ownerSID, _ := kit.SplitServerEntityID(ev.SessionID)
	if !a.gwMgr.HasControlBackendFor(ownerSID) {
		return false
	}
	if sv.Hydration.AttachInFlight || sv.Hydration.Hydrating || sv.Hydration.ForceRefreshing || sv.historyRetention.pullsInFlight > 0 {
		if ev.Seq > sv.Hydration.DeferredLiveSeq {
			sv.Hydration.DeferredLiveSeq = ev.Seq
		}
		return true
	}
	a.Host.RecordDiag("session", "live_seq_gap_replay", map[string]any{
		"session_id": ev.SessionID,
		"view_seq":   sv.LastSeq,
		"event_seq":  ev.Seq,
		"event_type": ev.Type,
	})
	sv.Hydration.DeferredLiveSeq = ev.Seq
	a.AgentAttachSession(ev.SessionID, false)
	return true
}
