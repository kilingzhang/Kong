//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	agyMaxImageBytes      = 10 * 1024 * 1024
	agyMaxAudioBytes      = 20 * 1024 * 1024
	agyMaxTextFileBytes   = 1024 * 1024
	agyMaxTotalMediaBytes = 50 * 1024 * 1024
	agyMaxClientReadBytes = 8 * 1024 * 1024
)

var (
	// Match T3 Code AntigravityAdapterV2: Antigravity can leave a prompt open without updates;
	// long tools and pending approvals pause this inactivity watchdog.
	agyPromptInactivityTimeout                 = 45 * time.Minute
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
	agyDetachedCommandMaxDuration              = 45 * time.Minute
	agyPromptCancelGrace                       = 5 * time.Second
	agyAutoResumeBackoff                       = 1 * time.Second
	inspectAntigravityTurnOutcomeFn            = InspectAntigravityTurnOutcome
	inspectAntigravityConversationBusyFn       = InspectAntigravityConversationBusy
	inspectAntigravityConversationStateFn      = InspectAntigravityConversationState
	inspectAntigravitySilentTurnFinishedFn     = InspectAntigravitySilentTurnFinished
	inspectAntigravityBackgroundTaskLogsFn     = InspectAntigravityBackgroundTaskLogs
	inspectAntigravityRunningBackgroundToolsFn = InspectAntigravityRunningBackgroundTools
	inspectAntigravityToolStepStatusFn         = InspectAntigravityToolStepStatus
	inspectAntigravitySubagentRecordsFn        = InspectAntigravitySubagentRecords
)

type agyOpenClientRead struct {
	toolCallID string
	cleanPath  string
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
	extendedUntil  time.Time
	stalledSinceMs int64
	stallState     *agentproto.SessionStallState
	item           agentproto.TurnItem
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
	heldPromptSessionID    string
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
	changes   []agentproto.FileChangeMeta
	patchText string
	omitted   bool
}

type agyTurnControlState struct {
	suppressedPlanTools map[string]bool
	steerGen            atomic.Uint64
	promptQueuedCh      chan struct{}
	doneOnce            sync.Once
}

type agyOutOfTurnState struct {
	isOutOfTurn        bool
	outOfTurnSlotEpoch uint64
	outOfTurnSignalCh  chan struct{}
	outOfTurnFinishCh  chan string
}

type agyTurnUsageState struct {
	sawAssistantAfterTool  bool
	sawUsageAfterAssistant bool
	lastUsageDBSteps       int
	lastUsageStepIdx       int64
}

