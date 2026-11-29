//go:build !ios && !android

// Active spec: docs/specs/resource-protection.md
package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"maps"
	"os"
	"strings"
	"sync"
	"time"

	"kong/internal/resourcediag"
)

const (
	stallCheckInterval         = 15 * time.Second
	stallHighConfWarnAfter     = 5 * time.Minute
	stallHighConfTimeout       = 45 * time.Minute
	stallGeneralWarnAfter      = 10 * time.Minute
	stallGeneralTimeout        = 60 * time.Minute
	stallChannelTimeout        = 45 * time.Minute
	stallDefaultExtendDuration = 30 * time.Minute
	stallMinExtendDuration     = time.Minute
	stallMaxExtendDuration     = 4 * time.Hour
	stallInterruptGrace        = 5 * time.Second
)

type agyTaskLogStat struct {
	size        int64
	modTimeNano int64
}

type stallTimeoutRecord struct {
	turnID  string
	kind    string
	reason  string
	endedCh chan struct{}
}

type trackedTurnStall struct {
	sessionID      string
	turnID         string
	lastActivityAt time.Time
	extendedUntil  time.Time
	activeCommand  string
	openToolIDs    map[string]struct{}
	openCommands   map[string]string
	taskLogPaths   map[string]string
	taskLogStats   map[string]agyTaskLogStat
	childStepIdx   map[string]int64
	stall          *agentproto.SessionStallState
	endedCh        chan struct{}
}

type turnStallMonitor struct {
	mu                sync.Mutex
	svc               *Service
	resourceActivity  func(string) (resourcediag.SessionActivity, bool)
	sessions          map[string]*trackedTurnStall
	timeoutReasons    map[string]stallTimeoutRecord
	stopCh            chan struct{}
	running           bool
	closed            bool
	checkInterval     time.Duration
	highConfWarnAfter time.Duration
	highConfTimeout   time.Duration
	generalWarnAfter  time.Duration
	generalTimeout    time.Duration
	channelTimeout    time.Duration
	interruptGrace    time.Duration
}

func newTurnStallMonitor(svc *Service, activityFn func(string) (resourcediag.SessionActivity, bool)) *turnStallMonitor {
	return &turnStallMonitor{
		svc:               svc,
		resourceActivity:  activityFn,
		sessions:          make(map[string]*trackedTurnStall),
		timeoutReasons:    make(map[string]stallTimeoutRecord),
		checkInterval:     stallCheckInterval,
		highConfWarnAfter: stallHighConfWarnAfter,
		highConfTimeout:   stallHighConfTimeout,
		generalWarnAfter:  stallGeneralWarnAfter,
		generalTimeout:    stallGeneralTimeout,
		channelTimeout:    stallChannelTimeout,
		interruptGrace:    stallInterruptGrace,
	}
}

func (s *Service) sessionResourceActivity(sessionID string) (resourcediag.SessionActivity, bool) {
	if s == nil || s.stallMonitor == nil || s.stallMonitor.resourceActivity == nil || sessionID == "" {
		return resourcediag.SessionActivity{}, false
	}
	return s.stallMonitor.resourceActivity(sessionID)
}

func (m *turnStallMonitor) close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	stopCh := m.stopCh
	m.stopCh = nil
	for _, tr := range m.sessions {
		if tr.endedCh != nil {
			close(tr.endedCh)
			tr.endedCh = nil
		}
	}
	clear(m.sessions)
	clear(m.timeoutReasons)
	m.mu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
}

func (m *turnStallMonitor) currentTime() time.Time {
	if m != nil && m.svc != nil && m.svc.now != nil {
		return m.svc.now()
	}
	return time.Now()
}

func (m *turnStallMonitor) ensureLoopLocked() {
	if m.closed || m.running || len(m.sessions) == 0 || m.checkInterval <= 0 {
		return
	}
	stopCh := make(chan struct{})
	m.stopCh = stopCh
	m.running = true
	interval := m.checkInterval
	go m.runLoop(stopCh, interval)
}

func (m *turnStallMonitor) runLoop(stopCh <-chan struct{}, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer func() {
		ticker.Stop()
		m.mu.Lock()
		if m.stopCh == stopCh {
			m.running = false
			m.stopCh = nil
		}
		m.mu.Unlock()
	}()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			if m.evaluateOnce(m.currentTime()) {
				return
			}
		}
	}
}

