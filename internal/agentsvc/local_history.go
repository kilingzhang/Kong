//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func shouldEmitVisibleProviderUserItem(prompt string, attachments []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput, sess agentproto.Session) (string, bool) {
	raw := strings.TrimSpace(prompt)
	cleaned := agentproto.StripConversationContext(prompt, sess)
	if strings.HasPrefix(raw, schedulerContextOpenTag) &&
		strings.TrimSpace(cleaned) == "" &&
		len(media) == 0 &&
		len(attachments) == 0 &&
		len(skills) == 0 &&
		len(mentions) == 0 {
		return "", false
	}
	if strings.TrimSpace(cleaned) == "" &&
		len(media) == 0 &&
		len(attachments) == 0 &&
		len(skills) == 0 &&
		len(mentions) == 0 {
		return "", false
	}
	return cleaned, true
}

type providerUserItemInput struct {
	sessionID      string
	ps             ProviderSession
	sess           agentproto.Session
	turnID         string
	itemID         string
	threadID       string
	prompt         string
	attachments    []string
	media          []agentproto.MediaInput
	skills         []agentproto.SkillInput
	mentions       []agentproto.MentionInput
	startedAtMs    int64
	phase          string
	isSubagentWake bool
}

func buildTrackedProviderUserItem(in providerUserItemInput) (agentproto.TurnItem, bool) {
	turnID, sess, prompt := in.turnID, in.sess, in.prompt
	attachments, media, skills, mentions := in.attachments, in.media, in.skills, in.mentions
	startedAtMs, phase := in.startedAtMs, in.phase
	cleaned, ok := shouldEmitVisibleProviderUserItem(prompt, attachments, media, skills, mentions, sess)
	if !ok {
		return agentproto.TurnItem{}, false
	}
	if startedAtMs <= 0 {
		startedAtMs = time.Now().UnixMilli()
	}
	itemID := strings.TrimSpace(in.itemID)
	if itemID == "" {
		itemID = turnID + "-user"
		if phase == "steer" {
			itemID = newID("steer")
		} else if strings.TrimSpace(turnID) == "" {
			itemID = newID("user")
		}
	}
	return agentproto.TurnItem{
		ID:          itemID,
		Kind:        "user",
		Phase:       phase,
		Text:        truncateUTF8Bytes(cleaned, maxHydrateItemTextBytes),
		Attachments: append([]string(nil), attachments...),
		Media:       append([]agentproto.MediaInput(nil), media...),
		Skills:      append([]agentproto.SkillInput(nil), skills...),
		Mentions:    append([]agentproto.MentionInput(nil), mentions...),
		StartedAtMs: startedAtMs,
		Status:      "completed",
	}, true
}

func (s *Service) hasLiveUserItemForTurn(sessionID, turnID, excludeItemID string) bool {
	if sessionID == "" || turnID == "" {
		return false
	}
	excl := strings.TrimSpace(excludeItemID)
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	st := s.streams.streamBySession[sessionID]
	if st == nil {
		return false
	}
	prefix := turnID + "\x00"
	for _, k := range st.liveOrder {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if li := st.liveItems[k]; li != nil && li.item.Kind == "user" && li.item.Phase != "steer" && (excl == "" || li.item.ID != excl) {
			return true
		}
	}
	return false
}

func (s *Service) emitProviderTurnUserItem(in providerUserItemInput) {
	sessionID, turnID, ps, threadID := in.sessionID, in.turnID, in.ps, in.threadID
	if sessionID == "" || turnID == "" || ps == nil {
		return
	}
	drv := strings.TrimSpace(ps.Driver())
	if strings.EqualFold(drv, agentproto.DriverRemote) {
		return
	}
	if in.isSubagentWake && strings.EqualFold(drv, agentproto.DriverCodex) {
		return
	}
	if s.activeTurn(sessionID) != turnID || s.hasLiveUserItemForTurn(sessionID, turnID, "") {
		return
	}
	in.phase = ""
	userItem, ok := buildTrackedProviderUserItem(in)
	if !ok {
		return
	}
	itemCopy := cloneTurnItem(userItem)
	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sessionID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    userItem.ID,
		Text:      userItem.Text,
		Status:    "user",
		Item:      &itemCopy,
	})
}

