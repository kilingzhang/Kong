//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"time"
)

const (
	agentExperimentalConfigKey = "agent_experimental"
	// promptSampleTimeout bounds one suggestion sample on either source. Codex
	// gives up on thread/sample after 30 seconds, so waiting longer only delays
	// the gateway fallback, and a prediction that arrives later is of little use.
	promptSampleTimeout       = 28 * time.Second
	promptSampleCancelTimeout = 2 * time.Second

	// PromptSuggestionPrompt instructs Codex to emit a concise next user prompt without tool calls.
	PromptSuggestionPrompt = "Predict the next message the user will send in this conversation. Reply with only that message, written as the user would type it, in under 20 words. Do not use tools. If there is no clear next step, reply with nothing."
)

type inFlightPromptSample struct {
	turnID    string
	startedAt time.Time
	// gateway marks a sample that runs on the configured AI provider instead
	// of the engine's own thread sampler.
	gateway bool
	// reqID names the native thread sample. It is empty for a gateway sample,
	// which leaves nothing for CancelThreadSample to cancel.
	reqID  string
	cancel context.CancelFunc
}

func (s *Service) initExperimentalConfig() {
	var cfg agentproto.ExperimentalConfig
	if !s.readConfigJSON(agentExperimentalConfigKey, &cfg) {
		return
	}
	s.turnRT.runtimeMu.Lock()
	s.turnRT.experimentalCfg = cfg
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) persistExperimentalConfig(cfg agentproto.ExperimentalConfig) {
	_ = s.writeConfigJSON(agentExperimentalConfigKey, cfg)
}

// ExperimentalStatus reports the active experimental switches and negotiated protocol support.
func (s *Service) ExperimentalStatus() agentproto.ExperimentalState {
	prof := s.ProtocolProfile()
	s.turnRT.runtimeMu.Lock()
	cfg := s.turnRT.experimentalCfg
	s.turnRT.runtimeMu.Unlock()
	return agentproto.ExperimentalState{
		Config:                   cfg,
		SupportsPromptSuggestion: prof.SupportsPromptSuggestion,
	}
}

// ConfigureExperimental persists and applies experimental runtime settings.
func (s *Service) ConfigureExperimental(cfg agentproto.ExperimentalConfig) agentproto.ExperimentalState {
	var cancels []cancelPromptSampleJob
	s.turnRT.runtimeMu.Lock()
	s.turnRT.experimentalCfg = cfg
	if !cfg.PromptSuggestions {
		cancels = s.takeAllPromptSamplesLocked(true)
	}
	s.turnRT.runtimeMu.Unlock()
	s.persistExperimentalConfig(cfg)
	s.finishCancelPromptSamples(cancels)
	return s.ExperimentalStatus()
}

// PromptSuggestionsEnabled reports whether opt-in next-prompt prediction is enabled.
func (s *Service) PromptSuggestionsEnabled() bool {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.experimentalCfg.PromptSuggestions
}

// SetPromptSuggestionsEnabled updates in-memory prompt prediction enablement and cancels pending work when disabled.
func (s *Service) SetPromptSuggestionsEnabled(enabled bool) {
	var cancels []cancelPromptSampleJob
	s.turnRT.runtimeMu.Lock()
	s.turnRT.experimentalCfg.PromptSuggestions = enabled
	if !enabled {
		cancels = s.takeAllPromptSamplesLocked(true)
	}
	s.turnRT.runtimeMu.Unlock()
	s.finishCancelPromptSamples(cancels)
}

func (s *Service) isFakeEngineSession(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	sess, _, ok := s.store.FindSession(sessionID)
	return ok && sess.EffectiveEngine() == agentproto.EngineFake
}

func (s *Service) promptSuggestionForSession(sessionID string) *agentproto.PromptSuggestion {
	if sessionID == "" {
		return nil
	}
	isFake := s.isFakeEngineSession(sessionID)
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if !s.turnRT.experimentalCfg.PromptSuggestions && !isFake {
		return nil
	}
	ps, ok := s.turnRT.promptSuggestions[sessionID]
	if !ok || ps.Text == "" || ps.TurnID == "" {
		return nil
	}
	copyPS := ps
	return &copyPS
}

