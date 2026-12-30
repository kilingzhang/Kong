//go:build !ios && !android

// Package agentsvc runs Kong sessions across provider engines, schedulers, and scheduled tasks.
// Active spec: docs/specs/scheduling-and-sessions.md
package agentsvc

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentproto"
)

const (
	schedulerContextOpenTag  = "<kong_scheduler_context>"
	schedulerContextCloseTag = "</kong_scheduler_context>"
)

type managedProviderSession struct {
	ps ProviderSession
	// driverName is the driver of the agent that runs, also when the agent runs
	// on another computer and ps only passes its turns on.
	driverName     string
	providerInstID string
	cwd            string
	runtimeMode    string
	model          string
	effort         string
	serviceTier    string
	contextWindow  string
	alwaysThinking *bool
	ultracode      bool
	mcpAttached    bool
	mcpEndpoint    string
	mcpToken       string
	toolsSig       string
	caps           agentproto.ProviderCapabilities
	detached       *atomic.Bool
}

func (m *managedProviderSession) markDetached() {
	if m != nil && m.detached != nil {
		m.detached.Store(true)
	}
}

type pendingSelectionQueueSession interface {
	QueuePendingSelection(profile agentproto.ExecutionProfile)
}

type steerOwnTurnChecker interface {
	SteerNeedsOwnTurn(ctx context.Context, req ProviderTurnRequest) bool
}

type activeTurnTracking struct {
	turnID               string
	prompt               string
	attachments          []string
	media                []agentproto.MediaInput
	skills               []agentproto.SkillInput
	mentions             []agentproto.MentionInput
	startedAtMs          int64
	steeredUsers         []agentproto.TurnItem
	activeProfile        agentproto.ExecutionProfile
	isSchedulerTurn      bool
	isScheduledOverride  bool
	isSubagentWake       bool
	direction            turnDirection
	resourceDiagnosticID string
	assistantText        strings.Builder
	assistantSpans       []assistantTextSpan
	lastDeltaItemID      string
	tokensUsed           int64
	use                  turnUseCount
	startedAt            time.Time
	controlSignal        string
	controlPayload       json.RawMessage
	goalCompleted        bool
	lastError            string
	lastRetryError       string
	isRateLimited        bool
	isTransientFault     bool
	titleTimer           *time.Timer // set until the early title of the turn is due
}

// turnDirection records who directs a turn: what started it, and whether
// the user has since steered a message into it.
type turnDirection struct {
	origin      string   // TurnOrigin* for the turn's first prompt
	refs        []string // what the events that started it are tracked by
	userSteered bool
}

// assistantTextSpan marks where one answer item's streamed text begins inside assistantText.
// A span starts at the blank line that separates it from the previous item, if any.
type assistantTextSpan struct {
	itemID string
	start  int
}

// appendAssistantDelta records streamed assistant text. Items are separated by
// a blank line so the turn's text keeps the line structure of each item.
func (tr *activeTurnTracking) appendAssistantDelta(itemID, delta string) {
	startsItem := itemID != "" && itemID != tr.lastDeltaItemID
	if startsItem {
		tr.assistantSpans = append(tr.assistantSpans, assistantTextSpan{itemID: itemID, start: tr.assistantText.Len()})
	}
	if tr.assistantText.Len() > 0 && startsItem {
		tr.assistantText.WriteString("\n\n")
	}
	tr.assistantText.WriteString(delta)
	tr.lastDeltaItemID = itemID
}

// noteAnswerDelta records streamed answer text of the running turn.
func (s *Service) noteAnswerDelta(sessionID, itemID, delta string) {
	s.noteAnswer(sessionID, func(tr *activeTurnTracking) { tr.appendAssistantDelta(itemID, delta) })
}

// noteAnswerItem records a finished answer item of an engine that streams none.
func (s *Service) noteAnswerItem(sessionID, text string) {
	s.noteAnswer(sessionID, func(tr *activeTurnTracking) {
		if tr.assistantText.Len() == 0 {
			tr.assistantText.WriteString(text)
		}
	})
}