func (s *Service) buildCompletedProviderTurnSnapshot(
	sessionID string,
	sess agentproto.Session,
	ev agentproto.SessionEvent,
	tr *activeTurnTracking,
) (*agentproto.HydrateTurn, bool) {
	turnID := strings.TrimSpace(ev.TurnID)
	liveTurns, _ := s.overlayLiveStreamOnHydrate(sessionID, turnID, nil)

	var completedTurn *agentproto.HydrateTurn
	for i := range liveTurns {
		if turnID == "" || liveTurns[i].TurnID == turnID {
			cp := cloneTurnForBudget(liveTurns[i])
			completedTurn = &cp
			break
		}
	}
	if completedTurn == nil && len(ev.TurnItems) > 0 {
		items := make([]agentproto.TurnItem, len(ev.TurnItems))
		for i, it := range ev.TurnItems {
			items[i] = cloneTurnItem(it)
		}
		completedTurn = &agentproto.HydrateTurn{
			TurnID: firstNonEmptyString(turnID, newID("turn")),
			Status: firstNonEmptyString(ev.Status, "completed"),
			Items:  items,
		}
	}

	var (
		trackedPrompt      string
		trackedAttachments []string
		trackedMedia       []agentproto.MediaInput
		trackedSkills      []agentproto.SkillInput
		trackedMentions    []agentproto.MentionInput
		trackedStartMs     int64
		trackedSteers      []agentproto.TurnItem
	)
	if tr != nil {
		trackedPrompt = tr.prompt
		trackedAttachments = tr.attachments
		trackedMedia = tr.media
		trackedSkills = tr.skills
		trackedMentions = tr.mentions
		trackedStartMs = tr.startedAtMs
		trackedSteers = tr.steeredUsers
	}

	trackedUser, hasTrackedUser := buildTrackedProviderUserItem(providerUserItemInput{
		turnID:      firstNonEmptyString(turnID, newID("turn")),
		sess:        sess,
		prompt:      trackedPrompt,
		attachments: trackedAttachments,
		media:       trackedMedia,
		skills:      trackedSkills,
		mentions:    trackedMentions,
		startedAtMs: trackedStartMs,
	})
	if completedTurn == nil && !hasTrackedUser && len(trackedSteers) == 0 {
		return nil, false
	}
	if completedTurn == nil {
		completedTurn = &agentproto.HydrateTurn{
			TurnID:      firstNonEmptyString(turnID, newID("turn")),
			Status:      firstNonEmptyString(ev.Status, "completed"),
			StartedAtMs: trackedStartMs,
		}
	}
	if strings.TrimSpace(ev.Status) != "" {
		completedTurn.Status = strings.TrimSpace(ev.Status)
	}
	if ev.DurationMs > 0 {
		completedTurn.DurationMs = ev.DurationMs
	}
	if strings.TrimSpace(ev.Error) != "" && strings.TrimSpace(completedTurn.ErrorMessage) == "" {
		completedTurn.ErrorMessage = truncateUTF8Bytes(strings.TrimSpace(ev.Error), 2048)
	}
	if strings.TrimSpace(completedTurn.ErrorMessage) != "" {
		if strings.TrimSpace(completedTurn.ErrorClass) == "" {
			completedTurn.ErrorClass = firstNonEmptyString(strings.TrimSpace(ev.ErrorClass), ClassifyErrorClass(completedTurn.ErrorMessage))
		}
		if strings.TrimSpace(completedTurn.ErrorResetAt) == "" {
			completedTurn.ErrorResetAt = strings.TrimSpace(ev.ResetAt)
		}
	}
	if completedTurn.StartedAtMs <= 0 && trackedStartMs > 0 {
		completedTurn.StartedAtMs = trackedStartMs
	}
	if completedTurn.CompletedAtMs <= 0 {
		completedTurn.CompletedAtMs = time.Now().UnixMilli()
	}

	s.mergeTurnSnapshotUserAndSteers(sessionID, sess, ev, completedTurn, tr, trackedUser, hasTrackedUser)
	return completedTurn, true
}

