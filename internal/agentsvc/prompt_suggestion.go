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
	promptSampleTimeout        = 20 * time.Second
	promptSampleCancelTimeout  = 2 * time.Second

	// PromptSuggestionPrompt instructs Codex to emit a concise next user prompt without tool calls.
	PromptSuggestionPrompt = "Predict the next message the user will send in this conversation. Reply with only that message, written as the user would type it, in under 20 words. Do not use tools. If there is no clear next step, reply with nothing."
)

type inFlightPromptSample struct {
	turnID string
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
	return emitNow
}

func (s *Service) emitPendingDriverPromptSuggestion(sessionID, turnID, threadID string) {
	if s == nil || sessionID == "" {
		return
	}
	isFake := s.isFakeEngineSession(sessionID)
	s.turnRT.runtimeMu.Lock()
	if !s.turnRT.experimentalCfg.PromptSuggestions && !isFake {
		delete(s.turnRT.pendingDriverSugg, sessionID)
		s.turnRT.runtimeMu.Unlock()
		return
	}
	ps, ok := s.turnRT.pendingDriverSugg[sessionID]
	if ok {
		delete(s.turnRT.pendingDriverSugg, sessionID)
	}
	active := s.turnRT.activeTurnBySession[sessionID] != "" || s.turnRT.startingTurnBySession[sessionID] != nil
	s.turnRT.runtimeMu.Unlock()
	if !ok || active || ps.Text == "" || ps.TurnID == "" || (turnID != "" && ps.TurnID != turnID) {
		return
	}
	if s.hasHeldTurnCompletion(sessionID) || s.hasQueuedTurns(sessionID) || s.hasBackgroundWorkForSession(sessionID, time.Now()) {
		return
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

func (s *Service) maybeSamplePromptSuggestion(sess agentproto.Session, threadID, turnID string) {
	if sess.ID == "" || threadID == "" || turnID == "" || sess.IsCreation() || sess.ArchivedAt != nil || sess.EffectiveEngine() != agentproto.EngineCodex {
		return
	}
	if s.hasHeldTurnCompletion(sess.ID) || s.hasQueuedTurns(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now()) {
		return
	}
	sd, ok := s.codexSamplingDriver()
	if !ok || !s.ProtocolProfile().SupportsPromptSuggestion {
		return
	}

	s.turnRT.runtimeMu.Lock()
	if !s.turnRT.experimentalCfg.PromptSuggestions ||
		s.turnRT.activeTurnBySession[sess.ID] != "" ||
		s.turnRT.startingTurnBySession[sess.ID] != nil {
		s.turnRT.runtimeMu.Unlock()
		return
	}
	prevJob := s.invalidatePromptSuggestionLocked(sess.ID, true)
	reqID := fmt.Sprintf("kong-sample-%d", s.turnRT.sampleSeq.Add(1))
	sampleCtx, cancel := context.WithTimeout(context.Background(), promptSampleTimeout)
	entry := &inFlightPromptSample{
		turnID: turnID,
		reqID:  reqID,
		cancel: cancel,
	}
	if s.turnRT.inFlightSamples == nil {
		s.turnRT.inFlightSamples = make(map[string]*inFlightPromptSample)
	}
	s.turnRT.inFlightSamples[sess.ID] = entry
	s.turnRT.runtimeMu.Unlock()

	s.finishCancelPromptSample(prevJob)

	go func() {
		defer cancel()
		res, err := sd.SampleThreadText(sampleCtx, ThreadSampleRequest{
			RequestID:      reqID,
			SessionID:      sess.ID,
			ThreadID:       threadID,
			ExpectedTurnID: turnID,
			Prompt:         PromptSuggestionPrompt,
			Effort:         "low",
		})

		var clean string
		var mismatch bool
		if err == nil {
			if res.SourceTurnID != "" && res.SourceTurnID != turnID {
				mismatch = true
			}
			if !mismatch {
				clean = strings.TrimSpace(res.Text)
			}
		}

		stored := false
		// Takes runtimeMu itself, so it has to run before the lock below.
		repeats := s.RepeatsAttachmentPromptSuggestion(sess.ID, clean)
		s.turnRT.runtimeMu.Lock()
		if s.turnRT.inFlightSamples[sess.ID] == entry {
			delete(s.turnRT.inFlightSamples, sess.ID)
			if err == nil && !mismatch && clean != "" && !repeats &&
				s.turnRT.experimentalCfg.PromptSuggestions &&
				s.turnRT.activeTurnBySession[sess.ID] == "" &&
				s.turnRT.startingTurnBySession[sess.ID] == nil {
				if s.turnRT.promptSuggestions == nil {
					s.turnRT.promptSuggestions = make(map[string]agentproto.PromptSuggestion)
				}
				s.turnRT.promptSuggestions[sess.ID] = agentproto.PromptSuggestion{
					TurnID: turnID,
					Text:   clean,
				}
				stored = true
			}
		}
		s.turnRT.runtimeMu.Unlock()

		if !stored {
			return
		}
		curSess, _, found := s.store.FindSession(sess.ID)
		if !found || curSess.IsCreation() || curSess.ArchivedAt != nil {
			s.invalidatePromptSuggestion(sess.ID)
			return
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:      "prompt_suggestion",
			SessionID: sess.ID,
			ThreadID:  threadID,
			TurnID:    turnID,
			Text:      clean,
		})
	}()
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
