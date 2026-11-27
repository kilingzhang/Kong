//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

const (
	sessionTitleSampleTimeout = 45 * time.Second
	sessionTitleMaxAttempts   = 3
	// sessionTitlePreviousMaxRunes caps how much of the previous title a
	// regeneration prompt carries. A side chat or handoff can store the whole
	// injected prompt as its title; pasting thousands of characters into the
	// sample makes thread/sample fail instantly.
	sessionTitlePreviousMaxRunes = 200

	// SessionTitlePrompt titles a session from the request that started it. It mirrors
	// the editorial rules T3 Code uses for thread titles.
	SessionTitlePrompt = `Generate a title that will help the user recognize this agent session weeks later.
Return only the title, with no quotes, markdown, labels, or trailing punctuation.

Before answering, silently reduce the request to:
- Subject: What system, feature, or problem is this really about?
- Outcome: What does the user ultimately want to understand or change?
- Incidental instructions: What only describes how the agent should do the work?

Title the subject and outcome. Discard incidental instructions.

Editorial rules:
- 3-8 words, fewer than 40 characters.
- Use a compact noun phrase or clear action phrase.
- Capture the umbrella goal when the request lists several symptoms or steps.
- Name the product change, not the mock, plan, report, branch, or pull request used to produce it.
- Models, subagents, tools, output formats, and monitoring instructions do not belong in the title unless they are themselves the topic.
- For reviews, name what is being reviewed and the relevant concern. Avoid generic titles such as "Review PR 123" when the conversation reveals the subject.
- For research, name the question domain rather than the requested research process.
- Do not claim the work is complete.
- Do not copy or truncate the user's message.
- Avoid project names already visible in the UI, quotes, labels, filler, and trailing punctuation.
- Use attached images as primary context for UI issues.
- When a URL or attachment is the only source of the subject, infer it from the conversation; if it cannot be read, use the user's stated action plus its number.
- Ignore system-injected context such as context handoffs, side-chat setup, or developer instructions; title the user's actual request.
- Write in the user's language.`
)

func sessionTitleForkPrompt(basePrompt, sourceTitle string) string {
	source := strings.TrimSpace(sourceTitle)
	if source == "" {
		return basePrompt
	}
	return fmt.Sprintf(`%s

This session is a fork of the session %q. Keep the inherited subject, and add the direction of the user's messages after the fork so the user can tell it apart from the source. Do not return the source title unchanged and do not add the word "fork".`, basePrompt, source)
}

func (s *Service) forkSourceTitle(sess Session) string {
	if strings.TrimSpace(sess.Lineage.ForkedFromID) == "" {
		return ""
	}
	if source, _, ok := s.store.FindSessionAny(sess.Lineage.ForkedFromID); ok {
		if title := strings.TrimSpace(source.Title); title != "" {
			return title
		}
	}
	if sess.TitleAuto {
		return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(sess.Title), " (Fork)"))
	}
	return ""
}

func (s *Service) sessionTitlePrompt(sess Session, regenerate bool) string {
	prompt := SessionTitlePrompt
	if regenerate && !sess.TitleAuto {
		prompt = sessionTitleRegenerationPrompt(sess.Title)
	}
	if source := s.forkSourceTitle(sess); source != "" {
		prompt = sessionTitleForkPrompt(prompt, source)
	}
	if sess.IsSideChat() {
		prompt += "\n\nThis is a side chat beside the main thread. Title only the user's question in the side chat. Ignore inherited main-thread history and side-chat setup instructions."
	}
	return prompt
}

// titleContextSnippet keeps the previous title short and on one line before it
// goes into a prompt.
func titleContextSnippet(title string) string {
	clean := strings.Join(strings.Fields(title), " ")
	runes := []rune(clean)
	if len(runes) > sessionTitlePreviousMaxRunes {
		return string(runes[:sessionTitlePreviousMaxRunes]) + "…"
	}
	return clean
}

