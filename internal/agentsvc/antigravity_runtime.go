//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/usagesvc"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	agyMaxImageBytes      = 10 * 1024 * 1024
	agyMaxAudioBytes      = 20 * 1024 * 1024
	agyMaxVideoBytes      = 20 * 1024 * 1024
	agyMaxTextFileBytes   = 1024 * 1024
	agyMaxTotalMediaBytes = 50 * 1024 * 1024
	agyMaxClientReadBytes = 8 * 1024 * 1024
)

var (
	// Match T3 Code AntigravityAdapterV2: Antigravity can leave a prompt open without updates;
	// long tools and pending approvals pause this inactivity watchdog.
	agyPromptInactivityTimeout                 = 15 * time.Minute
	agyPromptInactivityCheckInterval           = 15 * time.Second
	agyOutOfTurnPostAnswerSettleDelay          = 2 * time.Second
	agyOutOfTurnNoAnswerSettleDelay            = 30 * time.Second
	agyOutOfTurnBusyRecheckInterval            = 2 * time.Second
	agyOutOfTurnWakeupGrace                    = 45 * time.Second
	agyOutOfTurnWakeupPromoteProbeInterval     = 250 * time.Millisecond
	agyOutOfTurnWakeupDBRecheckInterval        = 5 * time.Second
	agyDetachedLogTailInterval                 = 1500 * time.Millisecond
	agyDetachedLogTailBackoffInterval          = 10 * time.Second
	agyDetachedSubagentPollInterval            = 1500 * time.Millisecond
	agyDetachedSubagentBackoffInterval         = 4 * time.Second
	agyDetachedSubagentSpawnGrace              = 15 * time.Second
	agyDetachedSubagentWaitingGrace            = 4 * time.Second
	agyDetachedCommandStallWarnAfter           = 5 * time.Minute
	agyDetachedCommandStallTimeout             = 15 * time.Minute
	agyDetachedCommandMaxDuration              = 2 * time.Hour
	agyPromptCancelGrace                       = 5 * time.Second
	agyAutoResumeBackoff                       = 1 * time.Second
	inspectAntigravityTurnOutcomeFn            = usagesvc.InspectAntigravityTurnOutcome
	inspectAntigravityConversationBusyFn       = usagesvc.InspectAntigravityConversationBusy
	inspectAntigravityConversationStateFn      = usagesvc.InspectAntigravityConversationState
	inspectAntigravityBackgroundTaskLogsFn     = usagesvc.InspectAntigravityBackgroundTaskLogs
	inspectAntigravityRunningBackgroundToolsFn = usagesvc.InspectAntigravityRunningBackgroundTools
	inspectAntigravitySubagentRecordsFn        = usagesvc.InspectAntigravitySubagentRecords
)

type agyOpenClientRead struct {
	toolCallID string
	cleanPath  string
}

type sessionBackgroundState struct {
	count          int
	stalledSinceMs int64
	wakeupPending  bool
}

type agyDetachedToolRef struct {
	client         *agyACPClient
	sessionID      string
	threadID       string
	turnID         string
	toolCallID     string
	projectRoot    string
	dbPath         string
	preStepIdx     int64
	isDaemon       bool
	asyncSubagent  bool
	startedAt      time.Time
	lastOutputAt   time.Time
	stalledSinceMs int64
	item           TurnItem
	cachedEdit     *agyCachedEditDiff
	tailCancel     context.CancelFunc
	emitMu         sync.Mutex
	settled        bool
}

type agyPromptInstructionState struct {
	sandboxMode      string
	hasMcp           bool
	creationFallback bool
	appendPrompt     string
}

type agyLoadedSessionMeta struct {
	client                 *agyACPClient
	configOptions          []agyConfigOption
	currentModel           string
	currentEffort          string
	currentMode            string
	availableModes         []string
	hasMcp                 bool
	deliveredInstState     *agyPromptInstructionState
	deliveredRuntimeInfo   string
	compactionSeq          uint64
	deliveredCompactionSeq uint64
	completedCompactions   map[string]bool
	recentSettledToolIDs   []string
	suppressOutOfTurnUntil time.Time
	pendingWakeupSessionID string
	pendingWakeupUntil     time.Time
	pendingWakeupMaxUntil  time.Time
	pendingWakeupDBPath    string
	pendingWakeupStepIdx   int64
	pendingWakeupWatching  bool
	pendingWakeupWatchSeq  uint64
	lastKnownStepIdx       int64
}

