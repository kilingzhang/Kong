package main

import (
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"kong/internal/agentsvc"
)

func (a *app) agentOpenExternalURL(rawURL string) bool {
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
	if a != nil && a.winLifecycle.runtimeReady {
		go func(target string) {
			_ = mygo.Shell.OpenExternal(target)
		}(dest)
	}
	return true
}

func countPendingApprovals(reqs []agentsvc.PendingRequest) int {
	approvals := 0
	for _, r := range reqs {
		if r.Kind != agentsvc.PendingRequestUserInput {
			approvals++
		}
	}
	return approvals
}

func (a *app) setAgentSessionPendingCounts(sessionID string, total, approvals int) bool {
	return a.mutateAgentIndexSession(sessionID, func(s *agentsvc.Session) bool {
		if s.PendingCount == total && s.PendingApprovalCount == approvals {
			return false
		}
		s.PendingCount = total
		s.PendingApprovalCount = approvals
		return true
	})
}

func (a *app) applyAgentAttachResult(sessionID string, res agentsvc.HydrateResult) bool {
	return a.applyAgentAttachResultWithOptions(sessionID, res, false)
}

func (a *app) applyAgentAttachResultWithOptions(sessionID string, res agentsvc.HydrateResult, fromDiskCache bool) bool {
	if sessionID == "" {
		return false
	}
	sv := a.agent.ensureSessionView(sessionID)
	if !fromDiskCache {
		sv.hydration.diskCacheOnly = false
	}
	changed := false
	reqChanged := false
	statusAuthoritative := res.LastSeq == 0 || sv.lastSeq <= res.LastSeq
	if res.LastSeq > sv.lastSeq {
		sv.lastSeq = res.LastSeq
	}
	if statusAuthoritative {
		if res.ActiveTurnID != "" || res.Replayed ||
			res.Session.BackgroundTaskCount > 0 || res.Session.BackgroundWakeupPending ||
			(res.Session.Status != "" && res.Session.Status != "running") {
			if sv.activeTurnID != res.ActiveTurnID {
				sv.activeTurnID = res.ActiveTurnID
				changed = true
			}
		}
		if res.Session.Status != "" {
			if sv.status != res.Session.Status {
				changed = true
			}
			sv.status = res.Session.Status
			if res.Session.Status != "running" {
				sv.compacting = false
				if finalizeAgentStaleTurnItemsForSession(sv, res.Session) {
					changed = true
				}
			}
			if !fromDiskCache && a.reconcileAgentSessionRuntimeStatus(sessionID, res.Session) {
				changed = true
			}
		}
		if res.TurnDiff != "" && sv.turnDiff != res.TurnDiff {
			sv.turnDiff = res.TurnDiff
			a.syncTurnDiffPreviewPanes(sessionID, res.TurnDiff)
			changed = true
		}
		nextGoal := cloneThreadGoal(res.Goal)
		if nextGoal == nil && res.Session.Schedulers.Goal != nil {
			nextGoal = res.Session.Schedulers.Goal.Clone()
		}
		if (nextGoal != nil || (!fromDiskCache && res.Replayed)) && !reflect.DeepEqual(sv.goal, nextGoal) {
			sv.goal = nextGoal
			changed = true
		}
		if (len(res.Warnings) > 0 || (!fromDiskCache && res.Replayed)) && !slices.Equal(sv.warnings, res.Warnings) {
			sv.warnings = slices.Clone(res.Warnings)
			changed = true
		}
		if (res.ModelReroute != "" || (!fromDiskCache && res.Replayed)) && sv.modelReroute != res.ModelReroute {
			sv.modelReroute = res.ModelReroute
			changed = true
		}
		if !agentPendingRequestsEqual(sv.pendingRequests, res.PendingRequests) {
			sv.pendingRequests = cloneAgentPendingRequests(res.PendingRequests)
			reqChanged = true
			changed = true
		}
		mergedQueue := mergeServerQueuedTurns(sv.schedUI.queuedTurns, res.QueuedTurns)
		if !agentQueuedTurnsEqual(sv.schedUI.queuedTurns, mergedQueue) {
			sv.schedUI.queuedTurns = mergedQueue
			changed = true
		}
	}
	if a.applyAgentHydratePromptSuggestion(sv, res, statusAuthoritative) {
		changed = true
		sv.cacheDirty = true
	}
	if len(res.AnsweredInputs) > 0 {
		if sv.disclosures.answeredUserInputs == nil {
			sv.disclosures.answeredUserInputs = make(map[string]agentAnsweredUserInput, len(res.AnsweredInputs))
		}
		for _, rec := range res.AnsweredInputs {
			if rec.ID == "" {
				continue
			}
			at := time.UnixMilli(rec.AtMs)
			if rec.AtMs <= 0 {
				at = time.Time{}
			}
			if existing, ok := sv.disclosures.answeredUserInputs[rec.ID]; ok && !existing.At.Before(at) {
				if existing.TurnID == "" && rec.TurnID != "" {
					existing.TurnID = rec.TurnID
					sv.disclosures.answeredUserInputs[rec.ID] = existing
					reqChanged = true
					changed = true
				}
				continue
			}
			ansCopy := make(map[string][]string, len(rec.Answers))
			for k, vals := range rec.Answers {
				ansCopy[k] = append([]string(nil), vals...)
			}
			qsCopy := make([]agentsvc.PendingQuestion, len(rec.Questions))
			for i, q := range rec.Questions {
				qCopy := q
				if len(q.Options) > 0 {
					qCopy.Options = append([]agentsvc.PendingQuestionOption(nil), q.Options...)
				}
				qsCopy[i] = qCopy
			}
			sv.disclosures.answeredUserInputs[rec.ID] = agentAnsweredUserInput{
				Questions: qsCopy,
				Answers:   ansCopy,
				At:        at,
				TurnID:    rec.TurnID,
			}
			reqChanged = true
			changed = true
		}
	}
	if res.TokenUsage != nil {
		next := mergeAgentTokenUsageSpeed(sv.tokenUsage, res.TokenUsage)
		if !agentTokenUsageEqual(sv.tokenUsage, next) {
			sv.tokenUsage = next
			changed = true
		}
	}
	if a.setAgentSessionPendingCounts(sessionID, len(sv.pendingRequests), countPendingApprovals(sv.pendingRequests)) {
		changed = true
	}
	if reqChanged {
		sv.contentSeq++
	}
	return changed
}