func sessionTitleRegenerationPrompt(previousTitle string) string {
	previous := titleContextSnippet(previousTitle)
	if previous == "" {
		return SessionTitlePrompt
	}
	return fmt.Sprintf(`Regenerate the title for this agent session so the user can recognize it weeks later.
The previous title was %q.
Return only the title, with no quotes, markdown, labels, or trailing punctuation.

Determine the title in this order:
1. Read the user messages first. Identify the latest explicit durable goal. The original subject remains until the user clearly changes what the session is about.
2. Use assistant messages only to resolve vague references, unnamed code, and discovered product nouns.
3. Keep the previous title if it is already accurate. Otherwise return a meaningfully improved title, not a cosmetic paraphrase.
4. Title the durable subject and desired outcome, not the current workflow state.

Editorial rules:
- 3-8 words, fewer than 40 characters.
- Use a compact noun phrase or clear action phrase.
- Preserve the umbrella subject when later messages focus on one finding, provider, platform, or implementation detail.
- Ignore deliverables and operations such as mocks, plans, branches, pull requests, tests, CI, commits, merging, and monitoring unless they are the actual topic.
- Models, subagents, tools, output formats, and monitoring instructions do not belong in the title unless they are themselves the topic.
- For reviews, name the reviewed feature or system and its durable concern, not one finding from the review.
- For research, name the question domain rather than the research process.
- Do not claim the work is complete.
- Do not copy or truncate a session message.
- Avoid project names already visible in the UI, quotes, labels, filler, and trailing punctuation.
- Use attached images as primary context for UI issues.
- When a URL or attachment is the only source of the subject, infer it from the conversation; if it cannot be read, use the user's stated action plus its number.
- Ignore system-injected context such as context handoffs, side-chat setup, or developer instructions; title the user's actual request.
- Write in the user's language.`, previous)
}

// titleSampleOrigin says why a title sample ran: automatically after the first
// turn, or from the user's regenerate action.
type titleSampleOrigin int

const (
	titleSampleAuto titleSampleOrigin = iota
	titleSampleManual
)

func (s *Service) emitTitleEvent(ev TitleEvent) {
	if s == nil {
		return
	}
	s.diagEvent("agent", "session.title_"+ev.Status, map[string]any{
		"kind":       ev.Kind,
		"session_id": ev.SessionID,
		"error_len":  len(ev.Error),
	})
	if s.callbacks.onTitleEvent != nil {
		s.callbacks.onTitleEvent(ev)
	}
}

type inFlightTitleSample struct {
	reqID     string
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
}

func (e *inFlightTitleSample) finish() {
	e.closeOnce.Do(func() { close(e.done) })
}

// RegenerateSessionTitle starts an asynchronous title regeneration the user
// asked for and reports its outcome through OnTitleEvent.
func (s *Service) RegenerateSessionTitle(ctx context.Context, sessionID string) (Session, IndexSnapshot, error) {
	return s.regenerateSessionTitle(ctx, sessionID, titleSampleManual)
}

