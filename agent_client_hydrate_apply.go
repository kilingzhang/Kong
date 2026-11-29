package main

import (
	"cmp"
	"kong/internal/agentproto"
	"reflect"
	"slices"
	"strings"
)

type agentHydrateMergeState struct {
	sv               *agentSessionView
	session          agentproto.Session
	prevItems        []*agentRenderItem
	prevUsed         []bool
	items            []*agentRenderItem
	byID             map[string]*agentRenderItem
	byTurnAndID      map[string]*agentRenderItem
	prevOldestTurnID string
	prevTruncated    bool
	force            bool
}

func (a *app) syncSessionMetaFromHydrate(sv *agentSessionView, res agentproto.HydrateResult, force, fromDiskCache, diskOverwrite bool, beforeItems int) bool {
	prevTruncated := sv.truncated
	prevOldestTurnID := sv.olderPull.oldestLoadedTurnID
	hasEarlier := agentHydrateHasEarlierTurns(res)
	incrementalNoChange := !force && res.IncrementalPrefixTurns > 0 && len(res.Turns) == 0 && len(sv.items) > 0
	supplemental := res.SupplementalItems != nil && len(res.Turns) == 0
	sv.hydration.hydrated = true
	sv.hydration.diskCacheOnly = fromDiskCache
	sv.sideChatCompletedTurnID = ""
	if res.Session.SideChat != nil {
		sv.sideChatCompletedTurnID = res.Session.SideChat.CompletedTurnID
	}
	sv.hydration.needsHydrate = false
	sv.hydration.hydrating = false
	sv.hydration.forceRefreshing = false
	sv.hydration.hydrateAttempt = 0
	sv.hydration.hydrateError = false
	sv.olderPull.olderBusy = false
	sv.olderPull.olderError = false
	sv.olderPull.olderDeferredActiveTurnID = ""
	if supplemental && !diskOverwrite && res.LastSeq < sv.lastSeq {
		// Stream events can arrive while a refresh is in flight. Apply any
		// missing durable items without rolling back the stream cursor or status.
		if sv.mergeSupplementalHistory(res.SupplementalItems) {
			sv.contentSeq++
		}
		a.recordAgentHydrateDiag(res, sv, beforeItems, true)
		return true
	}
	if incrementalNoChange || supplemental {
		sv.truncated = prevTruncated
		sv.olderPull.oldestLoadedTurnID = prevOldestTurnID
	} else if len(res.Turns) > 0 {
		sv.truncated = hasEarlier
		sv.olderPull.oldestLoadedTurnID = firstAgentTurnID(res.Turns)
	} else if hasEarlier {
		sv.truncated = true
	} else {
		sv.truncated = false
	}
	statusAuthoritative := force || fromDiskCache || diskOverwrite || res.LastSeq == 0 || sv.lastSeq <= res.LastSeq
	if force {
		sv.lastSeq = res.LastSeq
		replaceSession := func(sessions []agentproto.Session) {
			for i := range sessions {
				if sessions[i].ID == res.Session.ID {
					sessions[i] = res.Session
					break
				}
			}
		}
		replaceSession(a.agent.index.Sessions)
		ownerSID, _ := splitServerEntityID(res.Session.ID)
		a.gw.mu.Lock()
		if ownerSID == localServerID {
			replaceSession(a.gw.localAgentIndex.Sessions)
		} else if st := a.gw.nodes[ownerSID]; st != nil {
			replaceSession(st.agentIndex.Sessions)
		}
		a.gw.mu.Unlock()
	} else if diskOverwrite || res.LastSeq > sv.lastSeq {
		sv.lastSeq = res.LastSeq
	}
	if statusAuthoritative {
		// Hydration is authoritative: clear a stale active turn left over from a
		// turn that ended while the client was disconnected.
		sv.activeTurnID = res.ActiveTurnID
		if res.Session.Status != "" {
			sv.status = res.Session.Status
			if res.Session.Status != "running" {
				sv.compacting = false
				clearAgentSessionRetry(sv)
			}
		}
		sv.setTurnError(res.Session.LastError, "", res.Session.LastErrorActionURL)
		sv.interrupted = res.Session.Status == "interrupted"
	}
	sv.turnDiff = res.TurnDiff
	a.explorer().SyncTurnDiffPreviewPanes(res.Session.ID, res.TurnDiff)
	sv.goal = cloneThreadGoal(res.Goal)
	if sv.goal == nil && res.Session.Schedulers.Goal != nil {
		sv.goal = res.Session.Schedulers.Goal.Clone()
	}
	sv.orchestrator = res.Session.Schedulers.Orchestrator.Clone()
	if sv.orchestrator == nil || !sv.orchestrator.Enabled || !strings.EqualFold(sv.orchestrator.Phase, "execute") {
		sv.schedUI.orchestratorSoftGateNotice = ""
	}
	if force && res.Session.Schedulers.Swarm != nil && strings.TrimSpace(res.Session.Schedulers.Swarm.SwarmID) != "" {
		sv.schedUI.swarmBoard = nil
		sv.schedUI.swarmDeltaLastAfterSeq = 0
		sv.schedUI.swarmDeltaRequestedZero = false
	}
	if res.Session.Schedulers.Swarm != nil && strings.TrimSpace(res.Session.Schedulers.Swarm.SwarmID) != "" && sv.schedUI.swarmBoard == nil && a.hasAttachedServerForSession(res.Session.ID) {
		a.requestSwarmBoardDeltaOnce(res.Session.ID, res.Session.Schedulers.Swarm.SwarmID, 0)
	}
	if len(res.Warnings) > 0 {
		sv.warnings = append([]string(nil), res.Warnings...)
	} else {
		sv.warnings = nil
	}
	sv.modelReroute = res.ModelReroute
	if nTurns := len(res.Turns); nTurns > 0 && res.Turns[nTurns-1].TurnID != "" {
		sv.latestTurnID = res.Turns[nTurns-1].TurnID
	}
	attachChanged := a.applyAgentAttachResultWithOptions(res.Session.ID, res, fromDiskCache)

	if supplemental {
		attachChanged = sv.mergeSupplementalHistory(res.SupplementalItems) || attachChanged
	}
	if supplemental || (!force && len(res.Turns) == 0 && len(sv.items) > 0) {
		// Preserve locally streamed/optimistic items if backend hasn't flushed turn to disk yet,
		// or when server confirmed via IncrementalPrefixTurns that cached turns are already identical.
		if attachChanged {
			sv.contentSeq++
		}
		a.recordAgentHydrateDiag(res, sv, beforeItems, true)
		return true
	}

	return false
}

