//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/resourcediag"
	"time"
)

type (
	PendingTurnStart   = pendingTurnStart
	ActiveTurnTracking = activeTurnTracking
)

// BeginPostTurnSettlementInput carries turn-end settlement state from host-managed drivers.
type BeginPostTurnSettlementInput struct {
	SessionID      string
	TurnID         string
	TurnStatus     string
	TerminalStatus string
	ErrMsg         string
	SuppressUnread bool
	SkipUnread     bool
	MarkSideChat   bool
	LoopPaused     bool
}

func BuildSessionStallState(kind string, since, warnedAt, timeoutAt time.Time, command string, act resourcediag.SessionActivity, actOK bool) *agentproto.SessionStallState {
	return buildSessionStallState(kind, since, warnedAt, timeoutAt, command, act, actOK)
}

func EqualSessionStallState(a, b *agentproto.SessionStallState) bool {
	return equalSessionStallState(a, b)
}

func PickEarlierSessionStall(a, b *agentproto.SessionStallState) *agentproto.SessionStallState {
	return pickEarlierSessionStall(a, b)
}

func FormatDetachedStallTimeoutReason(st *agentproto.SessionStallState, timeoutAfter time.Duration) string {
	return formatDetachedStallTimeoutReason(st, timeoutAfter)
}

func DetachedStallPolicy(act resourcediag.SessionActivity, actOK bool) (warnAfter, stallTimeout time.Duration, kind string) {
	return detachedStallPolicy(act, actOK)
}

func SessionResourceActivityZero() resourcediag.SessionActivity {
	return resourcediag.SessionActivity{}
}

func NormalizeSpeedModel(model string) string { return normalizeSpeedModel(model) }

func AllSchedulersNil(s *agentproto.Session) bool { return allSchedulersNil(s) }

func CapSessionTitle(title string) string { return capSessionTitle(title) }

func CleanSessionMediaKey(sessionID string) string { return cleanSessionMediaKey(sessionID) }

func CloneTokenUsage(u *agentproto.TokenUsageSnapshot) *agentproto.TokenUsageSnapshot {
	return cloneTokenUsage(u)
}

func CloneTurnItem(it agentproto.TurnItem) agentproto.TurnItem {
	return cloneTurnItem(it)
}

func ExtractInlineTranscriptAttachments(text string) (string, []agentproto.MediaInput) {
	return extractInlineTranscriptAttachments(text)
}

func ListShallowWorkspaceFiles(rootPath string, limit int) []agentproto.FuzzyFileHit {
	return listShallowWorkspaceFiles(rootPath, limit)
}

func NormalizeFileChangeDiff(kind, raw string, rawIsPlainContent bool) (normalized string, add, del int) {
	return normalizeFileChangeDiff(kind, raw, rawIsPlainContent)
}

func NormalizeMediaAndAttachments(attachments []string, media []agentproto.MediaInput) ([]string, []agentproto.MediaInput) {
	return normalizeMediaAndAttachments(attachments, media)
}

func NormalizeMentionInputs(mentions []agentproto.MentionInput) []agentproto.MentionInput {
	return normalizeMentionInputs(mentions)
}

func NormalizeSkillInputs(skills []agentproto.SkillInput) []agentproto.SkillInput {
	return normalizeSkillInputs(skills)
}

func OrderedObjectKeysFromRaw(raw json.RawMessage, targetField string) []string {
	return orderedObjectKeysFromRaw(raw, targetField)
}

func SyncAttachmentsFromMedia(media []agentproto.MediaInput) []string {
	return syncAttachmentsFromMedia(media)
}

func UpsertPersistedTurn(turns []agentproto.HydrateTurn, turn agentproto.HydrateTurn) []agentproto.HydrateTurn {
	return upsertPersistedTurn(turns, turn)
}

func MaxHydrateItemTextBytes() int { return maxHydrateItemTextBytes }

func MaxTurnDiffBytes() int { return maxTurnDiffBytes }

func TurnRPCWaitTimeout() time.Duration { return turnRPCWaitTimeout }

func ResourceDiagnosticAnswer(items []agentproto.TurnItem) string {
	return resourceDiagnosticAnswer(items)
}

func (s *Service) Store() *Store {
	if s == nil {
		return nil
	}
	return s.store
}

func (s *Service) NowTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Service) ResourceMarkers() *resourcediag.SessionMarkers {
	if s == nil {
		return nil
	}
	return s.resourceMarkers
}

func (s *Service) RecordResourceEvent(ev resourcediag.Event) {
	if s != nil && s.resourceEvent != nil {
		s.resourceEvent(ev)
	}
}

func (s *Service) AbortTurnStart(sessionID string, p *PendingTurnStart) {
	s.abortTurnStart(sessionID, p)
}

func (s *Service) ApplySessionBackgroundState(sess *agentproto.Session, state SessionBackgroundSnapshot) {
	s.applySessionBackgroundState(sess, state)
}

func (s *Service) BackgroundTaskStateForSession(sessionID string) SessionBackgroundSnapshot {
	return s.backgroundTaskStateForSession(sessionID)
}