// regenerateSessionTitle starts one title sample. Its origin decides whether
// the result is guarded like an automatic first-turn title and whether the
// outcome is reported to the user.
func (s *Service) regenerateSessionTitle(ctx context.Context, sessionID string, origin titleSampleOrigin) (Session, IndexSnapshot, error) {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	if sess.IsCreation() {
		return Session{}, IndexSnapshot{}, errors.New("Creation Mode sessions keep their title")
	}
	if sess.EffectiveEngine() == EngineClaude {
		nextTitle, genErr := s.GenerateClaudeSessionTitle(ctx, sess, origin == titleSampleManual)
		if genErr != nil || nextTitle == "" {
			if turns, _, handled := s.loadLocalPersistedTurns(sess); handled {
				for _, t := range turns {
					for _, it := range t.Items {
						if it.Kind == "user" && strings.TrimSpace(it.Text) != "" {
							nextTitle = deriveSessionTitle(StripConversationContext(it.Text, sess))
							break
						}
					}
					if nextTitle != "" {
						break
					}
				}
			}
		}
		if nextTitle != "" {
			updated, snap, uErr := s.store.UpdateSession(sess.ID, func(st *Session) {
				st.Title = nextTitle
				st.TitleAuto = false
				st.TitlePending = false
			})
			if uErr == nil {
				s.notifyIndexChanged(snap)
				if origin == titleSampleManual {
					s.emitTitleEvent(TitleEvent{Kind: TitleEventSingle, SessionID: sess.ID, Status: TitleStatusUpdated})
				}
				return updated, snap, nil
			}
		}
		return sess, s.Index(), nil
	}
	if turns, _, handled := s.loadLocalPersistedTurns(sess); handled {
		for _, t := range turns {
			for _, it := range t.Items {
				if it.Kind == "user" && strings.TrimSpace(it.Text) != "" {
					nextTitle := deriveSessionTitle(StripConversationContext(it.Text, sess))
					if nextTitle != "" {
						updated, snap, uErr := s.store.UpdateSession(sess.ID, func(st *Session) {
							st.Title = nextTitle
							st.TitleAuto = false
							st.TitlePending = false
						})
						if uErr == nil {
							s.notifyIndexChanged(snap)
							if origin == titleSampleManual {
								s.emitTitleEvent(TitleEvent{Kind: TitleEventSingle, SessionID: sess.ID, Status: TitleStatusUpdated})
							}
							return updated, snap, nil
						}
					}
				}
			}
		}
		return sess, s.Index(), nil
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return Session{}, IndexSnapshot{}, errors.New("session has no Codex thread to title yet")
	}
	if !s.ProtocolProfile().SupportsPromptSuggestion {
		return Session{}, IndexSnapshot{}, errors.New("this Codex version does not support title generation")
	}
	if s.sessionTitleSampleInFlight(sessionID) {
		current, _, _ := s.store.FindSession(sessionID)
		return current, s.Index(), nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	loadCtx, loadCancel := context.WithTimeout(ctx, 20*time.Second)
	loadErr := s.ensureSessionLoadedProc(loadCtx, proc, sess, proj)
	loadCancel()
	if loadErr != nil {
		return Session{}, IndexSnapshot{}, loadErr
	}
	turnID, err := s.latestCompletedThreadTurn(ctx, proc, threadID)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if turnID == "" {
		return Session{}, IndexSnapshot{}, errors.New("session has no completed turn to title yet")
	}
	s.invalidatePromptSuggestion(sessionID)
	updated, snap, started := s.startSessionTitleSample(
		sess,
		threadID,
		turnID,
		s.sessionTitlePrompt(sess, true),
		sess.Title,
		origin,
	)
	if !started {
		return Session{}, IndexSnapshot{}, errors.New("session title generation could not start")
	}
	return updated, snap, nil
}

// maybeGenerateSessionTitle replaces a first-prompt placeholder title after the first
// completed turn. It reports whether a sample was started (or is already running), so
// the caller can skip the prompt suggestion sample for the same turn.
func (s *Service) maybeGenerateSessionTitle(sess Session, threadID, turnID string) bool {
	if sess.ID == "" || turnID == "" ||
		sess.IsCreation() || sess.ArchivedAt != nil || !sess.TitleAuto {
		return false
	}
	if sess.EffectiveEngine() == EngineClaude {
		return s.maybeGenerateClaudeSessionTitle(sess)
	}
	if threadID == "" {
		return false
	}
	if !s.ProtocolProfile().SupportsPromptSuggestion {
		return false
	}
	proc, _, ok := s.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return false
	}

	s.turnRT.runtimeMu.Lock()
	if s.turnRT.titleSamples[sess.ID] != nil {
		s.turnRT.runtimeMu.Unlock()
		return true
	}
	if s.turnRT.titleAttempts[sess.ID] >= sessionTitleMaxAttempts {
		s.turnRT.runtimeMu.Unlock()
		return false
	}
	s.turnRT.titleAttempts[sess.ID]++
	s.turnRT.runtimeMu.Unlock()

	// The completion snapshot can be stale after a concurrent rename or archive.
	current, _, found := s.store.FindSession(sess.ID)
	if !found || current.ArchivedAt != nil || !current.TitleAuto {
		return false
	}
	_, _, started := s.startSessionTitleSample(
		current,
		threadID,
		turnID,
		s.sessionTitlePrompt(current, false),
		current.Title,
		titleSampleAuto,
	)
	return started
}