// PromptSuggestionForHydrate returns the active prompt suggestion for res when the session
// is idle with no queued turns or active work and the suggestion matches the newest turn.
func (s *Service) PromptSuggestionForHydrate(sessionID string, res agentproto.HydrateResult) *agentproto.PromptSuggestion {
	if s == nil || sessionID == "" || res.ActiveTurnID != "" || res.Session.Status != "idle" || res.Session.HasActiveWork() || len(res.QueuedTurns) > 0 || len(res.PendingSystemEvents) > 0 || res.Session.IsCreation() || s.hasHeldTurnCompletion(sessionID) {
		return nil
	}
	ps := s.promptSuggestionForSession(sessionID)
	if ps == nil {
		return nil
	}
	if len(res.Turns) > 0 && res.Turns[len(res.Turns)-1].TurnID != ps.TurnID {
		return nil
	}
	return ps
}

// PromptSuggestionForAttach returns the active prompt suggestion for an idle session when
// handling lightweight attach/replay without full turn hydration.
func (s *Service) PromptSuggestionForAttach(sessionID string) *agentproto.PromptSuggestion {
	if s == nil || sessionID == "" {
		return nil
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.IsCreation() || sess.ArchivedAt != nil || sess.Status != "idle" || sess.HasActiveWork() {
		return nil
	}
	if s.activeTurn(sessionID) != "" || s.hasQueuedTurns(sessionID) || s.hasHeldTurnCompletion(sessionID) || s.hasBackgroundWorkForSession(sessionID, time.Now()) {
		return nil
	}
	return s.promptSuggestionForSession(sessionID)
}

func (s *Service) recordDriverPromptSuggestion(sessionID, turnID, text string) bool {
	clean := strings.TrimSpace(text)
	tid := strings.TrimSpace(turnID)
	if s == nil || sessionID == "" || clean == "" || tid == "" {
		return false
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.IsCreation() || sess.ArchivedAt != nil || sess.IsSubagent() {
		return false
	}
	isFake := sess.EffectiveEngine() == agentproto.EngineFake
	if s.RepeatsAttachmentPromptSuggestion(sessionID, clean) {
		return false
	}
	activeOrHeld := s.hasHeldTurnCompletion(sessionID) || s.hasQueuedTurns(sessionID) || s.hasBackgroundWorkForSession(sessionID, time.Now()) || sess.Status != "idle"

	s.turnRT.runtimeMu.Lock()
	if !s.turnRT.experimentalCfg.PromptSuggestions && !isFake {
		s.turnRT.runtimeMu.Unlock()
		return false
	}
	// A suggestion the driver delivered wins over a sample still running for
	// the same turn, so the composer does not switch texts when it lands.
	superseded := s.invalidatePromptSuggestionLocked(sessionID, false)
	ps := agentproto.PromptSuggestion{TurnID: tid, Text: clean}
	if s.turnRT.promptSuggestions == nil {
		s.turnRT.promptSuggestions = make(map[string]agentproto.PromptSuggestion)
	}
	s.turnRT.promptSuggestions[sessionID] = ps
	emitNow := !activeOrHeld && s.turnRT.activeTurnBySession[sessionID] == "" && s.turnRT.startingTurnBySession[sessionID] == nil
	if emitNow {
		delete(s.turnRT.pendingDriverSugg, sessionID)
	} else {
		if s.turnRT.pendingDriverSugg == nil {
			s.turnRT.pendingDriverSugg = make(map[string]agentproto.PromptSuggestion)
		}
		s.turnRT.pendingDriverSugg[sessionID] = ps
	}
	s.turnRT.runtimeMu.Unlock()
	s.finishCancelPromptSample(superseded)
	return emitNow
}

// emitPendingDriverPromptSuggestion releases a suggestion the driver delivered
// while its turn was still running. It reports whether one was shown.
func (s *Service) emitPendingDriverPromptSuggestion(sessionID, turnID, threadID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	isFake := s.isFakeEngineSession(sessionID)
	s.turnRT.runtimeMu.Lock()
	if !s.turnRT.experimentalCfg.PromptSuggestions && !isFake {
		delete(s.turnRT.pendingDriverSugg, sessionID)
		s.turnRT.runtimeMu.Unlock()
		return false
	}
	ps, ok := s.turnRT.pendingDriverSugg[sessionID]
	if ok {
		delete(s.turnRT.pendingDriverSugg, sessionID)
	}
	active := s.turnRT.activeTurnBySession[sessionID] != "" || s.turnRT.startingTurnBySession[sessionID] != nil
	s.turnRT.runtimeMu.Unlock()
	if !ok || active || ps.Text == "" || ps.TurnID == "" || (turnID != "" && ps.TurnID != turnID) {
		return false
	}
	if s.hasHeldTurnCompletion(sessionID) || s.hasQueuedTurns(sessionID) || s.hasBackgroundWorkForSession(sessionID, time.Now()) {
		return false
	}
	if threadID == "" {
		if sess, _, found := s.store.FindSession(sessionID); found {
			threadID = sess.ActiveNativeThreadID()
		}
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "prompt_suggestion",
		SessionID: sessionID,
		ThreadID:  threadID,
		TurnID:    ps.TurnID,
		Text:      ps.Text,
	})
	return true
}

type cancelPromptSampleJob struct {
	reqID  string
	cancel context.CancelFunc
}

func (s *Service) invalidatePromptSuggestionLocked(sessionID string, clearStored bool) cancelPromptSampleJob {
	if sessionID == "" {
		return cancelPromptSampleJob{}
	}
	if clearStored {
		delete(s.turnRT.promptSuggestions, sessionID)
		delete(s.turnRT.pendingDriverSugg, sessionID)
	}
	entry := s.turnRT.inFlightSamples[sessionID]
	if entry == nil {
		return cancelPromptSampleJob{}
	}
	delete(s.turnRT.inFlightSamples, sessionID)
	return cancelPromptSampleJob{reqID: entry.reqID, cancel: entry.cancel}
}

func (s *Service) takeAllPromptSamplesLocked(clearStored bool) []cancelPromptSampleJob {
	if clearStored {
		clear(s.turnRT.promptSuggestions)
		clear(s.turnRT.pendingDriverSugg)
	}
	if len(s.turnRT.inFlightSamples) == 0 {
		return nil
	}
	out := make([]cancelPromptSampleJob, 0, len(s.turnRT.inFlightSamples))
	for sid, entry := range s.turnRT.inFlightSamples {
		delete(s.turnRT.inFlightSamples, sid)
		if entry != nil {
			out = append(out, cancelPromptSampleJob{reqID: entry.reqID, cancel: entry.cancel})
		}
	}
	return out
}

func (s *Service) codexSamplingDriver() (SamplingDriver, bool) {
	if s == nil {
		return nil, false
	}
	drv, ok := s.DriverForEngine(agentproto.EngineCodex)
	if !ok || drv == nil {
		return nil, false
	}
	sd, ok := drv.(SamplingDriver)
	return sd, ok && sd != nil
}

func (s *Service) finishCancelPromptSample(job cancelPromptSampleJob) {
	if job.cancel != nil {
		job.cancel()
	}
	if job.reqID == "" {
		return
	}
	sd, ok := s.codexSamplingDriver()
	if !ok || !s.ProtocolProfile().SupportsPromptSuggestion {
		return
	}
	go sd.CancelThreadSample(job.reqID)
}

func (s *Service) finishCancelPromptSamples(jobs []cancelPromptSampleJob) {
	if len(jobs) == 0 {
		return
	}
	sd, ok := s.codexSamplingDriver()
	supported := ok && s.ProtocolProfile().SupportsPromptSuggestion
	for _, job := range jobs {
		if job.cancel != nil {
			job.cancel()
		}
		if job.reqID != "" && supported {
			go sd.CancelThreadSample(job.reqID)
		}
	}
}

func (s *Service) invalidatePromptSuggestion(sessionID string) {
	if sessionID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	job := s.invalidatePromptSuggestionLocked(sessionID, true)
	s.turnRT.runtimeMu.Unlock()
	s.finishCancelPromptSample(job)
}

func (s *Service) cancelAllPromptSuggestions() {
	s.turnRT.runtimeMu.Lock()
	jobs := s.takeAllPromptSamplesLocked(true)
	s.turnRT.runtimeMu.Unlock()
	s.finishCancelPromptSamples(jobs)
}

// suggestionPlan decides where a session's next prompt is predicted.
type suggestionPlan struct {
	gateway gatewayAuxSource
	// gatewayOnly skips the engine's own sampler. An engine without one always
	// predicts on the gateway, and Codex joins it when the provider names a
	// dedicated background model.
	gatewayOnly bool
}

func (p suggestionPlan) hasGateway() bool { return p.gateway.chat != nil }

func (s *Service) suggestionPlan(sess agentproto.Session) suggestionPlan {
	plan := suggestionPlan{gatewayOnly: sess.EffectiveEngine() != agentproto.EngineCodex}
	plan.gateway, _ = s.gatewayAuxSource()
	if plan.gateway.dedicated {
		plan.gatewayOnly = true
	}
	return plan
}

// maybeSamplePromptSuggestion predicts the user's next message once a turn
// settles. Codex samples its own thread, except while the title sample occupies
// the thread or when the gateway is the dedicated source; every other engine
// predicts on the gateway. A suggestion the driver already delivered for the
// turn is kept as is.
func (s *Service) maybeSamplePromptSuggestion(sess agentproto.Session, threadID, turnID string, outcome TurnOutcome, nativeTitleSample, driverSuggested bool) {
	if sess.ID == "" || turnID == "" || sess.IsCreation() || sess.ArchivedAt != nil ||
		sess.IsSubagent() || sess.EffectiveEngine() == agentproto.EngineFake || driverSuggested {
		return
	}
	if s.hasHeldTurnCompletion(sess.ID) || s.hasQueuedTurns(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now()) {
		return
	}
	plan := s.suggestionPlan(sess)
	codexNative := sess.EffectiveEngine() == agentproto.EngineCodex && !plan.gatewayOnly
	if !codexNative && !plan.hasGateway() {
		return
	}
	if codexNative && !nativeTitleSample {
		_, ok := s.codexSamplingDriver()
		if threadID != "" && ok && s.ProtocolProfile().SupportsPromptSuggestion {
			s.startCodexPromptSample(sess, threadID, turnID, outcome, plan)
			return
		}
	}
	if plan.hasGateway() {
		s.startGatewayPromptSample(sess, turnID, s.backgroundConversation(sess, outcome), plan.gateway)
	}
}

// driverPromptSuggestionForTurn reports whether the driver already delivered a
// suggestion for turnID. Samples only start after a turn settles, so a stored
// suggestion for the settling turn can only have come from the driver.
func (s *Service) driverPromptSuggestionForTurn(sessionID, turnID string) bool {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	ps := s.turnRT.promptSuggestions[sessionID]
	return turnID != "" && ps.TurnID == turnID && ps.Text != ""
}

// startCodexPromptSample predicts the next message with Codex's thread sampler.
// A sample that fails or answers for another turn is retried on the gateway.
func (s *Service) startCodexPromptSample(sess agentproto.Session, threadID, turnID string, outcome TurnOutcome, plan suggestionPlan) {
	sd, ok := s.codexSamplingDriver()
	if !ok {
		return
	}
	entry, sampleCtx, began := s.beginPromptSample(sess.ID, turnID, false, promptSampleTimeout)
	if !began {
		return
	}
	epoch := s.sessionTurnEpoch(sess.ID)

	go func() {
		defer entry.cancel()
		res, err := sd.SampleThreadText(sampleCtx, ThreadSampleRequest{
			RequestID:      entry.reqID,
			SessionID:      sess.ID,
			ThreadID:       threadID,
			ExpectedTurnID: turnID,
			Prompt:         PromptSuggestionPrompt,
			Effort:         "low",
		})

		clean, cause := "", ""
		if err != nil {
			cause = err.Error()
		} else if res.SourceTurnID != "" && res.SourceTurnID != turnID {
			cause = "suggestion sample came from a different turn"
		} else {
			// Empty text is the model's own answer that it sees no clear next
			// step, so it is kept instead of retried.
			clean = strings.TrimSpace(res.Text)
		}
		if cause != "" {
			s.releasePromptSample(sess.ID, entry, cause)
			// A newer turn owns the session now and samples again once it
			// settles. Retrying the old turn would cancel that sample.
			if s.sessionTurnEpoch(sess.ID) == epoch && plan.hasGateway() {
				s.startGatewayPromptSample(sess, turnID, s.backgroundConversation(sess, outcome), plan.gateway)
			}
			return
		}
		s.storePromptSample(sess.ID, threadID, turnID, clean, entry)
	}()
}

// startGatewayPromptSample predicts the next message with a background
// completion on the configured AI provider.
func (s *Service) startGatewayPromptSample(sess agentproto.Session, turnID string, conv []auxMessage, gw gatewayAuxSource) {
	if gw.chat == nil || len(conv) == 0 {
		return
	}
	entry, sampleCtx, began := s.beginPromptSample(sess.ID, turnID, true, promptSampleTimeout)
	if !began {
		return
	}

	go func() {
		defer entry.cancel()
		text, err := gatewayPromptSuggestion(sampleCtx, conv, gw)
		if err != nil {
			s.releasePromptSample(sess.ID, entry, err.Error())
			return
		}
		s.storePromptSample(sess.ID, "", turnID, text, entry)
	}()
}

// beginPromptSample registers the session's running suggestion sample and
// cancels the sample it replaces. It reports false when suggestions are off or
// a turn is starting.
func (s *Service) beginPromptSample(sessionID, turnID string, gateway bool, timeout time.Duration) (*inFlightPromptSample, context.Context, bool) {
	s.turnRT.runtimeMu.Lock()
	if !s.turnRT.experimentalCfg.PromptSuggestions ||
		s.turnRT.activeTurnBySession[sessionID] != "" ||
		s.turnRT.startingTurnBySession[sessionID] != nil {
		s.turnRT.runtimeMu.Unlock()
		return nil, nil, false
	}
	prevJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	sampleCtx, cancel := context.WithTimeout(context.Background(), timeout)
	entry := &inFlightPromptSample{
		turnID:    turnID,
		startedAt: time.Now(),
		gateway:   gateway,
		cancel:    cancel,
	}
	if !gateway {
		entry.reqID = fmt.Sprintf("kong-sample-%d", s.turnRT.sampleSeq.Add(1))
	}
	if s.turnRT.inFlightSamples == nil {
		s.turnRT.inFlightSamples = make(map[string]*inFlightPromptSample)
	}
	s.turnRT.inFlightSamples[sessionID] = entry
	s.turnRT.runtimeMu.Unlock()

	s.finishCancelPromptSample(prevJob)
	return entry, sampleCtx, true
}

// releasePromptSample drops a sample that produced nothing and records why.
func (s *Service) releasePromptSample(sessionID string, entry *inFlightPromptSample, cause string) {
	status := "superseded"
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.inFlightSamples[sessionID] == entry {
		delete(s.turnRT.inFlightSamples, sessionID)
		status = "failed"
	}
	s.turnRT.runtimeMu.Unlock()
	if status != "superseded" {
		s.diagPromptSample(sessionID, entry, status, truncateRunes(cause, 300))
	}
}

// storePromptSample keeps a finished sample's text while the session is still
// idle on the same turn, then announces it.
func (s *Service) storePromptSample(sessionID, threadID, turnID, text string, entry *inFlightPromptSample) {
	clean := strings.TrimSpace(text)
	// Takes runtimeMu itself, so it has to run before the lock below.
	repeats := s.RepeatsAttachmentPromptSuggestion(sessionID, clean)
	status, stored := "superseded", false
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.inFlightSamples[sessionID] == entry {
		delete(s.turnRT.inFlightSamples, sessionID)
		status = "empty"
		switch {
		case clean == "":
		case repeats,
			!s.turnRT.experimentalCfg.PromptSuggestions,
			s.turnRT.activeTurnBySession[sessionID] != "",
			s.turnRT.startingTurnBySession[sessionID] != nil:
			status = "skipped"
		default:
			if s.turnRT.promptSuggestions == nil {
				s.turnRT.promptSuggestions = make(map[string]agentproto.PromptSuggestion)
			}
			s.turnRT.promptSuggestions[sessionID] = agentproto.PromptSuggestion{
				TurnID: turnID,
				Text:   clean,
			}
			status, stored = "stored", true
		}
	}
	s.turnRT.runtimeMu.Unlock()
	s.diagPromptSample(sessionID, entry, status, "")
	if !stored {
		return
	}
	curSess, _, found := s.store.FindSession(sessionID)
	if !found || curSess.IsCreation() || curSess.ArchivedAt != nil {
		s.invalidatePromptSuggestion(sessionID)
		return
	}
	if threadID == "" {
		threadID = curSess.ActiveNativeThreadID()
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "prompt_suggestion",
		SessionID: sessionID,
		ThreadID:  threadID,
		TurnID:    turnID,
		Text:      clean,
	})
}

