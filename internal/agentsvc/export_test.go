//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/customizations"
	"testing"
	"time"
)

// Test shims exposed exclusively for external package agentsvc_test integration suites.

const (
	TestConversationContextSeparator     = agentproto.ConversationContextSeparator
	TestSideChatFraming                  = agentproto.SideChatFraming
	TestSideChatContextMaxChars          = sideChatContextMaxChars
	TestRolloutScanChunkSize             = rolloutScanChunkSize
	TestMaxExtensionDeliveriesPerMinute  = maxExtensionDeliveriesPerMinute
	TestSchedulerContextOpenTag          = schedulerContextOpenTag
	TestSchedulerContextCloseTag         = schedulerContextCloseTag
	TestHydrateBudgetBytes               = hydrateBudgetBytes
	TestOlderTurnsBudgetBytes            = olderTurnsBudgetBytes
	TestLocalHistoryNamespaceAntigravity = LocalHistoryNamespaceAntigravity
)

var (
	TestErrSideChatNeedsCompletedTurn     = errSideChatNeedsCompletedTurn
	TestErrResourceTurnStartUnconfirmed   = agentproto.ErrResourceTurnStartUnconfirmed
	TestCanonicalPathKeyForOS             = canonicalPathKeyForOS
	TestEqualCleanPathsForOS              = equalCleanPathsForOS
	TestMakeMergeBackPrefix               = agentproto.MakeMergeBackPrefix
	TestMakeSideChatContext               = makeSideChatContext
	TestCleanSessionMediaKey              = cleanSessionMediaKey
	TestTrimHydrateResultToBudget         = trimHydrateResultToBudget
	TestCloneTurnForBudget                = cloneTurnForBudget
	TestNewDeltaBatcherWithConfig         = newDeltaBatcherWithConfig
	TestAgentHostTarget                   = agentHostTarget
	TestWaitResourceCheck                 = waitResourceCheck
	TestResourceDiagnosticApproved        = resourceDiagnosticApproved
	TestResourceDiagnosticPromptForLocale = resourceDiagnosticPromptForLocale
)

type (
	TestExtDeliveryRateState     = extDeliveryRateState
	TestManagedProviderSession   = managedProviderSession
	TestLiveStreamItem           = liveStreamItem
	TestSessionStreamState       = sessionStreamState
	TestPendingRequestEntry      = pendingRequestEntry
	TestPersistedSessionHistory  = PersistedSessionHistory
	antigravitySkillsJSONDoc     = customizations.AntigravitySkillsManifest
	TestAntigravitySkillsJSONDoc = antigravitySkillsJSONDoc
	TestStubProjectionExtBridge  = stubProjectionExtBridge
)

