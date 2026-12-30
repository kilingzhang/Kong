//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"strings"
	"time"
)

const (
	// sessionTitleSampleTimeout bounds one answer of an engine's own generator.
	sessionTitleSampleTimeout = 45 * time.Second
	// sessionTitleMaxAttempts caps the ended turns that may each start one
	// title sample. A landed title resets the count.
	sessionTitleMaxAttempts = 5
	// sessionTitleWait is how long a working turn waits for the agent's first
	// words before its title is made from the user's message alone.
	sessionTitleWait = 30 * time.Second
	// sessionTitleFirstWords is how many bytes of answer count as first words:
	// a sentence or two, which usually name what a short request is about.
	sessionTitleFirstWords = 160
	// sessionTitleUnclear is the answer of a model that cannot tell yet what
	// the session is about.
	sessionTitleUnclear = "UNCLEAR"
	// sessionTitleEarlyPrompt goes with a title made while the first answer is
	// still being written.
	sessionTitleEarlyPrompt = `

The agent has only just begun, so the conversation may break off. Return exactly ` + sessionTitleUnclear + ` instead of guessing when neither the user's messages nor the agent's words tell what the session is about, for example "look at this" or "continue". A link, file, or number whose content the conversation does not show is just as unclear: this overrides the rule above that names it by its number. A request that names its subject is clear, however short it is.`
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

var errTitleUnclear = errors.New("the session's subject is not clear yet")

func sessionTitleForkPrompt(basePrompt, sourceTitle string) string {
	source := strings.TrimSpace(sourceTitle)
	if source == "" {
		return basePrompt
	}
	return fmt.Sprintf(`%s

This session is a fork of the session %q. Keep the inherited subject, and add the direction of the user's messages after the fork so the user can tell it apart from the source. Do not return the source title unchanged and do not add the word "fork".`, basePrompt, source)
}

func (s *Service) forkSourceTitle(sess agentproto.Session) string {
	if strings.TrimSpace(sess.Lineage.ForkedFromID) == "" {
		return ""
	}
	if source, _, ok := s.store.FindSessionAny(sess.Lineage.ForkedFromID); ok {
		if title := strings.TrimSpace(citation.PromptDisplayText(source.Title)); title != "" {
			return title
		}
	}
	if sess.TitleAuto {
		return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(citation.PromptDisplayText(sess.Title)), " (Fork)"))
	}
	return ""
}

