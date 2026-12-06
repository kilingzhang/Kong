package chat

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"strings"
	"time"
	"unicode/utf8"
)

// codexLoadOlderSession fetches one page of turns older than the oldest turn
// currently rendered. The initial hydrate is capped by a transport budget, so
// long sessions page the rest of their persisted history on demand.
func (a *Controller) agentLoadOlderSession(sessionID string) {
	a.agentLoadOlderSessionWithMode(sessionID, false)
}

func (a *Controller) agentLoadOlderSessionWithMode(sessionID string, prefetched bool) {
	if sessionID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.OlderPull.OlderBusy || sv.OlderPull.PendingOlder != nil || !sv.Truncated || a.AgentOlderUnsupported(sessionID, sv) {
		return
	}
	before := sv.OlderPull.OldestLoadedTurnID
	if before == "" {
		return
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if !a.gwMgr.HasControlBackendFor(ownerSID) {
		return
	}
	sv.OlderPull.OlderPullSeq++
	pullSeq := sv.OlderPull.OlderPullSeq
	sv.OlderPull.OlderBusy = true
	sv.OlderPull.OlderError = false
	sv.ContentSeq++
	a.Host.InvalidateAllWindows()
	gen := a.gwMgr.ServerGenFor(ownerSID)
	started := time.Now()
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var res agentproto.OlderTurnsResult
		_, err := a.gwMgr.CallAgentRPC(ctx, ownerSID, "agent.session.older_turns", map[string]any{
			"session_id":     sessionID,
			"before_turn_id": before,
		}, &res)
		finish := func() {
			view := a.State.EnsureSessionView(sessionID)
			defer a.pruneHistoryAfterSessionWork(sessionID)
			if a.gwMgr.ServerGenFor(ownerSID) != gen || view.OlderPull.OlderPullSeq != pullSeq {
				if view.OlderPull.OlderPullSeq == pullSeq {
					view.OlderPull.OlderBusy = false
				}
				a.Host.InvalidateAllWindows()
				return
			}
			view.OlderPull.OlderBusy = false
			a.recordAgentOlderTurnsDiag(sessionID, before, time.Since(started), res, prefetched, err)
			if err != nil {
				if AgentErrIsMethodNotFound(err) {
					// The app updated before its server did: older-turn paging
					// starts working once the server restarts on the new build.
					// Recording the server generation lets the control recover
					// by itself after that restart, without a stale error state.
					view.OlderPull.OlderUnsupportedGen = a.gwMgr.ServerGenFor(ownerSID)
					view.ContentSeq++
					a.Host.InvalidateAllWindows()
					a.Host.QueueToast("info", a.Host.Msg().AgentHistoryNeedsServerUpdate(), "")
					return
				}
				view.OlderPull.OlderError = true
				view.ContentSeq++
				a.Host.InvalidateAllWindows()
				a.Host.QueueErrorToast(err)
				return
			}
			if a.hasActiveScrollPaneForSession(sessionID) {
				resCopy := res
				view.OlderPull.PendingOlder = &resCopy
				a.Host.InvalidateAllWindows()
				return
			}
			a.ApplyAgentOlderTurns(sessionID, res)
		}
		a.Host.PostHubUIUpdate(finish)
	}
	if a.Host.RuntimeReady() {
		go run()
	} else {
		run()
	}
}

func (a *Controller) hasActiveScrollPaneForSession(sessionID string) bool {
	for _, pv := range a.State.Panes {
		if pv != nil && pv.ScrollAnchor.LastSessionID == sessionID && pv.Scroll.Active() {
			return true
		}
	}
	return false
}

