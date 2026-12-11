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
	"sync"
	"time"
)

const (
	sessionTitleSampleTimeout = 45 * time.Second
	// sessionTitleMaxAttempts caps the completed turns that may each start one
	// title sample. A landed title resets the count.
	sessionTitleMaxAttempts = 5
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

// titleSampleOrigin says why a title sample ran: automatically after the first
// turn, or from the user's regenerate action.
type titleSampleOrigin int

const (
	titleSampleAuto titleSampleOrigin = iota
	titleSampleManual
)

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

func (o titleSampleOrigin) String() string {
	if o == titleSampleManual {
		return "manual"
	}
	return "auto"
}

// titleGenerator names the generator that produces a session title first.
type titleGenerator int

const (
	// titleGeneratorNone leaves the placeholder title in place.
	titleGeneratorNone titleGenerator = iota
	// titleGeneratorGateway asks the configured AI provider.
	titleGeneratorGateway
	// titleGeneratorNative uses the engine's own generator and asks the
	// gateway only when that fails.
	titleGeneratorNative
	// titleGeneratorUpstream waits for the engine's service to name the
	// session itself.
	titleGeneratorUpstream
)

// titlePlan decides how a session title is generated.
type titlePlan struct {
	kind    titleGenerator
	gateway gatewayAuxSource
}

func (p titlePlan) hasGateway() bool { return p.gateway.chat != nil }

// autoTitlePlan applies the configured AI provider to sess. A provider with a
// background model titles every engine. Otherwise Codex and Claude keep their
// own generators with the gateway as a backup, Antigravity keeps its upstream
// title, and the remaining engines use the gateway directly.
func (s *Service) autoTitlePlan(sess agentproto.Session) titlePlan {
	plan := titlePlan{kind: titleGeneratorNone}
	switch sess.EffectiveEngine() {
	case agentproto.EngineCodex, agentproto.EngineClaude:
		plan.kind = titleGeneratorNative
	case agentproto.EngineAntigravity:
		plan.kind = titleGeneratorUpstream
	}
	gw, ok := s.gatewayAuxSource()
	if !ok {
		return plan
	}
	plan.gateway = gw
	switch {
	case gw.dedicated, plan.kind == titleGeneratorNone:
		plan.kind = titleGeneratorGateway
	case plan.kind == titleGeneratorUpstream && sess.MessageCount > 1:
		// Antigravity's service names the session around its first turn.
		// Leave that turn to the upstream title and step in only when none
		// has arrived by the second.
		plan.kind = titleGeneratorGateway
	}
	return plan
}

type inFlightTitleSample struct {
	reqID     string
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	source    auxSource
	startedAt time.Time
}

func (e *inFlightTitleSample) finish() {
	e.closeOnce.Do(func() { close(e.done) })
}

// RegenerateSessionTitle starts an asynchronous title regeneration the user
// asked for and reports its outcome through OnTitleEvent.
func (s *Service) RegenerateSessionTitle(ctx context.Context, sessionID string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.regenerateSessionTitle(ctx, sessionID, titleSampleManual)
}

// applySessionTitle stores a generated title. A regeneration the user asked
// for is reported; an automatic first-turn title stays quiet.
func (s *Service) applySessionTitle(sessionID, title string, origin titleSampleOrigin) (agentproto.Session, agentproto.IndexSnapshot, error) {
	updated, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.Title = title
		st.TitleAuto = false
		st.TitlePending = false
	})
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	if origin == titleSampleManual {
		s.emitTitleEvent(agentproto.TitleEvent{Kind: agentproto.TitleEventSingle, SessionID: sessionID, Status: agentproto.TitleStatusUpdated})
	}
	return updated, snap, nil
}

// firstUserPromptTitleInTurns names a session after its first user message
// when no title generator is available.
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

