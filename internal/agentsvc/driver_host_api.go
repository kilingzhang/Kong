//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"slices"
	"strings"
	"time"
)

// SubagentSyncInput carries vendor-free metadata for syncing a native provider subagent session.
type SubagentSyncInput struct {
	ParentSess     agentproto.Session
	ParentThreadID string
	ParentTurnID   string
	ChildThreadID  string
	AgentPath      string
	Role           string
	Title          string
	Status         string
	Model          string
	ModelExplicit  bool
	Effort         string
	Prompt         string
	Result         string
	StartedAtMs    int64
	CompletedAtMs  int64
	CreateMissing  bool
}

// Host returns and configuration accessors used by provider drivers in internal/agentsvc/codex.

// Closed reports whether Service has begun or finished shutting down.
func (s *Service) Closed() bool {
	return s == nil || s.closed.Load()
}

// ServiceVersion returns the configured Kong host version string.
func (s *Service) ServiceVersion() string {
	if s == nil {
		return ""
	}
	return s.version
}

// PurePATHOnly reports whether binary discovery skips interactive login shell probing.
func (s *Service) PurePATHOnly() bool {
	return s != nil && s.envProbes.purePATHOnly
}

// CodexTransportFactory returns the configured mock JSON-RPC transport factory, if any.
func (s *Service) CodexTransportFactory() CodexMockTransportFactory {
	if s == nil {
		return nil
	}
	return s.codex.transportFactory
}

// ConfiguredCodexServerVersion returns any test/override Codex server version configured on Options.
func (s *Service) ConfiguredCodexServerVersion() string {
	if s == nil {
		return ""
	}
	return s.codex.configuredServerVersion
}

// UserHomeDir returns the active home directory respected by skill/environment discovery.
func (s *Service) UserHomeDir() string {
	return s.userHomeDir()
}

// NewEntityID allocates a prefixed random identifier matching Store ID format.
func NewEntityID(prefix string) string {
	return newID(prefix)
}