func (s *Service) mergeTurnSnapshotUserAndSteers(
	sessionID string,
	sess agentproto.Session,
	ev agentproto.SessionEvent,
	completedTurn *agentproto.HydrateTurn,
	tr *activeTurnTracking,
	trackedUser agentproto.TurnItem,
	hasTrackedUser bool,
) {
	if ev.PromptDropped {
		completedTurn.PromptDropped = true
	}
	discardSet := make(map[string]bool, len(ev.DiscardSteerIDs)+len(ev.DiscardItemIDs))
	for _, id := range ev.DiscardSteerIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			discardSet[clean] = true
		}
	}
	for _, id := range ev.DiscardItemIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			discardSet[clean] = true
		}
	}
	if len(discardSet) > 0 || ev.PromptDropped {
		keptItems := completedTurn.Items[:0]
		for _, it := range completedTurn.Items {
			if it.ID != "" && discardSet[it.ID] {
				continue
			}
			if ev.PromptDropped && it.Kind == "user" && it.Phase != "steer" {
				continue
			}
			keptItems = append(keptItems, it)
		}
		completedTurn.Items = keptItems
	}

	var trackedSteers []agentproto.TurnItem
	if tr != nil {
		trackedSteers = tr.steeredUsers
	}
	hasPrimaryUser := false
	existingIDs := make(map[string]bool, len(completedTurn.Items))
	existingNotifs := make(map[string]bool, len(completedTurn.Items))
	turnStatus := strings.ToLower(strings.TrimSpace(completedTurn.Status))
	settleUnfinished := turnStatus == "completed" || turnStatus == "interrupted" || turnStatus == "failed" || turnStatus == "error"
	for i := range completedTurn.Items {
		it := &completedTurn.Items[i]
		if it.ID != "" {
			existingIDs[it.ID] = true
		}
		if settleUnfinished && it.Kind != "subagent" && it.Kind != agentproto.TurnItemKindNotification {
			if it.Status == "running" || it.Status == "inProgress" || (it.Status == "" && turnStatus != "completed") {
				if turnStatus == "interrupted" {
					it.Status = "interrupted"
				} else if (turnStatus == "failed" || turnStatus == "error") && (it.Kind == "compaction" || it.Kind == "plan" || it.Kind == "assistant" || it.Kind == "thought") {
					it.Status = "failed"
				} else {
					it.Status = "completed"
				}
			}
		}
		if it.Kind == agentproto.TurnItemKindNotification {
			existingNotifs[it.Source+"\x00"+it.Text+"\x00"+it.Query] = true
			if it.Source == agentproto.TurnItemSourceSubagentWake || it.Source == agentproto.TurnItemSourceWorktreeHandoff {
				hasPrimaryUser = true
			}
			continue
		}
		if it.Kind != "user" {
			continue
		}
		it.Text = agentproto.StripConversationContext(it.Text, sess)
		if it.Phase != "steer" && !hasPrimaryUser {
			hasPrimaryUser = true
			if hasTrackedUser {
				if strings.TrimSpace(it.Text) == "" && strings.TrimSpace(trackedUser.Text) != "" {
					it.Text = trackedUser.Text
				}
				if len(it.Attachments) == 0 && len(trackedUser.Attachments) > 0 {
					it.Attachments = append([]string(nil), trackedUser.Attachments...)
				}
				if len(it.Media) == 0 && len(trackedUser.Media) > 0 {
					it.Media = append([]agentproto.MediaInput(nil), trackedUser.Media...)
				}
				if len(it.Skills) == 0 && len(trackedUser.Skills) > 0 {
					it.Skills = append([]agentproto.SkillInput(nil), trackedUser.Skills...)
				}
				if len(it.Mentions) == 0 && len(trackedUser.Mentions) > 0 {
					it.Mentions = append([]agentproto.MentionInput(nil), trackedUser.Mentions...)
				}
			}
		}
	}
	if !hasPrimaryUser && hasTrackedUser && !ev.PromptDropped {
		trackedUser.ID = completedTurn.TurnID + "-user"
		if trackedUser.StartedAtMs <= 0 {
			trackedUser.StartedAtMs = completedTurn.StartedAtMs
		}
		s.DecorateTurnItemAttribution(sessionID, completedTurn.TurnID, &trackedUser)
		alreadyNotif := trackedUser.Kind == agentproto.TurnItemKindNotification &&
			existingNotifs[trackedUser.Source+"\x00"+trackedUser.Text+"\x00"+trackedUser.Query]
		if !alreadyNotif {
			completedTurn.Items = append([]agentproto.TurnItem{trackedUser}, completedTurn.Items...)
			existingIDs[trackedUser.ID] = true
			if trackedUser.Kind == agentproto.TurnItemKindNotification {
				existingNotifs[trackedUser.Source+"\x00"+trackedUser.Text+"\x00"+trackedUser.Query] = true
			}
		}
	}
	for _, st := range trackedSteers {
		if st.ID != "" && (existingIDs[st.ID] || discardSet[st.ID]) {
			continue
		}
		stCopy := cloneTurnItem(st)
		s.DecorateTurnItemAttribution(sessionID, completedTurn.TurnID, &stCopy)
		if stCopy.Kind == agentproto.TurnItemKindNotification &&
			existingNotifs[stCopy.Source+"\x00"+stCopy.Text+"\x00"+stCopy.Query] {
			continue
		}
		completedTurn.Items = append(completedTurn.Items, stCopy)
		if stCopy.ID != "" {
			existingIDs[stCopy.ID] = true
		}
		if stCopy.Kind == agentproto.TurnItemKindNotification {
			existingNotifs[stCopy.Source+"\x00"+stCopy.Text+"\x00"+stCopy.Query] = true
		}
	}
}

