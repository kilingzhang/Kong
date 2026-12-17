package chat

import (
	"cmp"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"reflect"
	"slices"
	"strings"
)

type agentHydrateMergeState struct {
	Sv               *SessionView
	Session          agentproto.Session
	prevItems        []*AgentRenderItem
	prevUsed         []bool
	items            []*AgentRenderItem
	byID             map[string]*AgentRenderItem
	byTurnAndID      map[string]*AgentRenderItem
	prevOldestTurnID string
	prevTruncated    bool
	Force            bool
}

func (a *Controller) syncSessionMetaFromHydrate(sv *SessionView, res agentproto.HydrateResult, force, fromDiskCache, diskOverwrite bool, beforeItems int) bool {
	prevTruncated := sv.Truncated
	prevOldestTurnID := sv.OlderPull.OldestLoadedTurnID
	hasEarlier := agentHydrateHasEarlierTurns(res)
	incrementalNoChange := !force && res.IncrementalPrefixTurns > 0 && len(res.Turns) == 0 && len(sv.Items) > 0
	supplemental := res.SupplementalItems != nil && len(res.Turns) == 0
	sv.Hydration.Hydrated = true
	sv.Hydration.DiskCacheOnly = fromDiskCache
	sv.SideChatCompletedTurnID = ""
	if res.Session.SideChat != nil {
		sv.SideChatCompletedTurnID = res.Session.SideChat.CompletedTurnID
	}
	sv.Hydration.NeedsHydrate = false
	sv.Hydration.Hydrating = false
	sv.Hydration.ForceRefreshing = false
	sv.Hydration.HydrateError = false
	if force {
		sv.OlderPull.OlderPullSeq++
		sv.OlderPull.OlderBusy = false
		sv.OlderPull.OlderError = false
		sv.OlderPull.OlderDeferredActiveTurnID = ""
		sv.OlderPull.PendingOlder = nil
	}
	if !force && supplemental && !diskOverwrite && res.LastSeq < sv.LastSeq {
		// Stream events can arrive while a refresh is in flight. Apply any
		// missing durable items without rolling back the stream cursor or status.
		if sv.mergeSupplementalHistory(res.SupplementalItems) {
			sv.ContentSeq++
		}
		a.recordAgentHydrateDiag(res, sv, beforeItems, true)
		return true
	}
	if incrementalNoChange || supplemental {
		sv.Truncated = prevTruncated
		sv.OlderPull.OldestLoadedTurnID = prevOldestTurnID
	} else if len(res.Turns) > 0 {
		sv.Truncated = hasEarlier
		sv.OlderPull.OldestLoadedTurnID = firstAgentTurnID(res.Turns)
	} else if hasEarlier {
		sv.Truncated = true
	} else {
		sv.Truncated = false
		sv.OlderPull.OldestLoadedTurnID = ""
	}
	statusAuthoritative := force || fromDiskCache || diskOverwrite || res.LastSeq == 0 || sv.LastSeq <= res.LastSeq
	if force {
		sv.LastSeq = res.LastSeq
		replaceSession := func(sessions []agentproto.Session) {
			for i := range sessions {
				if sessions[i].ID == res.Session.ID {
					sessions[i] = res.Session
					break
				}
			}
		}
		replaceSession(a.State.Index.Sessions)
		ownerSID, _ := kit.SplitServerEntityID(res.Session.ID)
		a.gw.Mu.Lock()
		if ownerSID == gateway.LocalServerID {
			replaceSession(a.gw.LocalAgentIndex.Sessions)
		} else if st := a.gw.Nodes[ownerSID]; st != nil {
			replaceSession(st.AgentIndex.Sessions)
		}
		a.gw.Mu.Unlock()
	} else if diskOverwrite || res.LastSeq > sv.LastSeq {
		sv.LastSeq = res.LastSeq
	}
	if statusAuthoritative {
		// Hydration is authoritative: clear a stale active turn left over from a
		// turn that ended while the client was disconnected.
		sv.ActiveTurnID = res.ActiveTurnID
		if res.Session.Status != "" {
			sv.Status = res.Session.Status
			if res.Session.Status != "running" {
				sv.Compacting = false
				agentchat.ClearSessionRetry(sv.core())
			}
		}
		if isStaleSettledReconnectError(res.Session.Status, res.Session.LastError) {
			sv.ClearTurnError()
		} else {
			sv.SetTurnError(res.Session.LastError, hydrateErrorResetAt(res), res.Session.LastErrorActionURL)
		}
		sv.Interrupted = res.Session.Status == "interrupted"
	}
	sv.TurnDiff = res.TurnDiff
	a.Host.SyncTurnDiffPreviewPanes(res.Session.ID, res.TurnDiff)
	sv.Goal = agentchat.CloneThreadGoal(res.Goal)
	if sv.Goal == nil && res.Session.Schedulers.Goal != nil {
		sv.Goal = res.Session.Schedulers.Goal.Clone()
	}
	sv.Orchestrator = res.Session.Schedulers.Orchestrator.Clone()
	if sv.Orchestrator == nil || !sv.Orchestrator.Enabled || !strings.EqualFold(sv.Orchestrator.Phase, "execute") {
		sv.Sched.OrchestratorSoftGateNotice = ""
	}
	if force && res.Session.Schedulers.Swarm != nil && strings.TrimSpace(res.Session.Schedulers.Swarm.SwarmID) != "" {
		sv.SwarmBoard = nil
		sv.Sched.SwarmDeltaLastAfterSeq = 0
		sv.Sched.SwarmDeltaRequestedZero = false
	}
	if res.Session.Schedulers.Swarm != nil && strings.TrimSpace(res.Session.Schedulers.Swarm.SwarmID) != "" && sv.SwarmBoard == nil && a.HasAttachedServerForSession(res.Session.ID) {
		a.RequestSwarmBoardDeltaOnce(res.Session.ID, res.Session.Schedulers.Swarm.SwarmID, 0)
	}
	if len(res.Warnings) > 0 {
		sv.Warnings = append([]string(nil), res.Warnings...)
	} else {
		sv.Warnings = nil
	}
	sv.ModelReroute = res.ModelReroute
	if nTurns := len(res.Turns); nTurns > 0 && res.Turns[nTurns-1].TurnID != "" {
		sv.LatestTurnID = res.Turns[nTurns-1].TurnID
	}
	attachChanged := a.applyAgentAttachResultWithOptions(res.Session.ID, res, fromDiskCache)

	if supplemental {
		attachChanged = sv.mergeSupplementalHistory(res.SupplementalItems) || attachChanged
	}
	if supplemental || (!force && len(res.Turns) == 0 && len(sv.Items) > 0) {
		// Preserve locally streamed/optimistic items if backend hasn't flushed turn to disk yet,
		// or when server confirmed via IncrementalPrefixTurns that cached turns are already identical.
		if !fromDiskCache && incrementalNoChange && sv.historyRetention.source == sessionHistoryDiskOnly {
			sv.historyRetention.source = sessionHistoryLive
		}
		if attachChanged {
			sv.ContentSeq++
		}
		a.recordAgentHydrateDiag(res, sv, beforeItems, true)
		return true
	}

	return false
}

