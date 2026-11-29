package main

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
func (a *app) agentLoadOlderSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.OlderPull.OlderBusy || !sv.Truncated || a.agentOlderUnsupported(sessionID, sv) {
		return
	}
	before := sv.OlderPull.OldestLoadedTurnID
	if before == "" {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		return
	}
	sv.OlderPull.OlderBusy = true
	sv.OlderPull.OlderError = false
	sv.ContentSeq++
	a.invalidateAllWindows()
	gen := a.serverGenFor(ownerSID)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var res agentproto.OlderTurnsResult
		_, err := a.callAgentRPC(ctx, ownerSID, "agent.session.older_turns", map[string]any{
			"session_id":     sessionID,
			"before_turn_id": before,
		}, &res)
		finish := func() {
			view := a.agent.ensureSessionView(sessionID)
			view.OlderPull.OlderBusy = false
			if a.serverGenFor(ownerSID) != gen {
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				if agentErrIsMethodNotFound(err) {
					// The app updated before its server did: older-turn paging
					// starts working once the server restarts on the new build.
					// Recording the server generation lets the control recover
					// by itself after that restart, without a stale error state.
					view.OlderPull.OlderUnsupportedGen = a.serverGenFor(ownerSID)
					view.ContentSeq++
					a.invalidateAllWindows()
					a.shell().QueueToast("info", a.msg().AgentHistoryNeedsServerUpdate(), "")
					return
				}
				view.OlderPull.OlderError = true
				view.ContentSeq++
				a.invalidateAllWindows()
				a.shell().QueueErrorToast(err)
				return
			}
			a.applyAgentOlderTurns(sessionID, res)
		}
		a.postHubUIUpdate(finish)
	}
	if a.winLifecycle.runtimeReady {
		go run()
	} else {
		run()
	}
}