func (s *Service) noteAnswer(sessionID string, record func(tr *activeTurnTracking)) {
	titleDue := false
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		record(tr)
		titleDue = tr.takeTitleDue(sessionTitleFirstWords)
	}
	s.sched.schedMu.Unlock()
	if titleDue {
		s.titleDuringTurn(sessionID)
	}
}

// dropAssistantItemText removes the text that one answer item streamed before the provider
// reported the answer as restricted, so no downstream consumer receives that text.
func (tr *activeTurnTracking) dropAssistantItemText(itemID string) {
	if itemID == "" {
		return
	}
	dropAt := -1
	for idx, span := range tr.assistantSpans {
		if span.itemID == itemID {
			dropAt = idx
			break
		}
	}
	if dropAt < 0 {
		return
	}
	start := tr.assistantSpans[dropAt].start
	end := tr.assistantText.Len()
	if dropAt+1 < len(tr.assistantSpans) {
		end = tr.assistantSpans[dropAt+1].start
	}
	kept := tr.assistantText.String()
	kept = kept[:start] + kept[end:]
	removed := end - start
	if start == 0 && strings.HasPrefix(kept, "\n\n") {
		kept = kept[2:]
		removed += 2
	}
	tr.assistantText.Reset()
	tr.assistantText.WriteString(kept)
	for idx := dropAt + 1; idx < len(tr.assistantSpans); idx++ {
		if idx == dropAt+1 {
			tr.assistantSpans[idx].start = start
			continue
		}
		tr.assistantSpans[idx].start -= removed
	}
	tr.assistantSpans = slices.Delete(tr.assistantSpans, dropAt, dropAt+1)
}

// RegisterSlashCommandHandler installs an all-engine slash command router (/goal, /orchestrator, /orc).
func (s *Service) RegisterSlashCommandHandler(fn SlashCommandHandler) {
	if fn == nil {
		return
	}
	s.hooks.hookMu.Lock()
	s.hooks.slashHandlers = append(s.hooks.slashHandlers, fn)
	s.hooks.hookMu.Unlock()
}

// RegisterUserInterjectionHandler installs a callback invoked when a user sends a follow-up message
// while a session is actively executing (e.g. Orchestrator execute phase soft-gate handback).
func (s *Service) RegisterUserInterjectionHandler(fn UserInterjectionHandler) {
	if fn == nil {
		return
	}
	s.hooks.hookMu.Lock()
	s.hooks.interjectionHandlers = append(s.hooks.interjectionHandlers, fn)
	s.hooks.hookMu.Unlock()
}

// NotifyUserInterjection notifies registered interjection handlers that the user sent text mid-run.
func (s *Service) NotifyUserInterjection(sessionID, text string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || turnOriginForPrompt(text, false) != TurnOriginUser { // a notice is not the user speaking
		return
	}
	s.hooks.hookMu.RLock()
	handlers := slices.Clone(s.hooks.interjectionHandlers)
	s.hooks.hookMu.RUnlock()
	for _, fn := range handlers {
		if fn != nil {
			fn(sid, text)
		}
	}
}

// RecordControlSignal records an internal control tool invocation (goal_complete, plan_exit,
// plan_enter) onto the active turn outcome tracker so OnTurnSettled receives it.
func (s *Service) RecordControlSignal(sessionID, toolName string, args json.RawMessage) {
	sid := strings.TrimSpace(sessionID)
	name := strings.TrimSpace(toolName)
	if sid == "" || name == "" {
		return
	}
	s.sched.schedMu.Lock()
	tr := s.sched.turnTrackBySess[sid]
	if tr == nil {
		tr = &activeTurnTracking{startedAt: time.Now()}
		s.sched.turnTrackBySess[sid] = tr
	}
	tr.controlSignal = name
	if len(args) > 0 {
		tr.controlPayload = append(json.RawMessage(nil), args...)
	}
	if name == "goal_complete" {
		tr.goalCompleted = true
	}
	s.sched.schedMu.Unlock()
}

// ActiveProfileRegistry returns the active ExecutionProfile registry (alias for ProfileRegistry).
func (s *Service) ActiveProfileRegistry() *ProfileRegistry {
	return s.ProfileRegistry()
}