func (m *turnStallMonitor) noteTurnStarted(sessionID, turnID string) {
	if m == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	now := m.currentTime()
	clearedStall := false
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if rec, hasTimedOut := m.timeoutReasons[sessionID]; hasTimedOut && turnID != "" && rec.turnID == turnID {
		// Delayed turn_started delivery for an already timed-out turn must not resurrect tracking or clear the timeout reason.
		m.mu.Unlock()
		return
	}
	delete(m.timeoutReasons, sessionID)
	cur := m.sessions[sessionID]
	if cur != nil && (cur.turnID == "" || turnID == "" || cur.turnID == turnID) {
		if turnID != "" {
			cur.turnID = turnID
		}
		cur.lastActivityAt = now
		if cur.stall != nil {
			cur.stall = nil
			clearedStall = true
		}
	} else {
		if cur != nil && cur.endedCh != nil {
			close(cur.endedCh)
		}
		if cur != nil && cur.stall != nil {
			clearedStall = true
		}
		m.sessions[sessionID] = &trackedTurnStall{
			sessionID:      sessionID,
			turnID:         turnID,
			lastActivityAt: now,
			openToolIDs:    make(map[string]struct{}),
			openCommands:   make(map[string]string),
			taskLogPaths:   make(map[string]string),
			taskLogStats:   make(map[string]agyTaskLogStat),
			childStepIdx:   make(map[string]int64),
			endedCh:        make(chan struct{}),
		}
	}
	m.ensureLoopLocked()
	m.mu.Unlock()
	if clearedStall && m.svc != nil {
		m.svc.notifyIndexChanged(m.svc.store.BumpRuntimeRevisionSnapshot())
	}
}

func (m *turnStallMonitor) noteTurnEnded(sessionID, turnID string) {
	if m == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	clearedStall := false
	m.mu.Lock()
	if rec, ok := m.timeoutReasons[sessionID]; ok && rec.endedCh != nil && (turnID == "" || rec.turnID == "" || rec.turnID == turnID) {
		close(rec.endedCh)
		rec.endedCh = nil
		m.timeoutReasons[sessionID] = rec
	}
	cur := m.sessions[sessionID]
	if cur != nil && (turnID == "" || cur.turnID == "" || cur.turnID == turnID) {
		clearedStall = cur.stall != nil
		if cur.endedCh != nil {
			close(cur.endedCh)
			cur.endedCh = nil
		}
		delete(m.sessions, sessionID)
		if len(m.sessions) == 0 && m.stopCh != nil {
			close(m.stopCh)
			m.stopCh = nil
			m.running = false
		}
	}
	m.mu.Unlock()
	if clearedStall && m.svc != nil {
		m.svc.notifyIndexChanged(m.svc.store.BumpRuntimeRevisionSnapshot())
	}
}

func (m *turnStallMonitor) untrack(sessionID string) {
	if m == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	m.mu.Lock()
	delete(m.timeoutReasons, sessionID)
	m.mu.Unlock()
	m.noteTurnEnded(sessionID, "")
}

func (m *turnStallMonitor) noteSessionEvent(ev agentproto.SessionEvent) {
	if m == nil || strings.TrimSpace(ev.SessionID) == "" {
		return
	}
	switch ev.Type {
	case "turn_started":
		m.noteTurnStarted(ev.SessionID, ev.TurnID)
		return
	case "turn_completed":
		m.noteTurnEnded(ev.SessionID, ev.TurnID)
		return
	}
	if !isTurnProgressEvent(ev.Type) {
		return
	}
	now := m.currentTime()
	clearedStall := false
	m.mu.Lock()
	cur := m.sessions[ev.SessionID]
	if cur != nil && (ev.TurnID == "" || cur.turnID == "" || ev.TurnID == cur.turnID) {
		if cur.turnID == "" && ev.TurnID != "" {
			cur.turnID = ev.TurnID
		}
		cur.lastActivityAt = now
		if cur.stall != nil {
			cur.stall = nil
			clearedStall = true
		}
		updateTrackedToolStateLocked(cur, ev)
	}
	m.mu.Unlock()
	if clearedStall && m.svc != nil {
		m.svc.notifyIndexChanged(m.svc.store.BumpRuntimeRevisionSnapshot())
	}
}