// diagPromptSample records one suggestion sample's outcome. It carries the
// outcome and its latency, never the predicted text.
func (s *Service) diagPromptSample(sessionID string, entry *inFlightPromptSample, status, errText string) {
	source := auxSourceNative
	if entry.gateway {
		source = auxSourceGateway
	}
	latencyMs := int64(0)
	if !entry.startedAt.IsZero() {
		latencyMs = time.Since(entry.startedAt).Milliseconds()
	}
	s.diagEvent("agent", "session.suggestion_sample", map[string]any{
		"session_id": sessionID,
		"source":     string(source),
		"status":     status,
		"latency_ms": latencyMs,
		"error":      errText,
	})
}

func (s *Service) applyServerPredictionText(threadID, sourceTurnID, rawText string) {
	if threadID == "" || sourceTurnID == "" {
		return
	}
	clean := strings.TrimSpace(rawText)
	if clean == "" {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadID(threadID)
	if !ok || sess.IsCreation() || sess.ArchivedAt != nil {
		return
	}
	if s.RepeatsAttachmentPromptSuggestion(sess.ID, clean) {
		return
	}

	var prevJob cancelPromptSampleJob
	stored := false
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.experimentalCfg.PromptSuggestions &&
		s.turnRT.activeTurnBySession[sess.ID] == "" &&
		s.turnRT.startingTurnBySession[sess.ID] == nil {
		prevJob = s.invalidatePromptSuggestionLocked(sess.ID, false)
		if s.turnRT.promptSuggestions == nil {
			s.turnRT.promptSuggestions = make(map[string]agentproto.PromptSuggestion)
		}
		s.turnRT.promptSuggestions[sess.ID] = agentproto.PromptSuggestion{
			TurnID: sourceTurnID,
			Text:   clean,
		}
		stored = true
	}
	s.turnRT.runtimeMu.Unlock()

	s.finishCancelPromptSample(prevJob)
	if !stored {
		return
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "prompt_suggestion",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    sourceTurnID,
		Text:      clean,
	})
}