func (ms *agentHydrateMergeState) matchPrevItem(turnID string, it agentproto.TurnItem) *AgentRenderItem {
	sv, prevItems, prevUsed := ms.Sv, ms.prevItems, ms.prevUsed
	var res struct{ Session agentproto.Session }
	res.Session = ms.Session
	if it.ID != "" {
		if p := sv.LookupRenderItem(turnID, it.ID); p != nil {
			for idx, cand := range prevItems {
				if cand == p {
					prevUsed[idx] = true
					break
				}
			}
			return p
		}
	}
	if it.Kind == "user" {
		itTrim := strings.TrimSpace(AgentUserMessageText(it.Text, res.Session))
		for idx, cand := range prevItems {
			if prevUsed[idx] || cand == nil || !cand.Optimistic || cand.Kind != "user" {
				continue
			}
			if agentchat.DifferentClientMessages(cand.ClientMessageID, it.ClientMessageID) {
				continue
			}
			if agentchat.SameClientMessage(cand.ClientMessageID, it.ClientMessageID) {
				prevUsed[idx] = true
				return cand
			}
			if cand.TurnID != "" && turnID != "" && cand.TurnID != turnID {
				continue
			}
			if (cand.Phase == "steer") != (it.Phase == "steer") {
				continue
			}
			sameTurnRootUser := cand.Phase != "steer" && it.Phase != "steer" && turnID != "" && cand.TurnID == turnID
			if itTrim != "" && strings.TrimSpace(cand.Text) != "" && !sameTurnRootUser && !agentUserItemMatchesOptimisticText(cand.Text, itTrim, it.ExtensionOverlays, res.Session) {
				continue
			}
			prevUsed[idx] = true
			return cand
		}
	}
	return nil
}

