package chat

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"strings"
	"time"
	"unicode/utf8"
)

// agentLoadOlderSession fetches one page of turns older than the oldest turn
// currently rendered. Opening a session sends its latest turns, so long
// sessions page the rest of their persisted history on demand.
func (a *Controller) agentLoadOlderSession(sessionID string) {
	a.agentLoadOlderSessionWithMode(sessionID, false)
}

func (a *Controller) agentLoadOlderSessionWithMode(sessionID string, prefetched bool) {
	a.agentLoadOlder(sessionID, "", prefetched)
}

const (
	// screensAhead is how much history a chat keeps loaded above what it
	// shows, so that scrolling up seldom reaches the end of it.
	screensAhead = 3
	// aheadRetryWait is how long history does not load ahead after a failure.
	aheadRetryWait = 5 * time.Second
)

// keepHistoryAhead loads older turns while less than screensAhead screens of
// them are above what a chat shows. A chat opens with its newest turns only,
// so this also brings in the ones right before them.
func (a *Controller) keepHistoryAhead(sessionID string, sv *SessionView, scrollY, viewH float32) {
	if sv.Truncated && viewH > 0 && scrollY < screensAhead*viewH && a.historyLoadsAhead(sessionID, sv) {
		a.agentLoadOlderSessionWithMode(sessionID, true)
	}
}

// loadRestOfLatestTurn loads the steps right before the ones the newest turn
// opened with. Its summary counts them, whether or not anyone opens it.
func (a *Controller) loadRestOfLatestTurn(sessionID string, sv *SessionView) {
	state := sv.OlderPull.EarlierSteps[sv.LatestTurnID]
	if state != nil && !state.Ahead && a.historyLoadsAhead(sessionID, sv) {
		a.agentLoadOlder(sessionID, sv.LatestTurnID, true)
	}
}

// historyLoadsAhead reports whether more of a chat's history may load without
// anyone asking for it.
func (a *Controller) historyLoadsAhead(sessionID string, sv *SessionView) bool {
	return !sv.OlderPull.OlderBusy && !sv.OlderPull.OlderError && sv.OlderPull.PendingOlder == nil &&
		!sv.Hydration.DiskCacheOnly && !sv.Hydration.Hydrating && !sv.OlderAutoDeferred() &&
		!a.AgentOlderUnsupported(sessionID, sv) && time.Now().After(sv.OlderPull.AheadAfter)
}

// agentLoadOlder fetches the page before what the view holds: the turns before
// its oldest one, or with stepsTurnID the steps before the oldest one loaded
// of that turn. prefetched marks a page nobody waits for, whose failure stays
// quiet.
func (a *Controller) agentLoadOlder(sessionID, stepsTurnID string, prefetched bool) {
	if sessionID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.OlderPull.OlderBusy || sv.OlderPull.PendingOlder != nil || a.AgentOlderUnsupported(sessionID, sv) {
		return
	}
	before := sv.OlderPull.OldestLoadedTurnID
	params := map[string]any{"session_id": sessionID}
	if stepsTurnID != "" {
		state := sv.OlderPull.EarlierSteps[stepsTurnID]
		if state == nil {
			return
		}
		before = stepsTurnID
		params["before_item_id"] = state.Before
	} else if !sv.Truncated {
		return
	}
	if before == "" {
		return
	}
	params["before_turn_id"] = before
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if !a.gwMgr.HasControlBackendFor(ownerSID) {
		return
	}
	sv.OlderPull.OlderPullSeq++
	pullSeq := sv.OlderPull.OlderPullSeq
	sv.OlderPull.OlderBusy = true
	sv.OlderPull.OlderError = false
	sv.OlderPull.StepsTurnID = stepsTurnID
	sv.ContentSeq++
	a.Host.InvalidateAllWindows()
	gen := a.gwMgr.ServerGenFor(ownerSID)
	started := time.Now()
	run := func() {
		ctx := context.Background()
		var res agentproto.OlderTurnsResult
		_, err := a.gwMgr.CallAgentRPC(ctx, ownerSID, "agent.session.older_turns", params, &res)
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
				if kongproto.IsUnsupportedByPeer(err) {
					// The server runs a build without older-turn paging: it
					// starts working once the server restarts on a newer build.
					// Recording the server generation lets the control recover
					// by itself after that restart, without a stale error state.
					view.OlderPull.OlderUnsupportedGen = a.gwMgr.ServerGenFor(ownerSID)
					view.ContentSeq++
					a.Host.InvalidateAllWindows()
					a.Host.QueueToast("info", a.Host.Msg().AgentHistoryNeedsServerUpdate(), "")
					return
				}
				view.OlderPull.AheadAfter = time.Now().Add(aheadRetryWait)
				state := view.OlderPull.EarlierSteps[stepsTurnID]
				switch {
				case prefetched:
				case state != nil:
					state.Failed = true
				default:
					view.OlderPull.OlderError = true
				}
				view.OlderPull.StepsTurnID = ""
				view.ContentSeq++
				a.Host.InvalidateAllWindows()
				if !prefetched {
					a.Host.QueueErrorToast(err)
				}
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
	if res.BeforeItemID != "" {
		a.applyAgentEarlierSteps(sessionID, res)
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	sv.OlderPull.OlderBusy = false
	sv.OlderPull.OlderError = false
	sv.OlderPull.OlderDeferredActiveTurnID = ""
	sv.OlderPull.PendingOlder = nil
	sess, sessFound := a.AgentFindSession(sessionID)
	added := sv.renderUnheldItems(res.Turns, sess)
	for _, t := range res.Turns {
		sv.setEarlierSteps(t.TurnID, t.EarlierStepsBefore)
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

// renderUnheldItems makes rows of the steps of turns that the view does not
// show yet.
func (sv *SessionView) renderUnheldItems(turns []agentproto.HydrateTurn, sess agentproto.Session) []*AgentRenderItem {
	seen := make(map[string]bool, len(sv.Items))
	for _, existing := range sv.Items {
		if existing != nil && existing.ID != "" {
			seen[existing.ID] = true
		}
	}
	added := make([]*AgentRenderItem, 0, len(turns)*2)
	for _, t := range turns {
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
	return added
}

func (sv *SessionView) OlderAutoDeferred() bool {
	return sv != nil && sv.OlderPull.OlderDeferredActiveTurnID != "" && sv.ActiveTurnID != "" && sv.OlderPull.OlderDeferredActiveTurnID == sv.ActiveTurnID
}

func agentHydrateHasEarlierTurns(res agentproto.HydrateResult) bool {
	if res.HasEarlierTurns != nil {
		return *res.HasEarlierTurns
	}
	return res.Truncated
}

// AgentOlderUnsupported reports whether the server that owns sessionID does
// not serve older-turn paging on the current connection. The check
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
	for _, panes := range []map[string]*sessionTranscriptPreviewPane{a.sessionOverviewPanes, a.workPreviewPanes} {
		if preview := panes[sessionID]; preview != nil && preview.pane != nil {
			pv := preview.pane
			pv.ScrollAnchor.prependAnchor = true
			pv.ScrollAnchor.prependAnchorY = pv.Scroll.Y
			pv.ScrollAnchor.prependAnchorMaxY = pv.Scroll.MaxY
		}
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
	if src.McpApp != nil {
		dst.McpApp = src.McpApp.Clone()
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
	if src.ClientMessageID != "" {
		dst.ClientMessageID = src.ClientMessageID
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