func (m *agyLoadedSessionMeta) clearPendingWakeup() {
	m.pendingWakeupSessionID = ""
	m.pendingWakeupUntil = time.Time{}
	m.pendingWakeupMaxUntil = time.Time{}
	m.pendingWakeupDBPath = ""
	m.pendingWakeupStepIdx = 0
	m.pendingWakeupWatching = false
}

type agyCachedEditDiff struct {
	changes   []FileChangeMeta
	patchText string
	omitted   bool
}

type agyTurnControlState struct {
	suppressedPlanTools map[string]bool
	steerGen            atomic.Uint64
	promptQueuedCh      chan struct{}
	doneOnce            sync.Once
}

type agyActiveTurnState struct {
	mu                     sync.Mutex
	client                 *agyACPClient
	sessionID              string
	threadID               string
	turnID                 string
	projectRoot            string
	startedAtMs            int64
	preStepIdx             int64
	dbPath                 string
	items                  []TurnItem
	toolIdxByID            map[string]int
	toolIsDaemonByID       map[string]bool
	editPatchCache         map[string]agyCachedEditDiff
	servedReadPaths        map[string]int
	openClientReads        []agyOpenClientRead
	repairedClientReadIDs  map[string]bool
	ctrl                   agyTurnControlState
	curStreamKind          string // "", "thought", "assistant", "plan"
	curStreamID            string
	itemSeq                int
	cumulativeDif          []string
	pendingInstState       *agyPromptInstructionState
	pendingRuntimeInfo     string
	deliveredInlineContext bool
	observedCompactionSq   uint64
	lastActivityNano       atomic.Int64
	inactivityTimedOut     atomic.Bool
	cancelRequested        atomic.Bool
	cancelPrompt           context.CancelFunc
	doneCh                 chan struct{}
	readyCh                chan struct{}
	silentCollector        func(string)
	isOutOfTurn            bool
	outOfTurnSlotEpoch     uint64
	resourceDiagnosticID   string
	resourceCancelForced   atomic.Bool
	outOfTurnSignalCh      chan struct{}
	outOfTurnFinishCh      chan string
	sawAssistantAfterTool  bool
	sawUsageAfterAssistant bool
	lastUsageDBSteps       int
	lastUsageStepIdx       int64
	autoResumed            bool
	preInspectedChecked    bool
	preInspectedOutcome    *usagesvc.AntigravityTurnErrorOutcome
}

func (ts *agyActiveTurnState) closeDone() {
	if ts != nil && ts.doneCh != nil {
		ts.ctrl.doneOnce.Do(func() {
			close(ts.doneCh)
		})
	}
}

func (ts *agyActiveTurnState) touchActivity() {
	if ts != nil {
		ts.lastActivityNano.Store(time.Now().UnixNano())
	}
}

func (ts *agyActiveTurnState) signalOutOfTurn() {
	if ts == nil || ts.outOfTurnSignalCh == nil {
		return
	}
	select {
	case ts.outOfTurnSignalCh <- struct{}{}:
	default:
	}
}

func (ts *agyActiveTurnState) requestOutOfTurnFinish(reason string) {
	if ts == nil || ts.outOfTurnFinishCh == nil {
		return
	}
	select {
	case ts.outOfTurnFinishCh <- reason:
	default:
	}
}

func isAntigravityModelStepKind(kind string) bool {
	switch kind {
	case "thought", "assistant", "commentary", "plan":
		return true
	default:
		return false
	}
}

func hasAntigravityAsyncChildThreads(it TurnItem) bool {
	if it.Kind != "subagent" || len(it.Subagents) == 0 {
		return false
	}
	for _, sub := range it.Subagents {
		if strings.TrimSpace(sub.ThreadID) != "" {
			return true
		}
	}
	return false
}

func isAntigravityDetachableBackgroundItem(it TurnItem) bool {
	if it.Status != "running" && it.Status != "inProgress" && it.Status != "pending" && it.Status != SubagentStatusWaiting {
		return false
	}
	if it.Kind == "subagent" {
		return true
	}
	return it.Kind == "command" && len(it.Actions) == 0
}