func (ms *agentHydrateMergeState) preserveOlderTurnsPrefix(res agentproto.HydrateResult, hasEarlier bool) {
	force, prevItems, prevUsed := ms.Force, ms.prevItems, ms.prevUsed
	prevOldestTurnID, prevTruncated := ms.prevOldestTurnID, ms.prevTruncated
	sv, items, byID, byTurnAndID := ms.Sv, ms.items, ms.byID, ms.byTurnAndID
	preservedOlderTurns := make(map[string]bool)
	if !force && len(prevItems) > 0 && len(res.Turns) > 0 && (hasEarlier || res.IncrementalPrefixTurns > 0) {
		newTurnSet := make(map[string]bool, len(res.Turns))
		for _, t := range res.Turns {
			if t.TurnID != "" {
				newTurnSet[t.TurnID] = true
			}
		}
		firstNewTurnID := res.Turns[0].TurnID
		var olderPrefix []*AgentRenderItem
		lastOlderTurnID := ""
		sawOverlap := false
		for idx, cand := range prevItems {
			if cand == nil || cand.Optimistic {
				continue
			}
			if cand.TurnID != "" && newTurnSet[cand.TurnID] {
				if cand.TurnID == firstNewTurnID {
					sawOverlap = true
				}
				break
			}
			if cand.TurnID == "" {
				olderPrefix = nil
				break
			}
			olderPrefix = append(olderPrefix, cand)
			lastOlderTurnID = cand.TurnID
			_ = idx
		}
		if len(olderPrefix) > 0 && (sawOverlap || (res.PreviousTurnID != "" && lastOlderTurnID == res.PreviousTurnID)) {
			for idx, cand := range prevItems {
				if cand == nil || cand.Optimistic {
					continue
				}
				if cand.TurnID != "" && newTurnSet[cand.TurnID] {
					break
				}
				prevUsed[idx] = true
			}
			for _, cand := range olderPrefix {
				_ = agentchat.ItemKey(cand)
				items = append(items, cand)
				if cand.TurnID != "" {
					preservedOlderTurns[cand.TurnID] = true
				}
				if cand.ID != "" {
					byID[cand.ID] = cand
					if cand.TurnID != "" {
						byTurnAndID[agentchat.TurnItemMapKey(cand.TurnID, cand.ID)] = cand
					}
					byTurnAndID[agentchat.TurnItemMapKey("", cand.ID)] = cand
				}
			}
			if prevOldestTurnID != "" {
				sv.OlderPull.OldestLoadedTurnID = prevOldestTurnID
			} else if olderPrefix[0].TurnID != "" {
				sv.OlderPull.OldestLoadedTurnID = olderPrefix[0].TurnID
			}
			sv.Truncated = prevTruncated
		}
	}
	ms.items = items
}