func (s *Service) setActiveTurn(sessionID, turnID string) {
	if turnID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	if p := s.turnRT.startingTurnBySession[sessionID]; p == nil || !p.completedTurnIDs[turnID] {
		s.turnRT.activeTurnBySession[sessionID] = turnID
	}
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) TestStore() *Store                { return s.store }
func (s *Service) TestStateDir() string             { return s.stateDir }
func (s *Service) TestSetKongCLIHomeDir(dir string) { s.kongCLI.homeDir = dir }
func (s *Service) TestSetDiag(fn func(category, event string, fields map[string]any)) {
	s.diag = fn
}
func (s *Service) TestActiveTurn(sessionID string) string { return s.activeTurn(sessionID) }
func (s *Service) TestSetActiveTurn(sessionID, turnID string) {
	s.setActiveTurn(sessionID, turnID)
}
func (s *Service) TestClearActiveTurn(sessionID string) { s.clearActiveTurn(sessionID) }
func (s *Service) TestSubagentsDisableParentWake(disabled bool) {
	s.subagents.disableSubagentParentWake = disabled
}
func (s *Service) TestResetSubagentWakeState() {
	s.subagents.subagentMu.Lock()
	s.subagents.wakeAttrByTurn = nil
	s.subagents.pendingWakes = nil
	s.subagents.subagentMu.Unlock()
}
func (s *Service) TestTurnRuntimeCounts() (int, int) {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return len(s.turnRT.turnStartedAt), len(s.turnRT.thoughtStartedAt)
}
func (s *Service) TestStepTimingCount() int {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return len(s.turnRT.stepTimingBySession)
}
func (s *Service) TestPendingWakesCount(parentID string) int {
	s.subagents.subagentMu.Lock()
	defer s.subagents.subagentMu.Unlock()
	return len(s.subagents.pendingWakes[parentID])
}
func (s *Service) TestRegisterChildThread(parentTID, childTID string) {
	s.registerChildThread(parentTID, childTID)
}
func (s *Service) TestResolveTurnStartedAt(sessionID string, isSched bool, nowMs int64) int64 {
	return s.resolveTurnStartedAt(sessionID, isSched, nowMs)
}
func (s *Service) TestConsumeRestartInterruption(sessionID string) {
	s.consumeRestartInterruption(sessionID)
}
func (s *Service) TestSetSessionAwaitingInput(sessionID string, waiting bool) {
	s.setSessionAwaitingInput(sessionID, waiting)
}
func (s *Service) TestProviderSessionCount() int {
	s.providers.providerMu.Lock()
	defer s.providers.providerMu.Unlock()
	return len(s.providers.providerSessions)
}
func (s *Service) TestPutManagedProviderSession(sessionID string, m *managedProviderSession) {
	s.providers.providerMu.Lock()
	s.providers.providerSessions[sessionID] = m
	s.providers.providerMu.Unlock()
}
func (s *Service) TestWaitPendingRequest(ctx context.Context, req agentproto.PendingRequest, def any, fn func(agentproto.RequestDecision) (any, string, error)) (any, error) {
	return s.waitPendingRequest(ctx, req, def, fn)
}
func (s *Service) TestBeginTurnStart(sessionID, diagID string) *pendingTurnStart {
	return s.beginTurnStart(sessionID, diagID)
}
func (s *Service) TestFinishTurnStart(sessionID string, pending *pendingTurnStart, turnID string) bool {
	return s.finishTurnStart(sessionID, pending, turnID)
}
func (s *Service) TestHandleDriverSessionEvent(sessionID string, ev agentproto.SessionEvent) {
	s.handleDriverSessionEvent(sessionID, ev)
}
func (s *Service) TestMaybeSamplePromptSuggestion(sess agentproto.Session, threadID, turnID string) {
	s.maybeSamplePromptSuggestion(sess, threadID, turnID)
}
func (s *Service) TestInjectStreamState(sessionID, turnID string, itemID string, it agentproto.TurnItem) {
	s.streams.streamMu.Lock()
	s.streams.streamBySession[sessionID] = &sessionStreamState{
		activeTurnID: turnID,
		liveOrder:    []string{turnID + "\x00" + itemID},
		liveItems: map[string]*liveStreamItem{
			turnID + "\x00" + itemID: {turnID: turnID, item: it},
		},
	}
	s.streams.streamMu.Unlock()
}
func (s *Service) TestSaveLocalHistory(ns, sessionID string, h PersistedSessionHistory) {
	s.saveLocalHistory(ns, sessionID, h)
}
func (s *Service) TestDrainNextQueuedTurn(sessionID string) {
	s.drainNextQueuedTurn(sessionID)
}
func (s *Service) TestEnqueueSchedulerWakeTurn(sessionID, text string, opts agentproto.TurnOptions) error {
	return s.enqueueSchedulerWakeTurn(sessionID, text, opts)
}
func (s *Service) TestSetExtRateLimitExhausted(key string) {
	now := time.Now()
	s.extInbox.rates[key] = &extDeliveryRateState{
		windowStart:   now,
		countInWindow: maxExtensionDeliveriesPerMinute,
		dedup:         make(map[string]time.Time),
	}
}
func (s *Service) TestSessionTurnEpoch(sessionID string) uint64 {
	return s.sessionTurnEpoch(sessionID)
}
func (s *Service) TestRunTurnSettled(sessionID string, epoch uint64, outcome TurnOutcome, prompt string, isAbort bool) {
	s.runTurnSettled(sessionID, epoch, outcome, prompt, isAbort)
}
func (s *Service) TestLoadPersistedSchedulerEvents(sessionID string) []persistedSchedulerEvent {
	return s.loadPersistedSchedulerEvents(sessionID)
}
func (s *Service) TestSyncAntigravitySkillConfig(force bool) {
	s.syncAntigravitySkillConfig(force)
}
func (s *Service) TestAntigravityProfileRootDir() string {
	return s.AntigravityProfileRootDir()
}
func (s *Service) TestResolveAndSyncDaemon(ctx context.Context) (string, []string, error) {
	return s.resolveAndSyncDaemon(ctx)
}
func (s *Service) TestCompleteTurnRuntime(sessionID, turnID string) int64 {
	return s.completeTurnRuntime(sessionID, turnID)
}
func (s *Service) TestMaybeRecycleDeferredDaemon() bool {
	return s.maybeRecycleDeferredDaemon()
}
func ExportToTurnOptions(opts agentproto.StartTurnOptions) agentproto.TurnOptions {
	return opts.ToTurnOptions()
}
func ExportSetStoreNow(st *Store, nowFn func() time.Time) {
	st.now = nowFn
}
func ExportNewStubProjectionExtBridge(skillSpecs []ExtensionSkillDirSpec, claudeViews, skillViews []string) *stubProjectionExtBridge {
	return &stubProjectionExtBridge{
		active:      true,
		skillSpecs:  skillSpecs,
		claudeViews: claudeViews,
		skillViews:  skillViews,
	}
}
func (b *stubProjectionExtBridge) SetActive(active bool) {
	b.mu.Lock()
	b.active = active
	b.mu.Unlock()
}
func (b *stubProjectionExtBridge) SetSkillViews(views ...string) {
	b.mu.Lock()
	b.skillViews = append([]string(nil), views...)
	b.mu.Unlock()
}

var _ = (*json.RawMessage)(nil)
var _ = (*testing.T)(nil)
