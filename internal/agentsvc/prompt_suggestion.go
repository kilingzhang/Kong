//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

const (
	agentExperimentalConfigFile = "agent_experimental.json"
	promptSampleTimeout         = 20 * time.Second
	promptSampleCancelTimeout   = 2 * time.Second

	// PromptSuggestionPrompt instructs Codex to emit a concise next user prompt without tool calls.
	PromptSuggestionPrompt = "Predict the next message the user will send in this conversation. Reply with only that message, written as the user would type it, in under 20 words. Do not use tools. If there is no clear next step, reply with nothing."
)

type inFlightPromptSample struct {
	turnID string
	reqID  string
	cancel context.CancelFunc
}

type threadSampleParams struct {
	ThreadID       string `json:"threadId"`
	ExpectedTurnID string `json:"expectedTurnId"`
	Prompt         string `json:"prompt"`
	Effort         string `json:"effort,omitempty"`
}

type threadSampleResponse struct {
	ResponseID   string  `json:"responseId"`
	SourceTurnID string  `json:"sourceTurnId"`
	Text         *string `json:"text,omitempty"`
}

func (s *Service) experimentalConfigPath() string {
	if s == nil || s.stateDir == "" {
		return ""
	}
	return filepath.Join(s.stateDir, agentExperimentalConfigFile)
}

func (s *Service) initExperimentalConfig() {
	path := s.experimentalConfigPath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cfg ExperimentalConfig
	if json.Unmarshal(data, &cfg) != nil {
		return
	}
	s.runtimeMu.Lock()
	s.experimentalCfg = cfg
	s.runtimeMu.Unlock()
}

func (s *Service) persistExperimentalConfig(cfg ExperimentalConfig) {
	path := s.experimentalConfigPath()
	if path == "" {
		return
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".codex-experimental-*")
	if err != nil {
		return
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return
	}
	if err := f.Close(); err != nil {
		return
	}
	_ = os.Rename(name, path)
}

// ExperimentalStatus reports the active experimental switches and negotiated protocol support.
func (s *Service) ExperimentalStatus() ExperimentalState {
	prof := s.ProtocolProfile()
	s.runtimeMu.Lock()
	cfg := s.experimentalCfg
	s.runtimeMu.Unlock()
	return ExperimentalState{
		Config:                   cfg,
		SupportsPromptSuggestion: prof.SupportsPromptSuggestion,
	}
}

// ConfigureExperimental persists and applies experimental runtime settings.
func (s *Service) ConfigureExperimental(cfg ExperimentalConfig) ExperimentalState {
	var cancels []cancelPromptSampleJob
	s.runtimeMu.Lock()
	s.experimentalCfg = cfg
	if !cfg.PromptSuggestions {
		cancels = s.takeAllPromptSamplesLocked(true)
	}
	s.runtimeMu.Unlock()
	s.persistExperimentalConfig(cfg)
	s.finishCancelPromptSamples(cancels)
	return s.ExperimentalStatus()
}

// PromptSuggestionsEnabled reports whether opt-in next-prompt prediction is enabled.
func (s *Service) PromptSuggestionsEnabled() bool {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	return s.experimentalCfg.PromptSuggestions
}

// SetPromptSuggestionsEnabled updates in-memory prompt prediction enablement and cancels pending work when disabled.
func (s *Service) SetPromptSuggestionsEnabled(enabled bool) {
	var cancels []cancelPromptSampleJob
	s.runtimeMu.Lock()
	s.experimentalCfg.PromptSuggestions = enabled
	if !enabled {
		cancels = s.takeAllPromptSamplesLocked(true)
	}
	s.runtimeMu.Unlock()
	s.finishCancelPromptSamples(cancels)
}