// FindSessionByThreadID looks up an active session bound to native threadID.
func (s *Service) FindSessionByThreadID(threadID string) (agentproto.Session, agentproto.Project, bool) {
	if s == nil || s.store == nil {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return s.store.FindSessionByThreadID(threadID)
}

// FindSessionByThreadIDAny looks up an active or archived session bound to native threadID.
func (s *Service) FindSessionByThreadIDAny(threadID string) (agentproto.Session, agentproto.Project, bool) {
	if s == nil || s.store == nil {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return s.store.FindSessionByThreadIDAny(threadID)
}

// ResolveSessionByThreadID resolves a parent or subagent session by native threadID.
func (s *Service) ResolveSessionByThreadID(threadID string) (agentproto.Session, agentproto.Project, bool) {
	return s.resolveSessionByThreadID(threadID)
}

// StoreSnapshot returns a consistent snapshot of all projects and sessions.
func (s *Service) StoreSnapshot() agentproto.IndexSnapshot {
	if s == nil || s.store == nil {
		return agentproto.IndexSnapshot{}
	}
	return s.store.Snapshot()
}

// CreateForkedSession persists a forked child session linked to src and notifies listeners.
func (s *Service) CreateForkedSession(src agentproto.Session, newThreadID, title, model, effort, runtimeMode string, titleAuto bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	forked, snap, err := s.store.CreateForkedSession(src, newThreadID, title, model, effort, runtimeMode, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

// ImportExternalCodexThread inserts or updates an imported Codex thread under projID.
func (s *Service) ImportExternalCodexThread(projID string, rec agentproto.ThreadImportRecord) (agentproto.Session, bool, error) {
	return s.store.ImportExternalThread(projID, rec)
}

// UpdateSessionAny mutates an active or archived session atomically and notifies index listeners when changed.
func (s *Service) UpdateSessionAny(sessionID string, touchUpdatedAt bool, fn func(*agentproto.Session) bool) (agentproto.Session, bool, error) {
	updated, snap, changed, err := s.store.UpdateSessionAny(sessionID, touchUpdatedAt, fn)
	if err != nil {
		return agentproto.Session{}, false, err
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	return updated, changed, nil
}

// NotifyRuntimeRevisionIndexChanged increments runtime revision and notifies index subscribers.
func (s *Service) NotifyRuntimeRevisionIndexChanged() {
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
}

// HasBackgroundWorkOrQueuedTurns reports whether sessionID has active background tasks or queued follow-up turns.
func (s *Service) HasBackgroundWorkOrQueuedTurns(sessionID string) bool {
	return s.hasBackgroundWorkForSession(sessionID, time.Now()) || s.hasQueuedTurns(sessionID)
}

// SideChatFramingConstant returns the canonical framing text marker used on forked sidechats.
func SideChatFramingConstant() string {
	return agentproto.SideChatFraming
}

// EmitSessionEvent delivers a SessionEvent through Service's ordered batcher.
func (s *Service) EmitSessionEvent(ev agentproto.SessionEvent) {
	s.emitEvent(ev)
}

// DiagEvent writes a low-noise structured diagnostic event if diagnostics are enabled.
func (s *Service) DiagEvent(category, event string, fields map[string]any) {
	s.diagEvent(category, event, fields)
}

// DiagOperationFailure records a categorized operation failure diagnostic entry.
func (s *Service) DiagOperationFailure(event, stage string, sess agentproto.Session, err error) {
	s.diagOperationFailure(event, stage, sess, err)
}

// ResolveRuntimeEnvironment returns the active Codex CLI executable path and shell environment.
func (s *Service) ResolveRuntimeEnvironment(ctx context.Context) (string, []string, error) {
	return s.resolveRuntimeEnvironment(ctx)
}

// ResolveSessionCwd returns the effective working directory (leased worktree, worktree path, or project root).
func (s *Service) ResolveSessionCwd(sess agentproto.Session, proj agentproto.Project) string {
	return s.resolveSessionCwd(sess, proj)
}

// SessionToolEnvironment returns managed tool environment variables injected into session threads.
func (s *Service) SessionToolEnvironment(sessionID string) map[string]string {
	return s.sessionToolEnvironment(sessionID)
}

// SetSessionExtraEnvProvider installs an optional per-session environment provider
// (used by kongd to inject Tier 1 AI proxy settings without circular imports).
func (s *Service) SetSessionExtraEnvProvider(fn func(ctx context.Context, sess agentproto.Session, profile agentproto.ExecutionProfile) (map[string]string, error)) {
	if s == nil {
		return
	}
	s.hooks.hookMu.Lock()
	s.hooks.sessionExtraEnv = fn
	s.hooks.hookMu.Unlock()
}

func (s *Service) resolveSessionExtraEnv(ctx context.Context, sess agentproto.Session, profile agentproto.ExecutionProfile) map[string]string {
	if s == nil {
		return nil
	}
	s.hooks.hookMu.RLock()
	fn := s.hooks.sessionExtraEnv
	s.hooks.hookMu.RUnlock()
	if fn == nil {
		return nil
	}
	env, err := fn(ctx, sess, profile)
	if err != nil || len(env) == 0 {
		return nil
	}
	return env
}

// SessionToolConfig returns the effective tool environment map and stable signature for sessionID.
func (s *Service) SessionToolConfig(sessionID string) (map[string]string, string) {
	return s.sessionToolConfig(sessionID)
}

// RecordToolConfig records the last applied thread tool-config signature for sessionID.
func (s *Service) RecordToolConfig(sessionID, threadID, sig string) {
	s.recordToolConfig(sessionID, threadID, sig)
}

// ToolConfigCurrent reports whether sessionID/threadID already uses sig without requiring reload.
func (s *Service) ToolConfigCurrent(sessionID, threadID, sig string, shellEnv map[string]string) bool {
	return s.toolConfigCurrent(sessionID, threadID, sig, shellEnv)
}

// ResetThreadToolConfigs clears cached thread tool-config signatures after process recycle or exit.
func (s *Service) ResetThreadToolConfigs() {
	s.resetThreadToolConfigs()
}

// LiveAttachedMCP returns any active dynamic MCP gateway endpoint and bearer token for sessionID.
func (s *Service) LiveAttachedMCP(sessionID string) (string, string, bool) {
	return s.liveAttachedMCP(sessionID)
}

// IsSharedMCPAttached reports whether sessionID/threadID already carries matching MCP configuration.
func (s *Service) IsSharedMCPAttached(sessionID, threadID, endpoint, token, toolsSig string) bool {
	return s.isSharedMCPAttached(sessionID, threadID, endpoint, token, toolsSig)
}

// RecordSharedMCPAttachment records the active MCP configuration attached to sessionID/threadID.
func (s *Service) RecordSharedMCPAttachment(sessionID, threadID, endpoint, token, toolsSig string) {
	s.recordSharedMCPAttachment(sessionID, threadID, endpoint, token, toolsSig)
}

// ClearAllSharedMCPAttachments drops all cached per-thread MCP attachments when the server restarts.
func (s *Service) ClearAllSharedMCPAttachments() {
	s.clearAllSharedMCPAttachments()
}

// ComposeCodexDeveloperInstructions builds the creation/scheduler developerInstructions block for a thread.
func (s *Service) ComposeCodexDeveloperInstructions(sess agentproto.Session, proj agentproto.Project, plan TurnPlan, effProfile agentproto.ExecutionProfile) (string, bool) {
	return s.composeCodexDeveloperInstructions(sess, proj, plan, effProfile)
}

// BuildCodexThreadConfigWithShellEnv serializes reasoning effort, MCP config, and shell env into Codex thread config JSON.
func BuildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken string, shellEnv map[string]string) json.RawMessage {
	return buildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken, shellEnv)
}

// CodexResumeEffortConfig serializes an explicit reasoning effort override for thread/resume.
func CodexResumeEffortConfig(effort string) json.RawMessage {
	return codexResumeEffortConfig(effort)
}

// WaitPendingRequest registers req, awaits a UI decision, and returns the resolved response payload.
func (s *Service) WaitPendingRequest(ctx context.Context, req agentproto.PendingRequest, defaultResp any, resolve func(agentproto.RequestDecision) (any, string, error)) (any, error) {
	return s.waitPendingRequest(ctx, shown(s, req.SessionID, req), defaultResp, givenAnswers(s, req.SessionID, resolve))
}

// CancelPendingRequestsForSession resolves all outstanding interactive requests for sessionID with outcome.
func (s *Service) CancelPendingRequestsForSession(sessionID, outcome string) {
	s.cancelPendingRequestsForSession(sessionID, outcome)
}

// ResolveApprovalOwnerByThreadID maps threadID to its owning session, project, and optional subagent metadata.
func (s *Service) ResolveApprovalOwnerByThreadID(threadID string) (agentproto.Session, agentproto.Project, *agentproto.Session, bool) {
	return s.resolveApprovalOwnerByThreadID(threadID)
}

// EvaluateSchedulerApproval runs synchronous HookChain approval policies before queuing a UI request.
func (s *Service) EvaluateSchedulerApproval(ctx context.Context, sess agentproto.Session, req ApprovalRequest) (ApprovalDecision, error) {
	return s.evaluateSchedulerApproval(ctx, sess, req)
}

// CallGatewayTool invokes a registered programmatic dynamic tool handler or MCPGateway tool for sessionID.
func (s *Service) CallGatewayTool(ctx context.Context, sessionID, callID, tool string, args any, rawArgs json.RawMessage) (handled bool, text string, success bool, err error) {
	name := strings.TrimSpace(tool)
	if s.hooks.dynamicTools != nil {
		if handler := s.hooks.dynamicTools[name]; handler != nil {
			resText, ok, callErr := handler(ctx, sessionID, callID, name, args)
			return true, resText, ok, callErr
		}
	}
	gw := s.Gateway()
	if gw == nil || sessionID == "" {
		return false, "", false, nil
	}
	if _, isCtrl := BuiltInControlToolBaseName(name); !isCtrl && name != agentproto.CtrlMCPToolTask {
		return false, "", false, nil
	}
	if gated, reason := gw.IsToolGated(sessionID, name); gated {
		if reason == "" {
			reason = "tool not currently allowed in this phase"
		}
		return true, "", false, errors.New(reason)
	}
	resJSON, callErr := gw.CallTool(ctx, sessionID, name, rawArgs)
	if callErr != nil {
		return true, callErr.Error(), false, nil
	}
	return true, string(resJSON), true, nil
}

// RefreshChatGPTAuthTokens invokes the configured ChatGPT OAuth token refresh callback, if any.
func (s *Service) RefreshChatGPTAuthTokens(ctx context.Context, params ChatGPTAuthTokensRefreshParams) (ChatGPTAuthTokensRefreshResult, error) {
	if s == nil || s.hooks.authRefreshHandler == nil {
		return ChatGPTAuthTokensRefreshResult{}, errors.New("chatgpt auth token refresh handler not configured")
	}
	return s.hooks.authRefreshHandler(ctx, params)
}

// RecordItemApproval stores an approval decision outcome and attribution onto an interactive item.
func (s *Service) RecordItemApproval(sessionID, itemID, outcome, attribution string) {
	s.recordItemApproval(sessionID, itemID, outcome, attribution)
}

// RecordAnsweredInput persists an answered interactive prompt summary for hydration matching.
func (s *Service) RecordAnsweredInput(sessionID string, rec agentproto.AnsweredInputRecord) {
	s.recordAnsweredInput(sessionID, rec)
}

// HasActiveOrStartingTurn reports whether sessionID has an active or starting turn.
func (s *Service) HasActiveOrStartingTurn(sessionID string) bool {
	return s.hasActiveOrStartingTurn(sessionID)
}

// OnNotificationTurnStarted promotes a starting turn to active and returns whether an interrupt was queued.
func (s *Service) OnNotificationTurnStarted(sessionID, turnID string) bool {
	return s.onNotificationTurnStarted(sessionID, turnID)
}

// ResolveTurnIDForThread resolves a notification's turnID onto the active turn for sessionID when omitted.
func (s *Service) ResolveTurnIDForThread(sess agentproto.Session, rawThreadID, rawTurnID string) string {
	return s.resolveTurnIDForThread(sess, rawThreadID, rawTurnID)
}

// RecordTurnSpeedTier records whether a turn ran on fast/priority tier vs standard tier.
func (s *Service) RecordTurnSpeedTier(sessionID, turnID, tier string) {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "fast", "priority":
		s.recordTurnSpeed(sessionID, turnID, "fast")
	default:
		s.recordTurnSpeed(sessionID, turnID, "standard")
	}
}

// RecordCodexTokenUsage stores updated token counters and emits token_usage_updated events.
func (s *Service) RecordCodexTokenUsage(threadID, turnID string, snap agentproto.TokenUsageSnapshot) {
	s.recordTokenUsageSnapshot(threadID, turnID, snap, false)
}

// SyncCodexTokenUsage stores the counters a conversation is taken up again
// with. They repeat what was used before, so they count as no model call.
func (s *Service) SyncCodexTokenUsage(threadID string, snap agentproto.TokenUsageSnapshot) {
	s.recordTokenUsageSnapshot(threadID, "", snap, true)
}

// HydrateTokenUsageFromRollout backfills token usage from thread rollout files if memory is empty.
func (s *Service) HydrateTokenUsageFromRollout(sessionID, rolloutPath string) {
	s.hydrateTokenUsageFromRollout(sessionID, rolloutPath)
}

// SeedTokenUsageIfAbsent seeds in-memory token usage from hydrated turns when not already populated.
func (s *Service) SeedTokenUsageIfAbsent(sessionID string, usage *agentproto.TokenUsageSnapshot) {
	s.seedTokenUsageIfAbsent(sessionID, usage)
}

// IsSteeredClientID reports whether clientID originated from a local steer operation in sessionID.
func (s *Service) IsSteeredClientID(sessionID, clientID string) bool {
	return s.isSteeredClientID(sessionID, clientID)
}

// HasLiveUserItemForTurn reports whether sessionID/turnID already recorded a non-steer user turn item other than excludeItemID.
func (s *Service) HasLiveUserItemForTurn(sessionID, turnID, excludeItemID string) bool {
	return s.hasLiveUserItemForTurn(sessionID, turnID, excludeItemID)
}

// ApplyTrackedItemMeta merges tracked local metadata onto ti during hydration or live conversion.
func (s *Service) ApplyTrackedItemMeta(sessionID, turnID, clientID string, ti *agentproto.TurnItem) {
	s.applyTrackedItemMeta(sessionID, turnID, clientID, ti)
}

// OverlayHydratedTurnMeta applies tracked item metadata and running-compaction flags across turns.
func (s *Service) OverlayHydratedTurnMeta(sessionID string, clientIDByItemID map[string]string, turns []agentproto.HydrateTurn) {
	s.overlayHydratedTurnMetaByClientID(sessionID, clientIDByItemID, turns)
}

// LookupLiveFileChanges returns streamed file-change entries buffered for sessionID/turnID/itemID.
func (s *Service) LookupLiveFileChanges(sessionID, turnID, itemID string) []agentproto.FileChangeMeta {
	return s.lookupLiveFileChanges(sessionID, turnID, itemID)
}

// SetLiveFileChanges buffers streamed file-change entries until item completion.
func (s *Service) SetLiveFileChanges(sessionID, turnID, itemID string, changes []agentproto.FileChangeMeta) {
	s.setLiveFileChanges(sessionID, turnID, itemID, changes)
}

// DeleteLiveFileChanges clears buffered streamed file-change entries for itemID.
func (s *Service) DeleteLiveFileChanges(sessionID, turnID, itemID string) {
	s.deleteLiveFileChanges(sessionID, turnID, itemID)
}

// MarkThoughtStarted records start timestamp for a reasoning/compaction item.
func (s *Service) MarkThoughtStarted(sessionID, turnID, itemID string) {
	s.markThoughtStarted(sessionID, turnID, itemID)
}

// TakeThoughtDurationMs consumes and returns elapsed duration in milliseconds for itemID.
func (s *Service) TakeThoughtDurationMs(sessionID, turnID, itemID string) int64 {
	return s.takeThoughtDurationMs(sessionID, turnID, itemID)
}

// OnStepToolStarted records active tool start for step-duration speed tracking.
func (s *Service) OnStepToolStarted(sessionID, itemID string, at time.Time) {
	s.onStepToolStarted(sessionID, itemID, at)
}

// OnStepToolCompleted records tool completion for step-duration speed tracking.
func (s *Service) OnStepToolCompleted(sessionID, itemID string, at time.Time) {
	s.onStepToolCompleted(sessionID, itemID, at)
}

// MaterializeInlineImage persists base64 inline image data into session media storage.
func (s *Service) MaterializeInlineImage(sessionID, source, itemID, rawResult string) (string, bool) {
	return s.materializeInlineImage(sessionID, source, itemID, rawResult)
}

// RestoreViewedImagesFromRollout recovers image media paths from rollout files for image_view items.
func (s *Service) RestoreViewedImagesFromRollout(ctx context.Context, sessionID, rolloutPath string, turns []agentproto.HydrateTurn) bool {
	return s.restoreViewedImagesFromRollout(ctx, sessionID, rolloutPath, turns)
}

// NoteCompactionRequested records pre-compaction context size when manual compaction starts.
func (s *Service) NoteCompactionRequested(sessionID string) {
	s.noteCompactionRequested(sessionID)
}

// NoteCompactionItemStarted records pre-compaction token metrics for a compaction item.
func (s *Service) NoteCompactionItemStarted(sessionID string, ti *agentproto.TurnItem) {
	s.noteCompactionItemStarted(sessionID, ti)
}

// NoteCompactionItemCompleted records post-compaction token metrics for a compaction item.
func (s *Service) NoteCompactionItemCompleted(sessionID string, ti *agentproto.TurnItem) {
	s.noteCompactionItemCompleted(sessionID, ti)
}

// MarkCompactionItemRunning tracks an active compaction item so abort settlement can close it cleanly.
func (s *Service) MarkCompactionItemRunning(sessionID, turnID, itemID string) {
	s.markCompactionItemRunning(sessionID, turnID, itemID)
}

// UnmarkCompactionItemRunning removes an active compaction item once completed.
func (s *Service) UnmarkCompactionItemRunning(sessionID, turnID, itemID string) {
	s.unmarkCompactionItemRunning(sessionID, turnID, itemID)
}

// NoteCompactionContextRestoreNeeded flags that developer context items must be re-injected next turn.
func (s *Service) NoteCompactionContextRestoreNeeded(sessionID string) {
	s.noteCompactionContextRestoreNeeded(sessionID)
}

// TakePendingContextRestoreItems returns queued developer context items needing post-compaction injection.
func (s *Service) TakePendingContextRestoreItems(sessionID string) []json.RawMessage {
	return s.takePendingContextRestoreItems(sessionID)
}

// SettleAbortedCompactionItems marks incomplete compaction items as failed/interrupted on turn end.
func (s *Service) SettleAbortedCompactionItems(sessionID, threadID, turnID, termStatus string) {
	s.settleAbortedCompactionItems(sessionID, threadID, turnID, termStatus)
}

// StreamSeq returns the current stream sequence and active turn ID for sessionID.
func (s *Service) StreamSeq(sessionID string) (uint64, string) {
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	if st := s.streams.streamBySession[sessionID]; st != nil {
		return st.lastSeq, st.activeTurnID
	}
	return 0, ""
}

// OverlayLiveStreamOnHydrateWithSeq overlays live streaming items on top of hydrated turns without sequence races.
func (s *Service) OverlayLiveStreamOnHydrateWithSeq(sessionID, activeTurnID string, turns []agentproto.HydrateTurn, preLoadSeq uint64, preActiveTurnID string) ([]agentproto.HydrateTurn, string, uint64) {
	return s.overlayLiveStreamOnHydrateWithSeq(sessionID, activeTurnID, turns, preLoadSeq, preActiveTurnID)
}

// OverlayPersistedSchedulerEvents merges persisted scheduler timeline cards into hydrated turns.
func (s *Service) OverlayPersistedSchedulerEvents(sessionID string, turns []agentproto.HydrateTurn) []agentproto.HydrateTurn {
	return s.overlayPersistedSchedulerEvents(sessionID, turns)
}

// OverlaySchedulerEventsOnPage overlays the persisted scheduler events that
// belong to one page of a session's turns.
func (s *Service) OverlaySchedulerEventsOnPage(sessionID string, turns []agentproto.HydrateTurn, page SchedulerEventPage) []agentproto.HydrateTurn {
	return overlaySchedulerEventsOnPage(s.loadPersistedSchedulerEvents(sessionID), turns, page)
}

// HasSchedulerEventSince reports whether a scheduler event was recorded for a
// session at or after a time.
func (s *Service) HasSchedulerEventSince(sessionID string, sinceMs int64) bool {
	return slices.ContainsFunc(s.loadPersistedSchedulerEvents(sessionID), func(rec persistedSchedulerEvent) bool {
		return rec.Meta.CreatedAtMs >= sinceMs
	})
}

// InvalidateSkillsCache clears cached skill catalogs across sessions.
func (s *Service) InvalidateSkillsCache() {
	s.invalidateSkillsCache()
}

// SetSessionTurnDiff stores the latest cumulative turn diff for sessionID.
func (s *Service) SetSessionTurnDiff(sessionID, diff string) (string, bool) {
	return s.setSessionTurnDiff(sessionID, diff)
}

// ClearSessionTurnDiff removes stored cumulative turn diff for sessionID.
func (s *Service) ClearSessionTurnDiff(sessionID string) {
	s.clearSessionTurnDiff(sessionID)
}

// AppendSessionWarning records a deduplicated warning on sessionID and reports if newly added.
func (s *Service) AppendSessionWarning(sessionID, msg string) bool {
	return s.appendSessionWarning(sessionID, msg)
}

// BroadcastGlobalWarning appends and broadcasts a warning across Codex sessions.
func (s *Service) BroadcastGlobalWarning(evType, msg string) {
	s.broadcastGlobalWarning(evType, msg)
}

// SetSessionModelReroute records a model reroute summary for sessionID.
func (s *Service) SetSessionModelReroute(sessionID, desc string) bool {
	return s.setSessionModelReroute(sessionID, desc)
}

// ClearSessionRuntimeMeta clears tracked turn/item/token metadata after rewind or session deletion.
func (s *Service) ClearSessionRuntimeMeta(sessionID string) {
	s.clearSessionRuntimeMeta(sessionID)
}

// ApplyServerPredictionText stores and emits an updated prompt prediction text for threadID.
func (s *Service) ApplyServerPredictionText(threadID, sourceTurnID, rawText string) {
	s.applyServerPredictionText(threadID, sourceTurnID, rawText)
}

// ApplyGoalUpdate updates stored Goal metadata and optionally emits a goal_updated event.
func (s *Service) ApplyGoalUpdate(sessionID, threadID string, goal *agentproto.GoalState, emit bool) {
	s.applyGoalUpdate(sessionID, threadID, goal, emit)
}

// RegisterChildThread records parentThreadID -> childThreadID linkage for subagent resolution.
func (s *Service) RegisterChildThread(parentThreadID, childThreadID string) {
	s.registerChildThread(parentThreadID, childThreadID)
}

// WaitForResourceTurnStop waits for sessionID's active turn to settle during resource abort.
func (s *Service) WaitForResourceTurnStop(ctx context.Context, sessionID string) error {
	return s.waitForResourceTurnStop(ctx, sessionID)
}

// MarkAncestorTurnInterrupted flags threadID/turnID as interrupted so spawning subagents cascade cleanly.
func (s *Service) MarkAncestorTurnInterrupted(threadID, turnID string) {
	s.markAncestorTurnInterrupted(threadID, turnID)
}

// SyncSubagentAndEmit persists subagent session updates and emits parent timeline updates.
func (s *Service) SyncSubagentAndEmit(p SubagentSyncInput) {
	s.syncSubagentAndEmit(subagentSyncParams{
		parentSess:     p.ParentSess,
		parentThreadID: p.ParentThreadID,
		parentTurnID:   p.ParentTurnID,
		childThreadID:  p.ChildThreadID,
		agentPath:      p.AgentPath,
		role:           p.Role,
		title:          p.Title,
		status:         p.Status,
		model:          p.Model,
		modelExplicit:  p.ModelExplicit,
		effort:         p.Effort,
		prompt:         p.Prompt,
		result:         p.Result,
		startedAtMs:    p.StartedAtMs,
		completedAtMs:  p.CompletedAtMs,
		createMissing:  p.CreateMissing,
	})
}

// HandleChildTurnStarted updates subagent turn-start state and triggers prompt backfill.
func (s *Service) HandleChildTurnStarted(sess agentproto.Session, threadID, turnID string) {
	s.handleChildTurnStarted(sess, threadID, turnID)
}

// HandleChildTurnCompleted finalizes subagent completion state and optional parent wakeup.
func (s *Service) HandleChildTurnCompleted(sess agentproto.Session, turnStatus string, completedItems []agentproto.TurnItem, errMsg string) {
	s.handleChildTurnCompleted(sess, turnStatus, completedItems, errMsg)
}

// HydrateSubagentInputItemsFromRollout fills subagent user prompt items from rollout logs.
func (s *Service) HydrateSubagentInputItemsFromRollout(sess agentproto.Session, rolloutPath, activeTurnID string, turns []agentproto.HydrateTurn) ([]agentproto.HydrateTurn, agentproto.Session) {
	return s.hydrateSubagentInputItemsFromRollout(sess, rolloutPath, activeTurnID, turns)
}

// RecordCodexWireRPC appends a wire RPC entry to sessionID's diagnostic wire trace buffer.
func (s *Service) RecordCodexWireRPC(sessionID, threadID, method, model, effort, title, content string) {
	s.recordCodexWireRPC(sessionID, threadID, method, model, effort, title, content)
}

// ReportCodexRateLimits stores the latest Codex rate-limit snapshot and emits usage updates.
func (s *Service) ReportCodexRateLimits(data CodexRateLimitsData) {
	s.reportCodexRateLimits(data)
}

// Package-level helper re-exports for internal/agentsvc/codex.

func RecordCodexRolloutPath(threadID, rolloutPath string) {
	recordCodexRolloutPath(threadID, rolloutPath)
}

func HydrateCompactionItemsFromRollout(rolloutPath string, turns []agentproto.HydrateTurn) {
	hydrateCompactionItemsFromRollout(rolloutPath, turns)
}

func TruncateUTF8Bytes(s string, maxBytes int) string {
	return truncateUTF8Bytes(s, maxBytes)
}

func TruncateHeadTailUTF8Bytes(s string, maxBytes int) string {
	return truncateHeadTailUTF8Bytes(s, maxBytes)
}

func NormalizeFileChangeDiffWithLimit(kind, raw string, rawIsPlainContent bool, diffCap int) (string, int, int, bool) {
	return normalizeFileChangeDiffWithLimit(kind, raw, rawIsPlainContent, diffCap)
}

func StripConversationContextFromTurns(turns []agentproto.HydrateTurn, sess agentproto.Session) {
	stripConversationContextFromTurns(turns, sess)
}

func (s *Service) ProbeProviderBinaryVersion(ctx context.Context, binPath string, env []string) agentproto.Semver {
	if s == nil {
		return agentproto.Semver{}
	}
	return s.probeBinaryVersionCached(ctx, binPath, env)
}

func (s *Service) MaybeBroadcastManagedProviderBinaryState(ctx context.Context) {
	if s == nil {
		return
	}
	s.broadcastCurrentBinaryState(ctx)
}

func (s *Service) ClearCachedCodexModels() {
	s.clearCachedCodexModels()
}

func (s *Service) HydrateWithoutProviderHistory(res agentproto.HydrateResult) agentproto.HydrateResult {
	return s.hydrateWithoutProviderHistory(res)
}

func (s *Service) PendingCountForSession(sessionID string) int {
	return s.pendingCountForSession(sessionID)
}

func FilterSideChatTurns(turns []agentproto.HydrateTurn, sess agentproto.Session) []agentproto.HydrateTurn {
	return filterSideChatTurns(turns, sess)
}

func SideChatOwnsTurn(sess agentproto.Session, turnID string) bool {
	return sideChatOwnsTurn(sess, turnID)
}

func (s *Service) BuildSideChatContext(ctx context.Context, sess agentproto.Session) (string, string) {
	return s.buildSideChatContext(ctx, sess)
}

func ApplySubagentAttribution(req *agentproto.PendingRequest, sub *agentproto.Session) {
	applySubagentAttribution(req, sub)
}

func (s *Service) RegisterPendingChildTurn(threadID, turnID string) {
	s.registerPendingChildTurn(threadID, turnID)
}

func (s *Service) ClearInterruptedThreadMarker(threadID string) {
	s.clearInterruptedThreadMarker(threadID)
}

func (s *Service) ReportSubagentProgress(childSess agentproto.Session, ti agentproto.TurnItem) {
	s.reportSubagentProgress(childSess, ti)
}

func (s *Service) UpdateSubagentTitleAndEmit(sess agentproto.Session, newTitle string) {
	s.updateSubagentTitleAndEmit(sess, newTitle)
}

func (s *Service) ClearSessionExtraRuntime(sessionID string) {
	s.clearSessionExtraRuntime(sessionID)
}

func (s *Service) ClearPreCompactionTokens(sessionID string) {
	s.clearPreCompactionTokens(sessionID)
}

func (s *Service) ActiveTurnForSession(sessionID string) string {
	return s.activeTurn(sessionID)
}

func (s *Service) StartOutOfTurnRuntime(sessionID, turnID string) {
	s.startOutOfTurnRuntime(sessionID, turnID)
}

func (s *Service) CompleteTurnRuntime(sessionID, turnID string) int64 {
	return s.completeTurnRuntime(sessionID, turnID)
}

func IsBuiltInControlToolName(name string) bool {
	return isBuiltInControlToolName(name)
}

func (s *Service) ListLocalAndAntigravitySkills(projectRoot string) []agentproto.SkillMeta {
	return s.listLocalAndAntigravitySkills(projectRoot)
}

func ExistingNativeThreadSet(snap agentproto.IndexSnapshot, engine string) map[string]bool {
	return existingNativeThreadSet(snap, engine)
}

func DiagTurnItemStats(items []agentproto.TurnItem) (map[string]int, bool, int, string) {
	return diagTurnItemStats(items)
}

// NotifyProviderStatusChanged notifies listeners when a driver's capabilities, models, or commands update live.
func (s *Service) NotifyProviderStatusChanged(snap agentproto.ProviderStatusSnapshot) {
	if s == nil {
		return
	}
	if cb := s.callbacks.onProviderStatusChanged; cb != nil {
		cb(snap)
	}
}

// NotifyRateLimitsUpdated notifies listeners of updated provider account usage windows.
func (s *Service) NotifyRateLimitsUpdated(lim kongproto.ProviderAccountLimits) {
	if s == nil {
		return
	}
	if cb := s.callbacks.onRateLimitsUpdated; cb != nil {
		cb(lim)
	}
}

// ActiveProviderSession returns the currently active managed ProviderSession for sessionID, if any.
func (s *Service) ActiveProviderSession(sessionID string) ProviderSession {
	if s == nil {
		return nil
	}
	return s.activeProviderSession(sessionID)
}

// ProbeDriverUsageLimits collects usage windows across registered drivers, invoking on-demand
// official probes for drivers implementing UsageLimitsProber and cached snapshots for others.
func (s *Service) ProbeDriverUsageLimits(ctx context.Context, refresh bool) []kongproto.ProviderAccountLimits {
	if s == nil {
		return nil
	}
	s.hooks.hookMu.RLock()
	drivers := make([]ProviderDriver, 0, len(s.hooks.drivers))
	for _, drv := range s.hooks.drivers {
		if drv != nil {
			drivers = append(drivers, drv)
		}
	}
	s.hooks.hookMu.RUnlock()
	var out []kongproto.ProviderAccountLimits
	for _, drv := range drivers {
		if p, ok := drv.(UsageLimitsProber); ok {
			out = append(out, p.ProbeUsageLimits(ctx, refresh)...)
			continue
		}
		if p, ok := drv.(CachedUsageLimitsProvider); ok {
			out = append(out, p.CachedUsageLimits()...)
		}
	}
	return out
}

// CachedDriverUsageLimits collects all cached/synthetic usage windows exposed by registered drivers.
func (s *Service) CachedDriverUsageLimits() []kongproto.ProviderAccountLimits {
	if s == nil {
		return nil
	}
	s.hooks.hookMu.RLock()
	drivers := make([]ProviderDriver, 0, len(s.hooks.drivers))
	for _, drv := range s.hooks.drivers {
		if drv != nil {
			drivers = append(drivers, drv)
		}
	}
	s.hooks.hookMu.RUnlock()
	var out []kongproto.ProviderAccountLimits
	for _, drv := range drivers {
		if p, ok := drv.(CachedUsageLimitsProvider); ok {
			out = append(out, p.CachedUsageLimits()...)
		}
	}
	return out
}

const MaxItemOutputBytes = maxItemOutputBytes

func CanonicalPathKey(raw string) string { return canonicalPathKey(raw) }
func EqualCleanPaths(a, b string) bool   { return equalCleanPaths(a, b) }
func CloneTurnForBudget(t agentproto.HydrateTurn) agentproto.HydrateTurn {
	return cloneHydrateTurn(t)
}
func CompareSemverStrings(a, b string) int { return compareSemverStrings(a, b) }

func (s *Service) ReadConfigJSON(key string, out any) bool {
	return s.readConfigJSON(key, out)
}

func (s *Service) WriteConfigJSON(key string, val any) error {
	return s.writeConfigJSON(key, val)
}

func (s *Service) CloseLiveProviderSession(sessionID string) {
	s.closeLiveProviderSession(sessionID)
}

func (s *Service) IsTurnActive(sessionID string) bool {
	return s.isTurnActive(sessionID)
}

func (s *Service) WithPendingCounts(snap agentproto.IndexSnapshot) agentproto.IndexSnapshot {
	return s.withPendingCounts(snap)
}

func (s *Service) NotifyIndexChanged(snap agentproto.IndexSnapshot) {
	s.notifyIndexChanged(snap)
}

func (s *Service) SessionTitlePrompt(sess agentproto.Session, regenerate bool) string {
	return s.sessionTitlePrompt(sess, regenerate)
}

func (s *Service) ImportExternalThread(projID string, rec agentproto.ThreadImportRecord) (agentproto.Session, bool, error) {
	if s == nil || s.store == nil {
		return agentproto.Session{}, false, ErrUnsupportedCapability
	}
	return s.store.ImportExternalThread(projID, rec)
}

func (s *Service) UpdateSessionWithIndex(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if s == nil || s.store == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrUnsupportedCapability
	}
	return s.store.UpdateSession(sessionID, fn)
}

func (s *Service) HasBackgroundWorkForSession(sessionID string, now time.Time) bool {
	return s.hasBackgroundWorkForSession(sessionID, now)
}

// ConfigDirForDriverInstance returns the configured directory for (driverName, instanceID).
func (s *Service) ConfigDirForDriverInstance(driverName, instanceID string) string {
	if drv, ok := s.Driver(driverName); ok && drv != nil {
		if r, ok := drv.(InstanceConfigDirResolver); ok {
			return r.ResolveConfigDirForInstance(instanceID)
		}
	}
	return ""
}

// ConfigDirsForDriver returns all unique config directories managed by driverName.
func (s *Service) ConfigDirsForDriver(driverName string) []string {
	if drv, ok := s.Driver(driverName); ok && drv != nil {
		if r, ok := drv.(InstanceConfigDirResolver); ok {
			return r.AllConfigDirs()
		}
	}
	return nil
}

// NotifyExternalCLIBinaryChanged notifies engine's BinaryChangeObserver driver outside locks.
func (s *Service) NotifyExternalCLIBinaryChanged(engine string) {
	if drv, ok := s.DriverForEngine(engine); ok && drv != nil {
		if obs, ok := drv.(BinaryChangeObserver); ok {
			obs.OnExternalCLIBinaryChanged()
		}
	}
}

// NotifyExternalCLIBinaryStateChanged notifies a driver's BinaryChangeObserver after binary state broadcasts.
func (s *Service) NotifyExternalCLIBinaryStateChanged(st agentproto.ProviderBinaryState) {
	if drv, ok := s.DriverForEngine(st.Driver); ok && drv != nil {
		if obs, ok := drv.(BinaryChangeObserver); ok {
			obs.OnExternalCLIBinaryStateChanged(st)
		}
	}
}

// NotifyDriverTurnSettled informs a session's TurnSettledObserver driver after turn completion.
func (s *Service) NotifyDriverTurnSettled(sess agentproto.Session) {
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if obs, ok := drv.(TurnSettledObserver); ok {
			obs.OnTurnSettled(sess)
		}
	}
}

// FindSessionAndProject returns the active session and its owning project by sessionID.
func (s *Service) FindSessionAndProject(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	if s == nil || s.store == nil {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return s.store.FindSession(sessionID)
}

// ActiveNativeThreadIDForSession returns sess's current native thread ID, or "".
func (s *Service) ActiveNativeThreadIDForSession(sessionID string) string {
	if s == nil || s.store == nil || sessionID == "" {
		return ""
	}
	if sess, _, ok := s.store.FindSession(sessionID); ok {
		return sess.ActiveNativeThreadID()
	}
	return ""
}

// NotifyProviderBinaryStateChanged forwards a driver's binary state update to subscribers.
func (s *Service) NotifyProviderBinaryStateChanged(st agentproto.ProviderBinaryState) {
	if s == nil {
		return
	}
	if cb := s.callbacks.onBinaryStateChanged; cb != nil {
		cb(st)
	}
}