func isTurnProgressEvent(evType string) bool {
	switch evType {
	case "agent_delta",
		"thought_delta",
		"reasoning_delta",
		"reasoning_summary_part",
		"reasoning_summary_delta",
		"reasoning_text_delta",
		"commentary_delta",
		"plan_delta",
		"turn_plan_updated",
		"plan_updated",
		"command_output_delta",
		"file_change_delta",
		"file_change_updated",
		"mcp_progress",
		"mcp_tool_progress",
		"tool_progress",
		"item_started",
		"item_completed",
		"subagent_updated",
		"turn_diff_updated",
		"compacted",
		"compaction_started",
		"compaction_completed",
		"request_resolved":
		return true
	default:
		return false
	}
}

func isStallTrackedToolKind(kind string) bool {
	switch kind {
	case "command", "file_change", "mcp_tool", "web_search", "collab", "subagent", "image_gen", "image_view", "sleep", "compaction":
		return true
	default:
		return false
	}
}

func updateTrackedToolStateLocked(cur *trackedTurnStall, ev agentproto.SessionEvent) {
	if ev.Item == nil || ev.Item.ID == "" {
		return
	}
	switch ev.Type {
	case "item_started":
		if !isStallTrackedToolKind(ev.Item.Kind) {
			return
		}
		if cur.openToolIDs == nil {
			cur.openToolIDs = make(map[string]struct{})
		}
		cur.openToolIDs[ev.Item.ID] = struct{}{}
		if ev.Item.Kind == "command" {
			cmd := strings.TrimSpace(firstNonEmptyString(ev.Item.Command, ev.Item.Text))
			if cmd != "" {
				if cur.openCommands == nil {
					cur.openCommands = make(map[string]string)
				}
				cur.openCommands[ev.Item.ID] = cmd
				cur.activeCommand = cmd
			}
		}
	case "item_completed":
		delete(cur.openToolIDs, ev.Item.ID)
		delete(cur.openCommands, ev.Item.ID)
		if len(cur.openCommands) == 0 {
			cur.activeCommand = ""
		} else {
			for _, cmd := range cur.openCommands {
				cur.activeCommand = cmd
				break
			}
		}
	}
}

func (m *turnStallMonitor) snapshot(sessionID string) *agentproto.SessionStallState {
	if m == nil || sessionID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur := m.sessions[sessionID]; cur != nil && cur.stall != nil {
		return agentproto.CloneSessionStallState(cur.stall)
	}
	return nil
}

func (m *turnStallMonitor) setTimeoutReason(sessionID, turnID, kind, reason string, endedCh chan struct{}) chan struct{} {
	if m == nil || sessionID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if endedCh == nil {
		if cur := m.sessions[sessionID]; cur != nil && cur.endedCh != nil {
			endedCh = cur.endedCh
		} else {
			endedCh = make(chan struct{})
		}
	}
	m.timeoutReasons[sessionID] = stallTimeoutRecord{turnID: turnID, kind: kind, reason: reason, endedCh: endedCh}
	return endedCh
}

func (m *turnStallMonitor) consumeTimeoutReason(sessionID, turnID string) (kind, reason string, ok bool) {
	if m == nil || sessionID == "" {
		return "", "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, exists := m.timeoutReasons[sessionID]
	if !exists {
		return "", "", false
	}
	if turnID != "" && rec.turnID != "" && turnID != rec.turnID {
		return "", "", false
	}
	delete(m.timeoutReasons, sessionID)
	return rec.kind, rec.reason, true
}

func (m *turnStallMonitor) extend(sessionID string, d time.Duration, now time.Time) bool {
	if m == nil || sessionID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.sessions[sessionID]
	if cur == nil {
		return false
	}
	cur.extendedUntil = now.Add(d)
	cur.lastActivityAt = now
	cur.stall = nil
	return true
}

// ExtendTurnStall snoozes stall warnings and auto-stop timers for sessionID by d (default 30m).
func (s *Service) ExtendTurnStall(sessionID string, d time.Duration) error {
	if s == nil {
		return ErrSessionNotFound
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ErrSessionNotFound
	}
	if _, _, ok := s.store.FindSession(sid); !ok {
		return ErrSessionNotFound
	}
	if d <= 0 {
		d = stallDefaultExtendDuration
	}
	if d < stallMinExtendDuration {
		d = stallMinExtendDuration
	} else if d > stallMaxExtendDuration {
		d = stallMaxExtendDuration
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	extendedMonitor := s.stallMonitor.extend(sid, d, now)

	extendedDetached := false
	s.agy.rt.mu.Lock()
	for _, byTool := range s.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sid {
				ref.extendedUntil = now.Add(d)
				ref.lastOutputAt = now
				ref.stalledSinceMs = 0
				ref.stallState = nil
				extendedDetached = true
			}
		}
	}
	s.agy.rt.mu.Unlock()

	if extendedMonitor || extendedDetached {
		s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
	}
	return nil
}