// regenerateSessionTitle starts one title sample. Its origin decides whether
// the result is guarded like an automatic first-turn title and whether the
// outcome is reported to the user.
func (s *Service) regenerateSessionTitle(ctx context.Context, sessionID string, origin titleSampleOrigin) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	if sess.IsCreation() {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("Creation Mode sessions keep their title")
	}
	if s.sessionTitleSampleInFlight(sessionID) {
		current, _, _ := s.store.FindSession(sessionID)
		return current, s.Index(), nil
	}
	plan := s.autoTitlePlan(sess)
	applyOrKeep := func(title string) (agentproto.Session, agentproto.IndexSnapshot, error) {
		updated, snap, err := s.applySessionTitle(sess.ID, title, origin)
		if err != nil {
			return sess, s.Index(), nil
		}
		return updated, snap, nil
	}
	engine := sess.EffectiveEngine()
	codexNative := plan.kind == titleGeneratorNative && engine == agentproto.EngineCodex
	// startGateway asks the configured AI provider in the background. The
	// conversation is read when the sample starts, so a native sample that
	// succeeds never pays for the read.
	startGateway := func() (agentproto.Session, agentproto.IndexSnapshot, bool) {
		if !plan.hasGateway() {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, false
		}
		return s.startGatewaySessionTitle(sess, s.manualTitleConversation(ctx, sess, proj), plan.gateway, origin)
	}
	// firstPromptTitle names a session after its first user message when no
	// model is available to write a title. It reports whether the engine
	// stores its turns locally.
	firstPromptTitle := func() (string, bool) {
		turns, _, handled := s.loadLocalPersistedTurns(sess)
		if !handled {
			return "", false
		}
		return firstUserPromptTitleInTurns(sess, turns), true
	}

	if plan.kind == titleGeneratorNative && engine == agentproto.EngineClaude {
		// Claude's CLI names its own sessions.
		if title, genErr := s.sampleClaudeSessionTitle(ctx, sess); genErr == nil && title != "" {
			return applyOrKeep(title)
		}
		if updated, snap, started := startGateway(); started {
			return updated, snap, nil
		}
		if title, handled := firstPromptTitle(); handled {
			if title == "" {
				return sess, s.Index(), nil
			}
			return applyOrKeep(title)
		}
		return sess, s.Index(), nil
	}
	if !codexNative {
		// The user asked for a new title, so the gateway does not wait for an
		// engine's own service to name the session.
		if updated, snap, started := startGateway(); started {
			return updated, snap, nil
		}
		if title, handled := firstPromptTitle(); handled {
			if title == "" {
				return sess, s.Index(), nil
			}
			return applyOrKeep(title)
		}
	}

	threadID := sess.ActiveNativeThreadID()
	sd, ok := s.codexSamplingDriver()
	if threadID == "" || !ok || !s.ProtocolProfile().SupportsPromptSuggestion {
		if updated, snap, started := startGateway(); started {
			return updated, snap, nil
		}
		if threadID == "" {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("session has no Codex thread to title yet")
		}
		if !s.ProtocolProfile().SupportsPromptSuggestion {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("this Codex version does not support title generation")
		}
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("codex driver unavailable")
	}
	turnID, err := sd.LatestCompletedTurnID(ctx, sess, proj)
	if err != nil || turnID == "" {
		if updated, snap, started := startGateway(); started {
			return updated, snap, nil
		}
		if err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("session has no completed turn to title yet")
	}
	s.invalidatePromptSuggestion(sessionID)
	updated, snap, started := s.startSessionTitleSample(
		titleSampleRequest{
			session:       sess,
			threadID:      threadID,
			turnID:        turnID,
			plan:          plan,
			prompt:        s.sessionTitlePrompt(sess, true),
			previousTitle: sess.Title,
			origin:        origin,
			conversation:  func() []auxMessage { return s.manualTitleConversation(context.Background(), sess, proj) },
		},
	)
	if !started {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("session title generation could not start")
	}
	return updated, snap, nil
}

