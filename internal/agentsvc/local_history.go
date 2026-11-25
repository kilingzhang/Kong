//go:build !ios && !android

package agentsvc

import (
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

func buildTrackedProviderUserItem(
	turnID string,
	sess Session,
	prompt string,
	attachments []string,
	media []MediaInput,
	skills []SkillInput,
	mentions []MentionInput,
	startedAtMs int64,
	phase string,
) (TurnItem, bool) {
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

func (s *Service) hasLiveUserItemForTurn(sessionID, turnID string) bool {
	if sessionID == "" || turnID == "" {
		return false
	}
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	st := s.streamBySession[sessionID]
	if st == nil {
		return false
	}
	prefix := turnID + "\x00"
	for _, k := range st.liveOrder {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if li := st.liveItems[k]; li != nil && li.item.Kind == "user" && li.item.Phase != "steer" {
			return true
		}
	}
	return false
}

func (s *Service) emitProviderTurnUserItem(
	sessionID string,
	ps ProviderSession,
	sess Session,
	turnID string,
	threadID string,
	prompt string,
	attachments []string,
	media []MediaInput,
	skills []SkillInput,
	mentions []MentionInput,
	startedAtMs int64,
) {
	if sessionID == "" || turnID == "" || ps == nil {
		return
	}
	if strings.EqualFold(strings.TrimSpace(ps.Driver()), DriverRemote) {
		return
	}
	if s.activeTurn(sessionID) != turnID || s.hasLiveUserItemForTurn(sessionID, turnID) {
		return
	}
	userItem, ok := buildTrackedProviderUserItem(turnID, sess, prompt, attachments, media, skills, mentions, startedAtMs, "")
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

	trackedUser, hasTrackedUser := buildTrackedProviderUserItem(
		firstNonEmptyString(turnID, newID("turn")),
		sess,
		trackedPrompt,
		trackedAttachments,
		trackedMedia,
		trackedSkills,
		trackedMentions,
		trackedStartMs,
		"",
	)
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
	isClaude := sess.EffectiveEngine() == EngineClaude
	isACP := s.isGenericACPSession(sess)
	if !isClaude && !isACP {
		return
	}
	completedTurn, ok := s.buildCompletedProviderTurnSnapshot(sessionID, sess, ev, tr)
	if !ok || completedTurn == nil {
		return
	}

	if isClaude {
		doc := s.loadClaudeSessionData(sessionID)
		if tid := firstNonEmptyString(sess.NativeThreadIDForEngine(EngineClaude), strings.TrimSpace(ev.ThreadID)); tid != "" {
			doc.ThreadID = tid
		}
		// If this session was previously imported from Claude CLI (so local SQLite had no turns yet)
		// and just completed a follow-up turn in Kong, seed the earlier turns from native JSONL
		// before appending the completed Kong turn so earlier history is never hidden.
		if len(doc.Turns) == 0 && doc.ThreadID != "" {
			cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
			if nativeTurns, _ := ReadClaudeTranscriptTurns(cfgDir, doc.ThreadID); len(nativeTurns) > 1 {
				seed := nativeTurns
				if turnsShareLeadingUserPrompt(seed[len(seed)-1], *completedTurn, sess) {
					seed = seed[:len(seed)-1]
				}
				doc.Turns = append(doc.Turns, seed...)
			}
		}
		doc.Turns = upsertPersistedTurn(doc.Turns, *completedTurn)
		if usage := s.tokenUsageForSession(sessionID); usage != nil {
			doc.TokenUsage = cloneTokenUsage(usage)
		}
		if diff := s.sessionTurnDiff(sessionID); diff != "" {
			doc.TurnDiff = diff
		}
		doc.ResumeSessionAt = "" // cleared once a new turn advances the conversation
		s.saveClaudeSessionData(sessionID, doc)
		return
	}

	doc := s.loadACPSessionData(sessionID)
	if tid := firstNonEmptyString(sess.ActiveNativeThreadID(), strings.TrimSpace(ev.ThreadID)); tid != "" {
		doc.ThreadID = tid
	}
	doc.Turns = upsertPersistedTurn(doc.Turns, *completedTurn)
	if usage := s.tokenUsageForSession(sessionID); usage != nil {
		doc.TokenUsage = cloneTokenUsage(usage)
	}
	if diff := s.sessionTurnDiff(sessionID); diff != "" {
		doc.TurnDiff = diff
	}
	s.saveACPSessionData(sessionID, doc)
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

func turnsShareLeadingUserPrompt(a, b HydrateTurn, sess Session) bool {
	norm := func(t HydrateTurn) string {
		for _, it := range t.Items {
			if it.Kind == "user" && it.Phase != "steer" {
				return strings.Join(strings.Fields(StripConversationContext(it.Text, sess)), " ")
			}
		}
		return ""
	}
	ua := norm(a)
	ub := norm(b)
	return ua != "" && ua == ub
}

// loadLocalPersistedTurns provides a unified read path across all locally persisted engines
// (Antigravity, Claude, and generic ACP / Pi) for cross-cutting features such as first-message
// previews, title derivation, single-turn detail expansion, older-turn paging, and handoff
// context budgeting. Codex returns handled=false and continues using Thread.Read/paginated RPCs.
func (s *Service) loadLocalPersistedTurns(sess Session) (turns []HydrateTurn, threadID string, handled bool) {
	switch {
	case s.usesSharedAntigravityRuntime(sess):
		hist := s.loadAntigravitySessionData(sess.ID)
		effThreadID := firstNonEmptyString(sess.NativeThreadIDForEngine(EngineAntigravity), hist.ThreadID)
		liveOnly, liveActive := s.overlayLiveStreamOnHydrate(sess.ID, s.activeTurn(sess.ID), nil)
		if s.shouldHydrateExternalAntigravityTranscript(sess, hist, liveActive, liveOnly) {
			if imported := s.hydrateExternalAntigravityTranscript(effThreadID, hist.ExternalAppDataDir); len(imported) > 0 {
				hist.Turns = imported
			}
		}
		out := make([]HydrateTurn, len(hist.Turns))
		for i, t := range hist.Turns {
			out[i] = cloneTurnForBudget(t)
		}
		out, _ = dedupeAntigravityTranscriptShadowTurns(out, effThreadID)
		s.overlayAntigravityDetachedToolOutputs(effThreadID, out)
		return out, effThreadID, true

	case sess.EffectiveEngine() == EngineClaude:
		hist := s.loadClaudeSessionData(sess.ID)
		effThreadID := firstNonEmptyString(sess.NativeThreadIDForEngine(EngineClaude), hist.ThreadID)
		out := make([]HydrateTurn, len(hist.Turns))
		for i, t := range hist.Turns {
			out[i] = cloneTurnForBudget(t)
		}
		if len(out) == 0 && effThreadID != "" {
			cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
			if nativeTurns, _ := ReadClaudeTranscriptTurns(cfgDir, effThreadID); len(nativeTurns) > 0 {
				out = nativeTurns
			}
		}
		return out, effThreadID, true

	case s.isGenericACPSession(sess):
		hist := s.loadACPSessionData(sess.ID)
		effThreadID := firstNonEmptyString(sess.ActiveNativeThreadID(), hist.ThreadID)
		out := make([]HydrateTurn, len(hist.Turns))
		for i, t := range hist.Turns {
			out[i] = cloneTurnForBudget(t)
		}
		return out, effThreadID, true

	default:
		return nil, sess.ActiveNativeThreadID(), false
	}
}

func (s *Service) loadOlderLocalTurns(sess Session, beforeTurnID string, budget int) (OlderTurnsResult, bool) {
	allTurns, _, handled := s.loadLocalPersistedTurns(sess)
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