// persistProviderTurnSnapshot writes a completed turn from any ProviderSession-backed engine
// (Claude, generic ACP backends, Pi) into local SQLite session history. Must be called BEFORE
// emitEvent(turn_completed) clears the in-memory live stream items for the turn.
func (s *Service) persistProviderTurnSnapshot(sessionID string, sess agentproto.Session, ev agentproto.SessionEvent, tr *activeTurnTracking) {
	ns, ok := s.localHistoryNamespaceForSession(sess)
	if !ok || ns == LocalHistoryNamespaceAntigravity {
		return
	}
	completedTurn, built := s.buildCompletedProviderTurnSnapshot(sessionID, sess, ev, tr)
	if !built || completedTurn == nil {
		return
	}
	nativeThreadID := sess.ActiveNativeThreadID()
	if ns == LocalHistoryNamespaceClaude {
		nativeThreadID = sess.NativeThreadIDForEngine(agentproto.EngineClaude)
	}
	threadID := firstNonEmptyString(nativeThreadID, strings.TrimSpace(ev.ThreadID))
	usage := s.tokenUsageForSession(sessionID)
	diff := s.sessionTurnDiff(sessionID)
	s.commitLocalHistoryTurn(ns, sessionID, *completedTurn, func(doc *PersistedSessionHistory) {
		if threadID != "" {
			doc.ThreadID = threadID
		}
		if usage != nil {
			doc.TokenUsage = cloneTokenUsage(usage)
		}
		if diff != "" {
			doc.TurnDiff = diff
		}
		if ns == LocalHistoryNamespaceClaude {
			doc.ResumeSessionAt = "" // cleared once a new turn advances the conversation
		}
	})
}

// commitLocalHistoryTurn upserts one completed turn copy-on-write: the new
// document shares every untouched stored turn with the cached one instead of
// deep-copying the whole history on each turn. update may only reassign
// top-level fields; it must never write through the document's slices or
// pointers, which other readers of the cache still see.
func (s *Service) commitLocalHistoryTurn(ns, sessionID string, turn agentproto.HydrateTurn, update func(*PersistedSessionHistory)) {
	doc := s.loadSharedLocalHistory(ns, sessionID)
	doc.Turns = upsertPersistedTurn(slices.Clone(doc.Turns), turn)
	if update != nil {
		update(&doc)
	}
	s.storeLocalHistory(ns, sessionID, doc)
}