func mergePrevIntoHydratedRenderItem(ri, prev *AgentRenderItem, itemKind string) {
	it := struct{ Kind string }{Kind: itemKind}
	if prev.UIKey != "" {
		ri.UIKey = prev.UIKey
	}
	if prev.SentAtMs > 0 && ri.SentAtMs <= 0 && ri.Kind == "user" {
		ri.SentAtMs = prev.SentAtMs
	}
	if ri.ClientMessageID == "" && ri.Kind == "user" {
		ri.ClientMessageID = prev.ClientMessageID
	}
	if prev.StartedAtMs > 0 && ri.StartedAtMs <= 0 {
		ri.StartedAtMs = prev.StartedAtMs
	}
	if prev.CompletedAtMs > 0 && ri.CompletedAtMs <= 0 {
		ri.CompletedAtMs = prev.CompletedAtMs
	}
	if prev.DurationMs > 0 && ri.DurationMs <= 0 {
		ri.DurationMs = prev.DurationMs
	}
	// A restricted answer never inherits the text an earlier view streamed.
	if agentproto.IsRestrictedAnswer(agentproto.TurnItem{Kind: itemKind, Source: ri.Source}) {
		agentchat.RestrictAnswerItem(ri, agentproto.TurnItem{
			Kind:          itemKind,
			Source:        ri.Source,
			StartedAtMs:   ri.StartedAtMs,
			CompletedAtMs: ri.CompletedAtMs,
			DurationMs:    ri.DurationMs,
		})
		return
	}
	if ri.DetailMeta.DetailTruncated && !prev.DetailMeta.DetailTruncated {
		ri.Text = prev.Text
		ri.ThoughtSummary = prev.ThoughtSummary
		ri.ThoughtText = prev.ThoughtText
		ri.Output = prev.Output
		if len(prev.Changes) > 0 {
			ri.Changes = append([]agentproto.FileChangeMeta(nil), prev.Changes...)
		}
		ri.DetailMeta.DetailTruncated = false
		ri.DetailMeta.HasDetail = ri.DetailMeta.HasDetail || prev.DetailMeta.HasDetail
	} else {
		if ri.DetailMeta.DetailTruncated && prev.DetailMeta.DetailLoading {
			ri.DetailMeta.DetailLoading = true
		}
		preferIncoming := agentchat.ShouldPreferIncomingText(prev.Text, ri.Text)
		if it.Kind == "user" {
			preferIncoming = agentchat.PreferIncomingUserText(prev.Text, ri.Text)
		}
		if !preferIncoming {
			ri.Text = prev.Text
		}
		if !agentchat.ShouldPreferIncomingText(prev.ThoughtSummary, ri.ThoughtSummary) {
			ri.ThoughtSummary = prev.ThoughtSummary
		}
		if !agentchat.ShouldPreferIncomingText(prev.ThoughtText, ri.ThoughtText) {
			ri.ThoughtText = prev.ThoughtText
		}
		if prev.Output != "" && (ri.Output == "" || (strings.HasSuffix(ri.Output, "\n…") && len(prev.Output) > len(ri.Output))) {
			ri.Output = prev.Output
		}
	}
	if len(ri.Mentions) == 0 && len(prev.Mentions) > 0 {
		ri.Mentions = agentchat.CloneMentions(prev.Mentions)
	}
	if len(ri.Skills) == 0 && len(prev.Skills) > 0 {
		ri.Skills = agentchat.CloneSkills(prev.Skills)
	}
	if len(ri.Media) == 0 && len(prev.Media) > 0 {
		ri.Media = agentchat.CloneMedia(prev.Media)
	}
	if len(ri.Attachments) == 0 && len(prev.Attachments) > 0 {
		ri.Attachments = agentchat.CloneStrings(prev.Attachments)
	}
	if ri.ApprovalOutcome == "" && prev.ApprovalOutcome != "" {
		ri.ApprovalOutcome = prev.ApprovalOutcome
	}
	if ri.HandlerAttribution == "" && prev.HandlerAttribution != "" {
		ri.HandlerAttribution = prev.HandlerAttribution
	}
	if len(prev.ExtensionOverlays) > 0 {
		if ri.ExtensionOverlays == nil {
			ri.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, len(prev.ExtensionOverlays))
		}
		for k, ov := range prev.ExtensionOverlays {
			// Transient progress markers (an in-flight translation) are
			// never authoritative: when the server re-sends the item
			// without one, drop the stale marker instead of preserving it.
			if ov != nil && !gateway.TransientOverlayStatus(ov.Status) && ri.ExtensionOverlays[k] == nil {
				ri.ExtensionOverlays[k] = ov.Clone()
			}
		}
		if len(ri.ExtensionOverlays) == 0 {
			ri.ExtensionOverlays = nil
		}
	}
	if ri.Kind == agentproto.TurnItemKindNotification && len(ri.Subagents) == 0 && len(prev.Subagents) > 0 {
		ri.Subagents = agentchat.CloneSubagents(prev.Subagents)
	}
	if ri.Kind == agentproto.TurnItemKindNotification && len(ri.SystemEvents) == 0 && len(prev.SystemEvents) > 0 {
		ri.SystemEvents = agentproto.ClonePendingSystemEventSlice(prev.SystemEvents)
	}
	if ri.AnsweredInput == nil && prev.AnsweredInput != nil {
		ri.AnsweredInput = agentchat.CloneAnsweredInputRecord(prev.AnsweredInput)
	} else if ri.AnsweredInput != nil && prev.AnsweredInput != nil && len(prev.AnsweredInput.ExtensionOverlays) > 0 {
		if ri.AnsweredInput.ExtensionOverlays == nil {
			ri.AnsweredInput.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, len(prev.AnsweredInput.ExtensionOverlays))
		}
		for k, ov := range prev.AnsweredInput.ExtensionOverlays {
			if ov != nil && !gateway.TransientOverlayStatus(ov.Status) && ri.AnsweredInput.ExtensionOverlays[k] == nil {
				ri.AnsweredInput.ExtensionOverlays[k] = ov.Clone()
			}
		}
	}
	if ri.Kind == "compaction" {
		if ri.DetailMeta.CompactedFromTokens <= 0 && prev.DetailMeta.CompactedFromTokens > 0 {
			ri.DetailMeta.CompactedFromTokens = prev.DetailMeta.CompactedFromTokens
		}
		if ri.DetailMeta.CompactedToTokens <= 0 && prev.DetailMeta.CompactedToTokens > 0 {
			ri.DetailMeta.CompactedToTokens = prev.DetailMeta.CompactedToTokens
		}
		if ri.DurationMs <= 0 && prev.DurationMs > 0 {
			ri.DurationMs = prev.DurationMs
		}
	}
}

