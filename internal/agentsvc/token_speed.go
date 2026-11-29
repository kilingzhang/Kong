//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"math"
	"strings"
	"time"
)

const (
	minSpeedStepDuration          = 500 * time.Millisecond
	minSpeedAvgOutputTokens int64 = 50

	// TokenUsageStatusStepStart marks the beginning of an API step carrying initial input/context metrics.
	TokenUsageStatusStepStart = "step_start"
	// TokenUsageStatusStepFinal marks a completed API step whose DurationMs isolates model response latency.
	TokenUsageStatusStepFinal = "step_final"
	// TokenUsageStatusStepSync marks an auxiliary usage update for an already-measured API step.
	TokenUsageStatusStepSync = "step_sync"
	// TokenUsageStatusTurnSummary marks a turn-end summary after per-step measurements were already recorded.
	TokenUsageStatusTurnSummary = "turn_summary"
)

func computeOutputTokensPerSec(outputTokens int64, dur time.Duration) float64 {
	if outputTokens <= 0 || dur < minSpeedStepDuration {
		return 0
	}
	tps := math.Round((float64(outputTokens)/dur.Seconds())*10) / 10
	if tps < 0.1 {
		return 0.1
	}
	return tps
}

// SessionSpeedTracker tracks smoothed token-per-second throughput for a session.
type SessionSpeedTracker = sessionSpeedTracker

type sessionSpeedTracker struct {
	model           string
	sumOutputTokens int64
	sumDurationNs   int64
	sampleCount     int
	lastStepTPS     float64
}

func normalizeSpeedModel(model string) string {
	m := strings.TrimSpace(model)
	if m == "" || strings.EqualFold(m, "unknown") {
		return ""
	}
	return m
}

// Model returns the normalized model name currently tracked.
func (t *sessionSpeedTracker) Model() string { return t.model }

// ResetIfModelChanged resets accumulated averages if model changed.
func (t *sessionSpeedTracker) ResetIfModelChanged(model string) bool {
	return t.resetIfModelChanged(model)
}

func (t *sessionSpeedTracker) resetIfModelChanged(model string) bool {
	clean := normalizeSpeedModel(model)
	if clean == "" {
		return false
	}
	if t.model == "" {
		t.model = clean
		return false
	}
	if strings.EqualFold(t.model, clean) {
		t.model = clean
		return false
	}
	*t = sessionSpeedTracker{model: clean}
	return true
}

// RecordStep records a single model turn/step timing sample and returns the smoothed rate.
func (t *sessionSpeedTracker) RecordStep(model string, outputTokens int64, dur time.Duration, excludeFromSpeed bool) (float64, bool) {
	return t.recordStep(model, outputTokens, dur, excludeFromSpeed)
}

func (t *sessionSpeedTracker) recordStep(model string, outputTokens int64, dur time.Duration, excludeFromSpeed bool) (float64, bool) {
	t.resetIfModelChanged(model)
	if excludeFromSpeed || outputTokens <= 0 || dur < minSpeedStepDuration {
		return 0, false
	}
	stepTPS := computeOutputTokensPerSec(outputTokens, dur)
	if stepTPS <= 0 {
		return 0, false
	}
	t.lastStepTPS = stepTPS
	if outputTokens >= minSpeedAvgOutputTokens {
		t.sumOutputTokens += outputTokens
		t.sumDurationNs += dur.Nanoseconds()
		t.sampleCount++
	}
	return t.displayRate(), true
}

// DisplayRate returns the smoothed average tokens/sec rate.
func (t *sessionSpeedTracker) DisplayRate() float64 { return t.displayRate() }

func (t *sessionSpeedTracker) displayRate() float64 {
	if t.sampleCount > 0 && t.sumDurationNs > 0 {
		if avg := computeOutputTokensPerSec(t.sumOutputTokens, time.Duration(t.sumDurationNs)); avg > 0 {
			return avg
		}
	}
	return t.lastStepTPS
}

type stepTimingState struct {
	stepStartedAt    time.Time
	stepEndedAt      time.Time
	activeTools      map[string]bool
	stepConsumed     bool
	pendingClosedDur time.Duration
}

func (s *Service) beginTurnStepTimerLocked(sessionID string, now time.Time) {
	if sessionID == "" {
		return
	}
	if s.turnRT.stepTimingBySession == nil {
		s.turnRT.stepTimingBySession = make(map[string]*stepTimingState)
	}
	s.turnRT.stepTimingBySession[sessionID] = &stepTimingState{stepStartedAt: now}
}