func (ts *agyActiveTurnState) hasOpenForegroundToolsLocked() bool {
	seenModelStep := false
	for i := len(ts.items) - 1; i >= 0; i-- {
		it := ts.items[i]
		if isAntigravityModelStepKind(it.Kind) {
			seenModelStep = true
			continue
		}
		if it.Kind == "user" {
			continue
		}
		if it.Status == "running" || it.Status == "inProgress" || it.Status == "pending" {
			// An async invoke_subagent call whose child conversationId was already returned
			// runs independently in the background and does not block the foreground turn.
			if hasAntigravityAsyncChildThreads(it) {
				continue
			}
			// A shell command or subagent overtaken by a later model step is running in the background.
			if seenModelStep && isAntigravityDetachableBackgroundItem(it) {
				continue
			}
			return true
		}
	}
	return false
}

func extractAntigravityToolIsDaemon(rawInput json.RawMessage) bool {
	if len(rawInput) == 0 {
		return false
	}
	var fields struct {
		IsDaemon      bool `json:"IsDaemon"`
		IsDaemonCamel bool `json:"isDaemon"`
		IsDaemonSnake bool `json:"is_daemon"`
	}
	if json.Unmarshal(rawInput, &fields) != nil {
		return false
	}
	return fields.IsDaemon || fields.IsDaemonCamel || fields.IsDaemonSnake
}

func (s *Service) hasAnyAntigravityClientLocked() bool {
	return s.agy.rt.client != nil || s.agy.rt.restrictedClient != nil
}

func (s *Service) antigravityClientForThreadLocked(threadID string) *agyACPClient {
	tid := strings.TrimSpace(threadID)
	if tid != "" {
		if ts := s.agy.rt.activeTurns[tid]; ts != nil && ts.client != nil {
			return ts.client
		}
		if meta, ok := s.agy.rt.loadedSessions[tid]; ok && meta.client != nil {
			return meta.client
		}
		for _, ref := range s.agy.rt.detachedTools[tid] {
			if ref != nil && ref.client != nil {
				return ref.client
			}
		}
	}
	if s.agy.rt.client != nil {
		return s.agy.rt.client
	}
	return s.agy.rt.restrictedClient
}

func (s *Service) antigravityClientHasWorkLocked(target *agyACPClient, now time.Time) bool {
	if target == nil {
		return false
	}
	for _, ts := range s.agy.rt.activeTurns {
		if ts != nil && (ts.client == target || ts.client == nil) {
			return true
		}
	}
	for _, byTool := range s.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && (ref.client == target || ref.client == nil) {
				return true
			}
		}
	}
	for _, meta := range s.agy.rt.loadedSessions {
		if (meta.client == target || meta.client == nil) && meta.pendingWakeupSessionID != "" && now.Before(meta.pendingWakeupUntil) {
			return true
		}
	}
	return false
}

func (s *Service) detachAntigravityClientLocked(target *agyACPClient) (abortOutOfTurn []*agyActiveTurnState, detachedThreads []string) {
	if target == nil {
		return nil, nil
	}
	if s.agy.rt.client == target {
		s.agy.rt.client = nil
	}
	if s.agy.rt.restrictedClient == target {
		s.agy.rt.restrictedClient = nil
	}
	for tid, meta := range s.agy.rt.loadedSessions {
		if meta.client == target || meta.client == nil {
			delete(s.agy.rt.loadedSessions, tid)
		}
	}
	for _, ts := range s.agy.rt.activeTurns {
		if ts != nil && ts.isOutOfTurn && (ts.client == target || ts.client == nil) {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for tid, byTool := range s.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && (ref.client == target || ref.client == nil) {
				detachedThreads = append(detachedThreads, tid)
				break
			}
		}
	}
	return abortOutOfTurn, detachedThreads
}

func antigravitySupportsSkipPermissions(version string) bool {
	norm := normalizeAntigravityVersionString(version)
	if norm == "" {
		return true
	}
	parts := strings.Split(norm, ".")
	if len(parts) < 2 {
		return true
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return true
	}
	return major > 1 || (major == 1 && minor >= 5)
}

func isAntigravityUnsupportedSkipPermissionsErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "dangerously-skip-permissions") {
		return false
	}
	return strings.Contains(msg, "unknown") ||
		strings.Contains(msg, "unrecognized") ||
		strings.Contains(msg, "flag provided") ||
		strings.Contains(msg, "invalid")
}

type agyPendingWakeupCheck struct {
	threadID  string
	sessionID string
	dbPath    string
	stepIdx   int64
}

func (s *Service) hasAntigravityLocalActivityLocked(sessionID string, now time.Time) bool {
	if !s.hasAnyAntigravityClientLocked() {
		return false
	}
	for _, ts := range s.agy.rt.activeTurns {
		if ts != nil && ts.sessionID == sessionID {
			return true
		}
	}
	for _, byTool := range s.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
				return true
			}
		}
	}
	for _, meta := range s.agy.rt.loadedSessions {
		if meta.pendingWakeupSessionID == sessionID && now.Before(meta.pendingWakeupUntil) {
			return true
		}
	}
	return false
}

func (s *Service) clearIdleAntigravityCycles(sessionIDs []string) {
	if s == nil || len(sessionIDs) == 0 {
		return
	}
	now := time.Now()
	for _, sid := range sessionIDs {
		if sid == "" || s.hasActiveOrStartingTurn(sid) || s.hasHeldTurnCompletion(sid) {
			continue
		}
		s.agy.rt.mu.Lock()
		busy := s.hasAntigravityLocalActivityLocked(sid, now)
		s.agy.rt.mu.Unlock()
		if !busy {
			s.clearTurnCycleStartedAt(sid)
		}
	}
}

func (s *Service) finishExpiredAntigravityWakeups(sessionIDs []string) {
	if len(sessionIDs) == 0 {
		return
	}
	defer func() {
		s.agy.rt.mu.Lock()
		if s.agy.rt.wakeupFlushPending > 0 {
			s.agy.rt.wakeupFlushPending--
		}
		s.agy.rt.mu.Unlock()
	}()
	s.clearIdleAntigravityCycles(sessionIDs)
	s.notifyBackgroundWorkChanged()
}

func (s *Service) reconcileAntigravityPendingWakeups(now time.Time, checks []agyPendingWakeupCheck, onActive func(sessionID string)) {
	var expired []string
	flushCounted := false
	for _, chk := range checks {
		busy, known := inspectAntigravityConversationBusyFn(chk.dbPath, chk.stepIdx)
		s.agy.rt.mu.Lock()
		meta, ok := s.agy.rt.loadedSessions[chk.threadID]
		if ok && meta.pendingWakeupSessionID == chk.sessionID && !now.Before(meta.pendingWakeupUntil) {
			if known && busy && (meta.pendingWakeupMaxUntil.IsZero() || now.Before(meta.pendingWakeupMaxUntil)) {
				recheck := agyOutOfTurnWakeupDBRecheckInterval
				if recheck <= 0 {
					recheck = 5 * time.Second
				}
				if agyOutOfTurnWakeupGrace > 0 && recheck > agyOutOfTurnWakeupGrace {
					recheck = agyOutOfTurnWakeupGrace
				}
				nextUntil := now.Add(recheck)
				if !meta.pendingWakeupMaxUntil.IsZero() && nextUntil.After(meta.pendingWakeupMaxUntil) {
					nextUntil = meta.pendingWakeupMaxUntil
				}
				meta.pendingWakeupUntil = nextUntil
				s.agy.rt.loadedSessions[chk.threadID] = meta
				if onActive != nil {
					onActive(chk.sessionID)
				}
			} else {
				meta.clearPendingWakeup()
				s.agy.rt.loadedSessions[chk.threadID] = meta
				expired = append(expired, chk.sessionID)
				if !flushCounted {
					s.agy.rt.wakeupFlushPending++
					flushCounted = true
				}
			}
		}
		s.agy.rt.mu.Unlock()
	}
	s.finishExpiredAntigravityWakeups(expired)
}