func upsertPersistedTurn(turns []agentproto.HydrateTurn, completed agentproto.HydrateTurn) []agentproto.HydrateTurn {
	cp := cloneTurnForBudget(completed)
	for i, t := range turns {
		if t.TurnID == cp.TurnID {
			turns[i] = cp
			return turns
		}
	}
	return append(turns, cp)
}

func userItemResourcePaths(it agentproto.TurnItem) []string {
	if len(it.Media) == 0 && len(it.Attachments) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(it.Media)+len(it.Attachments))
	out := make([]string, 0, len(it.Media)+len(it.Attachments))
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		clean := filepath.Clean(trimmed)
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	for _, m := range it.Media {
		add(firstNonEmptyString(m.Path, m.URL))
	}
	for _, att := range it.Attachments {
		add(att)
	}
	return out
}

func userItemsShareResourceInput(a, b agentproto.TurnItem) bool {
	pa := userItemResourcePaths(a)
	pb := userItemResourcePaths(b)
	if len(pa) == 0 && len(pb) == 0 {
		return false
	}
	if len(pa) == 0 || len(pb) == 0 {
		return strings.TrimSpace(a.Text) == "" && strings.TrimSpace(b.Text) == ""
	}
	setA := make(map[string]bool, len(pa))
	for _, p := range pa {
		setA[p] = true
	}
	for _, p := range pb {
		if setA[p] {
			return true
		}
	}
	return false
}

func (s *Service) loadLocalHistorySnapshot(namespace string, sess agentproto.Session, engine string) HistorySnapshot {
	hist := s.loadLocalHistory(namespace, sess.ID)
	nativeID := sess.ActiveNativeThreadID()
	if strings.TrimSpace(engine) != "" {
		nativeID = sess.NativeThreadIDForEngine(engine)
	}
	effThreadID := firstNonEmptyString(nativeID, hist.ThreadID)
	return HistorySnapshot{
		Turns:      hist.Turns,
		ThreadID:   effThreadID,
		TokenUsage: hist.TokenUsage,
		TurnDiff:   hist.TurnDiff,
	}
}

func (s *Service) hydrateLocalSession(ctx context.Context, sess agentproto.Session, namespace string) (agentproto.HydrateResult, error) {
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	activeTurnID := s.activeTurn(sess.ID)
	preSeq := s.SessionLastSeq(sess.ID)
	preActive := activeTurnID
	engine := ""
	switch namespace {
	case LocalHistoryNamespaceClaude:
		engine = agentproto.EngineClaude
	case LocalHistoryNamespaceFake:
		engine = agentproto.EngineFake
	}
	snap := s.loadLocalHistorySnapshot(namespace, sess, engine)
	turns := snap.Turns
	var snapSeq uint64
	turns, activeTurnID, snapSeq = s.overlayLiveStreamOnHydrateWithSeq(sess.ID, activeTurnID, turns, preSeq, preActive)
	turns = s.overlayPersistedSchedulerEvents(sess.ID, turns)
	stripConversationContextFromTurns(turns, sess)

	usage := s.tokenUsageForSession(sess.ID)
	if usage == nil && snap.TokenUsage != nil {
		usage = cloneTokenUsage(snap.TokenUsage)
		s.seedTokenUsageIfAbsent(sess.ID, usage)
	}

	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))
	res := agentproto.HydrateResult{
		Session:         sess,
		Turns:           turns,
		ActiveTurnID:    activeTurnID,
		PendingRequests: s.PendingRequests(sess.ID),
		AnsweredInputs:  s.answeredInputsForSession(sess.ID),
		QueuedTurns:         s.QueuedTurns(sess.ID),
		PendingSystemEvents: s.PendingSystemEvents(sess.ID),
		TokenUsage:          usage,
		TurnDiff:        firstNonEmptyString(s.sessionTurnDiff(sess.ID), snap.TurnDiff),
		Goal:            agentproto.CloneGoal(sess.Schedulers.Goal),
		LastSeq:         snapSeq,
	}
	res.PromptSuggestion = s.PromptSuggestionForHydrate(sess.ID, res)
	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	return res, nil
}