func (s *Service) ensureTurnStepTimerLocked(sessionID string, now time.Time) {
	if sessionID == "" {
		return
	}
	if s.turnRT.stepTimingBySession == nil {
		s.turnRT.stepTimingBySession = make(map[string]*stepTimingState)
	}
	if s.turnRT.stepTimingBySession[sessionID] == nil {
		s.turnRT.stepTimingBySession[sessionID] = &stepTimingState{stepStartedAt: now}
	}
}

func (s *Service) onStepToolStarted(sessionID, itemID string, at time.Time) {
	if sessionID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	st := s.turnRT.stepTimingBySession[sessionID]
	if st == nil {
		return
	}
	if !st.stepStartedAt.IsZero() && st.stepEndedAt.IsZero() && !st.stepConsumed {
		st.stepEndedAt = at
	}
	if itemID != "" {
		if st.activeTools == nil {
			st.activeTools = make(map[string]bool)
		}
		st.activeTools[itemID] = true
	}
}

func (s *Service) onStepToolCompleted(sessionID, itemID string, at time.Time) {
	if sessionID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	st := s.turnRT.stepTimingBySession[sessionID]
	if st == nil {
		return
	}
	if itemID != "" {
		if !st.activeTools[itemID] {
			return
		}
		delete(st.activeTools, itemID)
	}
	if len(st.activeTools) > 0 {
		return
	}
	if !st.stepConsumed && !st.stepStartedAt.IsZero() && !st.stepEndedAt.IsZero() && st.stepEndedAt.After(st.stepStartedAt) {
		st.pendingClosedDur = st.stepEndedAt.Sub(st.stepStartedAt)
	}
	st.stepStartedAt = at
	st.stepEndedAt = time.Time{}
	st.stepConsumed = false
}