func (ms *agentHydrateMergeState) matchPrevItem(turnID string, it agentproto.TurnItem) *agentRenderItem {
	sv, prevItems, prevUsed := ms.sv, ms.prevItems, ms.prevUsed
	var res struct{ Session agentproto.Session }
	res.Session = ms.session
	if it.ID != "" {
		if p := sv.lookupRenderItem(turnID, it.ID); p != nil {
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
		itTrim := strings.TrimSpace(agentUserMessageText(it.Text, res.Session))
		for idx, cand := range prevItems {
			if prevUsed[idx] || cand == nil || !cand.optimistic || cand.Kind != "user" {
				continue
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
	force, prevItems, prevUsed := ms.force, ms.prevItems, ms.prevUsed
	prevOldestTurnID, prevTruncated := ms.prevOldestTurnID, ms.prevTruncated
	sv, items, byID, byTurnAndID := ms.sv, ms.items, ms.byID, ms.byTurnAndID
	preservedOlderTurns := make(map[string]bool)
	if !force && len(prevItems) > 0 && len(res.Turns) > 0 && (hasEarlier || res.IncrementalPrefixTurns > 0) {
		newTurnSet := make(map[string]bool, len(res.Turns))
		for _, t := range res.Turns {
			if t.TurnID != "" {
				newTurnSet[t.TurnID] = true
			}
		}
		firstNewTurnID := res.Turns[0].TurnID
		var olderPrefix []*agentRenderItem
		lastOlderTurnID := ""
		sawOverlap := false
		for idx, cand := range prevItems {
			if cand == nil || cand.optimistic {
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
				if cand == nil || cand.optimistic {
					continue
				}
				if cand.TurnID != "" && newTurnSet[cand.TurnID] {
					break
				}
				prevUsed[idx] = true
			}
			for _, cand := range olderPrefix {
				_ = agentItemKey(cand)
				items = append(items, cand)
				if cand.TurnID != "" {
					preservedOlderTurns[cand.TurnID] = true
				}
				if cand.ID != "" {
					byID[cand.ID] = cand
					if cand.TurnID != "" {
						byTurnAndID[agentTurnItemMapKey(cand.TurnID, cand.ID)] = cand
					}
					byTurnAndID[agentTurnItemMapKey("", cand.ID)] = cand
				}
			}
			if prevOldestTurnID != "" {
				sv.olderPull.oldestLoadedTurnID = prevOldestTurnID
			} else if olderPrefix[0].TurnID != "" {
				sv.olderPull.oldestLoadedTurnID = olderPrefix[0].TurnID
			}
			sv.truncated = prevTruncated
		}
	}
	if sv.olderPull.turnOmitted != nil {
		for tid := range sv.olderPull.turnOmitted {
			if !preservedOlderTurns[tid] {
				delete(sv.olderPull.turnOmitted, tid)
			}
		}
	}

	ms.items = items
}

func mergePrevIntoHydratedRenderItem(ri, prev *agentRenderItem, itemKind string) {
	it := struct{ Kind string }{Kind: itemKind}
	if prev.uiKey != "" {
		ri.uiKey = prev.uiKey
	}
	if prev.SentAtMs > 0 && ri.SentAtMs <= 0 && ri.Kind == "user" {
		ri.SentAtMs = prev.SentAtMs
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
	if ri.detailMeta.DetailTruncated && !prev.detailMeta.DetailTruncated {
		ri.Text = prev.Text
		ri.ThoughtSummary = prev.ThoughtSummary
		ri.ThoughtText = prev.ThoughtText
		ri.Output = prev.Output
		if len(prev.Changes) > 0 {
			ri.Changes = append([]agentproto.FileChangeMeta(nil), prev.Changes...)
		}
		ri.detailMeta.DetailTruncated = false
		ri.detailMeta.HasDetail = ri.detailMeta.HasDetail || prev.detailMeta.HasDetail
	} else {
		if ri.detailMeta.DetailTruncated && prev.detailMeta.DetailLoading {
			ri.detailMeta.DetailLoading = true
		}
		preferIncoming := agentShouldPreferIncomingText(prev.Text, ri.Text)
		if it.Kind == "user" {
			preferIncoming = agentPreferIncomingUserText(prev.Text, ri.Text)
		}
		if !preferIncoming {
			ri.Text = prev.Text
		}
		if !agentShouldPreferIncomingText(prev.ThoughtSummary, ri.ThoughtSummary) {
			ri.ThoughtSummary = prev.ThoughtSummary
		}
		if !agentShouldPreferIncomingText(prev.ThoughtText, ri.ThoughtText) {
			ri.ThoughtText = prev.ThoughtText
		}
		if prev.Output != "" && (ri.Output == "" || (strings.HasSuffix(ri.Output, "\n…") && len(prev.Output) > len(ri.Output))) {
			ri.Output = prev.Output
		}
	}
	if len(ri.Mentions) == 0 && len(prev.Mentions) > 0 {
		ri.Mentions = cloneAgentMentions(prev.Mentions)
	}
	if len(ri.Skills) == 0 && len(prev.Skills) > 0 {
		ri.Skills = cloneAgentSkills(prev.Skills)
	}
	if len(ri.Media) == 0 && len(prev.Media) > 0 {
		ri.Media = cloneAgentMedia(prev.Media)
	}
	if len(ri.Attachments) == 0 && len(prev.Attachments) > 0 {
		ri.Attachments = cloneAgentStrings(prev.Attachments)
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
			if ov != nil && !transientOverlayStatus(ov.Status) && ri.ExtensionOverlays[k] == nil {
				ri.ExtensionOverlays[k] = ov.Clone()
			}
		}
		if len(ri.ExtensionOverlays) == 0 {
			ri.ExtensionOverlays = nil
		}
	}
	if ri.Kind == agentproto.TurnItemKindNotification && len(ri.Subagents) == 0 && len(prev.Subagents) > 0 {
		ri.Subagents = cloneAgentSubagents(prev.Subagents)
	}
	if ri.AnsweredInput == nil && prev.AnsweredInput != nil {
		ri.AnsweredInput = cloneAgentAnsweredInputRecord(prev.AnsweredInput)
	}
	if ri.Kind == "compaction" {
		if ri.detailMeta.CompactedFromTokens <= 0 && prev.detailMeta.CompactedFromTokens > 0 {
			ri.detailMeta.CompactedFromTokens = prev.detailMeta.CompactedFromTokens
		}
		if ri.detailMeta.CompactedToTokens <= 0 && prev.detailMeta.CompactedToTokens > 0 {
			ri.detailMeta.CompactedToTokens = prev.detailMeta.CompactedToTokens
		}
		if ri.DurationMs <= 0 && prev.DurationMs > 0 {
			ri.DurationMs = prev.DurationMs
		}
	}
}

func (ms *agentHydrateMergeState) mergeHydratedTurns(res agentproto.HydrateResult) {
	sv, force, items, byID, byTurnAndID := ms.sv, ms.force, ms.items, ms.byID, ms.byTurnAndID
	for turnIdx, t := range res.Turns {
		sv.recordHydrateTurnMeta(t)
		var lastTurnAssistant *agentRenderItem
		for _, it := range t.Items {
			matchItem := it
			if it.Kind == "user" {
				matchItem.Text = agentUserMessageText(it.Text, res.Session)
			}
			var prev *agentRenderItem
			if !force {
				prev = ms.matchPrevItem(t.TurnID, matchItem)
			}
			ri := agentRenderItemFromHydrate(t, it, matchItem.Text)
			if prev != nil {
				mergePrevIntoHydratedRenderItem(ri, prev, it.Kind)
			}
			if ri.uiKey == "" && ri.ID != "" {
				if existing := byID[ri.ID]; existing != nil && existing != ri &&
					existing.TurnID != "" && ri.TurnID != "" && existing.TurnID != ri.TurnID {
					ri.uiKey = ri.TurnID + ":" + ri.ID
				} else {
					ri.uiKey = ri.ID
				}
			}
			_ = agentItemKey(ri)
			if ri.Kind == "compaction" && len(items) > 0 {
				last := items[len(items)-1]
				if last != nil && last.Kind == "compaction" && (last.TurnID == ri.TurnID || last.TurnID == "" || ri.TurnID == "") {
					if last.detailMeta.CompactedFromTokens <= 0 && ri.detailMeta.CompactedFromTokens > 0 {
						last.detailMeta.CompactedFromTokens = ri.detailMeta.CompactedFromTokens
					}
					if last.detailMeta.CompactedToTokens <= 0 && ri.detailMeta.CompactedToTokens > 0 {
						last.detailMeta.CompactedToTokens = ri.detailMeta.CompactedToTokens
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
			applyPendingItemApproval(sv, ri)
			if ri.Kind == "assistant" && ri.Phase != "commentary" {
				lastTurnAssistant = ri
			}
			items = append(items, ri)
			if ri.ID != "" {
				byID[ri.ID] = ri
				if ri.TurnID != "" {
					byTurnAndID[agentTurnItemMapKey(ri.TurnID, ri.ID)] = ri
				}
				byTurnAndID[agentTurnItemMapKey("", ri.ID)] = ri
			}
		}
		if t.Status == "interrupted" {
			if lastTurnAssistant != nil {
				lastTurnAssistant.Status = "interrupted"
				lastTurnAssistant.Completed = true
			}
			if turnIdx == len(res.Turns)-1 && res.ActiveTurnID == "" && sv.status != "running" {
				sv.interrupted = true
				sv.promptSuggestion = nil
			}
		} else if turnIdx == len(res.Turns)-1 && t.Status != "" && res.Session.Status != "interrupted" {
			sv.interrupted = false
		}
		if turnIdx == len(res.Turns)-1 && res.ActiveTurnID == "" && sv.status != "running" {
			if t.ErrorMessage != "" {
				actionURL := ""
				if t.ErrorMessage == res.Session.LastError {
					actionURL = res.Session.LastErrorActionURL
				}
				sv.setTurnError(t.ErrorMessage, sv.turnErrorResetAt, actionURL)
			} else if t.Status == "completed" && res.Session.LastError == "" {
				sv.clearTurnError()
			}
		}
	}
	ms.items = items
}

func (ms *agentHydrateMergeState) appendUnmatchedOptimisticUsers(activeTurnID string) {
	sv, prevItems, prevUsed, items, byID, byTurnAndID := ms.sv, ms.prevItems, ms.prevUsed, ms.items, ms.byID, ms.byTurnAndID
	res := struct{ ActiveTurnID string }{ActiveTurnID: activeTurnID}
	if sv.status == "running" || res.ActiveTurnID != "" {
		for idx, prev := range prevItems {
			if prevUsed[idx] || prev == nil || !prev.optimistic || prev.Kind != "user" {
				continue
			}
			if prev.TurnID != "" && res.ActiveTurnID != "" && prev.TurnID != res.ActiveTurnID {
				continue
			}
			_ = agentItemKey(prev)
			items = append(items, prev)
			if prev.ID != "" {
				byID[prev.ID] = prev
				if prev.TurnID != "" {
					byTurnAndID[agentTurnItemMapKey(prev.TurnID, prev.ID)] = prev
				}
				byTurnAndID[agentTurnItemMapKey("", prev.ID)] = prev
			}
		}
	}
	ms.items = items
}

func (a *app) applyAgentHydrateResultWithOptions(res agentproto.HydrateResult, force, fromDiskCache bool) {
	if res.Session.ID == "" {
		return
	}
	sv := a.agent.ensureSessionView(res.Session.ID)
	beforeItems := len(sv.items)
	wasHydrated := sv.hydration.hydrated
	prevLastSeq := sv.lastSeq
	diskOverwrite := !fromDiskCache && sv.hydration.diskCacheOnly
	staleSnapshot := !force && !fromDiskCache && !diskOverwrite && res.LastSeq > 0 && res.LastSeq < prevLastSeq
	if staleSnapshot && wasHydrated {
		// Live stream events already advanced sv past this hydrate snapshot;
		// keep the newer live view instead of rolling status or items backward.
		sv.hydration.needsHydrate = false
		sv.hydration.hydrating = false
		sv.hydration.forceRefreshing = false
		sv.hydration.hydrateAttempt = 0
		sv.hydration.hydrateError = false
		if len(res.SupplementalItems) > 0 && sv.mergeSupplementalHistory(res.SupplementalItems) {
			sv.contentSeq++
		}
		a.recordAgentHydrateDiag(res, sv, beforeItems, true)
		return
	}
	prevItems := sv.items
	prevTruncated := sv.truncated
	prevOldestTurnID := sv.olderPull.oldestLoadedTurnID
	hasEarlier := agentHydrateHasEarlierTurns(res)
	if a.syncSessionMetaFromHydrate(sv, res, force, fromDiskCache, diskOverwrite, beforeItems) {
		return
	}

	ms := &agentHydrateMergeState{
		sv:               sv,
		session:          res.Session,
		prevItems:        prevItems,
		prevUsed:         make([]bool, len(prevItems)),
		byID:             make(map[string]*agentRenderItem),
		byTurnAndID:      make(map[string]*agentRenderItem),
		prevOldestTurnID: prevOldestTurnID,
		prevTruncated:    prevTruncated,
		force:            force,
	}
	ms.preserveOlderTurnsPrefix(res, hasEarlier)
	ms.mergeHydratedTurns(res)
	ms.appendUnmatchedOptimisticUsers(res.ActiveTurnID)
	if !fromDiskCache && len(sv.hydration.repairTurns) > 0 {
		for i := range res.Turns {
			delete(sv.hydration.repairTurns, res.Turns[i].TurnID)
		}
		if len(sv.hydration.repairTurns) == 0 {
			sv.hydration.repairTurns = nil
		}
	}

	sv.items = ms.items
	sv.itemByID = ms.byID
	sv.itemByTurnAndID = ms.byTurnAndID
	var hydratedSchedEvents []agentproto.SchedulerEventMeta
	for _, ri := range ms.items {
		if ri != nil && ri.Kind == "scheduler_event" && ri.SchedulerEvent != nil {
			hydratedSchedEvents = append(hydratedSchedEvents, *ri.SchedulerEvent)
		}
	}
	if len(hydratedSchedEvents) > 0 || force {
		sv.schedUI.schedulerEvents = hydratedSchedEvents
	}
	sv.pendingItemApprovals = nil
	recomputeAgentBackgroundRunningTools(sv)
	finalizeAgentStaleTurnItemsForSession(sv, res.Session)
	if force {
		sv.resetRenderCaches()
		a.resetSessionPaneRenderCaches(res.Session.ID)
	}
	sv.contentSeq++
	if !fromDiskCache {
		if staleSnapshot {
			// Cold view received live events (res.LastSeq, prevLastSeq] while its
			// initial hydrate snapshot was in flight. Anchor sv.lastSeq to what
			// res.Turns actually contains and immediately replay the missing tail.
			sv.lastSeq = res.LastSeq
			if a.agent.attached[res.Session.ID] && !a.isInlineTestGateway() && !sv.hydration.attachInFlight {
				a.agentAttachSession(res.Session.ID, false)
			}
		}
		if a.agentSessionVisible(res.Session.ID) {
			a.agentScheduleAutoItemPulls(res.Session.ID, sv)
		}
		a.scheduleClientCacheSaveSession(res.Session.ID)
	}
	a.recordAgentHydrateDiag(res, sv, beforeItems, false)
}

// codexRenderItemFromHydrate maps one hydrated turn item into the render
// model shared by full hydration and on-demand older-history paging. text is
// the display text after session-specific restoration.
func agentRenderItemFromHydrate(t agentproto.HydrateTurn, it agentproto.TurnItem, text string) *agentRenderItem {
	var exitCode *int32
	if it.ExitCode != nil {
		v := *it.ExitCode
		exitCode = &v
	}
	status := it.Status
	completed := status != "running"
	if it.Kind == agentproto.TurnItemKindNotification {
		if status == "" || status == "running" || status == "inProgress" {
			status = agentproto.SubagentStatusCompleted
		}
		completed = true
	} else if t.Status == "interrupted" && (status == "" || status == "running" || status == "inProgress") {
		status = "interrupted"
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
	return &agentRenderItem{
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
		Query:              it.Query,
		Status:             status,
		StartedAtMs:        it.StartedAtMs,
		CompletedAtMs:      it.CompletedAtMs,
		DurationMs:         it.DurationMs,
		SentAtMs:           sentAt,
		Completed:          completed,
		Attachments:        cloneAgentStrings(it.Attachments),
		Media:              cloneAgentMedia(it.Media),
		Skills:             cloneAgentSkills(it.Skills),
		Mentions:           cloneAgentMentions(it.Mentions),
		Citations:          cloneAgentCitations(it.Citations),
		Subagents:          cloneAgentSubagents(it.Subagents),
		ApprovalOutcome:    it.ApprovalOutcome,
		HandlerAttribution: it.HandlerAttribution,
		SchedulerEvent:     cloneSchedulerEventMeta(it.SchedulerEvent),
		ArtifactCard:       it.ArtifactCard.Clone(),
		ExtensionEvent:     it.ExtensionEvent.Clone(),
		AnsweredInput:      cloneAgentAnsweredInputRecord(it.AnsweredInput),
		ExtensionOverlays:  agentproto.CloneOverlayMap(it.ExtensionOverlays),
		detailMeta: agentRenderDetailMeta{
			CompactedFromTokens: it.CompactedFromTokens,
			CompactedToTokens:   it.CompactedToTokens,
			ScheduledTaskID:     it.ScheduledTaskID,
			ScheduledTaskTitle:  it.ScheduledTaskTitle,
			FreshContext:        it.FreshContext,
			DetailTruncated:     it.DetailTruncated,
			HasDetail:           it.HasDetail,
		},
	}
}

// Merge by durable item ID. Existing provider rows keep their order and their
// local streaming state, even when a manual refresh has no provider history.
func (sv *agentSessionView) mergeSupplementalHistory(entries []agentproto.SupplementalHistoryItem) bool {
	if len(entries) == 0 {
		return false
	}
	changed := false
	var added []*agentRenderItem
	for _, entry := range entries {
		it := entry.Item
		if it.ID == "" || (it.ArtifactCard == nil && it.ExtensionEvent == nil) {
			continue
		}
		if existing := sv.lookupRenderItem("", it.ID); existing != nil {
			if existing.Kind != it.Kind || (existing.ArtifactCard != nil && it.ArtifactCard != nil &&
				existing.ArtifactCard.UpdatedAtMs > it.ArtifactCard.UpdatedAtMs) {
				continue
			}
			if existing.Text == it.Text && existing.Status == it.Status &&
				reflect.DeepEqual(existing.ArtifactCard, it.ArtifactCard) && reflect.DeepEqual(existing.ExtensionEvent, it.ExtensionEvent) {
				continue
			}
			existing.Text, existing.Status = it.Text, it.Status
			existing.ArtifactCard, existing.ExtensionEvent = it.ArtifactCard.Clone(), it.ExtensionEvent.Clone()
			changed = true
			continue
		}
		row := agentRenderItemFromHydrate(agentproto.HydrateTurn{TurnID: entry.TurnID}, it, it.Text)
		sv.indexRenderItem(row)
		added = append(added, row)
	}
	if len(added) == 0 {
		return changed
	}

	// Bound each insertion to its original turn when that turn is loaded.
	// Items delivered between turns are placed by their creation timestamp.
	type span struct{ start, end int }
	spans := make(map[string]*span)
	for i, row := range sv.items {
		if row == nil || row.TurnID == "" {
			continue
		}
		r := spans[row.TurnID]
		if r == nil {
			r = &span{start: i}
			spans[row.TurnID] = r
		}
		r.end = i + 1
	}
	at := func(row *agentRenderItem) int64 {
		return max(row.SentAtMs, row.StartedAtMs, row.CompletedAtMs)
	}
	slices.SortStableFunc(added, func(a, b *agentRenderItem) int { return cmp.Compare(at(a), at(b)) })
	before := make(map[int][]*agentRenderItem)
	outside := &span{end: len(sv.items)}
	for _, row := range added {
		r, knownTurn := spans[row.TurnID]
		if !knownTurn {
			r = outside
		}
		pos := r.end
		if timestamp := at(row); timestamp > 0 {
			for i := r.start; i < r.end; i++ {
				other := sv.items[i]
				if other != nil && (!knownTurn || other.Kind != "user" || other.Phase == "steer") && at(other) > timestamp {
					pos = i
					break
				}
			}
			r.start = pos
		}
		before[pos] = append(before[pos], row)
	}
	merged := make([]*agentRenderItem, 0, len(sv.items)+len(added))
	for i, row := range sv.items {
		merged = append(merged, before[i]...)
		merged = append(merged, row)
	}
	sv.items = append(merged, before[len(sv.items)]...)
	return true
}

func cloneSchedulerEventMeta(ev *agentproto.SchedulerEventMeta) *agentproto.SchedulerEventMeta {
	if ev == nil {
		return nil
	}
	cp := *ev
	return &cp
}

func cloneAgentAnsweredInputRecord(rec *agentproto.AnsweredInputRecord) *agentproto.AnsweredInputRecord {
	if rec == nil {
		return nil
	}
	cp := *rec
	if len(rec.Questions) > 0 {
		cp.Questions = make([]agentproto.PendingQuestion, len(rec.Questions))
		for i, q := range rec.Questions {
			qc := q
			if len(q.Options) > 0 {
				qc.Options = slices.Clone(q.Options)
			}
			cp.Questions[i] = qc
		}
	}
	if len(rec.Answers) > 0 {
		cp.Answers = make(map[string][]string, len(rec.Answers))
		for k, vals := range rec.Answers {
			cp.Answers[k] = slices.Clone(vals)
		}
	}
	return &cp
}

func firstAgentTurnID(turns []agentproto.HydrateTurn) string {
	for _, t := range turns {
		if t.TurnID != "" {
			return t.TurnID
		}
	}
	return ""
}

func (sv *agentSessionView) rebuildItemIndexes() {
	sv.itemByID = make(map[string]*agentRenderItem, len(sv.items))
	sv.itemByTurnAndID = make(map[string]*agentRenderItem, len(sv.items))
	for _, ri := range sv.items {
		sv.indexRenderItem(ri)
	}
}

func applyPendingItemApproval(sv *agentSessionView, ri *agentRenderItem) {
	if sv == nil || ri == nil || ri.ID == "" || len(sv.pendingItemApprovals) == 0 {
		return
	}
	pend, ok := sv.pendingItemApprovals[ri.ID]
	if !ok {
		return
	}
	if ri.ApprovalOutcome == "" && pend.outcome != "" {
		ri.ApprovalOutcome = pend.outcome
	}
	if ri.HandlerAttribution == "" && pend.attribution != "" {
		ri.HandlerAttribution = pend.attribution
	}
	delete(sv.pendingItemApprovals, ri.ID)
}
