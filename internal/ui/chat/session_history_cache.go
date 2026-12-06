package chat

import (
	"cmp"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// This budget applies to disposable detached history across all servers, not
// the active workspace or the on-disk offline cache.
const detachedHistoryBudget = 32 << 20

type sessionHistorySource uint8

const (
	sessionHistoryLive sessionHistorySource = iota
	sessionHistoryDiskOnly
	sessionHistoryEvicted
)

type sessionHistoryRetention struct {
	source            sessionHistorySource
	paged             bool
	pullsInFlight     int
	unconfirmedDetach uint64 // Server generation + 1, or zero after a successful detach.
	weighedAt         time.Time
	weighedSeq        uint64
	weighedBytes      int64
}

func (sv *SessionView) needsHistoryHydrate() bool {
	return !sv.Hydration.Hydrated || sv.Hydration.NeedsHydrate || sv.historyRetention.source == sessionHistoryEvicted
}

// NeedsFullHydrateOnSameEpochReconnect reports whether a hydrated SessionView
// must re-fetch full turns instead of replaying from LastSeq when reconnecting
// to the same server epoch.
func (sv *SessionView) NeedsFullHydrateOnSameEpochReconnect() bool {
	if sv == nil {
		return false
	}
	return len(sv.Hydration.RepairTurns) > 0 ||
		sv.historyRetention.source == sessionHistoryEvicted ||
		(sv.Hydration.DiskCacheOnly && (sv.Hydration.NeedsHydrate || sv.LastSeq == 0))
}

// workspaceHistoryPins includes companion tabs and a session selected through
// a related workspace pane, even when neither is in the attach set.
func (a *Controller) workspaceHistoryPins(wl *kit.WorkspaceLayout) map[string]struct{} {
	pins := make(map[string]struct{})
	if wl != nil {
		for _, b := range wl.Blocks {
			if b == nil {
				continue
			}
			for _, id := range []string{b.SessionID, b.AgentSessionID, b.TurnDiffSessionID} {
				if id != "" {
					pins[id] = struct{}{}
				}
			}
			for _, id := range b.SideChatTabs {
				pins[id] = struct{}{}
			}
		}
	}
	return pins
}

func (a *Controller) syncWorkspaceHistoryPins(wl *kit.WorkspaceLayout) bool {
	pins := a.workspaceHistoryPins(wl)
	prev := a.historyPins
	a.historyPins = pins
	for id := range prev {
		if _, stillPinned := pins[id]; !stillPinned {
			return true
		}
	}
	return false
}

func (a *Controller) pruneHistoryAfterSessionWork(sessionID string) {
	if !a.State.Attached[sessionID] && a.State.ReplayingEvents == 0 && a.State.Sessions[sessionID].canEvictDetachedHistory() {
		a.pruneDetachedSessionHistory(detachedHistoryBudget)
	}
}

func (sv *SessionView) canEvictDetachedHistory() bool {
	if sv == nil || !sv.Hydration.Hydrated || len(sv.Items) == 0 || sv.historyRetention.source != sessionHistoryLive ||
		sv.Hydration.DiskCacheOnly || sv.Hydration.Hydrating || sv.Hydration.AttachInFlight ||
		sv.Hydration.ForceRefreshing || sv.Hydration.AttachDebounceTimer != nil || sv.Hydration.DetachTimer != nil ||
		sv.historyRetention.pullsInFlight > 0 || sv.OlderPull.OlderBusy || sv.OlderPull.PendingOlder != nil || sv.OlderPull.ActiveItemPulls > 0 || sv.RewindInFlight > 0 ||
		sv.ActiveTurnID != "" || sv.Status == "running" || sv.Compacting || sv.Sched.SwarmDeltaInFlight ||
		len(sv.PendingRequests) > 0 || len(sv.PendingItemApprovals) > 0 || len(sv.Sched.QueuedTurns) > 0 || len(sv.Sched.PendingSystemEvents) > 0 || len(sv.Sched.QueueOpInFlight) > 0 {
		return false
	}
	// Scroll restoration uses absolute pixels; a recent-window hydrate cannot
	// reconstruct an older page or promise the same off-bottom anchor.
	return !sv.historyRetention.paged && (!sv.SavedPane.HasSavedPaneState || sv.SavedPane.SavedPinnedBottom)
}

func (sv *SessionView) detachedHistoryWeight() int64 {
	r := &sv.historyRetention
	if r.weighedBytes > 0 && r.weighedSeq == sv.ContentSeq && r.weighedAt.Equal(sv.Hydration.LastViewedAt) {
		return r.weighedBytes
	}
	r.weighedBytes = sv.EstimateDetachedHistoryBytes()
	r.weighedSeq = sv.ContentSeq
	r.weighedAt = sv.Hydration.LastViewedAt
	return r.weighedBytes
}

// pruneDetachedSessionHistory runs at lifecycle checkpoints, not on streamed
// deltas. Weigh newly detached/changed views once and discard the least recently
// viewed eligible histories only when their combined size is over budget.
func (a *Controller) pruneDetachedSessionHistory(budget int64) {
	pins := a.workspaceHistoryPins(a.Host.WorkspaceLayout())
	for _, pv := range a.State.Panes {
		if pv != nil && (pv.MdLayout.HasChatSelection || pv.ScrollAnchor.prependAnchor || pv.ScrollAnchor.HoldScrollFrames > 0) {
			pins[pv.ScrollAnchor.LastSessionID] = struct{}{}
		}
	}
	type candidate struct {
		id    string
		view  *SessionView
		bytes int64
	}
	var candidates []candidate
	var total int64
	for id, sv := range a.State.Sessions {
		if _, pinned := pins[id]; pinned || a.State.Attached[id] || !sv.canEvictDetachedHistory() {
			continue
		}
		owner, _ := kit.SplitServerEntityID(id)
		if !a.gwMgr.HasControlBackendFor(owner) || sv.historyRetention.unconfirmedDetach == a.gwMgr.ServerGenFor(owner)+1 {
			// An unavailable owner or unconfirmed detach isn't a safe recovery source.
			continue
		}
		sess, found := a.AgentFindSession(id)
		if !found || sess.Status == "" || sess.HasActiveWork() || sess.AwaitingInput || sess.PendingCount > 0 || sess.PendingApprovalCount > 0 {
			continue
		}
		if size := sv.detachedHistoryWeight(); size > 0 {
			total += size
			candidates = append(candidates, candidate{id: id, view: sv, bytes: size})
		}
	}
	if total <= budget {
		return
	}
	slices.SortFunc(candidates, func(x, y candidate) int {
		if order := x.view.Hydration.LastViewedAt.Compare(y.view.Hydration.LastViewedAt); order != 0 {
			return order
		}
		return cmp.Compare(x.id, y.id)
	})
	for _, c := range candidates {
		// If an offline snapshot was scheduled, capture it before dropping the
		// rows the debounced writer would read. Reopening can always hydrate
		// from the connected owner and never relies on the async write finishing.
		a.gwMgr.FlushClientCacheSaveSessionOnMain(c.id)
		c.view.evictDetachedHistory()
		total -= c.bytes
		if total <= budget {
			return
		}
	}
}

func (sv *SessionView) evictDetachedHistory() {
	sv.streamedReply.release()
	sv.ResetTimelineItems()
	sv.ArtideckReviewItems, sv.LatestArtideckReview = nil, nil
	sv.TurnCache = agentchat.SessionTurnCache{}
	sv.TurnServerItemCount, sv.TurnStatus = nil, nil
	sv.TurnDiff = ""
	sv.Truncated = false
	sv.OlderPull.OldestLoadedTurnID = ""
	sv.OlderPull.OlderDeferredActiveTurnID = ""
	sv.OlderPull.TurnOmitted = nil
	sv.Disclosures.TurnStartedAtMs = nil
	sv.Disclosures.TurnDurationMs = nil
	sv.Disclosures.TurnCompletedAtMs = nil
	sv.Disclosures.TraceCompletedAt = nil
	sv.Disclosures.UserMsgOverflow, sv.Disclosures.UserMsgMeasured = nil, nil
	sv.Disclosures.ToolCompactHeights, sv.Disclosures.ToolSectionOffsets = nil, nil
	sv.Diag.TraceSig, sv.Diag.StaleTools = nil, nil
	sv.retainTimelineDisclosure()
	sv.LastSeq = 0
	sv.CacheDirty = false
	sv.Hydration.Hydrated = false
	sv.Hydration.NeedsHydrate = true
	sv.historyRetention = sessionHistoryRetention{source: sessionHistoryEvicted}
	sv.ContentSeq++
	sv.RenderEpoch++
}

func (sv *SessionView) retainTimelineDisclosure() {
	var groups map[string]*AgentTimelineGroupState
	for key, state := range sv.TimelineGroups {
		if state != nil && (state.Override != 0 || (state.Scroll != nil && state.Scroll.Y != 0)) {
			if groups == nil {
				groups = make(map[string]*AgentTimelineGroupState)
			}
			groups[key] = state
		}
	}
	sv.TimelineGroups = groups
	var scrolls map[string]*ui.ScrollState
	for key, state := range sv.ToolScrolls {
		if state != nil && state.Y != 0 {
			if scrolls == nil {
				scrolls = make(map[string]*ui.ScrollState)
			}
			scrolls[key] = state
		}
	}
	sv.ToolScrolls = scrolls
}
