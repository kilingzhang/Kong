package chat

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/gateway"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"kong/internal/client/agentchat"
)

func (a *Controller) AgentOpenInternalURL(anchorBlockID, serverID, rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil || u.Host == "" {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	dest := u.String()
	if a == nil || a.Host == nil {
		return true
	}
	return a.Host.OpenInternalBrowserURL(anchorBlockID, serverID, dest)
}

func (a *Controller) SetAgentSessionPendingCounts(sessionID string, total, approvals int) bool {
	return a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
		if s.PendingCount == total && s.PendingApprovalCount == approvals {
			return false
		}
		s.PendingCount = total
		s.PendingApprovalCount = approvals
		return true
	})
}

func (a *Controller) ApplyAgentAttachResult(sessionID string, res agentproto.HydrateResult) bool {
	return a.applyAgentAttachResultWithOptions(sessionID, res, false)
}

func (a *Controller) applyAgentAttachResultWithOptions(sessionID string, res agentproto.HydrateResult, fromDiskCache bool) bool {
	if sessionID == "" {
		return false
	}
	sv := a.State.EnsureSessionView(sessionID)
	if !fromDiskCache {
		sv.Hydration.DiskCacheOnly = false
	}
	changed := false
	reqChanged := false
	statusAuthoritative := res.LastSeq == 0 || sv.LastSeq <= res.LastSeq
	if res.LastSeq > sv.LastSeq {
		sv.LastSeq = res.LastSeq
	}
	if statusAuthoritative {
		if res.ActiveTurnID != "" || res.Replayed ||
			res.Session.BackgroundTaskCount > 0 || res.Session.BackgroundWakeupPending ||
			(res.Session.Status != "" && res.Session.Status != "running") {
			if sv.ActiveTurnID != res.ActiveTurnID {
				sv.ActiveTurnID = res.ActiveTurnID
				changed = true
			}
		}
		if res.Session.Status != "" {
			if sv.Status != res.Session.Status {
				changed = true
			}
			sv.Status = res.Session.Status
			if res.Session.Status != "running" {
				sv.Compacting = false
				if agentchat.FinalizeStaleTurnItemsForSession(sv.core(), res.Session) {
					changed = true
				}
			}
			if !fromDiskCache && a.ReconcileAgentSessionRuntimeStatus(sessionID, res.Session) {
				changed = true
			}
		}
		if res.TurnDiff != "" && sv.TurnDiff != res.TurnDiff {
			sv.TurnDiff = res.TurnDiff
			a.Host.SyncTurnDiffPreviewPanes(sessionID, res.TurnDiff)
			changed = true
		}
		nextGoal := agentchat.CloneThreadGoal(res.Goal)
		if nextGoal == nil && res.Session.Schedulers.Goal != nil {
			nextGoal = res.Session.Schedulers.Goal.Clone()
		}
		if (nextGoal != nil || (!fromDiskCache && res.Replayed)) && !reflect.DeepEqual(sv.Goal, nextGoal) {
			sv.Goal = nextGoal
			changed = true
		}
		if (len(res.Warnings) > 0 || (!fromDiskCache && res.Replayed)) && !slices.Equal(sv.Warnings, res.Warnings) {
			sv.Warnings = slices.Clone(res.Warnings)
			changed = true
		}
		if (res.ModelReroute != "" || (!fromDiskCache && res.Replayed)) && sv.ModelReroute != res.ModelReroute {
			sv.ModelReroute = res.ModelReroute
			changed = true
		}
		mergedReqs := mergePendingRequestsPreservingOverlays(sv.PendingRequests, res.PendingRequests, fromDiskCache)
		if !agentchat.PendingRequestsEqual(sv.PendingRequests, mergedReqs) {
			sv.PendingRequests = mergedReqs
			reqChanged = true
			changed = true
		}
		mergedQueue := agentchat.MergeServerQueuedTurns(sv.Sched.QueuedTurns, res.QueuedTurns)
		if !agentchat.QueuedTurnsEqual(sv.Sched.QueuedTurns, mergedQueue) {
			sv.Sched.QueuedTurns = mergedQueue
			changed = true
		}
		if !agentchat.PendingSystemEventsEqual(sv.Sched.PendingSystemEvents, res.PendingSystemEvents) {
			sv.Sched.PendingSystemEvents = agentchat.ClonePendingSystemEvents(res.PendingSystemEvents)
			changed = true
		}
	}
	if a.applyAgentHydratePromptSuggestion(sv, res, statusAuthoritative) {
		changed = true
		sv.CacheDirty = true
	}
	if len(res.AnsweredInputs) > 0 {
		if sv.Disclosures.AnsweredUserInputs == nil {
			sv.Disclosures.AnsweredUserInputs = make(map[string]AgentAnsweredUserInput, len(res.AnsweredInputs))
		}
		for _, rec := range res.AnsweredInputs {
			if rec.ID == "" {
				continue
			}
			at := time.UnixMilli(rec.AtMs)
			if rec.AtMs <= 0 {
				at = time.Time{}
			}
			if existing, ok := sv.Disclosures.AnsweredUserInputs[rec.ID]; ok && !existing.At.Before(at) {
				updated := false
				if existing.SessionID == "" && sessionID != "" {
					existing.SessionID = sessionID
					updated = true
				}
				if existing.TurnID == "" && rec.TurnID != "" {
					existing.TurnID = rec.TurnID
					updated = true
				}
				if existing.ItemID == "" && rec.ItemID != "" {
					existing.ItemID = rec.ItemID
					updated = true
				}
				if mergeOverlayMapInto(&existing.ExtensionOverlays, rec.ExtensionOverlays, fromDiskCache) {
					updated = true
				}
				if updated {
					sv.Disclosures.AnsweredUserInputs[rec.ID] = existing
					reqChanged = true
					changed = true
				}
				continue
			}
			ansCopy := make(map[string][]string, len(rec.Answers))
			for k, vals := range rec.Answers {
				ansCopy[k] = append([]string(nil), vals...)
			}
			qsCopy := make([]agentproto.PendingQuestion, len(rec.Questions))
			for i, q := range rec.Questions {
				qCopy := q
				if len(q.Options) > 0 {
					qCopy.Options = append([]agentproto.PendingQuestionOption(nil), q.Options...)
				}
				qsCopy[i] = qCopy
			}
			var existingOvs map[string]*agentproto.TurnItemOverlay
			if prev, ok := sv.Disclosures.AnsweredUserInputs[rec.ID]; ok {
				existingOvs = agentproto.CloneOverlayMap(prev.ExtensionOverlays)
			}
			mergeOverlayMapInto(&existingOvs, rec.ExtensionOverlays, fromDiskCache)
			sv.Disclosures.AnsweredUserInputs[rec.ID] = AgentAnsweredUserInput{
				SessionID:         sessionID,
				Questions:         qsCopy,
				Answers:           ansCopy,
				ExtensionOverlays: existingOvs,
				At:                at,
				TurnID:            rec.TurnID,
				ItemID:            rec.ItemID,
			}
			reqChanged = true
			changed = true
		}
	}
	if res.TokenUsage != nil {
		next := agentchat.MergeTokenUsageSpeed(sv.TokenUsage, res.TokenUsage)
		if !agentTokenUsageEqual(sv.TokenUsage, next) {
			sv.TokenUsage = next
			changed = true
		}
	}
	if a.SetAgentSessionPendingCounts(sessionID, len(sv.PendingRequests), agentchat.CountPendingApprovals(sv.PendingRequests)) {
		changed = true
	}
	if reqChanged {
		a.State.StatCaches.pendingReqSeq++
		sv.ContentSeq++
	}
	return changed
}