type stallEvalSnapshot struct {
	sessionID      string
	turnID         string
	lastActivityAt time.Time
	extendedUntil  time.Time
	activeCommand  string
	hasOpenTools   bool
	cachedLogPaths map[string]string
	cachedLogStats map[string]agyTaskLogStat
	cachedChildren map[string]int64
}

type stallEvalOutcome struct {
	sessionID     string
	turnID        string
	snapActivity  time.Time
	untrack       bool
	pauseClock    bool
	grew          bool
	seedActivity  time.Time
	logPaths      map[string]string
	logStats      map[string]agyTaskLogStat
	childSteps    map[string]int64
	activeCommand string
	nextStall     *agentproto.SessionStallState
	timedOut      bool
	timeoutAfter  time.Duration
}

type stallTimeoutAction struct {
	sessionID    string
	turnID       string
	stall        *agentproto.SessionStallState
	timeoutAfter time.Duration
	endedCh      chan struct{}
}

func (m *turnStallMonitor) evaluateOnce(now time.Time) bool {
	if m == nil || m.svc == nil {
		return true
	}
	snaps := m.collectSnapshots()
	if len(snaps) == 0 {
		m.mu.Lock()
		empty := len(m.sessions) == 0
		m.mu.Unlock()
		return empty
	}

	outcomes := make([]stallEvalOutcome, 0, len(snaps))
	for _, snap := range snaps {
		outcomes = append(outcomes, m.evaluateSessionSnapshot(snap, now))
	}

	indexDirty, timeouts, empty := m.commitOutcomes(outcomes, now)
	if indexDirty {
		m.svc.notifyIndexChanged(m.svc.store.BumpRuntimeRevisionSnapshot())
	}
	for _, act := range timeouts {
		go m.svc.executeStalledTurnTimeout(act)
	}
	return empty
}

func (m *turnStallMonitor) collectSnapshots() []stallEvalSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || len(m.sessions) == 0 {
		return nil
	}
	snaps := make([]stallEvalSnapshot, 0, len(m.sessions))
	for _, tr := range m.sessions {
		snaps = append(snaps, stallEvalSnapshot{
			sessionID:      tr.sessionID,
			turnID:         tr.turnID,
			lastActivityAt: tr.lastActivityAt,
			extendedUntil:  tr.extendedUntil,
			activeCommand:  tr.activeCommand,
			hasOpenTools:   len(tr.openToolIDs) > 0,
			cachedLogPaths: maps.Clone(tr.taskLogPaths),
			cachedLogStats: maps.Clone(tr.taskLogStats),
			cachedChildren: maps.Clone(tr.childStepIdx),
		})
	}
	return snaps
}