func (s *Service) hasAntigravityBackgroundWorkForSession(sessionID string, now time.Time) bool {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	var checks []agyPendingWakeupCheck
	expired := false
	s.agy.rt.mu.Lock()
	if !s.hasAnyAntigravityClientLocked() {
		s.agy.rt.mu.Unlock()
		return false
	}
	for _, ts := range s.agy.rt.activeTurns {
		if ts != nil && ts.sessionID == sessionID {
			s.agy.rt.mu.Unlock()
			return true
		}
	}
	for _, byTool := range s.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
				s.agy.rt.mu.Unlock()
				return true
			}
		}
	}
	for tid, meta := range s.agy.rt.loadedSessions {
		if meta.pendingWakeupSessionID != sessionID {
			continue
		}
		if now.Before(meta.pendingWakeupUntil) {
			s.agy.rt.mu.Unlock()
			return true
		}
		if meta.pendingWakeupDBPath != "" && (meta.pendingWakeupMaxUntil.IsZero() || now.Before(meta.pendingWakeupMaxUntil)) {
			checks = append(checks, agyPendingWakeupCheck{
				threadID:  tid,
				sessionID: sessionID,
				dbPath:    meta.pendingWakeupDBPath,
				stepIdx:   meta.pendingWakeupStepIdx,
			})
		} else {
			meta.clearPendingWakeup()
			s.agy.rt.loadedSessions[tid] = meta
			expired = true
		}
	}
	if expired {
		s.agy.rt.wakeupFlushPending++
	}
	s.agy.rt.mu.Unlock()
	if expired {
		s.finishExpiredAntigravityWakeups([]string{sessionID})
	}
	if len(checks) == 0 {
		return false
	}
	active := false
	s.reconcileAntigravityPendingWakeups(now, checks, func(string) {
		active = true
	})
	return active
}

func (s *Service) ensureAntigravityPendingWakeupQueueWatcher(sessionID string) {
	s.ensureAntigravityPendingWakeupWatcher(sessionID)
}

func (s *Service) ensureAntigravityPendingWakeupWatcher(sessionID string) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	s.agy.rt.mu.Lock()
	if !s.hasAnyAntigravityClientLocked() {
		s.agy.rt.mu.Unlock()
		return
	}
	var targetThreadID string
	var wakeAt time.Time
	var watchSeq uint64
	for tid, meta := range s.agy.rt.loadedSessions {
		if meta.pendingWakeupSessionID != sessionID || meta.pendingWakeupWatching || meta.pendingWakeupUntil.IsZero() {
			continue
		}
		meta.pendingWakeupWatching = true
		meta.pendingWakeupWatchSeq++
		watchSeq = meta.pendingWakeupWatchSeq
		s.agy.rt.loadedSessions[tid] = meta
		targetThreadID = tid
		wakeAt = meta.pendingWakeupUntil
		break
	}
	s.agy.rt.mu.Unlock()
	if targetThreadID == "" {
		return
	}
	go s.watchAntigravityPendingWakeup(targetThreadID, sessionID, wakeAt, watchSeq)
}