func (ms *agentHydrateMergeState) mergeHydratedTurns(res agentproto.HydrateResult) {
	sv, force, items, byID, byTurnAndID := ms.Sv, ms.Force, ms.items, ms.byID, ms.byTurnAndID
	for turnIdx, t := range res.Turns {
		sv.recordHydrateTurnMetaWithForce(t, force)
		var lastTurnAssistant *AgentRenderItem
		for _, it := range t.Items {
			if agentproto.IsProviderRetryNotice(it) {
				continue
			}
			if t.PromptDropped && it.Kind == "user" && it.Phase != "steer" {
				continue
			}
			matchItem := it
			if it.Kind == "user" {
				matchItem.Text = AgentUserMessageText(it.Text, res.Session)
			}
			var prev *AgentRenderItem
			if !force {
				prev = ms.matchPrevItem(t.TurnID, matchItem)
			}
			ri := AgentRenderItemFromHydrate(t, it, matchItem.Text)
			if prev != nil {
				mergePrevIntoHydratedRenderItem(ri, prev, it.Kind)
			}
			if ri.UIKey == "" && ri.ID != "" {
				if existing := byID[ri.ID]; existing != nil && existing != ri &&
					existing.TurnID != "" && ri.TurnID != "" && existing.TurnID != ri.TurnID {
					ri.UIKey = ri.TurnID + ":" + ri.ID
				} else {
					ri.UIKey = ri.ID
				}
			}
			_ = agentchat.ItemKey(ri)
			if ri.Kind == "compaction" && len(items) > 0 {
				last := items[len(items)-1]
				if last != nil && last.Kind == "compaction" && (last.TurnID == ri.TurnID || last.TurnID == "" || ri.TurnID == "") {
					if last.DetailMeta.CompactedFromTokens <= 0 && ri.DetailMeta.CompactedFromTokens > 0 {
						last.DetailMeta.CompactedFromTokens = ri.DetailMeta.CompactedFromTokens
					}
					if last.DetailMeta.CompactedToTokens <= 0 && ri.DetailMeta.CompactedToTokens > 0 {
						last.DetailMeta.CompactedToTokens = ri.DetailMeta.CompactedToTokens
					}
					if last.DurationMs <= 0 && ri.DurationMs > 0 {
						last.DurationMs = ri.DurationMs
					}
					if ri.Completed {
						last.Completed = true
						last.Status = "completed"
					}
					continue
				}
			}
			agentchat.ApplyPendingItemApproval(sv.core(), ri)
			if ri.Kind == "assistant" && ri.Phase != "commentary" {
				lastTurnAssistant = ri
			}
			items = append(items, ri)
			if ri.ID != "" {
				byID[ri.ID] = ri
				if ri.TurnID != "" {
					byTurnAndID[agentchat.TurnItemMapKey(ri.TurnID, ri.ID)] = ri
				}
				byTurnAndID[agentchat.TurnItemMapKey("", ri.ID)] = ri
			}
		}
		if t.Status == "interrupted" {
			if lastTurnAssistant != nil {
				lastTurnAssistant.Status = "interrupted"
				lastTurnAssistant.Completed = true
			}
			if turnIdx == len(res.Turns)-1 && res.ActiveTurnID == "" && sv.Status != "running" {
				sv.Interrupted = true
				sv.PromptSuggestion = nil
			}
		} else if turnIdx == len(res.Turns)-1 && t.Status != "" && res.Session.Status != "interrupted" {
			sv.Interrupted = false
		}
		if turnIdx == len(res.Turns)-1 && res.ActiveTurnID == "" && sv.Status != "running" {
			if t.ErrorMessage != "" && !isStaleSettledReconnectError(t.Status, t.ErrorMessage) {
				actionURL := ""
				if t.ErrorMessage == res.Session.LastError {
					actionURL = res.Session.LastErrorActionURL
				}
				sv.SetTurnError(
					t.ErrorMessage,
					kit.FirstNonEmptyString(strings.TrimSpace(t.ErrorResetAt), strings.TrimSpace(res.Session.LastErrorResetAt), sv.TurnErrorResetAt),
					actionURL,
				)
			} else if t.Status == "completed" && (res.Session.LastError == "" || isStaleSettledReconnectError(res.Session.Status, res.Session.LastError)) {
				sv.ClearTurnError()
			}
		}
	}
	ms.items = items
}

func (ms *agentHydrateMergeState) appendUnmatchedOptimisticUsers(activeTurnID string) {
	sv, prevItems, prevUsed, items, byID, byTurnAndID := ms.Sv, ms.prevItems, ms.prevUsed, ms.items, ms.byID, ms.byTurnAndID
	res := struct{ ActiveTurnID string }{ActiveTurnID: activeTurnID}
	if sv.Status == "running" || res.ActiveTurnID != "" {
		delivered := make(map[string]bool)
		for _, it := range items {
			if it != nil && it.Kind == "user" && !it.Optimistic && it.ClientMessageID != "" {
				delivered[it.ClientMessageID] = true
			}
		}
		for idx, prev := range prevItems {
			if prevUsed[idx] || prev == nil || !prev.Optimistic || prev.Kind != "user" {
				continue
			}
			// The server's copy of this message is already in the timeline.
			if prev.ClientMessageID != "" && delivered[prev.ClientMessageID] {
				continue
			}
			if prev.TurnID != "" && res.ActiveTurnID != "" && prev.TurnID != res.ActiveTurnID {
				continue
			}
			_ = agentchat.ItemKey(prev)
			items = append(items, prev)
			if prev.ID != "" {
				byID[prev.ID] = prev
				if prev.TurnID != "" {
					byTurnAndID[agentchat.TurnItemMapKey(prev.TurnID, prev.ID)] = prev
				}
				byTurnAndID[agentchat.TurnItemMapKey("", prev.ID)] = prev
			}
		}
	}
	ms.items = items
}