// SendTurn starts a turn on sessionID with explicit TurnOptions (SchedulerHost convenience wrapper).
func (s *Service) SendTurn(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (agentproto.Session, string, error) {
	return s.StartTurnWithOptions(ctx, sessionID, prompt, opts)
}

// ReleaseWorktree releases leaseID via the attached WorktreeManager if configured.
func (s *Service) ReleaseWorktree(ctx context.Context, leaseID string, force bool) error {
	wt := s.Worktrees()
	if wt == nil || strings.TrimSpace(leaseID) == "" {
		return nil
	}
	return wt.Release(ctx, strings.TrimSpace(leaseID), force)
}

// NotifyToolsChanged pushes an MCP notifications/tools/list_changed event for sessionID.
func (s *Service) NotifyToolsChanged(sessionID string) {
	if gw := s.Gateway(); gw != nil {
		gw.NotifyToolsChanged(sessionID)
	}
}

// toolsFollowMode has the agent read its tools again when a change of mode
// gives or takes one.
func (s *Service) toolsFollowMode(before, after agentproto.Session) {
	if before.MayUseKongAPI() != after.MayUseKongAPI() {
		s.NotifyToolsChanged(after.ID)
	}
}

// EmitGoalState broadcasts a thread_goal_updated or thread_goal_cleared event for UI synchronization.
func (s *Service) EmitGoalState(sessionID string, goal *agentproto.GoalState) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}
	if goal == nil {
		s.emitEvent(agentproto.SessionEvent{
			Type:      "thread_goal_cleared",
			SessionID: sess.ID,
			ThreadID:  sess.ActiveNativeThreadID(),
		})
		return
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "thread_goal_updated",
		SessionID: sess.ID,
		ThreadID:  sess.ActiveNativeThreadID(),
		Goal:      agentproto.CloneGoal(goal),
	})
}

func (s *Service) pauseActiveGoalOnKernelStop(sessionID, title, reason string) {
	now := time.Now()
	keepWake := s.sessionHasDelegatedWake(sessionID)
	paused := false
	updated, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		if st.Schedulers.Goal != nil && agentproto.NormalizeThreadGoalStatus(st.Schedulers.Goal.Status) == "active" {
			st.Schedulers.Goal.Status = "paused"
			if keepWake {
				st.Schedulers.Goal.ResumeOnWake = true
			}
			st.Schedulers.Goal.UpdatedAt = now.Unix()
			paused = true
		}
	})
	if err != nil || !paused {
		return
	}
	s.notifyIndexChanged(s.withPendingCounts(snap))
	s.NotifyToolsChanged(sessionID)
	s.EmitGoalState(sessionID, updated.Schedulers.Goal)
	s.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
		Module:      "goal",
		EventKind:   "goal_paused",
		Title:       title,
		Detail:      strings.TrimSpace(reason),
		CreatedAtMs: now.UnixMilli(),
	})
}

func (s *Service) resolveSessionCwd(sess agentproto.Session, proj agentproto.Project) string {
	if sess.ProjectHost != "" {
		// The other computer mounts the right checkout; its paths mean
		// something else here.
		return sess.MountRoot()
	}
	if leaseID := strings.TrimSpace(sess.WorktreeLeaseID); leaseID != "" {
		if wt := s.Worktrees(); wt != nil {
			if lease, ok := wt.Get(leaseID); ok && strings.TrimSpace(lease.Path) != "" {
				return strings.TrimSpace(lease.Path)
			}
		}
	}
	if wtPath := strings.TrimSpace(sess.WorktreePath); wtPath != "" {
		return wtPath
	}
	return strings.TrimSpace(proj.RootPath)
}

func (s *Service) hasRegisteredSlashHandlers() bool {
	s.hooks.hookMu.RLock()
	n := len(s.hooks.slashHandlers)
	s.hooks.hookMu.RUnlock()
	return n > 0
}