func (m *turnStallMonitor) evaluateSessionSnapshot(snap stallEvalSnapshot, now time.Time) stallEvalOutcome {
	out := stallEvalOutcome{
		sessionID:     snap.sessionID,
		turnID:        snap.turnID,
		snapActivity:  snap.lastActivityAt,
		activeCommand: snap.activeCommand,
	}
	s := m.svc
	sess, _, ok := s.store.FindSession(snap.sessionID)
	if !ok || sess.ArchivedAt != nil || sess.ResourcePaused() || (sess.Status != "running" && !s.hasActiveOrStartingTurn(snap.sessionID)) {
		out.untrack = true
		return out
	}
	if binding, bOK := sess.ActiveThread(); bOK && binding.Driver == agentproto.DriverRemote {
		out.untrack = true
		return out
	}
	if strings.TrimSpace(sess.UserSelection.Driver) == agentproto.DriverRemote {
		out.untrack = true
		return out
	}
	if s.pendingCountForSession(snap.sessionID) > 0 {
		out.pauseClock = true
		return out
	}

	hasOpenTools := snap.hasOpenTools
	lastActivity := snap.lastActivityAt
	if probe := s.probeAntigravityActiveTurnActivity(snap.sessionID, snap.cachedLogPaths, snap.cachedLogStats, snap.cachedChildren, now); probe.isAntigravity {
		hasOpenTools = probe.hasOpenNonDaemonTools
		if probe.activeCommand != "" {
			out.activeCommand = probe.activeCommand
		}
		out.logPaths = probe.logPaths
		out.logStats = probe.logStats
		out.childSteps = probe.childSteps
		if probe.grew {
			out.grew = true
			lastActivity = now
		} else if !probe.initialModTime.IsZero() && probe.initialModTime.After(lastActivity) {
			out.seedActivity = probe.initialModTime
			lastActivity = probe.initialModTime
		}
	}

	if !snap.extendedUntil.IsZero() && now.Before(snap.extendedUntil) {
		return out
	}

	act, actOK := s.sessionResourceActivity(snap.sessionID)
	silentFor := now.Sub(lastActivity)
	kind, warnAfter, timeoutAfter := m.classifyStall(silentFor, hasOpenTools, act, actOK)

	if timeoutAfter > 0 && silentFor >= timeoutAfter {
		out.nextStall = buildSessionStallState(kind, lastActivity, now, lastActivity.Add(timeoutAfter), out.activeCommand, act, actOK)
		out.timedOut = true
		out.timeoutAfter = timeoutAfter
		return out
	}
	if warnAfter > 0 && silentFor >= warnAfter {
		var timeoutAt time.Time
		if timeoutAfter > 0 {
			timeoutAt = lastActivity.Add(timeoutAfter)
		}
		out.nextStall = buildSessionStallState(kind, lastActivity, now, timeoutAt, out.activeCommand, act, actOK)
	}
	return out
}

func (m *turnStallMonitor) classifyStall(
	silentFor time.Duration,
	hasOpenTools bool,
	act resourcediag.SessionActivity,
	actOK bool,
) (kind string, warnAfter, timeoutAfter time.Duration) {
	if actOK {
		if m.highConfWarnAfter > 0 && act.SingleCoreSpinFor >= m.highConfWarnAfter && silentFor >= m.highConfWarnAfter {
			return agentproto.StallKindSingleCoreSpin, m.highConfWarnAfter, m.highConfTimeout
		}
		if m.highConfWarnAfter > 0 && act.IdleHungFor >= m.highConfWarnAfter && silentFor >= m.highConfWarnAfter {
			return agentproto.StallKindIdleProcess, m.highConfWarnAfter, m.highConfTimeout
		}
	}
	if !hasOpenTools && (!actOK || act.ProcessCount == 0) {
		return agentproto.StallKindChannelSilent, m.generalWarnAfter, m.channelTimeout
	}
	return agentproto.StallKindSilentOutput, m.generalWarnAfter, m.generalTimeout
}

func (m *turnStallMonitor) commitOutcomes(outcomes []stallEvalOutcome, now time.Time) (indexDirty bool, timeouts []stallTimeoutAction, empty bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, out := range outcomes {
		cur := m.sessions[out.sessionID]
		if cur == nil {
			continue
		}
		if out.turnID != "" && cur.turnID != "" && cur.turnID != out.turnID {
			continue
		}
		if out.untrack {
			if cur.stall != nil {
				indexDirty = true
			}
			if cur.endedCh != nil {
				close(cur.endedCh)
				cur.endedCh = nil
			}
			delete(m.sessions, out.sessionID)
			continue
		}
		if out.logPaths != nil {
			cur.taskLogPaths = out.logPaths
		}
		if out.logStats != nil {
			cur.taskLogStats = out.logStats
		}
		if out.childSteps != nil {
			cur.childStepIdx = out.childSteps
		}
		if out.pauseClock || out.grew {
			if now.After(cur.lastActivityAt) {
				cur.lastActivityAt = now
			}
			if cur.stall != nil {
				cur.stall = nil
				indexDirty = true
			}
			continue
		}
		if !out.seedActivity.IsZero() && out.seedActivity.After(cur.lastActivityAt) {
			cur.lastActivityAt = out.seedActivity
		}
		if cur.lastActivityAt.After(out.snapActivity) || (!cur.extendedUntil.IsZero() && now.Before(cur.extendedUntil)) {
			if cur.stall != nil {
				cur.stall = nil
				indexDirty = true
			}
			continue
		}
		if out.timedOut {
			if cur.stall != nil {
				indexDirty = true
			}
			cur.stall = nil
			timeouts = append(timeouts, stallTimeoutAction{
				sessionID:    out.sessionID,
				turnID:       cur.turnID,
				stall:        out.nextStall,
				timeoutAfter: out.timeoutAfter,
				endedCh:      cur.endedCh,
			})
			delete(m.sessions, out.sessionID)
			continue
		}
		if !equalSessionStallState(cur.stall, out.nextStall) {
			cur.stall = out.nextStall
			indexDirty = true
		}
	}
	if len(m.sessions) == 0 && m.stopCh != nil {
		close(m.stopCh)
		m.stopCh = nil
		m.running = false
	}
	return indexDirty, timeouts, len(m.sessions) == 0
}