func (s *Service) sessionTitlePrompt(sess agentproto.Session, regenerate bool) string {
	prompt := SessionTitlePrompt
	if regenerate && !sess.TitleAuto {
		prompt = sessionTitleRegenerationPrompt(citation.PromptDisplayText(sess.Title))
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

// titleSampleOrigin says why a title sample ran.
type titleSampleOrigin int

const (
	// titleSampleAuto runs once a turn has ended.
	titleSampleAuto titleSampleOrigin = iota
	// titleSampleEarly runs while a turn still works, from the user's message
	// and the agent's first words.
	titleSampleEarly
	// titleSampleManual is the user's regenerate action.
	titleSampleManual
)

func (o titleSampleOrigin) String() string {
	switch o {
	case titleSampleEarly:
		return "early"
	case titleSampleManual:
		return "manual"
	default:
		return "auto"
	}
}

func (s *Service) emitTitleEvent(ev agentproto.TitleEvent) {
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

// auxSource names the generator that produced a background sample, such as a
// session title or a prompt suggestion.
type auxSource string

const (
	auxSourceNative  auxSource = "native"
	auxSourceGateway auxSource = "gateway"
)

// titlePlan says who writes a session's title. The engine's own generator is
// asked first and the configured AI provider when that fails.
type titlePlan struct {
	native  SessionTitleGenerator
	gateway gatewayAuxSource
	// waitUpstream leaves an automatic title to the engine's own service,
	// which names the session around its first turn.
	waitUpstream bool
}

func (p titlePlan) canWrite() bool { return p.native != nil || p.gateway.chat != nil }

// sessionTitlePlan applies the configured AI provider to sess. A provider with
// a background model titles every engine. Otherwise an engine with a title
// generator keeps it with the gateway as a backup, Antigravity keeps its
// upstream title, and the remaining engines use the gateway directly.
func (s *Service) sessionTitlePlan(sess agentproto.Session) titlePlan {
	var plan titlePlan
	plan.gateway, _ = s.gatewayAuxSource()
	if plan.gateway.dedicated {
		return plan
	}
	if drv, ok := s.DriverForProfile(sess.EffectiveUserSelection()); ok && drv != nil {
		plan.native, _ = drv.(SessionTitleGenerator)
	}
	// Antigravity's service names the session around its first turn. The
	// gateway steps in only when no title has arrived by the second.
	plan.waitUpstream = sess.EffectiveEngine() == agentproto.EngineAntigravity && sess.MessageCount <= 1
	return plan
}

type inFlightTitleSample struct {
	origin    titleSampleOrigin
	cancel    context.CancelFunc
	done      chan struct{}
	startedAt time.Time
	// retry runs when an early sample brings no title although its turn has
	// ended meanwhile. It is set under runtimeMu while the sample is registered.
	retry func()
}

// RegenerateSessionTitle starts an asynchronous title regeneration the user
// asked for and reports its outcome through OnTitleEvent. It works while a turn
// runs as well.
func (s *Service) RegenerateSessionTitle(ctx context.Context, sessionID string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	if sess.IsCreation() {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("Creation Mode sessions keep their title")
	}
	if s.sessionTitleSampleInFlight(sessionID) {
		return sess, s.Index(), nil
	}
	plan := s.sessionTitlePlan(sess)
	if !plan.canWrite() {
		return s.titleFromFirstMessage(sess)
	}
	updated, snap, started := s.startSessionTitle(sess, plan, titleSampleManual, func(ctx context.Context) []auxMessage {
		return s.wholeConversation(ctx, sess, proj)
	})
	if !started {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("session title generation could not start")
	}
	return updated, snap, nil
}

// titleFromFirstMessage names a session after its first user message, for the
// user's regenerate action on an engine no model can write a title for.
func (s *Service) titleFromFirstMessage(sess agentproto.Session) (agentproto.Session, agentproto.IndexSnapshot, error) {
	turns, _, handled := s.loadLocalPersistedTurns(sess)
	if !handled {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("no model is available to write a title")
	}
	title := firstUserPromptTitleInTurns(sess, turns)
	if title == "" {
		return sess, s.Index(), nil
	}
	updated, snap, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.SetTitle(title, true)
	})
	if err != nil {
		return sess, s.Index(), nil
	}
	s.notifyIndexChanged(snap)
	s.emitTitleEvent(agentproto.TitleEvent{Kind: agentproto.TitleEventSingle, SessionID: sess.ID, Status: agentproto.TitleStatusUpdated})
	return updated, snap, nil
}

func firstUserPromptTitleInTurns(sess agentproto.Session, turns []agentproto.HydrateTurn) string {
	for _, t := range turns {
		for _, it := range t.Items {
			if it.Kind != "user" || strings.TrimSpace(it.Text) == "" {
				continue
			}
			if title := deriveSessionTitle(agentproto.StripConversationContext(it.Text, sess)); title != "" {
				return title
			}
		}
	}
	return ""
}

// automaticTitleSession returns the session when it still carries the
// placeholder title Kong replaces by itself. A rewind may be removing the
// messages the title would be made from.
func (s *Service) automaticTitleSession(sessionID string) (agentproto.Session, bool) {
	sess, _, found := s.store.FindSession(sessionID)
	return sess, found && sess.TitleAuto && !sess.WantsPlaceholderTitle() && !s.isRollingBack(sessionID) &&
		sess.ArchivedAt == nil && !sess.IsCreation() && !sess.IsSubagent()
}

// titleStartsOver stops a title being written about messages that a rewind
// removes, and gives the session its attempts back.
func (s *Service) titleStartsOver(sessionID string) {
	if s.cancelSessionTitleSample(sessionID) {
		s.clearSessionTitlePending(sessionID)
	}
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.titleAttempts, sessionID)
	s.turnRT.runtimeMu.Unlock()
}