func (s *Service) maybeGenerateClaudeSessionTitle(sess Session) bool {
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.titleSamples[sess.ID] != nil {
		s.turnRT.runtimeMu.Unlock()
		return true
	}
	if s.turnRT.titleAttempts[sess.ID] >= sessionTitleMaxAttempts {
		s.turnRT.runtimeMu.Unlock()
		return false
	}
	s.turnRT.titleAttempts[sess.ID]++
	s.turnRT.runtimeMu.Unlock()

	current, _, found := s.store.FindSession(sess.ID)
	if !found || current.ArchivedAt != nil || !current.TitleAuto {
		return false
	}

	reqID := fmt.Sprintf("kong-claude-title-%d", s.turnRT.titleSeq.Add(1))
	sampleCtx, cancel := context.WithTimeout(context.Background(), sessionTitleSampleTimeout)
	entry := &inFlightTitleSample{reqID: reqID, cancel: cancel, done: make(chan struct{})}

	s.turnRT.runtimeMu.Lock()
	if s.turnRT.titleSamples[sess.ID] != nil {
		s.turnRT.runtimeMu.Unlock()
		cancel()
		return false
	}
	s.turnRT.titleSamples[sess.ID] = entry
	s.turnRT.runtimeMu.Unlock()

	if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.TitlePending = true
	}); err == nil {
		s.notifyIndexChanged(snap)
	} else {
		s.removeSessionTitleSample(sess.ID, entry)
		cancel()
		return false
	}

	prevTitle := current.Title
	go func() {
		defer cancel()
		title, genErr := s.GenerateClaudeSessionTitle(sampleCtx, current, false)
		if genErr != nil || title == "" {
			hist := s.loadLocalHistory(localHistoryNamespaceClaude, current.ID)
			for _, t := range hist.Turns {
				for _, it := range t.Items {
					if it.Kind == "user" && strings.TrimSpace(it.Text) != "" {
						title = deriveSessionTitle(StripConversationContext(it.Text, current))
						break
					}
				}
				if title != "" {
					break
				}
			}
			if title != "" {
				genErr = nil
			}
		}
		s.finishSessionTitleSample(sess.ID, entry, title, prevTitle, titleSampleAuto, genErr)
	}()
	return true
}

func (s *Service) startSessionTitleSample(sess Session, threadID, turnID, prompt, previousTitle string, origin titleSampleOrigin) (Session, IndexSnapshot, bool) {
	proc, _, ok := s.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return Session{}, IndexSnapshot{}, false
	}
	paramsBytes, err := json.Marshal(threadSampleParams{
		ThreadID:       threadID,
		ExpectedTurnID: turnID,
		Prompt:         prompt,
		Effort:         "low",
	})
	if err != nil {
		return Session{}, IndexSnapshot{}, false
	}

	reqID := fmt.Sprintf("kong-title-%d", s.turnRT.titleSeq.Add(1))
	sampleCtx, cancel := context.WithTimeout(context.Background(), sessionTitleSampleTimeout)
	entry := &inFlightTitleSample{reqID: reqID, cancel: cancel, done: make(chan struct{})}

	s.turnRT.runtimeMu.Lock()
	if s.turnRT.titleSamples[sess.ID] != nil {
		s.turnRT.runtimeMu.Unlock()
		cancel()
		return Session{}, IndexSnapshot{}, false
	}
	s.turnRT.titleSamples[sess.ID] = entry
	s.turnRT.runtimeMu.Unlock()

	updated, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.TitlePending = true
	})
	if err != nil {
		s.removeSessionTitleSample(sess.ID, entry)
		cancel()
		return Session{}, IndexSnapshot{}, false
	}
	s.notifyIndexChanged(snap)

	go func() {
		defer cancel()
		resp, sendErr := proc.Client.Send(sampleCtx, protocol.Request{
			JSONRPC: "2.0",
			ID:      protocol.RequestID{Value: reqID},
			Method:  "thread/sample",
			Params:  paramsBytes,
		})
		var raw string
		genErr := sendErr
		if genErr == nil && len(resp.Result) > 0 {
			var decoded threadSampleResponse
			if err := json.Unmarshal(resp.Result, &decoded); err != nil {
				genErr = err
			} else {
				if decoded.SourceTurnID != "" && decoded.SourceTurnID != turnID {
					genErr = errors.New("title sample came from a different turn")
				} else if decoded.Text != nil {
					raw = *decoded.Text
				}
			}
		}
		title := ""
		if genErr == nil {
			title = sanitizeGeneratedSessionTitle(raw)
			if title == "" {
				genErr = errors.New("empty generated title")
			}
		}
		s.finishSessionTitleSample(sess.ID, entry, title, previousTitle, origin, genErr)
	}()

	return updated, snap, true
}