// applyCodexOlderTurns prepends a fetched page to the rendered timeline and
// keeps the visible scroll position anchored on the previously visible turns.
func (a *Controller) ApplyAgentOlderTurns(sessionID string, res agentproto.OlderTurnsResult) {
	sv := a.State.EnsureSessionView(sessionID)
	sv.OlderPull.OlderBusy = false
	sv.OlderPull.OlderError = false
	sv.OlderPull.OlderDeferredActiveTurnID = ""
	sv.OlderPull.PendingOlder = nil
	sess, sessFound := a.AgentFindSession(sessionID)
	seen := make(map[string]bool, len(sv.Items))
	for _, existing := range sv.Items {
		if existing != nil && existing.ID != "" {
			seen[existing.ID] = true
		}
	}
	added := make([]*AgentRenderItem, 0, len(res.Turns)*2)
	for _, t := range res.Turns {
		sv.recordHydrateTurnMeta(t)
		for _, it := range t.Items {
			if it.ID != "" && seen[it.ID] {
				continue
			}
			text := it.Text
			if it.Kind == "user" {
				text = AgentUserMessageText(text, sess)
			}
			ri := AgentRenderItemFromHydrate(t, it, text)
			if ri.UIKey == "" && ri.ID != "" {
				ri.UIKey = ri.ID
			}
			_ = agentchat.ItemKey(ri)
			agentchat.ApplyPendingItemApproval(sv.core(), ri)
			added = append(added, ri)
			if it.ID != "" {
				seen[it.ID] = true
			}
		}
	}
	if oldest := firstAgentTurnID(res.Turns); oldest != "" {
		sv.OlderPull.OldestLoadedTurnID = oldest
	}
	if len(added) == 0 {
		if !res.HasMore && sv.ActiveTurnID != "" && sv.OlderPull.OldestLoadedTurnID == sv.ActiveTurnID {
			sv.OlderPull.OlderDeferredActiveTurnID = sv.ActiveTurnID
		} else {
			sv.Truncated = res.HasMore
			sv.OlderPull.OlderDeferredActiveTurnID = ""
		}
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
		return
	}
	sv.Truncated = res.HasMore
	sv.OlderPull.OlderDeferredActiveTurnID = ""
	sv.historyRetention.paged = true
	sv.Items = append(added, sv.Items...)
	sv.RebuildItemIndexes()
	if !sessFound || agentchat.SessionUsesModelStepBackgroundPromotion(sess) {
		agentchat.RecomputeBackgroundRunningTools(sv.core())
	} else {
		agentchat.SyncExplicitBackgroundCommands(sv.core(), sess.BackgroundTaskItemIDs)
	}
	if sessFound {
		agentchat.FinalizeStaleTurnItemsForSession(sv.core(), sess)
	}
	sv.ContentSeq++
	a.agentScheduleAutoItemPulls(sessionID, sv)
	a.markAgentPanesPrependAnchor(sessionID)
	a.Host.InvalidateAllWindows()
}

func (sv *SessionView) OlderAutoDeferred() bool {
	return sv != nil && sv.OlderPull.OlderDeferredActiveTurnID != "" && sv.ActiveTurnID != "" && sv.OlderPull.OlderDeferredActiveTurnID == sv.ActiveTurnID
}

func (sv *SessionView) setTurnOmittedFromHydrateTurn(t agentproto.HydrateTurn, preserveBusy bool) {
	if sv == nil || t.TurnID == "" {
		return
	}
	if t.ItemsTruncated && t.OmittedItems > 0 {
		if sv.OlderPull.TurnOmitted == nil {
			sv.OlderPull.TurnOmitted = make(map[string]*AgentTurnOmittedState)
		}
		existing := sv.OlderPull.TurnOmitted[t.TurnID]
		if existing != nil {
			existing.Count = t.OmittedItems
			existing.BeforeItemID = t.OmittedBefore
			if !preserveBusy {
				existing.Busy = false
			}
			existing.Error = false
			return
		}
		sv.OlderPull.TurnOmitted[t.TurnID] = &AgentTurnOmittedState{
			Count:        t.OmittedItems,
			BeforeItemID: t.OmittedBefore,
		}
		return
	}
	if sv.OlderPull.TurnOmitted != nil {
		delete(sv.OlderPull.TurnOmitted, t.TurnID)
	}
}