func (s *Service) BeginPostTurnSettlement(in BeginPostTurnSettlementInput, willDrainQueue, schedHandlesPostTurn bool) bool {
	return s.beginPostTurnSettlement(turnCompletionState{
		sessionID:      in.SessionID,
		turnID:         in.TurnID,
		turnStatus:     in.TurnStatus,
		terminalStatus: in.TerminalStatus,
		errMsg:         in.ErrMsg,
		suppressUnread: in.SuppressUnread,
		skipUnread:     in.SkipUnread,
		markSideChat:   in.MarkSideChat,
		loopPaused:     in.LoopPaused,
	}, willDrainQueue, schedHandlesPostTurn)
}

func (s *Service) BeginTurnStart(sessionID string, diagnosisIDs ...string) *PendingTurnStart {
	return s.beginTurnStart(sessionID, diagnosisIDs...)
}

func (s *Service) BuildTurnOutcome(sessionID, turnID, status, errMsg string, durMs int64, tr *ActiveTurnTracking, sess agentproto.Session) TurnOutcome {
	return s.buildTurnOutcome(sessionID, turnID, status, errMsg, durMs, tr, sess)
}

func TurnTrackingPrompt(tr *ActiveTurnTracking) string {
	if tr == nil {
		return ""
	}
	return tr.prompt
}

func (s *Service) CancelPendingRequestsForTurn(sessionID, turnID, outcome string) {
	s.cancelPendingRequestsForTurn(sessionID, turnID, outcome)
}

func (s *Service) CheckpointBackgroundWork(shuttingDown bool) {
	s.checkpointBackgroundWork(shuttingDown)
}

func (s *Service) ClearActiveTurn(sessionID string) { s.clearActiveTurn(sessionID) }

func (s *Service) ClearDeferredBackgroundUnread(sessionID string) {
	s.clearDeferredBackgroundUnread(sessionID)
}

func (s *Service) ClearHeldTurnCompletion(sessionID string) { s.clearHeldTurnCompletion(sessionID) }

func (s *Service) ClearTurnCycleStartedAt(sessionID string) { s.clearTurnCycleStartedAt(sessionID) }

func (s *Service) CompleteResourceDiagnostic(sessionID, threadID, id string, outcome TurnOutcome) {
	s.completeResourceDiagnostic(sessionID, threadID, id, outcome)
}

func (s *Service) CompleteTurnRuntimeWithEpoch(sessionID, turnID string, slotEpoch uint64) int64 {
	return s.completeTurnRuntimeWithEpoch(sessionID, turnID, slotEpoch)
}

func (s *Service) ConsumeTimeoutReason(sessionID, turnID string) (string, string, bool) {
	return s.stallMonitor.consumeTimeoutReason(sessionID, turnID)
}

func (s *Service) SetStallTimeoutReason(sessionID, turnID, kind, reason string) {
	if s != nil && s.stallMonitor != nil {
		s.stallMonitor.setTimeoutReason(sessionID, turnID, kind, reason, nil)
	}
}

func (s *Service) DeleteLocalHistory(namespace, sessionID string) {
	s.deleteLocalHistory(namespace, sessionID)
}

func (s *Service) DrainNextQueuedTurn(sessionID string) { s.drainNextQueuedTurn(sessionID) }

func (s *Service) EmitResourceSessionEvent(group string, ev agentproto.SessionEvent) {
	s.emitResourceSessionEvent(group, ev)
}

func (s *Service) EmitSchedulerEventWithID(sessionID, itemID string, ev agentproto.SchedulerEventMeta) {
	s.emitSchedulerEvent(sessionID, itemID, ev)
}

func (s *Service) EnforceSessionInlineContextBudget(sess agentproto.Session, rawContext string, budget HandoffBudgetInput) string {
	return s.enforceSessionInlineContextBudget(sess, rawContext, budget)
}

func (s *Service) FillPendingCompactionToTokens(sessionID string, nextUsed int64) {
	s.fillPendingCompactionToTokens(sessionID, nextUsed)
}

func (s *Service) FinishTurnStart(sessionID string, p *PendingTurnStart, turnID string) bool {
	return s.finishTurnStart(sessionID, p, turnID)
}

func (s *Service) FlushDeferredBackgroundUnread(sessionID string) bool {
	return s.flushDeferredBackgroundUnread(sessionID)
}

func (s *Service) BatcherAdd(ev agentproto.SessionEvent) {
	if s != nil && s.batcher != nil {
		s.batcher.Add(ev)
	}
}

func (s *Service) HasHeldTurnCompletion(sessionID string) bool {
	return s.hasHeldTurnCompletion(sessionID)
}

func (s *Service) HasQueuedPriorityTurn(sessionID string) bool {
	return s.hasQueuedPriorityTurn(sessionID)
}

func (s *Service) HasQueuedTurns(sessionID string) bool { return s.hasQueuedTurns(sessionID) }

func (s *Service) InvalidatePromptSuggestion(sessionID string) {
	s.invalidatePromptSuggestion(sessionID)
}