func (s *Service) watchAntigravityPendingWakeup(threadID, sessionID string, wakeAt time.Time, watchSeq uint64) {
	clearWatching := func() {
		s.agy.rt.mu.Lock()
		if meta, ok := s.agy.rt.loadedSessions[threadID]; ok && meta.pendingWakeupWatching && meta.pendingWakeupWatchSeq == watchSeq {
			meta.pendingWakeupWatching = false
			s.agy.rt.loadedSessions[threadID] = meta
		}
		s.agy.rt.mu.Unlock()
	}
	defer clearWatching()

	probeDelay := agyOutOfTurnWakeupPromoteProbeInterval
	if probeDelay > 0 {
		if grace := agyOutOfTurnWakeupGrace; grace > 0 && probeDelay > grace/2 {
			probeDelay = max(grace/3, 15*time.Millisecond)
		}
		if recheck := agyOutOfTurnWakeupDBRecheckInterval; recheck > 0 && probeDelay > recheck {
			probeDelay = recheck
		}
	}

	for {
		s.agy.rt.mu.Lock()
		if !s.hasAnyAntigravityClientLocked() || s.agy.rt.activeTurns[threadID] != nil {
			s.agy.rt.mu.Unlock()
			return
		}
		meta, ok := s.agy.rt.loadedSessions[threadID]
		if !ok || meta.pendingWakeupSessionID != sessionID || meta.pendingWakeupUntil.IsZero() {
			s.agy.rt.mu.Unlock()
			return
		}
		wakeAt = meta.pendingWakeupUntil
		dbPath := meta.pendingWakeupDBPath
		stepIdx := meta.pendingWakeupStepIdx
		hasRemainingNonDaemonBg := false
		for _, byTool := range s.agy.rt.detachedTools {
			for _, ref := range byTool {
				if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
					hasRemainingNonDaemonBg = true
					break
				}
			}
			if hasRemainingNonDaemonBg {
				break
			}
		}
		s.agy.rt.mu.Unlock()

		wait := time.Until(wakeAt)
		probingDB := false
		if dbPath != "" && !hasRemainingNonDaemonBg && probeDelay > 0 && wait > probeDelay {
			wait = probeDelay
			probingDB = true
		}
		if wait < 10*time.Millisecond {
			wait = 10 * time.Millisecond
		}
		timer := time.NewTimer(wait)
		<-timer.C

		s.codex.proc.mu.Lock()
		closed := s.closed
		s.codex.proc.mu.Unlock()
		if closed {
			return
		}

		s.agy.rt.mu.Lock()
		if !s.hasAnyAntigravityClientLocked() || s.agy.rt.activeTurns[threadID] != nil {
			s.agy.rt.mu.Unlock()
			return
		}
		meta, ok = s.agy.rt.loadedSessions[threadID]
		if !ok || meta.pendingWakeupSessionID != sessionID || meta.pendingWakeupUntil.IsZero() {
			s.agy.rt.mu.Unlock()
			return
		}
		wakeAt = meta.pendingWakeupUntil
		dbPath = meta.pendingWakeupDBPath
		stepIdx = meta.pendingWakeupStepIdx
		hasRemainingNonDaemonBg = false
		for _, byTool := range s.agy.rt.detachedTools {
			for _, ref := range byTool {
				if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
					hasRemainingNonDaemonBg = true
					break
				}
			}
			if hasRemainingNonDaemonBg {
				break
			}
		}
		s.agy.rt.mu.Unlock()

		if dbPath != "" && !hasRemainingNonDaemonBg {
			if busy, known := inspectAntigravityConversationBusyFn(dbPath, stepIdx); known && busy {
				if s.ensureAntigravityOutOfTurnState(threadID) != nil {
					return
				}
			}
		}

		if probingDB {
			maxProbe := agyOutOfTurnWakeupDBRecheckInterval
			if maxProbe <= 0 {
				maxProbe = 5 * time.Second
			}
			if nextProbe := probeDelay * 2; nextProbe < maxProbe {
				probeDelay = nextProbe
			} else {
				probeDelay = maxProbe
			}
		}

		if time.Now().Before(wakeAt) {
			continue
		}

		if s.hasAntigravityBackgroundWorkForSession(sessionID, time.Now()) {
			s.agy.rt.mu.Lock()
			meta, ok := s.agy.rt.loadedSessions[threadID]
			nextWake := time.Time{}
			if ok && meta.pendingWakeupSessionID == sessionID && !meta.pendingWakeupUntil.IsZero() {
				nextWake = meta.pendingWakeupUntil
			}
			s.agy.rt.mu.Unlock()
			if nextWake.IsZero() {
				// Another active turn or detached tool owns draining now.
				return
			}
			wakeAt = nextWake
			continue
		}

		if s.hasQueuedTurns(sessionID) {
			s.drainNextQueuedTurn(sessionID)
		}
		return
	}
}