func (s *Service) finishSessionTitleSample(sessionID string, entry *inFlightTitleSample, title, previousTitle string, origin titleSampleOrigin, genErr error) {
	if !s.removeSessionTitleSample(sessionID, entry) {
		// A rename or a newer sample superseded this result.
		return
	}
	// Only a regeneration the user asked for is reported back; the automatic
	// first-turn title stays quiet.
	report := func(status, errMsg string) {
		if origin != titleSampleManual {
			return
		}
		s.emitTitleEvent(TitleEvent{
			Kind:      TitleEventSingle,
			Status:    status,
			SessionID: sessionID,
			Error:     errMsg,
		})
	}
	if genErr != nil || title == "" {
		s.clearSessionTitlePending(sessionID)
		if genErr == nil {
			genErr = errors.New("empty generated title")
		}
		report(TitleStatusFailed, genErr.Error())
		return
	}

	current, _, found := s.store.FindSession(sessionID)
	if !found {
		report(TitleStatusFailed, "session not found")
		return
	}
	if current.ArchivedAt != nil {
		s.clearSessionTitlePending(sessionID)
		report(TitleStatusFailed, "session archived")
		return
	}
	if origin == titleSampleAuto {
		if !current.TitleAuto || strings.TrimSpace(current.Title) != strings.TrimSpace(previousTitle) {
			s.clearSessionTitlePending(sessionID)
			return
		}
	}
	if strings.TrimSpace(current.Title) == title {
		if origin == titleSampleAuto && current.TitleAuto {
			if _, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
				st.TitleAuto = false
				st.TitlePending = false
			}); err == nil {
				s.notifyIndexChanged(snap)
			}
		} else {
			s.clearSessionTitlePending(sessionID)
		}
		report(TitleStatusUnchanged, "")
		return
	}

	renameCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, _, err := s.RenameSession(renameCtx, sessionID, title); err != nil {
		s.clearSessionTitlePending(sessionID)
		report(TitleStatusFailed, err.Error())
		return
	}
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.titleAttempts, sessionID)
	s.turnRT.runtimeMu.Unlock()
	report(TitleStatusUpdated, "")
}

func (s *Service) sessionTitleSampleInFlight(sessionID string) bool {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.titleSamples[sessionID] != nil
}

func (s *Service) removeSessionTitleSample(sessionID string, entry *inFlightTitleSample) bool {
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.titleSamples[sessionID] != entry {
		s.turnRT.runtimeMu.Unlock()
		return false
	}
	delete(s.turnRT.titleSamples, sessionID)
	s.turnRT.runtimeMu.Unlock()
	entry.finish()
	return true
}

func (s *Service) cancelSessionTitleSample(sessionID string) {
	s.turnRT.runtimeMu.Lock()
	entry := s.turnRT.titleSamples[sessionID]
	if entry != nil {
		delete(s.turnRT.titleSamples, sessionID)
	}
	s.turnRT.runtimeMu.Unlock()
	if entry != nil {
		entry.cancel()
		entry.finish()
	}
}

