//go:build !ios && !android

package agentsvc

import (
	"context"
	"path/filepath"
	"strings"
	"time"
)

func shouldEmitVisibleProviderUserItem(prompt string, attachments []string, media []MediaInput, skills []SkillInput, mentions []MentionInput, sess Session) (string, bool) {
	raw := strings.TrimSpace(prompt)
	cleaned := StripConversationContext(prompt, sess)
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
	sess           Session
	turnID         string
	threadID       string
	prompt         string
	attachments    []string
	media          []MediaInput
	skills         []SkillInput
	mentions       []MentionInput
	startedAtMs    int64
	phase          string
	isSubagentWake bool
}

func buildTrackedProviderUserItem(in providerUserItemInput) (TurnItem, bool) {
	turnID, sess, prompt := in.turnID, in.sess, in.prompt
	attachments, media, skills, mentions := in.attachments, in.media, in.skills, in.mentions
	startedAtMs, phase := in.startedAtMs, in.phase
	cleaned, ok := shouldEmitVisibleProviderUserItem(prompt, attachments, media, skills, mentions, sess)
	if !ok {
		return TurnItem{}, false
	}
	if startedAtMs <= 0 {
		startedAtMs = time.Now().UnixMilli()
	}
	itemID := turnID + "-user"
	if phase == "steer" {
		itemID = newID("steer")
	} else if strings.TrimSpace(turnID) == "" {
		itemID = newID("user")
	}
	return TurnItem{
		ID:          itemID,
		Kind:        "user",
		Phase:       phase,
		Text:        truncateUTF8Bytes(cleaned, maxHydrateItemTextBytes),
		Attachments: append([]string(nil), attachments...),
		Media:       append([]MediaInput(nil), media...),
		Skills:      append([]SkillInput(nil), skills...),
		Mentions:    append([]MentionInput(nil), mentions...),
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
	if strings.EqualFold(drv, DriverRemote) {
		return
	}
	if in.isSubagentWake && strings.EqualFold(drv, DriverCodex) {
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
	s.emitEvent(SessionEvent{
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
	sess Session,
	ev SessionEvent,
	tr *activeTurnTracking,
) (*HydrateTurn, bool) {
	turnID := strings.TrimSpace(ev.TurnID)
	liveTurns, _ := s.overlayLiveStreamOnHydrate(sessionID, turnID, nil)

	var completedTurn *HydrateTurn
	for i := range liveTurns {
		if turnID == "" || liveTurns[i].TurnID == turnID {
			cp := cloneTurnForBudget(liveTurns[i])
			completedTurn = &cp
			break
		}
	}
	if completedTurn == nil && len(ev.TurnItems) > 0 {
		items := make([]TurnItem, len(ev.TurnItems))
		for i, it := range ev.TurnItems {
			items[i] = cloneTurnItem(it)
		}
		completedTurn = &HydrateTurn{
			TurnID: firstNonEmptyString(turnID, newID("turn")),
			Status: firstNonEmptyString(ev.Status, "completed"),
			Items:  items,
		}
	}

	var (
		trackedPrompt      string
		trackedAttachments []string
		trackedMedia       []MediaInput
		trackedSkills      []SkillInput
		trackedMentions    []MentionInput
		trackedStartMs     int64
		trackedSteers      []TurnItem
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
		completedTurn = &HydrateTurn{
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
	if completedTurn.StartedAtMs <= 0 && trackedStartMs > 0 {
		completedTurn.StartedAtMs = trackedStartMs
	}
	if completedTurn.CompletedAtMs <= 0 {
		completedTurn.CompletedAtMs = time.Now().UnixMilli()
	}

	hasPrimaryUser := false
	existingIDs := make(map[string]bool, len(completedTurn.Items))
	for i := range completedTurn.Items {
		it := &completedTurn.Items[i]
		if it.ID != "" {
			existingIDs[it.ID] = true
		}
		if it.Kind != "user" {
			continue
		}
		it.Text = StripConversationContext(it.Text, sess)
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
					it.Media = append([]MediaInput(nil), trackedUser.Media...)
				}
				if len(it.Skills) == 0 && len(trackedUser.Skills) > 0 {
					it.Skills = append([]SkillInput(nil), trackedUser.Skills...)
				}
				if len(it.Mentions) == 0 && len(trackedUser.Mentions) > 0 {
					it.Mentions = append([]MentionInput(nil), trackedUser.Mentions...)
				}
			}
		}
	}
	if !hasPrimaryUser && hasTrackedUser {
		trackedUser.ID = completedTurn.TurnID + "-user"
		if trackedUser.StartedAtMs <= 0 {
			trackedUser.StartedAtMs = completedTurn.StartedAtMs
		}
		completedTurn.Items = append([]TurnItem{trackedUser}, completedTurn.Items...)
		existingIDs[trackedUser.ID] = true
	}
	for _, st := range trackedSteers {
		if st.ID != "" && existingIDs[st.ID] {
			continue
		}
		completedTurn.Items = append(completedTurn.Items, cloneTurnItem(st))
		if st.ID != "" {
			existingIDs[st.ID] = true
		}
	}
	return completedTurn, true
}

// persistProviderTurnSnapshot writes a completed turn from any ProviderSession-backed engine
// (Claude, generic ACP backends, Pi) into local SQLite session history. Must be called BEFORE
// emitEvent(turn_completed) clears the in-memory live stream items for the turn.
func (s *Service) persistProviderTurnSnapshot(sessionID string, sess Session, ev SessionEvent, tr *activeTurnTracking) {
	ns, ok := s.localHistoryNamespaceForSession(sess)
	if !ok || ns == localHistoryNamespaceAntigravity {
		return
	}
	completedTurn, built := s.buildCompletedProviderTurnSnapshot(sessionID, sess, ev, tr)
	if !built || completedTurn == nil {
		return
	}
	doc := s.loadLocalHistory(ns, sessionID)
	nativeThreadID := sess.ActiveNativeThreadID()
	if ns == localHistoryNamespaceClaude {
		nativeThreadID = sess.NativeThreadIDForEngine(EngineClaude)
	}
	if tid := firstNonEmptyString(nativeThreadID, strings.TrimSpace(ev.ThreadID)); tid != "" {
		doc.ThreadID = tid
	}
	doc.Turns = upsertPersistedTurn(doc.Turns, *completedTurn)
	if usage := s.tokenUsageForSession(sessionID); usage != nil {
		doc.TokenUsage = cloneTokenUsage(usage)
	}
	if diff := s.sessionTurnDiff(sessionID); diff != "" {
		doc.TurnDiff = diff
	}
	if ns == localHistoryNamespaceClaude {
		doc.ResumeSessionAt = "" // cleared once a new turn advances the conversation
	}
	s.saveLocalHistory(ns, sessionID, doc)
}

func upsertPersistedTurn(turns []HydrateTurn, completed HydrateTurn) []HydrateTurn {
	cp := cloneTurnForBudget(completed)
	for i, t := range turns {
		if t.TurnID == cp.TurnID {
			turns[i] = cp
			return turns
		}
	}
	return append(turns, cp)
}

func userItemResourcePaths(it TurnItem) []string {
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

func userItemsShareResourceInput(a, b TurnItem) bool {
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

func (s *Service) loadLocalHistorySnapshot(namespace string, sess Session, engine string) HistorySnapshot {
	hist := s.loadLocalHistory(namespace, sess.ID)
	nativeID := sess.ActiveNativeThreadID()
	if strings.TrimSpace(engine) != "" {
		nativeID = sess.NativeThreadIDForEngine(engine)
	}
	effThreadID := firstNonEmptyString(nativeID, hist.ThreadID)
	turns := make([]HydrateTurn, len(hist.Turns))
	for i, t := range hist.Turns {
		turns[i] = cloneTurnForBudget(t)
	}
	return HistorySnapshot{
		Turns:      turns,
		ThreadID:   effThreadID,
		TokenUsage: cloneTokenUsage(hist.TokenUsage),
		TurnDiff:   hist.TurnDiff,
	}
}

func (s *Service) hydrateLocalSession(ctx context.Context, sess Session, namespace string) (HydrateResult, error) {
	if namespace == localHistoryNamespaceAntigravity {
		return s.hydrateAntigravitySession(ctx, sess)
	}
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	activeTurnID := s.activeTurn(sess.ID)
	preSeq := s.SessionLastSeq(sess.ID)
	preActive := activeTurnID
	engine := ""
	switch namespace {
	case localHistoryNamespaceClaude:
		engine = EngineClaude
	case localHistoryNamespaceFake:
		engine = EngineFake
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
	res := HydrateResult{
		Session:         sess,
		Turns:           turns,
		ActiveTurnID:    activeTurnID,
		PendingRequests: s.PendingRequests(sess.ID),
		AnsweredInputs:  s.answeredInputsForSession(sess.ID),
		QueuedTurns:     s.QueuedTurns(sess.ID),
		TokenUsage:      usage,
		TurnDiff:        firstNonEmptyString(s.sessionTurnDiff(sess.ID), snap.TurnDiff),
		Goal:            cloneGoal(sess.Schedulers.Goal),
		LastSeq:         snapSeq,
	}
	res.PromptSuggestion = s.PromptSuggestionForHydrate(sess.ID, res)
	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	return res, nil
}

// loadLocalPersistedTurns loads persisted turns through the unified HistoryProvider contract
// for locally persisted engines (Antigravity, Claude, and generic ACP / Pi). Codex returns
// handled=false and continues using paginated Thread RPCs when needed.
func (s *Service) loadLocalPersistedTurns(sess Session) (turns []HydrateTurn, threadID string, handled bool) {
	if _, ok := s.localHistoryNamespaceForSession(sess); !ok {
		return nil, sess.ActiveNativeThreadID(), false
	}
	snap, ok, err := s.loadPersistedHistory(context.Background(), sess, Project{}, HistoryLoadOptions{})
	if err != nil || !ok {
		return nil, sess.ActiveNativeThreadID(), false
	}
	return snap.Turns, snap.ThreadID, true
}

func (s *Service) loadOlderLocalTurns(sess Session, beforeTurnID string, budget int) (OlderTurnsResult, bool) {
	allTurns, effThreadID, handled := s.loadLocalPersistedTurns(sess)
	if !handled {
		return OlderTurnsResult{}, false
	}
	if strings.TrimSpace(beforeTurnID) == "" {
		return OlderTurnsResult{}, true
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
		return OlderTurnsResult{}, true
	}
	olderAll := allTurns[:idx]
	start := max(0, len(olderAll)-olderTurnsTargetTurns)
	slice := make([]HydrateTurn, len(olderAll[start:]))
	for i, t := range olderAll[start:] {
		slice[i] = cloneTurnForBudget(t)
	}
	if s.usesSharedAntigravityRuntime(sess) {
		s.overlayAntigravityDetachedToolOutputs(effThreadID, slice)
	}
	stripConversationContextFromTurns(slice, sess)
	res := HydrateResult{Turns: slice}
	trimHydrateResultToBudget(&res, budget)
	return OlderTurnsResult{
		Turns:   res.Turns,
		HasMore: len(res.Turns) < len(olderAll),
	}, true
}

// extractInlineTranscriptAttachments recovers media/file attachments from flattened
// transcript text produced by Antigravity or Claude fallback paths (e.g. "[Image: /abs/path]",
// "[Audio: /abs/path]", "[File: /abs/path]", or "Attached files:\n- ...").
func extractInlineTranscriptAttachments(text string) (string, []MediaInput) {
	cleaned, media := parseClaudeAttachedFilesPrompt(text)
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
			{"[Image:", MediaKindLocalImage},
			{"[Audio:", MediaKindLocalAudio},
			{"[File:", MediaKindFile},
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
				media = append(media, MediaInput{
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