type agyTurnRecoveryState struct {
	autoResumed         bool
	preInspectedChecked bool
	preInspectedOutcome *AntigravityTurnErrorOutcome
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
	items                  []agentproto.TurnItem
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
	lastMessageID          string // agy's ID of the turn's newest answer message
	cumulativeDiff         agentsvc.TurnDiffAccumulator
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
	resourceDiagnosticID   string
	resourceCancelForced   atomic.Bool
	agyOutOfTurnState
	agyTurnUsageState
	agyTurnRecoveryState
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

func hasAntigravityAsyncChildThreads(it agentproto.TurnItem) bool {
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

func isAntigravityDetachableBackgroundItem(it agentproto.TurnItem) bool {
	if it.Status != "running" && it.Status != "inProgress" && it.Status != "pending" && it.Status != agentproto.SubagentStatusWaiting {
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

func (d *Driver) hasAnyAntigravityClientLocked() bool {
	return d.agy.rt.client != nil || d.agy.rt.restrictedClient != nil
}

func (d *Driver) antigravityClientForThreadLocked(threadID string) *agyACPClient {
	tid := strings.TrimSpace(threadID)
	if tid != "" {
		if ts := d.agy.rt.activeTurns[tid]; ts != nil && ts.client != nil {
			return ts.client
		}
		if meta, ok := d.agy.rt.loadedSessions[tid]; ok && meta.client != nil {
			return meta.client
		}
		for _, ref := range d.agy.rt.detachedTools[tid] {
			if ref != nil && ref.client != nil {
				return ref.client
			}
		}
	}
	if d.agy.rt.client != nil {
		return d.agy.rt.client
	}
	return d.agy.rt.restrictedClient
}

func (d *Driver) detachAntigravityClientLocked(target *agyACPClient) (abortOutOfTurn []*agyActiveTurnState, detachedThreads []string) {
	if target == nil {
		return nil, nil
	}
	if d.agy.rt.client == target {
		d.agy.rt.client = nil
	}
	if d.agy.rt.restrictedClient == target {
		d.agy.rt.restrictedClient = nil
	}
	for tid, meta := range d.agy.rt.loadedSessions {
		if meta.client == target || meta.client == nil {
			delete(d.agy.rt.loadedSessions, tid)
		}
	}
	for _, ts := range d.agy.rt.activeTurns {
		if ts != nil && ts.isOutOfTurn && (ts.client == target || ts.client == nil) {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for tid, byTool := range d.agy.rt.detachedTools {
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

func (d *Driver) hasAntigravityLocalActivityLocked(sessionID string, now time.Time) bool {
	if !d.hasAnyAntigravityClientLocked() {
		return false
	}
	for _, ts := range d.agy.rt.activeTurns {
		if ts != nil && ts.sessionID == sessionID {
			return true
		}
	}
	for _, byTool := range d.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
				return true
			}
		}
	}
	for _, meta := range d.agy.rt.loadedSessions {
		if (meta.pendingWakeupSessionID == sessionID && now.Before(meta.pendingWakeupUntil)) || meta.heldPromptSessionID == sessionID {
			return true
		}
	}
	return false
}

func (d *Driver) clearIdleAntigravityCycles(sessionIDs []string) {
	if d == nil || len(sessionIDs) == 0 {
		return
	}
	now := time.Now()
	for _, sid := range sessionIDs {
		if sid == "" || d.svc.HasActiveOrStartingTurn(sid) || d.svc.HasHeldTurnCompletion(sid) {
			continue
		}
		d.agy.rt.mu.Lock()
		busy := d.hasAntigravityLocalActivityLocked(sid, now)
		d.agy.rt.mu.Unlock()
		if !busy {
			d.svc.ClearTurnCycleStartedAt(sid)
		}
	}
}

// finishExpiredAntigravityWakeups settles expired wakeups on a separate goroutine.
// It is reached from "is anything still running?" queries, whose callers hold
// server, store and queue locks that the settling work takes again.
func (d *Driver) finishExpiredAntigravityWakeups(sessionIDs []string) {
	if len(sessionIDs) == 0 {
		return
	}
	go d.settleExpiredAntigravityWakeups(sessionIDs)
}

func (d *Driver) settleExpiredAntigravityWakeups(sessionIDs []string) {
	defer func() {
		d.agy.rt.mu.Lock()
		if d.agy.rt.wakeupFlushPending > 0 {
			d.agy.rt.wakeupFlushPending--
		}
		d.agy.rt.mu.Unlock()
	}()
	if d.svc.Closed() {
		return
	}
	d.clearIdleAntigravityCycles(sessionIDs)
	flushedAll := len(sessionIDs) > 0
	var drainIDs []string
	for _, sid := range sessionIDs {
		if d.svc.HasQueuedTurns(sid) {
			d.svc.ClearDeferredBackgroundUnread(sid)
			flushedAll = false
			drainIDs = append(drainIDs, sid)
			continue
		}
		if !d.svc.FlushDeferredBackgroundUnread(sid) {
			flushedAll = false
		}
		d.svc.TriggerSessionWakeOnDone(sid, "completed", "")
	}
	if !flushedAll {
		d.svc.NotifyBackgroundWorkChanged()
	}
	for _, sid := range drainIDs {
		go d.svc.DrainNextQueuedTurn(sid)
	}
}

func (d *Driver) reconcileAntigravityPendingWakeups(now time.Time, checks []agyPendingWakeupCheck, onActive func(sessionID string)) {
	var expired []string
	flushCounted := false
	for _, chk := range checks {
		busy, known := inspectAntigravityConversationBusyFn(chk.dbPath, chk.stepIdx)
		d.agy.rt.mu.Lock()
		meta, ok := d.agy.rt.loadedSessions[chk.threadID]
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
				d.agy.rt.loadedSessions[chk.threadID] = meta
				if onActive != nil {
					onActive(chk.sessionID)
				}
			} else {
				meta.clearPendingWakeup()
				d.agy.rt.loadedSessions[chk.threadID] = meta
				expired = append(expired, chk.sessionID)
				if !flushCounted {
					d.agy.rt.wakeupFlushPending++
					flushCounted = true
				}
			}
		}
		d.agy.rt.mu.Unlock()
	}
	d.finishExpiredAntigravityWakeups(expired)
}

func (d *Driver) hasAntigravityBackgroundWorkForSession(sessionID string, now time.Time) bool {
	if d == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	var checks []agyPendingWakeupCheck
	expired := false
	d.agy.rt.mu.Lock()
	if !d.hasAnyAntigravityClientLocked() {
		d.agy.rt.mu.Unlock()
		return false
	}
	for _, ts := range d.agy.rt.activeTurns {
		if ts != nil && ts.sessionID == sessionID {
			d.agy.rt.mu.Unlock()
			return true
		}
	}
	for _, byTool := range d.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
				d.agy.rt.mu.Unlock()
				return true
			}
		}
	}
	for tid, meta := range d.agy.rt.loadedSessions {
		if meta.heldPromptSessionID == sessionID {
			d.agy.rt.mu.Unlock()
			return true
		}
		if meta.pendingWakeupSessionID != sessionID {
			continue
		}
		if now.Before(meta.pendingWakeupUntil) {
			d.agy.rt.mu.Unlock()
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
			d.agy.rt.loadedSessions[tid] = meta
			expired = true
		}
	}
	if expired {
		d.agy.rt.wakeupFlushPending++
	}
	d.agy.rt.mu.Unlock()
	if expired {
		d.finishExpiredAntigravityWakeups([]string{sessionID})
	}
	if len(checks) == 0 {
		return false
	}
	active := false
	d.reconcileAntigravityPendingWakeups(now, checks, func(string) {
		active = true
	})
	return active
}