func (s *Service) hasAntigravityBackgroundWork(now time.Time) bool {
	var checks []agyPendingWakeupCheck
	var expired []string
	s.agy.rt.mu.Lock()
	if !s.hasAnyAntigravityClientLocked() {
		s.agy.rt.mu.Unlock()
		return false
	}
	if len(s.agy.rt.activeTurns) > 0 {
		s.agy.rt.mu.Unlock()
		return true
	}
	for _, byTool := range s.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon {
				s.agy.rt.mu.Unlock()
				return true
			}
		}
	}
	for tid, meta := range s.agy.rt.loadedSessions {
		if meta.pendingWakeupSessionID == "" {
			continue
		}
		if now.Before(meta.pendingWakeupUntil) {
			s.agy.rt.mu.Unlock()
			return true
		}
		if meta.pendingWakeupDBPath != "" && (meta.pendingWakeupMaxUntil.IsZero() || now.Before(meta.pendingWakeupMaxUntil)) {
			checks = append(checks, agyPendingWakeupCheck{
				threadID:  tid,
				sessionID: meta.pendingWakeupSessionID,
				dbPath:    meta.pendingWakeupDBPath,
				stepIdx:   meta.pendingWakeupStepIdx,
			})
		} else {
			expired = append(expired, meta.pendingWakeupSessionID)
			meta.clearPendingWakeup()
			s.agy.rt.loadedSessions[tid] = meta
		}
	}
	if len(expired) > 0 {
		s.agy.rt.wakeupFlushPending++
	}
	s.agy.rt.mu.Unlock()
	s.finishExpiredAntigravityWakeups(expired)
	if len(checks) == 0 {
		return false
	}
	active := false
	s.reconcileAntigravityPendingWakeups(now, checks, func(string) {
		active = true
	})
	return active
}

func (s *Service) addAntigravityActiveSessions(seen map[string]struct{}, now time.Time) map[string]struct{} {
	var checks []agyPendingWakeupCheck
	var expired []string
	addSession := func(sid string) {
		if sid == "" {
			return
		}
		if seen == nil {
			seen = make(map[string]struct{}, 2)
		}
		seen[sid] = struct{}{}
	}
	s.agy.rt.mu.Lock()
	if s.hasAnyAntigravityClientLocked() && (len(s.agy.rt.activeTurns) > 0 || len(s.agy.rt.detachedTools) > 0 || len(s.agy.rt.loadedSessions) > 0) {
		for _, ts := range s.agy.rt.activeTurns {
			if ts != nil {
				addSession(ts.sessionID)
			}
		}
		for _, byTool := range s.agy.rt.detachedTools {
			for _, ref := range byTool {
				if ref != nil && !ref.isDaemon {
					addSession(ref.sessionID)
				}
			}
		}
		for tid, meta := range s.agy.rt.loadedSessions {
			if meta.pendingWakeupSessionID == "" {
				continue
			}
			if now.Before(meta.pendingWakeupUntil) {
				addSession(meta.pendingWakeupSessionID)
				continue
			}
			if meta.pendingWakeupDBPath != "" && (meta.pendingWakeupMaxUntil.IsZero() || now.Before(meta.pendingWakeupMaxUntil)) {
				checks = append(checks, agyPendingWakeupCheck{
					threadID:  tid,
					sessionID: meta.pendingWakeupSessionID,
					dbPath:    meta.pendingWakeupDBPath,
					stepIdx:   meta.pendingWakeupStepIdx,
				})
			} else {
				expired = append(expired, meta.pendingWakeupSessionID)
				meta.clearPendingWakeup()
				s.agy.rt.loadedSessions[tid] = meta
			}
		}
	}
	if len(expired) > 0 {
		s.agy.rt.wakeupFlushPending++
	}
	s.agy.rt.mu.Unlock()
	s.finishExpiredAntigravityWakeups(expired)
	if len(checks) > 0 {
		s.reconcileAntigravityPendingWakeups(now, checks, addSession)
	}
	// If another goroutine just expired the last pending wakeup and is currently
	// flushing cycle/background persistence to disk, wait briefly so ActiveTurnCount()==0
	// never races ahead of agent_store.json's cleared BackgroundSessionIDs.
	for range 200 {
		if len(seen) > 0 {
			break
		}
		s.agy.rt.mu.Lock()
		pending := s.agy.rt.wakeupFlushPending
		s.agy.rt.mu.Unlock()
		if pending == 0 {
			break
		}
		runtime.Gosched()
		time.Sleep(50 * time.Microsecond)
	}
	return seen
}

func (s *Service) hasBackgroundWorkForSession(sessionID string, now time.Time) bool {
	if s.providerBackgroundTaskCount(sessionID) > 0 {
		return true
	}
	return s.hasAntigravityBackgroundWorkForSession(sessionID, now)
}
