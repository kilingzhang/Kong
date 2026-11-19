//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver"
)

const maxRecentCommandsPerSession = 12

var _ SchedulerHost = (*Service)(nil)

// ProfileRegistry returns the Service's ExecutionProfile registry.
func (s *Service) ProfileRegistry() *ProfileRegistry {
	return s.profiles
}

// SwitchService returns the Service's 4-state ProviderSwitchService.
func (s *Service) SwitchService() *ProviderSwitchService {
	return s.switcher
}

// Profiles lists the 5 built-in semantic slots plus sorted custom ExecutionProfiles.
func (s *Service) Profiles() []ExecutionProfile {
	if s.profiles == nil {
		return DefaultBuiltInProfiles()
	}
	return s.profiles.List()
}

// UpsertProfile updates or inserts an ExecutionProfile and persists custom/overridden entries in Store.
func (s *Service) UpsertProfile(profile ExecutionProfile) (ExecutionProfile, IndexSnapshot, error) {
	if s.profiles == nil {
		s.profiles = NewProfileRegistry()
	}
	updated, err := s.profiles.Upsert(profile)
	if err != nil {
		return ExecutionProfile{}, IndexSnapshot{}, err
	}
	snap, err := s.store.SetProfiles(s.profiles.List())
	if err != nil {
		return ExecutionProfile{}, IndexSnapshot{}, err
	}
	snap = s.withPendingCounts(snap)
	s.notifyIndexChanged(snap)
	return updated, snap, nil
}

// DeleteProfile deletes a custom ExecutionProfile or resets a built-in slot back to its default.
func (s *Service) DeleteProfile(id string) (IndexSnapshot, error) {
	if s.profiles == nil {
		s.profiles = NewProfileRegistry()
	}
	if err := s.profiles.Delete(id); err != nil {
		return IndexSnapshot{}, err
	}
	snap, err := s.store.SetProfiles(s.profiles.List())
	if err != nil {
		return IndexSnapshot{}, err
	}
	snap = s.withPendingCounts(snap)
	s.notifyIndexChanged(snap)
	return snap, nil
}

// RegisterDriver registers or replaces a ProviderDriver on Service.
func (s *Service) RegisterDriver(drv ProviderDriver) {
	if drv == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(drv.Name()))
	if key == "" {
		return
	}
	s.hookMu.Lock()
	if s.drivers == nil {
		s.drivers = make(map[string]ProviderDriver)
	}
	s.drivers[key] = drv
	s.hookMu.Unlock()
}

// Driver looks up a registered ProviderDriver by name.
func (s *Service) Driver(name string) (ProviderDriver, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return nil, false
	}
	s.hookMu.RLock()
	drv, ok := s.drivers[key]
	s.hookMu.RUnlock()
	return drv, ok
}

// SetHookChain attaches the active HookChain orchestrating built-in SchedulerModules.
func (s *Service) SetHookChain(chain HookChain) {
	s.hookMu.Lock()
	s.hookChain = chain
	s.hookMu.Unlock()
}

// HookChain returns the attached HookChain, if any.
func (s *Service) HookChain() HookChain {
	s.hookMu.RLock()
	chain := s.hookChain
	s.hookMu.RUnlock()
	return chain
}

// SetMCPGateway attaches the internal dynamic control MCP gateway.
func (s *Service) SetMCPGateway(gw MCPGateway) {
	s.hookMu.Lock()
	s.mcpGateway = gw
	s.hookMu.Unlock()
}

// SetWorktrees attaches the WorktreeManager lease pool.
func (s *Service) SetWorktrees(mgr WorktreeManager) {
	s.hookMu.Lock()
	s.worktreeMgr = mgr
	s.hookMu.Unlock()
}

// FindSessionAny looks up an active or archived session whose project is active.
func (s *Service) FindSessionAny(sessionID string) (Session, Project, bool) {
	return s.store.FindSessionAny(sessionID)
}

// ChildSessions returns cloned direct child sessions owned by parentSessionID.
func (s *Service) ChildSessions(parentSessionID string) []Session {
	return s.store.ChildSessions(parentSessionID)
}

// UpdateSession mutates an active session atomically and broadcasts the updated index snapshot.
func (s *Service) UpdateSession(sessionID string, fn func(*Session)) (Session, error) {
	sess, snap, err := s.store.UpdateSession(sessionID, fn)
	if err != nil {
		return Session{}, err
	}
	s.notifyIndexChanged(s.withPendingCounts(snap))
	return sess, nil
}

// ResolveProfile resolves slotOrID against parent.UserSelection and optional producing author profile.
func (s *Service) ResolveProfile(slotOrID string, parent Session, author *ExecutionProfile) (ExecutionProfile, error) {
	if s.profiles == nil {
		s.profiles = NewProfileRegistry()
	}
	return s.profiles.Resolve(slotOrID, parent, author)
}