func agentHydrateHasEarlierTurns(res agentproto.HydrateResult) bool {
	if res.HasEarlierTurns != nil {
		return *res.HasEarlierTurns
	}
	return res.Truncated
}

// codexErrIsMethodNotFound reports whether err is the server's structured
// method_not_found response, which a newer app sees while the running server
// predates the method it is calling.
func AgentErrIsMethodNotFound(err error) bool {
	var apiErr *kongproto.APIError
	return errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeMethodNotFound
}

// codexOlderUnsupported reports whether the server that owns sessionID answered
// older-turn paging with method_not_found on the current connection. The check
// is scoped to that server generation, so it clears by itself when the server
// restarts or reconnects on a newer build.
func (a *Controller) AgentOlderUnsupported(sessionID string, sv *SessionView) bool {
	if sv == nil || sv.OlderPull.OlderUnsupportedGen == 0 {
		return false
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	return a.gwMgr.ServerGenFor(ownerSID) == sv.OlderPull.OlderUnsupportedGen
}

func (a *Controller) agentPullUnsupported(sessionID string, sv *SessionView) bool {
	if sv == nil || sv.OlderPull.PullUnsupportedGen == 0 {
		return false
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	return a.gwMgr.ServerGenFor(ownerSID) == sv.OlderPull.PullUnsupportedGen
}

// codexLoadTurnItems pulls one page of omitted intermediate steps inside turnID.
func (a *Controller) agentLoadTurnItems(sessionID, turnID string) {
	if sessionID == "" || turnID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	om := sv.OlderPull.TurnOmitted[turnID]
	if om == nil || om.Count <= 0 || om.Busy || a.agentPullUnsupported(sessionID, sv) {
		return
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if !a.gwMgr.HasControlBackendFor(ownerSID) {
		return
	}
	beforeItemID := om.BeforeItemID
	pullSeq := sv.OlderPull.OlderPullSeq
	om.Busy = true
	om.Error = false
	sv.historyRetention.pullsInFlight++
	sv.ContentSeq++
	a.Host.InvalidateAllWindows()
	gen := a.gwMgr.ServerGenFor(ownerSID)
	started := time.Now()
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var res agentproto.TurnItemsPageResult
		_, err := a.gwMgr.CallAgentRPC(ctx, ownerSID, "agent.session.turn_items", map[string]any{
			"session_id":     sessionID,
			"turn_id":        turnID,
			"before_item_id": beforeItemID,
		}, &res)
		finish := func() {
			view := a.State.EnsureSessionView(sessionID)
			view.historyRetention.pullsInFlight = max(0, view.historyRetention.pullsInFlight-1)
			defer a.pruneHistoryAfterSessionWork(sessionID)
			stalePull := a.gwMgr.ServerGenFor(ownerSID) != gen || view.OlderPull.OlderPullSeq != pullSeq
			curOm := view.OlderPull.TurnOmitted[turnID]
			if !stalePull && curOm != nil {
				curOm.Busy = false
			}
			if stalePull {
				a.Host.InvalidateAllWindows()
				return
			}
			elapsed := time.Since(started)
			if err != nil || elapsed >= 500*time.Millisecond {
				a.recordAgentPullDiag("turn_items", sessionID, turnID, "", len(res.Items), elapsed, err)
			}
			if err != nil {
				if AgentErrIsMethodNotFound(err) {
					view.OlderPull.PullUnsupportedGen = a.gwMgr.ServerGenFor(ownerSID)
					view.ContentSeq++
					a.Host.InvalidateAllWindows()
					a.Host.QueueToast("info", a.Host.Msg().AgentHistoryNeedsServerUpdate(), "")
					return
				}
				if curOm != nil {
					curOm.Error = true
				}
				view.ContentSeq++
				a.Host.InvalidateAllWindows()
				a.Host.QueueErrorToast(err)
				return
			}
			a.applyAgentTurnItems(sessionID, turnID, beforeItemID, res)
		}
		a.Host.PostHubUIUpdate(finish)
	}
	if a.Host.RuntimeReady() {
		go run()
	} else {
		run()
	}
}

func (a *Controller) applyAgentTurnItems(sessionID, turnID, requestedBeforeID string, res agentproto.TurnItemsPageResult) {
	sv := a.State.EnsureSessionView(sessionID)
	sess, _ := a.AgentFindSession(sessionID)
	seen := make(map[string]bool, len(sv.Items))
	for _, existing := range sv.Items {
		if existing != nil && existing.ID != "" {
			seen[existing.ID] = true
		}
	}
	synthTurn := agentproto.HydrateTurn{TurnID: turnID, Status: "completed"}
	added := make([]*AgentRenderItem, 0, len(res.Items))
	for _, it := range res.Items {
		if it.ID != "" && seen[it.ID] {
			continue
		}
		text := it.Text
		if it.Kind == "user" {
			text = AgentUserMessageText(text, sess)
		}
		ri := AgentRenderItemFromHydrate(synthTurn, it, text)
		if ri.UIKey == "" && ri.ID != "" {
			ri.UIKey = ri.ID
		}
		_ = agentchat.ItemKey(ri)
		agentchat.ApplyPendingItemApproval(sv.core(), ri)
		added = append(added, ri)
		if it.ID != "" {
			seen[it.ID] = true
		}
	}
	if res.HasMore && res.OmittedItems > 0 {
		if sv.OlderPull.TurnOmitted == nil {
			sv.OlderPull.TurnOmitted = make(map[string]*AgentTurnOmittedState)
		}
		sv.OlderPull.TurnOmitted[turnID] = &AgentTurnOmittedState{
			Count:        res.OmittedItems,
			BeforeItemID: res.OmittedBefore,
		}
	} else if sv.OlderPull.TurnOmitted != nil {
		delete(sv.OlderPull.TurnOmitted, turnID)
	}
	if len(added) == 0 {
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
		return
	}
	if sv.TurnServerItemCount != nil && sv.TurnServerItemCount[turnID] > 0 {
		sv.TurnServerItemCount[turnID] += len(added)
	}

	insertIdx := -1
	if requestedBeforeID != "" {
		for idx, existing := range sv.Items {
			if existing != nil && existing.TurnID == turnID && existing.ID == requestedBeforeID {
				insertIdx = idx
				break
			}
		}
	}
	if insertIdx < 0 {
		lastUserIdx := -1
		firstNonUserIdx := -1
		for idx, existing := range sv.Items {
			if existing == nil || existing.TurnID != turnID {
				continue
			}
			if existing.Kind == "user" {
				lastUserIdx = idx
			} else if firstNonUserIdx < 0 {
				firstNonUserIdx = idx
			}
		}
		switch {
		case firstNonUserIdx >= 0:
			insertIdx = firstNonUserIdx
		case lastUserIdx >= 0:
			insertIdx = lastUserIdx + 1
		default:
			insertIdx = len(sv.Items)
		}
	}
	merged := make([]*AgentRenderItem, 0, len(sv.Items)+len(added))
	merged = append(merged, sv.Items[:insertIdx]...)
	merged = append(merged, added...)
	merged = append(merged, sv.Items[insertIdx:]...)
	sv.historyRetention.paged = true
	sv.Items = merged
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	a.agentScheduleAutoItemPulls(sessionID, sv)
	a.Host.InvalidateAllWindows()
}

// codexPullItemDetailDeferred starts an item detail pull without mutating
// contentSeq synchronously inside a UI build pass.
func (a *Controller) agentPullItemDetailDeferred(sessionID, turnID, itemID string) {
	a.agentStartItemDetailPull(sessionID, turnID, itemID, false)
}

// codexPullItemDetail pulls the full untruncated TurnItem in bounded chunks.
func (a *Controller) AgentPullItemDetail(sessionID, turnID, itemID string) {
	a.agentStartItemDetailPull(sessionID, turnID, itemID, true)
}

func (a *Controller) agentStartItemDetailPull(sessionID, turnID, itemID string, notifyImmediate bool) {
	if sessionID == "" || itemID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if a.agentPullUnsupported(sessionID, sv) {
		return
	}
	target := sv.LookupRenderItem(turnID, itemID)
	if target == nil || !target.DetailMeta.DetailTruncated || target.DetailMeta.DetailLoading {
		return
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if !a.gwMgr.HasControlBackendFor(ownerSID) {
		return
	}
	pullSeq := sv.OlderPull.OlderPullSeq
	target.DetailMeta.DetailLoading = true
	target.DetailMeta.DetailError = false
	sv.OlderPull.ActiveItemPulls++
	if notifyImmediate {
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	gen := a.gwMgr.ServerGenFor(ownerSID)
	effTurnID := kit.FirstNonEmptyString(turnID, target.TurnID)
	started := time.Now()
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		const chunkSize = 384 * 1024
		const maxChunks = 32
		var rawBuf []byte
		offset := 0
		var pullErr error
		for chunkIdx := 0; chunkIdx < maxChunks; chunkIdx++ {
			var chunkRes agentproto.ItemDetailChunkResult
			_, pullErr = a.gwMgr.CallAgentRPC(ctx, ownerSID, "agent.session.item_detail", map[string]any{
				"session_id": sessionID,
				"turn_id":    effTurnID,
				"item_id":    itemID,
				"offset":     offset,
				"max_bytes":  chunkSize,
			}, &chunkRes)
			if pullErr != nil {
				break
			}
			if len(rawBuf) == 0 && chunkRes.TotalBytes > 0 && chunkRes.TotalBytes <= 12*1024*1024 {
				rawBuf = make([]byte, 0, chunkRes.TotalBytes)
			}
			rawBuf = append(rawBuf, chunkRes.Chunk...)
			if !chunkRes.HasMore || chunkRes.NextOffset <= offset {
				break
			}
			offset = chunkRes.NextOffset
		}
		var fullItem agentproto.TurnItem
		if pullErr == nil {
			if len(rawBuf) == 0 {
				pullErr = errors.New("empty item payload")
			} else {
				pullErr = json.Unmarshal(rawBuf, &fullItem)
			}
		}
		finish := func() {
			view := a.State.EnsureSessionView(sessionID)
			defer a.pruneHistoryAfterSessionWork(sessionID)
			view.OlderPull.ActiveItemPulls = max(0, view.OlderPull.ActiveItemPulls-1)
			stalePull := a.gwMgr.ServerGenFor(ownerSID) != gen || view.OlderPull.OlderPullSeq != pullSeq
			cur := view.LookupRenderItem(effTurnID, itemID)
			if !stalePull && cur != nil {
				cur.DetailMeta.DetailLoading = false
			}
			if stalePull {
				a.Host.InvalidateAllWindows()
				return
			}
			elapsed := time.Since(started)
			if pullErr != nil || elapsed >= 500*time.Millisecond {
				a.recordAgentPullDiag("item_detail", sessionID, effTurnID, itemID, len(rawBuf), elapsed, pullErr)
			}
			if pullErr != nil {
				if AgentErrIsMethodNotFound(pullErr) {
					view.OlderPull.PullUnsupportedGen = a.gwMgr.ServerGenFor(ownerSID)
					if cur != nil {
						cur.DetailMeta.DetailError = true
					}
					view.ContentSeq++
					a.Host.InvalidateAllWindows()
					return
				}
				if cur != nil {
					cur.DetailMeta.DetailError = true
				}
				view.ContentSeq++
				a.Host.InvalidateAllWindows()
				return
			}
			if cur != nil {
				sess, _ := a.AgentFindSession(sessionID)
				applyPulledTurnItemDetail(cur, fullItem, sess)
			}
			view.ContentSeq++
			a.agentScheduleAutoItemPulls(sessionID, view)
			a.Host.InvalidateAllWindows()
		}
		a.Host.PostHubUIUpdate(finish)
	}
	if a.Host.RuntimeReady() {
		go run()
	} else {
		run()
	}
}

func applyPulledTurnItemDetail(dst *AgentRenderItem, full agentproto.TurnItem, sess agentproto.Session) {
	if dst == nil {
		return
	}
	text := full.Text
	if dst.Kind == "user" {
		text = AgentUserMessageText(text, sess)
	}
	if text != "" || full.Text == "" {
		dst.Text = text
	}
	if full.ThoughtSummary != "" || dst.ThoughtSummary == "" || agentchat.TextLooksTruncated(dst.ThoughtSummary) {
		dst.ThoughtSummary = full.ThoughtSummary
	}
	if full.ThoughtText != "" || dst.ThoughtText == "" || agentchat.TextLooksTruncated(dst.ThoughtText) {
		dst.ThoughtText = full.ThoughtText
	}
	if full.Command != "" {
		dst.Command = agentproto.UnwrapShellCommand(full.Command)
	}
	if full.Cwd != "" {
		dst.Cwd = full.Cwd
	}
	if full.Output != "" || agentchat.TextLooksTruncated(dst.Output) {
		dst.Output = full.Output
	}
	if full.Query != "" {
		dst.Query = full.Query
	}
	if len(full.Actions) > 0 {
		acts := append([]agentproto.CommandActionMeta(nil), full.Actions...)
		for i := range acts {
			if acts[i].Command != "" {
				acts[i].Command = agentproto.UnwrapShellCommand(acts[i].Command)
			}
		}
		dst.Actions = acts
	}
	if len(full.Changes) > 0 {
		dst.Changes = append([]agentproto.FileChangeMeta(nil), full.Changes...)
	}
	if len(full.Attachments) > 0 {
		dst.Attachments = agentchat.CloneStrings(full.Attachments)
	}
	if len(full.Media) > 0 {
		dst.Media = agentchat.CloneMedia(full.Media)
	}
	if len(full.Skills) > 0 {
		dst.Skills = agentchat.CloneSkills(full.Skills)
	}
	if len(full.Mentions) > 0 {
		dst.Mentions = agentchat.CloneMentions(full.Mentions)
	}
	if full.Citations != nil {
		dst.Citations = agentchat.CloneCitations(full.Citations)
	}
	if len(full.Subagents) > 0 {
		dst.Subagents = agentchat.CloneSubagents(full.Subagents)
	}
	if len(full.SystemEvents) > 0 {
		dst.SystemEvents = agentproto.ClonePendingSystemEventSlice(full.SystemEvents)
	}
	dst.DetailMeta.HasDetail = dst.DetailMeta.HasDetail || full.HasDetail
	dst.DetailMeta.DetailTruncated = false
	dst.DetailMeta.DetailError = false
}

func agentIsAutoPullProseKind(kind string) bool {
	switch kind {
	case "user", "assistant", "commentary", "plan":
		return true
	default:
		return false
	}
}

func (a *Controller) agentScheduleAutoItemPulls(sessionID string, sv *SessionView) {
	if sessionID == "" || sv == nil || a.agentPullUnsupported(sessionID, sv) {
		return
	}
	const maxConcurrentAutoPulls = 2
	for i := len(sv.Items) - 1; i >= 0 && sv.OlderPull.ActiveItemPulls < maxConcurrentAutoPulls; i-- {
		it := sv.Items[i]
		if it == nil || it.ID == "" || !it.Completed || it.Status == "running" {
			continue
		}
		if !agentIsAutoPullProseKind(it.Kind) {
			continue
		}
		if !it.DetailMeta.DetailTruncated || it.DetailMeta.DetailLoading || it.DetailMeta.DetailError {
			continue
		}
		a.agentStartItemDetailPull(sessionID, it.TurnID, it.ID, false)
	}
}

// markCodexPanesPrependAnchor remembers where each pane showing sessionID was
// scrolled before older turns were inserted above its content.
func (a *Controller) markAgentPanesPrependAnchor(sessionID string) {
	for _, pv := range a.State.Panes {
		if pv == nil || pv.ScrollAnchor.LastSessionID != sessionID {
			continue
		}
		pv.ScrollAnchor.prependAnchor = true
		pv.ScrollAnchor.prependAnchorY = pv.Scroll.Y
		pv.ScrollAnchor.prependAnchorMaxY = pv.Scroll.MaxY
	}
}

func agentResolveEventItemKind(sv *SessionView, ev agentproto.SessionEvent) string {
	switch ev.Status {
	case "", "running", "completed", "failed", "interrupted", "declined":
		if ev.Item != nil && ev.Item.Kind != "" {
			return ev.Item.Kind
		}
		if sv != nil && ev.ItemID != "" {
			if existing := sv.LookupRenderItem(ev.TurnID, ev.ItemID); existing != nil && existing.Kind != "" {
				return existing.Kind
			}
		}
		return "assistant"
	default:
		return ev.Status
	}
}

func copyTurnItemMeta(dst *AgentRenderItem, src *agentproto.TurnItem) {
	if dst == nil || src == nil {
		return
	}
	if src.Phase != "" {
		dst.Phase = src.Phase
	}
	if src.Source != "" {
		dst.Source = src.Source
	}
	if src.ProcessID != "" {
		dst.ProcessID = src.ProcessID
	}
	if src.Command != "" {
		dst.Command = agentproto.UnwrapShellCommand(src.Command)
	}
	if src.Cwd != "" {
		dst.Cwd = src.Cwd
	}
	if src.Output != "" {
		if dst.Output == "" || !agentchat.TextLooksTruncated(src.Output) || len(src.Output) >= len(dst.Output) {
			dst.Output = src.Output
		}
	}
	if src.ExitCode != nil {
		v := *src.ExitCode
		dst.ExitCode = &v
	}
	if len(src.Actions) > 0 {
		acts := append([]agentproto.CommandActionMeta(nil), src.Actions...)
		for i := range acts {
			if acts[i].Command != "" {
				acts[i].Command = agentproto.UnwrapShellCommand(acts[i].Command)
			}
		}
		dst.Actions = acts
	}
	if len(src.Changes) > 0 {
		dst.Changes = append([]agentproto.FileChangeMeta(nil), src.Changes...)
	}
	if src.ToolServer != "" {
		dst.ToolServer = src.ToolServer
	}
	if src.ToolName != "" {
		dst.ToolName = src.ToolName
	}
	if src.Query != "" {
		dst.Query = src.Query
	}
	preferText := agentchat.ShouldPreferIncomingText(dst.Text, src.Text)
	if dst.Kind == "user" {
		if strings.TrimSpace(src.Text) != "" && src.ExtensionOverlays != nil {
			if ov := src.ExtensionOverlays[translationui.PluginID]; ov != nil && ov.Kind == "user_translation" {
				preferText = !agentchat.HasProviderCitationTag(src.Text) || agentchat.HasProviderCitationTag(dst.Text)
			} else {
				preferText = agentchat.PreferIncomingUserText(dst.Text, src.Text)
			}
		} else {
			preferText = agentchat.PreferIncomingUserText(dst.Text, src.Text)
		}
	}
	if preferText {
		dst.Text = src.Text
	}
	if agentchat.ShouldPreferIncomingText(dst.ThoughtSummary, src.ThoughtSummary) {
		dst.ThoughtSummary = src.ThoughtSummary
	}
	if agentchat.ShouldPreferIncomingText(dst.ThoughtText, src.ThoughtText) {
		dst.ThoughtText = src.ThoughtText
	}
	if src.DurationMs > 0 {
		dst.DurationMs = src.DurationMs
	}
	if len(src.Attachments) > 0 {
		dst.Attachments = agentchat.CloneStrings(src.Attachments)
	}
	if len(src.Media) > 0 {
		dst.Media = agentchat.CloneMedia(src.Media)
	}
	if len(src.Skills) > 0 {
		dst.Skills = agentchat.CloneSkills(src.Skills)
	}
	if len(src.Mentions) > 0 {
		dst.Mentions = agentchat.CloneMentions(src.Mentions)
	}
	if src.Citations != nil {
		dst.Citations = agentchat.CloneCitations(src.Citations)
	}
	if len(src.Subagents) > 0 {
		dst.Subagents = agentchat.CloneSubagents(src.Subagents)
	}
	if len(src.SystemEvents) > 0 {
		dst.SystemEvents = agentproto.ClonePendingSystemEventSlice(src.SystemEvents)
	}
	if len(src.ExtensionOverlays) > 0 {
		if dst.ExtensionOverlays == nil {
			dst.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, len(src.ExtensionOverlays))
		}
		for k, v := range src.ExtensionOverlays {
			if v != nil {
				dst.ExtensionOverlays[k] = v.Clone()
			}
		}
	}
	if src.StartedAtMs > 0 {
		dst.StartedAtMs = src.StartedAtMs
		if dst.Kind == "user" && dst.SentAtMs <= 0 {
			dst.SentAtMs = src.StartedAtMs
		}
	}
	if src.CompletedAtMs > 0 {
		dst.CompletedAtMs = src.CompletedAtMs
	}
	if src.DurationMs > 0 {
		dst.DurationMs = src.DurationMs
	}
	if src.ApprovalOutcome != "" {
		dst.ApprovalOutcome = src.ApprovalOutcome
	}
	if src.HandlerAttribution != "" {
		dst.HandlerAttribution = src.HandlerAttribution
	}
	if src.CompactedFromTokens > 0 {
		dst.DetailMeta.CompactedFromTokens = src.CompactedFromTokens
	}
	if src.CompactedToTokens > 0 {
		dst.DetailMeta.CompactedToTokens = src.CompactedToTokens
	}
	if src.ScheduledTaskID != "" {
		dst.DetailMeta.ScheduledTaskID = src.ScheduledTaskID
	}
	if src.ScheduledTaskTitle != "" {
		dst.DetailMeta.ScheduledTaskTitle = src.ScheduledTaskTitle
	}
	if src.FreshContext {
		dst.DetailMeta.FreshContext = true
	}
	if src.AnsweredInput != nil {
		dst.AnsweredInput = agentchat.CloneAnsweredInputRecord(src.AnsweredInput)
	}
	if src.HasDetail {
		dst.DetailMeta.HasDetail = true
	}
	if !src.DetailTruncated && dst.DetailMeta.DetailTruncated {
		dst.DetailMeta.DetailTruncated = false
		dst.DetailMeta.DetailLoading = false
		dst.DetailMeta.DetailError = false
	}
}

func appendBoundedOutput(cur, delta string) string {
	if delta == "" {
		return cur
	}
	if len(cur)+len(delta) <= agentMaxClientOutputBytes {
		return cur + delta
	}
	combined := cur + delta
	const marker = "\n…\n"
	if agentMaxClientOutputBytes <= len(marker)+16 {
		cut := agentMaxClientOutputBytes
		for cut > 0 && !utf8.RuneStart(combined[cut]) {
			cut--
		}
		return combined[:cut]
	}
	budget := agentMaxClientOutputBytes - len(marker)
	headLen := budget / 2
	tailLen := budget - headLen
	for headLen > 0 && !utf8.RuneStart(combined[headLen]) {
		headLen--
	}
	tailStart := len(combined) - tailLen
	for tailStart < len(combined) && !utf8.RuneStart(combined[tailStart]) {
		tailStart++
	}
	return combined[:headLen] + marker + combined[tailStart:]
}

func (a *Controller) ApplyAgentHydrateResult(res agentproto.HydrateResult) {
	a.ApplyAgentHydrateResultWithOptions(res, false, false)
}

func (a *Controller) ApplyAgentHydrateResultWithMode(res agentproto.HydrateResult, force bool) {
	a.ApplyAgentHydrateResultWithOptions(res, force, false)
}