func (s *Service) dispatchSlashCommand(ctx context.Context, sessionID, prompt string, hasNonText bool) (SlashCommandResult, error) {
	// Goal and Orchestrator never run in a bot's chat: the bot
	// schedules its own work through routines and bot work.
	// The text reaches the bot as an ordinary message.
	if sess, _, ok := s.store.FindSession(sessionID); ok && sess.IsBotChat() {
		return SlashCommandResult{}, nil
	}
	s.hooks.hookMu.RLock()
	handlers := slices.Clone(s.hooks.slashHandlers)
	s.hooks.hookMu.RUnlock()
	for _, fn := range handlers {
		if fn == nil {
			continue
		}
		res, err := fn(ctx, sessionID, prompt, hasNonText)
		if err != nil {
			return SlashCommandResult{Handled: true}, err
		}
		if res.Handled {
			return res, nil
		}
	}
	return SlashCommandResult{}, nil
}

// startTurnWithScheduling is the unified multi-engine, scheduler-aware entry point for StartTurnWithOptions.
func (s *Service) startTurnWithScheduling(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (agentproto.Session, string, error) {
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	// Inline @file mentions already appear in prompt text; only external payloads
	// (attachments, media, skills) count as non-text inputs that control-only slash
	// commands must not silently drop.
	hasNonText := len(cleanAttachments) > 0 || len(cleanMedia) > 0 || len(cleanSkills) > 0

	if opts.Translation == agentproto.TranslationOnStart && strings.HasPrefix(strings.TrimSpace(prompt), "/") {
		// A command may go on as another prompt, so what is sent is settled here.
		if err := s.startPromptTranslation(ctx, sessionID, prompt, opts).apply(&prompt, &opts); err != nil {
			sess, _, _ := s.store.FindSession(sessionID)
			return sess, "", err
		}
		opts.Translation = agentproto.TranslationUnset
	}
	if !opts.IsSchedulerTurn {
		if s.hasRegisteredSlashHandlers() {
			cmdRes, err := s.dispatchSlashCommand(ctx, sessionID, prompt, hasNonText)
			if err != nil {
				sess, _, _ := s.store.FindSession(sessionID)
				return sess, "", err
			}
			if cmdRes.Handled {
				if cmdRes.StopActiveRun {
					_ = s.interruptTurn(ctx, sessionID, false)
				}
				if strings.TrimSpace(cmdRes.StartPrompt) != "" {
					nextOpts := opts
					nextOpts.IsSchedulerTurn = true
					if strings.TrimSpace(cmdRes.TitleSeed) != "" {
						nextOpts.FallbackTitleSeed = strings.TrimSpace(cmdRes.TitleSeed)
					}
					return s.executeScheduledOrDirectTurn(ctx, sessionID, cmdRes.StartPrompt, nextOpts)
				}
				return cmdRes.Session, "", nil
			}
		} else {
			// Legacy Codex /goal fallback when no external scheduler slash handlers are attached.
			command := agentproto.ParseGoalCommand(prompt, hasNonText)
			if command != nil {
				return s.startGoalCommand(ctx, sessionID, *command, opts)
			}
		}
	}

	return s.executeScheduledOrDirectTurn(ctx, sessionID, prompt, opts)
}

func (s *Service) serviceRunCtx() context.Context {
	if s.sched.schedCtx != nil {
		return s.sched.schedCtx
	}
	return context.Background()
}

func (s *Service) tryReserveTurnSlot(sessionID string, expectedEpoch uint64, checkEpoch bool) (uint64, bool) {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if s.sched.turnActiveBySess == nil {
		s.sched.turnActiveBySess = make(map[string]bool)
	}
	if s.sched.turnEpochBySess == nil {
		s.sched.turnEpochBySess = make(map[string]uint64)
	}
	if s.sched.turnActiveBySess[sessionID] {
		return 0, false
	}
	if checkEpoch && s.sched.turnEpochBySess[sessionID] != expectedEpoch {
		return 0, false
	}
	s.sched.turnEpochBySess[sessionID]++
	s.sched.turnActiveBySess[sessionID] = true
	return s.sched.turnEpochBySess[sessionID], true
}

func (s *Service) markTurnSlotActive(sessionID string) uint64 {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if s.sched.turnActiveBySess == nil {
		s.sched.turnActiveBySess = make(map[string]bool)
	}
	if s.sched.turnEpochBySess == nil {
		s.sched.turnEpochBySess = make(map[string]uint64)
	}
	s.sched.turnEpochBySess[sessionID]++
	s.sched.turnActiveBySess[sessionID] = true
	return s.sched.turnEpochBySess[sessionID]
}

func (s *Service) releaseTurnSlot(sessionID string) {
	s.sched.schedMu.Lock()
	delete(s.sched.turnActiveBySess, sessionID)
	s.sched.schedMu.Unlock()
	s.attachedTurnEnded(sessionID)
	s.rescheduleAutoArchive()
}

func (s *Service) releaseTurnSlotIfEpoch(sessionID string, epoch uint64) {
	s.sched.schedMu.Lock()
	if s.sched.turnEpochBySess[sessionID] == epoch {
		delete(s.sched.turnActiveBySess, sessionID)
	}
	s.sched.schedMu.Unlock()
	s.attachedTurnEnded(sessionID)
	s.rescheduleAutoArchive()
}

func (s *Service) clearTurnSlotState(sessionID string) {
	s.sched.schedMu.Lock()
	delete(s.sched.turnActiveBySess, sessionID)
	delete(s.sched.turnEpochBySess, sessionID)
	delete(s.sched.approvalGrantsBySess, sessionID)
	delete(s.sched.cycleStartedAtBySess, sessionID)
	delete(s.sched.heldCompletionBySess, sessionID)
	delete(s.sched.missingReplyContinuesBySess, sessionID)
	delete(s.sched.deferredBgUnreadBySess, sessionID)
	if h := s.sched.crossEngineSteerBySess[sessionID]; h != nil {
		delete(s.sched.crossEngineSteerBySess, sessionID)
		h.markSettled()
	}
	s.sched.schedMu.Unlock()
	s.attachedTurnEnded(sessionID)
}

type crossEngineSteerPhase uint8

const (
	crossEngineSteerStopping crossEngineSteerPhase = iota
	crossEngineSteerLaunching
	// crossEngineSteerRestarting: the live agent takes a message in by ending
	// its turn and starting another.
	crossEngineSteerRestarting
)

type crossEngineSteerHandoff struct {
	phase   crossEngineSteerPhase
	settled chan struct{}
	once    sync.Once
}

// takes reports whether the end of a turn is a step of the handoff, not the end
// of the session's work. An agent that restarts may also just finish.
func (h *crossEngineSteerHandoff) takes(turnStatus string) bool {
	return h != nil && (h.phase == crossEngineSteerStopping || h.phase == crossEngineSteerRestarting && turnStatus == "interrupted")
}

func (h *crossEngineSteerHandoff) markSettled() {
	if h == nil {
		return
	}
	h.once.Do(func() { close(h.settled) })
}

func (s *Service) beginCrossEngineSteerHandoff(sessionID string, phase crossEngineSteerPhase) (*crossEngineSteerHandoff, bool) {
	if s == nil || sessionID == "" {
		return nil, false
	}
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if s.sched.crossEngineSteerBySess == nil {
		s.sched.crossEngineSteerBySess = make(map[string]*crossEngineSteerHandoff)
	}
	if s.sched.crossEngineSteerBySess[sessionID] != nil {
		return nil, false
	}
	h := &crossEngineSteerHandoff{
		phase:   phase,
		settled: make(chan struct{}),
	}
	s.sched.crossEngineSteerBySess[sessionID] = h
	return h, true
}

// markCrossEngineSteerLaunching switches an active handoff from intercepting the old
// turn's completion to merely holding ActiveTurnCount / busy guards while the target
// engine turn starts, guaranteeing zero idle gap before StartTurnWithOptions returns.
func (s *Service) markCrossEngineSteerLaunching(sessionID string, h *crossEngineSteerHandoff) {
	if s == nil || sessionID == "" || h == nil {
		return
	}
	s.sched.schedMu.Lock()
	if s.sched.crossEngineSteerBySess[sessionID] == h {
		h.phase = crossEngineSteerLaunching
	}
	s.sched.schedMu.Unlock()
}

func (s *Service) endCrossEngineSteerHandoff(sessionID string, h *crossEngineSteerHandoff) {
	if s == nil || sessionID == "" || h == nil {
		return
	}
	s.sched.schedMu.Lock()
	if s.sched.crossEngineSteerBySess[sessionID] == h {
		delete(s.sched.crossEngineSteerBySess, sessionID)
	}
	s.sched.schedMu.Unlock()
}

func (s *Service) hasCrossEngineSteerHandoff(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	s.sched.schedMu.Lock()
	ok := s.sched.crossEngineSteerBySess[sessionID] != nil
	s.sched.schedMu.Unlock()
	return ok
}

func (s *Service) notifyCrossEngineSteerSettled(sessionID, turnStatus string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	s.sched.schedMu.Lock()
	h := s.sched.crossEngineSteerBySess[sessionID]
	intercept := h.takes(turnStatus)
	if intercept && h.phase == crossEngineSteerRestarting {
		h.phase = crossEngineSteerLaunching // the next end is the new turn's own
	}
	s.sched.schedMu.Unlock()
	if !intercept {
		return false
	}
	h.markSettled()
	return true
}

type turnCompletionState struct {
	sessionID      string
	turnID         string
	turnStatus     string
	terminalStatus string
	errMsg         string
	errClass       string
	errResetAt     string
	errActionURL   string
	suppressUnread bool
	skipUnread     bool
	markSideChat   bool
}

type heldTurnCompletion struct {
	epoch uint64
	state turnCompletionState
}

func (s *Service) applyTurnCompletionState(cfg turnCompletionState, holdRunning bool) {
	if s == nil || cfg.sessionID == "" {
		return
	}
	if !holdRunning && cfg.terminalStatus == "idle" {
		// Make the handoff durable before replacing the foreground "running" status.
		s.checkpointBackgroundWork(false)
	}
	nowMs := time.Now().UnixMilli()
	_, _ = s.updateTurnSession(cfg.sessionID, func(st *agentproto.Session) {
		st.TurnStartPending = false
		if holdRunning {
			st.Status = "running"
			if st.TurnStartedAt == nil {
				t := nowMs
				st.TurnStartedAt = &t
			}
		} else {
			st.Status = cfg.terminalStatus
			st.TurnStartedAt = nil
		}
		if cfg.errMsg != "" {
			st.LastError = cfg.errMsg
			st.LastErrorClass = cfg.errClass
			st.LastErrorResetAt = cfg.errResetAt
			st.LastErrorActionURL = cfg.errActionURL
		} else {
			st.ClearErrorState()
			if !holdRunning && cfg.terminalStatus == "idle" {
				st.UsageLimitRecovery = nil
				if st.RestartRecovery != nil {
					st.RestartRecovery.ContinuationChain = 0
					st.RestartRecovery.PendingRestartNote = ""
				}
			}
		}
		if !cfg.skipUnread {
			turnKey := ""
			if cfg.turnID != "" {
				turnKey = "turn:" + cfg.turnID
			}
			if holdRunning || cfg.suppressUnread || st.IsHiddenChild() {
				st.HasUnread = false
				if !holdRunning {
					if cfg.turnStatus == "interrupted" && turnKey != "" {
						st.LastUnreadKey = turnKey
						st.AckedUnreadKey = turnKey
					} else if st.LastUnreadKey != "" {
						st.AckedUnreadKey = st.LastUnreadKey
					}
				}
			} else {
				st.HasUnread = true
				if turnKey != "" {
					st.LastUnreadKey = turnKey
					if st.AckedUnreadKey == turnKey {
						st.AckedUnreadKey = ""
					}
				}
			}
		}
		if cfg.markSideChat && st.IsSideChat() && cfg.turnID != "" {
			st.EnsureSideChatState().CompletedTurnID = cfg.turnID
		}
	})
	if !holdRunning && cfg.terminalStatus == "error" && cfg.errClass == "usage_limit" && cfg.errResetAt != "" {
		s.maybeArmUsageLimitRecovery(cfg.sessionID, cfg.errMsg, cfg.errResetAt)
	}
}

// beginPostTurnSettlement commits turn-end store state while keeping Status="running"
// across immediate queue drains, cross-engine steer handoffs, or scheduler post-turn
// evaluation so the sidebar never flickers to Recents before the continuation turn starts.
func (s *Service) beginPostTurnSettlement(cfg turnCompletionState, willDrainQueue, schedHandlesPostTurn bool) bool {
	s.sched.schedMu.Lock()
	h := s.sched.crossEngineSteerBySess[cfg.sessionID]
	hasCrossSteer := h.takes(cfg.turnStatus)
	holdRunning := willDrainQueue || schedHandlesPostTurn || hasCrossSteer
	if hasCrossSteer {
		cfg.suppressUnread = true
	}
	if holdRunning {
		if s.sched.heldCompletionBySess == nil {
			s.sched.heldCompletionBySess = make(map[string]heldTurnCompletion)
		}
		s.sched.heldCompletionBySess[cfg.sessionID] = heldTurnCompletion{
			epoch: s.sched.turnEpochBySess[cfg.sessionID],
			state: cfg,
		}
	} else {
		delete(s.sched.heldCompletionBySess, cfg.sessionID)
	}
	s.sched.schedMu.Unlock()
	s.applyTurnCompletionState(cfg, holdRunning)
	s.noteScheduledTurnEnded(cfg.sessionID, cfg.turnID, cfg.turnStatus, cfg.errMsg)
	return holdRunning
}

func (s *Service) clearHeldTurnCompletion(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.sched.schedMu.Lock()
	delete(s.sched.heldCompletionBySess, sessionID)
	s.sched.schedMu.Unlock()
}

func (s *Service) hasHeldTurnCompletion(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	s.sched.schedMu.Lock()
	_, ok := s.sched.heldCompletionBySess[sessionID]
	s.sched.schedMu.Unlock()
	return ok
}

func (s *Service) releaseHeldTurnCompletion(sessionID string, expectedEpoch uint64, checkEpoch bool, overrideStatus, overrideErr string) {
	if s == nil || sessionID == "" {
		return
	}
	if s.hasActiveOrStartingTurn(sessionID) || s.hasBackgroundWorkForSession(sessionID, time.Now()) {
		return
	}
	s.sched.schedMu.Lock()
	held, ok := s.sched.heldCompletionBySess[sessionID]
	if !ok || (checkEpoch && held.epoch != expectedEpoch) || s.sched.turnActiveBySess[sessionID] {
		s.sched.schedMu.Unlock()
		return
	}
	delete(s.sched.heldCompletionBySess, sessionID)
	s.sched.schedMu.Unlock()

	if overrideStatus != "" {
		held.state.terminalStatus = overrideStatus
	}
	if overrideErr != "" {
		held.state.errMsg = overrideErr
	}
	s.applyTurnCompletionState(held.state, false)
}

// resolveTurnStartedAt returns the cycle start timestamp for sessionID.
// A user-initiated turn starts a new cycle at nowMs; automatic scheduler
// continuations (IsSchedulerTurn) preserve the originating user turn's start
// time so live elapsed timers do not reset across phase handoffs.
func (s *Service) resolveTurnStartedAt(sessionID string, isSchedulerTurn bool, nowMs int64) int64 {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	delete(s.sched.heldCompletionBySess, sessionID)
	delete(s.sched.deferredBgUnreadBySess, sessionID)
	if s.sched.cycleStartedAtBySess == nil {
		s.sched.cycleStartedAtBySess = make(map[string]int64)
	}
	if isSchedulerTurn {
		if prev := s.sched.cycleStartedAtBySess[sessionID]; prev > 0 {
			return prev
		}
	} else {
		delete(s.sched.missingReplyContinuesBySess, sessionID)
	}
	s.sched.cycleStartedAtBySess[sessionID] = nowMs
	return nowMs
}

func (s *Service) currentTurnCycleStartedAt(sessionID string) int64 {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	return s.sched.cycleStartedAtBySess[sessionID]
}

func (s *Service) clearTurnCycleStartedAt(sessionID string) {
	s.sched.schedMu.Lock()
	delete(s.sched.cycleStartedAtBySess, sessionID)
	s.sched.schedMu.Unlock()
}

func deferredBackgroundUnreadKey(turnID string, nowMs int64) string {
	if tid := strings.TrimSpace(turnID); tid != "" {
		return "turn:" + tid
	}
	return "bg:" + strconv.FormatInt(nowMs, 10)
}

func (s *Service) setDeferredBackgroundUnread(sessionID, turnID string) {
	if s == nil || sessionID == "" {
		return
	}
	key := deferredBackgroundUnreadKey(turnID, time.Now().UnixMilli())
	s.sched.schedMu.Lock()
	if s.sched.deferredBgUnreadBySess == nil {
		s.sched.deferredBgUnreadBySess = make(map[string]string)
	}
	s.sched.deferredBgUnreadBySess[sessionID] = key
	s.sched.schedMu.Unlock()
}

func (s *Service) clearDeferredBackgroundUnread(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.sched.schedMu.Lock()
	delete(s.sched.deferredBgUnreadBySess, sessionID)
	s.sched.schedMu.Unlock()
}

func (s *Service) takeDeferredBackgroundUnread(sessionID string) string {
	if s == nil || sessionID == "" {
		return ""
	}
	s.sched.schedMu.Lock()
	key := s.sched.deferredBgUnreadBySess[sessionID]
	delete(s.sched.deferredBgUnreadBySess, sessionID)
	s.sched.schedMu.Unlock()
	return key
}

// flushDeferredBackgroundUnread marks a session unread once background tasks
// and post-task wakeup grace finish naturally after a foreground turn deferred
// unread notification while keeping the session in the running shelf.
func (s *Service) flushDeferredBackgroundUnread(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	if s.hasActiveOrStartingTurn(sessionID) || s.hasHeldTurnCompletion(sessionID) ||
		s.hasBackgroundWorkForSession(sessionID, time.Now()) || s.hasQueuedTurns(sessionID) {
		return false
	}
	key := s.takeDeferredBackgroundUnread(sessionID)
	if key == "" {
		return false
	}
	nowMs := time.Now().UnixMilli()
	_, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		if st.ArchivedAt != nil || st.SettledAt != nil || st.IsHiddenChild() || st.Status != "idle" {
			return false
		}
		st.HasUnread = true
		st.LastUnreadKey = key
		if st.AckedUnreadKey == key {
			st.AckedUnreadKey = ""
		}
		if nowMs > st.UpdatedAt {
			st.UpdatedAt = nowMs
		}
		return true
	})
	if err != nil || !changed {
		return false
	}
	s.checkpointBackgroundWork(false)
	s.notifyIndexChanged(snap)
	return true
}