func (s *Service) cancelAllSessionTitleSamples() {
	s.turnRT.runtimeMu.Lock()
	entries := make([]*inFlightTitleSample, 0, len(s.turnRT.titleSamples))
	for sessionID, entry := range s.turnRT.titleSamples {
		delete(s.turnRT.titleSamples, sessionID)
		entries = append(entries, entry)
	}
	s.turnRT.runtimeMu.Unlock()
	for _, entry := range entries {
		entry.cancel()
		entry.finish()
	}
}

func (s *Service) clearSessionTitlePending(sessionID string) {
	if _, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
		st.TitlePending = false
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}

// latestCompletedThreadTurn finds the newest turn a title sample can attach to.
func (s *Service) latestCompletedThreadTurn(ctx context.Context, proc *appserver.Process, threadID string) (string, error) {
	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	view := protocol.TurnItemsViewSummary
	dir := protocol.SortDirectionDesc
	limit := uint32(3)
	resp, err := proc.Client.Thread.TurnsList(rpcCtx, protocol.ThreadTurnsListParams{
		ThreadID:      threadID,
		Limit:         &limit,
		SortDirection: &dir,
		ItemsView:     &view,
	})
	if err == nil {
		for _, turn := range resp.Data {
			if turn.Status != protocol.TurnStatusInProgress && strings.TrimSpace(turn.ID) != "" {
				return turn.ID, nil
			}
		}
		if len(resp.Data) > 0 {
			return "", nil
		}
	}
	// Legacy and ephemeral threads do not support thread/turns/list in v2.
	meta, metaErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{ThreadID: threadID})
	if metaErr != nil {
		if err != nil {
			return "", err
		}
		return "", metaErr
	}
	if !meta.Thread.Ephemeral && meta.Thread.HistoryMode != protocol.ThreadHistoryModeLegacy {
		if err != nil {
			return "", err
		}
		return "", nil
	}
	full, fullErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
		ThreadID:     threadID,
		IncludeTurns: protocol.Ptr(true),
	})
	if fullErr != nil {
		return "", fullErr
	}
	for i := len(full.Thread.Turns) - 1; i >= 0; i-- {
		turn := full.Thread.Turns[i]
		if turn.Status != protocol.TurnStatusInProgress && strings.TrimSpace(turn.ID) != "" {
			return turn.ID, nil
		}
	}
	return "", nil
}

// sanitizeGeneratedSessionTitle keeps a single line, strips model formatting, and caps
// the title at the same rune budget as first-prompt placeholder titles.
func sanitizeGeneratedSessionTitle(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var decoded struct {
		Title string `json:"title"`
	}
	if json.Unmarshal([]byte(trimmed), &decoded) == nil && strings.TrimSpace(decoded.Title) != "" {
		trimmed = decoded.Title
	}
	line := ""
	for _, candidate := range strings.Split(trimmed, "\n") {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			line = candidate
			break
		}
	}
	if line == "" {
		return ""
	}
	line = strings.TrimSpace(line)
	for _, prefix := range []string{"Title:", "title:", "标题：", "标题:"} {
		if strings.HasPrefix(line, prefix) {
			line = strings.TrimSpace(strings.TrimPrefix(line, prefix))
			break
		}
	}
	for {
		before := line
		line = strings.TrimSpace(line)
		line = strings.Trim(line, "\"'`“”‘’")
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "**") && strings.HasSuffix(line, "**") && len(line) > 4 {
			line = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "**"), "**"))
		}
		line = strings.TrimLeft(line, "#*- ")
		if line == before {
			break
		}
	}
	line = strings.TrimRight(line, ".。!！?？,，;；:：、")
	line = strings.Join(strings.Fields(line), " ")
	switch strings.ToLower(line) {
	case "", "title", "new thread", "new session", "untitled", "新会话", "未命名":
		return ""
	}
	return capSessionTitle(line)
}