type agyTurnProbeResult struct {
	isAntigravity         bool
	hasOpenNonDaemonTools bool
	activeCommand         string
	grew                  bool
	initialModTime        time.Time
	logPaths              map[string]string
	logStats              map[string]agyTaskLogStat
	childSteps            map[string]int64
}

func (s *Service) antigravityActiveTurnForSession(sessionID string) *agyActiveTurnState {
	s.agy.rt.mu.Lock()
	defer s.agy.rt.mu.Unlock()
	for _, ts := range s.agy.rt.activeTurns {
		if ts != nil && ts.sessionID == sessionID {
			return ts
		}
	}
	return nil
}

func (s *Service) probeAntigravityActiveTurnActivity(
	sessionID string,
	cachedPaths map[string]string,
	cachedStats map[string]agyTaskLogStat,
	cachedChildren map[string]int64,
	now time.Time,
) agyTurnProbeResult {
	ts := s.antigravityActiveTurnForSession(sessionID)
	if ts == nil {
		return agyTurnProbeResult{}
	}
	var openCmdIDs []string
	var childThreadIDs []string
	ts.mu.Lock()
	hasOpenNonDaemon := ts.hasOpenForegroundToolsLocked()
	dbPath := ts.dbPath
	preStepIdx := ts.preStepIdx
	activeCmd := ""
	for _, it := range ts.items {
		if it.Status != "running" && it.Status != "inProgress" && it.Status != "pending" && it.Status != agentproto.SubagentStatusWaiting {
			continue
		}
		if ts.toolIsDaemonByID[it.ID] {
			continue
		}
		if it.Kind == "command" {
			hasOpenNonDaemon = true
			openCmdIDs = append(openCmdIDs, it.ID)
			if cmd := strings.TrimSpace(firstNonEmptyString(it.Command, it.Text)); cmd != "" {
				activeCmd = cmd
			}
		} else if it.Kind == "subagent" && hasAntigravityAsyncChildThreads(it) {
			hasOpenNonDaemon = true
			for _, sub := range it.Subagents {
				if cid := strings.TrimSpace(sub.ThreadID); cid != "" {
					childThreadIDs = append(childThreadIDs, cid)
				}
			}
		}
	}
	ts.mu.Unlock()

	res := agyTurnProbeResult{
		isAntigravity:         true,
		hasOpenNonDaemonTools: hasOpenNonDaemon,
		activeCommand:         activeCmd,
		logPaths:              maps.Clone(cachedPaths),
		logStats:              make(map[string]agyTaskLogStat, len(openCmdIDs)),
		childSteps:            make(map[string]int64, len(childThreadIDs)),
	}
	if res.logPaths == nil && len(openCmdIDs) > 0 {
		res.logPaths = make(map[string]string, len(openCmdIDs))
	}
	if len(openCmdIDs) > 0 && dbPath != "" {
		needLookup := false
		for _, id := range openCmdIDs {
			if res.logPaths[id] == "" {
				needLookup = true
				break
			}
		}
		if needLookup {
			if logs, err := inspectAntigravityBackgroundTaskLogsFn(dbPath, preStepIdx); err == nil {
				for _, id := range openCmdIDs {
					if p := strings.TrimSpace(logs[id]); p != "" {
						res.logPaths[id] = p
					}
				}
			}
		}
	}

	for _, id := range openCmdIDs {
		p := res.logPaths[id]
		if p == "" {
			continue
		}
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		cur := agyTaskLogStat{size: fi.Size(), modTimeNano: fi.ModTime().UnixNano()}
		res.logStats[id] = cur
		if prev, seen := cachedStats[id]; seen {
			if cur.size != prev.size || cur.modTimeNano != prev.modTimeNano {
				res.grew = true
			}
		} else if mod := fi.ModTime(); !mod.IsZero() && !mod.After(now) {
			if res.initialModTime.IsZero() || mod.After(res.initialModTime) {
				res.initialModTime = mod
			}
		}
	}

	if dbPath != "" {
		for _, cid := range childThreadIDs {
			childDB := antigravitySiblingDBPath(dbPath, cid)
			if childDB == "" {
				continue
			}
			st := inspectAntigravityConversationStateFn(childDB, -1)
			if !st.Known {
				continue
			}
			res.childSteps[cid] = st.MaxStepIdx
			if prevStep, seen := cachedChildren[cid]; seen && st.MaxStepIdx > prevStep {
				res.grew = true
			}
		}
	}
	return res
}