func (s *Service) consumeStepDuration(sessionID string, at time.Time) time.Duration {
	if sessionID == "" {
		return 0
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	st := s.turnRT.stepTimingBySession[sessionID]
	if st == nil {
		return 0
	}
	if st.pendingClosedDur > 0 {
		dur := st.pendingClosedDur
		st.pendingClosedDur = 0
		return dur
	}
	if st.stepConsumed || st.stepStartedAt.IsZero() {
		return 0
	}
	end := st.stepEndedAt
	if end.IsZero() {
		end = at
	}
	var dur time.Duration
	if end.After(st.stepStartedAt) {
		dur = end.Sub(st.stepStartedAt)
	}
	st.stepConsumed = true
	if len(st.activeTools) == 0 {
		st.stepStartedAt = at
		st.stepEndedAt = time.Time{}
		st.stepConsumed = false
	} else {
		st.stepStartedAt = time.Time{}
	}
	return dur
}

func (s *Service) recordSessionOutputSpeedLocked(sessionID, model string, outputTokens int64, dur time.Duration, excludeFromSpeed bool) (float64, string, bool) {
	if sessionID == "" {
		return 0, normalizeSpeedModel(model), false
	}
	if s.tokens.speedBySession == nil {
		s.tokens.speedBySession = make(map[string]*sessionSpeedTracker)
	}
	tr := s.tokens.speedBySession[sessionID]
	if tr == nil {
		tr = &sessionSpeedTracker{}
		s.tokens.speedBySession[sessionID] = tr
	}
	rate, measured := tr.recordStep(model, outputTokens, dur, excludeFromSpeed)
	return rate, tr.model, measured
}

func (s *Service) retainSessionSpeedLocked(sessionID, model string, prev agentproto.TokenUsageSnapshot, hasPrev bool) (float64, string) {
	clean := normalizeSpeedModel(model)
	if sessionID == "" {
		if hasPrev && prev.TokensPerSecond > 0 && (clean == "" || prev.SpeedModel == "" || strings.EqualFold(clean, prev.SpeedModel)) {
			if clean != "" {
				return prev.TokensPerSecond, clean
			}
			return prev.TokensPerSecond, prev.SpeedModel
		}
		return 0, clean
	}
	tr := s.tokens.speedBySession[sessionID]
	if tr != nil {
		if tr.resetIfModelChanged(clean) {
			return 0, tr.model
		}
		if rate := tr.displayRate(); rate > 0 {
			return rate, tr.model
		}
		if hasPrev && prev.TokensPerSecond > 0 && (tr.model == "" || prev.SpeedModel == "" || strings.EqualFold(tr.model, prev.SpeedModel)) {
			return prev.TokensPerSecond, firstNonEmptyString(tr.model, prev.SpeedModel)
		}
		return 0, tr.model
	}
	if hasPrev && prev.TokensPerSecond > 0 && (clean == "" || prev.SpeedModel == "" || strings.EqualFold(clean, prev.SpeedModel)) {
		return prev.TokensPerSecond, firstNonEmptyString(clean, prev.SpeedModel)
	}
	return 0, clean
}

func resolveSpeedModel(sessionModel string, rootModels []string) string {
	for i := len(rootModels) - 1; i >= 0; i-- {
		if m := normalizeSpeedModel(rootModels[i]); m != "" {
			return m
		}
	}
	return normalizeSpeedModel(sessionModel)
}

func isDuplicateTokenUsageCounters(prev, next agentproto.TokenUsageSnapshot) bool {
	return prev.TotalTokens == next.TotalTokens &&
		prev.OutputTokens == next.OutputTokens &&
		prev.LastOutputTokens == next.LastOutputTokens &&
		prev.LastInputTokens == next.LastInputTokens &&
		prev.LastTurnTotalTokens == next.LastTurnTotalTokens
}

func (s *Service) applyDriverTokenUsageUpdate(sessionID string, ev agentproto.SessionEvent) agentproto.SessionEvent {
	if ev.TokenUsage == nil {
		return ev
	}
	incoming := *cloneTokenUsage(ev.TokenUsage)

	var sessModel string
	if sess, _, ok := s.store.FindSession(sessionID); ok {
		sessModel = sess.UserSelection.Model
	}
	model := firstNonEmptyString(normalizeSpeedModel(incoming.SpeedModel), resolveSpeedModel(sessModel, incoming.RootModels))

	if incoming.TokensPerSecond > 0 {
		s.tokens.tokenMu.Lock()
		prev, hasPrev := s.tokens.tokenUsageBySession[sessionID]
		if incoming.ModelContextWindow == nil && hasPrev && prev.ModelContextWindow != nil {
			v := *prev.ModelContextWindow
			incoming.ModelContextWindow = &v
		}
		if model != "" {
			incoming.SpeedModel = model
		} else {
			incoming.SpeedModel = firstNonEmptyString(normalizeSpeedModel(incoming.SpeedModel), prev.SpeedModel)
		}
		delete(s.tokens.speedBySession, sessionID)
		nextUsed := s.notePreCompactionFromUsageLocked(sessionID, hasPrev, prev, incoming)
		if s.tokens.tokenUsageBySession == nil {
			s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
		}
		s.tokens.tokenUsageBySession[sessionID] = incoming
		s.tokens.tokenMu.Unlock()
		s.fillPendingCompactionToTokens(sessionID, nextUsed)
		ev.TokenUsage = cloneTokenUsage(&incoming)
		return ev
	}

	s.tokens.tokenMu.Lock()
	prev, hasPrev := s.tokens.tokenUsageBySession[sessionID]
	duplicate := hasPrev && isDuplicateTokenUsageCounters(prev, incoming)
	s.tokens.tokenMu.Unlock()

	var stepDur time.Duration
	var measured bool
	switch ev.Status {
	case TokenUsageStatusStepStart, TokenUsageStatusStepSync, TokenUsageStatusTurnSummary:
		// Informational frames, duplicates, and turn summaries do not consume step timing.
	case TokenUsageStatusStepFinal:
		if ev.DurationMs > 0 && incoming.LastOutputTokens > 0 {
			stepDur = time.Duration(ev.DurationMs) * time.Millisecond
			measured = stepDur >= minSpeedStepDuration
		}
	default:
		// Drivers without explicit step status (Pi, ACP) time from turn/tool completion to usage report.
		if !duplicate && incoming.LastOutputTokens > 0 {
			stepDur = s.consumeStepDuration(sessionID, time.Now())
			measured = stepDur >= minSpeedStepDuration
		}
	}

	s.tokens.tokenMu.Lock()
	prev, hasPrev = s.tokens.tokenUsageBySession[sessionID]
	if incoming.ModelContextWindow == nil && hasPrev && prev.ModelContextWindow != nil {
		v := *prev.ModelContextWindow
		incoming.ModelContextWindow = &v
	}
	if measured {
		if rate, speedModel, ok := s.recordSessionOutputSpeedLocked(sessionID, model, incoming.LastOutputTokens, stepDur, false); ok {
			incoming.TokensPerSecond = rate
			incoming.SpeedModel = speedModel
		} else {
			incoming.TokensPerSecond, incoming.SpeedModel = s.retainSessionSpeedLocked(sessionID, model, prev, hasPrev)
		}
	} else {
		incoming.TokensPerSecond, incoming.SpeedModel = s.retainSessionSpeedLocked(sessionID, model, prev, hasPrev)
	}
	nextUsed := s.notePreCompactionFromUsageLocked(sessionID, hasPrev, prev, incoming)
	if s.tokens.tokenUsageBySession == nil {
		s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
	}
	s.tokens.tokenUsageBySession[sessionID] = incoming
	s.tokens.tokenMu.Unlock()
	s.fillPendingCompactionToTokens(sessionID, nextUsed)
	ev.TokenUsage = cloneTokenUsage(&incoming)
	return ev
}