func (a *Controller) ApplyAgentHydrateResultWithOptions(res agentproto.HydrateResult, force, fromDiskCache bool) {
	if res.Session.ID == "" {
		return
	}
	sv := a.State.EnsureSessionView(res.Session.ID)
	if fromDiskCache {
		if sv.historyRetention.source != sessionHistoryEvicted {
			sv.historyRetention.source = sessionHistoryDiskOnly
		}
	} else {
		defer a.pruneHistoryAfterSessionWork(res.Session.ID)
	}
	beforeItems := len(sv.Items)
	wasHydrated := sv.Hydration.Hydrated && sv.historyRetention.source != sessionHistoryEvicted
	prevLastSeq := sv.LastSeq
	diskOverwrite := !fromDiskCache && sv.Hydration.DiskCacheOnly
	behindLiveSeq := !fromDiskCache && !diskOverwrite && res.LastSeq > 0 && res.LastSeq < prevLastSeq
	staleSnapshot := !force && behindLiveSeq
	if staleSnapshot && wasHydrated {
		// Live stream events already advanced sv past this hydrate snapshot;
		// keep the newer live view instead of rolling status or items backward.
		sv.Hydration.NeedsHydrate = false
		sv.Hydration.Hydrating = false
		sv.Hydration.ForceRefreshing = false
		sv.Hydration.HydrateError = false
		if len(res.SupplementalItems) > 0 && sv.mergeSupplementalHistory(res.SupplementalItems) {
			sv.ContentSeq++
		}
		a.recordAgentHydrateDiag(res, sv, beforeItems, true)
		return
	}
	prevItems := sv.Items
	prevTruncated := sv.Truncated
	prevOldestTurnID := sv.OlderPull.OldestLoadedTurnID
	hasEarlier := agentHydrateHasEarlierTurns(res)
	if a.syncSessionMetaFromHydrate(sv, res, force, fromDiskCache, diskOverwrite, beforeItems) {
		return
	}

	ms := &agentHydrateMergeState{
		Sv:               sv,
		Session:          res.Session,
		prevItems:        prevItems,
		prevUsed:         make([]bool, len(prevItems)),
		byID:             make(map[string]*AgentRenderItem),
		byTurnAndID:      make(map[string]*AgentRenderItem),
		prevOldestTurnID: prevOldestTurnID,
		prevTruncated:    prevTruncated,
		Force:            force,
	}
	ms.preserveOlderTurnsPrefix(res, hasEarlier)
	if !force && prevOldestTurnID != "" && sv.OlderPull.OldestLoadedTurnID != prevOldestTurnID {
		sv.OlderPull.OlderPullSeq++
		sv.OlderPull.OlderBusy = false
		sv.OlderPull.OlderError = false
		sv.OlderPull.OlderDeferredActiveTurnID = ""
		sv.OlderPull.PendingOlder = nil
	}
	ms.mergeHydratedTurns(res)
	ms.appendUnmatchedOptimisticUsers(res.ActiveTurnID)
	if !fromDiskCache && len(sv.Hydration.RepairTurns) > 0 {
		for i := range res.Turns {
			delete(sv.Hydration.RepairTurns, res.Turns[i].TurnID)
		}
		if len(sv.Hydration.RepairTurns) == 0 {
			sv.Hydration.RepairTurns = nil
		}
	}

	sv.streamedReply.release()
	sv.Items = ms.items
	sv.ItemByID = ms.byID
	sv.ItemByTurnAndID = ms.byTurnAndID
	var hydratedSchedEvents []agentproto.SchedulerEventMeta
	for _, ri := range ms.items {
		if ri != nil && ri.Kind == "scheduler_event" && ri.SchedulerEvent != nil {
			hydratedSchedEvents = append(hydratedSchedEvents, *ri.SchedulerEvent)
		}
	}
	if len(hydratedSchedEvents) > 0 || force {
		sv.Sched.SchedulerEvents = hydratedSchedEvents
	}
	sv.PendingItemApprovals = nil
	if agentchat.SessionUsesModelStepBackgroundPromotion(res.Session) {
		agentchat.RecomputeBackgroundRunningTools(sv.core())
	} else {
		agentchat.SyncExplicitBackgroundCommands(sv.core(), res.Session.BackgroundTaskItemIDs)
	}
	agentchat.FinalizeStaleTurnItemsForSession(sv.core(), res.Session)
	if force {
		sv.historyRetention.paged = false
		sv.resetRenderCaches()
		a.resetSessionPaneRenderCaches(res.Session.ID)
	}
	sv.ContentSeq++
	if !wasHydrated || fromDiskCache || diskOverwrite {
		sv.Hydration.LoadedContentSeq = sv.ContentSeq
	}
	if !fromDiskCache {
		sv.historyRetention.source = sessionHistoryLive
		if behindLiveSeq {
			// View received live events (res.LastSeq, prevLastSeq] while this
			// hydrate snapshot was in flight (or before an authoritative rewind/refresh).
			// Anchor sv.LastSeq to what res.Turns actually contains and immediately replay the missing tail.
			sv.LastSeq = res.LastSeq
			if a.State.Attached[res.Session.ID] && !a.gwMgr.IsInlineTestGateway() && !sv.Hydration.AttachInFlight {
				a.AgentAttachSession(res.Session.ID, false)
			}
		}
		if a.agentSessionVisible(res.Session.ID) {
			a.agentScheduleAutoItemPulls(res.Session.ID, sv)
		}
		a.gwMgr.ScheduleClientCacheSaveSession(res.Session.ID)
	}
	a.recordAgentHydrateDiag(res, sv, beforeItems, false)
}