func (d *Driver) ensureAntigravityPendingWakeupQueueWatcher(sessionID string) {
	d.ensureAntigravityPendingWakeupWatcher(sessionID)
}

func (d *Driver) ensureAntigravityPendingWakeupWatcher(sessionID string) {
	if d == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	d.agy.rt.mu.Lock()
	if !d.hasAnyAntigravityClientLocked() {
		d.agy.rt.mu.Unlock()
		return
	}
	var targetThreadID string
	var wakeAt time.Time
	var watchSeq uint64
	for tid, meta := range d.agy.rt.loadedSessions {
		if meta.pendingWakeupSessionID != sessionID || meta.pendingWakeupWatching || meta.pendingWakeupUntil.IsZero() {
			continue
		}
		meta.pendingWakeupWatching = true
		meta.pendingWakeupWatchSeq++
		watchSeq = meta.pendingWakeupWatchSeq
		d.agy.rt.loadedSessions[tid] = meta
		targetThreadID = tid
		wakeAt = meta.pendingWakeupUntil
		break
	}
	d.agy.rt.mu.Unlock()
	if targetThreadID == "" {
		return
	}
	go d.watchAntigravityPendingWakeup(targetThreadID, sessionID, wakeAt, watchSeq)
}

func (d *Driver) watchAntigravityPendingWakeup(threadID, sessionID string, wakeAt time.Time, watchSeq uint64) {
	clearWatching := func() {
		d.agy.rt.mu.Lock()
		if meta, ok := d.agy.rt.loadedSessions[threadID]; ok && meta.pendingWakeupWatching && meta.pendingWakeupWatchSeq == watchSeq {
			meta.pendingWakeupWatching = false
			d.agy.rt.loadedSessions[threadID] = meta
		}
		d.agy.rt.mu.Unlock()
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
		d.agy.rt.mu.Lock()
		if !d.hasAnyAntigravityClientLocked() || d.agy.rt.activeTurns[threadID] != nil {
			d.agy.rt.mu.Unlock()
			return
		}
		meta, ok := d.agy.rt.loadedSessions[threadID]
		if !ok || meta.pendingWakeupSessionID != sessionID || meta.pendingWakeupUntil.IsZero() {
			d.agy.rt.mu.Unlock()
			return
		}
		wakeAt = meta.pendingWakeupUntil
		dbPath := meta.pendingWakeupDBPath
		stepIdx := meta.pendingWakeupStepIdx
		hasRemainingNonDaemonBg := false
		for _, byTool := range d.agy.rt.detachedTools {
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
		d.agy.rt.mu.Unlock()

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

		if d.svc.Closed() {
			return
		}

		d.agy.rt.mu.Lock()
		if !d.hasAnyAntigravityClientLocked() || d.agy.rt.activeTurns[threadID] != nil {
			d.agy.rt.mu.Unlock()
			return
		}
		meta, ok = d.agy.rt.loadedSessions[threadID]
		if !ok || meta.pendingWakeupSessionID != sessionID || meta.pendingWakeupUntil.IsZero() {
			d.agy.rt.mu.Unlock()
			return
		}
		wakeAt = meta.pendingWakeupUntil
		dbPath = meta.pendingWakeupDBPath
		stepIdx = meta.pendingWakeupStepIdx
		hasRemainingNonDaemonBg = false
		for _, byTool := range d.agy.rt.detachedTools {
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
		d.agy.rt.mu.Unlock()

		if dbPath != "" && !hasRemainingNonDaemonBg {
			if busy, known := inspectAntigravityConversationBusyFn(dbPath, stepIdx); known && busy {
				if d.ensureAntigravityOutOfTurnState(threadID) != nil {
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

		if d.hasAntigravityBackgroundWorkForSession(sessionID, time.Now()) {
			d.agy.rt.mu.Lock()
			meta, ok := d.agy.rt.loadedSessions[threadID]
			nextWake := time.Time{}
			if ok && meta.pendingWakeupSessionID == sessionID && !meta.pendingWakeupUntil.IsZero() {
				nextWake = meta.pendingWakeupUntil
			}
			d.agy.rt.mu.Unlock()
			if nextWake.IsZero() {
				// Another active turn or detached tool owns draining now.
				return
			}
			wakeAt = nextWake
			continue
		}

		if d.svc.HasQueuedTurns(sessionID) {
			d.svc.DrainNextQueuedTurn(sessionID)
		}
		return
	}
}

func (d *Driver) hasAntigravityBackgroundWork(now time.Time) bool {
	var checks []agyPendingWakeupCheck
	var expired []string
	d.agy.rt.mu.Lock()
	if !d.hasAnyAntigravityClientLocked() {
		d.agy.rt.mu.Unlock()
		return false
	}
	if len(d.agy.rt.activeTurns) > 0 {
		d.agy.rt.mu.Unlock()
		return true
	}
	for _, byTool := range d.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon {
				d.agy.rt.mu.Unlock()
				return true
			}
		}
	}
	for tid, meta := range d.agy.rt.loadedSessions {
		if meta.heldPromptSessionID != "" {
			d.agy.rt.mu.Unlock()
			return true
		}
		if meta.pendingWakeupSessionID == "" {
			continue
		}
		if now.Before(meta.pendingWakeupUntil) {
			d.agy.rt.mu.Unlock()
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
			d.agy.rt.loadedSessions[tid] = meta
		}
	}
	if len(expired) > 0 {
		d.agy.rt.wakeupFlushPending++
	}
	d.agy.rt.mu.Unlock()
	d.finishExpiredAntigravityWakeups(expired)
	if len(checks) == 0 {
		return false
	}
	active := false
	d.reconcileAntigravityPendingWakeups(now, checks, func(string) {
		active = true
	})
	return active
}