// awaitTitle arms the early title of a turn whose session may still need one.
// It is due with the agent's first words, or after titleWait without them.
// The caller holds schedMu.
func (s *Service) awaitTitle(sessionID string, tr *activeTurnTracking) {
	tr.titleTimer = time.AfterFunc(s.turnRT.titleWait, func() {
		s.sched.schedMu.Lock()
		due := s.sched.turnTrackBySess[sessionID] == tr && tr.takeTitleDue(0)
		s.sched.schedMu.Unlock()
		if due {
			s.titleDuringTurn(sessionID)
		}
	})
}

// takeTitleDue reports once per turn that the agent has written at least
// minBytes, so the early title can start. The caller holds schedMu.
func (tr *activeTurnTracking) takeTitleDue(minBytes int) bool {
	if tr.titleTimer == nil || tr.assistantText.Len() < minBytes {
		return false
	}
	tr.titleTimer.Stop()
	tr.titleTimer = nil
	return true
}

// titleDuringTurn replaces the placeholder title while the turn still works.
// A sample that brings no title gives its attempt back, because the end of the
// turn tries again with the whole answer.
func (s *Service) titleDuringTurn(sessionID string) {
	if s.closed.Load() || s.sessionTitleSampleInFlight(sessionID) {
		return
	}
	sess, ok := s.automaticTitleSession(sessionID)
	if !ok {
		return
	}
	running, ok := s.runningExchange(sess)
	if !ok {
		return
	}
	s.startAutomaticTitle(sess, titleSampleEarly, func(context.Context) []auxMessage {
		return s.conversationSoFar(sess, running)
	})
}

// titleAfterTurn replaces a placeholder title once a turn has ended, also when
// the user stopped it. An early title still being written goes first.
func (s *Service) titleAfterTurn(sessionID string, outcome TurnOutcome) {
	if s.closed.Load() || s.deferToRunningTitle(sessionID, func() { s.titleAfterTurn(sessionID, outcome) }) {
		return
	}
	sess, ok := s.automaticTitleSession(sessionID)
	if !ok {
		return
	}
	s.startAutomaticTitle(sess, titleSampleAuto, func(context.Context) []auxMessage {
		return s.backgroundConversation(sess, outcome)
	})
}

// deferToRunningTitle reports whether a title sample already runs. An early
// one calls retry when it brings no title.
func (s *Service) deferToRunningTitle(sessionID string, retry func()) bool {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	entry := s.turnRT.titleSamples[sessionID]
	if entry == nil {
		return false
	}
	if entry.origin == titleSampleEarly {
		entry.retry = retry
	}
	return true
}

func (s *Service) startAutomaticTitle(sess agentproto.Session, origin titleSampleOrigin, conversation func(context.Context) []auxMessage) {
	plan := s.sessionTitlePlan(sess)
	if plan.waitUpstream || !plan.canWrite() || !s.reserveSessionTitleAttempt(sess.ID) {
		return
	}
	if _, _, started := s.startSessionTitle(sess, plan, origin, conversation); !started {
		s.refundSessionTitleAttempt(sess.ID)
	}
}

// startSessionTitle writes a title for sess in the background. conversation is
// read there as well, because it can come from the provider's history.
func (s *Service) startSessionTitle(sess agentproto.Session, plan titlePlan, origin titleSampleOrigin, conversation func(context.Context) []auxMessage) (agentproto.Session, agentproto.IndexSnapshot, bool) {
	ctx, cancel := context.WithCancel(context.Background())
	entry := &inFlightTitleSample{origin: origin, cancel: cancel, done: make(chan struct{}), startedAt: time.Now()}
	updated, snap, began := s.beginSessionTitleSample(sess.ID, entry)
	if !began {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false
	}
	go func() {
		defer close(entry.done)
		defer cancel()
		title, source, err := s.writeSessionTitle(ctx, sess, plan, origin, conversation(ctx))
		s.finishSessionTitleSample(sess, entry, title, source, err)
	}()
	return updated, snap, true
}