func (a *Controller) applyAgentRequestOpened(sv *SessionView, ev agentproto.SessionEvent) bool {
	if sv == nil || ev.Request == nil || ev.Request.ID == "" {
		return false
	}
	req := agentproto.ClonePendingRequest(*ev.Request)
	if req.SessionID == "" {
		req.SessionID = ev.SessionID
	}
	changed := false
	found := false
	for i := range sv.PendingRequests {
		if sv.PendingRequests[i].ID == req.ID {
			found = true
			mergeOverlayMapInto(&req.ExtensionOverlays, sv.PendingRequests[i].ExtensionOverlays, false)
			if !reflect.DeepEqual(sv.PendingRequests[i], req) {
				sv.PendingRequests[i] = req
				changed = true
			}
			break
		}
	}
	if !found {
		sv.PendingRequests = append(sv.PendingRequests, req)
		agentchat.SortPendingRequests(sv.PendingRequests)
		changed = true
	}
	if a.SetAgentSessionPendingCounts(ev.SessionID, len(sv.PendingRequests), agentchat.CountPendingApprovals(sv.PendingRequests)) {
		changed = true
	}
	if changed {
		a.State.StatCaches.pendingReqSeq++
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	return changed
}

func (a *Controller) applyAgentRequestResolved(sv *SessionView, ev agentproto.SessionEvent) bool {
	if sv == nil {
		return false
	}
	changed := false
	var (
		removedItemID string
		removedTurnID string
		removedKind   agentproto.PendingRequestKind
	)
	if ev.RequestID != "" {
		kept := sv.PendingRequests[:0]
		for _, r := range sv.PendingRequests {
			if r.ID == ev.RequestID {
				if removedItemID == "" {
					removedItemID = r.ItemID
				}
				if removedTurnID == "" {
					removedTurnID = r.TurnID
				}
				if removedKind == "" {
					removedKind = r.Kind
				}
				changed = true
				continue
			}
			kept = append(kept, r)
		}
		if len(kept) == 0 {
			sv.PendingRequests = nil
		} else {
			sv.PendingRequests = kept
		}
		if a.State.ReqInFlight != nil && a.State.ReqInFlight[ev.RequestID] {
			delete(a.State.ReqInFlight, ev.RequestID)
		}
	}

	wl := a.Host.EnsureLayout()
	for blockID, pv := range a.State.Panes {
		if pv == nil {
			continue
		}
		blk := wl.Blocks[blockID]
		sameSession := blk != nil && blk.SessionID == ev.SessionID
		if ev.RequestID != "" && pv.ReqDeck.ReqActiveID == ev.RequestID {
			pv.clearRequestDraft()
			changed = true
		} else if sameSession && pv.ReqDeck.reqSubmitting {
			pv.ReqDeck.reqSubmitting = false
			changed = true
		}
	}

	if ev.Outcome != "" || ev.HandlerAttribution != "" {
		itemID := ev.ItemID
		if itemID == "" {
			itemID = removedItemID
		}
		turnID := ev.TurnID
		if turnID == "" {
			turnID = removedTurnID
		}
		reqKind := ev.RequestKind
		if reqKind == "" {
			reqKind = removedKind
		}
		var target *AgentRenderItem
		switch {
		case reqKind == agentproto.PendingRequestMcpElicitation:
			// Elicitation requests use elicitationId as ItemID and may arrive during a turn
			// after earlier tool items settled; never match non-MCP or settled items.
			if turnID != "" {
				for i := len(sv.Items) - 1; i >= 0; i-- {
					it := sv.Items[i]
					if it.TurnID == turnID && !it.Completed && it.Kind == "mcp_tool" && it.ApprovalOutcome == "" {
						target = it
						break
					}
				}
			}
		case itemID != "":
			target = sv.LookupRenderItem(turnID, itemID)
			if target == nil {
				if sv.PendingItemApprovals == nil {
					sv.PendingItemApprovals = make(map[string]agentPendingItemApproval)
				}
				sv.PendingItemApprovals[itemID] = agentPendingItemApproval{
					Outcome:     ev.Outcome,
					Attribution: ev.HandlerAttribution,
				}
			}
		case turnID != "":
			for i := len(sv.Items) - 1; i >= 0; i-- {
				it := sv.Items[i]
				if it.TurnID != turnID || it.ApprovalOutcome != "" {
					continue
				}
				switch reqKind {
				case agentproto.PendingRequestCommandExecution:
					if it.Kind == "command" {
						target = it
					}
				case agentproto.PendingRequestFileChange:
					if it.Kind == "file_change" {
						target = it
					}
				case "":
					if it.Kind == "command" || it.Kind == "file_change" || it.Kind == "mcp_tool" {
						target = it
					}
				}
				if target != nil {
					break
				}
			}
		}
		if target != nil {
			if ev.Outcome != "" && target.ApprovalOutcome != ev.Outcome {
				target.ApprovalOutcome = ev.Outcome
				changed = true
			}
			if ev.HandlerAttribution != "" && target.HandlerAttribution != ev.HandlerAttribution {
				target.HandlerAttribution = ev.HandlerAttribution
				changed = true
			}
		}
	}

	if a.SetAgentSessionPendingCounts(ev.SessionID, len(sv.PendingRequests), agentchat.CountPendingApprovals(sv.PendingRequests)) {
		changed = true
	}
	if changed {
		a.State.StatCaches.pendingReqSeq++
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	return changed
}

func (a *Controller) applyAgentTokenUsageUpdated(sv *SessionView, ev agentproto.SessionEvent) bool {
	if sv == nil || ev.TokenUsage == nil {
		return false
	}
	backfilled := noteAgentClientTokenUsageForCompaction(sv, ev.TokenUsage)
	next := agentchat.MergeTokenUsageSpeed(sv.TokenUsage, ev.TokenUsage)
	if agentTokenUsageEqual(sv.TokenUsage, next) && !backfilled {
		return false
	}
	sv.TokenUsage = next
	if backfilled {
		sv.ContentSeq++
	}
	a.Host.InvalidateAllWindows()
	return true
}

func (a *Controller) applyAgentCompacted(sv *SessionView, ev agentproto.SessionEvent) bool {
	if sv == nil {
		return false
	}
	if ev.Status == "running" || ev.Status == "started" {
		noteAgentClientCompactionRequested(sv)
		if !sv.HasRunningCompactionItem() && !sv.Compacting {
			sv.Compacting = true
			a.Host.InvalidateAllWindows()
			return true
		}
		return false
	}
	changed := sv.Compacting
	sv.Compacting = false
	sv.CompactedAt = time.Now()
	for _, it := range sv.Items {
		if it.Kind != "compaction" || it.Completed {
			continue
		}
		// CompactSession emits a synthetic compacted ack with TurnID == "" when
		// Thread.CompactStart returns, which can race right after a turn-scoped
		// compaction item_started. Only complete turn-scoped items when TurnID matches.
		if (ev.TurnID != "" && (it.TurnID == ev.TurnID || it.TurnID == "")) || (ev.TurnID == "" && it.TurnID == "") {
			it.Completed = true
			it.Status = "completed"
			noteAgentClientCompactionCompleted(sv, it)
			changed = true
		}
	}
	if ev.Item != nil {
		var ri *AgentRenderItem
		if ev.Item.ID != "" {
			ri = sv.LookupRenderItem(ev.TurnID, ev.Item.ID)
		} else if ev.ItemID != "" {
			ri = sv.LookupRenderItem(ev.TurnID, ev.ItemID)
		}
		if ri == nil && len(sv.Items) > 0 {
			last := sv.Items[len(sv.Items)-1]
			if last != nil && last.Kind == "compaction" && (last.TurnID == ev.TurnID || last.TurnID == "" || ev.TurnID == "") {
				ri = last
			}
		}
		if ri == nil {
			id := ev.Item.ID
			if id == "" {
				id = ev.ItemID
			}
			if id == "" {
				a.State.LocalOptimistic++
				id = fmt.Sprintf("evt-item-%d", a.State.LocalOptimistic)
			}
			kind := ev.Item.Kind
			if kind == "" {
				kind = "compaction"
			}
			ri = &AgentRenderItem{
				ID:     id,
				TurnID: ev.TurnID,
				Kind:   kind,
			}
			_ = agentchat.ItemKey(ri)
			sv.Items = append(sv.Items, ri)
			sv.IndexRenderItem(ri)
		}
		copyTurnItemMeta(ri, ev.Item)
		ri.Completed = true
		ri.Status = "completed"
		sv.UpdatePendingBackgroundCommand(ri)
		noteAgentClientCompactionCompleted(sv, ri)
		changed = true
	}
	if changed || !sv.CompactedAt.IsZero() {
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	return true
}

func AgentUserMessageText(text string, sess agentproto.Session) string {
	restored := citation.RestoreInPrompt(agentproto.StripConversationContext(text, sess))
	return agentchat.NormalizeGoalUserPromptDisplay(restored)
}

func agentUserItemMatchesOptimisticText(optText, serverText string, overlays map[string]*agentproto.TurnItemOverlay, sess agentproto.Session) bool {
	optTrim := strings.TrimSpace(optText)
	srvTrim := strings.TrimSpace(serverText)
	if optTrim == "" || srvTrim == "" || optTrim == srvTrim {
		return true
	}
	if agentUserTextForOptimisticMatch(optTrim) == agentUserTextForOptimisticMatch(srvTrim) {
		return true
	}
	if overlays != nil {
		if ov := overlays[translationui.PluginID]; ov != nil && ov.Kind == "user_translation" {
			origClean := strings.TrimSpace(AgentUserMessageText(ov.OriginalText, sess))
			origRaw := strings.TrimSpace(ov.OriginalText)
			if (origClean != "" && optTrim == origClean) || (origRaw != "" && optTrim == origRaw) {
				return true
			}
		}
	}
	return false
}

func (a *Controller) ApplyAgentUserEventItem(sv *SessionView, ev agentproto.SessionEvent) bool {
	if sv == nil {
		return false
	}
	sess, _ := a.AgentFindSession(ev.SessionID)
	if ev.Text != "" {
		ev.Text = AgentUserMessageText(ev.Text, sess)
	}
	if ev.Item != nil && ev.Item.Text != "" {
		item := *ev.Item
		item.Text = AgentUserMessageText(item.Text, sess)
		ev.Item = &item
	}
	if ev.Text == "" && ev.Item != nil {
		ev.Text = ev.Item.Text
	}
	var itemOverlays map[string]*agentproto.TurnItemOverlay
	if ev.Item != nil {
		itemOverlays = ev.Item.ExtensionOverlays
		if ov := itemOverlays[translationui.PluginID]; ov != nil && ov.Kind == "user_translation" {
			origCopy := *ov
			origCopy.OriginalText = AgentUserMessageText(origCopy.OriginalText, sess)
			a.Host.Translation().RecordPendingUser(ev.SessionID, "", ev.Text, &origCopy, "")
		}
	}
	if ev.ItemID != "" {
		if existing := sv.LookupRenderItem(ev.TurnID, ev.ItemID); existing != nil {
			_ = agentchat.ItemKey(existing)
			if ev.TurnID != "" && existing.TurnID == "" {
				existing.TurnID = ev.TurnID
				sv.IndexRenderItem(existing)
			}
			if ev.Phase != "" {
				existing.Phase = ev.Phase
			}
			if ev.Text != "" {
				existing.Text = ev.Text
			}
			copyTurnItemMeta(existing, ev.Item)
			existing.Optimistic = false
			existing.Completed = true
			existing.Status = "completed"
			sv.UpdatePendingBackgroundCommand(existing)
			return true
		}
	}
	evTrim := strings.TrimSpace(ev.Text)
	evClientID := ""
	if ev.Item != nil {
		evClientID = ev.Item.ClientMessageID
	}
	for _, it := range sv.Items {
		if !it.Optimistic || it.Kind != "user" {
			continue
		}
		if agentchat.DifferentClientMessages(it.ClientMessageID, evClientID) {
			continue
		}
		sameMessage := agentchat.SameClientMessage(it.ClientMessageID, evClientID)
		if it.Phase == "steer" && ev.Phase != "" && ev.Phase != "steer" {
			continue
		}
		if it.Phase == "" && ev.Phase == "steer" {
			continue
		}
		itTrim := strings.TrimSpace(it.Text)
		goalFlagMatch := strings.HasPrefix(strings.ToLower(itTrim), "/goal ") && strings.HasPrefix(strings.ToLower(evTrim), "/goal ")
		sameTurnRootUser := it.Phase != "steer" && ev.Phase != "steer" && ev.TurnID != "" && it.TurnID == ev.TurnID
		textMatched := agentUserItemMatchesOptimisticText(itTrim, evTrim, itemOverlays, sess)
		if !sameMessage && evTrim != "" && itTrim != "" && !textMatched && !goalFlagMatch && !sameTurnRootUser {
			continue
		}
		if !sameMessage && !((ev.TurnID != "" && it.TurnID == ev.TurnID) || it.TurnID == "" || (evTrim != "" && textMatched) || goalFlagMatch) {
			continue
		}
		_ = agentchat.ItemKey(it)
		prevOptText := it.Text
		oldTurnID, oldID := it.TurnID, it.ID
		if ev.TurnID != "" {
			it.TurnID = ev.TurnID
		}
		if ev.ItemID != "" && ev.ItemID != oldID {
			sv.UnindexRenderItemID(oldTurnID, oldID)
			it.ID = ev.ItemID
		}
		sv.IndexRenderItem(it)
		if ev.Phase != "" {
			it.Phase = ev.Phase
		}
		if ev.Text != "" && !goalFlagMatch {
			it.Text = ev.Text
		}
		copyTurnItemMeta(it, ev.Item)
		if sameTurnRootUser && !textMatched && !goalFlagMatch && itTrim != "" && evTrim != "" &&
			(it.ExtensionOverlays == nil || it.ExtensionOverlays[translationui.PluginID] == nil) &&
			a.Host.Translation().PrefsForSession(ev.SessionID).Enabled {
			if it.ExtensionOverlays == nil {
				it.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
			}
			it.ExtensionOverlays[translationui.PluginID] = &agentproto.TurnItemOverlay{
				PluginID:     translationui.PluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: prevOptText,
				Translated:   ev.Text,
			}
		}
		it.Optimistic = false
		it.Completed = true
		it.Status = "completed"
		return true
	}
	if ev.Phase != "steer" && ev.TurnID != "" {
		firstNonUserIdx := -1
		hasTurnItem := false
		for i, it := range sv.Items {
			if it.TurnID != ev.TurnID {
				continue
			}
			hasTurnItem = true
			if it.Kind == "user" && it.Phase != "steer" && !agentchat.DifferentClientMessages(it.ClientMessageID, evClientID) &&
				(agentchat.SameClientMessage(it.ClientMessageID, evClientID) || (evTrim != "" && agentUserItemMatchesOptimisticText(it.Text, evTrim, itemOverlays, sess))) {
				if ev.Text != "" {
					it.Text = ev.Text
				}
				copyTurnItemMeta(it, ev.Item)
				it.Optimistic = false
				it.Completed = true
				it.Status = "completed"
				sv.ContentSeq++
				return true
			}
			if firstNonUserIdx < 0 && (it.Kind != "user" || it.Phase == "steer") {
				firstNonUserIdx = i
			}
		}
		if hasTurnItem {
			if firstNonUserIdx < 0 {
				firstNonUserIdx = len(sv.Items)
			}
			ri := &AgentRenderItem{
				ID:        kit.FirstNonEmptyString(ev.ItemID, "user-"+ev.TurnID),
				TurnID:    ev.TurnID,
				Kind:      "user",
				Phase:     ev.Phase,
				Text:      ev.Text,
				Completed: true,
				Status:    "completed",
			}
			copyTurnItemMeta(ri, ev.Item)
			sv.Items = append(sv.Items, nil)
			copy(sv.Items[firstNonUserIdx+1:], sv.Items[firstNonUserIdx:])
			sv.Items[firstNonUserIdx] = ri
			sv.IndexRenderItem(ri)
			sv.ContentSeq++
			return true
		}
	}
	return false
}

// agentMergeTypedSkills extracts inline $skill, $plugin:skill, and $plugin tokens
// (such as $slides or $slides:outline) typed directly in prompt and merges them
// into selected without duplicating already-attached skill chips.
func AgentMergeTypedSkills(prompt string, catalog []agentproto.SkillMeta, selected []agentproto.SkillInput) []agentproto.SkillInput {
	out := agentchat.CloneSkills(selected)
	if len(catalog) == 0 || !strings.ContainsRune(prompt, '$') {
		return out
	}
	tokens := agentchat.ScanSkillTokens(prompt, catalog)
	if len(tokens) == 0 {
		return out
	}
	seen := make(map[string]bool, len(out))
	for _, sk := range out {
		key := strings.ToLower(strings.TrimSpace(sk.Name)) + "\x00" + filepath.Clean(strings.TrimSpace(sk.Path))
		seen[key] = true
	}
	for _, tok := range tokens {
		name := strings.TrimSpace(tok.Name)
		pth := strings.TrimSpace(tok.Path)
		if name == "" && pth == "" {
			continue
		}
		cleanPath := ""
		if pth != "" {
			cleanPath = filepath.Clean(pth)
		}
		key := strings.ToLower(name) + "\x00" + cleanPath
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, agentproto.SkillInput{
			Name: name,
			Path: cleanPath,
		})
	}
	return out
}

func (a *Controller) AgentResolveSubmissionSkills(blk *kit.UIBlock, pv *PaneView, prompt string, selected []agentproto.SkillInput) []agentproto.SkillInput {
	out := agentchat.CloneSkills(selected)
	if a == nil || blk == nil || !strings.ContainsRune(prompt, '$') {
		return out
	}
	proj, ok := a.AgentPaneProject(blk)
	if !ok || proj.ID == "" {
		return out
	}
	catalog := a.agentEnsureSkillsLoadedForEngine(proj.ID, a.effectivePaneEngine(blk, pv), false)
	return AgentMergeTypedSkills(prompt, catalog, out)
}

func (a *Controller) agentIsSkillsLoading(projectID, engine string) bool {
	if a == nil || projectID == "" || a.State.StatCaches.SkillsLoading == nil {
		return false
	}
	normEngine := strings.TrimSpace(engine)
	if normEngine != "" {
		normEngine = agentproto.NormalizeEngine(normEngine)
	}
	cacheKey := projectID
	if normEngine != "" {
		cacheKey = projectID + "\x00" + normEngine
	}
	return a.State.StatCaches.SkillsLoading[cacheKey]
}

// AgentMergeTypedFileMentions adds @relative/path tokens that resolve to real
// files in the project. The composer popup already records the files a user
// picks, but typing a complete path is equally explicit and must reach the
// provider as a mention input on submission.
func AgentMergeTypedFileMentions(prompt, projectRoot string, mentions []agentproto.MentionInput) []agentproto.MentionInput {
	out := agentchat.CloneMentions(mentions)
	if projectRoot == "" || !strings.ContainsRune(prompt, '@') {
		return out
	}
	seen := make(map[string]struct{}, len(out))
	for _, m := range out {
		if m.Path != "" {
			seen[filepath.Clean(m.Path)] = struct{}{}
		}
	}
	for _, tok := range agentScanInlineMentionTokens(prompt, projectRoot, nil, kit.FileExistsOnDisk) {
		cleanPath := filepath.Clean(tok.Mention.Path)
		if cleanPath == "" {
			continue
		}
		if _, exists := seen[cleanPath]; !exists {
			out = append(out, tok.Mention)
			seen[cleanPath] = struct{}{}
		}
	}
	return out
}

type agentInlineMentionToken struct {
	Start    int
	End      int
	Mention  agentproto.MentionInput
	MatchIdx int
}

// agentScanInlineMentionTokens finds @mention tokens in text (at rune offsets)
// that either match an explicit mention in mentions or resolve to an existing
// project file via fileExists.
func agentScanInlineMentionTokens(
	text, projectRoot string, mentions []agentproto.MentionInput, fileExists func(string) bool,
) []agentInlineMentionToken {
	if text == "" || !strings.ContainsRune(text, '@') {
		return nil
	}
	type cand struct {
		runes   []rune
		idx     int
		mention agentproto.MentionInput
		runeLen int
	}
	var cands []cand
	for idx, m := range mentions {
		seen := make(map[string]bool, 3)
		addCand := func(raw string) {
			raw = strings.TrimPrefix(strings.TrimSpace(raw), "@")
			if raw == "" || seen[raw] {
				return
			}
			seen[raw] = true
			rs := []rune(raw)
			cands = append(cands, cand{runes: rs, idx: idx, mention: m, runeLen: len(rs)})
		}
		addCand(m.Name)
		addCand(m.Path)
		if projectRoot != "" && m.Path != "" && !strings.Contains(m.Path, "://") {
			if rel := kit.RelPath(projectRoot, m.Path); rel != "" {
				addCand(filepath.ToSlash(rel))
			}
		}
	}
	// Prefer longer explicit mention names so a prefix never shadows a full path.
	for i := 1; i < len(cands); i++ {
		for j := i; j > 0 && cands[j].runeLen > cands[j-1].runeLen; j-- {
			cands[j], cands[j-1] = cands[j-1], cands[j]
		}
	}

	runes := []rune(text)
	var out []agentInlineMentionToken
	for i := 0; i < len(runes); i++ {
		if runes[i] != '@' || (i > 0 && !agentTypedMentionBoundary(runes[i-1])) {
			continue
		}
		matched := false
		for _, c := range cands {
			end := i + 1 + c.runeLen
			if end > len(runes) || !agentRunesEqual(runes[i+1:end], c.runes) {
				continue
			}
			if !agentMentionTokenEndBoundary(runes, end) {
				continue
			}
			out = append(out, agentInlineMentionToken{
				Start:    i,
				End:      end,
				Mention:  c.mention,
				MatchIdx: c.idx,
			})
			i = end - 1
			matched = true
			break
		}
		if matched || projectRoot == "" || fileExists == nil {
			continue
		}
		end := i + 1
		for end < len(runes) && !unicode.IsSpace(runes[end]) && !agentTypedMentionDelimiter(runes[end]) {
			end++
		}
		if end == i+1 {
			continue
		}
		rawRunes := runes[i+1 : end]
		raw := strings.TrimSpace(string(rawRunes))
		trimmed := strings.TrimRightFunc(raw, func(r rune) bool {
			return strings.ContainsRune(".,;:!?，。；：、!?)]}）】》」』\"'", r)
		})
		for ci, candidate := range []string{raw, trimmed} {
			if candidate == "" || (ci == 1 && candidate == raw) {
				continue
			}
			target, ok := kit.ParseFilePreviewTargetWithExists(candidate, projectRoot, fileExists)
			if !ok || !fileExists(target.Path) {
				continue
			}
			tokEnd := end
			if ci == 1 {
				tokEnd = i + 1 + len([]rune(candidate))
			}
			out = append(out, agentInlineMentionToken{
				Start: i,
				End:   tokEnd,
				Mention: agentproto.MentionInput{
					Name: filepath.ToSlash(candidate),
					Path: filepath.Clean(target.Path),
				},
				MatchIdx: -1,
			})
			i = tokEnd - 1
			break
		}
	}
	return out
}

func agentRunesEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func agentTypedMentionBoundary(r rune) bool {
	return unicode.IsSpace(r) ||
		unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
		strings.ContainsRune("([{（【《「『\"'，。；：、！？", r)
}

func agentTypedMentionDelimiter(r rune) bool {
	return strings.ContainsRune("，。；：、,;!?", r)
}

func agentMentionTokenEndBoundary(runes []rune, end int) bool {
	if end >= len(runes) {
		return true
	}
	r := runes[end]
	if unicode.IsSpace(r) {
		return true
	}
	if r == '.' || r == ':' {
		if end+1 < len(runes) && (unicode.IsLetter(runes[end+1]) || unicode.IsDigit(runes[end+1]) || runes[end+1] == '/' || runes[end+1] == '_') {
			return false
		}
		return true
	}
	return strings.ContainsRune(",;!?，。；：、!?)]}）】》」』\"'", r)
}

func (a *Controller) AgentResolvePaneTurnOptions(blk *kit.UIBlock, pv *PaneView) (model, effort, sandbox, serviceTier string) {
	var sess agentproto.Session
	var hasSession bool
	if blk != nil && blk.SessionID != "" {
		sess, hasSession = a.AgentFindSession(blk.SessionID)
	} else if blk != nil {
		if draftSess, ok := a.Host.Companion().DraftSideChatPreviewSession(blk.ID); ok {
			sess, hasSession = draftSess, true
		}
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	baseSelection := sess.EffectiveUserSelection()
	// A bot chat runs on the bot's settings; the composer has no pickers.
	if hasSession && sess.IsBotChat() {
		sandbox = agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
		if sandbox == "" {
			sandbox = agentproto.RuntimeModeFullAccess
		}
		return baseSelection.Model, baseSelection.Effort, sandbox, baseSelection.ServiceTier
	}
	sameEngine := !hasSession || effEngine == agentproto.EngineForProfile(baseSelection)
	if pv != nil {
		model = pv.PickerUI.ModelOverride
		effort = pv.PickerUI.EffortOverride
		sandbox = pv.PickerUI.SandboxOverride
	}
	if model == "" && hasSession && sameEngine {
		model = baseSelection.Model
	}
	if effort == "" && hasSession && sameEngine {
		effort = baseSelection.Effort
	}
	if sandbox == "" {
		if hasSession && sess.RuntimeMode != "" {
			sandbox = agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			sandbox = agentproto.RuntimeModeFullAccess
		}
	}
	if pv != nil {
		sid := a.Host.BlockWorkspaceServerID(blk)
		if sid == gateway.LocalServerID && hasSession && sess.ProjectID != "" {
			sid, _ = kit.SplitServerEntityID(sess.ProjectID)
		} else if sid == gateway.LocalServerID {
			if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
				sid, _ = kit.SplitServerEntityID(proj.ID)
			}
		}
		if a.Host.ProviderCapabilitiesForServer(sid, effEngine).SupportsFastMode {
			if a.AgentPaneFastMode(pv) && a.Host.ModelSupportsFastForEngine(sid, effEngine, model) {
				serviceTier = "fast"
			} else {
				serviceTier = "default"
			}
		}
	}
	return model, effort, sandbox, serviceTier
}