// codexRenderItemFromHydrate maps one hydrated turn item into the render
// model shared by full hydration and on-demand older-history paging. text is
// the display text after session-specific restoration.
func AgentRenderItemFromHydrate(t agentproto.HydrateTurn, it agentproto.TurnItem, text string) *AgentRenderItem {
	var exitCode *int32
	if it.ExitCode != nil {
		v := *it.ExitCode
		exitCode = &v
	}
	status := it.Status
	completed := status != "running"
	turnStatus := strings.ToLower(strings.TrimSpace(t.Status))
	if it.Kind == agentproto.TurnItemKindNotification {
		if status == "" || status == "running" || status == "inProgress" {
			status = agentproto.SubagentStatusCompleted
		}
		completed = true
	} else if turnStatus == "interrupted" && (status == "" || status == "running" || status == "inProgress") {
		status = "interrupted"
		completed = true
	} else if (turnStatus == "failed" || turnStatus == "error") && it.Kind != "subagent" && (status == "" || status == "running" || status == "inProgress") {
		if it.Kind == "compaction" {
			status = "failed"
		} else {
			status = "completed"
		}
		completed = true
	}
	acts := append([]agentproto.CommandActionMeta(nil), it.Actions...)
	for i := range acts {
		if acts[i].Command != "" {
			acts[i].Command = agentproto.UnwrapShellCommand(acts[i].Command)
		}
	}
	var sentAt int64
	if it.Kind == "user" {
		sentAt = it.StartedAtMs
		if sentAt <= 0 {
			sentAt = t.StartedAtMs
		}
	}
	ri := &AgentRenderItem{
		ID:                 it.ID,
		TurnID:             t.TurnID,
		Kind:               it.Kind,
		Phase:              it.Phase,
		Source:             it.Source,
		ProcessID:          it.ProcessID,
		Text:               text,
		ThoughtSummary:     it.ThoughtSummary,
		ThoughtText:        it.ThoughtText,
		Command:            agentproto.UnwrapShellCommand(it.Command),
		Cwd:                it.Cwd,
		Output:             it.Output,
		ExitCode:           exitCode,
		Actions:            acts,
		Changes:            append([]agentproto.FileChangeMeta(nil), it.Changes...),
		ToolServer:         it.ToolServer,
		ToolName:           it.ToolName,
		McpApp:             it.McpApp.Clone(),
		Query:              it.Query,
		Status:             status,
		StartedAtMs:        it.StartedAtMs,
		CompletedAtMs:      it.CompletedAtMs,
		DurationMs:         it.DurationMs,
		SentAtMs:           sentAt,
		Completed:          completed,
		Attachments:        agentchat.CloneStrings(it.Attachments),
		Media:              agentchat.CloneMedia(it.Media),
		Skills:             agentchat.CloneSkills(it.Skills),
		Mentions:           agentchat.CloneMentions(it.Mentions),
		Citations:          agentchat.CloneCitations(it.Citations),
		Subagents:          agentchat.CloneSubagents(it.Subagents),
		SystemEvents:       agentproto.ClonePendingSystemEventSlice(it.SystemEvents),
		ApprovalOutcome:    it.ApprovalOutcome,
		HandlerAttribution: it.HandlerAttribution,
		SchedulerEvent:     agentchat.CloneSchedulerEventMeta(it.SchedulerEvent),
		SessionProposal:    it.SessionProposal.Clone(),
		AnsweredInput:      agentchat.CloneAnsweredInputRecord(it.AnsweredInput),
		ExtensionOverlays:  agentproto.CloneOverlayMap(it.ExtensionOverlays),
		ClientMessageID:    it.ClientMessageID,
		DetailMeta: AgentRenderDetailMeta{
			CompactedFromTokens: it.CompactedFromTokens,
			CompactedToTokens:   it.CompactedToTokens,
			ScheduledTaskID:     it.ScheduledTaskID,
			ScheduledTaskTitle:  it.ScheduledTaskTitle,
			FreshContext:        it.FreshContext,
			DetailTruncated:     it.DetailTruncated,
			HasDetail:           it.HasDetail,
		},
	}
	if agentproto.IsRestrictedAnswer(it) {
		agentchat.RestrictAnswerItem(ri, it)
	}
	return ri
}