// writeSessionTitle asks the generators of plan in order and reports which one
// answered last.
func (s *Service) writeSessionTitle(ctx context.Context, sess agentproto.Session, plan titlePlan, origin titleSampleOrigin, conv []auxMessage) (string, auxSource, error) {
	source := auxSourceGateway
	if plan.native != nil {
		source = auxSourceNative
	}
	if len(conv) == 0 {
		return "", source, errors.New("session has no messages to title yet")
	}
	instructions := s.sessionTitlePrompt(sess, origin == titleSampleManual)
	if origin == titleSampleEarly {
		instructions += sessionTitleEarlyPrompt
	}
	prompt := titlePromptWithConversation(instructions, conv)

	var title string
	var err error
	if plan.native != nil {
		nativeCtx, cancel := context.WithTimeout(ctx, sessionTitleSampleTimeout)
		title, err = plan.native.GenerateSessionTitle(nativeCtx, sess, prompt)
		cancel()
		title = SanitizeGeneratedSessionTitle(title)
	}
	if (plan.native == nil || err != nil || title == "") && plan.gateway.chat != nil && ctx.Err() == nil {
		source = auxSourceGateway
		title, err = plan.gateway.complete(ctx, prompt)
		title = SanitizeGeneratedSessionTitle(title)
	}
	switch {
	case err != nil:
		return "", source, err
	case title == "":
		return "", source, errors.New("empty generated title")
	case origin == titleSampleEarly && strings.EqualFold(title, sessionTitleUnclear):
		return "", source, errTitleUnclear
	}
	return title, source, nil
}

// titlePromptWithConversation adds the messages a title is made from.
func titlePromptWithConversation(instructions string, conv []auxMessage) string {
	var prompt strings.Builder
	prompt.WriteString(instructions)
	prompt.WriteString("\n\nConversation:\n")
	for _, message := range conv {
		prompt.WriteString(message.Role)
		prompt.WriteString(": ")
		prompt.WriteString(message.Text)
		prompt.WriteString("\n")
	}
	return prompt.String()
}

// beginSessionTitleSample registers entry as the session's running title
// sample and marks the title pending. It reports false when another sample
// already runs or the session cannot be updated.
func (s *Service) beginSessionTitleSample(sessionID string, entry *inFlightTitleSample) (agentproto.Session, agentproto.IndexSnapshot, bool) {
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.titleSamples[sessionID] != nil {
		s.turnRT.runtimeMu.Unlock()
		entry.cancel()
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false
	}
	s.turnRT.titleSamples[sessionID] = entry
	s.turnRT.runtimeMu.Unlock()

	updated, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.TitlePending = true
	})
	if err != nil {
		s.removeSessionTitleSample(sessionID, entry)
		entry.cancel()
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false
	}
	s.notifyIndexChanged(snap)
	return updated, snap, true
}