func (s *Service) recordLastTurnUserPrompt(sessionID, turnID, rawPrompt string, hasAttachments bool, sess agentproto.Session) {
	if s == nil || sessionID == "" {
		return
	}
	clean := strings.TrimSpace(agentproto.StripConversationContext(rawPrompt, sess))
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.lastTurnPromptBySession == nil {
		s.turnRT.lastTurnPromptBySession = make(map[string]lastTurnUserPrompt)
	}
	s.turnRT.lastTurnPromptBySession[sessionID] = lastTurnUserPrompt{
		TurnID:         strings.TrimSpace(turnID),
		Text:           clean,
		HasAttachments: hasAttachments,
	}
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) clearLastTurnUserPrompt(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.lastTurnPromptBySession, sessionID)
	s.turnRT.runtimeMu.Unlock()
}

// RepeatsAttachmentPromptSuggestion reports whether suggestion merely echoes the latest user
// prompt when that turn carried file or image attachments (T3 Code #46759).
func (s *Service) RepeatsAttachmentPromptSuggestion(sessionID, suggestion string) bool {
	cleanSugg := strings.TrimSpace(suggestion)
	if s == nil || sessionID == "" || cleanSugg == "" {
		return false
	}
	s.turnRT.runtimeMu.Lock()
	rec, ok := s.turnRT.lastTurnPromptBySession[sessionID]
	s.turnRT.runtimeMu.Unlock()
	if ok {
		return rec.HasAttachments && rec.Text != "" && strings.EqualFold(rec.Text, cleanSugg)
	}
	sess, _, found := s.store.FindSession(sessionID)
	if !found {
		return false
	}
	ns, okNS := s.localHistoryNamespaceForSession(sess)
	if !okNS {
		return false
	}
	hist := s.loadSharedLocalHistory(ns, sessionID)
	if len(hist.Turns) == 0 {
		return false
	}
	lastTurn := hist.Turns[len(hist.Turns)-1]
	for i := len(lastTurn.Items) - 1; i >= 0; i-- {
		it := lastTurn.Items[i]
		if it.Kind != "user" {
			continue
		}
		hasAtt := len(it.Attachments) > 0 || len(it.Media) > 0
		if !hasAtt {
			return false
		}
		cleanUser := strings.TrimSpace(agentproto.StripConversationContext(it.Text, sess))
		return cleanUser != "" && strings.EqualFold(cleanUser, cleanSugg)
	}
	return false
}