// maybeGenerateSessionTitle replaces a first-prompt placeholder title after a
// completed turn. It reports whether the engine's own thread sampler is now
// running for the session, so the caller can keep the prompt suggestion sample
// off the same thread. queuedTurn says a queued turn starts next; the thread
// sampler only admits an idle source thread, so that turn retries instead.
func (s *Service) maybeGenerateSessionTitle(sess agentproto.Session, threadID, turnID string, outcome TurnOutcome, queuedTurn bool) bool {
	if sess.ID == "" || turnID == "" ||
		sess.IsCreation() || sess.ArchivedAt != nil || !sess.TitleAuto {
		return false
	}
	if source, running := s.runningTitleSource(sess.ID); running {
		return source == auxSourceNative && sess.EffectiveEngine() == agentproto.EngineCodex
	}

	// The completion snapshot can be stale after a concurrent rename or archive.
	current, _, found := s.store.FindSession(sess.ID)
	if !found || current.ArchivedAt != nil || !current.TitleAuto {
		return false
	}
	plan := s.autoTitlePlan(current)
	reserve := func() bool { return s.reserveSessionTitleAttempt(current.ID) }
	switch {
	case plan.kind == titleGeneratorGateway:
		if reserve() {
			s.startGatewaySessionTitle(current, s.backgroundConversation(current, outcome), plan.gateway, titleSampleAuto)
		}
	case plan.kind == titleGeneratorNative && current.EffectiveEngine() == agentproto.EngineClaude:
		if reserve() {
			s.maybeGenerateClaudeSessionTitle(current, outcome, plan)
		}
	case plan.kind == titleGeneratorNative && current.EffectiveEngine() == agentproto.EngineCodex:
		if queuedTurn {
			return false
		}
		_, canSample := s.codexSamplingDriver()
		if threadID == "" || !canSample || !s.ProtocolProfile().SupportsPromptSuggestion {
			if plan.hasGateway() && reserve() {
				s.startGatewaySessionTitle(current, s.backgroundConversation(current, outcome), plan.gateway, titleSampleAuto)
			}
			return false
		}
		if !reserve() {
			return false
		}
		_, _, started := s.startSessionTitleSample(
			titleSampleRequest{
				session:       current,
				threadID:      threadID,
				turnID:        turnID,
				plan:          plan,
				prompt:        s.sessionTitlePrompt(current, false),
				previousTitle: current.Title,
				origin:        titleSampleAuto,
				conversation:  func() []auxMessage { return s.backgroundConversation(current, outcome) },
			},
		)
		return started
	}
	return false
}

// startGatewaySessionTitle titles sess with a background completion on the
// configured AI provider.
func (s *Service) startGatewaySessionTitle(sess agentproto.Session, conv []auxMessage, gw gatewayAuxSource, origin titleSampleOrigin) (agentproto.Session, agentproto.IndexSnapshot, bool) {
	if gw.chat == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false
	}
	sampleCtx, cancel := context.WithTimeout(context.Background(), gatewayAuxTimeout)
	entry := &inFlightTitleSample{
		reqID:     fmt.Sprintf("kong-title-gateway-%d", s.turnRT.titleSeq.Add(1)),
		cancel:    cancel,
		done:      make(chan struct{}),
		source:    auxSourceGateway,
		startedAt: time.Now(),
	}
	updated, snap, began := s.beginSessionTitleSample(sess.ID, entry)
	if !began {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false
	}

	go func() {
		defer entry.finish()
		defer cancel()
		title, genErr := gatewaySessionTitle(sampleCtx, s.sessionTitlePrompt(sess, origin == titleSampleManual), conv, gw)
		s.finishSessionTitleSample(sess.ID, entry, title, sess.Title, origin, genErr, auxSourceGateway)
	}()
	return updated, snap, true
}

