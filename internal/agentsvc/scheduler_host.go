//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

const (
	maxRecentCommandsPerSession           = 12
	maxPersistedSchedulerEventsPerSession = 128
)

type persistedSchedulerEvent struct {
	ID            string                        `json:"id"`
	TurnID        string                        `json:"turn_id,omitempty"`
	Meta          agentproto.SchedulerEventMeta `json:"meta"`
	Item          *agentproto.TurnItem          `json:"item,omitempty"`
	ExtensionWake string                        `json:"extension_wake,omitempty"`
}

var (
	_ SchedulerHost     = (*Service)(nil)
	_ InternalSteerHost = (*Service)(nil)
)

// ProfileRegistry returns the Service's ExecutionProfile registry.
func (s *Service) ProfileRegistry() *ProfileRegistry {
	return s.profiles
}

// SwitchService returns the Service's 4-state ProviderSwitchService.
func (s *Service) SwitchService() *ProviderSwitchService {
	return s.hooks.switcher
}

// Profiles lists the 5 built-in semantic slots plus sorted custom ExecutionProfiles.
func (s *Service) Profiles() []agentproto.ExecutionProfile {
	if s.profiles == nil {
		return DefaultBuiltInProfiles()
	}
	return s.profiles.List()
}

// UpsertProfile updates or inserts an ExecutionProfile and persists custom/overridden entries in Store.
func (s *Service) UpsertProfile(profile agentproto.ExecutionProfile) (agentproto.ExecutionProfile, agentproto.IndexSnapshot, error) {
	if s.profiles == nil {
		s.profiles = NewProfileRegistry()
	}
	updated, err := s.profiles.Upsert(profile)
	if err != nil {
		return agentproto.ExecutionProfile{}, agentproto.IndexSnapshot{}, err
	}
	snap, err := s.store.SetProfiles(s.profiles.List())
	if err != nil {
		return agentproto.ExecutionProfile{}, agentproto.IndexSnapshot{}, err
	}
	snap = s.withPendingCounts(snap)
	s.notifyIndexChanged(snap)
	return updated, snap, nil
}

// DeleteProfile deletes a custom ExecutionProfile or resets a built-in slot back to its default.
func (s *Service) DeleteProfile(id string) (agentproto.IndexSnapshot, error) {
	if s.profiles == nil {
		s.profiles = NewProfileRegistry()
	}
	if err := s.profiles.Delete(id); err != nil {
		return agentproto.IndexSnapshot{}, err
	}
	snap, err := s.store.SetProfiles(s.profiles.List())
	if err != nil {
		return agentproto.IndexSnapshot{}, err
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
	s.hooks.hookMu.Lock()
	if s.hooks.drivers == nil {
		s.hooks.drivers = make(map[string]ProviderDriver)
	}
	s.hooks.drivers[key] = drv
	s.hooks.hookMu.Unlock()
}

// Driver looks up a registered ProviderDriver by name.
func (s *Service) Driver(name string) (ProviderDriver, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return nil, false
	}
	s.hooks.hookMu.RLock()
	drv, ok := s.hooks.drivers[key]
	s.hooks.hookMu.RUnlock()
	return drv, ok
}

// SetHookChain attaches the active HookChain orchestrating built-in SchedulerModules.
func (s *Service) SetHookChain(chain HookChain) {
	s.hooks.hookMu.Lock()
	s.hooks.hookChain = chain
	s.hooks.hookMu.Unlock()
}

// HookChain returns the attached HookChain, if any.
func (s *Service) HookChain() HookChain {
	s.hooks.hookMu.RLock()
	chain := s.hooks.hookChain
	s.hooks.hookMu.RUnlock()
	return chain
}

// SetMCPGateway attaches the internal dynamic control MCP gateway.
func (s *Service) SetMCPGateway(gw MCPGateway) {
	s.hooks.hookMu.Lock()
	s.hooks.mcpGateway = gw
	s.hooks.hookMu.Unlock()
}