// loadLocalPersistedTurns loads persisted turns through the unified HistoryProvider contract
// for locally persisted engines (Antigravity, Claude, and generic ACP / Pi). Codex returns
// handled=false and continues using paginated Thread RPCs when needed.
func (s *Service) loadLocalPersistedTurns(sess agentproto.Session) (turns []agentproto.HydrateTurn, threadID string, handled bool) {
	if _, ok := s.localHistoryNamespaceForSession(sess); !ok {
		return nil, sess.ActiveNativeThreadID(), false
	}
	snap, ok, err := s.loadPersistedHistory(context.Background(), sess, agentproto.Project{}, HistoryLoadOptions{})
	if err != nil || !ok {
		return nil, sess.ActiveNativeThreadID(), false
	}
	return snap.Turns, snap.ThreadID, true
}

func (s *Service) loadOlderLocalTurns(sess agentproto.Session, beforeTurnID string, budget int) (agentproto.OlderTurnsResult, bool) {
	allTurns, effThreadID, handled := s.loadLocalPersistedTurns(sess)
	if !handled {
		return agentproto.OlderTurnsResult{}, false
	}
	if strings.TrimSpace(beforeTurnID) == "" {
		return agentproto.OlderTurnsResult{}, true
	}
	if budget <= 0 {
		budget = olderTurnsBudgetBytes
	}
	if liveTurns, _ := s.overlayLiveStreamOnHydrate(sess.ID, s.activeTurn(sess.ID), allTurns); len(liveTurns) > len(allTurns) {
		allTurns = liveTurns
	}
	allTurns = s.overlayPersistedSchedulerEvents(sess.ID, allTurns)
	idx := -1
	for i, t := range allTurns {
		if t.TurnID == beforeTurnID {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return agentproto.OlderTurnsResult{}, true
	}
	olderAll := allTurns[:idx]
	start := max(0, len(olderAll)-olderTurnsTargetTurns)
	slice := make([]agentproto.HydrateTurn, len(olderAll[start:]))
	for i, t := range olderAll[start:] {
		slice[i] = cloneTurnForBudget(t)
	}
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if hk, ok := drv.(DriverHistoryHook); ok {
			hk.OverlayDetachedToolOutputs(effThreadID, slice)
		}
	}
	stripConversationContextFromTurns(slice, sess)
	CompactHistoricalTurnTraces(slice)
	res := agentproto.HydrateResult{Turns: slice}
	trimHydrateResultToBudget(&res, budget)
	return agentproto.OlderTurnsResult{
		Turns:   res.Turns,
		HasMore: len(res.Turns) < len(olderAll),
	}, true
}