func (s *Service) promptSuggestionForSession(sessionID string) *PromptSuggestion {
	if sessionID == "" {
		return nil
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if !s.experimentalCfg.PromptSuggestions {
		return nil
	}
	ps, ok := s.promptSuggestions[sessionID]
	if !ok || ps.Text == "" || ps.TurnID == "" {
		return nil
	}
	copyPS := ps
	return &copyPS
}

// PromptSuggestionForHydrate returns the active prompt suggestion for res when the session
// is idle with no queued turns or active work and the suggestion matches the newest turn.
func (s *Service) PromptSuggestionForHydrate(sessionID string, res HydrateResult) *PromptSuggestion {
	if s == nil || sessionID == "" || res.ActiveTurnID != "" || res.Session.Status != "idle" || res.Session.HasActiveWork() || len(res.QueuedTurns) > 0 || res.Session.IsCreation() || s.hasHeldTurnCompletion(sessionID) {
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
func (s *Service) PromptSuggestionForAttach(sessionID string) *PromptSuggestion {
	if s == nil || sessionID == "" {
		return nil
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.IsCreation() || sess.ArchivedAt != nil || sess.Status != "idle" || sess.HasActiveWork() {
		return nil
	}
	if s.activeTurn(sessionID) != "" || len(s.QueuedTurns(sessionID)) > 0 || s.hasHeldTurnCompletion(sessionID) || s.hasBackgroundWorkForSession(sessionID, time.Now()) {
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
	activeOrHeld := s.hasHeldTurnCompletion(sessionID) || s.hasQueuedTurns(sessionID) || s.hasBackgroundWorkForSession(sessionID, time.Now()) || sess.Status != "idle"

	s.runtimeMu.Lock()
	if !s.experimentalCfg.PromptSuggestions {
		s.runtimeMu.Unlock()
		return false
	}
	ps := PromptSuggestion{TurnID: tid, Text: clean}
	if s.promptSuggestions == nil {
		s.promptSuggestions = make(map[string]PromptSuggestion)
	}
	s.promptSuggestions[sessionID] = ps
	emitNow := !activeOrHeld && s.activeTurnBySession[sessionID] == "" && s.startingTurnBySession[sessionID] == nil
	if emitNow {
		delete(s.pendingDriverSugg, sessionID)
	} else {
		if s.pendingDriverSugg == nil {
			s.pendingDriverSugg = make(map[string]PromptSuggestion)
		}
		s.pendingDriverSugg[sessionID] = ps
	}
	s.runtimeMu.Unlock()
	return emitNow
}

func (s *Service) emitPendingDriverPromptSuggestion(sessionID, turnID, threadID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.runtimeMu.Lock()
	if !s.experimentalCfg.PromptSuggestions {
		delete(s.pendingDriverSugg, sessionID)
		s.runtimeMu.Unlock()
		return
	}
	ps, ok := s.pendingDriverSugg[sessionID]
	if ok {
		delete(s.pendingDriverSugg, sessionID)
	}
	active := s.activeTurnBySession[sessionID] != "" || s.startingTurnBySession[sessionID] != nil
	s.runtimeMu.Unlock()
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
	s.emitEvent(SessionEvent{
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
		delete(s.promptSuggestions, sessionID)
		delete(s.pendingDriverSugg, sessionID)
	}
	entry := s.inFlightSamples[sessionID]
	if entry == nil {
		return cancelPromptSampleJob{}
	}
	delete(s.inFlightSamples, sessionID)
	return cancelPromptSampleJob{reqID: entry.reqID, cancel: entry.cancel}
}

func (s *Service) takeAllPromptSamplesLocked(clearStored bool) []cancelPromptSampleJob {
	if clearStored {
		clear(s.promptSuggestions)
		clear(s.pendingDriverSugg)
	}
	if len(s.inFlightSamples) == 0 {
		return nil
	}
	out := make([]cancelPromptSampleJob, 0, len(s.inFlightSamples))
	for sid, entry := range s.inFlightSamples {
		delete(s.inFlightSamples, sid)
		if entry != nil {
			out = append(out, cancelPromptSampleJob{reqID: entry.reqID, cancel: entry.cancel})
		}
	}
	return out
}

func (s *Service) finishCancelPromptSample(job cancelPromptSampleJob) {
	if job.cancel != nil {
		job.cancel()
	}
	if job.reqID == "" {
		return
	}
	proc, _, ok := s.currentProc()
	profile := s.ProtocolProfile()
	if !ok || proc == nil || !profile.SupportsPromptSuggestion {
		return
	}
	go s.sendSampleCancel(proc, job.reqID)
}

func (s *Service) finishCancelPromptSamples(jobs []cancelPromptSampleJob) {
	if len(jobs) == 0 {
		return
	}
	proc, _, ok := s.currentProc()
	profile := s.ProtocolProfile()
	for _, job := range jobs {
		if job.cancel != nil {
			job.cancel()
		}
		if job.reqID != "" && ok && proc != nil && profile.SupportsPromptSuggestion {
			go s.sendSampleCancel(proc, job.reqID)
		}
	}
}

func (s *Service) sendSampleCancel(proc *appserver.Process, reqID string) {
	if proc == nil || proc.Client == nil || reqID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), promptSampleCancelTimeout)
	defer cancel()
	params, err := json.Marshal(struct {
		RequestID string `json:"requestId"`
	}{RequestID: reqID})
	if err != nil {
		return
	}
	_, _ = proc.Client.Send(ctx, protocol.Request{
		JSONRPC: "2.0",
		ID:      protocol.RequestID{Value: fmt.Sprintf("kong-sample-cancel-%d", s.sampleSeq.Add(1))},
		Method:  "thread/sample/cancel",
		Params:  params,
	})
}

func (s *Service) invalidatePromptSuggestion(sessionID string) {
	if sessionID == "" {
		return
	}
	s.runtimeMu.Lock()
	job := s.invalidatePromptSuggestionLocked(sessionID, true)
	s.runtimeMu.Unlock()
	s.finishCancelPromptSample(job)
}

func (s *Service) cancelAllPromptSuggestions() {
	s.runtimeMu.Lock()
	jobs := s.takeAllPromptSamplesLocked(true)
	s.runtimeMu.Unlock()
	s.finishCancelPromptSamples(jobs)
}

func (s *Service) maybeSamplePromptSuggestion(sess Session, threadID, turnID string) {
	if sess.ID == "" || threadID == "" || turnID == "" || sess.IsCreation() || sess.ArchivedAt != nil || sess.EffectiveEngine() != EngineCodex {
		return
	}
	if s.hasHeldTurnCompletion(sess.ID) || s.hasQueuedTurns(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now()) {
		return
	}
	proc, _, ok := s.currentProc()
	profile := s.ProtocolProfile()
	if !ok || proc == nil || proc.Client == nil || !profile.SupportsPromptSuggestion {
		return
	}

	s.runtimeMu.Lock()
	if !s.experimentalCfg.PromptSuggestions ||
		s.activeTurnBySession[sess.ID] != "" ||
		s.startingTurnBySession[sess.ID] != nil {
		s.runtimeMu.Unlock()
		return
	}
	prevJob := s.invalidatePromptSuggestionLocked(sess.ID, true)
	reqID := fmt.Sprintf("kong-sample-%d", s.sampleSeq.Add(1))
	sampleCtx, cancel := context.WithTimeout(context.Background(), promptSampleTimeout)
	entry := &inFlightPromptSample{
		turnID: turnID,
		reqID:  reqID,
		cancel: cancel,
	}
	if s.inFlightSamples == nil {
		s.inFlightSamples = make(map[string]*inFlightPromptSample)
	}
	s.inFlightSamples[sess.ID] = entry
	s.runtimeMu.Unlock()

	s.finishCancelPromptSample(prevJob)

	paramsBytes, err := json.Marshal(threadSampleParams{
		ThreadID:       threadID,
		ExpectedTurnID: turnID,
		Prompt:         PromptSuggestionPrompt,
		Effort:         "low",
	})
	if err != nil {
		s.runtimeMu.Lock()
		if s.inFlightSamples[sess.ID] == entry {
			delete(s.inFlightSamples, sess.ID)
		}
		s.runtimeMu.Unlock()
		cancel()
		return
	}

	go func() {
		defer cancel()
		resp, err := proc.Client.Send(sampleCtx, protocol.Request{
			JSONRPC: "2.0",
			ID:      protocol.RequestID{Value: reqID},
			Method:  "thread/sample",
			Params:  paramsBytes,
		})

		var clean string
		var mismatch bool
		if err == nil && len(resp.Result) > 0 {
			var decoded threadSampleResponse
			if json.Unmarshal(resp.Result, &decoded) == nil {
				if decoded.SourceTurnID != "" && decoded.SourceTurnID != turnID {
					mismatch = true
				}
				if !mismatch && decoded.Text != nil {
					clean = strings.TrimSpace(*decoded.Text)
				}
			}
		}

		stored := false
		s.runtimeMu.Lock()
		stillValid := s.inFlightSamples[sess.ID] == entry
		if stillValid {
			delete(s.inFlightSamples, sess.ID)
			if err == nil && !mismatch && clean != "" &&
				s.experimentalCfg.PromptSuggestions &&
				s.activeTurnBySession[sess.ID] == "" &&
				s.startingTurnBySession[sess.ID] == nil {
				if s.promptSuggestions == nil {
					s.promptSuggestions = make(map[string]PromptSuggestion)
				}
				s.promptSuggestions[sess.ID] = PromptSuggestion{
					TurnID: turnID,
					Text:   clean,
				}
				stored = true
			}
		}
		s.runtimeMu.Unlock()

		if !stored {
			return
		}
		curSess, _, found := s.store.FindSession(sess.ID)
		if !found || curSess.IsCreation() || curSess.ArchivedAt != nil {
			s.invalidatePromptSuggestion(sess.ID)
			return
		}
		s.emitEvent(SessionEvent{
			Type:      "prompt_suggestion",
			SessionID: sess.ID,
			ThreadID:  threadID,
			TurnID:    turnID,
			Text:      clean,
		})
	}()
}

func (s *Service) applyServerPredictionUpdated(n protocol.ThreadPredictionUpdatedNotification) {
	if n.ThreadID == "" || n.SourceTurnID == "" || n.Result.Value == nil {
		return
	}
	var rawText *string
	if res, ok := n.Result.Value.(*protocol.CompletedThreadPredictionResult); ok && res != nil {
		rawText = res.Text
	} else {
		return
	}
	if rawText == nil {
		return
	}
	clean := strings.TrimSpace(*rawText)
	if clean == "" {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
	if !ok || sess.IsCreation() || sess.ArchivedAt != nil {
		return
	}

	var prevJob cancelPromptSampleJob
	stored := false
	s.runtimeMu.Lock()
	if s.experimentalCfg.PromptSuggestions &&
		s.activeTurnBySession[sess.ID] == "" &&
		s.startingTurnBySession[sess.ID] == nil {
		prevJob = s.invalidatePromptSuggestionLocked(sess.ID, false)
		if s.promptSuggestions == nil {
			s.promptSuggestions = make(map[string]PromptSuggestion)
		}
		s.promptSuggestions[sess.ID] = PromptSuggestion{
			TurnID: n.SourceTurnID,
			Text:   clean,
		}
		stored = true
	}
	s.runtimeMu.Unlock()

	s.finishCancelPromptSample(prevJob)
	if !stored {
		return
	}
	s.emitEvent(SessionEvent{
		Type:      "prompt_suggestion",
		SessionID: sess.ID,
		ThreadID:  n.ThreadID,
		TurnID:    n.SourceTurnID,
		Text:      clean,
	})
}