func sortAgentPendingRequests(reqs []agentsvc.PendingRequest) {
	sort.SliceStable(reqs, func(i, j int) bool {
		if reqs[i].CreatedAt != reqs[j].CreatedAt {
			return reqs[i].CreatedAt < reqs[j].CreatedAt
		}
		return reqs[i].ID < reqs[j].ID
	})
}

func (a *app) applyAgentRequestOpened(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil || ev.Request == nil || ev.Request.ID == "" {
		return false
	}
	req := cloneAgentPendingRequest(*ev.Request)
	if req.SessionID == "" {
		req.SessionID = ev.SessionID
	}
	changed := false
	found := false
	for i := range sv.pendingRequests {
		if sv.pendingRequests[i].ID == req.ID {
			found = true
			if !reflect.DeepEqual(sv.pendingRequests[i], req) {
				sv.pendingRequests[i] = req
				changed = true
			}
			break
		}
	}
	if !found {
		sv.pendingRequests = append(sv.pendingRequests, req)
		sortAgentPendingRequests(sv.pendingRequests)
		changed = true
	}
	if a.setAgentSessionPendingCounts(ev.SessionID, len(sv.pendingRequests), countPendingApprovals(sv.pendingRequests)) {
		changed = true
	}
	if changed {
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	return changed
}

func (a *app) applyAgentRequestResolved(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil {
		return false
	}
	changed := false
	var (
		removedItemID string
		removedTurnID string
		removedKind   agentsvc.PendingRequestKind
	)
	if ev.RequestID != "" {
		kept := sv.pendingRequests[:0]
		for _, r := range sv.pendingRequests {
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
			sv.pendingRequests = nil
		} else {
			sv.pendingRequests = kept
		}
		if a.agent.reqInFlight != nil && a.agent.reqInFlight[ev.RequestID] {
			delete(a.agent.reqInFlight, ev.RequestID)
		}
	}

	wl := a.ensureLayout()
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		blk := wl.Blocks[blockID]
		sameSession := blk != nil && blk.SessionID == ev.SessionID
		if ev.RequestID != "" && pv.reqDeck.reqActiveID == ev.RequestID {
			pv.clearRequestDraft()
			changed = true
		} else if sameSession && pv.reqDeck.reqSubmitting {
			pv.reqDeck.reqSubmitting = false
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
		var target *agentRenderItem
		switch {
		case reqKind == agentsvc.PendingRequestMcpElicitation:
			// Elicitation requests use elicitationId as ItemID and may arrive during a turn
			// after earlier tool items settled; never match non-MCP or settled items.
			if turnID != "" {
				for i := len(sv.items) - 1; i >= 0; i-- {
					it := sv.items[i]
					if it.TurnID == turnID && !it.Completed && it.Kind == "mcp_tool" && it.ApprovalOutcome == "" {
						target = it
						break
					}
				}
			}
		case itemID != "":
			target = sv.lookupRenderItem(turnID, itemID)
			if target == nil {
				if sv.pendingItemApprovals == nil {
					sv.pendingItemApprovals = make(map[string]agentPendingItemApproval)
				}
				sv.pendingItemApprovals[itemID] = agentPendingItemApproval{
					outcome:     ev.Outcome,
					attribution: ev.HandlerAttribution,
				}
			}
		case turnID != "":
			for i := len(sv.items) - 1; i >= 0; i-- {
				it := sv.items[i]
				if it.TurnID != turnID || it.ApprovalOutcome != "" {
					continue
				}
				switch reqKind {
				case agentsvc.PendingRequestCommandExecution:
					if it.Kind == "command" {
						target = it
					}
				case agentsvc.PendingRequestFileChange:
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

	if a.setAgentSessionPendingCounts(ev.SessionID, len(sv.pendingRequests), countPendingApprovals(sv.pendingRequests)) {
		changed = true
	}
	if changed {
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	return changed
}

func (a *app) applyAgentTokenUsageUpdated(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil || ev.TokenUsage == nil {
		return false
	}
	backfilled := noteAgentClientTokenUsageForCompaction(sv, ev.TokenUsage)
	next := mergeAgentTokenUsageSpeed(sv.tokenUsage, ev.TokenUsage)
	if agentTokenUsageEqual(sv.tokenUsage, next) && !backfilled {
		return false
	}
	sv.tokenUsage = next
	if backfilled {
		sv.contentSeq++
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) applyAgentCompacted(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil {
		return false
	}
	if ev.Status == "running" || ev.Status == "started" {
		noteAgentClientCompactionRequested(sv)
		if !sv.hasRunningCompactionItem() && !sv.compacting {
			sv.compacting = true
			a.invalidateAllWindows()
			return true
		}
		return false
	}
	changed := sv.compacting
	sv.compacting = false
	sv.compactedAt = time.Now()
	for _, it := range sv.items {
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
		var ri *agentRenderItem
		if ev.Item.ID != "" {
			ri = sv.lookupRenderItem(ev.TurnID, ev.Item.ID)
		} else if ev.ItemID != "" {
			ri = sv.lookupRenderItem(ev.TurnID, ev.ItemID)
		}
		if ri == nil && len(sv.items) > 0 {
			last := sv.items[len(sv.items)-1]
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
				a.agent.localOptimistic++
				id = fmt.Sprintf("evt-item-%d", a.agent.localOptimistic)
			}
			kind := ev.Item.Kind
			if kind == "" {
				kind = "compaction"
			}
			ri = &agentRenderItem{
				ID:     id,
				TurnID: ev.TurnID,
				Kind:   kind,
			}
			_ = agentItemKey(ri)
			sv.items = append(sv.items, ri)
			sv.indexRenderItem(ri)
		}
		copyTurnItemMeta(ri, ev.Item)
		ri.Completed = true
		ri.Status = "completed"
		noteAgentClientCompactionCompleted(sv, ri)
		changed = true
	}
	if changed || !sv.compactedAt.IsZero() {
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	return true
}

func agentUserMessageText(text string, sess agentsvc.Session) string {
	restored := restoreAssistantCitationsInPrompt(agentsvc.StripConversationContext(text, sess))
	return normalizeGoalUserPromptDisplay(restored)
}

// normalizeGoalUserPromptDisplay converts the server-expanded /goal start prompt
// back into the user's concise "/goal <objective>" form so both live reconciliation
// and post-restart history hydration render cleanly without leaking internal prompts.
func normalizeGoalUserPromptDisplay(text string) string {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range []string{
		"Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified:",
		"This thread's goal is already set. Do not call create_goal. Start working on it now:",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			obj := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			if obj != "" {
				return "/goal " + obj
			}
		}
	}
	return text
}

func assistantCitationProviderForm(text string) bool {
	return strings.Contains(text, "<"+assistantCitationProviderTag+">")
}

// codexPreferIncomingUserText keeps the restored composer form over the
// provider's longer wire form. Length alone would otherwise preserve the
// expanded <assistant_citations> payload through hydrate and reconciliation.
func agentPreferIncomingUserText(cur, incoming string) bool {
	curProvider := assistantCitationProviderForm(cur)
	incomingProvider := assistantCitationProviderForm(incoming)
	if curProvider != incomingProvider {
		return !incomingProvider
	}
	return agentShouldPreferIncomingText(cur, incoming)
}

func agentUserItemMatchesOptimisticText(optText, serverText string, overlays map[string]*agentsvc.TurnItemOverlay, sess agentsvc.Session) bool {
	optTrim := strings.TrimSpace(optText)
	srvTrim := strings.TrimSpace(serverText)
	if optTrim == "" || srvTrim == "" || optTrim == srvTrim {
		return true
	}
	if overlays != nil {
		if ov := overlays[translationPluginID]; ov != nil && ov.Kind == "user_translation" {
			origClean := strings.TrimSpace(agentUserMessageText(ov.OriginalText, sess))
			origRaw := strings.TrimSpace(ov.OriginalText)
			if (origClean != "" && optTrim == origClean) || (origRaw != "" && optTrim == origRaw) {
				return true
			}
		}
	}
	return false
}

func (a *app) applyAgentUserEventItem(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil {
		return false
	}
	sess, _ := a.agentFindSession(ev.SessionID)
	if ev.Text != "" {
		ev.Text = agentUserMessageText(ev.Text, sess)
	}
	if ev.Item != nil && ev.Item.Text != "" {
		item := *ev.Item
		item.Text = agentUserMessageText(item.Text, sess)
		ev.Item = &item
	}
	if ev.Text == "" && ev.Item != nil {
		ev.Text = ev.Item.Text
	}
	var itemOverlays map[string]*agentsvc.TurnItemOverlay
	if ev.Item != nil {
		itemOverlays = ev.Item.ExtensionOverlays
		if ov := itemOverlays[translationPluginID]; ov != nil && ov.Kind == "user_translation" {
			origCopy := *ov
			origCopy.OriginalText = agentUserMessageText(origCopy.OriginalText, sess)
			a.recordPendingUserTranslation(ev.SessionID, "", ev.Text, &origCopy, "")
		}
	}
	if ev.ItemID != "" {
		if existing := sv.lookupRenderItem(ev.TurnID, ev.ItemID); existing != nil {
			_ = agentItemKey(existing)
			if ev.TurnID != "" && existing.TurnID == "" {
				existing.TurnID = ev.TurnID
				sv.indexRenderItem(existing)
			}
			if ev.Phase != "" {
				existing.Phase = ev.Phase
			}
			if ev.Text != "" {
				existing.Text = ev.Text
			}
			copyTurnItemMeta(existing, ev.Item)
			existing.optimistic = false
			existing.Completed = true
			existing.Status = "completed"
			return true
		}
	}
	evTrim := strings.TrimSpace(ev.Text)
	for _, it := range sv.items {
		if !it.optimistic || it.Kind != "user" {
			continue
		}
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
		if evTrim != "" && itTrim != "" && !textMatched && !goalFlagMatch && !sameTurnRootUser {
			continue
		}
		if !((ev.TurnID != "" && it.TurnID == ev.TurnID) || it.TurnID == "" || (evTrim != "" && textMatched) || goalFlagMatch) {
			continue
		}
		_ = agentItemKey(it)
		prevOptText := it.Text
		oldTurnID, oldID := it.TurnID, it.ID
		if ev.TurnID != "" {
			it.TurnID = ev.TurnID
		}
		if ev.ItemID != "" && ev.ItemID != oldID {
			sv.unindexRenderItemID(oldTurnID, oldID)
			it.ID = ev.ItemID
		}
		sv.indexRenderItem(it)
		if ev.Phase != "" {
			it.Phase = ev.Phase
		}
		if ev.Text != "" && !goalFlagMatch {
			it.Text = ev.Text
		}
		copyTurnItemMeta(it, ev.Item)
		if sameTurnRootUser && !textMatched && !goalFlagMatch && itTrim != "" && evTrim != "" &&
			(it.ExtensionOverlays == nil || it.ExtensionOverlays[translationPluginID] == nil) &&
			a.prefs.Translation.Enabled {
			if it.ExtensionOverlays == nil {
				it.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
			}
			it.ExtensionOverlays[translationPluginID] = &agentsvc.TurnItemOverlay{
				PluginID:     translationPluginID,
				Kind:         "user_translation",
				Status:       "ready",
				OriginalText: prevOptText,
				Translated:   ev.Text,
			}
		}
		it.optimistic = false
		it.Completed = true
		it.Status = "completed"
		return true
	}
	if ev.Phase != "steer" && ev.TurnID != "" {
		firstNonUserIdx := -1
		hasTurnItem := false
		for i, it := range sv.items {
			if it.TurnID != ev.TurnID {
				continue
			}
			hasTurnItem = true
			if it.Kind == "user" && it.Phase != "steer" && evTrim != "" && agentUserItemMatchesOptimisticText(it.Text, evTrim, itemOverlays, sess) {
				if ev.Text != "" {
					it.Text = ev.Text
				}
				copyTurnItemMeta(it, ev.Item)
				it.optimistic = false
				it.Completed = true
				it.Status = "completed"
				sv.contentSeq++
				return true
			}
			if firstNonUserIdx < 0 && (it.Kind != "user" || it.Phase == "steer") {
				firstNonUserIdx = i
			}
		}
		if hasTurnItem {
			if firstNonUserIdx < 0 {
				firstNonUserIdx = len(sv.items)
			}
			ri := &agentRenderItem{
				ID:        firstNonEmptyString(ev.ItemID, "user-"+ev.TurnID),
				TurnID:    ev.TurnID,
				Kind:      "user",
				Phase:     ev.Phase,
				Text:      ev.Text,
				Completed: true,
				Status:    "completed",
			}
			copyTurnItemMeta(ri, ev.Item)
			sv.items = append(sv.items, nil)
			copy(sv.items[firstNonUserIdx+1:], sv.items[firstNonUserIdx:])
			sv.items[firstNonUserIdx] = ri
			sv.indexRenderItem(ri)
			sv.contentSeq++
			return true
		}
	}
	return false
}

func agentPruneMentions(prompt string, mentions []agentsvc.MentionInput) []agentsvc.MentionInput {
	if len(mentions) == 0 {
		return nil
	}
	promptEmpty := strings.TrimSpace(prompt) == ""
	out := make([]agentsvc.MentionInput, 0, len(mentions))
	seen := make(map[string]struct{}, len(mentions))
	for _, m := range mentions {
		name := strings.TrimSpace(m.Name)
		mpath := strings.TrimSpace(m.Path)
		if name == "" && mpath == "" {
			continue
		}
		matched := promptEmpty ||
			(mpath != "" && strings.Contains(prompt, "@"+mpath)) ||
			(name != "" && strings.Contains(prompt, "@"+name))
		if !matched {
			continue
		}
		key := mpath + "\x00" + name
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, agentsvc.MentionInput{Name: name, Path: mpath})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// agentMergeTypedSkills extracts inline $skill, $plugin:skill, and $plugin tokens
// (such as $artideck or $artideck:artifacts) typed directly in prompt and merges them
// into selected without duplicating already-attached skill chips.
func agentMergeTypedSkills(prompt string, catalog []agentsvc.SkillMeta, selected []agentsvc.SkillInput) []agentsvc.SkillInput {
	out := cloneAgentSkills(selected)
	if len(catalog) == 0 || !strings.ContainsRune(prompt, '$') {
		return out
	}
	tokens := agentScanSkillTokens(prompt, catalog)
	if len(tokens) == 0 {
		return out
	}
	seen := make(map[string]bool, len(out))
	for _, sk := range out {
		key := strings.ToLower(strings.TrimSpace(sk.Name)) + "\x00" + filepath.Clean(strings.TrimSpace(sk.Path))
		seen[key] = true
	}
	for _, tok := range tokens {
		name := strings.TrimSpace(tok.name)
		pth := strings.TrimSpace(tok.path)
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
		out = append(out, agentsvc.SkillInput{
			Name: name,
			Path: cleanPath,
		})
	}
	return out
}

func (a *app) agentResolveSubmissionSkills(blk *UIBlock, pv *agentPaneView, prompt string, selected []agentsvc.SkillInput) []agentsvc.SkillInput {
	out := cloneAgentSkills(selected)
	if a == nil || blk == nil || !strings.ContainsRune(prompt, '$') {
		return out
	}
	proj, ok := a.agentPaneProject(blk)
	if !ok || proj.ID == "" {
		return out
	}
	catalog := a.agentEnsureSkillsLoadedForEngine(proj.ID, a.effectivePaneEngine(blk, pv), false)
	return agentMergeTypedSkills(prompt, catalog, out)
}

func (a *app) agentIsSkillsLoading(projectID, engine string) bool {
	if a == nil || projectID == "" || a.agent.statCaches.skillsLoading == nil {
		return false
	}
	normEngine := strings.TrimSpace(engine)
	if normEngine != "" {
		normEngine = agentsvc.NormalizeEngine(normEngine)
	}
	cacheKey := projectID
	if normEngine != "" {
		cacheKey = projectID + "\x00" + normEngine
	}
	return a.agent.statCaches.skillsLoading[cacheKey]
}

// agentMergeTypedFileMentions adds @relative/path tokens that resolve to real
// files in the project. The composer popup already records the files a user
// picks, but typing a complete path is equally explicit and must reach the
// provider as a mention input on submission.
func agentMergeTypedFileMentions(prompt, projectRoot string, mentions []agentsvc.MentionInput) []agentsvc.MentionInput {
	out := cloneAgentMentions(mentions)
	if projectRoot == "" || !strings.ContainsRune(prompt, '@') {
		return out
	}
	seen := make(map[string]struct{}, len(out))
	for _, m := range out {
		if m.Path != "" {
			seen[filepath.Clean(m.Path)] = struct{}{}
		}
	}
	runes := []rune(prompt)
	for i := 0; i < len(runes); i++ {
		if runes[i] != '@' || i > 0 && !agentTypedMentionBoundary(runes[i-1]) {
			continue
		}
		end := i + 1
		for end < len(runes) && !unicode.IsSpace(runes[end]) && !agentTypedMentionDelimiter(runes[end]) {
			end++
		}
		if end == i+1 {
			continue
		}
		raw := strings.TrimSpace(string(runes[i+1 : end]))
		trimmed := strings.TrimRightFunc(raw, func(r rune) bool {
			return strings.ContainsRune(".,;:!?，。；：、!?)]}）】》」』", r)
		})
		for _, candidate := range []string{raw, trimmed} {
			if candidate == "" {
				continue
			}
			target, ok := parseFilePreviewTarget(candidate, projectRoot)
			if !ok || !fileExistsOnDisk(target.Path) {
				continue
			}
			cleanPath := filepath.Clean(target.Path)
			if _, exists := seen[cleanPath]; !exists {
				out = append(out, agentsvc.MentionInput{
					Name: filepath.ToSlash(candidate),
					Path: cleanPath,
				})
				seen[cleanPath] = struct{}{}
			}
			break
		}
		i = end - 1
	}
	return out
}

func agentTypedMentionBoundary(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("([{（【《「『\"'", r)
}

func agentTypedMentionDelimiter(r rune) bool {
	return strings.ContainsRune("，。；：、,;!?", r)
}

func agentCleanSkills(skills []agentsvc.SkillInput) []agentsvc.SkillInput {
	if len(skills) == 0 {
		return nil
	}
	out := make([]agentsvc.SkillInput, 0, len(skills))
	seen := make(map[string]struct{}, len(skills))
	for _, sk := range skills {
		name := strings.TrimSpace(sk.Name)
		skPath := strings.TrimSpace(sk.Path)
		if name == "" && skPath == "" {
			continue
		}
		key := skPath + "\x00" + name
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, agentsvc.SkillInput{Name: name, Path: skPath})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *app) agentResolvePaneTurnOptions(blk *UIBlock, pv *agentPaneView) (model, effort, sandbox, serviceTier string) {
	var sess agentsvc.Session
	var hasSession bool
	if blk != nil && blk.SessionID != "" {
		sess, hasSession = a.agentFindSession(blk.SessionID)
	} else if draftSess, ok := a.draftSideChatPreviewSession(blk, pv); ok {
		sess, hasSession = draftSess, true
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	sameEngine := !hasSession || effEngine == sess.EffectiveEngine()
	if pv != nil {
		model = pv.pickerUI.modelOverride
		effort = pv.pickerUI.effortOverride
		sandbox = pv.pickerUI.sandboxOverride
	}
	if model == "" && hasSession && sameEngine {
		model = sess.UserSelection.Model
	}
	if effort == "" && hasSession && sameEngine {
		effort = sess.UserSelection.Effort
	}
	if sandbox == "" {
		if hasSession && sess.RuntimeMode != "" {
			sandbox = agentsvc.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			sandbox = agentsvc.RuntimeModeFullAccess
		}
	}
	if pv != nil && effEngine != agentsvc.EngineAntigravity {
		sid := a.blockWorkspaceServerID(blk)
		if sid == localServerID && hasSession && sess.ProjectID != "" {
			sid, _ = splitServerEntityID(sess.ProjectID)
		} else if sid == localServerID {
			if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
				sid, _ = splitServerEntityID(proj.ID)
			}
		}
		if a.agentPaneFastMode(pv) && a.modelSupportsFastForEngine(sid, effEngine, model) {
			serviceTier = "fast"
		} else {
			serviceTier = "default"
		}
	}
	return model, effort, sandbox, serviceTier
}