// SetWorktrees attaches the WorktreeManager lease pool.
func (s *Service) SetWorktrees(mgr WorktreeManager) {
	s.hooks.hookMu.Lock()
	s.hooks.worktreeMgr = mgr
	s.hooks.hookMu.Unlock()
}

// FindSessionAny looks up an active or archived session whose project is active.
func (s *Service) FindSessionAny(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	return s.store.FindSessionAny(sessionID)
}

// ChildSessions returns cloned direct child sessions owned by parentSessionID.
func (s *Service) ChildSessions(parentSessionID string) []agentproto.Session {
	return s.store.ChildSessions(parentSessionID)
}

// UpdateSession mutates an active session atomically and broadcasts the updated index snapshot.
func (s *Service) UpdateSession(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	sess, snap, err := s.store.UpdateSession(sessionID, fn)
	if err != nil {
		return agentproto.Session{}, err
	}
	s.notifyIndexChanged(s.withPendingCounts(snap))
	return sess, nil
}

// ResolveProfile resolves slotOrID against parent.UserSelection and optional producing author profile.
func (s *Service) ResolveProfile(slotOrID string, parent agentproto.Session, author *agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error) {
	if s.profiles == nil {
		s.profiles = NewProfileRegistry()
	}
	return s.profiles.Resolve(slotOrID, parent, author)
}

// SpawnChildSession creates and persists an isolated Swarm worker or verifier child session.
func (s *Service) SpawnChildSession(ctx context.Context, opts SpawnChildSessionOptions) (agentproto.Session, error) {
	if err := s.checkSessionCreationPolicy(opts.ParentSessionID); err != nil {
		return agentproto.Session{}, err
	}
	parent, project, ok := s.store.FindSession(opts.ParentSessionID)
	if !ok {
		return agentproto.Session{}, ErrSessionNotFound
	}
	if strings.TrimSpace(opts.Profile.ID) == "" && strings.TrimSpace(opts.Profile.Driver) == "" {
		resolved, err := s.ResolveProfile(agentproto.ProfileSlotInherit, parent, nil)
		if err == nil {
			opts.Profile = resolved
		}
	}
	selected, err := s.selectSessionDevice(ctx, agentproto.CreateSessionOptions{
		ProjectID:       parent.ProjectID,
		UserSelection:   &opts.Profile,
		WorktreeLeaseID: opts.WorktreeLeaseID,
	}, project)
	if err != nil {
		return agentproto.Session{}, err
	}
	if selected.UserSelection != nil {
		opts.Profile = selected.UserSelection.Clone()
	}
	child, snap, err := s.store.CreateSwarmChildSession(parent, opts)
	if err != nil {
		return agentproto.Session{}, err
	}
	s.notifyIndexChanged(s.withPendingCounts(snap))
	return child, nil
}

// WakeSession starts or enqueues a continuation turn on sessionID with optional profile override and handoff context.
func (s *Service) WakeSession(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) error {
	_, err := s.wakeSessionDetailed(ctx, sessionID, prompt, override, handoff)
	return err
}

func (s *Service) wakeSessionDetailed(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) (string, error) {
	if err := s.checkSessionCreationPolicy(sessionID); err != nil {
		return "", err
	}
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return "", ErrSessionNotFound
	}
	if sess.ResourcePaused() {
		return "", agentproto.ErrResourcePaused
	}
	// Detach woken turn lifetime from transient caller contexts (e.g. HTTP /mcp tool requests)
	// and bind it to the Service lifecycle instead.
	wakeCtx := s.serviceRunCtx()
	opts := agentproto.TurnOptions{
		RuntimeMode:     sess.RuntimeMode,
		IsSchedulerTurn: true,
		SkipTranslation: true,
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
			return "", nil
		}
		epoch, reserved := s.tryReserveTurnSlot(sessionID, 0, false)
		if !reserved {
			return "", nil
		}
		_, _, err := s.executeScheduledOrDirectTurnWithEpoch(wakeCtx, sessionID, prompt, opts, epoch)
		return "", err
	}
	if s.isSessionBusyForQueue(sessionID, sess) {
		return s.enqueueSchedulerWakeTurnDetailed(sessionID, prompt, opts)
	}
	_, _, err := s.StartTurnWithOptions(wakeCtx, sessionID, prompt, opts)
	return "", err
}