// Merge by durable item ID. Existing provider rows keep their order and their
// local streaming state, even when a manual refresh has no provider history.
func (sv *SessionView) mergeSupplementalHistory(entries []agentproto.SupplementalHistoryItem) bool {
	if len(entries) == 0 {
		return false
	}
	changed := false
	var added []*AgentRenderItem
	for _, entry := range entries {
		it := entry.Item
		if it.ID == "" || it.SessionProposal == nil {
			continue
		}
		if existing := sv.LookupRenderItem("", it.ID); existing != nil {
			if existing.Kind != it.Kind {
				continue
			}
			if existing.Text == it.Text && existing.Status == it.Status &&
				reflect.DeepEqual(existing.SessionProposal, it.SessionProposal) {
				continue
			}
			existing.Text, existing.Status = it.Text, it.Status
			existing.SessionProposal = it.SessionProposal.Clone()
			sv.UpdatePendingBackgroundCommand(existing)
			changed = true
			continue
		}
		row := AgentRenderItemFromHydrate(agentproto.HydrateTurn{TurnID: entry.TurnID}, it, it.Text)
		sv.IndexRenderItem(row)
		added = append(added, row)
	}
	if len(added) == 0 {
		return changed
	}

	// Bound each insertion to its original turn when that turn is loaded.
	// Items delivered between turns are placed by their creation timestamp.
	type span struct{ Start, End int }
	spans := make(map[string]*span)
	for i, row := range sv.Items {
		if row == nil || row.TurnID == "" {
			continue
		}
		r := spans[row.TurnID]
		if r == nil {
			r = &span{Start: i}
			spans[row.TurnID] = r
		}
		r.End = i + 1
	}
	at := func(row *AgentRenderItem) int64 {
		return max(row.SentAtMs, row.StartedAtMs, row.CompletedAtMs)
	}
	slices.SortStableFunc(added, func(a, b *AgentRenderItem) int { return cmp.Compare(at(a), at(b)) })
	before := make(map[int][]*AgentRenderItem)
	outside := &span{End: len(sv.Items)}
	for _, row := range added {
		r, knownTurn := spans[row.TurnID]
		if !knownTurn {
			r = outside
		}
		pos := r.End
		if timestamp := at(row); timestamp > 0 {
			for i := r.Start; i < r.End; i++ {
				other := sv.Items[i]
				if other != nil && (!knownTurn || other.Kind != "user" || other.Phase == "steer") && at(other) > timestamp {
					pos = i
					break
				}
			}
			r.Start = pos
		}
		before[pos] = append(before[pos], row)
	}
	merged := make([]*AgentRenderItem, 0, len(sv.Items)+len(added))
	for i, row := range sv.Items {
		merged = append(merged, before[i]...)
		merged = append(merged, row)
	}
	sv.Items = append(merged, before[len(sv.Items)]...)
	return true
}

func firstAgentTurnID(turns []agentproto.HydrateTurn) string {
	for _, t := range turns {
		if t.TurnID != "" {
			return t.TurnID
		}
	}
	return ""
}

func hydrateErrorResetAt(res agentproto.HydrateResult) string {
	if raw := strings.TrimSpace(res.Session.LastErrorResetAt); raw != "" {
		return raw
	}
	for i := len(res.Turns) - 1; i >= 0; i-- {
		if strings.TrimSpace(res.Turns[i].ErrorMessage) != "" {
			if raw := strings.TrimSpace(res.Turns[i].ErrorResetAt); raw != "" {
				return raw
			}
			break
		}
	}
	return ""
}