// SpawnChildSession creates and persists an isolated Swarm worker or verifier child session.
func (s *Service) SpawnChildSession(ctx context.Context, opts SpawnChildSessionOptions) (Session, error) {
	parent, _, ok := s.store.FindSession(opts.ParentSessionID)
	if !ok {
		return Session{}, ErrSessionNotFound
	}
	if strings.TrimSpace(opts.Profile.ID) == "" && strings.TrimSpace(opts.Profile.Driver) == "" {
		resolved, err := s.ResolveProfile(ProfileSlotInherit, parent, nil)
		if err == nil {
			opts.Profile = resolved
		}
	}
	child, snap, err := s.store.CreateSwarmChildSession(parent, opts)
	if err != nil {
		return Session{}, err
	}
	if gw := s.Gateway(); gw != nil && !allSchedulersNil(&child) && len(gw.VisibleTools(&child)) > 0 {
		_, _, _ = gw.AttachSession(&child)
	}
	s.notifyIndexChanged(s.withPendingCounts(snap))
	return child, nil
}

// WakeSession starts or enqueues a continuation turn on sessionID with optional profile override and handoff context.
func (s *Service) WakeSession(ctx context.Context, sessionID, prompt string, override *ExecutionProfile, handoff *HandoffBundle) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	// Detach woken turn lifetime from transient caller contexts (e.g. HTTP /mcp tool requests)
	// and bind it to the Service lifecycle instead.
	wakeCtx := s.serviceRunCtx()
	opts := TurnOptions{
		RuntimeMode:     sess.RuntimeMode,
		IsSchedulerTurn: true,
	}
	if override != nil {
		cp := override.Clone()
		opts.ProfileOverride = &cp
	}
	if handoff != nil {
		hb := *handoff
		hb.RecentCommands = slices.Clone(handoff.RecentCommands)
		hb.TouchedFiles = slices.Clone(handoff.TouchedFiles)
		hb.UserQueuedDelta = slices.Clone(handoff.UserQueuedDelta)
		opts.Handoff = &hb
	}
	if sess.Schedulers.Swarm != nil {
		// Swarm members must never have duplicate overlapping or queued wake turns:
		// if a turn is already active/starting, unread board messages are caught by
		// BeforeTurnStart, P3 ParkGuard [31], or P4 IdleObserver.
		if s.isSessionBusyForQueue(sessionID, sess) {
			return nil
		}
		epoch, reserved := s.tryReserveTurnSlot(sessionID, 0, false)
		if !reserved {
			return nil
		}
		_, _, err := s.executeScheduledOrDirectTurnWithEpoch(wakeCtx, sessionID, prompt, opts, epoch)
		return err
	}
	if s.isSessionBusyForQueue(sessionID, sess) {
		return s.enqueueSchedulerWakeTurn(sessionID, prompt, opts)
	}
	_, _, err := s.StartTurnWithOptions(wakeCtx, sessionID, prompt, opts)
	return err
}

// InterruptSession cancels the currently running turn on sessionID, if any.
func (s *Service) InterruptSession(ctx context.Context, sessionID string) error {
	return s.InterruptTurn(ctx, sessionID)
}

// CloseChildSession interrupts and archives or deletes a child session and revokes its MCP token.
func (s *Service) CloseChildSession(ctx context.Context, sessionID string, deleteRecord bool) error {
	_ = s.InterruptTurn(ctx, sessionID)
	s.closeLiveProviderSession(sessionID)
	s.takeTurnTracking(sessionID)
	s.clearTurnSlotState(sessionID)
	s.resetSchedulerLoopCount(sessionID)
	if gw := s.Gateway(); gw != nil {
		gw.RevokeSession(sessionID)
	}
	if hc := s.HookChain(); hc != nil {
		hc.ResetSessionWatermarks(sessionID)
	}
	if deleteRecord {
		_, err := s.DeleteSession(ctx, sessionID)
		if errors.Is(err, ErrSessionNotFound) {
			return nil
		}
		return err
	}
	_, err := s.ArchiveSession(ctx, sessionID)
	if errors.Is(err, ErrSessionNotFound) {
		return nil
	}
	return err
}

// RecordSessionCommand records a bounded CommandSummary and optional touched file paths for HandoffBundle assembly.
func (s *Service) RecordSessionCommand(sessionID string, cmd CommandSummary, touchedFiles ...string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cmd.StderrTail = CapUTF8BytesTail(cmd.StderrTail, MaxHandoffCommandTailBytes)
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	if strings.TrimSpace(cmd.Command) != "" {
		list := append(s.recentCommandsBySess[sessionID], cmd)
		if len(list) > maxRecentCommandsPerSession {
			list = slices.Clone(list[len(list)-maxRecentCommandsPerSession:])
		}
		s.recentCommandsBySess[sessionID] = list
	}
	if len(touchedFiles) > 0 {
		existing := s.touchedFilesBySess[sessionID]
		for _, p := range touchedFiles {
			clean := strings.TrimSpace(p)
			if clean != "" && !slices.Contains(existing, clean) {
				existing = append(existing, clean)
			}
		}
		s.touchedFilesBySess[sessionID] = existing
	}
}