// InterruptSession cancels the currently running turn on sessionID, if any.
func (s *Service) InterruptSession(ctx context.Context, sessionID string) error {
	return s.InterruptTurn(ctx, sessionID)
}

// InterruptTurnKeepGoal cancels any active turn on sessionID without mutating
// the session's Goal status (used by Goal RPCs when preempting a run to start
// or explicitly transition a Goal).
func (s *Service) InterruptTurnKeepGoal(ctx context.Context, sessionID string) error {
	return s.interruptTurn(ctx, sessionID, false)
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
func (s *Service) RecordSessionCommand(sessionID string, cmd agentproto.CommandSummary, touchedFiles ...string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cmd.StderrTail = CapUTF8BytesTail(cmd.StderrTail, MaxHandoffCommandTailBytes)
	s.hooks.hookMu.Lock()
	defer s.hooks.hookMu.Unlock()
	if strings.TrimSpace(cmd.Command) != "" {
		list := append(s.hooks.recentCommandsBySess[sessionID], cmd)
		if len(list) > maxRecentCommandsPerSession {
			list = slices.Clone(list[len(list)-maxRecentCommandsPerSession:])
		}
		s.hooks.recentCommandsBySess[sessionID] = list
	}
	if len(touchedFiles) > 0 {
		existing := s.hooks.touchedFilesBySess[sessionID]
		for _, p := range touchedFiles {
			clean := strings.TrimSpace(p)
			if clean != "" && !slices.Contains(existing, clean) {
				existing = append(existing, clean)
			}
		}
		s.hooks.touchedFilesBySess[sessionID] = existing
	}
}

// SessionDiffAndCommands returns the latest unified diff, bounded recent command summaries, and touched files for sessionID.
func (s *Service) SessionDiffAndCommands(sessionID string) (unifiedDiff string, recent []agentproto.CommandSummary, touchedFiles []string) {
	s.turnRT.runtimeMu.Lock()
	unifiedDiff = CapUTF8BytesHead(s.turnRT.turnDiffBySession[sessionID], MaxHandoffUnifiedDiffBytes)
	for key, changes := range s.turnRT.liveFileChanges {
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
	s.turnRT.runtimeMu.Unlock()

	s.hooks.hookMu.RLock()
	for _, cmd := range s.hooks.recentCommandsBySess[sessionID] {
		recent = append(recent, cmd)
	}
	for _, p := range s.hooks.touchedFilesBySess[sessionID] {
		if !slices.Contains(touchedFiles, p) {
			touchedFiles = append(touchedFiles, p)
		}
	}
	s.hooks.hookMu.RUnlock()

	// Also harvest commandExecution / fileChange items from live stream state if not yet recorded via RecordSessionCommand.
	s.streams.streamMu.Lock()
	if st := s.streams.streamBySession[sessionID]; st != nil {
		for _, id := range st.liveOrder {
			entry := st.liveItems[id]
			if entry == nil {
				continue
			}
			it := entry.item
			if (it.Kind == "commandExecution" || it.Kind == "command") && strings.TrimSpace(it.Command) != "" && len(recent) < maxRecentCommandsPerSession {
				code := 0
				if it.ExitCode != nil {
					code = int(*it.ExitCode)
				}
				recent = append(recent, agentproto.CommandSummary{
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
	s.streams.streamMu.Unlock()
	return unifiedDiff, recent, touchedFiles
}

// completedTurnItems returns the items of the turn that has just settled as
// its transcript shows them: the items the driver attached to its
// turn_completed event, or else the items the live stream still holds for
// that turn. The live stream drops a turn's items once turn_completed is
// delivered, so callers must read them before that.
func (s *Service) completedTurnItems(sessionID, turnID string, attached []agentproto.TurnItem) []agentproto.TurnItem {
	if len(attached) > 0 {
		return attached
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		return nil
	}
	prefix := streamItemMapKey(turnID, "")
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	st := s.streams.streamBySession[sessionID]
	if st == nil {
		return nil
	}
	var items []agentproto.TurnItem
	for _, key := range st.liveOrder {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if entry := st.liveItems[key]; entry != nil && entry.item.ID != "" {
			items = append(items, cloneTurnItem(entry.item))
		}
	}
	return items
}

// EmitSchedulerEvent broadcasts a live SchedulerEventMeta timeline update to session subscribers
// and persists it per session so Goal/Orchestrator/Swarm milestone cards survive app & daemon restarts.
func (s *Service) EmitSchedulerEvent(sessionID string, ev agentproto.SchedulerEventMeta) {
	s.emitSchedulerEvent(sessionID, newID("sched"), ev)
}

func (s *Service) emitSchedulerEvent(sessionID, itemID string, ev agentproto.SchedulerEventMeta) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cp := ev
	if cp.CreatedAtMs <= 0 {
		cp.CreatedAtMs = time.Now().UnixMilli()
	}
	if cp.Module != "resource_protection" && strings.TrimSpace(cp.TargetTurnID) == "" {
		cp.TargetTurnID = s.activeTurn(sessionID)
	}
	rec := persistedSchedulerEvent{ID: itemID, TurnID: cp.TargetTurnID, Meta: cp}
	ti := schedulerTimelineItem(rec)
	if cp.Module == "resource_protection" {
		rec.Item = &ti
	}
	if !s.recordPersistedSchedulerEvent(sessionID, rec) {
		return
	}
	s.emitEvent(agentproto.SessionEvent{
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

func schedulerTimelineItem(rec persistedSchedulerEvent) agentproto.TurnItem {
	cp := rec.Meta
	return agentproto.TurnItem{
		ID:             rec.ID,
		Kind:           "scheduler_event",
		Phase:          cp.ToPhase,
		Text:           cp.Title,
		Output:         cp.Detail,
		Status:         "completed",
		StartedAtMs:    cp.CreatedAtMs,
		CompletedAtMs:  cp.CreatedAtMs,
		SchedulerEvent: &cp,
	}
}

func schedulerEventsSessionKey(sessionID string) string {
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, trimmed)
}

func (s *Service) loadPersistedSchedulerEventsLocked(sessionID string) []persistedSchedulerEvent {
	if cached, ok := s.sched.schedEventsBySess[sessionID]; ok {
		return cached
	}
	key := schedulerEventsSessionKey(sessionID)
	if s.db == nil || key == "" {
		return nil
	}
	raw, _, exists, err := s.db.GetEngineSessionState("scheduler_events", key)
	if err != nil || !exists {
		if err == nil && !exists {
			if s.sched.schedEventsBySess == nil {
				s.sched.schedEventsBySess = make(map[string][]persistedSchedulerEvent)
			}
			s.sched.schedEventsBySess[sessionID] = nil
		}
		return nil
	}
	var list []persistedSchedulerEvent
	if json.Unmarshal([]byte(raw), &list) != nil {
		return nil
	}
	if s.sched.schedEventsBySess == nil {
		s.sched.schedEventsBySess = make(map[string][]persistedSchedulerEvent)
	}
	s.sched.schedEventsBySess[sessionID] = list
	return list
}

func (s *Service) recordPersistedSchedulerEvent(sessionID string, rec persistedSchedulerEvent) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	prev := s.loadPersistedSchedulerEventsLocked(sessionID)
	if rec.Meta.Module == "resource_protection" && slices.ContainsFunc(prev, func(item persistedSchedulerEvent) bool { return item.ID == rec.ID }) {
		return false
	}
	list := append([]persistedSchedulerEvent(nil), prev...)
	list = append(list, rec)
	_ = s.savePersistedSchedulerEventsLocked(sessionID, boundSchedulerEventHistory(list))
	return true
}

func boundSchedulerEventHistory(records []persistedSchedulerEvent) []persistedSchedulerEvent {
	remaining := maxPersistedSchedulerEventsPerSession
	firstRecent := len(records)
	for firstRecent > 0 && remaining > 0 {
		firstRecent--
		if !keepExtensionHistory(records[firstRecent]) {
			remaining--
		}
	}
	if firstRecent == 0 {
		return records
	}
	pos := 0
	for _, rec := range records[:firstRecent] {
		if keepExtensionHistory(rec) {
			records[pos] = rec
			pos++
		}
	}
	pos += copy(records[pos:], records[firstRecent:])
	clear(records[pos:])
	return records[:pos]
}

func keepExtensionHistory(rec persistedSchedulerEvent) bool {
	item := rec.Item
	return item != nil && (item.ArtifactCard != nil ||
		item.SessionProposal != nil ||
		item.ExtensionEvent != nil && (item.ExtensionEvent.Withdrawal != nil ||
			item.ExtensionEvent.Artifact != nil && item.ExtensionEvent.Artifact.Feedback != nil))
}

func (s *Service) savePersistedSchedulerEventsLocked(sessionID string, records []persistedSchedulerEvent) error {
	if key := schedulerEventsSessionKey(sessionID); s.db != nil && key != "" {
		raw, err := json.Marshal(records)
		if err != nil {
			return err
		}
		if err := s.db.PutEngineSessionState("scheduler_events", key, string(raw), s.currentTime().UnixMilli()); err != nil {
			return err
		}
	}
	if s.sched.schedEventsBySess == nil {
		s.sched.schedEventsBySess = make(map[string][]persistedSchedulerEvent)
	}
	s.sched.schedEventsBySess[sessionID] = records
	return nil
}

func newPersistedExtensionItem(turnID string, item agentproto.TurnItem) persistedSchedulerEvent {
	cp := item
	cp.ArtifactCard = item.ArtifactCard.Clone()
	cp.ExtensionEvent = item.ExtensionEvent.Clone()
	return persistedSchedulerEvent{
		ID:     cp.ID,
		TurnID: turnID,
		Meta: agentproto.SchedulerEventMeta{
			Module:       "extension",
			EventKind:    cp.Kind,
			Title:        cp.Text,
			TargetTurnID: turnID,
			CreatedAtMs:  cp.StartedAtMs,
		},
		Item: &cp,
	}
}

func (s *Service) loadPersistedSchedulerEvents(sessionID string) []persistedSchedulerEvent {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	src := s.loadPersistedSchedulerEventsLocked(sessionID)
	if len(src) == 0 {
		return nil
	}
	out := make([]persistedSchedulerEvent, len(src))
	copy(out, src)
	return out
}

func (s *Service) deletePersistedSchedulerEvents(sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	delete(s.sched.schedEventsBySess, sessionID)
	if key := schedulerEventsSessionKey(sessionID); s.db != nil && key != "" {
		_ = s.db.DeleteEngineSessionState("scheduler_events", key)
	}
}

// prunePersistedSchedulerEvents removes timeline scheduler/switch events that belong to dropped
// turns or occurred at or after cutTsMs (used during multi-engine Revert/Rollback).
func (s *Service) prunePersistedSchedulerEvents(sessionID string, droppedTurnIDs map[string]bool, cutTsMs int64) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	cur := s.loadPersistedSchedulerEventsLocked(sessionID)
	if len(cur) == 0 {
		return
	}
	kept := make([]persistedSchedulerEvent, 0, len(cur))
	for _, rec := range cur {
		tid := strings.TrimSpace(firstNonEmptyString(rec.TurnID, rec.Meta.TargetTurnID))
		if tid != "" && droppedTurnIDs[tid] {
			continue
		}
		if cutTsMs > 0 && rec.Meta.CreatedAtMs >= cutTsMs {
			continue
		}
		kept = append(kept, rec)
	}
	if len(kept) == 0 {
		delete(s.sched.schedEventsBySess, sessionID)
		if key := schedulerEventsSessionKey(sessionID); s.db != nil && key != "" {
			_ = s.db.DeleteEngineSessionState("scheduler_events", key)
		}
		return
	}
	_ = s.savePersistedSchedulerEventsLocked(sessionID, kept)
}

func (s *Service) prunePersistedSchedulerEventsForTurns(sessionID string, droppedTurns []agentproto.HydrateTurn) {
	if len(droppedTurns) == 0 {
		return
	}
	droppedIDs := make(map[string]bool, len(droppedTurns))
	var cutTsMs int64
	for _, t := range droppedTurns {
		if tid := strings.TrimSpace(t.TurnID); tid != "" {
			droppedIDs[tid] = true
		}
		if ts := turnChronologicalTimestampMs(t, 0); ts > 0 && (cutTsMs == 0 || ts < cutTsMs) {
			cutTsMs = ts
		}
	}
	s.prunePersistedSchedulerEvents(sessionID, droppedIDs, cutTsMs)
}

func (s *Service) prunePersistedSchedulerEventsAgainstHydrate(sessionID string, res *agentproto.HydrateResult) {
	if s == nil || res == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	s.sched.schedEventsMu.Lock()
	cur := s.loadPersistedSchedulerEventsLocked(sessionID)
	if len(cur) == 0 {
		s.sched.schedEventsMu.Unlock()
		return
	}
	persistedIDs := make(map[string]bool, len(cur))
	for _, rec := range cur {
		if id := strings.TrimSpace(rec.ID); id != "" {
			persistedIDs[id] = true
		}
	}
	realTurnIDs := make(map[string]bool, len(res.Turns))
	var lastRealTurnTsMs int64
	for _, t := range res.Turns {
		isReal := false
		for _, it := range t.Items {
			if it.ID == "" || !persistedIDs[it.ID] {
				isReal = true
				break
			}
		}
		if !isReal {
			continue
		}
		if tid := strings.TrimSpace(t.TurnID); tid != "" {
			realTurnIDs[tid] = true
		}
		if ts := turnChronologicalTimestampMs(t, 0); ts > lastRealTurnTsMs {
			lastRealTurnTsMs = ts
		}
		if t.CompletedAtMs > lastRealTurnTsMs {
			lastRealTurnTsMs = t.CompletedAtMs
		}
		for _, it := range t.Items {
			if it.StartedAtMs > lastRealTurnTsMs {
				lastRealTurnTsMs = it.StartedAtMs
			}
			if it.CompletedAtMs > lastRealTurnTsMs {
				lastRealTurnTsMs = it.CompletedAtMs
			}
		}
	}
	hasEarlier := res.Truncated || (res.HasEarlierTurns != nil && *res.HasEarlierTurns)
	kept := make([]persistedSchedulerEvent, 0, len(cur))
	prunedIDs := make(map[string]bool)
	for _, rec := range cur {
		tid := strings.TrimSpace(firstNonEmptyString(rec.TurnID, rec.Meta.TargetTurnID))
		drop := (!hasEarlier && len(realTurnIDs) == 0) ||
			(!hasEarlier && tid != "" && !realTurnIDs[tid]) ||
			(hasEarlier && lastRealTurnTsMs > 0 && tid != "" && !realTurnIDs[tid] && rec.Meta.CreatedAtMs > lastRealTurnTsMs)
		if drop {
			if id := strings.TrimSpace(rec.ID); id != "" {
				prunedIDs[id] = true
			}
			continue
		}
		kept = append(kept, rec)
	}
	if len(prunedIDs) == 0 && len(kept) == len(cur) {
		s.sched.schedEventsMu.Unlock()
		return
	}
	if len(kept) == 0 {
		delete(s.sched.schedEventsBySess, sessionID)
		if key := schedulerEventsSessionKey(sessionID); s.db != nil && key != "" {
			_ = s.db.DeleteEngineSessionState("scheduler_events", key)
		}
	} else {
		_ = s.savePersistedSchedulerEventsLocked(sessionID, kept)
	}
	s.sched.schedEventsMu.Unlock()

	if len(prunedIDs) == 0 || len(res.Turns) == 0 {
		return
	}
	filteredTurns := make([]agentproto.HydrateTurn, 0, len(res.Turns))
	for _, t := range res.Turns {
		filteredItems := make([]agentproto.TurnItem, 0, len(t.Items))
		for _, it := range t.Items {
			if it.ID != "" && prunedIDs[it.ID] {
				continue
			}
			filteredItems = append(filteredItems, it)
		}
		if len(filteredItems) == 0 && len(t.Items) > 0 {
			continue
		}
		t.Items = filteredItems
		filteredTurns = append(filteredTurns, t)
	}
	res.Turns = filteredTurns
}

// overlayPersistedSchedulerEvents merges persisted scheduler_event timeline cards
// (Goal lifecycle, Orchestrator handoffs, Swarm alerts) into hydrated turns in
// chronological order, skipping any event IDs already present from live overlay.
func (s *Service) overlayPersistedSchedulerEvents(sessionID string, turns []agentproto.HydrateTurn) []agentproto.HydrateTurn {
	records := s.loadPersistedSchedulerEvents(sessionID)
	if len(records) == 0 {
		return turns
	}
	latestArtifacts := make(map[string]*agentproto.TurnItem)
	for _, rec := range records {
		if rec.Item == nil || rec.Item.ArtifactCard == nil {
			continue
		}
		if latest := latestArtifacts[rec.ID]; latest == nil || rec.Item.ArtifactCard.UpdatedAtMs >= latest.ArtifactCard.UpdatedAtMs {
			latestArtifacts[rec.ID] = rec.Item
		}
	}
	seenIDs := make(map[string]bool, len(records))
	for turnIndex := range turns {
		for itemIndex, it := range turns[turnIndex].Items {
			if it.ID != "" {
				seenIDs[it.ID] = true
			}
			if latest := latestArtifacts[it.ID]; it.ArtifactCard != nil && latest != nil {
				turns[turnIndex].Items[itemIndex] = cloneTurnItem(*latest)
			}
		}
	}

	out := turns
	for _, rec := range records {
		if rec.ID != "" && seenIDs[rec.ID] {
			continue
		}
		if latest := latestArtifacts[rec.ID]; latest != nil && latest != rec.Item {
			continue
		}
		ti := schedulerTimelineItem(rec)
		if rec.Item != nil {
			ti = cloneTurnItem(*rec.Item)
		}
		if rec.ID != "" {
			seenIDs[rec.ID] = true
		}

		targetIdx := findSchedulerEventTargetTurn(out, rec)
		if targetIdx < 0 {
			turnID := firstNonEmptyString(rec.TurnID, rec.Meta.TargetTurnID, "sched-"+rec.ID)
			out = append(out, agentproto.HydrateTurn{
				TurnID:        turnID,
				Status:        "completed",
				StartedAtMs:   ti.StartedAtMs,
				CompletedAtMs: ti.CompletedAtMs,
				Items:         []agentproto.TurnItem{ti},
			})
			continue
		}
		out[targetIdx].Items = insertSchedulerEventItemChronological(out[targetIdx], ti)
	}
	return out
}

func findSchedulerEventTargetTurn(turns []agentproto.HydrateTurn, rec persistedSchedulerEvent) int {
	if len(turns) == 0 {
		return -1
	}
	wantTurnID := strings.TrimSpace(firstNonEmptyString(rec.TurnID, rec.Meta.TargetTurnID))
	if wantTurnID != "" {
		for i := range turns {
			if turns[i].TurnID == wantTurnID {
				return i
			}
		}
	}

	evTS := rec.Meta.CreatedAtMs
	kind := strings.ToLower(strings.TrimSpace(rec.Meta.EventKind))
	if evTS > 0 {
		// goal_set / goal_resumed are emitted right before the triggered turn starts;
		// attach to the turn that starts shortly after evTS so the card sits right below /goal.
		if kind == "goal_set" || kind == "goal_resumed" {
			for i := range turns {
				st := turns[i].StartedAtMs
				if st <= 0 {
					continue
				}
				if st >= evTS-2000 && st <= evTS+15000 {
					return i
				}
			}
		}
		// Prefer a turn whose [StartedAtMs, CompletedAtMs] window contains evTS.
		for i := range turns {
			st := turns[i].StartedAtMs
			ed := turns[i].CompletedAtMs
			if st > 0 && evTS >= st-2000 && (ed == 0 || evTS <= ed+2000) {
				return i
			}
		}
		// Otherwise attach to the latest turn started before evTS.
		best := -1
		for i := range turns {
			if turns[i].StartedAtMs > 0 && turns[i].StartedAtMs <= evTS {
				best = i
			}
		}
		if best >= 0 {
			return best
		}
	}
	return len(turns) - 1
}

func insertSchedulerEventItemChronological(turn agentproto.HydrateTurn, ti agentproto.TurnItem) []agentproto.TurnItem {
	items := append([]agentproto.TurnItem(nil), turn.Items...)
	if len(items) == 0 {
		return []agentproto.TurnItem{ti}
	}
	// Never insert ahead of the turn's leading user message(s).
	insertFloor := 0
	for insertFloor < len(items) && items[insertFloor].Kind == "user" {
		insertFloor++
	}

	evTS := ti.CompletedAtMs
	kind := ""
	if ti.SchedulerEvent != nil {
		kind = strings.ToLower(strings.TrimSpace(ti.SchedulerEvent.EventKind))
	}

	// goal_set / goal_resumed emitted at turn start belong immediately after the user prompt.
	if (kind == "goal_set" || kind == "goal_resumed") && (turn.StartedAtMs == 0 || evTS <= turn.StartedAtMs+2000) {
		pos := insertFloor
		for pos < len(items) && items[pos].Kind == "scheduler_event" {
			otherTS := items[pos].CompletedAtMs
			if evTS > 0 && otherTS > 0 && otherTS > evTS {
				break
			}
			pos++
		}
		return insertTurnItemAt(items, pos, ti)
	}

	// Scan after leading user prompt for chronological timestamp order.
	if evTS > 0 {
		for i := insertFloor; i < len(items); i++ {
			itemTS := items[i].CompletedAtMs
			if itemTS <= 0 {
				itemTS = items[i].StartedAtMs
			}
			if itemTS > 0 && itemTS > evTS {
				return insertTurnItemAt(items, i, ti)
			}
		}
	}

	// If timestamps on items are absent, place goal_completed before the terminal assistant answer.
	if kind == "goal_completed" {
		for i := len(items) - 1; i >= insertFloor; i-- {
			if items[i].Kind == "assistant" && items[i].Phase != "commentary" {
				return insertTurnItemAt(items, i, ti)
			}
		}
	}

	return append(items, ti)
}

func insertTurnItemAt(items []agentproto.TurnItem, idx int, ti agentproto.TurnItem) []agentproto.TurnItem {
	if idx < 0 {
		idx = 0
	}
	if idx >= len(items) {
		return append(items, ti)
	}
	out := make([]agentproto.TurnItem, 0, len(items)+1)
	out = append(out, items[:idx]...)
	out = append(out, ti)
	out = append(out, items[idx:]...)
	return out
}

// EmitSwarmBoardDelta broadcasts a bounded cursor-paged SwarmBoardDelta frame to session subscribers.
func (s *Service) EmitSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cp := delta
	s.emitEvent(agentproto.SessionEvent{
		SessionID:  sessionID,
		Type:       "swarm_board_delta",
		SwarmDelta: &cp,
	})
}

// Gateway returns the attached MCPGateway, if configured.
func (s *Service) Gateway() MCPGateway {
	s.hooks.hookMu.RLock()
	gw := s.hooks.mcpGateway
	s.hooks.hookMu.RUnlock()
	return gw
}

// Worktrees returns the attached WorktreeManager, if configured.
func (s *Service) Worktrees() WorktreeManager {
	s.hooks.hookMu.RLock()
	mgr := s.hooks.worktreeMgr
	s.hooks.hookMu.RUnlock()
	return mgr
}