func (s *Service) maybeGenerateClaudeSessionTitle(current agentproto.Session, outcome TurnOutcome, plan titlePlan) {
	sampleCtx, cancel := context.WithTimeout(context.Background(), sessionTitleSampleTimeout)
	entry := &inFlightTitleSample{
		reqID:     fmt.Sprintf("kong-claude-title-%d", s.turnRT.titleSeq.Add(1)),
		cancel:    cancel,
		done:      make(chan struct{}),
		source:    auxSourceNative,
		startedAt: time.Now(),
	}
	if _, _, began := s.beginSessionTitleSample(current.ID, entry); !began {
		return
	}

	prevTitle := current.Title
	go func() {
		defer entry.finish()
		defer cancel()
		title, genErr := s.sampleClaudeSessionTitle(sampleCtx, current)
		source := auxSourceNative
		if genErr != nil || title == "" {
			if plan.hasGateway() {
				source = auxSourceGateway
				title, genErr = gatewaySessionTitle(context.Background(), s.sessionTitlePrompt(current, false), s.backgroundConversation(current, outcome), plan.gateway)
			}
		}
		if genErr != nil || title == "" {
			hist := s.loadLocalHistory(LocalHistoryNamespaceClaude, current.ID)
			for _, t := range hist.Turns {
				for _, it := range t.Items {
					if it.Kind == "user" && strings.TrimSpace(it.Text) != "" {
						title = deriveSessionTitle(agentproto.StripConversationContext(it.Text, current))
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
		s.finishSessionTitleSample(current.ID, entry, title, prevTitle, titleSampleAuto, genErr, source)
	}()
}

// sampleClaudeSessionTitle runs the Claude CLI title generation.
func (s *Service) sampleClaudeSessionTitle(ctx context.Context, sess agentproto.Session) (string, error) {
	drv, ok := s.DriverForProfile(sess.UserSelection)
	if !ok || drv == nil {
		return "", ErrUnsupportedCapability
	}
	tg, ok := drv.(SessionTitleGenerator)
	if !ok {
		return "", ErrUnsupportedCapability
	}
	return tg.GenerateSessionTitle(ctx, sess, false)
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

// titleSampleRequest describes one title sample that runs on the Codex thread
// sampler.
type titleSampleRequest struct {
	session       agentproto.Session
	threadID      string
	turnID        string
	plan          titlePlan
	prompt        string
	previousTitle string
	origin        titleSampleOrigin
	// conversation supplies the messages a gateway fallback reads. It runs
	// only when the native sample fails.
	conversation func() []auxMessage
}

// startSessionTitleSample titles req.session with the Codex thread sampler and
// asks the gateway for a title when that sample fails and the plan allows it.
func (s *Service) startSessionTitleSample(req titleSampleRequest) (agentproto.Session, agentproto.IndexSnapshot, bool) {
	sd, ok := s.codexSamplingDriver()
	if !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false
	}

	sess := req.session
	reqID := fmt.Sprintf("kong-title-%d", s.turnRT.titleSeq.Add(1))
	sampleCtx, cancel := context.WithTimeout(context.Background(), sessionTitleSampleTimeout)
	entry := &inFlightTitleSample{
		reqID:     reqID,
		cancel:    cancel,
		done:      make(chan struct{}),
		source:    auxSourceNative,
		startedAt: time.Now(),
	}
	updated, snap, began := s.beginSessionTitleSample(sess.ID, entry)
	if !began {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false
	}
	epoch := s.sessionTurnEpoch(sess.ID)

	go func() {
		defer entry.finish()
		defer cancel()
		res, genErr := sd.SampleThreadText(sampleCtx, ThreadSampleRequest{
			RequestID:      reqID,
			SessionID:      sess.ID,
			ThreadID:       req.threadID,
			ExpectedTurnID: req.turnID,
			Prompt:         req.prompt,
			Effort:         "low",
		})
		title := ""
		if genErr == nil {
			if res.SourceTurnID != "" && res.SourceTurnID != req.turnID {
				genErr = errors.New("title sample came from a different turn")
			} else {
				title = SanitizeGeneratedSessionTitle(res.Text)
			}
			if title == "" && genErr == nil {
				genErr = errors.New("empty generated title")
			}
		}
		source := auxSourceNative
		if genErr != nil && req.plan.hasGateway() {
			source = auxSourceGateway
			title, genErr = gatewaySessionTitle(context.Background(), req.prompt, req.conversation(), req.plan.gateway)
		}
		if genErr != nil && req.origin == titleSampleAuto && s.sessionTurnEpoch(sess.ID) != epoch {
			// A newer turn interrupted the sample. The turn that follows
			// retries, so the attempt is not counted as a generator failure.
			s.refundSessionTitleAttempt(sess.ID)
		}
		s.finishSessionTitleSample(sess.ID, entry, title, req.previousTitle, req.origin, genErr, source)
	}()

	return updated, snap, true
}

func (s *Service) finishSessionTitleSample(sessionID string, entry *inFlightTitleSample, title, previousTitle string, origin titleSampleOrigin, genErr error, source auxSource) {
	s.turnRT.runtimeMu.Lock()
	attempt := s.turnRT.titleAttempts[sessionID]
	s.turnRT.runtimeMu.Unlock()
	status, errText := "superseded", ""
	// One record per sample keeps a failed title or a slow generator visible
	// in the server log without exposing message text.
	defer func() {
		latencyMs := int64(0)
		if !entry.startedAt.IsZero() {
			latencyMs = time.Since(entry.startedAt).Milliseconds()
		}
		s.diagEvent("agent", "session.title_sample", map[string]any{
			"session_id": sessionID,
			"origin":     origin.String(),
			"source":     string(source),
			"status":     status,
			"attempt":    attempt,
			"latency_ms": latencyMs,
			"error":      errText,
		})
	}()
	if !s.removeSessionTitleSample(sessionID, entry) {
		// A rename or a newer sample superseded this result.
		return
	}
	// Only a regeneration the user asked for is reported back; the automatic
	// first-turn title stays quiet.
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
	if genErr != nil || title == "" {
		s.clearSessionTitlePending(sessionID)
		if genErr == nil {
			genErr = errors.New("empty generated title")
		}
		report(agentproto.TitleStatusFailed, genErr.Error())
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
	if origin == titleSampleAuto {
		if !current.TitleAuto || strings.TrimSpace(current.Title) != strings.TrimSpace(previousTitle) {
			status = "dropped"
			s.clearSessionTitlePending(sessionID)
			return
		}
	}
	if strings.TrimSpace(current.Title) == title {
		if origin == titleSampleAuto && current.TitleAuto {
			if _, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
				st.TitleAuto = false
				st.TitlePending = false
			}); err == nil {
				s.notifyIndexChanged(snap)
			}
		} else {
			s.clearSessionTitlePending(sessionID)
		}
		report(agentproto.TitleStatusUnchanged, "")
		return
	}

	renameCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, _, err := s.RenameSession(renameCtx, sessionID, title); err != nil {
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

// refundSessionTitleAttempt returns an attempt spent on a sample that a newer
// turn interrupted, so only the generator's own failures count.
func (s *Service) refundSessionTitleAttempt(sessionID string) {
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.titleAttempts[sessionID] > 0 {
		s.turnRT.titleAttempts[sessionID]--
	}
	s.turnRT.runtimeMu.Unlock()
}

// runningTitleSource reports which generator runs the session's title sample.
func (s *Service) runningTitleSource(sessionID string) (auxSource, bool) {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	entry := s.turnRT.titleSamples[sessionID]
	if entry == nil {
		return "", false
	}
	return entry.source, true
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

func (s *Service) cancelSessionTitleSample(sessionID string) {
	s.turnRT.runtimeMu.Lock()
	entry := s.turnRT.titleSamples[sessionID]
	if entry != nil {
		delete(s.turnRT.titleSamples, sessionID)
	}
	s.turnRT.runtimeMu.Unlock()
	if entry != nil {
		entry.cancel()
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