// SessionDiffAndCommands returns the latest unified diff, bounded recent command summaries, and touched files for sessionID.
func (s *Service) SessionDiffAndCommands(sessionID string) (unifiedDiff string, recent []CommandSummary, touchedFiles []string) {
	s.runtimeMu.Lock()
	unifiedDiff = CapUTF8BytesHead(s.turnDiffBySession[sessionID], MaxHandoffUnifiedDiffBytes)
	for key, changes := range s.liveFileChanges {
		if key.sessionID != sessionID {
			continue
		}
		for _, ch := range changes {
			p := strings.TrimSpace(ch.Path)
			if p != "" && !slices.Contains(touchedFiles, p) {
				touchedFiles = append(touchedFiles, p)
			}
		}
	}
	s.runtimeMu.Unlock()

	s.hookMu.RLock()
	for _, cmd := range s.recentCommandsBySess[sessionID] {
		recent = append(recent, cmd)
	}
	for _, p := range s.touchedFilesBySess[sessionID] {
		if !slices.Contains(touchedFiles, p) {
			touchedFiles = append(touchedFiles, p)
		}
	}
	s.hookMu.RUnlock()

	// Also harvest commandExecution / fileChange items from live stream state if not yet recorded via RecordSessionCommand.
	s.streamMu.Lock()
	if st := s.streamBySession[sessionID]; st != nil {
		for _, id := range st.liveOrder {
			entry := st.liveItems[id]
			if entry == nil {
				continue
			}
			it := entry.item
			if it.Kind == "commandExecution" && strings.TrimSpace(it.Command) != "" && len(recent) < maxRecentCommandsPerSession {
				code := 0
				if it.ExitCode != nil {
					code = int(*it.ExitCode)
				}
				recent = append(recent, CommandSummary{
					Command:    it.Command,
					ExitCode:   code,
					StderrTail: CapUTF8BytesTail(it.Output, MaxHandoffCommandTailBytes),
				})
			}
			for _, ch := range it.Changes {
				p := strings.TrimSpace(ch.Path)
				if p != "" && !slices.Contains(touchedFiles, p) {
					touchedFiles = append(touchedFiles, p)
				}
			}
		}
	}
	s.streamMu.Unlock()
	return unifiedDiff, recent, touchedFiles
}

// EmitSchedulerEvent broadcasts a live SchedulerEventMeta timeline update to session subscribers.
func (s *Service) EmitSchedulerEvent(sessionID string, ev SchedulerEventMeta) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cp := ev
	itemID := newID("sched")
	ti := TurnItem{
		ID:             itemID,
		Kind:           "scheduler_event",
		Phase:          cp.ToPhase,
		Text:           cp.Title,
		Output:         cp.Detail,
		Status:         "completed",
		CompletedAtMs:  cp.CreatedAtMs,
		SchedulerEvent: &cp,
	}
	s.emitEvent(SessionEvent{
		SessionID:      sessionID,
		TurnID:         cp.TargetTurnID,
		ItemID:         itemID,
		Type:           "scheduler_event",
		Title:          cp.Title,
		Text:           cp.Detail,
		Item:           &ti,
		SchedulerEvent: &cp,
	})
}

// EmitSwarmBoardDelta broadcasts a bounded cursor-paged SwarmBoardDelta frame to session subscribers.
func (s *Service) EmitSwarmBoardDelta(sessionID string, delta SwarmBoardDelta) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cp := delta
	s.emitEvent(SessionEvent{
		SessionID:  sessionID,
		Type:       "swarm_board_delta",
		SwarmDelta: &cp,
	})
}

// Gateway returns the attached MCPGateway, if configured.
func (s *Service) Gateway() MCPGateway {
	s.hookMu.RLock()
	gw := s.mcpGateway
	s.hookMu.RUnlock()
	return gw
}

// Worktrees returns the attached WorktreeManager, if configured.
func (s *Service) Worktrees() WorktreeManager {
	s.hookMu.RLock()
	mgr := s.worktreeMgr
	s.hookMu.RUnlock()
	return mgr
}

// EnsureCodexProcess returns the shared on-demand codex app-server process, spawning it if needed.
func (s *Service) EnsureCodexProcess(ctx context.Context) (*appserver.Process, error) {
	proc, _, err := s.ensureProcess(ctx)
	return proc, err
}

// ListCodexModels lists models exposed by the shared codex app-server process.
func (s *Service) ListCodexModels(ctx context.Context) ([]ModelOption, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	models, err := listAllModels(ctx, proc.Client)
	if err != nil {
		return nil, err
	}
	s.setCachedCodexModels(models)
	return models, nil
}