// applyCodexOlderTurns prepends a fetched page to the rendered timeline and
// keeps the visible scroll position anchored on the previously visible turns.
func (a *app) applyAgentOlderTurns(sessionID string, res agentproto.OlderTurnsResult) {
	sv := a.agent.ensureSessionView(sessionID)
	sv.OlderPull.OlderBusy = false
	sv.OlderPull.OlderError = false
	sv.OlderPull.OlderDeferredActiveTurnID = ""
	sess, _ := a.agentFindSession(sessionID)
	seen := make(map[string]bool, len(sv.Items))
	for _, existing := range sv.Items {
		if existing != nil && existing.ID != "" {
			seen[existing.ID] = true
		}
	}
	added := make([]*agentRenderItem, 0, len(res.Turns)*2)
	for _, t := range res.Turns {
		sv.recordHydrateTurnMeta(t)
		for _, it := range t.Items {
			if it.ID != "" && seen[it.ID] {
				continue
			}
			text := it.Text
			if it.Kind == "user" {
				text = agentUserMessageText(text, sess)
			}
			ri := agentRenderItemFromHydrate(t, it, text)
			if ri.UIKey == "" && ri.ID != "" {
				ri.UIKey = ri.ID
			}
			_ = agentchat.ItemKey(ri)
			applyPendingItemApproval(sv, ri)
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
		a.invalidateAllWindows()
		return
	}
	sv.Truncated = res.HasMore
	sv.OlderPull.OlderDeferredActiveTurnID = ""
	sv.Items = append(added, sv.Items...)
	sv.rebuildItemIndexes()
	sv.ContentSeq++
	a.agentScheduleAutoItemPulls(sessionID, sv)
	a.markAgentPanesPrependAnchor(sessionID)
	a.invalidateAllWindows()
}

func (sv *agentSessionView) olderAutoDeferred() bool {
	return sv != nil && sv.OlderPull.OlderDeferredActiveTurnID != "" && sv.ActiveTurnID != "" && sv.OlderPull.OlderDeferredActiveTurnID == sv.ActiveTurnID
}

func (sv *agentSessionView) setTurnOmittedFromHydrateTurn(t agentproto.HydrateTurn) {
	if sv == nil || t.TurnID == "" {
		return
	}
	if t.ItemsTruncated && t.OmittedItems > 0 {
		if sv.OlderPull.TurnOmitted == nil {
			sv.OlderPull.TurnOmitted = make(map[string]*agentTurnOmittedState)
		}
		existing := sv.OlderPull.TurnOmitted[t.TurnID]
		if existing != nil {
			existing.Count = t.OmittedItems
			existing.BeforeItemID = t.OmittedBefore
			existing.Busy = false
			existing.Error = false
			return
		}
		sv.OlderPull.TurnOmitted[t.TurnID] = &agentTurnOmittedState{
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
func agentErrIsMethodNotFound(err error) bool {
	var apiErr *kongproto.APIError
	return errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeMethodNotFound
}

// codexOlderUnsupported reports whether the server that owns sessionID answered
// older-turn paging with method_not_found on the current connection. The check
// is scoped to that server generation, so it clears by itself when the server
// restarts or reconnects on a newer build.
func (a *app) agentOlderUnsupported(sessionID string, sv *agentSessionView) bool {
	if sv == nil || sv.OlderPull.OlderUnsupportedGen == 0 {
		return false
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	return a.serverGenFor(ownerSID) == sv.OlderPull.OlderUnsupportedGen
}

func (a *app) agentPullUnsupported(sessionID string, sv *agentSessionView) bool {
	if sv == nil || sv.OlderPull.PullUnsupportedGen == 0 {
		return false
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	return a.serverGenFor(ownerSID) == sv.OlderPull.PullUnsupportedGen
}

// codexLoadTurnItems pulls one page of omitted intermediate steps inside turnID.
func (a *app) agentLoadTurnItems(sessionID, turnID string) {
	if sessionID == "" || turnID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	om := sv.OlderPull.TurnOmitted[turnID]
	if om == nil || om.Count <= 0 || om.Busy || a.agentPullUnsupported(sessionID, sv) {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		return
	}
	beforeItemID := om.BeforeItemID
	om.Busy = true
	om.Error = false
	sv.ContentSeq++
	a.invalidateAllWindows()
	gen := a.serverGenFor(ownerSID)
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var res agentproto.TurnItemsPageResult
		_, err := a.callAgentRPC(ctx, ownerSID, "agent.session.turn_items", map[string]any{
			"session_id":     sessionID,
			"turn_id":        turnID,
			"before_item_id": beforeItemID,
		}, &res)
		finish := func() {
			view := a.agent.ensureSessionView(sessionID)
			curOm := view.OlderPull.TurnOmitted[turnID]
			if curOm != nil {
				curOm.Busy = false
			}
			if a.serverGenFor(ownerSID) != gen {
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				if agentErrIsMethodNotFound(err) {
					view.OlderPull.PullUnsupportedGen = a.serverGenFor(ownerSID)
					view.ContentSeq++
					a.invalidateAllWindows()
					a.shell().QueueToast("info", a.msg().AgentHistoryNeedsServerUpdate(), "")
					return
				}
				if curOm != nil {
					curOm.Error = true
				}
				view.ContentSeq++
				a.invalidateAllWindows()
				a.shell().QueueErrorToast(err)
				return
			}
			a.applyAgentTurnItems(sessionID, turnID, beforeItemID, res)
		}
		a.postHubUIUpdate(finish)
	}
	if a.winLifecycle.runtimeReady {
		go run()
	} else {
		run()
	}
}

func (a *app) applyAgentTurnItems(sessionID, turnID, requestedBeforeID string, res agentproto.TurnItemsPageResult) {
	sv := a.agent.ensureSessionView(sessionID)
	sess, _ := a.agentFindSession(sessionID)
	seen := make(map[string]bool, len(sv.Items))
	for _, existing := range sv.Items {
		if existing != nil && existing.ID != "" {
			seen[existing.ID] = true
		}
	}
	synthTurn := agentproto.HydrateTurn{TurnID: turnID, Status: "completed"}
	added := make([]*agentRenderItem, 0, len(res.Items))
	for _, it := range res.Items {
		if it.ID != "" && seen[it.ID] {
			continue
		}
		text := it.Text
		if it.Kind == "user" {
			text = agentUserMessageText(text, sess)
		}
		ri := agentRenderItemFromHydrate(synthTurn, it, text)
		if ri.UIKey == "" && ri.ID != "" {
			ri.UIKey = ri.ID
		}
		_ = agentchat.ItemKey(ri)
		applyPendingItemApproval(sv, ri)
		added = append(added, ri)
		if it.ID != "" {
			seen[it.ID] = true
		}
	}
	if res.HasMore && res.OmittedItems > 0 {
		if sv.OlderPull.TurnOmitted == nil {
			sv.OlderPull.TurnOmitted = make(map[string]*agentTurnOmittedState)
		}
		sv.OlderPull.TurnOmitted[turnID] = &agentTurnOmittedState{
			Count:        res.OmittedItems,
			BeforeItemID: res.OmittedBefore,
		}
	} else if sv.OlderPull.TurnOmitted != nil {
		delete(sv.OlderPull.TurnOmitted, turnID)
	}
	if len(added) == 0 {
		sv.ContentSeq++
		a.invalidateAllWindows()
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
	merged := make([]*agentRenderItem, 0, len(sv.Items)+len(added))
	merged = append(merged, sv.Items[:insertIdx]...)
	merged = append(merged, added...)
	merged = append(merged, sv.Items[insertIdx:]...)
	sv.Items = merged
	sv.rebuildItemIndexes()
	sv.ContentSeq++
	a.agentScheduleAutoItemPulls(sessionID, sv)
	a.invalidateAllWindows()
}

// codexPullItemDetailDeferred starts an item detail pull without mutating
// contentSeq synchronously inside a UI build pass.
func (a *app) agentPullItemDetailDeferred(sessionID, turnID, itemID string) {
	a.agentStartItemDetailPull(sessionID, turnID, itemID, false)
}

// codexPullItemDetail pulls the full untruncated TurnItem in bounded chunks.
func (a *app) agentPullItemDetail(sessionID, turnID, itemID string) {
	a.agentStartItemDetailPull(sessionID, turnID, itemID, true)
}

func (a *app) agentStartItemDetailPull(sessionID, turnID, itemID string, notifyImmediate bool) {
	if sessionID == "" || itemID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if a.agentPullUnsupported(sessionID, sv) {
		return
	}
	target := sv.LookupRenderItem(turnID, itemID)
	if target == nil || !target.DetailMeta.DetailTruncated || target.DetailMeta.DetailLoading {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		return
	}
	target.DetailMeta.DetailLoading = true
	target.DetailMeta.DetailError = false
	sv.OlderPull.ActiveItemPulls++
	if notifyImmediate {
		sv.ContentSeq++
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(ownerSID)
	effTurnID := kit.FirstNonEmptyString(turnID, target.TurnID)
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
			_, pullErr = a.callAgentRPC(ctx, ownerSID, "agent.session.item_detail", map[string]any{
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
			view := a.agent.ensureSessionView(sessionID)
			view.OlderPull.ActiveItemPulls = max(0, view.OlderPull.ActiveItemPulls-1)
			cur := view.LookupRenderItem(effTurnID, itemID)
			if cur != nil {
				cur.DetailMeta.DetailLoading = false
			}
			if a.serverGenFor(ownerSID) != gen {
				a.invalidateAllWindows()
				return
			}
			if pullErr != nil {
				if agentErrIsMethodNotFound(pullErr) {
					view.OlderPull.PullUnsupportedGen = a.serverGenFor(ownerSID)
					if cur != nil {
						cur.DetailMeta.DetailError = true
					}
					view.ContentSeq++
					a.invalidateAllWindows()
					return
				}
				if cur != nil {
					cur.DetailMeta.DetailError = true
				}
				view.ContentSeq++
				a.invalidateAllWindows()
				return
			}
			if cur != nil {
				sess, _ := a.agentFindSession(sessionID)
				applyPulledTurnItemDetail(cur, fullItem, sess)
			}
			view.ContentSeq++
			a.agentScheduleAutoItemPulls(sessionID, view)
			a.invalidateAllWindows()
		}
		a.postHubUIUpdate(finish)
	}
	if a.winLifecycle.runtimeReady {
		go run()
	} else {
		run()
	}
}

func applyPulledTurnItemDetail(dst *agentRenderItem, full agentproto.TurnItem, sess agentproto.Session) {
	if dst == nil {
		return
	}
	text := full.Text
	if dst.Kind == "user" {
		text = agentUserMessageText(text, sess)
	}
	if text != "" || full.Text == "" {
		dst.Text = text
	}
	if full.ThoughtSummary != "" || dst.ThoughtSummary == "" || agentTextLooksTruncated(dst.ThoughtSummary) {
		dst.ThoughtSummary = full.ThoughtSummary
	}
	if full.ThoughtText != "" || dst.ThoughtText == "" || agentTextLooksTruncated(dst.ThoughtText) {
		dst.ThoughtText = full.ThoughtText
	}
	if full.Command != "" {
		dst.Command = agentproto.UnwrapShellCommand(full.Command)
	}
	if full.Cwd != "" {
		dst.Cwd = full.Cwd
	}
	if full.Output != "" || agentTextLooksTruncated(dst.Output) {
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
		dst.Citations = cloneAgentCitations(full.Citations)
	}
	if len(full.Subagents) > 0 {
		dst.Subagents = cloneAgentSubagents(full.Subagents)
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

func (a *app) agentScheduleAutoItemPulls(sessionID string, sv *agentSessionView) {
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
func (a *app) markAgentPanesPrependAnchor(sessionID string) {
	for _, pv := range a.agent.panes {
		if pv == nil || pv.scrollAnchor.lastSessionID != sessionID {
			continue
		}
		pv.scrollAnchor.prependAnchor = true
		pv.scrollAnchor.prependAnchorY = pv.scroll.Y
		pv.scrollAnchor.prependAnchorMaxY = pv.scroll.MaxY
	}
}

func cloneAgentCitations(c *agentproto.MemoryCitationMeta) *agentproto.MemoryCitationMeta {
	if c == nil {
		return nil
	}
	out := &agentproto.MemoryCitationMeta{
		ThreadIDs: append([]string(nil), c.ThreadIDs...),
	}
	if len(c.Entries) > 0 {
		out.Entries = append([]agentproto.MemoryCitationEntryMeta(nil), c.Entries...)
	}
	return out
}

func cloneAgentSubagents(in []agentproto.SubagentStateMeta) []agentproto.SubagentStateMeta {
	if len(in) == 0 {
		return nil
	}
	out := append([]agentproto.SubagentStateMeta(nil), in...)
	for i := range out {
		if out[i].Workflow != nil {
			out[i].Workflow = out[i].Workflow.Clone()
		}
	}
	return out
}

func agentResolveEventItemKind(sv *agentSessionView, ev agentproto.SessionEvent) string {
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

func agentTextLooksTruncated(s string) bool {
	return strings.HasSuffix(s, "\n…") || strings.Contains(s, "\n…\n") || strings.Contains(s, "… [truncated]")
}

func agentShouldPreferIncomingText(cur, incoming string) bool {
	if strings.TrimSpace(incoming) == "" {
		return false
	}
	if strings.TrimSpace(cur) == "" {
		return true
	}
	if agentTextLooksTruncated(incoming) && len(cur) > len(incoming) {
		return false
	}
	return len(incoming) >= len(cur)
}

func copyTurnItemMeta(dst *agentRenderItem, src *agentproto.TurnItem) {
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
		if dst.Output == "" || !agentTextLooksTruncated(src.Output) || len(src.Output) >= len(dst.Output) {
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
	preferText := agentShouldPreferIncomingText(dst.Text, src.Text)
	if dst.Kind == "user" {
		if strings.TrimSpace(src.Text) != "" && src.ExtensionOverlays != nil {
			if ov := src.ExtensionOverlays[translationui.PluginID]; ov != nil && ov.Kind == "user_translation" {
				preferText = !assistantCitationProviderForm(src.Text) || assistantCitationProviderForm(dst.Text)
			} else {
				preferText = agentPreferIncomingUserText(dst.Text, src.Text)
			}
		} else {
			preferText = agentPreferIncomingUserText(dst.Text, src.Text)
		}
	}
	if preferText {
		dst.Text = src.Text
	}
	if agentShouldPreferIncomingText(dst.ThoughtSummary, src.ThoughtSummary) {
		dst.ThoughtSummary = src.ThoughtSummary
	}
	if agentShouldPreferIncomingText(dst.ThoughtText, src.ThoughtText) {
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
		dst.Citations = cloneAgentCitations(src.Citations)
	}
	if len(src.Subagents) > 0 {
		dst.Subagents = cloneAgentSubagents(src.Subagents)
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
		dst.AnsweredInput = cloneAgentAnsweredInputRecord(src.AnsweredInput)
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

func (a *app) applyAgentHydrateResult(res agentproto.HydrateResult) {
	a.applyAgentHydrateResultWithOptions(res, false, false)
}

func (a *app) applyAgentHydrateResultWithMode(res agentproto.HydrateResult, force bool) {
	a.applyAgentHydrateResultWithOptions(res, force, false)
}