func (s *Service) isTurnActive(sessionID string) bool {
	s.sched.schedMu.Lock()
	active := s.sched.turnActiveBySess[sessionID]
	s.sched.schedMu.Unlock()
	return active
}

func (s *Service) sessionTurnEpoch(sessionID string) uint64 {
	s.sched.schedMu.Lock()
	epoch := s.sched.turnEpochBySess[sessionID]
	s.sched.schedMu.Unlock()
	return epoch
}

func (s *Service) executeScheduledOrDirectTurn(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (agentproto.Session, string, error) {
	if !s.resourceTurnAllowed(sessionID, opts.ResourceDiagnosticID) {
		return agentproto.Session{}, "", agentproto.ErrResourcePaused
	}
	epoch := s.markTurnSlotActive(sessionID)
	return s.executeScheduledOrDirectTurnWithEpoch(ctx, sessionID, prompt, opts, epoch)
}

// SchedulerContext returns the Service's background scheduler lifecycle context.
func (s *Service) SchedulerContext() context.Context {
	if s == nil || s.sched.schedCtx == nil {
		return context.Background()
	}
	return s.sched.schedCtx
}

// WrapSchedulerContext wraps non-empty extra instructions in <kong_scheduler_context> tags unless already wrapped.
func WrapSchedulerContext(extra string) string {
	t := strings.TrimSpace(extra)
	if t == "" || strings.Contains(t, schedulerContextOpenTag) {
		return t
	}
	return schedulerContextOpenTag + "\n" + t + "\n" + schedulerContextCloseTag
}