func (s *Service) MarkTurnSlotActive(sessionID string) uint64 {
	return s.markTurnSlotActive(sessionID)
}

func (s *Service) NotifyBackgroundWorkChanged() { s.notifyBackgroundWorkChanged() }

func (s *Service) NotifyCrossEngineSteerSettled(sessionID string) bool {
	return s.notifyCrossEngineSteerSettled(sessionID)
}

func (s *Service) ObserveStep(ctx context.Context, sessionID string, step StepEvent) {
	s.observeStep(ctx, sessionID, step)
}

func (s *Service) PrepareSessionMediaForSend(sessionID string, media []agentproto.MediaInput) []agentproto.MediaInput {
	return s.prepareSessionMediaForSend(sessionID, media)
}

func (s *Service) PrunePersistedSchedulerEvents(sessionID string, droppedTurnIDs map[string]bool, cutTsMs int64) {
	s.prunePersistedSchedulerEvents(sessionID, droppedTurnIDs, cutTsMs)
}

func (s *Service) PrunePersistedSchedulerEventsForTurns(sessionID string, droppedTurns []agentproto.HydrateTurn) {
	s.prunePersistedSchedulerEventsForTurns(sessionID, droppedTurns)
}

func (s *Service) RecordResourceSessionEvent(group string, ev agentproto.SessionEvent) {
	s.recordResourceSessionEvent(group, ev)
}

func (s *Service) ResetSchedulerLoopCount(sessionID string) {
	s.resetSchedulerLoopCount(sessionID)
}

func (s *Service) ResolveSessionModelContextWindow(sessionID string) int {
	return s.resolveSessionModelContextWindow(sessionID)
}

func (s *Service) ResolveTurnStartedAt(sessionID string, isSchedulerTurn bool, nowMs int64) int64 {
	return s.resolveTurnStartedAt(sessionID, isSchedulerTurn, nowMs)
}

func (s *Service) ResourceTurnAllowed(sessionID, diagnosisID string) bool {
	return s.resourceTurnAllowed(sessionID, diagnosisID)
}

func (s *Service) ScheduleTurnSettled(sessionID string, outcome TurnOutcome, retryPrompt string, willDrainQueue bool) {
	s.scheduleTurnSettled(sessionID, outcome, retryPrompt, willDrainQueue)
}

func (s *Service) SessionResourceActivity(sessionID string) (resourcediag.SessionActivity, bool) {
	return s.sessionResourceActivity(sessionID)
}

func (s *Service) SessionTurnDiff(sessionID string) string { return s.sessionTurnDiff(sessionID) }

func (s *Service) SessionWarnings(sessionID string) []string { return s.sessionWarnings(sessionID) }

func (s *Service) SetDeferredBackgroundUnread(sessionID, turnID string) {
	s.setDeferredBackgroundUnread(sessionID, turnID)
}

func (s *Service) SetSessionTokenUsage(sessionID string, snap agentproto.TokenUsageSnapshot) {
	if s == nil || sessionID == "" {
		return
	}
	s.tokens.tokenMu.Lock()
	if s.tokens.tokenUsageBySession == nil {
		s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
	}
	s.tokens.tokenUsageBySession[sessionID] = snap
	s.tokens.tokenMu.Unlock()
}

func (s *Service) UpdateSessionTokenUsage(
	sessionID string,
	fn func(prev agentproto.TokenUsageSnapshot, hasPrev bool, retainSpeed func(model string) (float64, string)) (agentproto.TokenUsageSnapshot, bool),
) (agentproto.TokenUsageSnapshot, bool) {
	if s == nil || sessionID == "" {
		return agentproto.TokenUsageSnapshot{}, false
	}
	s.tokens.tokenMu.Lock()
	prev, hasPrev := s.tokens.tokenUsageBySession[sessionID]
	retain := func(model string) (float64, string) {
		return s.retainSessionSpeedLocked(sessionID, model, prev, hasPrev)
	}
	next, ok := fn(prev, hasPrev, retain)
	if !ok {
		s.tokens.tokenMu.Unlock()
		return next, false
	}
	nextUsed := s.notePreCompactionFromUsageLocked(sessionID, hasPrev, prev, next)
	if s.tokens.tokenUsageBySession == nil {
		s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
	}
	s.tokens.tokenUsageBySession[sessionID] = next
	s.tokens.tokenMu.Unlock()
	s.fillPendingCompactionToTokens(sessionID, nextUsed)
	return next, true
}

func (s *Service) SyncAntigravitySkillConfig(ensureDir bool) {
	s.syncAntigravitySkillConfig(ensureDir)
}

func (s *Service) TakeTurnTracking(sessionID string) *ActiveTurnTracking {
	return s.takeTurnTracking(sessionID)
}

func (s *Service) ResolveAntigravityWireFilesForSession(sess agentproto.Session, threadID string) (string, string) {
	return s.resolveAntigravityWireFiles(sess, threadID)
}

func (s *Service) TriggerSessionWakeOnDone(childSessionID, status, summaryText string) {
	s.triggerSessionWakeOnDone(childSessionID, status, summaryText)
}