// finishSessionTitleSample stores the title a sample wrote for sess, which is
// the session as it was when the sample started.
func (s *Service) finishSessionTitleSample(sess agentproto.Session, entry *inFlightTitleSample, title string, source auxSource, genErr error) {
	sessionID, origin := sess.ID, entry.origin
	s.turnRT.runtimeMu.Lock()
	attempt := s.turnRT.titleAttempts[sessionID]
	s.turnRT.runtimeMu.Unlock()
	status, errText := "superseded", ""
	// One record per sample keeps a failed title or a slow generator visible
	// in the server log without exposing message text.
	defer func() {
		s.diagEvent("agent", "session.title_sample", map[string]any{
			"session_id": sessionID,
			"origin":     origin.String(),
			"source":     string(source),
			"status":     status,
			"attempt":    attempt,
			"latency_ms": time.Since(entry.startedAt).Milliseconds(),
			"error":      errText,
		})
	}()
	if !s.removeSessionTitleSample(sessionID, entry) {
		// A rename or a newer sample superseded this result.
		return
	}
	// Only a regeneration the user asked for is reported back; an automatic
	// title stays quiet.
	report := func(next, nextErr string) {
		status, errText = next, truncateRunes(nextErr, 300)
		if origin != titleSampleManual {
			return
		}
		s.emitTitleEvent(agentproto.TitleEvent{
			Kind:      agentproto.TitleEventSingle,
			Status:    next,
			SessionID: sessionID,
			Error:     nextErr,
		})
	}
	if genErr != nil {
		s.clearSessionTitlePending(sessionID)
		report(agentproto.TitleStatusFailed, genErr.Error())
		if errors.Is(genErr, errTitleUnclear) {
			status, errText = "unclear", ""
		}
		if origin == titleSampleEarly {
			s.refundSessionTitleAttempt(sessionID)
			if entry.retry != nil {
				entry.retry()
			}
		}
		return
	}

	current, _, found := s.store.FindSession(sessionID)
	if !found {
		report(agentproto.TitleStatusFailed, "session not found")
		return
	}
	if current.ArchivedAt != nil {
		s.clearSessionTitlePending(sessionID)
		report(agentproto.TitleStatusFailed, "session archived")
		return
	}
	if origin != titleSampleManual &&
		(!current.TitleAuto || strings.TrimSpace(current.Title) != strings.TrimSpace(sess.Title)) {
		status = "dropped"
		s.clearSessionTitlePending(sessionID)
		return
	}
	if strings.TrimSpace(current.Title) == title {
		if _, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
			if origin != titleSampleManual {
				st.SetTitle(title, true)
			}
			st.TitlePending = false
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
		report(agentproto.TitleStatusUnchanged, "")
		return
	}

	renameCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, _, err := s.renameSession(renameCtx, sessionID, title, true); err != nil {
		s.clearSessionTitlePending(sessionID)
		report(agentproto.TitleStatusFailed, err.Error())
		return
	}
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.titleAttempts, sessionID)
	s.turnRT.runtimeMu.Unlock()
	report(agentproto.TitleStatusUpdated, "")
}

func (s *Service) sessionTitleSampleInFlight(sessionID string) bool {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.titleSamples[sessionID] != nil
}

// reserveSessionTitleAttempt spends one of the session's title attempts and
// reports whether any were left.
func (s *Service) reserveSessionTitleAttempt(sessionID string) bool {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if s.turnRT.titleAttempts[sessionID] >= sessionTitleMaxAttempts {
		return false
	}
	s.turnRT.titleAttempts[sessionID]++
	return true
}

// refundSessionTitleAttempt returns an attempt that must not count against the
// session: an early sample without a title, or one that could not start.
func (s *Service) refundSessionTitleAttempt(sessionID string) {
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.titleAttempts[sessionID] > 0 {
		s.turnRT.titleAttempts[sessionID]--
	}
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) removeSessionTitleSample(sessionID string, entry *inFlightTitleSample) bool {
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.titleSamples[sessionID] != entry {
		s.turnRT.runtimeMu.Unlock()
		return false
	}
	delete(s.turnRT.titleSamples, sessionID)
	s.turnRT.runtimeMu.Unlock()
	return true
}

// cancelSessionTitleSample stops the title being written and reports whether
// there was one.
func (s *Service) cancelSessionTitleSample(sessionID string) bool {
	s.turnRT.runtimeMu.Lock()
	entry := s.turnRT.titleSamples[sessionID]
	if entry != nil {
		delete(s.turnRT.titleSamples, sessionID)
	}
	s.turnRT.runtimeMu.Unlock()
	if entry == nil {
		return false
	}
	entry.cancel()
	return true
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
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for _, entry := range entries {
		select {
		case <-entry.done:
		case <-deadline.C:
			return
		}
	}
}

func (s *Service) clearSessionTitlePending(sessionID string) {
	if _, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.TitlePending = false
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}

// SanitizeGeneratedSessionTitle keeps a single line, strips model formatting, and caps
// the title at the same rune budget as first-prompt placeholder titles.
func SanitizeGeneratedSessionTitle(raw string) string {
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
	// The model can copy a serialized session reference or citation link out
	// of the conversation. A title is display text, never wire payload.
	line = strings.Join(strings.Fields(citation.PromptDisplayText(line)), " ")
	switch strings.ToLower(line) {
	case "", "title", "new thread", "new session", "untitled", "新会话", "未命名":
		return ""
	}
	return capSessionTitle(line)
}