func (s *Service) executeStalledTurnTimeout(act stallTimeoutAction) {
	if s == nil || s.closed.Load() {
		return
	}
	kind := agentproto.StallKindSilentOutput
	if act.stall != nil && act.stall.Kind != "" {
		kind = act.stall.Kind
	}
	reason := formatStallTimeoutReason(act.stall, act.timeoutAfter)
	s.diagEvent("agent", "turn.stall_timeout", map[string]any{
		"session_id": act.sessionID,
		"turn_id":    act.turnID,
		"kind":       kind,
		"timeout_s":  int(act.timeoutAfter.Seconds()),
	})
	s.emitSchedulerEvent(act.sessionID, newID("stall"), agentproto.SchedulerEventMeta{
		Module:       "turn_stall",
		EventKind:    "stall_timeout",
		TargetTurnID: act.turnID,
		ReasonCode:   kind,
		Title:        "Auto-stopped stalled turn",
		Detail:       reason,
		CreatedAtMs:  time.Now().UnixMilli(),
	})

	endedCh := s.stallMonitor.setTimeoutReason(act.sessionID, act.turnID, kind, reason, act.endedCh)
	if s.timeoutAntigravityActiveTurn(act.sessionID, act.turnID, kind, reason) {
		return
	}

	pauseGoal := kind != agentproto.StallKindChannelSilent
	ctx, cancel := context.WithTimeout(s.serviceRunCtx(), 10*time.Second)
	_ = s.interruptTurn(ctx, act.sessionID, pauseGoal)
	cancel()

	grace := stallInterruptGrace
	if s.stallMonitor != nil && s.stallMonitor.interruptGrace > 0 {
		grace = s.stallMonitor.interruptGrace
	}
	if endedCh != nil {
		timer := time.NewTimer(grace)
		select {
		case <-endedCh:
			timer.Stop()
		case <-timer.C:
		}
	}

	if s.hasActiveOrStartingTurn(act.sessionID) {
		s.finishDriverTurn(act.sessionID, agentproto.SessionEvent{
			Type:      "turn_completed",
			SessionID: act.sessionID,
			TurnID:    act.turnID,
			Status:    "failed",
			Error:     reason,
		})
	} else if _, consumedReason, stillPending := s.stallMonitor.consumeTimeoutReason(act.sessionID, act.turnID); stillPending && consumedReason != "" {
		if _, snap, changed, err := s.store.UpdateSessionAny(act.sessionID, true, func(st *agentproto.Session) bool {
			if st.Status != "interrupted" && st.Status != "error" {
				return false
			}
			st.Status = "error"
			if st.LastError == "" {
				st.LastError = consumedReason
			}
			return true
		}); err == nil && changed {
			s.notifyIndexChanged(s.withPendingCounts(snap))
		}
	}
}

func (s *Service) timeoutAntigravityActiveTurn(sessionID, turnID, kind, reason string) bool {
	ts := s.antigravityActiveTurnForSession(sessionID)
	if ts == nil {
		return false
	}
	if s.stallMonitor != nil {
		s.stallMonitor.setTimeoutReason(sessionID, firstNonEmptyString(ts.turnID, turnID), kind, reason, nil)
	}
	ts.inactivityTimedOut.Store(true)
	if ts.client != nil && ts.threadID != "" {
		_ = ts.client.SessionCancel(ts.threadID)
	}
	if ts.cancelPrompt != nil {
		ts.cancelPrompt()
	}
	return true
}