// extractInlineTranscriptAttachments recovers media/file attachments from flattened
// transcript text produced by Antigravity or Claude fallback paths (e.g. "[Image: /abs/path]",
// "[Audio: /abs/path]", "[File: /abs/path]", or "Attached files:\n- ...").
func extractInlineTranscriptAttachments(text string) (string, []agentproto.MediaInput) {
	cleaned, media := ParseAttachedFilesPrompt(text)
	lines := strings.Split(cleaned, "\n")
	kept := make([]string, 0, len(lines))
	seen := make(map[string]bool, len(media))
	for _, m := range media {
		if m.Path != "" {
			seen[m.Path] = true
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		var (
			path string
			kind string
		)
		for _, spec := range []struct {
			prefix string
			kind   string
		}{
			{"[Image:", agentproto.MediaKindLocalImage},
			{"[Audio:", agentproto.MediaKindLocalAudio},
			{"[File:", agentproto.MediaKindFile},
		} {
			if strings.HasPrefix(trimmed, spec.prefix) && strings.HasSuffix(trimmed, "]") {
				cand := strings.TrimSpace(trimmed[len(spec.prefix) : len(trimmed)-1])
				if cand != "" && filepath.IsAbs(cand) {
					path = cand
					kind = spec.kind
				}
				break
			}
		}
		if path != "" {
			if !seen[path] {
				seen[path] = true
				media = append(media, agentproto.MediaInput{
					Kind: kind,
					Path: path,
					Name: filepath.Base(path),
				})
			}
			continue
		}
		kept = append(kept, line)
	}
	if len(media) == 0 {
		return text, nil
	}
	body := strings.TrimSpace(strings.Join(kept, "\n"))
	return body, media
}

// ParseAttachedFilesPrompt reverses the "Attached files:" block that Kong injects
// into provider prompts so hydrated turns restore clean message text and file chips.
func ParseAttachedFilesPrompt(text string) (string, []agentproto.MediaInput) {
	lines := strings.Split(text, "\n")
	for headerIdx := range lines {
		if !strings.EqualFold(strings.TrimSpace(lines[headerIdx]), "Attached files:") {
			continue
		}
		listEnd := headerIdx + 1
		for listEnd < len(lines) {
			line := strings.TrimSpace(lines[listEnd])
			if strings.HasPrefix(line, "- ") || line == "-" {
				listEnd++
				continue
			}
			break
		}
		if listEnd == headerIdx+1 {
			continue
		}

		media := make([]agentproto.MediaInput, 0, listEnd-headerIdx-1)
		seen := make(map[string]bool, listEnd-headerIdx-1)
		for _, line := range lines[headerIdx+1 : listEnd] {
			item, ok := parseAttachedFileRef(line)
			if !ok || seen[item.Path] {
				continue
			}
			seen[item.Path] = true
			media = append(media, item)
		}
		if len(media) == 0 {
			continue
		}

		removeStart, removeEnd := headerIdx, listEnd
		hasFollowingContent := false
		for i := listEnd; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) != "" {
				hasFollowingContent = true
				break
			}
		}
		if hasFollowingContent {
			if removeEnd < len(lines) && strings.TrimSpace(lines[removeEnd]) == "" {
				removeEnd++
			}
		} else if removeStart > 0 && strings.TrimSpace(lines[removeStart-1]) == "" {
			removeStart--
		}
		bodyLines := make([]string, 0, len(lines)-(removeEnd-removeStart))
		bodyLines = append(bodyLines, lines[:removeStart]...)
		bodyLines = append(bodyLines, lines[removeEnd:]...)
		body := strings.TrimRight(strings.Join(bodyLines, "\n"), " \t\r\n")
		return body, media
	}
	return text, nil
}

func parseAttachedFileRef(line string) (agentproto.MediaInput, bool) {
	ref := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "[") && !strings.HasPrefix(strings.ToLower(ref), "[attached ") {
		return agentproto.MediaInput{}, false
	}

	kind := ""
	for _, prefix := range []struct {
		text string
		kind string
	}{
		{"[attached image is saved at:", agentproto.MediaKindLocalImage},
		{"[attached pdf is saved at:", agentproto.MediaKindFile},
	} {
		lower := strings.ToLower(ref)
		if strings.HasPrefix(lower, prefix.text) && strings.HasSuffix(ref, "]") {
			ref = strings.TrimSpace(ref[len(prefix.text) : len(ref)-1])
			kind = prefix.kind
			break
		}
	}
	if kind == "" {
		if idx := strings.LastIndex(ref, " (extracted text saved at: "); idx >= 0 && strings.HasSuffix(ref, ")") {
			ref = strings.TrimSpace(ref[:idx])
		}
	}
	if ref == "" || !filepath.IsAbs(ref) {
		return agentproto.MediaInput{}, false
	}
	if kind == "" {
		kind = attachmentMediaKind(ref)
	}
	return agentproto.MediaInput{
		Kind: kind,
		Path: ref,
		Name: filepath.Base(ref),
	}, true
}

func attachmentMediaKind(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".heif", ".tif", ".tiff", ".bmp":
		return agentproto.MediaKindLocalImage
	case ".wav", ".mp3", ".m4a", ".aac", ".ogg", ".oga", ".flac", ".webm", ".opus":
		return agentproto.MediaKindLocalAudio
	default:
		return agentproto.MediaKindFile
	}
}
