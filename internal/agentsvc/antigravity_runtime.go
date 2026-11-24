//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"kong/internal/redact"
	"kong/internal/usagesvc"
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
	agyPromptInactivityTimeout           = 15 * time.Minute
	agyPromptInactivityCheckInterval     = 15 * time.Second
	agyOutOfTurnPostAnswerSettleDelay    = 2 * time.Second
	agyOutOfTurnNoAnswerSettleDelay      = 30 * time.Second
	agyOutOfTurnBusyRecheckInterval         = 2 * time.Second
	agyOutOfTurnWakeupGrace                 = 45 * time.Second
	agyOutOfTurnWakeupPromoteProbeInterval  = 250 * time.Millisecond
	agyOutOfTurnWakeupDBRecheckInterval     = 5 * time.Second
	agyDetachedLogTailInterval              = 1500 * time.Millisecond
	agyDetachedLogTailBackoffInterval       = 10 * time.Second
	agyDetachedSubagentPollInterval         = 1500 * time.Millisecond
	agyDetachedSubagentBackoffInterval      = 4 * time.Second
	agyDetachedSubagentSpawnGrace           = 15 * time.Second
	agyDetachedSubagentWaitingGrace         = 4 * time.Second
	agyDetachedCommandStallWarnAfter        = 5 * time.Minute
	agyDetachedCommandStallTimeout          = 15 * time.Minute
	agyDetachedCommandMaxDuration           = 2 * time.Hour
	agyPromptCancelGrace                   = 5 * time.Second
	agyAutoResumeBackoff                   = 1 * time.Second
	inspectAntigravityTurnOutcomeFn        = usagesvc.InspectAntigravityTurnOutcome
	inspectAntigravityConversationBusyFn   = usagesvc.InspectAntigravityConversationBusy
	inspectAntigravityConversationStateFn      = usagesvc.InspectAntigravityConversationState
	inspectAntigravityBackgroundTaskLogsFn     = usagesvc.InspectAntigravityBackgroundTaskLogs
	inspectAntigravityRunningBackgroundToolsFn = usagesvc.InspectAntigravityRunningBackgroundTools
	inspectAntigravitySubagentRecordsFn    = usagesvc.InspectAntigravitySubagentRecords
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

type persistedAntigravitySessionData struct {
	SessionID          string              `json:"session_id"`
	ThreadID           string              `json:"thread_id,omitempty"`
	ExternalAppDataDir string              `json:"external_app_data_dir,omitempty"`
	Turns              []HydrateTurn       `json:"turns,omitempty"`
	TokenUsage         *TokenUsageSnapshot `json:"token_usage,omitempty"`
	TurnDiff           string              `json:"turn_diff,omitempty"`
}

type agyCachedEditDiff struct {
	changes   []FileChangeMeta
	patchText string
	omitted   bool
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
	promptQueuedCh         chan struct{}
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
	return s.agyClient != nil || s.agyRestrictedClient != nil
}

func (s *Service) antigravityClientForThreadLocked(threadID string) *agyACPClient {
	tid := strings.TrimSpace(threadID)
	if tid != "" {
		if ts := s.agyActiveTurns[tid]; ts != nil && ts.client != nil {
			return ts.client
		}
		if meta, ok := s.agyLoadedSessions[tid]; ok && meta.client != nil {
			return meta.client
		}
		for _, ref := range s.agyDetachedTools[tid] {
			if ref != nil && ref.client != nil {
				return ref.client
			}
		}
	}
	if s.agyClient != nil {
		return s.agyClient
	}
	return s.agyRestrictedClient
}

func (s *Service) antigravityClientHasWorkLocked(target *agyACPClient, now time.Time) bool {
	if target == nil {
		return false
	}
	for _, ts := range s.agyActiveTurns {
		if ts != nil && (ts.client == target || ts.client == nil) {
			return true
		}
	}
	for _, byTool := range s.agyDetachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && (ref.client == target || ref.client == nil) {
				return true
			}
		}
	}
	for _, meta := range s.agyLoadedSessions {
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
	if s.agyClient == target {
		s.agyClient = nil
	}
	if s.agyRestrictedClient == target {
		s.agyRestrictedClient = nil
	}
	for tid, meta := range s.agyLoadedSessions {
		if meta.client == target || meta.client == nil {
			delete(s.agyLoadedSessions, tid)
		}
	}
	for _, ts := range s.agyActiveTurns {
		if ts != nil && ts.isOutOfTurn && (ts.client == target || ts.client == nil) {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for tid, byTool := range s.agyDetachedTools {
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

func (s *Service) hasAntigravityBackgroundWorkLocked(now time.Time) bool {
	if !s.hasAnyAntigravityClientLocked() {
		return false
	}
	for _, byTool := range s.agyDetachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon {
				return true
			}
		}
	}
	for _, meta := range s.agyLoadedSessions {
		if meta.pendingWakeupSessionID != "" && now.Before(meta.pendingWakeupUntil) {
			return true
		}
	}
	return false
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
	for _, ts := range s.agyActiveTurns {
		if ts != nil && ts.sessionID == sessionID {
			return true
		}
	}
	for _, byTool := range s.agyDetachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
				return true
			}
		}
	}
	for _, meta := range s.agyLoadedSessions {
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
		s.agyRuntimeMu.Lock()
		busy := s.hasAntigravityLocalActivityLocked(sid, now)
		s.agyRuntimeMu.Unlock()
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
		s.agyRuntimeMu.Lock()
		if s.agyWakeupFlushPending > 0 {
			s.agyWakeupFlushPending--
		}
		s.agyRuntimeMu.Unlock()
	}()
	s.clearIdleAntigravityCycles(sessionIDs)
	s.notifyBackgroundWorkChanged()
}

func (s *Service) reconcileAntigravityPendingWakeups(now time.Time, checks []agyPendingWakeupCheck, onActive func(sessionID string)) {
	var expired []string
	flushCounted := false
	for _, chk := range checks {
		busy, known := inspectAntigravityConversationBusyFn(chk.dbPath, chk.stepIdx)
		s.agyRuntimeMu.Lock()
		meta, ok := s.agyLoadedSessions[chk.threadID]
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
				s.agyLoadedSessions[chk.threadID] = meta
				if onActive != nil {
					onActive(chk.sessionID)
				}
			} else {
				meta.clearPendingWakeup()
				s.agyLoadedSessions[chk.threadID] = meta
				expired = append(expired, chk.sessionID)
				if !flushCounted {
					s.agyWakeupFlushPending++
					flushCounted = true
				}
			}
		}
		s.agyRuntimeMu.Unlock()
	}
	s.finishExpiredAntigravityWakeups(expired)
}

func (s *Service) hasAntigravityBackgroundWorkForSession(sessionID string, now time.Time) bool {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	var checks []agyPendingWakeupCheck
	expired := false
	s.agyRuntimeMu.Lock()
	if !s.hasAnyAntigravityClientLocked() {
		s.agyRuntimeMu.Unlock()
		return false
	}
	for _, ts := range s.agyActiveTurns {
		if ts != nil && ts.sessionID == sessionID {
			s.agyRuntimeMu.Unlock()
			return true
		}
	}
	for _, byTool := range s.agyDetachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
				s.agyRuntimeMu.Unlock()
				return true
			}
		}
	}
	for tid, meta := range s.agyLoadedSessions {
		if meta.pendingWakeupSessionID != sessionID {
			continue
		}
		if now.Before(meta.pendingWakeupUntil) {
			s.agyRuntimeMu.Unlock()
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
			s.agyLoadedSessions[tid] = meta
			expired = true
		}
	}
	if expired {
		s.agyWakeupFlushPending++
	}
	s.agyRuntimeMu.Unlock()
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
	s.agyRuntimeMu.Lock()
	if !s.hasAnyAntigravityClientLocked() {
		s.agyRuntimeMu.Unlock()
		return
	}
	var targetThreadID string
	var wakeAt time.Time
	var watchSeq uint64
	for tid, meta := range s.agyLoadedSessions {
		if meta.pendingWakeupSessionID != sessionID || meta.pendingWakeupWatching || meta.pendingWakeupUntil.IsZero() {
			continue
		}
		meta.pendingWakeupWatching = true
		meta.pendingWakeupWatchSeq++
		watchSeq = meta.pendingWakeupWatchSeq
		s.agyLoadedSessions[tid] = meta
		targetThreadID = tid
		wakeAt = meta.pendingWakeupUntil
		break
	}
	s.agyRuntimeMu.Unlock()
	if targetThreadID == "" {
		return
	}
	go s.watchAntigravityPendingWakeup(targetThreadID, sessionID, wakeAt, watchSeq)
}

func (s *Service) watchAntigravityPendingWakeup(threadID, sessionID string, wakeAt time.Time, watchSeq uint64) {
	clearWatching := func() {
		s.agyRuntimeMu.Lock()
		if meta, ok := s.agyLoadedSessions[threadID]; ok && meta.pendingWakeupWatching && meta.pendingWakeupWatchSeq == watchSeq {
			meta.pendingWakeupWatching = false
			s.agyLoadedSessions[threadID] = meta
		}
		s.agyRuntimeMu.Unlock()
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
		s.agyRuntimeMu.Lock()
		if !s.hasAnyAntigravityClientLocked() || s.agyActiveTurns[threadID] != nil {
			s.agyRuntimeMu.Unlock()
			return
		}
		meta, ok := s.agyLoadedSessions[threadID]
		if !ok || meta.pendingWakeupSessionID != sessionID || meta.pendingWakeupUntil.IsZero() {
			s.agyRuntimeMu.Unlock()
			return
		}
		wakeAt = meta.pendingWakeupUntil
		dbPath := meta.pendingWakeupDBPath
		stepIdx := meta.pendingWakeupStepIdx
		hasRemainingNonDaemonBg := false
		for _, byTool := range s.agyDetachedTools {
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
		s.agyRuntimeMu.Unlock()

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

		s.procMu.Lock()
		closed := s.closed
		s.procMu.Unlock()
		if closed {
			return
		}

		s.agyRuntimeMu.Lock()
		if !s.hasAnyAntigravityClientLocked() || s.agyActiveTurns[threadID] != nil {
			s.agyRuntimeMu.Unlock()
			return
		}
		meta, ok = s.agyLoadedSessions[threadID]
		if !ok || meta.pendingWakeupSessionID != sessionID || meta.pendingWakeupUntil.IsZero() {
			s.agyRuntimeMu.Unlock()
			return
		}
		wakeAt = meta.pendingWakeupUntil
		dbPath = meta.pendingWakeupDBPath
		stepIdx = meta.pendingWakeupStepIdx
		hasRemainingNonDaemonBg = false
		for _, byTool := range s.agyDetachedTools {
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
		s.agyRuntimeMu.Unlock()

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
			s.agyRuntimeMu.Lock()
			meta, ok := s.agyLoadedSessions[threadID]
			nextWake := time.Time{}
			if ok && meta.pendingWakeupSessionID == sessionID && !meta.pendingWakeupUntil.IsZero() {
				nextWake = meta.pendingWakeupUntil
			}
			s.agyRuntimeMu.Unlock()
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
	s.agyRuntimeMu.Lock()
	if !s.hasAnyAntigravityClientLocked() {
		s.agyRuntimeMu.Unlock()
		return false
	}
	if len(s.agyActiveTurns) > 0 {
		s.agyRuntimeMu.Unlock()
		return true
	}
	for _, byTool := range s.agyDetachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon {
				s.agyRuntimeMu.Unlock()
				return true
			}
		}
	}
	for tid, meta := range s.agyLoadedSessions {
		if meta.pendingWakeupSessionID == "" {
			continue
		}
		if now.Before(meta.pendingWakeupUntil) {
			s.agyRuntimeMu.Unlock()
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
			s.agyLoadedSessions[tid] = meta
		}
	}
	if len(expired) > 0 {
		s.agyWakeupFlushPending++
	}
	s.agyRuntimeMu.Unlock()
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
	s.agyRuntimeMu.Lock()
	if s.hasAnyAntigravityClientLocked() && (len(s.agyActiveTurns) > 0 || len(s.agyDetachedTools) > 0 || len(s.agyLoadedSessions) > 0) {
		for _, ts := range s.agyActiveTurns {
			if ts != nil {
				addSession(ts.sessionID)
			}
		}
		for _, byTool := range s.agyDetachedTools {
			for _, ref := range byTool {
				if ref != nil && !ref.isDaemon {
					addSession(ref.sessionID)
				}
			}
		}
		for tid, meta := range s.agyLoadedSessions {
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
				s.agyLoadedSessions[tid] = meta
			}
		}
	}
	if len(expired) > 0 {
		s.agyWakeupFlushPending++
	}
	s.agyRuntimeMu.Unlock()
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
		s.agyRuntimeMu.Lock()
		pending := s.agyWakeupFlushPending
		s.agyRuntimeMu.Unlock()
		if pending == 0 {
			break
		}
		runtime.Gosched()
		time.Sleep(50 * time.Microsecond)
	}
	return seen
}

func (s *Service) countActiveTurnsWithAntigravityBackground(seen map[string]struct{}, now time.Time) int {
	return len(s.addAntigravityActiveSessions(seen, now))
}

func (s *Service) hasBackgroundWorkForSession(sessionID string, now time.Time) bool {
	if s.providerBackgroundTaskCount(sessionID) > 0 {
		return true
	}
	return s.hasAntigravityBackgroundWorkForSession(sessionID, now)
}

func (s *Service) backgroundTaskStatesBySession() map[string]sessionBackgroundState {
	var states map[string]sessionBackgroundState
	if provCounts := s.providerBackgroundTaskCountsBySession(); len(provCounts) > 0 {
		states = make(map[string]sessionBackgroundState, len(provCounts))
		for sid, n := range provCounts {
			if n > 0 {
				states[sid] = sessionBackgroundState{count: n}
			}
		}
	}
	s.agyRuntimeMu.Lock()
	defer s.agyRuntimeMu.Unlock()
	if !s.hasAnyAntigravityClientLocked() || (len(s.agyDetachedTools) == 0 && len(s.agyLoadedSessions) == 0) {
		return states
	}
	for _, byTool := range s.agyDetachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID != "" {
				if states == nil {
					states = make(map[string]sessionBackgroundState, len(s.agyDetachedTools))
				}
				st := states[ref.sessionID]
				st.count++
				if ref.stalledSinceMs > 0 && (st.stalledSinceMs == 0 || ref.stalledSinceMs < st.stalledSinceMs) {
					st.stalledSinceMs = ref.stalledSinceMs
				}
				states[ref.sessionID] = st
			}
		}
	}
	now := time.Now()
	for _, meta := range s.agyLoadedSessions {
		if meta.pendingWakeupSessionID != "" && now.Before(meta.pendingWakeupUntil) {
			if states == nil {
				states = make(map[string]sessionBackgroundState, 1)
			}
			st := states[meta.pendingWakeupSessionID]
			st.wakeupPending = true
			states[meta.pendingWakeupSessionID] = st
		}
	}
	return states
}

func (s *Service) backgroundTaskStateForSession(sessionID string) sessionBackgroundState {
	if strings.TrimSpace(sessionID) == "" {
		return sessionBackgroundState{}
	}
	var st sessionBackgroundState
	if provCount := s.providerBackgroundTaskCount(sessionID); provCount > 0 {
		st.count += provCount
	}
	s.agyRuntimeMu.Lock()
	defer s.agyRuntimeMu.Unlock()
	if !s.hasAnyAntigravityClientLocked() || (len(s.agyDetachedTools) == 0 && len(s.agyLoadedSessions) == 0) {
		return st
	}
	for _, byTool := range s.agyDetachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
				st.count++
				if ref.stalledSinceMs > 0 && (st.stalledSinceMs == 0 || ref.stalledSinceMs < st.stalledSinceMs) {
					st.stalledSinceMs = ref.stalledSinceMs
				}
			}
		}
	}
	now := time.Now()
	for _, meta := range s.agyLoadedSessions {
		if meta.pendingWakeupSessionID == sessionID && now.Before(meta.pendingWakeupUntil) {
			st.wakeupPending = true
			break
		}
	}
	return st
}

func (s *Service) overlayAntigravityDetachedToolOutputs(threadID string, turns []HydrateTurn) {
	if strings.TrimSpace(threadID) == "" || len(turns) == 0 {
		return
	}
	s.agyRuntimeMu.Lock()
	byTool := s.agyDetachedTools[threadID]
	if len(byTool) == 0 {
		s.agyRuntimeMu.Unlock()
		return
	}
	liveByTool := make(map[string]TurnItem, len(byTool))
	for id, ref := range byTool {
		if ref != nil && (ref.item.Output != "" || ref.item.Kind == "subagent") {
			liveByTool[id] = cloneTurnItem(ref.item)
		}
	}
	s.agyRuntimeMu.Unlock()
	if len(liveByTool) == 0 {
		return
	}
	for i := range turns {
		for j := range turns[i].Items {
			it := &turns[i].Items[j]
			live, ok := liveByTool[it.ID]
			if !ok {
				continue
			}
			if live.Kind == "subagent" {
				it.Status = live.Status
				it.CompletedAtMs = live.CompletedAtMs
				it.DurationMs = live.DurationMs
				if len(live.Subagents) > 0 {
					it.Subagents = append([]SubagentStateMeta(nil), live.Subagents...)
				}
			}
			if len(live.Output) > len(it.Output) {
				it.Output = live.Output
			}
		}
	}
}

func (ts *agyActiveTurnState) hasOpenForegroundTools() bool {
	if ts == nil {
		return false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.hasOpenForegroundToolsLocked()
}

type agySessionApprovalMemory struct {
	allowCommands bool
	allowEdits    bool
}

func (s *Service) antigravitySessionDataPath(sessionID string) string {
	if strings.TrimSpace(s.stateDir) == "" || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "antigravity_sessions", cleanKey+".json")
}

func (s *Service) loadRawAntigravitySessionData(sessionID string) persistedAntigravitySessionData {
	p := s.antigravitySessionDataPath(sessionID)
	if p == "" {
		s.agyHistMu.Lock()
		mem := s.agyMemHistory[sessionID]
		s.agyHistMu.Unlock()
		return cloneAntigravitySessionData(mem)
	}
	info, statErr := os.Stat(p)
	s.agyHistMu.Lock()
	genBefore := s.agyHistSaveGen
	if statErr == nil {
		stamp := sessionDiskFileStamp{modTimeUnixNano: info.ModTime().UnixNano(), size: info.Size()}
		if cur, ok := s.agyMemHistoryStamp[sessionID]; ok && cur == stamp {
			if mem, hasMem := s.agyMemHistory[sessionID]; hasMem {
				s.agyHistMu.Unlock()
				return cloneAntigravitySessionData(mem)
			}
		}
	} else if mem, hasMem := s.agyMemHistory[sessionID]; hasMem {
		s.agyHistMu.Unlock()
		return cloneAntigravitySessionData(mem)
	}
	s.agyHistMu.Unlock()
	if statErr != nil {
		return persistedAntigravitySessionData{SessionID: sessionID}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		s.agyHistMu.Lock()
		mem := s.agyMemHistory[sessionID]
		s.agyHistMu.Unlock()
		return cloneAntigravitySessionData(mem)
	}
	var doc persistedAntigravitySessionData
	if json.Unmarshal(raw, &doc) != nil {
		return persistedAntigravitySessionData{SessionID: sessionID}
	}
	stamp := sessionDiskFileStamp{modTimeUnixNano: info.ModTime().UnixNano(), size: info.Size()}
	s.agyHistMu.Lock()
	if s.agyHistSaveGen == genBefore {
		if s.agyMemHistory == nil {
			s.agyMemHistory = make(map[string]persistedAntigravitySessionData)
		}
		if s.agyMemHistoryStamp == nil {
			s.agyMemHistoryStamp = make(map[string]sessionDiskFileStamp)
		}
		if len(s.agyMemHistory) >= maxCachedSessionDiskHistories {
			if _, exists := s.agyMemHistory[sessionID]; !exists {
				for k := range s.agyMemHistory {
					delete(s.agyMemHistory, k)
					delete(s.agyMemHistoryStamp, k)
					break
				}
			}
		}
		s.agyMemHistory[sessionID] = cloneAntigravitySessionData(doc)
		s.agyMemHistoryStamp[sessionID] = stamp
	}
	s.agyHistMu.Unlock()
	return doc
}

func (s *Service) loadAntigravitySessionData(sessionID string) persistedAntigravitySessionData {
	doc := s.loadRawAntigravitySessionData(sessionID)
	if deduped, changed := dedupeAntigravityTranscriptShadowTurns(doc.Turns, doc.ThreadID); changed {
		doc.Turns = deduped
	}
	sanitizeAntigravityTurnsControlComments(doc.Turns)
	return doc
}

func (s *Service) saveAntigravitySessionData(sessionID string, doc persistedAntigravitySessionData) {
	doc.SessionID = sessionID
	s.agyHistMu.Lock()
	defer s.agyHistMu.Unlock()
	s.agyHistSaveGen++
	if s.agyMemHistory == nil {
		s.agyMemHistory = make(map[string]persistedAntigravitySessionData)
	}
	p := s.antigravitySessionDataPath(sessionID)
	if p != "" && len(s.agyMemHistory) >= maxCachedSessionDiskHistories {
		if _, exists := s.agyMemHistory[sessionID]; !exists {
			for k := range s.agyMemHistory {
				delete(s.agyMemHistory, k)
				delete(s.agyMemHistoryStamp, k)
				break
			}
		}
	}
	s.agyMemHistory[sessionID] = cloneAntigravitySessionData(doc)
	if p == "" {
		return
	}
	if raw, err := json.Marshal(doc); err == nil {
		if writeAtomicSecretFile(p, raw) == nil {
			if info, statErr := os.Stat(p); statErr == nil {
				if s.agyMemHistoryStamp == nil {
					s.agyMemHistoryStamp = make(map[string]sessionDiskFileStamp)
				}
				s.agyMemHistoryStamp[sessionID] = sessionDiskFileStamp{
					modTimeUnixNano: info.ModTime().UnixNano(),
					size:            info.Size(),
				}
				return
			}
		}
	}
	delete(s.agyMemHistoryStamp, sessionID)
}

func (s *Service) cleanupAntigravitySessionRuntime(ctx context.Context, sessionID, threadID string) {
	var cancels []context.CancelFunc
	s.agyRuntimeMu.Lock()
	if sessionID != "" {
		delete(s.agySessionApprovals, sessionID)
	}
	var curClient *agyACPClient
	if threadID != "" {
		curClient = s.antigravityClientForThreadLocked(threadID)
		if ts := s.agyActiveTurns[threadID]; ts != nil {
			ts.cancelRequested.Store(true)
			if ts.cancelPrompt != nil {
				cancels = append(cancels, ts.cancelPrompt)
			}
			delete(s.agyActiveTurns, threadID)
		}
		delete(s.agyLoadedSessions, threadID)
		for _, ref := range s.agyDetachedTools[threadID] {
			if ref != nil && ref.tailCancel != nil {
				cancels = append(cancels, ref.tailCancel)
			}
		}
		delete(s.agyDetachedTools, threadID)
	}
	s.agyRuntimeMu.Unlock()
	s.checkpointBackgroundWork(false)
	for _, cancel := range cancels {
		cancel()
	}

	if curClient != nil && threadID != "" {
		if ctx == nil {
			ctx = context.Background()
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = curClient.SessionClose(rpcCtx, threadID)
		cancel()
	}
}

func (s *Service) deleteAntigravitySessionHistory(sess Session) {
	s.agyHistMu.Lock()
	s.agyHistSaveGen++
	delete(s.agyMemHistory, sess.ID)
	delete(s.agyMemHistoryStamp, sess.ID)
	p := s.antigravitySessionDataPath(sess.ID)
	if p != "" {
		_ = os.Remove(p)
	}
	s.agyHistMu.Unlock()

	s.cleanupAntigravitySessionRuntime(context.Background(), sess.ID, sess.ActiveNativeThreadID())
}

func cloneAntigravitySessionData(in persistedAntigravitySessionData) persistedAntigravitySessionData {
	out := persistedAntigravitySessionData{
		SessionID:          in.SessionID,
		ThreadID:           in.ThreadID,
		ExternalAppDataDir: in.ExternalAppDataDir,
		TokenUsage:         cloneTokenUsage(in.TokenUsage),
		TurnDiff:           in.TurnDiff,
	}
	if len(in.Turns) > 0 {
		out.Turns = make([]HydrateTurn, len(in.Turns))
		for i, t := range in.Turns {
			out.Turns[i] = cloneTurnForBudget(t)
		}
	}
	return out
}

func (s *Service) antigravitySessionMediaDir(sessionID string) string {
	if strings.TrimSpace(s.stateDir) == "" || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "pasted-images", cleanKey)
}

func (s *Service) ensureAntigravityClient(ctx context.Context, projectRoot string) (*agyACPClient, error) {
	return s.ensureAntigravityClientForMode(ctx, projectRoot, true)
}

func (s *Service) ensureAntigravityClientForMode(ctx context.Context, projectRoot string, wantSkipPermissions bool) (*agyACPClient, error) {
	wantDir := strings.TrimSpace(projectRoot)
	binVer := ""
	if s.agyConnFactory == nil {
		binVer = s.AntigravityBinaryStatus(ctx).InstalledVersion
	}

	resolveSlotLocked := func() (useSkipPerms bool, slot **agyACPClient) {
		useSkipPerms = wantSkipPermissions && !s.agySkipPermsUnsupported && antigravitySupportsSkipPermissions(binVer)
		if useSkipPerms {
			return true, &s.agyClient
		}
		return false, &s.agyRestrictedClient
	}

	s.agyRuntimeMu.Lock()
	if s.closed {
		s.agyRuntimeMu.Unlock()
		return nil, errors.New("service closed")
	}
	_, slotPtr := resolveSlotLocked()
	if cur := *slotPtr; cur != nil {
		if wantDir == "" || filepath.Clean(cur.spec.Dir) == filepath.Clean(wantDir) || s.antigravityClientHasWorkLocked(cur, time.Now()) {
			s.agyRuntimeMu.Unlock()
			return cur, nil
		}
	}
	s.agyRuntimeMu.Unlock()

	// Serialize client startup under agySpawnMu so concurrent callers share one child process per permission class.
	s.agySpawnMu.Lock()
	defer s.agySpawnMu.Unlock()

	// Reconcile any expired pending-wakeup grace windows against the conversation DB before
	// deciding whether it is safe to recycle an existing client for a different workspace.
	bgBusy := s.hasAntigravityBackgroundWork(time.Now())

	var staleClient *agyACPClient
	s.agyRuntimeMu.Lock()
	if s.closed {
		s.agyRuntimeMu.Unlock()
		return nil, errors.New("service closed")
	}
	useSkipPerms, slotPtr := resolveSlotLocked()
	if cur := *slotPtr; cur != nil {
		if wantDir == "" || filepath.Clean(cur.spec.Dir) == filepath.Clean(wantDir) || bgBusy || s.antigravityClientHasWorkLocked(cur, time.Now()) {
			s.agyRuntimeMu.Unlock()
			return cur, nil
		}
		staleClient = cur
		*slotPtr = nil
		for tid, meta := range s.agyLoadedSessions {
			if meta.client == cur || meta.client == nil {
				delete(s.agyLoadedSessions, tid)
			}
		}
	}
	authCfg := s.agyAuth
	acct := s.computeAntigravityAccountLocked()
	s.agyRuntimeMu.Unlock()

	if staleClient != nil {
		_ = staleClient.Close()
	}

	if issue := antigravityAuthConfigIssue(authCfg); issue != "" {
		return nil, errors.New(issue)
	}
	if !acct.SignedIn {
		return nil, errors.New("Antigravity authentication required. Sign in to Google Antigravity first.")
	}

	spawnWithSkipPerms := func(skipPerms bool) (*agyACPClient, error) {
		var (
			exePath string
			baseEnv []string
			release func()
			err     error
		)
		if s.agyConnFactory != nil {
			exePath = "agy"
			baseEnv, _ = s.buildBaseEnvironment(ctx)
			release = func() {}
		} else {
			exePath, baseEnv, release, err = s.AcquireAntigravityBinary(ctx)
			if err != nil {
				return nil, err
			}
		}

		spec, cleanupTmp, err := s.prepareAntigravitySpawnSpec(exePath, baseEnv, authCfg, wantDir, skipPerms)
		if err != nil {
			release()
			return nil, err
		}
		s.configureAntigravityResourceHook(&spec)
		var releaseOnce sync.Once
		releaseAll := func() {
			releaseOnce.Do(func() {
				if cleanupTmp != nil {
					cleanupTmp()
				}
				if release != nil {
					release()
				}
			})
		}

		var spawned *agyACPClient
		client, err := startAntigravityACPClient(ctx, agyACPClientOptions{
			Spec:            spec,
			ResourceEvent:   s.resourceEvent,
			ClientVersion:   s.version,
			RuntimeVersion:  binVer,
			ClientFileReads: true,
			ReleaseLease:    releaseAll,
			ConnFactory:     s.agyConnFactory,
			OnSessionUpdate: s.handleAntigravitySessionUpdate,
			OnPermission:    s.handleAntigravityPermissionRequest,
			OnElicitation:   s.handleAntigravityElicitationRequest,
			OnReadTextFile:  s.handleAntigravityReadTextFile,
			OnDisconnected: func(discErr error) {
				s.procMu.Lock()
				isClosed := s.closed
				s.procMu.Unlock()
				var abortOutOfTurn []*agyActiveTurnState
				var detachedThreads []string
				s.agyRuntimeMu.Lock()
				if s.agyClient == spawned || s.agyRestrictedClient == spawned {
					abortOutOfTurn, detachedThreads = s.detachAntigravityClientLocked(spawned)
					if discErr != nil && !isClosed {
						s.agyLastErr = discErr.Error()
					}
				}
				s.agyRuntimeMu.Unlock()
				for _, ts := range abortOutOfTurn {
					ts.requestOutOfTurnFinish("disconnected")
				}
				for _, tid := range detachedThreads {
					s.settleAntigravityDetachedTools(tid, "failed")
				}
				if !isClosed {
					s.checkpointBackgroundWork(false)
					s.maybeBroadcastAntigravityStatus(context.Background())
				}
			},
		})
		if err != nil {
			return nil, err
		}
		spawned = client
		return client, nil
	}

	client, err := spawnWithSkipPerms(useSkipPerms)
	if err != nil && useSkipPerms && isAntigravityUnsupportedSkipPermissionsErr(err) {
		s.agyRuntimeMu.Lock()
		s.agySkipPermsUnsupported = true
		existingRestricted := s.agyRestrictedClient
		s.agyRuntimeMu.Unlock()
		if existingRestricted != nil {
			return existingRestricted, nil
		}
		useSkipPerms = false
		client, err = spawnWithSkipPerms(false)
	}
	if err != nil {
		s.agyRuntimeMu.Lock()
		s.agyLastErr = err.Error()
		s.agyRuntimeMu.Unlock()
		return nil, err
	}

	authCtx, authCancel := context.WithTimeout(ctx, 20*time.Second)
	authRes, authErr := client.AuthenticateWithInfo(authCtx, authCfg.Method)
	authCancel()
	if authErr != nil {
		_ = client.Close()
		var cacheToRemove string
		s.agyRuntimeMu.Lock()
		s.agyLastErr = authErr.Error()
		if isAntigravityAuthRequiredError(authErr) {
			cacheToRemove = s.clearAntigravityAccountMetadataLocked()
		}
		s.agyRuntimeMu.Unlock()
		if cacheToRemove != "" {
			_ = os.Remove(cacheToRemove)
		}
		s.maybeBroadcastAntigravityStatus(context.Background())
		return nil, authErr
	}

	s.agyRuntimeMu.Lock()
	if s.closed {
		s.agyRuntimeMu.Unlock()
		_ = client.Close()
		return nil, errors.New("service closed")
	}
	if useSkipPerms {
		s.agyClient = client
	} else {
		s.agyRestrictedClient = client
	}
	s.agyLastErr = ""
	s.agyAuthSignedInMem = true
	authChanged := false
	if !s.agyAuth.SignedIn || s.agyAuth.ExplicitLoggedOut {
		s.agyAuth.SignedIn = true
		s.agyAuth.ExplicitLoggedOut = false
		authChanged = true
	}
	if tierName := authRes.TierName(); tierName != "" && strings.TrimSpace(s.agyAuth.AccountLabel) == "" {
		s.agyAuth.AccountLabel = tierName
		authChanged = true
	}
	if authChanged {
		_ = s.saveAntigravityAuthLocked()
	}
	s.agyRuntimeMu.Unlock()

	s.maybeBroadcastAntigravityStatus(ctx)
	return client, nil
}

func isSafeAntigravityThreadID(threadID string) bool {
	tid := strings.TrimSpace(threadID)
	return tid != "" && !strings.ContainsAny(tid, `/\`) && !strings.Contains(tid, "..")
}

func (s *Service) recycleAntigravityClientIf(target *agyACPClient) {
	if target == nil {
		return
	}
	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var matched bool
	s.agyRuntimeMu.Lock()
	if s.agyClient == target || s.agyRestrictedClient == target {
		matched = true
		abortOutOfTurn, detachedThreads = s.detachAntigravityClientLocked(target)
	}
	s.agyRuntimeMu.Unlock()
	if !matched {
		return
	}
	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		s.settleAntigravityDetachedTools(tid, "failed")
	}
	s.checkpointBackgroundWork(false)
	go func() { _ = target.Close() }()
}

func (s *Service) recycleAntigravityClient() {
	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var clients []*agyACPClient
	s.agyRuntimeMu.Lock()
	if s.agyClient != nil {
		clients = append(clients, s.agyClient)
		s.agyClient = nil
	}
	if s.agyRestrictedClient != nil {
		clients = append(clients, s.agyRestrictedClient)
		s.agyRestrictedClient = nil
	}
	s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	for _, ts := range s.agyActiveTurns {
		if ts != nil && ts.isOutOfTurn {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for tid := range s.agyDetachedTools {
		detachedThreads = append(detachedThreads, tid)
	}
	s.agyRuntimeMu.Unlock()
	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		s.settleAntigravityDetachedTools(tid, "failed")
	}
	s.checkpointBackgroundWork(false)
	for _, cur := range clients {
		go func(c *agyACPClient) { _ = c.Close() }(cur)
	}
}

func (s *Service) closeAntigravityRuntime() {
	s.cancelActiveAntigravityLoginFlow(false)
	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var clients []*agyACPClient
	s.agyRuntimeMu.Lock()
	if s.agyClient != nil {
		clients = append(clients, s.agyClient)
		s.agyClient = nil
	}
	if s.agyRestrictedClient != nil {
		clients = append(clients, s.agyRestrictedClient)
		s.agyRestrictedClient = nil
	}
	s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	for _, ts := range s.agyActiveTurns {
		if ts != nil && ts.isOutOfTurn {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for tid := range s.agyDetachedTools {
		detachedThreads = append(detachedThreads, tid)
	}
	s.agyRuntimeMu.Unlock()
	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		s.settleAntigravityDetachedTools(tid, "failed")
	}
	for _, cur := range clients {
		_ = cur.Close()
	}
}

func initResultAgentVersion(initRes agyInitResult, runtimeVer string) string {
	infoVer := ""
	if initRes.Info != nil {
		infoVer = initRes.Info.Version
	}
	return normalizeAntigravityVersionString(firstNonEmptyString(initRes.AgentInfo.Version, infoVer, runtimeVer))
}

// antigravityAppendsSystemPrompt matches T3 Code AntigravityAcpSupport.appendsSystemPrompt:
// only emit `_meta.antigravity.systemPrompt.append` on 1.4.5 or when `initialize` explicitly advertises it.
func antigravityAppendsSystemPrompt(initRes agyInitResult, runtimeVer string) bool {
	if initResultAgentVersion(initRes, runtimeVer) == "1.4.5" {
		return true
	}
	if initRes.AgentCapabilities.Meta == nil {
		return false
	}
	agyMeta, ok := initRes.AgentCapabilities.Meta["antigravity"].(map[string]any)
	if !ok {
		return false
	}
	sysPrompt, ok := agyMeta["systemPrompt"].(map[string]any)
	if !ok {
		return false
	}
	flag, _ := sysPrompt["append"].(bool)
	return flag
}

func buildAntigravitySessionMeta(initRes agyInitResult, runtimeVer string, sess Session, stateDir, rootPath string) map[string]any {
	agyMeta := map[string]any{}
	normVer := initResultAgentVersion(initRes, runtimeVer)
	if normVer != "" && compareSemverStrings(normVer, "1.4.2") >= 0 && compareSemverStrings(normVer, "1.4.5") <= 0 {
		agyMeta["disabledTools"] = []string{"run_workflow"}
	}
	if sess.IsCreation() && antigravityAppendsSystemPrompt(initRes, runtimeVer) {
		instr := strings.TrimSpace(BuildCreationDeveloperInstructions(stateDir, rootPath, os.Getenv("KONG_CREATION_HELPERS_DIR")))
		if instr != "" {
			agyMeta["systemPrompt"] = map[string]any{"append": instr}
		}
	}
	if len(agyMeta) == 0 {
		return nil
	}
	return map[string]any{"antigravity": agyMeta}
}

func canonicalizeAntigravityClientReadPath(targetPath string) (string, error) {
	cleaned := filepath.Clean(targetPath)
	cur := cleaned
	var suffix []string
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", &agyRPCError{Code: -32602, Message: "Dangling symlink cannot be resolved"}
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", &agyRPCError{Code: -32602, Message: "Cannot resolve target path"}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", &agyRPCError{Code: -32602, Message: "Cannot resolve target path"}
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

func isWithinCanonicalRoot(canonTarget, canonRoot string) bool {
	if canonTarget == "" || canonRoot == "" {
		return false
	}
	rel, err := filepath.Rel(canonRoot, canonTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func sliceAntigravityReadLines(text string, line *int, limit *int) string {
	if line == nil && limit == nil {
		return text
	}
	lines := strings.Split(text, "\n")
	start := 0
	if line != nil && *line > 1 {
		start = *line - 1
	}
	if start >= len(lines) {
		return ""
	}
	end := len(lines)
	if limit != nil {
		if *limit <= 0 {
			return ""
		}
		if start+*limit < end {
			end = start + *limit
		}
	}
	return strings.Join(lines[start:end], "\n")
}

func (s *Service) handleAntigravityReadTextFile(_ context.Context, req agyReadTextFileRequest) (agyReadTextFileResponse, error) {
	rawPath := strings.TrimSpace(req.Path)
	if rawPath == "" || !filepath.IsAbs(rawPath) {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Path must be absolute"}
	}
	if req.Line != nil && *req.Line < 1 {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "line must be >= 1"}
	}
	if req.Limit != nil && *req.Limit < 0 {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "limit must be >= 0"}
	}

	threadID := strings.TrimSpace(req.SessionID)
	s.agyRuntimeMu.Lock()
	activeTurn := s.agyActiveTurns[threadID]
	var fallbackDir string
	if c := s.antigravityClientForThreadLocked(threadID); c != nil && c.spec.Dir != "" && c.spec.Dir != c.spec.ProfileDir {
		fallbackDir = c.spec.Dir
	}
	s.agyRuntimeMu.Unlock()

	var roots []string
	var kongSessionID string
	if activeTurn != nil {
		kongSessionID = activeTurn.sessionID
		if strings.TrimSpace(activeTurn.projectRoot) != "" {
			roots = append(roots, activeTurn.projectRoot)
		}
	}
	if len(roots) == 0 && threadID != "" {
		snap := s.store.Snapshot()
		for _, sess := range snap.Sessions {
			if sess.ActiveNativeThreadID() == threadID {
				kongSessionID = sess.ID
				for _, proj := range snap.Projects {
					if proj.ID == sess.ProjectID && strings.TrimSpace(proj.RootPath) != "" {
						roots = append(roots, proj.RootPath)
						break
					}
				}
				break
			}
		}
	}
	if len(roots) == 0 && fallbackDir != "" {
		roots = append(roots, fallbackDir)
	}
	if mediaDir := s.antigravitySessionMediaDir(kongSessionID); mediaDir != "" {
		roots = append(roots, mediaDir)
	}
	if len(roots) == 0 {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Path is outside the session workspace"}
	}

	canonTarget, err := canonicalizeAntigravityClientReadPath(rawPath)
	if err != nil {
		return agyReadTextFileResponse{}, err
	}
	allowed := false
	for _, r := range roots {
		canonRoot, rErr := canonicalizeAntigravityClientReadPath(r)
		if rErr == nil && isWithinCanonicalRoot(canonTarget, canonRoot) {
			allowed = true
			break
		}
	}
	if !allowed {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Path is outside the session workspace"}
	}

	info, statErr := os.Stat(canonTarget)
	if statErr != nil {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		if errors.Is(statErr, os.ErrNotExist) {
			return agyReadTextFileResponse{}, &agyRPCError{Code: -32002, Message: "File not found"}
		}
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: statErr.Error()}
	}
	if !info.Mode().IsRegular() {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Path is not a regular file"}
	}
	if info.Size() > agyMaxClientReadBytes {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "File exceeds maximum readable size (8 MiB)"}
	}

	f, openErr := os.Open(canonTarget)
	if openErr != nil {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		if errors.Is(openErr, os.ErrNotExist) {
			return agyReadTextFileResponse{}, &agyRPCError{Code: -32002, Message: "File not found"}
		}
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: openErr.Error()}
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, agyMaxClientReadBytes+1))
	_ = f.Close()
	if readErr != nil {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: readErr.Error()}
	}
	if int64(len(raw)) > agyMaxClientReadBytes {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "File exceeds maximum readable size (8 MiB)"}
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		s.recordAntigravityClientReadRefused(activeTurn, rawPath, canonTarget)
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Binary or non-UTF-8 file cannot be read as text"}
	}

	if activeTurn != nil {
		activeTurn.touchActivity()
		cleanRaw := filepath.Clean(rawPath)
		cleanCanon := filepath.Clean(canonTarget)

		var completedItem *TurnItem
		activeTurn.mu.Lock()
		matchedIdx := -1
		for i, open := range activeTurn.openClientReads {
			if open.cleanPath == cleanRaw || open.cleanPath == cleanCanon {
				matchedIdx = i
				break
			}
		}
		if matchedIdx >= 0 {
			matched := activeTurn.openClientReads[matchedIdx]
			activeTurn.openClientReads = append(activeTurn.openClientReads[:matchedIdx], activeTurn.openClientReads[matchedIdx+1:]...)
			if activeTurn.repairedClientReadIDs == nil {
				activeTurn.repairedClientReadIDs = make(map[string]bool)
			}
			activeTurn.repairedClientReadIDs[matched.toolCallID] = true
			if idx, ok := activeTurn.toolIdxByID[matched.toolCallID]; ok && idx >= 0 && idx < len(activeTurn.items) {
				it := &activeTurn.items[idx]
				if it.Status != "completed" {
					it.Status = "completed"
					if it.DurationMs <= 0 {
						it.DurationMs = s.takeThoughtDurationMs(activeTurn.sessionID, activeTurn.turnID, it.ID)
					}
					cp := cloneTurnItem(*it)
					completedItem = &cp
				}
			}
		} else {
			if activeTurn.servedReadPaths == nil {
				activeTurn.servedReadPaths = make(map[string]int)
			}
			activeTurn.servedReadPaths[cleanRaw]++
			if cleanCanon != cleanRaw {
				activeTurn.servedReadPaths[cleanCanon]++
			}
		}
		activeTurn.mu.Unlock()

		if completedItem != nil {
			cp := cloneTurnItem(*completedItem)
			s.emitEvent(SessionEvent{
				Type:       "item_completed",
				SessionID:  activeTurn.sessionID,
				ThreadID:   activeTurn.threadID,
				TurnID:     activeTurn.turnID,
				ItemID:     cp.ID,
				Status:     cp.Kind,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
			s.observeStep(context.Background(), activeTurn.sessionID, StepEvent{
				TurnID:   activeTurn.turnID,
				ItemID:   cp.ID,
				Kind:     StepKindToolCall,
				ToolName: firstNonEmptyString(cp.ToolName, cp.Kind),
				Output:   cp.Output,
			})
		}
	}

	return agyReadTextFileResponse{
		Content: sliceAntigravityReadLines(string(raw), req.Line, req.Limit),
	}, nil
}

func (s *Service) maybeStageImportedAntigravityDB(acpDir string, sess Session) {
	threadID := sess.ActiveNativeThreadID()
	if acpDir == "" || !isSafeAntigravityThreadID(threadID) {
		return
	}
	dstDB := filepath.Join(acpDir, "conversations", threadID+".db")
	if _, err := os.Stat(dstDB); err == nil {
		return
	}
	hist := s.loadAntigravitySessionData(sess.ID)
	srcDir := strings.TrimSpace(hist.ExternalAppDataDir)
	if srcDir == "" {
		return
	}
	srcDB := filepath.Join(srcDir, "conversations", threadID+".db")
	if _, err := os.Stat(srcDB); err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(dstDB), 0700)
	copyFileAtomic600(srcDB, dstDB)
	if _, err := os.Stat(srcDB + "-wal"); err == nil {
		copyFileAtomic600(srcDB+"-wal", dstDB+"-wal")
	}
	srcMeta := filepath.Join(srcDir, "conversations", threadID+".meta")
	dstMeta := filepath.Join(acpDir, "conversations", threadID+".meta")
	if _, err := os.Stat(srcMeta); err == nil {
		copyFileAtomic600(srcMeta, dstMeta)
	}
}

func copyFileAtomic600(src, dst string) {
	in, err := os.Open(src)
	if err != nil {
		return
	}
	defer in.Close()
	raw, err := io.ReadAll(io.LimitReader(in, 128*1024*1024))
	if err != nil {
		return
	}
	_ = writeAtomicSecretFile(dst, raw)
}

func isNativeSlashCommandPrompt(prompt string) bool {
	return strings.HasPrefix(strings.TrimLeft(prompt, " \t\r\n"), "/")
}

var (
	// defaultAntigravitySlashCommands lists high-impact Antigravity built-in slash
	// commands that must never trigger accidentally from Kong-injected context
	// (handoff bundles, portable history, diffs, or scheduler instructions) even
	// before available_commands_update arrives.
	defaultAntigravitySlashCommands = []string{
		"goal", "compact", "schedule", "browser", "plan",
		"grill-me", "teamwork", "learn", "boost", "swarm",
	}

	// kongReservedAntigravitySlashCommands lists cross-engine commands owned by
	// Kong itself. Mentioning them mid-sentence in a normal (non-slash) user
	// prompt must not hijack the turn into Antigravity's native command loops
	// (e.g., Antigravity's hidden /goal loop that emits <!-- GOAL_COMPLETE -->).
	kongReservedAntigravitySlashCommands = []string{
		"goal", "swarm", "compact",
	}
)

func (s *Service) antigravityKnownSlashCommands() []string {
	s.agyRuntimeMu.Lock()
	advertised := append([]string(nil), s.agySlashCommands...)
	s.agyRuntimeMu.Unlock()

	seen := make(map[string]struct{}, len(defaultAntigravitySlashCommands)+len(advertised))
	out := make([]string, 0, len(defaultAntigravitySlashCommands)+len(advertised))
	add := func(raw string) {
		name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, cmd := range defaultAntigravitySlashCommands {
		add(cmd)
	}
	for _, cmd := range advertised {
		add(cmd)
	}
	return out
}

func isAntigravitySlashPrecedingIdentOrPathByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '.' || b == '-' || b == '/' || b == ':'
}

func isAntigravitySlashCmdChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '-'
}

// neutralizeAntigravitySlashCommands inserts a zero-width space between '/' and
// any standalone matching command name so Antigravity's ACP prompt scanner does
// not hydrate accidental slash-command items out of handoff bundles, diffs,
// instructions, or normal prose. File paths, URLs, and hyphenated/dotted path
// segments (such as /scratch/goal-render or /goal.go) are left untouched.
func neutralizeAntigravitySlashCommands(text string, commands []string) string {
	if len(commands) == 0 || !strings.Contains(text, "/") {
		return text
	}
	cmdSet := make(map[string]struct{}, len(commands))
	for _, raw := range commands {
		name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
		if name != "" {
			cmdSet[name] = struct{}{}
		}
	}
	if len(cmdSet) == 0 {
		return text
	}

	var b strings.Builder
	lastCopied := 0
	for i := 0; i < len(text); i++ {
		if text[i] != '/' {
			continue
		}
		if i > 0 && isAntigravitySlashPrecedingIdentOrPathByte(text[i-1]) {
			continue
		}
		end := i + 1
		for end < len(text) && isAntigravitySlashCmdChar(text[end]) {
			end++
		}
		if end == i+1 {
			continue
		}
		if end < len(text) && (text[end] == '/' || text[end] == '.') {
			continue
		}
		tok := strings.ToLower(text[i+1 : end])
		if _, ok := cmdSet[tok]; !ok {
			continue
		}
		if lastCopied == 0 && b.Len() == 0 {
			b.Grow(len(text) + 16)
		}
		b.WriteString(text[lastCopied : i+1])
		b.WriteString(antigravitySlashNeutralizer)
		lastCopied = i + 1
	}
	if b.Len() == 0 {
		return text
	}
	b.WriteString(text[lastCopied:])
	return b.String()
}

func isAntigravityControlCommentPayload(inner string) bool {
	upper := strings.ToUpper(strings.TrimSpace(inner))
	return upper == "GOAL_COMPLETE" || upper == "GOAL_CANCELLED"
}

func parseMarkdownFenceOpen(line string) (byte, int) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0
	}
	ch := line[i]
	count := 0
	for i < len(line) && line[i] == ch {
		count++
		i++
	}
	if count < 3 {
		return 0, 0
	}
	if ch == '`' && strings.IndexByte(line[i:], '`') >= 0 {
		return 0, 0
	}
	return ch, count
}

func isMarkdownFenceClose(line string, fenceChar byte, fenceLen int) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	count := 0
	for i < len(line) && line[i] == fenceChar {
		count++
		i++
	}
	if count < fenceLen {
		return false
	}
	return strings.Trim(line[i:], " \t") == ""
}

// stripAntigravityControlComments removes Antigravity native /goal HTML control
// markers (<!-- GOAL_COMPLETE --> and <!-- GOAL_CANCELLED -->) outside fenced
// code blocks and inline code spans so they never leak into assistant messages,
// clipboard copies, or persisted session history.
func stripAntigravityControlComments(text string) string {
	if !strings.Contains(text, "<!--") {
		return text
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	changed := false

	var fenceChar byte
	fenceLen := 0
	inCodeTicks := 0

	for _, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		if fenceLen > 0 {
			out = append(out, rawLine)
			if isMarkdownFenceClose(line, fenceChar, fenceLen) {
				fenceLen = 0
				fenceChar = 0
			}
			continue
		}
		if fc, fl := parseMarkdownFenceOpen(line); fl > 0 {
			fenceChar, fenceLen = fc, fl
			inCodeTicks = 0
			out = append(out, rawLine)
			continue
		}
		if strings.TrimSpace(line) == "" {
			inCodeTicks = 0
			out = append(out, rawLine)
			continue
		}

		cleaned, lineChanged := stripAntigravityControlCommentsInLine(line, &inCodeTicks)
		if !lineChanged {
			out = append(out, rawLine)
			continue
		}
		changed = true
		if strings.TrimSpace(cleaned) == "" {
			// Drop lines that contained only control comment markers.
			continue
		}
		cleaned = strings.TrimRight(cleaned, " \t")
		if strings.HasSuffix(rawLine, "\r") {
			cleaned += "\r"
		}
		out = append(out, cleaned)
	}
	if !changed {
		return text
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

func stripAntigravityControlCommentsInLine(line string, inCodeTicks *int) (string, bool) {
	if !strings.Contains(line, "<!--") {
		// Advance inline code tick state even when no comment appears on this line.
		for i := 0; i < len(line); {
			if line[i] == '`' {
				run := 0
				for i+run < len(line) && line[i+run] == '`' {
					run++
				}
				if *inCodeTicks == 0 {
					*inCodeTicks = run
				} else if run == *inCodeTicks {
					*inCodeTicks = 0
				}
				i += run
				continue
			}
			i++
		}
		return line, false
	}

	var b strings.Builder
	lastCopied := 0
	changed := false

	for i := 0; i < len(line); {
		if line[i] == '`' {
			run := 0
			for i+run < len(line) && line[i+run] == '`' {
				run++
			}
			if *inCodeTicks == 0 {
				*inCodeTicks = run
			} else if run == *inCodeTicks {
				*inCodeTicks = 0
			}
			i += run
			continue
		}
		if *inCodeTicks == 0 && strings.HasPrefix(line[i:], "<!--") {
			endRel := strings.Index(line[i+4:], "-->")
			if endRel >= 0 && isAntigravityControlCommentPayload(line[i+4:i+4+endRel]) {
				if !changed {
					b.Grow(len(line))
					changed = true
				}
				b.WriteString(line[lastCopied:i])
				i = i + 4 + endRel + 3
				lastCopied = i
				continue
			}
		}
		i++
	}
	if !changed {
		return line, false
	}
	b.WriteString(line[lastCopied:])
	return b.String(), true
}

func sanitizeAntigravityTurnsControlComments(turns []HydrateTurn) {
	for ti := range turns {
		for ii := range turns[ti].Items {
			if turns[ti].Items[ii].Kind == "assistant" {
				turns[ti].Items[ii].Text = stripAntigravityControlComments(turns[ti].Items[ii].Text)
			}
		}
	}
}

func singleLineInstructionValue(v string) string {
	return strings.Join(strings.Fields(v), " ")
}

// buildAntigravityRuntimeInstructions mirrors T3 Code runtimeInstructions.ts:
// emitted as a separate trailing text block on first turn, model/effort changes, or after compaction.
func buildAntigravityRuntimeInstructions(modelSlug, modelName, reasoningEffort string) string {
	model := singleLineInstructionValue(modelSlug)
	name := singleLineInstructionValue(modelName)
	effort := singleLineInstructionValue(reasoningEffort)
	modelLabel := model
	if name != "" && name != model {
		if model != "" {
			modelLabel = fmt.Sprintf("%s (model slug: %s)", name, model)
		} else {
			modelLabel = name
		}
	}
	modelInfo := ""
	if modelLabel != "" && !strings.EqualFold(model, "auto") && !strings.EqualFold(model, "default") {
		modelInfo = ", as " + modelLabel
	}
	effortInfo := ""
	if effort != "" {
		effortInfo = " with " + effort + " reasoning effort"
	}
	return fmt.Sprintf(
		"<runtime_info>In case you're asked: you are running in Kong through the Antigravity harness%s%s. No need to mention this otherwise. You can embed images, video, and audio using Markdown image syntax with absolute file paths (wrap paths containing spaces in <...>). Link every other file you cite or produce by its absolute path, as in [http.ts:42](/abs/path/http.ts:42), so the user can open it in Kong.</runtime_info>",
		modelInfo,
		effortInfo,
	)
}

// wrapAntigravityPromptWithInstructions mirrors T3 Code t3AcpPromptWithInstructions:
// skips native `/` slash commands, deduplicates base mode/profile state unless compacted,
// places per-turn scheduler/orchestration instructions inside `<kong_instructions>` (and any
// cross-agent `<kong_handoff_bundle>` outside `<user_request>`), and keeps `<user_request>` clean.
func wrapAntigravityPromptWithInstructions(
	prompt string,
	curState agyPromptInstructionState,
	prevState *agyPromptInstructionState,
	compacted bool,
	creationFallbackText string,
	turnInstructions ...string,
) (string, bool) {
	if isNativeSlashCommandPrompt(prompt) {
		return prompt, false
	}
	baseChanged := compacted || prevState == nil || *prevState != curState
	var extraSections []string
	for _, raw := range turnInstructions {
		if trimmed := strings.TrimSpace(raw); trimmed != "" && !slices.Contains(extraSections, trimmed) {
			extraSections = append(extraSections, trimmed)
		}
	}
	if !baseChanged && len(extraSections) == 0 {
		return prompt, false
	}
	var sections []string
	if baseChanged {
		if curState.sandboxMode == RuntimeModeReadOnly {
			sections = append(sections, "## Kong interaction mode: Read-only\n\nInvestigate with read-only actions and do not edit files or run destructive commands. Resolve discoverable facts before asking questions. Treat this mode as active until Kong supplies a different interaction-mode instruction.")
		} else {
			sections = append(sections, "## Kong interaction mode: Default\n\nPrefer making reasonable assumptions and carrying out the user's request. Ask a concise question only when a missing user decision would materially change the result. Treat this mode as active until Kong supplies a different interaction-mode instruction.")
		}
		if curState.creationFallback {
			if trimmed := strings.TrimSpace(creationFallbackText); trimmed != "" {
				sections = append(sections, trimmed)
			}
		}
		if ap := strings.TrimSpace(curState.appendPrompt); ap != "" {
			sections = append(sections, ap)
		}
	}
	sections = append(sections, extraSections...)
	wrapped := "<kong_instructions>\n" + strings.Join(sections, "\n\n") + "\n</kong_instructions>\n\n<user_request>\n" + prompt + "\n</user_request>"
	return wrapped, baseChanged
}

func (s *Service) resolveAntigravityModelDisplayName(modelID string) string {
	want := strings.TrimSpace(modelID)
	if want == "" {
		return ""
	}
	s.agyRuntimeMu.Lock()
	cached := append([]ModelOption(nil), s.agyCachedModels...)
	s.agyRuntimeMu.Unlock()
	for _, m := range cached {
		if m.ID == want || m.Model == want {
			return strings.TrimSpace(m.DisplayName)
		}
	}
	return ""
}

func (s *Service) resolveAntigravitySessionMCPServers(ctx context.Context, client *agyACPClient, sess Session, proj Project, mcpEndpoint, mcpToken string) []map[string]any {
	cfg := AntigravitySessionMCPConfig{MCPOverHTTP: true}
	if s.agyMCPProvider != nil {
		cfg = s.agyMCPProvider(ctx, sess, proj)
	}
	if ep := strings.TrimSpace(mcpEndpoint); ep != "" && strings.TrimSpace(mcpToken) != "" {
		tok := strings.TrimSpace(mcpToken)
		cfg.MCPOverHTTP = true
		cfg.HTTPServers = append(slices.Clone(cfg.HTTPServers), AntigravityMCPServer{
			Type: "http",
			Name: "kong-ctrlmcp",
			URL:  ep,
			Headers: []AntigravityMCPKeyValue{
				{Name: "Authorization", Value: "Bearer " + tok},
			},
		})
		if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
			cfg.StdioServers = append(slices.Clone(cfg.StdioServers), AntigravityMCPServer{
				Type:    "stdio",
				Name:    "kong-ctrlmcp",
				Command: exe,
				Args:    []string{"__internal", "mcp-bridge", "--endpoint", ep, "--token-env", "KONG_MCP_TOKEN"},
				Env: []AntigravityMCPKeyValue{
					{Name: "KONG_MCP_TOKEN", Value: tok},
				},
			})
		}
	}
	return selectAntigravitySessionMCPServers(client.initRes, cfg, client.isV2Wire)
}

func modeConfigFromOptions(opts []agyConfigOption) (optID, current string, available []string) {
	for _, opt := range opts {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		if cat != "mode" && id != "mode" {
			continue
		}
		optID = opt.ID
		current = strings.TrimSpace(opt.CurrentValue)
		for _, ch := range opt.choices() {
			if v := strings.TrimSpace(ch.Value); v != "" {
				available = append(available, v)
			}
		}
		return optID, current, available
	}
	return "", "", nil
}

func resolveAntigravityTargetMode(runtimeMode string, available []string) string {
	if len(available) == 0 {
		return ""
	}
	find := func(id string) string {
		for _, v := range available {
			trimmed := strings.TrimSpace(v)
			if strings.EqualFold(trimmed, id) {
				return trimmed
			}
		}
		return ""
	}
	switch NormalizeRuntimeMode(runtimeMode) {
	case RuntimeModeFullAccess:
		for _, cand := range []string{"yolo", "auto", "auto_edit", "accept-edits"} {
			if m := find(cand); m != "" {
				return m
			}
		}
	case RuntimeModeWorkspaceWrite:
		for _, cand := range []string{"auto_edit", "accept-edits", "default"} {
			if m := find(cand); m != "" {
				return m
			}
		}
	default:
		if m := find("default"); m != "" {
			return m
		}
	}
	return ""
}

func (s *Service) ensureAntigravitySession(
	ctx context.Context,
	client *agyACPClient,
	sess Session,
	proj Project,
	wantModel string,
	wantEffort string,
	wantRuntimeMode string,
	mcpEndpoint string,
	mcpToken string,
	toolsSig string,
	requireOriginal bool,
) (threadID, resolvedModel, resolvedEffort string, err error) {
	meta := buildAntigravitySessionMeta(client.initRes, client.runtimeVersion, sess, s.stateDir, proj.RootPath)
	threadID = sess.NativeThreadIDForEngine(EngineAntigravity)
	if requireOriginal && threadID == "" {
		return "", "", "", errors.New("original Antigravity session is unavailable")
	}

	var additionalDirs []string
	if mediaDir := s.antigravitySessionMediaDir(sess.ID); mediaDir != "" {
		if mkErr := os.MkdirAll(mediaDir, 0700); mkErr == nil {
			additionalDirs = []string{mediaDir}
		}
	}
	mcpServers := s.resolveAntigravitySessionMCPServers(ctx, client, sess, proj, mcpEndpoint, mcpToken)

	s.agyRuntimeMu.Lock()
	loadedMeta, alreadyLoaded := s.agyLoadedSessions[threadID]
	s.agyRuntimeMu.Unlock()

	loadedOnTarget := alreadyLoaded && (loadedMeta.client == nil || loadedMeta.client == client)
	if threadID != "" && alreadyLoaded && loadedMeta.client != nil && loadedMeta.client != client {
		// Runtime mode switched between skip-permissions and restricted ACP processes:
		// release the thread on the previous process before resuming on the new one.
		closeCtx, closeCancel := context.WithTimeout(ctx, 2*time.Second)
		_ = loadedMeta.client.SessionClose(closeCtx, threadID)
		closeCancel()
	}

	var cfgOpts []agyConfigOption
	var modesCurrent string
	var modesAvail []string
	extractModes := func(res agySessionResult) {
		if res.Modes != nil {
			modesCurrent = strings.TrimSpace(res.Modes.CurrentModeID)
			modesAvail = modesAvail[:0]
			for _, m := range res.Modes.AvailableModes {
				if id := strings.TrimSpace(m.ID); id != "" {
					modesAvail = append(modesAvail, id)
				}
			}
		}
	}
	reusedLoaded := false
	if threadID == "" {
		res, nErr := client.SessionNew(ctx, proj.RootPath, additionalDirs, mcpServers, meta)
		if nErr != nil {
			return "", "", "", nErr
		}
		threadID = strings.TrimSpace(res.SessionID)
		if threadID == "" {
			return "", "", "", errors.New("antigravity session/new returned empty sessionId")
		}
		cfgOpts = res.ConfigOptions
		extractModes(res)
	} else if !loadedOnTarget || !s.isSharedMCPAttached(sess.ID, threadID, mcpEndpoint, mcpToken, toolsSig) {
		s.maybeStageImportedAntigravityDB(client.spec.ACPDir, sess)
		s.bindAntigravityResourceMarker(sess.ID, threadID)
		s.beginAntigravitySessionLoad(threadID)
		res, rErr := client.SessionResume(ctx, threadID, proj.RootPath, additionalDirs, mcpServers, meta)
		s.endAntigravitySessionLoad(threadID, client)
		if rErr != nil {
			if requireOriginal {
				return "", "", "", rErr
			}
			// If external/stale thread cannot be resumed, start a fresh native thread and carry local history digest.
			freshRes, fErr := client.SessionNew(ctx, proj.RootPath, additionalDirs, mcpServers, meta)
			if fErr != nil {
				return "", "", "", rErr
			}
			threadID = strings.TrimSpace(freshRes.SessionID)
			cfgOpts = freshRes.ConfigOptions
			extractModes(freshRes)
		} else {
			if requireOriginal && strings.TrimSpace(res.SessionID) != threadID {
				return "", "", "", errors.New("Antigravity resumed a different native session")
			}
			if strings.TrimSpace(res.SessionID) != "" {
				threadID = strings.TrimSpace(res.SessionID)
			}
			cfgOpts = res.ConfigOptions
			extractModes(res)
		}
	} else {
		reusedLoaded = true
		cfgOpts = loadedMeta.configOptions
		modesCurrent = loadedMeta.currentMode
		modesAvail = append([]string(nil), loadedMeta.availableModes...)
	}
	s.bindAntigravityResourceMarker(sess.ID, threadID)

	// Update cached model catalog opportunistically when configOptions arrive.
	if discovered := parseModelsFromConfigOptions(cfgOpts); len(discovered) > 0 {
		s.agyRuntimeMu.Lock()
		if len(s.agyCachedModels) == 0 {
			defEff, efforts := parseThoughtEffortsFromConfigOptions(cfgOpts)
			curMod := currentModelFromConfigOptions(cfgOpts)
			for i := range discovered {
				if discovered[i].ID == curMod {
					discovered[i].DefaultReasoningEffort = defEff
					discovered[i].SupportedEfforts = efforts
				}
			}
			s.agyCachedModels = discovered
			s.saveAntigravityModelsCacheLocked(client.runtimeVersion)
		}
		s.agyRuntimeMu.Unlock()
	}

	curModel := currentModelFromConfigOptions(cfgOpts)
	if curModel == "" {
		curModel = loadedMeta.currentModel
	}
	targetModel := strings.TrimSpace(wantModel)
	if targetModel != "" && targetModel != curModel {
		// Match T3 Code AcpSessionRuntime.setModel & legacyAntigravityFamily:
		// prefer `session/set_config_option` (`configId: "model"`). For 1.3-style suffixed IDs
		// (e.g. `gemini-3.8-flash-high` when 1.4 lists `gemini-3.8-flash`), send the legacy ID
		// via `session/set_config_option` and normalize the resolved model back to the listed family.
		modelOptID := firstNonEmptyString(modelOptionIDFromConfigOptions(cfgOpts), "model")
		legacyFamily := ""
		if !modelListedInConfigOptions(cfgOpts, targetModel) {
			legacyFamily = legacyAntigravityFamily(cfgOpts, targetModel)
		}
		if setRes, cErr := client.SessionSetConfigOption(ctx, threadID, modelOptID, targetModel); cErr == nil {
			if len(setRes.ConfigOptions) > 0 {
				cfgOpts = setRes.ConfigOptions
			}
			if legacyFamily != "" {
				curModel = firstNonEmptyString(currentModelFromConfigOptions(cfgOpts), legacyFamily)
			} else {
				curModel = targetModel
			}
		} else if legacyFamily == "" {
			if setRes2, mErr := client.SessionSetModel(ctx, threadID, targetModel); mErr == nil {
				curModel = targetModel
				if len(setRes2.ConfigOptions) > 0 {
					cfgOpts = setRes2.ConfigOptions
				}
			}
		}
	}
	resolvedModel = firstNonEmptyString(curModel, targetModel)

	curDefEffort, supportedEfforts := parseThoughtEffortsFromConfigOptions(cfgOpts)
	thoughtOptID := thoughtOptionIDFromConfigOptions(cfgOpts)
	targetEffort := strings.TrimSpace(wantEffort)
	if targetEffort != "" && thoughtOptID != "" && (len(supportedEfforts) == 0 || slices.Contains(supportedEfforts, targetEffort)) {
		if targetEffort != curDefEffort && targetEffort != loadedMeta.currentEffort {
			if setEffRes, eErr := client.SessionSetConfigOption(ctx, threadID, thoughtOptID, targetEffort); eErr == nil {
				curDefEffort = targetEffort
				if len(setEffRes.ConfigOptions) > 0 {
					cfgOpts = setEffRes.ConfigOptions
				}
			}
		} else {
			curDefEffort = targetEffort
		}
	}
	resolvedEffort = firstNonEmptyString(curDefEffort, targetEffort)

	// Sync native Antigravity session permission mode (yolo / auto_edit / default) to match Kong's RuntimeMode.
	modeOptID, cfgCurMode, cfgAvailModes := modeConfigFromOptions(cfgOpts)
	availModes := cfgAvailModes
	if len(availModes) == 0 {
		availModes = modesAvail
	}
	curMode := firstNonEmptyString(cfgCurMode, modesCurrent)
	targetMode := resolveAntigravityTargetMode(wantRuntimeMode, availModes)
	if targetMode != "" && !strings.EqualFold(targetMode, curMode) {
		if modeOptID != "" {
			if setModeRes, mErr := client.SessionSetConfigOption(ctx, threadID, modeOptID, targetMode); mErr == nil {
				curMode = targetMode
				if len(setModeRes.ConfigOptions) > 0 {
					cfgOpts = setModeRes.ConfigOptions
				}
			} else if len(modesAvail) > 0 {
				if mErr2 := client.SessionSetMode(ctx, threadID, targetMode); mErr2 == nil {
					curMode = targetMode
				}
			}
		} else if len(modesAvail) > 0 {
			if mErr := client.SessionSetMode(ctx, threadID, targetMode); mErr == nil {
				curMode = targetMode
			}
		}
	}

	s.agyRuntimeMu.Lock()
	if s.agyLoadedSessions == nil {
		s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	nextMeta := agyLoadedSessionMeta{
		client:           client,
		configOptions:    cfgOpts,
		currentModel:     resolvedModel,
		currentEffort:    resolvedEffort,
		currentMode:      curMode,
		availableModes:   availModes,
		hasMcp:           len(mcpServers) > 0,
		lastKnownStepIdx: -1,
	}
	if reusedLoaded || alreadyLoaded {
		if existing, ok := s.agyLoadedSessions[threadID]; ok {
			if reusedLoaded {
				nextMeta.hasMcp = existing.hasMcp
			}
			nextMeta.deliveredInstState = existing.deliveredInstState
			nextMeta.deliveredRuntimeInfo = existing.deliveredRuntimeInfo
			nextMeta.compactionSeq = existing.compactionSeq
			nextMeta.deliveredCompactionSeq = existing.deliveredCompactionSeq
			nextMeta.completedCompactions = existing.completedCompactions
			nextMeta.recentSettledToolIDs = existing.recentSettledToolIDs
			nextMeta.suppressOutOfTurnUntil = existing.suppressOutOfTurnUntil
			nextMeta.pendingWakeupSessionID = existing.pendingWakeupSessionID
			nextMeta.pendingWakeupUntil = existing.pendingWakeupUntil
			nextMeta.pendingWakeupMaxUntil = existing.pendingWakeupMaxUntil
			nextMeta.pendingWakeupDBPath = existing.pendingWakeupDBPath
			nextMeta.pendingWakeupStepIdx = existing.pendingWakeupStepIdx
			nextMeta.pendingWakeupWatching = existing.pendingWakeupWatching
			nextMeta.pendingWakeupWatchSeq = existing.pendingWakeupWatchSeq
			nextMeta.lastKnownStepIdx = existing.lastKnownStepIdx
		}
	}
	s.agyLoadedSessions[threadID] = nextMeta
	s.agyRuntimeMu.Unlock()

	return threadID, resolvedModel, resolvedEffort, nil
}

func (s *Service) beginAntigravitySessionLoad(threadID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	s.agyRuntimeMu.Lock()
	if s.agyLoadingSessions == nil {
		s.agyLoadingSessions = make(map[string]int)
	}
	s.agyLoadingSessions[threadID]++
	s.agyRuntimeMu.Unlock()
}

func (s *Service) endAntigravitySessionLoad(threadID string, client *agyACPClient) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	if client != nil {
		client.FlushNotifs()
	}
	s.agyRuntimeMu.Lock()
	if s.agyLoadingSessions != nil {
		if n := s.agyLoadingSessions[threadID]; n <= 1 {
			delete(s.agyLoadingSessions, threadID)
		} else {
			s.agyLoadingSessions[threadID] = n - 1
		}
	}
	s.agyRuntimeMu.Unlock()
}

func modelListedInConfigOptions(opts []agyConfigOption, modelID string) bool {
	for _, m := range parseModelsFromConfigOptions(opts) {
		if m.ID == modelID {
			return true
		}
	}
	return false
}

// legacyAntigravityFamily matches T3 Code AntigravityAcpSupport.legacyAntigravityFamily:
// Runtime 1.4 lists `gemini-3.8-flash` where 1.3 listed `gemini-3.8-flash-high`.
func legacyAntigravityFamily(opts []agyConfigOption, modelID string) string {
	best := ""
	for _, m := range parseModelsFromConfigOptions(opts) {
		if m.ID != "" && strings.HasPrefix(modelID, m.ID+"-") && len(m.ID) > len(best) {
			best = m.ID
		}
	}
	return best
}

func modelDisplayNameFromConfigOptions(opts []agyConfigOption, modelID string) string {
	for _, m := range parseModelsFromConfigOptions(opts) {
		if m.ID == modelID {
			return m.DisplayName
		}
	}
	return ""
}

func isAntigravityNativeImageMime(mimeType string) bool {
	switch mimeType {
	case "image/bmp", "image/jpeg", "image/png", "image/webp":
		return true
	default:
		return false
	}
}

func isAntigravityNativeAudioMime(mimeType string) bool {
	switch mimeType {
	case "audio/aac", "audio/flac", "audio/mp3", "audio/mpeg", "audio/mp4",
		"audio/m4a", "audio/x-m4a", "audio/ogg", "audio/wav", "audio/x-wav", "audio/webm":
		return true
	default:
		return false
	}
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// antigravityModelAcceptsVideo matches T3 Code AntigravityAcpSupport.antigravityModelAcceptsVideo:
// only Gemini models take linked MP4 video attachments.
func antigravityModelAcceptsVideo(modelID, modelDisplayName string) bool {
	idLower := strings.ToLower(strings.TrimSpace(modelID))
	if strings.HasPrefix(idLower, "gemini-") {
		return true
	}
	nameLower := strings.ToLower(strings.TrimSpace(modelDisplayName))
	if nameLower == "gemini" {
		return true
	}
	return strings.HasPrefix(nameLower, "gemini") && len(nameLower) > len("gemini") && !isASCIIWordByte(nameLower[len("gemini")])
}

func buildAntigravityPromptBlocks(
	prompt string,
	media []MediaInput,
	skills []SkillInput,
	mentions []MentionInput,
	caps agyInitResult,
	runtimeVer string,
	modelID string,
	modelDisplayName string,
) ([]map[string]any, error) {
	var textParts []string
	if strings.TrimSpace(prompt) != "" {
		textParts = append(textParts, prompt)
	}
	for _, sk := range skills {
		switch {
		case sk.Name != "" && sk.Path != "":
			textParts = append(textParts, fmt.Sprintf("[Skill: %s (%s)]", sk.Name, sk.Path))
		case sk.Name != "":
			textParts = append(textParts, fmt.Sprintf("[Skill: %s]", sk.Name))
		}
	}
	for _, mn := range mentions {
		switch {
		case mn.Name != "" && mn.Path != "":
			textParts = append(textParts, fmt.Sprintf("[@%s: %s]", mn.Name, mn.Path))
		case mn.Path != "":
			textParts = append(textParts, fmt.Sprintf("[@%s]", mn.Path))
		}
	}

	var blocks []map[string]any
	var totalBytes int64
	qualifiedVideoRuntime := initResultAgentVersion(caps, runtimeVer) == "1.4.5" &&
		runtime.GOOS != "windows" &&
		antigravityModelAcceptsVideo(modelID, modelDisplayName)

	for _, m := range media {
		if m.Path == "" {
			if m.URL != "" {
				textParts = append(textParts, m.URL)
			}
			continue
		}
		st, err := os.Stat(m.Path)
		if err != nil || st.IsDir() {
			return nil, fmt.Errorf("attachment unavailable: %s", filepath.Base(m.Path))
		}
		sz := st.Size()
		mimeType := detectAntigravityMimeType(m.Path, m.MimeType)

		switch {
		case m.Kind == MediaKindLocalImage || strings.HasPrefix(mimeType, "image/"):
			if !caps.AgentCapabilities.PromptCapabilities.Image || !isAntigravityNativeImageMime(mimeType) {
				textParts = append(textParts, fmt.Sprintf("[Image: %s]", m.Path))
				continue
			}
			if sz > agyMaxImageBytes || totalBytes+sz > agyMaxTotalMediaBytes {
				return nil, fmt.Errorf("image %q exceeds Antigravity's 10 MiB image limit", filepath.Base(m.Path))
			}
			raw, rErr := os.ReadFile(m.Path)
			if rErr != nil {
				return nil, rErr
			}
			totalBytes += int64(len(raw))
			blocks = append(blocks, map[string]any{
				"type":     "image",
				"mimeType": mimeType,
				"data":     base64.StdEncoding.EncodeToString(raw),
			})

		case m.Kind == MediaKindLocalAudio || strings.HasPrefix(mimeType, "audio/"):
			if !caps.AgentCapabilities.PromptCapabilities.Audio || !isAntigravityNativeAudioMime(mimeType) || sz > agyMaxAudioBytes || totalBytes+sz > agyMaxTotalMediaBytes {
				textParts = append(textParts, fmt.Sprintf("[Audio: %s]", m.Path))
				continue
			}
			raw, rErr := os.ReadFile(m.Path)
			if rErr != nil {
				return nil, rErr
			}
			totalBytes += int64(len(raw))
			blocks = append(blocks, map[string]any{
				"type":     "audio",
				"mimeType": mimeType,
				"data":     base64.StdEncoding.EncodeToString(raw),
			})

		case mimeType == "video/mp4":
			if qualifiedVideoRuntime && sz <= agyMaxVideoBytes && totalBytes+sz <= agyMaxTotalMediaBytes {
				totalBytes += sz
				blocks = append(blocks, map[string]any{
					"type":     "resource_link",
					"uri":      filePathToFileURI(m.Path),
					"name":     firstNonEmptyString(m.Name, filepath.Base(m.Path)),
					"mimeType": mimeType,
					"size":     sz,
				})
			} else {
				textParts = append(textParts, fmt.Sprintf("[File: %s]", m.Path))
			}

		case mimeType == "application/pdf":
			if caps.AgentCapabilities.PromptCapabilities.EmbeddedContext && totalBytes+sz <= agyMaxTotalMediaBytes {
				totalBytes += sz
				blocks = append(blocks, map[string]any{
					"type":     "resource_link",
					"uri":      filePathToFileURI(m.Path),
					"name":     firstNonEmptyString(m.Name, filepath.Base(m.Path)),
					"mimeType": mimeType,
					"size":     sz,
				})
			} else {
				textParts = append(textParts, fmt.Sprintf("[File: %s]", m.Path))
			}

		default:
			if caps.AgentCapabilities.PromptCapabilities.EmbeddedContext && sz <= agyMaxTextFileBytes && totalBytes+sz <= agyMaxTotalMediaBytes && isLikelyTextAttachment(m.Path, mimeType) {
				if raw, rErr := os.ReadFile(m.Path); rErr == nil && utf8.Valid(raw) && !strings.ContainsRune(string(raw), 0) {
					totalBytes += int64(len(raw))
					blocks = append(blocks, map[string]any{
						"type": "resource",
						"resource": map[string]any{
							"uri":      filePathToFileURI(m.Path),
							"mimeType": firstNonEmptyString(mimeType, "text/plain"),
							"text":     string(raw),
						},
					})
					continue
				}
			}
			textParts = append(textParts, fmt.Sprintf("[File: %s]", m.Path))
		}
	}

	joinedText := strings.TrimSpace(strings.Join(textParts, "\n"))
	if joinedText != "" {
		blocks = append([]map[string]any{{
			"type": "text",
			"text": joinedText,
		}}, blocks...)
	}
	if len(blocks) == 0 {
		return nil, errors.New("prompt must not be empty")
	}
	return blocks, nil
}

func detectAntigravityMimeType(path, hint string) string {
	if clean := strings.ToLower(strings.TrimSpace(strings.Split(hint, ";")[0])); clean != "" {
		return clean
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	case ".heic":
		return "image/heic"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a":
		return "audio/mp4"
	case ".ogg":
		return "audio/ogg"
	case ".aac":
		return "audio/aac"
	case ".flac":
		return "audio/flac"
	case ".mp4":
		return "video/mp4"
	case ".pdf":
		return "application/pdf"
	case ".md", ".mdx":
		return "text/markdown"
	case ".json", ".jsonl":
		return "application/json"
	default:
		if guessed := mime.TypeByExtension(ext); guessed != "" {
			return strings.ToLower(strings.Split(guessed, ";")[0])
		}
		return "application/octet-stream"
	}
}

func isLikelyTextAttachment(path, mimeType string) bool {
	if strings.HasPrefix(mimeType, "text/") || mimeType == "application/json" || mimeType == "application/xml" {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".txt", ".md", ".mdx", ".json", ".jsonl", ".yaml", ".yml", ".toml", ".xml", ".csv", ".tsv",
		".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".swift", ".c", ".h", ".cc", ".cpp", ".java",
		".kt", ".rb", ".sh", ".zsh", ".sql", ".html", ".css", ".diff", ".patch", ".log":
		return true
	default:
		return false
	}
}

func filePathToFileURI(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{Scheme: "file", Path: slashed}
	return u.String()
}

func (s *Service) startAntigravityTurn(ctx context.Context, sess Session, proj Project, prompt string, opts TurnOptions, mcpEndpoint, mcpToken, toolsSig string) (Session, string, error) {
	trimmedPrompt := strings.TrimSpace(prompt)
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		return Session{}, "", errors.New("prompt must not be empty")
	}

	effModel := strings.TrimSpace(opts.Model)
	if effModel == "" && sess.EffectiveEngine() == EngineAntigravity {
		effModel = sess.UserSelection.Model
	}
	effEffort := strings.TrimSpace(opts.ReasoningEffort)
	if effEffort == "" && sess.EffectiveEngine() == EngineAntigravity {
		effEffort = sess.UserSelection.Effort
	}
	persistedRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))
	effRuntime := persistedRuntime
	if strings.TrimSpace(opts.runtimeModeOverride) != "" {
		effRuntime = NormalizeRuntimeMode(opts.runtimeModeOverride)
	}
	wantSkipPermissions := effRuntime == RuntimeModeFullAccess && allSchedulersNil(&sess)

	client, err := s.ensureAntigravityClientForMode(ctx, proj.RootPath, wantSkipPermissions)
	if err != nil {
		_, snap, _ := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.Status = "error"
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(snap)
		return Session{}, "", err
	}

	// Populate side-chat inline context before first turn if needed.
	if sess.IsSideChat() && (sess.SideChat == nil || (!sess.SideChat.ContextDelivered && strings.TrimSpace(sess.SideChat.ContextFraming) == "" && strings.TrimSpace(sess.SideChat.ContextDigest) == "")) {
		framing, full := s.buildSideChatContext(ctx, sess)
		if updatedSide, _, sErr := s.store.UpdateSession(sess.ID, func(st *Session) {
			sc := st.EnsureSideChatState()
			sc.ContextFraming = framing
			sc.ContextDigest = full
		}); sErr == nil {
			sess = updatedSide
		}
	}

	cleanMedia = s.prepareSessionMediaForSend(sess.ID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)

	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	prevThreadID := sess.NativeThreadIDForEngine(EngineAntigravity)
	threadID, resolvedModel, resolvedEffort, err := s.ensureAntigravitySession(rpcCtx, client, sess, proj, effModel, effEffort, effRuntime, mcpEndpoint, mcpToken, toolsSig, opts.resourceDiagnosticID != "")
	cancel()
	if err != nil {
		_, snap, _ := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.Status = "error"
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(snap)
		return Session{}, "", err
	}
	if mcpEndpoint != "" && mcpToken != "" {
		s.recordSharedMCPAttachment(sess.ID, threadID, mcpEndpoint, mcpToken, toolsSig)
	} else {
		s.clearSharedMCPAttachment(sess.ID)
	}

	// Clear any prior interrupt suppression on this thread, and if an automatic out-of-turn
	// background wakeup turn is currently active, persist and close it cleanly before starting
	// the new user turn.
	s.agyRuntimeMu.Lock()
	if meta, ok := s.agyLoadedSessions[threadID]; ok && (!meta.suppressOutOfTurnUntil.IsZero() || meta.pendingWakeupSessionID != "" || !meta.pendingWakeupUntil.IsZero()) {
		meta.suppressOutOfTurnUntil = time.Time{}
		meta.clearPendingWakeup()
		s.agyLoadedSessions[threadID] = meta
	}
	activeOutOfTurn := s.agyActiveTurns[threadID]
	if activeOutOfTurn != nil && !activeOutOfTurn.isOutOfTurn {
		activeOutOfTurn = nil
	}
	s.agyRuntimeMu.Unlock()
	if activeOutOfTurn != nil {
		activeOutOfTurn.requestOutOfTurnFinish("superseded")
		select {
		case <-activeOutOfTurn.doneCh:
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
		}
	}

	autoTitle := sess.Title
	if strings.TrimSpace(autoTitle) == "" {
		titleSeed := firstNonEmptyString(opts.TitleSeed, opts.titleSeed, trimmedPrompt)
		if titleSeed == "" && len(cleanMedia) > 0 {
			basePath := ""
			if cleanMedia[0].Path != "" {
				basePath = filepath.Base(cleanMedia[0].Path)
			}
			titleSeed = firstNonEmptyString(cleanMedia[0].Name, basePath, cleanMedia[0].URL)
		} else if titleSeed == "" && len(cleanMentions) > 0 {
			titleSeed = cleanMentions[0].Name
		} else if titleSeed == "" && len(cleanSkills) > 0 {
			titleSeed = cleanSkills[0].Name
		}
		autoTitle = deriveSessionTitle(titleSeed)
	}

	// Prepare contextualized prompt matching T3 Code adapter.ts:8473-8514:
	// - Never wrap native `/` slash commands or append `<runtime_info>` to them.
	// - Wrap `<kong_instructions>` + `<user_request>` on first turn, mode/MCP change, or after compaction.
	// - Append `<runtime_info>` as a separate trailing text block when changed or after compaction.
	isSlashCmd := isNativeSlashCommandPrompt(prompt)
	providerPrompt := prompt
	mergeBackPrefix := ""
	deliveredSideContext := ""
	deliverContext := false
	contextAlreadyDelivered := sess.SideChat != nil && sess.SideChat.ContextDelivered

	s.agyRuntimeMu.Lock()
	sessMeta := s.agyLoadedSessions[threadID]
	s.agyRuntimeMu.Unlock()
	observedCompactionSq := sessMeta.compactionSeq
	compacted := observedCompactionSq > sessMeta.deliveredCompactionSeq

	var pendingInstState *agyPromptInstructionState
	var pendingRuntimeInfo string
	if !isSlashCmd {
		allSlashCmds := s.antigravityKnownSlashCommands()
		providerPrompt = neutralizeAntigravitySlashCommands(providerPrompt, kongReservedAntigravitySlashCommands)
		liveBudgetIn := HandoffBudgetInput{
			TokenCap:           ResolveHandoffTokenCap(),
			UserText:           prompt,
			Media:              cleanMedia,
			Attachments:        cleanAttachments,
			ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
		}
		if sess.SideChat != nil && sess.SideChat.MergeBackPending && strings.TrimSpace(sess.SideChat.MergeBackDigest) != "" {
			mergeBackPrefix = makeMergeBackPrefix(sess.SideChat.MergeBackDigest)
			providerPrompt = neutralizeAntigravitySlashCommands(mergeBackPrefix, allSlashCmds) + conversationContextSeparator + providerPrompt
		}
		if !contextAlreadyDelivered {
			if sideContext := sideChatInlineContext(sess); sideContext != "" {
				bounded := s.enforceSessionInlineContextBudget(sess, sideContext, liveBudgetIn)
				if bounded != "" {
					providerPrompt = neutralizeAntigravitySlashCommands(bounded, allSlashCmds) + conversationContextSeparator + providerPrompt
					deliveredSideContext = bounded
					deliverContext = true
				}
			}
		} else if prevThreadID != "" && prevThreadID != threadID {
			// Native thread rotated (e.g. fallback from stale external thread): carry budgeted portable history.
			hist := s.loadAntigravitySessionData(sess.ID)
			if handoffCtx := BuildPortableHistoryHandoff("full_thread_summary", sess.ID, hist.Turns, liveBudgetIn); strings.TrimSpace(handoffCtx) != "" {
				providerPrompt = neutralizeAntigravitySlashCommands(handoffCtx, allSlashCmds) + conversationContextSeparator + providerPrompt
			}
		}

		creationFallbackNeeded := sess.IsCreation() && !antigravityAppendsSystemPrompt(client.initRes, client.runtimeVersion)
		creationFallbackText := ""
		if creationFallbackNeeded {
			creationFallbackText = strings.TrimSpace(BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR")))
		}
		// Match T3 Code t3AcpPromptWithInstructions: per-profile AppendPrompt is delivered via the
		// simulated user wrapper (<kong_instructions> + <user_request>), NEVER via ACP systemPrompt.append.
		curInstState := agyPromptInstructionState{
			sandboxMode:      effRuntime,
			hasMcp:           sessMeta.hasMcp,
			creationFallback: creationFallbackNeeded && creationFallbackText != "",
			appendPrompt:     strings.TrimSpace(opts.appendPrompt),
		}
		safeAppendContext := opts.AppendContext
		if len(opts.AppendContext) > 0 {
			safeAppendContext = make([]string, len(opts.AppendContext))
			for i, ctxLine := range opts.AppendContext {
				safeAppendContext[i] = neutralizeAntigravitySlashCommands(ctxLine, allSlashCmds)
			}
		}
		wrappedPrompt, baseDelivered := wrapAntigravityPromptWithInstructions(
			providerPrompt,
			curInstState,
			sessMeta.deliveredInstState,
			compacted,
			neutralizeAntigravitySlashCommands(creationFallbackText, allSlashCmds),
			safeAppendContext...,
		)
		// Neutralize any slash commands inside the <kong_instructions> block (e.g. from profile appendPrompt)
		// without mutating curInstState deduplication keys.
		if closeIdx := strings.Index(wrappedPrompt, "</kong_instructions>"); closeIdx > 0 && strings.HasPrefix(wrappedPrompt, "<kong_instructions>") {
			wrappedPrompt = neutralizeAntigravitySlashCommands(wrappedPrompt[:closeIdx], allSlashCmds) + wrappedPrompt[closeIdx:]
		}
		if opts.Handoff != nil {
			handoffBlock := neutralizeAntigravitySlashCommands(FormatHandoffContext(*opts.Handoff), allSlashCmds)
			wrappedPrompt = handoffBlock + "\n\n" + wrappedPrompt
		}
		providerPrompt = wrappedPrompt
		if baseDelivered {
			stCopy := curInstState
			pendingInstState = &stCopy
			if curInstState.creationFallback {
				deliverContext = true
			}
		}

		effModelForInfo := firstNonEmptyString(resolvedModel, effModel)
		effEffortForInfo := firstNonEmptyString(resolvedEffort, effEffort)
		rtInfo := buildAntigravityRuntimeInstructions(
			effModelForInfo,
			s.resolveAntigravityModelDisplayName(effModelForInfo),
			effEffortForInfo,
		)
		if compacted || sessMeta.deliveredRuntimeInfo != rtInfo {
			pendingRuntimeInfo = neutralizeAntigravitySlashCommands(rtInfo, allSlashCmds)
		}
	}

	s.agyRuntimeMu.Lock()
	loadedCfgOpts := s.agyLoadedSessions[threadID].configOptions
	s.agyRuntimeMu.Unlock()
	activeModelID := firstNonEmptyString(resolvedModel, effModel)
	activeModelName := modelDisplayNameFromConfigOptions(loadedCfgOpts, activeModelID)

	blocks, err := buildAntigravityPromptBlocks(
		providerPrompt,
		cleanMedia,
		cleanSkills,
		cleanMentions,
		client.initRes,
		client.runtimeVersion,
		activeModelID,
		activeModelName,
	)
	if err != nil {
		return Session{}, "", err
	}
	if pendingRuntimeInfo != "" {
		blocks = append(blocks, map[string]any{
			"type": "text",
			"text": pendingRuntimeInfo,
		})
	}

	turnID := newID("turn")
	nowMs := time.Now().UnixMilli()
	turnStartedAt := s.resolveTurnStartedAt(sess.ID, opts.IsSchedulerTurn, nowMs)
	pending := s.beginTurnStart(sess.ID, opts.resourceDiagnosticID)
	if pending == nil {
		return Session{}, "", ErrResourcePaused
	}

	persistUserSelection := opts.ProfileOverride == nil
	updated, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
		engineChanged := st.EffectiveEngine() != EngineAntigravity
		if persistUserSelection {
			st.UserSelection.Driver = DriverACP
			st.UserSelection.ProviderInstanceID = "acp:antigravity"
		}
		st.BindProviderThread(DriverACP, "acp:antigravity", st.UserSelection.ServerID, threadID, nowMs)
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.HasUnread = false
		if st.LastUnreadKey != "" {
			st.AckedUnreadKey = st.LastUnreadKey
		}
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		if strings.TrimSpace(opts.runtimeModeOverride) == "" {
			st.RuntimeMode = persistedRuntime
		}
		if persistUserSelection {
			if resolvedModel != "" {
				st.UserSelection.Model = resolvedModel
			} else if effModel != "" || engineChanged {
				st.UserSelection.Model = effModel
			}
			if resolvedEffort != "" {
				st.UserSelection.Effort = resolvedEffort
			} else if effEffort != "" || engineChanged {
				st.UserSelection.Effort = effEffort
			}
			if engineChanged {
				st.UserSelection.ServiceTier = ""
			}
		}
		if st.Title == "" && autoTitle != "" {
			st.Title = autoTitle
			st.TitleAuto = true
		}
		if opts.Handoff != nil && !isSlashCmd {
			st.PendingHandoff = nil
		}
		st.MessageCount++
		if mergeBackPrefix != "" {
			sc := st.EnsureSideChatState()
			sc.MergeBackPending = false
			sc.MergeBackDigest = ""
			sc.MergeBackSourceSessionID = ""
			if sc.MergeBackPrefix != "" && !slices.Contains(sc.MergeBackPrefixes, sc.MergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, sc.MergeBackPrefix)
			}
			sc.MergeBackPrefix = mergeBackPrefix
			if !slices.Contains(sc.MergeBackPrefixes, mergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, mergeBackPrefix)
			}
		}
		if st.IsSideChat() {
			sc := st.EnsureSideChatState()
			if !slices.Contains(sc.OwnTurnIDs, turnID) {
				sc.OwnTurnIDs = append(sc.OwnTurnIDs, turnID)
			}
			if !isSlashCmd {
				if deliveredSideContext != "" && !sc.ForkedFromParent {
					sc.ContextDigest = deliveredSideContext
				}
				sc.ContextDelivered = true
			}
			sc.ForkPending = false
		} else if deliverContext {
			sc := st.EnsureSideChatState()
			if deliveredSideContext != "" && !sc.ForkedFromParent {
				sc.ContextDigest = deliveredSideContext
			}
			sc.ContextDelivered = true
		}
	})
	if err != nil {
		s.abortTurnStart(sess.ID, pending)
		return Session{}, "", err
	}
	updated.PendingCount = s.pendingCountForSession(sess.ID)
	s.notifyIndexChanged(snap)

	wantImmediateInterrupt := s.finishTurnStart(sess.ID, pending, turnID)

	dbPath := ""
	preStepIdx := int64(-1)
	if client.spec.ACPDir != "" && isSafeAntigravityThreadID(threadID) {
		dbPath = filepath.Join(client.spec.ACPDir, "conversations", threadID+".db")
		if idx, idxErr := usagesvc.InspectAntigravityMaxStepIndex(dbPath); idxErr == nil {
			preStepIdx = idx
		}
	}

	userItem := TurnItem{
		ID:          newID("user"),
		Kind:        "user",
		Text:        truncateUTF8Bytes(prompt, maxHydrateItemTextBytes),
		Attachments: append([]string(nil), cleanAttachments...),
		Media:       append([]MediaInput(nil), cleanMedia...),
		Skills:      append([]SkillInput(nil), cleanSkills...),
		Mentions:    append([]MentionInput(nil), cleanMentions...),
		StartedAtMs: nowMs,
		Status:      "completed",
	}

	promptCtx, promptCancel := context.WithCancel(context.Background())
	promptQueuedCh := make(chan struct{})
	turnState := &agyActiveTurnState{
		client:               client,
		sessionID:            sess.ID,
		threadID:             threadID,
		turnID:               turnID,
		projectRoot:          proj.RootPath,
		startedAtMs:          turnStartedAt,
		preStepIdx:           preStepIdx,
		lastUsageStepIdx:     preStepIdx,
		dbPath:               dbPath,
		items:                []TurnItem{cloneTurnItem(userItem)},
		toolIdxByID:          make(map[string]int),
		editPatchCache:       make(map[string]agyCachedEditDiff),
		pendingInstState:       pendingInstState,
		pendingRuntimeInfo:     pendingRuntimeInfo,
		deliveredInlineContext: deliverContext && deliveredSideContext != "",
		observedCompactionSq:   observedCompactionSq,
		promptQueuedCh:       promptQueuedCh,
		doneCh:               make(chan struct{}),
	}
	turnState.resourceDiagnosticID = opts.resourceDiagnosticID
	turnState.cancelPrompt = func() {
		if !turnState.cancelRequested.CompareAndSwap(false, true) {
			return
		}
		go func() {
			// Match T3 Code cancelBehavior: "wait-for-prompt": never emit session/cancel
			// before session/prompt has been written to stdin, and give agy a bounded window
			// to return session/prompt cleanly before forcing local cancellation.
			select {
			case <-promptQueuedCh:
			case <-turnState.doneCh:
				return
			case <-time.After(2 * time.Second):
			}
			_ = client.SessionCancel(threadID)
			grace := agyPromptCancelGrace
			if grace <= 0 {
				grace = 5 * time.Second
			}
			select {
			case <-turnState.doneCh:
				return
			case <-time.After(grace):
				turnState.resourceCancelForced.Store(true)
				promptCancel()
			}
		}()
	}
	turnState.touchActivity()

	s.agyRuntimeMu.Lock()
	if s.agyActiveTurns == nil {
		s.agyActiveTurns = make(map[string]*agyActiveTurnState)
	}
	s.agyActiveTurns[threadID] = turnState
	s.agyRuntimeMu.Unlock()

	s.emitResourceSessionEvent(EngineAntigravity, SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		Status:    "inProgress",
	})
	userCopy := cloneTurnItem(userItem)
	s.emitEvent(SessionEvent{
		Type:      "item_started",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    userCopy.ID,
		Status:    "user",
		Text:      userCopy.Text,
		Item:      &userCopy,
	})
	userDoneCopy := cloneTurnItem(userItem)
	s.emitEvent(SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    userDoneCopy.ID,
		Status:    "user",
		Text:      userDoneCopy.Text,
		Item:      &userDoneCopy,
	})

	if wantImmediateInterrupt {
		turnState.cancelPrompt()
	}

	go s.runAntigravityPromptGoroutine(promptCtx, promptCancel, client, turnState, blocks)
	return updated, turnID, nil
}

func (s *Service) runAntigravityPromptGoroutine(
	promptCtx context.Context,
	promptCancel context.CancelFunc,
	client *agyACPClient,
	ts *agyActiveTurnState,
	blocks []map[string]any,
) {
	var closeQueuedOnce sync.Once
	markQueued := func() {
		if ts.promptQueuedCh != nil {
			closeQueuedOnce.Do(func() { close(ts.promptQueuedCh) })
		}
	}
	defer close(ts.doneCh)
	defer markQueued()
	defer promptCancel()

	watchdogDone := make(chan struct{})
	if timeout := agyPromptInactivityTimeout; timeout > 0 {
		interval := agyPromptInactivityCheckInterval
		if interval <= 0 || interval > timeout/4 {
			interval = max(timeout/4, 10*time.Millisecond)
		}
		if ts.lastActivityNano.Load() == 0 {
			ts.touchActivity()
		}
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-watchdogDone:
					return
				case <-promptCtx.Done():
					return
				case <-ticker.C:
					// Match T3 Code promptInactivityPaused: pause watchdog while waiting on
					// approvals/elicitations or while any foreground tool/subagent is open.
					if s.pendingCountForSession(ts.sessionID) > 0 || ts.hasOpenForegroundTools() {
						ts.touchActivity()
						continue
					}
					last := time.Unix(0, ts.lastActivityNano.Load())
					if time.Since(last) >= timeout {
						ts.inactivityTimedOut.Store(true)
						_ = client.SessionCancel(ts.threadID)
						promptCancel()
						return
					}
				}
			}
		}()
	}

	curBlocks := blocks
	var promptRes agyPromptResult
	var promptErr error
	for {
		promptRes, promptErr = client.SessionPromptWithQueued(promptCtx, ts.threadID, curBlocks, markQueued)
		// Drain every queued session/update emitted before the session/prompt reply arrived.
		client.FlushNotifs()

		if promptErr != nil || ts.inactivityTimedOut.Load() || ts.cancelRequested.Load() ||
			promptRes.StopReason == "cancelled" || promptRes.StopReason == "error" {
			break
		}
		resumePrompt, ok := s.prepareAntigravityAutoResume(promptCtx, ts, promptRes.StopReason)
		if !ok {
			break
		}
		s.reconcileAntigravityTurnTokenUsage(ts, promptRes.Usage)
		curBlocks = []map[string]any{{"type": "text", "text": resumePrompt}}
	}
	close(watchdogDone)

	finishCh := s.beginAntigravityTurnFinish(ts)
	s.completeAntigravityTurn(ts, promptRes, promptErr, false, finishCh)
	if ts.inactivityTimedOut.Load() && s.resourceTurnAllowed(ts.sessionID, "") {
		// Recycle a wedged agy child process after an inactivity timeout so the next turn starts clean.
		s.recycleAntigravityClientIf(client)
	}
}

func antigravityAutoResumePrompt(outcome *usagesvc.AntigravityTurnErrorOutcome, isOutOfTurn bool) string {
	if outcome == nil || outcome.ThreadBroken || outcome.Class == "usage_limit" {
		return ""
	}
	if p := strings.TrimSpace(outcome.ResumePrompt); p != "" {
		return p
	}
	// An out-of-turn wakeup only fires inside an already-authenticated live conversation,
	// so a 401 on its very first LLM call after a long background task is also the hourly
	// OAuth token-refresh race (google-antigravity/antigravity-cli#1091).
	if isOutOfTurn && outcome.Code == "UNAUTHENTICATED" {
		return "continue"
	}
	return ""
}

func (s *Service) prepareAntigravityAutoResume(ctx context.Context, ts *agyActiveTurnState, stopReason string) (string, bool) {
	if ts == nil || ts.autoResumed || ts.cancelRequested.Load() || ts.inactivityTimedOut.Load() || ctx.Err() != nil {
		return "", false
	}
	if !s.resourceTurnAllowed(ts.sessionID, "") {
		return "", false
	}
	outcome := inspectAntigravityTurnOutcomeFn(ts.dbPath, ts.preStepIdx, stopReason, time.Now())
	resumePrompt := antigravityAutoResumePrompt(outcome, ts.isOutOfTurn)
	if resumePrompt == "" {
		ts.preInspectedChecked = true
		ts.preInspectedOutcome = outcome
		return "", false
	}

	s.procMu.Lock()
	closed := s.closed
	s.procMu.Unlock()
	if closed {
		ts.preInspectedChecked = true
		ts.preInspectedOutcome = outcome
		return "", false
	}

	s.agyRuntimeMu.Lock()
	stillActive := s.agyActiveTurns[ts.threadID] == ts
	s.agyRuntimeMu.Unlock()
	if !stillActive || !s.resourceTurnAllowed(ts.sessionID, "") {
		return "", false
	}

	// Give agy's background OAuth refresh goroutine (browser.go) or transient edge fault
	// a brief window to settle before sending the single automatic continuation prompt.
	backoff := agyAutoResumeBackoff
	if backoff > 0 && outcome.Code != "UNAUTHENTICATED" {
		backoff = min(backoff, 500*time.Millisecond)
	}
	if backoff > 0 {
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", false
		case <-timer.C:
		}
	}
	if ts.cancelRequested.Load() || ts.inactivityTimedOut.Load() || ctx.Err() != nil {
		return "", false
	}

	ts.autoResumed = true
	ts.preInspectedChecked = false
	ts.preInspectedOutcome = nil
	if ts.dbPath != "" {
		if idx, idxErr := usagesvc.InspectAntigravityMaxStepIndex(ts.dbPath); idxErr == nil && idx >= 0 {
			ts.preStepIdx = idx
		}
	}
	ts.touchActivity()

	s.diagEvent("antigravity", "turn.auto_resume", map[string]any{
		"session_id":  ts.sessionID,
		"thread_id":   ts.threadID,
		"turn_id":     ts.turnID,
		"out_of_turn": ts.isOutOfTurn,
		"code":        outcome.Code,
		"reason":      redact.Line(outcome.Message),
	})
	return resumePrompt, true
}

func (s *Service) resetBrokenAntigravityThread(sessionID, oldThreadID string, client *agyACPClient, turns []HydrateTurn) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	if oldThreadID != "" {
		s.agyRuntimeMu.Lock()
		delete(s.agyLoadedSessions, oldThreadID)
		s.agyRuntimeMu.Unlock()
		if client != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = client.SessionClose(closeCtx, oldThreadID)
			cancel()
		}
	}
	handoffCtx := BuildPortableHistoryHandoff(
		"broken_thread_recovery",
		sessionID,
		turns,
		HandoffBudgetInput{
			TokenCap:           ResolveHandoffTokenCap(),
			ModelContextWindow: s.resolveSessionModelContextWindow(sessionID),
		},
	)
	if _, snap, _, err := s.store.UpdateSessionAny(sessionID, true, func(st *Session) bool {
		st.ClearActiveProviderThread()
		sc := st.EnsureSideChatState()
		if strings.TrimSpace(handoffCtx) != "" {
			sc.ContextFraming = "The previous Antigravity native session could not be resumed. Continue using the conversation history below as context."
			sc.ContextDigest = handoffCtx
			sc.ContextDelivered = false
		} else {
			sc.ContextFraming = ""
			sc.ContextDigest = ""
			sc.ContextDelivered = false
		}
		return true
	}); err == nil {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
}

func (s *Service) beginAntigravityTurnFinish(ts *agyActiveTurnState) chan struct{} {
	if ts == nil {
		return nil
	}
	finCh := make(chan struct{})
	s.agyRuntimeMu.Lock()
	if s.agyActiveTurns[ts.threadID] == ts {
		delete(s.agyActiveTurns, ts.threadID)
	}
	if s.agyFinishing == nil {
		s.agyFinishing = make(map[string]chan struct{})
	}
	if prev := s.agyFinishing[ts.threadID]; prev != nil {
		close(prev)
	}
	s.agyFinishing[ts.threadID] = finCh
	s.agyRuntimeMu.Unlock()
	return finCh
}

func (s *Service) endAntigravityTurnFinish(threadID string, finCh chan struct{}) {
	if finCh == nil {
		return
	}
	s.agyRuntimeMu.Lock()
	if s.agyFinishing != nil && s.agyFinishing[threadID] == finCh {
		delete(s.agyFinishing, threadID)
	}
	s.agyRuntimeMu.Unlock()
	close(finCh)
}

func (s *Service) waitAntigravityTurnFinish(threadID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	for {
		s.agyRuntimeMu.Lock()
		finCh := s.agyFinishing[threadID]
		s.agyRuntimeMu.Unlock()
		if finCh == nil {
			return
		}
		<-finCh
	}
}

func (s *Service) recordAntigravitySettledToolsLocked(threadID string, toolIDs []string) {
	if strings.TrimSpace(threadID) == "" || len(toolIDs) == 0 {
		return
	}
	if s.agyLoadedSessions == nil {
		s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := s.agyLoadedSessions[threadID]
	for _, id := range toolIDs {
		id = strings.TrimSpace(id)
		if id == "" || slices.Contains(meta.recentSettledToolIDs, id) {
			continue
		}
		meta.recentSettledToolIDs = append(meta.recentSettledToolIDs, id)
	}
	const maxRecentSettled = 64
	if len(meta.recentSettledToolIDs) > maxRecentSettled {
		meta.recentSettledToolIDs = append([]string(nil), meta.recentSettledToolIDs[len(meta.recentSettledToolIDs)-maxRecentSettled:]...)
	}
	s.agyLoadedSessions[threadID] = meta
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func readAntigravityDBTokenUsage(dbPath string) (latest TokenUsageSnapshot, cumulative TokenUsageSnapshot, stepCount int, lastStepIdx int64, hasStepIdx bool, ok bool) {
	if strings.TrimSpace(dbPath) == "" {
		return TokenUsageSnapshot{}, TokenUsageSnapshot{}, 0, -1, false, false
	}
	steps, err := usagesvc.LoadAntigravityConversationUsage(dbPath)
	if err != nil || len(steps) == 0 {
		return TokenUsageSnapshot{}, TokenUsageSnapshot{}, 0, -1, false, false
	}
	var lastNonZero *TokenUsageSnapshot
	lastStepIdx = -1
	for _, u := range steps {
		uncached := max(u.Totals.UncachedInputTokens, 0) + max(u.Totals.CacheCreationTokens, 0)
		cached := max(u.Totals.CachedInputTokens, 0)
		inTok := uncached + cached
		outTok := max(u.Totals.OutputTokens, 0)
		reasonTok := min(max(u.Totals.ReasoningTokens, 0), outTok)
		callTotal := inTok + outTok
		if callTotal <= 0 {
			continue
		}
		stepCount++
		if u.HasStepIdx {
			hasStepIdx = true
			if u.StepIdx > lastStepIdx {
				lastStepIdx = u.StepIdx
			}
		}
		cumulative.InputTokens += inTok
		cumulative.CachedInputTokens += cached
		cumulative.OutputTokens += outTok
		cumulative.ReasoningOutputTokens += reasonTok
		cumulative.TotalTokens += callTotal
		snap := TokenUsageSnapshot{
			LastTurnTotalTokens:       callTotal,
			LastInputTokens:           inTok,
			LastCachedInputTokens:     cached,
			LastOutputTokens:          outTok,
			LastReasoningOutputTokens: reasonTok,
		}
		lastNonZero = &snap
	}
	if lastNonZero == nil {
		return TokenUsageSnapshot{}, TokenUsageSnapshot{}, 0, -1, false, false
	}
	return *lastNonZero, cumulative, stepCount, lastStepIdx, hasStepIdx, true
}

func normalizeAntigravityPromptUsage(u *agyPromptUsage) (inTok, cachedTok, outTok, reasonTok, totalTok int64) {
	if u == nil {
		return 0, 0, 0, 0, 0
	}
	rawIn := max(u.InputTokens, 0)
	cachedTok = max(u.CachedReadTokens, 0)
	cacheWrite := max(u.CachedWriteTokens, 0)
	rawOut := max(u.OutputTokens, 0)
	rawThought := max(u.ThoughtTokens, 0)

	// Antigravity/Gemini prompt usage leaves cachedReadTokens out of inputTokens; auto-detect
	// both exclusive and inclusive conventions using totalTokens so cached reads are never lost.
	if cachedTok > 0 {
		if (u.TotalTokens > 0 && rawIn+cachedTok+rawOut <= u.TotalTokens+64) || rawIn < cachedTok {
			inTok = rawIn + cachedTok + cacheWrite
		} else {
			inTok = rawIn
		}
	} else {
		inTok = rawIn + cacheWrite
	}
	cachedTok = min(cachedTok, inTok)

	outTok = rawOut
	if rawThought > 0 {
		if rawThought > outTok || (u.TotalTokens > 0 && inTok+rawOut+rawThought <= u.TotalTokens+64 && inTok+rawOut < u.TotalTokens) {
			outTok = rawOut + rawThought
		}
	}
	reasonTok = min(rawThought, outTok)
	totalTok = inTok + outTok
	if totalTok <= 0 && u.TotalTokens > 0 {
		totalTok = u.TotalTokens
	}
	return inTok, cachedTok, outTok, reasonTok, totalTok
}

func (s *Service) applyAntigravityUsageUpdate(ts *agyActiveTurnState, reportedUsed, reportedSize int64) {
	if ts == nil || (reportedUsed <= 0 && reportedSize <= 0) {
		return
	}
	latest, cumulative, stepCount, lastStepIdx, hasStepIdx, dbOK := readAntigravityDBTokenUsage(ts.dbPath)

	ts.mu.Lock()
	var dbHasNewStep bool
	if dbOK && stepCount > 0 {
		if hasStepIdx {
			dbHasNewStep = lastStepIdx > ts.lastUsageStepIdx
		} else {
			dbHasNewStep = stepCount > ts.lastUsageDBSteps
		}
		if dbHasNewStep {
			ts.lastUsageDBSteps = stepCount
			if hasStepIdx && lastStepIdx > ts.lastUsageStepIdx {
				ts.lastUsageStepIdx = lastStepIdx
			}
		}
	}
	ts.mu.Unlock()

	dbMatchesReported := dbOK && stepCount > 0 && (reportedUsed <= 0 || absInt64(latest.LastTurnTotalTokens-reportedUsed) <= max(int64(64), reportedUsed/100))

	var measuredRate float64
	if dbHasNewStep && latest.LastOutputTokens > 0 {
		if tokens, decodeDur := s.consumeOutputRateWindow(ts.sessionID, latest.LastOutputTokens, latest.LastReasoningOutputTokens, time.Now()); tokens > 0 {
			measuredRate = computeRoundedTokensPerSec(tokens, decodeDur)
		}
	}

	s.tokenMu.Lock()
	prev, hasPrev := s.tokenUsageBySession[ts.sessionID]
	var ctxWin *int64
	if reportedSize > 0 {
		sz := reportedSize
		ctxWin = &sz
	} else if hasPrev && prev.ModelContextWindow != nil {
		sz := *prev.ModelContextWindow
		ctxWin = &sz
	}

	var next TokenUsageSnapshot
	if dbHasNewStep || dbMatchesReported {
		next = TokenUsageSnapshot{
			TotalTokens:               cumulative.TotalTokens,
			InputTokens:               cumulative.InputTokens,
			CachedInputTokens:         cumulative.CachedInputTokens,
			OutputTokens:              cumulative.OutputTokens,
			ReasoningOutputTokens:     cumulative.ReasoningOutputTokens,
			LastTurnTotalTokens:       latest.LastTurnTotalTokens,
			LastInputTokens:           latest.LastInputTokens,
			LastCachedInputTokens:     latest.LastCachedInputTokens,
			LastOutputTokens:          latest.LastOutputTokens,
			LastReasoningOutputTokens: latest.LastReasoningOutputTokens,
			TokensPerSecond:           prev.TokensPerSecond,
			ModelContextWindow:        ctxWin,
		}
	} else {
		// ACP usage_update carries only {used, size} with no cache/output breakdown.
		// Never fabricate 100% uncached input; keep breakdown empty until DB/step usage arrives.
		next = TokenUsageSnapshot{
			TotalTokens:           max(prev.TotalTokens, reportedUsed),
			InputTokens:           prev.InputTokens,
			CachedInputTokens:     prev.CachedInputTokens,
			OutputTokens:          prev.OutputTokens,
			ReasoningOutputTokens: prev.ReasoningOutputTokens,
			LastTurnTotalTokens:   reportedUsed,
			TokensPerSecond:       prev.TokensPerSecond,
			ModelContextWindow:    ctxWin,
		}
	}
	if measuredRate > 0 {
		next.TokensPerSecond = measuredRate
	}
	nextUsed := s.notePreCompactionFromUsageLocked(ts.sessionID, hasPrev, prev, next)
	if s.tokenUsageBySession == nil {
		s.tokenUsageBySession = make(map[string]TokenUsageSnapshot)
	}
	s.tokenUsageBySession[ts.sessionID] = next
	s.tokenMu.Unlock()
	s.fillPendingCompactionToTokens(ts.sessionID, nextUsed)

	snapCopy := cloneTokenUsage(&next)
	s.emitEvent(SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  ts.sessionID,
		ThreadID:   ts.threadID,
		TurnID:     ts.turnID,
		TokenUsage: snapCopy,
	})
}

func (s *Service) reconcileAntigravityTurnTokenUsage(ts *agyActiveTurnState, promptUsage *agyPromptUsage) {
	if ts == nil {
		return
	}
	latest, cumulative, stepCount, lastStepIdx, hasStepIdx, dbOK := readAntigravityDBTokenUsage(ts.dbPath)
	if dbOK && stepCount > 0 {
		ts.mu.Lock()
		var newStep bool
		if hasStepIdx {
			newStep = lastStepIdx > ts.lastUsageStepIdx
		} else {
			newStep = stepCount > ts.lastUsageDBSteps
		}
		if newStep {
			ts.lastUsageDBSteps = stepCount
			if hasStepIdx && lastStepIdx > ts.lastUsageStepIdx {
				ts.lastUsageStepIdx = lastStepIdx
			}
		}
		ts.mu.Unlock()

		var measuredRate float64
		if newStep && latest.LastOutputTokens > 0 {
			if tokens, decodeDur := s.consumeOutputRateWindow(ts.sessionID, latest.LastOutputTokens, latest.LastReasoningOutputTokens, time.Now()); tokens > 0 {
				measuredRate = computeRoundedTokensPerSec(tokens, decodeDur)
			}
		}

		s.tokenMu.Lock()
		prev, hasPrev := s.tokenUsageBySession[ts.sessionID]
		var ctxWin *int64
		if hasPrev && prev.ModelContextWindow != nil {
			sz := *prev.ModelContextWindow
			ctxWin = &sz
		}
		next := TokenUsageSnapshot{
			TotalTokens:               cumulative.TotalTokens,
			InputTokens:               cumulative.InputTokens,
			CachedInputTokens:         cumulative.CachedInputTokens,
			OutputTokens:              cumulative.OutputTokens,
			ReasoningOutputTokens:     cumulative.ReasoningOutputTokens,
			LastTurnTotalTokens:       latest.LastTurnTotalTokens,
			LastInputTokens:           latest.LastInputTokens,
			LastCachedInputTokens:     latest.LastCachedInputTokens,
			LastOutputTokens:          latest.LastOutputTokens,
			LastReasoningOutputTokens: latest.LastReasoningOutputTokens,
			TokensPerSecond:           prev.TokensPerSecond,
			ModelContextWindow:        ctxWin,
		}
		if measuredRate > 0 {
			next.TokensPerSecond = measuredRate
		}
		unchanged := hasPrev && tokenUsageSnapshotsEqual(prev, next)
		nextUsed := s.notePreCompactionFromUsageLocked(ts.sessionID, hasPrev, prev, next)
		if s.tokenUsageBySession == nil {
			s.tokenUsageBySession = make(map[string]TokenUsageSnapshot)
		}
		s.tokenUsageBySession[ts.sessionID] = next
		s.tokenMu.Unlock()
		s.fillPendingCompactionToTokens(ts.sessionID, nextUsed)

		if !unchanged {
			s.emitEvent(SessionEvent{
				Type:       "token_usage_updated",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				TokenUsage: cloneTokenUsage(&next),
			})
		}
		return
	}

	if promptUsage == nil || (promptUsage.InputTokens <= 0 && promptUsage.OutputTokens <= 0 && promptUsage.CachedReadTokens <= 0 && promptUsage.TotalTokens <= 0) {
		return
	}
	inTok, cachedTok, outTok, reasonTok, turnTotal := normalizeAntigravityPromptUsage(promptUsage)
	if turnTotal <= 0 {
		return
	}
	var measuredRate float64
	if outTok > 0 {
		if tokens, decodeDur := s.consumeOutputRateWindow(ts.sessionID, outTok, reasonTok, time.Now()); tokens > 0 {
			measuredRate = computeRoundedTokensPerSec(tokens, decodeDur)
		}
	}

	s.tokenMu.Lock()
	prev, hasPrev := s.tokenUsageBySession[ts.sessionID]
	nextSnap := prev
	// Accumulate session totals cleanly (if prev only held an un-broken-down usage_update seed, start from 0).
	if prev.InputTokens == 0 && prev.OutputTokens == 0 && prev.CachedInputTokens == 0 {
		nextSnap.TotalTokens = turnTotal
		nextSnap.InputTokens = inTok
		nextSnap.CachedInputTokens = cachedTok
		nextSnap.OutputTokens = outTok
		nextSnap.ReasoningOutputTokens = reasonTok
	} else {
		nextSnap.TotalTokens = prev.TotalTokens + turnTotal
		nextSnap.InputTokens = prev.InputTokens + inTok
		nextSnap.CachedInputTokens = prev.CachedInputTokens + cachedTok
		nextSnap.OutputTokens = prev.OutputTokens + outTok
		nextSnap.ReasoningOutputTokens = prev.ReasoningOutputTokens + reasonTok
	}
	// promptRes.Usage is turn-summed across all tool steps; only populate Last* context occupancy
	// when it matches a single-step turn (never overwrite usage_update with multi-step totals).
	tol := max(int64(128), prev.LastTurnTotalTokens/20)
	if prev.LastTurnTotalTokens <= 0 || turnTotal <= prev.LastTurnTotalTokens+tol {
		nextSnap.LastTurnTotalTokens = turnTotal
		nextSnap.LastInputTokens = inTok
		nextSnap.LastCachedInputTokens = cachedTok
		nextSnap.LastOutputTokens = outTok
		nextSnap.LastReasoningOutputTokens = reasonTok
	}
	if measuredRate > 0 {
		nextSnap.TokensPerSecond = measuredRate
	}
	nextUsed := s.notePreCompactionFromUsageLocked(ts.sessionID, hasPrev, prev, nextSnap)
	if s.tokenUsageBySession == nil {
		s.tokenUsageBySession = make(map[string]TokenUsageSnapshot)
	}
	s.tokenUsageBySession[ts.sessionID] = nextSnap
	s.tokenMu.Unlock()
	s.fillPendingCompactionToTokens(ts.sessionID, nextUsed)

	s.emitEvent(SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  ts.sessionID,
		ThreadID:   ts.threadID,
		TurnID:     ts.turnID,
		TokenUsage: cloneTokenUsage(&nextSnap),
	})
}

func tokenUsageSnapshotsEqual(a, b TokenUsageSnapshot) bool {
	if a.TotalTokens != b.TotalTokens ||
		a.InputTokens != b.InputTokens ||
		a.CachedInputTokens != b.CachedInputTokens ||
		a.OutputTokens != b.OutputTokens ||
		a.ReasoningOutputTokens != b.ReasoningOutputTokens ||
		a.LastTurnTotalTokens != b.LastTurnTotalTokens ||
		a.LastInputTokens != b.LastInputTokens ||
		a.LastCachedInputTokens != b.LastCachedInputTokens ||
		a.LastOutputTokens != b.LastOutputTokens ||
		a.LastReasoningOutputTokens != b.LastReasoningOutputTokens ||
		a.TokensPerSecond != b.TokensPerSecond {
		return false
	}
	if (a.ModelContextWindow == nil) != (b.ModelContextWindow == nil) {
		return false
	}
	if a.ModelContextWindow != nil && *a.ModelContextWindow != *b.ModelContextWindow {
		return false
	}
	return true
}

func (s *Service) healAntigravityHydratedTokenUsage(sess Session, threadID string, cur *TokenUsageSnapshot) *TokenUsageSnapshot {
	needsHeal := cur == nil ||
		(cur.LastTurnTotalTokens > 0 && cur.LastCachedInputTokens == 0 && cur.LastOutputTokens == 0) ||
		(cur.LastCachedInputTokens > cur.LastInputTokens) ||
		(cur.ModelContextWindow != nil && *cur.ModelContextWindow > 0 && cur.LastTurnTotalTokens > *cur.ModelContextWindow)
	if !needsHeal {
		return cur
	}
	dbPath, _ := s.resolveAntigravityWireFiles(sess, threadID)
	latest, cumulative, stepCount, _, _, ok := readAntigravityDBTokenUsage(dbPath)
	if !ok || stepCount == 0 {
		return cur
	}
	healed := &TokenUsageSnapshot{
		TotalTokens:               cumulative.TotalTokens,
		InputTokens:               cumulative.InputTokens,
		CachedInputTokens:         cumulative.CachedInputTokens,
		OutputTokens:              cumulative.OutputTokens,
		ReasoningOutputTokens:     cumulative.ReasoningOutputTokens,
		LastTurnTotalTokens:       latest.LastTurnTotalTokens,
		LastInputTokens:           latest.LastInputTokens,
		LastCachedInputTokens:     latest.LastCachedInputTokens,
		LastOutputTokens:          latest.LastOutputTokens,
		LastReasoningOutputTokens: latest.LastReasoningOutputTokens,
	}
	if cur != nil {
		healed.TokensPerSecond = cur.TokensPerSecond
		if cur.ModelContextWindow != nil && *cur.ModelContextWindow > 0 {
			w := *cur.ModelContextWindow
			healed.ModelContextWindow = &w
		}
	}
	if healed.ModelContextWindow == nil {
		if w := defaultAntigravityContextWindow(sess.UserSelection.Model); w > 0 {
			healed.ModelContextWindow = &w
		}
	}
	s.tokenMu.Lock()
	if s.tokenUsageBySession == nil {
		s.tokenUsageBySession = make(map[string]TokenUsageSnapshot)
	}
	s.tokenUsageBySession[sess.ID] = *cloneTokenUsage(healed)
	s.tokenMu.Unlock()
	return healed
}

func (s *Service) completeAntigravityTurn(ts *agyActiveTurnState, promptRes agyPromptResult, promptErr error, superseded bool, finishCh chan struct{}) {
	var releaseFinishOnce sync.Once
	releaseFinish := func() {
		releaseFinishOnce.Do(func() {
			s.endAntigravityTurnFinish(ts.threadID, finishCh)
		})
	}
	defer releaseFinish()

	s.reconcileAntigravityTurnTokenUsage(ts, promptRes.Usage)
	resourcePaused := !s.resourceTurnAllowed(ts.sessionID, "")

	turnStatus := "completed"
	sessionStatus := "idle"
	errMsg := ""
	inactivityTimedOut := ts.inactivityTimedOut.Load()
	var inspectedOutcome *usagesvc.AntigravityTurnErrorOutcome

	switch {
	case inactivityTimedOut:
		turnStatus = "failed"
		sessionStatus = "error"
		errMsg = fmt.Sprintf("Antigravity turn timed out after %v of inactivity.", agyPromptInactivityTimeout)
	case promptRes.StopReason == "cancelled" || errors.Is(promptErr, context.Canceled):
		turnStatus = "interrupted"
		sessionStatus = "interrupted"
	case promptErr != nil:
		turnStatus = "failed"
		sessionStatus = "error"
		errMsg = promptErr.Error()
		if isAntigravityAuthRequiredError(promptErr) {
			s.agyRuntimeMu.Lock()
			cacheToRemove := s.clearAntigravityAccountMetadataLocked()
			s.agyLastErr = errMsg
			s.agyRuntimeMu.Unlock()
			if cacheToRemove != "" {
				_ = os.Remove(cacheToRemove)
			}
			s.maybeBroadcastAntigravityStatus(context.Background())
		}
	default:
		if !superseded {
			var outcome *usagesvc.AntigravityTurnErrorOutcome
			if ts.preInspectedChecked {
				outcome = ts.preInspectedOutcome
			} else {
				outcome = inspectAntigravityTurnOutcomeFn(ts.dbPath, ts.preStepIdx, promptRes.StopReason, time.Now())
			}
			if outcome != nil {
				inspectedOutcome = outcome
				turnStatus = "failed"
				sessionStatus = "error"
				errMsg = outcome.Message
			}
		}
	}

	// Background commands and async subagents already spawned in Antigravity keep running
	// even if a subsequent model/API step fails (e.g. malformed function call or transient
	// upstream error), unless the turn was cancelled, timed out, disconnected, or reset.
	preserveBackground := turnStatus == "completed" ||
		(turnStatus == "failed" && promptErr == nil && !inactivityTimedOut && (inspectedOutcome == nil || !inspectedOutcome.ThreadBroken))
	detachedRefs, settledToolIDs, convBusy := s.finalizeAntigravityTurnItems(ts, promptRes, promptErr, preserveBackground)

	latestStepIdx := int64(-1)
	if ts.dbPath != "" {
		if idx, idxErr := usagesvc.InspectAntigravityMaxStepIndex(ts.dbPath); idxErr == nil && idx >= 0 {
			latestStepIdx = idx
		}
	}

	var tailRefs []*agyDetachedToolRef
	var subagentWatchRefs []*agyDetachedToolRef
	armedEarlyWakeup := false
	s.agyRuntimeMu.Lock()
	if len(detachedRefs) > 0 {
		if s.agyDetachedTools == nil {
			s.agyDetachedTools = make(map[string]map[string]*agyDetachedToolRef)
		}
		byTool := s.agyDetachedTools[ts.threadID]
		if byTool == nil {
			byTool = make(map[string]*agyDetachedToolRef, len(detachedRefs))
			s.agyDetachedTools[ts.threadID] = byTool
		}
		for _, ptr := range detachedRefs {
			if ptr == nil {
				continue
			}
			if prev := byTool[ptr.toolCallID]; prev != nil && prev.tailCancel != nil {
				prev.tailCancel()
			}
			if ptr.item.Kind == "command" && (ptr.dbPath != "" || !ptr.isDaemon) {
				tailRefs = append(tailRefs, ptr)
			} else if ptr.item.Kind == "subagent" && (ptr.asyncSubagent || hasAntigravityAsyncChildThreads(ptr.item)) {
				subagentWatchRefs = append(subagentWatchRefs, ptr)
			}
			byTool[ptr.toolCallID] = ptr
		}
	}
	if len(settledToolIDs) > 0 {
		s.recordAntigravitySettledToolsLocked(ts.threadID, settledToolIDs)
	}
	if latestStepIdx >= 0 || (!superseded && turnStatus == "completed" && len(detachedRefs) == 0 && convBusy && ts.dbPath != "" && agyOutOfTurnWakeupGrace > 0) {
		if s.agyLoadedSessions == nil {
			s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
		}
		meta, hasMeta := s.agyLoadedSessions[ts.threadID]
		if !hasMeta {
			meta.lastKnownStepIdx = -1
		}
		if latestStepIdx > meta.lastKnownStepIdx {
			meta.lastKnownStepIdx = latestStepIdx
		}
		// If a turn returned end_turn right as a background tool already settled and
		// queued a wakeup turn in the trajectory DB, arm pendingWakeup so the session never
		// drops to Recents before the out-of-turn wakeup begins (including back-to-back out-of-turn wakeups).
		if !resourcePaused && !superseded && turnStatus == "completed" && len(detachedRefs) == 0 && convBusy && ts.dbPath != "" && agyOutOfTurnWakeupGrace > 0 {
			now := time.Now()
			if !now.Before(meta.suppressOutOfTurnUntil) {
				meta.pendingWakeupSessionID = ts.sessionID
				meta.pendingWakeupUntil = now.Add(agyOutOfTurnWakeupGrace)
				if agyPromptInactivityTimeout > 0 {
					meta.pendingWakeupMaxUntil = now.Add(agyPromptInactivityTimeout)
				} else {
					meta.pendingWakeupMaxUntil = time.Time{}
				}
				meta.pendingWakeupDBPath = ts.dbPath
				meta.pendingWakeupStepIdx = ts.preStepIdx
				armedEarlyWakeup = true
			}
		}
		s.agyLoadedSessions[ts.threadID] = meta
	}
	s.agyRuntimeMu.Unlock()
	for _, ptr := range tailRefs {
		s.startAntigravityDetachedLogTailer(ptr)
	}
	for _, ptr := range subagentWatchRefs {
		s.startAntigravityDetachedSubagentWatcher(ptr)
	}

	s.batcher.FlushTurn(ts.sessionID, ts.turnID)
	s.cancelPendingRequestsForTurn(ts.sessionID, ts.turnID, "cancelled")
	var elapsedMs int64
	if ts.isOutOfTurn && ts.outOfTurnSlotEpoch > 0 {
		elapsedMs = s.completeTurnRuntimeWithEpoch(ts.sessionID, ts.turnID, ts.outOfTurnSlotEpoch)
	} else {
		elapsedMs = s.completeTurnRuntime(ts.sessionID, ts.turnID)
	}

	// Match T3 Code ProviderTurnStartService.ts:1877-1890 (delivery.unsent): if a turn carrying
	// inline handoff context failed before the model produced any assistant/tool output, restore
	// ContextDelivered=false so the next retry still delivers the portable conversation history.
	if ts.deliveredInlineContext && promptErr != nil && turnStatus == "failed" && !ts.isOutOfTurn {
		ts.mu.Lock()
		hasModelOutput := false
		for _, it := range ts.items {
			if it.Kind != "user" && it.Kind != "error" {
				hasModelOutput = true
				break
			}
		}
		ts.mu.Unlock()
		if !hasModelOutput {
			_, _, _ = s.store.UpdateSession(ts.sessionID, func(st *Session) {
				if st.SideChat != nil && strings.TrimSpace(st.SideChat.ContextDigest) != "" {
					st.SideChat.ContextDelivered = false
				}
			})
		}
	}

	// Commit prompt instruction delivery state only when the turn succeeded, preserving any
	// compaction that arrived mid-turn (matching T3 Code adapter.ts:8928).
	if turnStatus == "completed" && !ts.isOutOfTurn {
		s.agyRuntimeMu.Lock()
		if meta, ok := s.agyLoadedSessions[ts.threadID]; ok {
			if ts.pendingInstState != nil {
				stCopy := *ts.pendingInstState
				meta.deliveredInstState = &stCopy
			}
			if ts.pendingRuntimeInfo != "" {
				meta.deliveredRuntimeInfo = ts.pendingRuntimeInfo
			}
			if meta.deliveredCompactionSeq < ts.observedCompactionSq {
				meta.deliveredCompactionSeq = ts.observedCompactionSq
			}
			s.agyLoadedSessions[ts.threadID] = meta
		}
		s.agyRuntimeMu.Unlock()
	}

	nowMs := time.Now().UnixMilli()
	if elapsedMs <= 0 && nowMs > ts.startedAtMs {
		elapsedMs = nowMs - ts.startedAtMs
	}

	ts.mu.Lock()
	finalItems := make([]TurnItem, len(ts.items))
	for i, it := range ts.items {
		finalItems[i] = cloneTurnItem(it)
	}
	cumDiff := strings.Join(ts.cumulativeDif, "\n")
	ts.mu.Unlock()

	// Persist completed turn into local session history (skip empty superseded out-of-turn shells).
	persistTurn := !ts.isOutOfTurn || len(finalItems) > 0 || errMsg != ""
	var completedTurn HydrateTurn
	if persistTurn {
		hist := s.loadAntigravitySessionData(ts.sessionID)
		hist.ThreadID = ts.threadID
		if cumDiff != "" {
			if hist.TurnDiff != "" {
				hist.TurnDiff = truncateHeadTailUTF8Bytes(hist.TurnDiff+"\n"+cumDiff, maxTurnDiffBytes)
			} else {
				hist.TurnDiff = truncateHeadTailUTF8Bytes(cumDiff, maxTurnDiffBytes)
			}
		}
		if u := s.tokenUsageForSession(ts.sessionID); u != nil {
			hist.TokenUsage = u
		}
		completedTurn = HydrateTurn{
			TurnID:        ts.turnID,
			Status:        turnStatus,
			StartedAtMs:   ts.startedAtMs,
			CompletedAtMs: nowMs,
			DurationMs:    elapsedMs,
			ErrorMessage:  errMsg,
			Items:         finalItems,
		}
		hist.Turns = append(hist.Turns, completedTurn)
		hist.Turns, _ = dedupeAntigravityTranscriptShadowTurns(hist.Turns, ts.threadID)
		s.saveAntigravitySessionData(ts.sessionID, hist)
		if inspectedOutcome != nil && inspectedOutcome.ThreadBroken && !superseded && !resourcePaused {
			s.resetBrokenAntigravityThread(ts.sessionID, ts.threadID, ts.client, hist.Turns)
		}
	} else if inspectedOutcome != nil && inspectedOutcome.ThreadBroken && !superseded && !resourcePaused {
		hist := s.loadAntigravitySessionData(ts.sessionID)
		s.resetBrokenAntigravityThread(ts.sessionID, ts.threadID, ts.client, hist.Turns)
	}

	sess, _, foundSess := s.store.FindSessionAny(ts.sessionID)
	hasBgWork := s.hasAntigravityBackgroundWorkForSession(ts.sessionID, time.Now())
	willDrainQueue := !resourcePaused && !superseded && !hasBgWork && s.hasQueuedTurns(ts.sessionID) &&
		(turnStatus == "completed" || (turnStatus == "interrupted" && s.hasQueuedPriorityTurn(ts.sessionID)))

	var tr *activeTurnTracking
	var agyOutcome TurnOutcome
	schedHandlesPostTurn := false
	if !superseded {
		tr = s.takeTurnTracking(ts.sessionID)
		agyOutcome = s.buildTurnOutcome(ts.sessionID, ts.turnID, turnStatus, errMsg, elapsedMs, tr, sess)
		if inactivityTimedOut {
			agyOutcome.IsTransientFault = true
		}
		if inspectedOutcome != nil {
			if inspectedOutcome.Class == "usage_limit" {
				agyOutcome.IsRateLimited = true
			}
			if inspectedOutcome.Retryable {
				agyOutcome.IsTransientFault = true
			}
		}
		if agyOutcome.AssistantText == "" {
			for _, item := range finalItems {
				if item.Kind == "assistant" && item.Text != "" {
					agyOutcome.AssistantText = item.Text
				}
			}
		}
		schedHandlesPostTurn = !resourcePaused && foundSess && !(hasBgWork && turnStatus == "completed") &&
			s.HookChain() != nil && (!allSchedulersNil(&sess) || agyOutcome.IsRateLimited || agyOutcome.IsTransientFault)
	}

	holdRunning := false
	if foundSess && !superseded {
		if !(hasBgWork && preserveBackground) && !schedHandlesPostTurn {
			s.clearTurnCycleStartedAt(ts.sessionID)
		}
		holdRunning = s.beginPostTurnSettlement(turnCompletionState{
			sessionID:      ts.sessionID,
			turnID:         ts.turnID,
			turnStatus:     turnStatus,
			terminalStatus: sessionStatus,
			errMsg:         errMsg,
			suppressUnread: turnStatus == "interrupted" || willDrainQueue || hasBgWork || sess.IsHiddenChild(),
			skipUnread:     !persistTurn,
			markSideChat:   persistTurn && turnStatus == "completed",
		}, willDrainQueue, schedHandlesPostTurn)
	}

	var eventTurnItems []TurnItem
	if foundSess && len(finalItems) > 0 && persistTurn {
		if trimmed, _ := trimHydrateTurnsToBudget(sess, "", []HydrateTurn{completedTurn}, 256*1024); len(trimmed) == 1 {
			eventTurnItems = trimmed[0].Items
		}
	}

	bgState := s.backgroundTaskStateForSession(ts.sessionID)
	willContinue := holdRunning || (preserveBackground && (bgState.count > 0 || bgState.wakeupPending))
	s.emitResourceSessionEvent(EngineAntigravity, SessionEvent{
		Type:                    "turn_completed",
		SessionID:               ts.sessionID,
		ThreadID:                ts.threadID,
		TurnID:                  ts.turnID,
		Status:                  turnStatus,
		DurationMs:              elapsedMs,
		CompletedAtMs:           nowMs,
		Error:                   errMsg,
		WillContinue:            willContinue,
		BackgroundTaskCount:     bgState.count,
		BackgroundWakeupPending: bgState.wakeupPending,
		TurnItems:               eventTurnItems,
	})
	// Release the per-thread finish barrier after session status, index notification, and
	// turn_completed are emitted so subsequent detached-tool/wakeup updates cannot interleave.
	releaseFinish()
	if armedEarlyWakeup {
		s.ensureAntigravityPendingWakeupWatcher(ts.sessionID)
	}

	s.diagEvent("antigravity", "turn.completed", map[string]any{
		"session_id":     ts.sessionID,
		"thread_id":      ts.threadID,
		"turn_id":        ts.turnID,
		"status":         turnStatus,
		"duration_ms":    elapsedMs,
		"items":          len(finalItems),
		"out_of_turn":    ts.isOutOfTurn,
		"detached_tools": len(detachedRefs),
		"error":          redact.Line(errMsg),
	})

	if superseded {
		return
	}
	if resourcePaused || !s.resourceTurnAllowed(ts.sessionID, "") {
		if ts.resourceDiagnosticID != "" {
			if promptRes.StopReason != "end_turn" {
				agyOutcome.Status = "failed"
			}
			agyOutcome.AssistantText = resourceDiagnosticAnswer(finalItems)
			go s.completeResourceDiagnostic(ts.sessionID, ts.threadID, ts.resourceDiagnosticID, agyOutcome)
		}
		return
	}

	if hasBgWork && turnStatus == "completed" && !superseded {
		// Finite detached background tasks are still running and will wake this session up.
		// Hold scheduler settlement and turn-cycle reset until the session truly finishes.
		return
	}
	if schedHandlesPostTurn {
		retryPrompt := ""
		if tr != nil {
			retryPrompt = tr.prompt
		}
		s.scheduleTurnSettled(ts.sessionID, agyOutcome, retryPrompt, willDrainQueue)
		return
	}

	if willDrainQueue {
		go s.drainNextQueuedTurn(ts.sessionID)
	}
}

func (s *Service) runAntigravityOutOfTurnMonitor(
	outCtx context.Context,
	outCancel context.CancelFunc,
	client *agyACPClient,
	ts *agyActiveTurnState,
) {
	defer close(ts.doneCh)
	defer outCancel()

	nextDelay := func() time.Duration {
		if s.pendingCountForSession(ts.sessionID) > 0 {
			return agyOutOfTurnBusyRecheckInterval
		}
		ts.mu.Lock()
		hasOpenFG := ts.hasOpenForegroundToolsLocked()
		sawAnswer := ts.sawAssistantAfterTool
		ts.mu.Unlock()
		if hasOpenFG {
			return agyOutOfTurnBusyRecheckInterval
		}
		if sawAnswer {
			return agyOutOfTurnPostAnswerSettleDelay
		}
		return agyOutOfTurnNoAnswerSettleDelay
	}

	initDelay := nextDelay()
	if initDelay <= 0 {
		initDelay = 10 * time.Millisecond
	}
	timer := time.NewTimer(initDelay)
	defer timer.Stop()

	resetTimer := func(d time.Duration) {
		if d <= 0 {
			d = 10 * time.Millisecond
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}

	for {
		select {
		case reason := <-ts.outOfTurnFinishCh:
			if client != nil && reason != "disconnected" {
				client.FlushNotifs()
			}
			finishCh := s.beginAntigravityTurnFinish(ts)
			switch reason {
			case "superseded":
				s.completeAntigravityTurn(ts, agyPromptResult{StopReason: "end_turn"}, nil, true, finishCh)
			case "interrupted":
				s.completeAntigravityTurn(ts, agyPromptResult{StopReason: "cancelled"}, context.Canceled, false, finishCh)
			default:
				s.completeAntigravityTurn(ts, agyPromptResult{}, errors.New("antigravity ACP connection closed"), false, finishCh)
			}
			return

		case <-outCtx.Done():
			finishCh := s.beginAntigravityTurnFinish(ts)
			s.completeAntigravityTurn(ts, agyPromptResult{StopReason: "cancelled"}, context.Canceled, false, finishCh)
			return

		case <-ts.outOfTurnSignalCh:
			resetTimer(nextDelay())

		case <-timer.C:
			if s.pendingCountForSession(ts.sessionID) > 0 {
				ts.touchActivity()
				resetTimer(agyOutOfTurnBusyRecheckInterval)
				continue
			}
			if ts.hasOpenForegroundTools() {
				// Pause inactivity timeout while foreground tools/subagents are running (matches T3 Code).
				ts.touchActivity()
				resetTimer(agyOutOfTurnBusyRecheckInterval)
				continue
			}

			ts.mu.Lock()
			sawAnswer := ts.sawAssistantAfterTool
			ts.mu.Unlock()
			wantQuiet := agyOutOfTurnNoAnswerSettleDelay
			if sawAnswer {
				wantQuiet = agyOutOfTurnPostAnswerSettleDelay
			}
			last := time.Unix(0, ts.lastActivityNano.Load())
			if elapsed := time.Since(last); elapsed < wantQuiet {
				resetTimer(wantQuiet - elapsed)
				continue
			}

			if busy, known := inspectAntigravityConversationBusyFn(ts.dbPath, ts.preStepIdx); known && busy {
				if timeout := agyPromptInactivityTimeout; timeout > 0 && time.Since(last) >= timeout {
					ts.inactivityTimedOut.Store(true)
					if client != nil {
						_ = client.SessionCancel(ts.threadID)
					}
					finishCh := s.beginAntigravityTurnFinish(ts)
					s.completeAntigravityTurn(ts, agyPromptResult{}, errors.New("inactivity timeout"), false, finishCh)
					if s.resourceTurnAllowed(ts.sessionID, "") {
					s.recycleAntigravityClientIf(client)
					}
					return
				}
				resetTimer(agyOutOfTurnBusyRecheckInterval)
				continue
			}

			if client != nil {
				client.FlushNotifs()
			}
			if ts.hasOpenForegroundTools() || s.pendingCountForSession(ts.sessionID) > 0 {
				resetTimer(nextDelay())
				continue
			}
			if time.Since(time.Unix(0, ts.lastActivityNano.Load())) < wantQuiet {
				resetTimer(nextDelay())
				continue
			}
			promptRes := agyPromptResult{StopReason: "end_turn"}
			var promptErr error
			if client != nil {
				if resumePrompt, ok := s.prepareAntigravityAutoResume(outCtx, ts, "end_turn"); ok {
					promptRes, promptErr = client.SessionPrompt(outCtx, ts.threadID, []map[string]any{{"type": "text", "text": resumePrompt}})
					client.FlushNotifs()
				}
			}
			finishCh := s.beginAntigravityTurnFinish(ts)
			s.completeAntigravityTurn(ts, promptRes, promptErr, false, finishCh)
			return
		}
	}
}

func (s *Service) ensureAntigravityOutOfTurnState(threadID string) *agyActiveTurnState {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return nil
	}
	s.procMu.Lock()
	closed := s.closed
	s.procMu.Unlock()
	if closed {
		return nil
	}

	// Fast path: check existing active turn or loading/suppression fence.
	s.agyRuntimeMu.Lock()
	if existing := s.agyActiveTurns[tid]; existing != nil {
		readyCh := existing.readyCh
		s.agyRuntimeMu.Unlock()
		if readyCh != nil {
			<-readyCh
		}
		return existing
	}
	if s.agyLoadingSessions[tid] > 0 {
		s.agyRuntimeMu.Unlock()
		return nil
	}
	if meta, ok := s.agyLoadedSessions[tid]; ok && time.Now().Before(meta.suppressOutOfTurnUntil) {
		s.agyRuntimeMu.Unlock()
		return nil
	}
	client := s.antigravityClientForThreadLocked(tid)
	s.agyRuntimeMu.Unlock()
	if client == nil {
		return nil
	}

	sess, proj, ok := s.store.FindSessionByThreadID(tid)
	if !ok || sess.ResourcePaused() {
		return nil
	}
	if s.hasActiveOrStartingTurn(sess.ID) {
		return nil
	}

	dbPath := ""
	preStepIdx := int64(-1)
	s.agyRuntimeMu.Lock()
	if meta, ok := s.agyLoadedSessions[tid]; ok && meta.lastKnownStepIdx >= 0 {
		preStepIdx = meta.lastKnownStepIdx
	}
	s.agyRuntimeMu.Unlock()
	if client.spec.ACPDir != "" && isSafeAntigravityThreadID(tid) {
		dbPath = filepath.Join(client.spec.ACPDir, "conversations", tid+".db")
		if preStepIdx < 0 {
			if idx, idxErr := usagesvc.InspectAntigravityMaxStepIndex(dbPath); idxErr == nil {
				preStepIdx = idx
			}
		}
	}

	turnID := newID("turn")
	nowMs := time.Now().UnixMilli()
	outCtx, outCancel := context.WithCancel(context.Background())
	readyCh := make(chan struct{})
	ts := &agyActiveTurnState{
		client:            client,
		sessionID:         sess.ID,
		threadID:          tid,
		turnID:            turnID,
		projectRoot:       proj.RootPath,
		startedAtMs:       nowMs,
		preStepIdx:        preStepIdx,
		lastUsageStepIdx:  preStepIdx,
		dbPath:            dbPath,
		toolIdxByID:       make(map[string]int),
		editPatchCache:    make(map[string]agyCachedEditDiff),
		doneCh:            make(chan struct{}),
		readyCh:           readyCh,
		isOutOfTurn:       true,
		outOfTurnSignalCh: make(chan struct{}, 1),
		outOfTurnFinishCh: make(chan string, 1),
		cancelPrompt: func() {
			_ = client.SessionCancel(tid)
			outCancel()
		},
	}
	ts.touchActivity()

	s.agyRuntimeMu.Lock()
	if existing := s.agyActiveTurns[tid]; existing != nil {
		exReady := existing.readyCh
		s.agyRuntimeMu.Unlock()
		outCancel()
		if exReady != nil {
			<-exReady
		}
		return existing
	}
	if s.agyLoadingSessions[tid] > 0 || s.antigravityClientForThreadLocked(tid) != client {
		s.agyRuntimeMu.Unlock()
		outCancel()
		return nil
	}
	if meta, ok := s.agyLoadedSessions[tid]; ok && time.Now().Before(meta.suppressOutOfTurnUntil) {
		s.agyRuntimeMu.Unlock()
		outCancel()
		return nil
	}
	if s.agyActiveTurns == nil {
		s.agyActiveTurns = make(map[string]*agyActiveTurnState)
	}
	s.agyActiveTurns[tid] = ts
	if meta, ok := s.agyLoadedSessions[tid]; ok && (meta.pendingWakeupSessionID != "" || !meta.pendingWakeupUntil.IsZero()) {
		meta.clearPendingWakeup()
		s.agyLoadedSessions[tid] = meta
	}
	s.agyRuntimeMu.Unlock()

	turnStartedAt := s.resolveTurnStartedAt(sess.ID, true, nowMs)
	ts.outOfTurnSlotEpoch = s.markTurnSlotActive(sess.ID)
	s.startOutOfTurnRuntime(sess.ID, turnID)
	s.clearHeldTurnCompletion(sess.ID)

	if _, snap, uErr := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
	}); uErr == nil {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}

	s.emitEvent(SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  tid,
		TurnID:    turnID,
		Status:    "inProgress",
	})
	close(readyCh)

	s.diagEvent("antigravity", "turn.out_of_turn_started", map[string]any{
		"session_id": sess.ID,
		"thread_id":  tid,
		"turn_id":    turnID,
	})

	go s.runAntigravityOutOfTurnMonitor(outCtx, outCancel, client, ts)
	return ts
}

func (s *Service) updatePersistedAntigravityTurnItem(sessionID, turnID string, updated TurnItem) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(turnID) == "" || strings.TrimSpace(updated.ID) == "" {
		return
	}
	hist := s.loadAntigravitySessionData(sessionID)
	changed := false
	for i := range hist.Turns {
		if hist.Turns[i].TurnID != turnID {
			continue
		}
		for j := range hist.Turns[i].Items {
			if hist.Turns[i].Items[j].ID == updated.ID {
				hist.Turns[i].Items[j] = cloneTurnItem(updated)
				changed = true
				break
			}
		}
		break
	}
	if changed {
		s.saveAntigravitySessionData(sessionID, hist)
	}
}

func (s *Service) handleAntigravityDetachedToolUpdate(threadID string, raw json.RawMessage) bool {
	var u agyRawToolUpdate
	if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
		return false
	}

	s.agyRuntimeMu.Lock()
	byTool := s.agyDetachedTools[threadID]
	ref := byTool[u.ToolCallID]
	if ref == nil {
		s.agyRuntimeMu.Unlock()
		return false
	}
	prev := cloneTurnItem(ref.item)
	var cachedEdit *agyCachedEditDiff
	if ref.cachedEdit != nil {
		cp := *ref.cachedEdit
		cachedEdit = &cp
	}
	projectRoot := ref.projectRoot
	sessionID := ref.sessionID
	turnID := ref.turnID
	dbPath := ref.dbPath
	preStepIdx := ref.preStepIdx
	isDaemon := ref.isDaemon
	s.agyRuntimeMu.Unlock()

	if u.Title != nil {
		bounded := boundAntigravityToolText(*u.Title, agyToolTextLimit)
		u.Title = &bounded
	}
	if len(u.RawInput) > 0 {
		if extractAntigravityToolIsDaemon(u.RawInput) {
			isDaemon = true
		}
		u.RawInput = sanitizeAntigravityJSONPayload(u.RawInput, agyPayloadTextBudget)
	}
	if len(u.RawOutput) > 0 {
		u.RawOutput = sanitizeAntigravityJSONPayload(u.RawOutput, agyPayloadTextBudget)
	}
	if len(u.Content) > 0 {
		u.Content = sanitizeAntigravityJSONPayload(u.Content, 32_000)
	}
	if len(u.Meta) > 0 {
		u.Meta = sanitizeAntigravityMetaMap(u.Meta)
	}

	merged, _, newCachedEdit := mergeAntigravityToolItemWithEditCache(prev, u, projectRoot, cachedEdit)
	settled := merged.Status == "completed" || merged.Status == "failed" || merged.Status == "declined" || merged.Status == "interrupted"
	if settled && merged.DurationMs <= 0 {
		merged.DurationMs = s.takeThoughtDurationMs(sessionID, turnID, merged.ID)
		if merged.DurationMs <= 0 && merged.StartedAtMs > 0 {
			if dur := time.Now().UnixMilli() - merged.StartedAtMs; dur > 0 {
				merged.DurationMs = dur
			}
		}
	}
	if settled && (merged.Kind == "subagent" || merged.Kind == "collab") && dbPath != "" {
		if launches, lErr := inspectAntigravitySubagentRecordsFn(dbPath, preStepIdx); lErr == nil && len(launches) > 0 {
			if merged.Kind == "subagent" && merged.Status == "completed" {
				if s.reconcileAntigravitySubagentFromDB(dbPath, merged.StartedAtMs, &merged, launches, make(map[string]bool)) {
					settled = false
				} else if hasAntigravityAsyncChildThreads(merged) {
					s.syncAntigravitySubagentSessions(sessionID, threadID, turnID, merged.StartedAtMs, &merged)
				}
			} else {
				s.enrichAntigravitySubagentItem(sessionID, threadID, turnID, merged.StartedAtMs, merged.Status, &merged, launches, make(map[string]bool))
			}
		}
	}

	var activeOutOfTurn *agyActiveTurnState
	var tailCancel context.CancelFunc
	var watchSubagentRef *agyDetachedToolRef
	bgCountChanged := false
	hasRemainingNonDaemonBg := false
	wakeupDBPath := ""
	wakeupStepIdx := int64(-1)
	if !settled && merged.Kind == "subagent" && hasAntigravityAsyncChildThreads(merged) {
		if created, _ := s.syncAntigravitySubagentSessions(sessionID, threadID, turnID, merged.StartedAtMs, &merged); created {
			bgCountChanged = true
		}
	}
	s.agyRuntimeMu.Lock()
	if curByTool := s.agyDetachedTools[threadID]; curByTool != nil {
		if settled {
			if curRef := curByTool[u.ToolCallID]; curRef != nil {
				tailCancel = curRef.tailCancel
				if !curRef.isDaemon {
					bgCountChanged = true
				}
				if merged.Output == "" && curRef.item.Output != "" {
					merged.Output = curRef.item.Output
				}
			}
			delete(curByTool, u.ToolCallID)
			if len(curByTool) == 0 {
				delete(s.agyDetachedTools, threadID)
			}
			s.recordAntigravitySettledToolsLocked(threadID, []string{u.ToolCallID})
		} else if curRef := curByTool[u.ToolCallID]; curRef != nil {
			wasDaemon := curRef.isDaemon
			if merged.Output == prev.Output && len(curRef.item.Output) > len(prev.Output) {
				merged.Output = curRef.item.Output
			}
			hadProgress := merged.Output != curRef.item.Output || merged.Text != curRef.item.Text
			curRef.item = cloneTurnItem(merged)
			curRef.isDaemon = curRef.isDaemon || isDaemon
			if merged.Kind == "subagent" && hasAntigravityAsyncChildThreads(merged) {
				curRef.asyncSubagent = true
				if curRef.tailCancel == nil {
					watchSubagentRef = curRef
				}
			}
			if hadProgress {
				curRef.lastOutputAt = time.Now()
				if curRef.stalledSinceMs != 0 {
					curRef.stalledSinceMs = 0
					bgCountChanged = true
				}
			}
			if !wasDaemon && curRef.isDaemon {
				curRef.stalledSinceMs = 0
				bgCountChanged = true
			}
			if newCachedEdit != nil {
				cp := *newCachedEdit
				curRef.cachedEdit = &cp
			}
		}
	}
	for _, byTool := range s.agyDetachedTools {
		for _, r := range byTool {
			if r != nil && !r.isDaemon && r.sessionID == sessionID {
				hasRemainingNonDaemonBg = true
				break
			}
		}
		if hasRemainingNonDaemonBg {
			break
		}
	}
	armedPendingWakeup := false
	if settled {
		curTS := s.agyActiveTurns[threadID]
		if curTS != nil && curTS.isOutOfTurn {
			activeOutOfTurn = curTS
		} else if curTS == nil && !isDaemon && sessionID != "" && agyOutOfTurnWakeupGrace > 0 {
			if s.agyLoadedSessions == nil {
				s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
			}
			meta, hasMeta := s.agyLoadedSessions[threadID]
			if !hasMeta {
				meta.lastKnownStepIdx = -1
			}
			now := time.Now()
			if !now.Before(meta.suppressOutOfTurnUntil) {
				meta.pendingWakeupSessionID = sessionID
				meta.pendingWakeupUntil = now.Add(agyOutOfTurnWakeupGrace)
				if agyPromptInactivityTimeout > 0 {
					meta.pendingWakeupMaxUntil = now.Add(agyPromptInactivityTimeout)
				} else {
					meta.pendingWakeupMaxUntil = time.Time{}
				}
				meta.pendingWakeupDBPath = dbPath
				stepIdx := max(meta.lastKnownStepIdx, preStepIdx)
				meta.pendingWakeupStepIdx = stepIdx
				s.agyLoadedSessions[threadID] = meta
				armedPendingWakeup = true
				wakeupDBPath = dbPath
				wakeupStepIdx = stepIdx
			}
		}
	}
	s.agyRuntimeMu.Unlock()
	if tailCancel != nil {
		tailCancel()
	}
	if watchSubagentRef != nil {
		s.startAntigravityDetachedSubagentWatcher(watchSubagentRef)
	}
	// If the last finite detached background tool just settled and the conversation DB already
	// confirms an active wakeup/planner turn, promote directly to out-of-turn running state before
	// emitting a BackgroundTaskCount=0 + idle index snapshot so the sidebar never flickers to Recents.
	promotedOutOfTurn := false
	if armedPendingWakeup && !hasRemainingNonDaemonBg && wakeupDBPath != "" {
		if busy, known := inspectAntigravityConversationBusyFn(wakeupDBPath, wakeupStepIdx); known && busy {
			if s.ensureAntigravityOutOfTurnState(threadID) != nil {
				promotedOutOfTurn = true
			}
		}
	}
	if armedPendingWakeup && !promotedOutOfTurn {
		s.ensureAntigravityPendingWakeupWatcher(sessionID)
	}
	if !armedPendingWakeup && !hasRemainingNonDaemonBg && activeOutOfTurn == nil && bgCountChanged {
		s.clearIdleAntigravityCycles([]string{sessionID})
	}
	if bgCountChanged && !promotedOutOfTurn {
		s.notifyBackgroundWorkChanged()
	}
	if activeOutOfTurn != nil {
		activeOutOfTurn.touchActivity()
		activeOutOfTurn.mu.Lock()
		activeOutOfTurn.sawAssistantAfterTool = false
		activeOutOfTurn.sawUsageAfterAssistant = false
		activeOutOfTurn.mu.Unlock()
		activeOutOfTurn.signalOutOfTurn()
	}

	s.updatePersistedAntigravityTurnItem(sessionID, turnID, merged)

	cp := cloneTurnItem(merged)
	if settled {
		ref.emitMu.Lock()
		ref.settled = true
		if merged.Kind == "subagent" {
			s.emitEvent(SessionEvent{
				Type:       "subagent_updated",
				SessionID:  sessionID,
				ThreadID:   threadID,
				TurnID:     turnID,
				ItemID:     cp.ID,
				Status:     cp.Status,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		} else {
			s.emitEvent(SessionEvent{
				Type:       "item_completed",
				SessionID:  sessionID,
				ThreadID:   threadID,
				TurnID:     turnID,
				ItemID:     cp.ID,
				Status:     cp.Kind,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		}
		ref.emitMu.Unlock()
		return true
	}
	switch {
	case merged.Kind == "subagent":
		s.emitEvent(SessionEvent{
			Type:       "subagent_updated",
			SessionID:  sessionID,
			ThreadID:   threadID,
			TurnID:     turnID,
			ItemID:     cp.ID,
			Status:     cp.Status,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
	case merged.Kind == "command" && len(merged.Output) > len(prev.Output) && strings.HasPrefix(merged.Output, prev.Output):
		ref.emitMu.Lock()
		if !ref.settled {
			s.emitEvent(SessionEvent{
				Type:      "command_output_delta",
				SessionID: sessionID,
				ThreadID:  threadID,
				TurnID:    turnID,
				ItemID:    cp.ID,
				Delta:     merged.Output[len(prev.Output):],
			})
		}
		ref.emitMu.Unlock()
	}
	return true
}

func (s *Service) settleAntigravityDetachedTools(threadID, status string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	var refs []*agyDetachedToolRef
	hadNonDaemon := false
	s.agyRuntimeMu.Lock()
	if byTool := s.agyDetachedTools[tid]; len(byTool) > 0 {
		for _, ref := range byTool {
			if ref != nil {
				refs = append(refs, ref)
				if !ref.isDaemon {
					hadNonDaemon = true
				}
			}
		}
		delete(s.agyDetachedTools, tid)
	}
	s.agyRuntimeMu.Unlock()
	for _, ref := range refs {
		if ref.tailCancel != nil {
			ref.tailCancel()
		}
	}
	if hadNonDaemon {
		s.notifyBackgroundWorkChanged()
	}

	nowMs := time.Now().UnixMilli()
	for _, ref := range refs {
		it := cloneTurnItem(ref.item)
		it.Status = status
		if it.Kind == "subagent" {
			if it.CompletedAtMs <= 0 {
				it.CompletedAtMs = nowMs
			}
			for j := range it.Subagents {
				if IsSubagentActiveStatus(it.Subagents[j].Status) || it.Subagents[j].Status == "" {
					it.Subagents[j].Status = status
					if it.Subagents[j].CompletedAtMs <= 0 {
						it.Subagents[j].CompletedAtMs = nowMs
					}
					if strings.TrimSpace(it.Subagents[j].ThreadID) != "" {
						if it.Subagents[j].Result == "" {
							if resText := s.summarizeAntigravitySubagentTranscript(it.Subagents[j].ThreadID); resText != "" {
								it.Subagents[j].Result = resText
							}
						}
						s.upsertAntigravityChildSubagentSession(ref.sessionID, tid, ref.turnID, it.StartedAtMs, &it.Subagents[j])
					}
				}
			}
		}
		if it.DurationMs <= 0 && it.StartedAtMs > 0 && nowMs > it.StartedAtMs {
			it.DurationMs = nowMs - it.StartedAtMs
		}
		s.updatePersistedAntigravityTurnItem(ref.sessionID, ref.turnID, it)
		cp := cloneTurnItem(it)
		ref.emitMu.Lock()
		ref.settled = true
		if it.Kind == "subagent" {
			s.emitEvent(SessionEvent{
				Type:       "subagent_updated",
				SessionID:  ref.sessionID,
				ThreadID:   tid,
				TurnID:     ref.turnID,
				ItemID:     cp.ID,
				Status:     cp.Status,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		} else {
			s.emitEvent(SessionEvent{
				Type:       "item_completed",
				SessionID:  ref.sessionID,
				ThreadID:   tid,
				TurnID:     ref.turnID,
				ItemID:     cp.ID,
				Status:     cp.Kind,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		}
		ref.emitMu.Unlock()
	}
}

func (s *Service) timeoutAntigravityDetachedTool(ref *agyDetachedToolRef, reason string) {
	if ref == nil {
		return
	}
	tid := strings.TrimSpace(ref.threadID)
	toolCallID := strings.TrimSpace(ref.toolCallID)
	if tid == "" || toolCallID == "" {
		return
	}

	var tailCancel context.CancelFunc
	var curClient *agyACPClient
	var it TurnItem
	otherFiniteOnThread := false
	otherFiniteOnSession := false
	sessionID := ref.sessionID
	turnID := ref.turnID

	s.agyRuntimeMu.Lock()
	byTool := s.agyDetachedTools[tid]
	if byTool == nil || byTool[toolCallID] != ref {
		s.agyRuntimeMu.Unlock()
		return
	}
	tailCancel = ref.tailCancel
	curClient = ref.client
	if curClient == nil {
		curClient = s.antigravityClientForThreadLocked(tid)
	}
	it = cloneTurnItem(ref.item)
	delete(byTool, toolCallID)
	if len(byTool) == 0 {
		delete(s.agyDetachedTools, tid)
	}
	s.recordAntigravitySettledToolsLocked(tid, []string{toolCallID})

	for _, r := range s.agyDetachedTools[tid] {
		if r != nil && !r.isDaemon {
			otherFiniteOnThread = true
			break
		}
	}
	for _, m := range s.agyDetachedTools {
		for _, r := range m {
			if r != nil && !r.isDaemon && r.sessionID == sessionID {
				otherFiniteOnSession = true
				break
			}
		}
		if otherFiniteOnSession {
			break
		}
	}
	if !otherFiniteOnThread {
		if s.agyLoadedSessions == nil {
			s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
		}
		meta := s.agyLoadedSessions[tid]
		meta.suppressOutOfTurnUntil = time.Now().Add(3 * time.Second)
		meta.clearPendingWakeup()
		s.agyLoadedSessions[tid] = meta
	}
	s.agyRuntimeMu.Unlock()

	if tailCancel != nil {
		tailCancel()
	}

	nowMs := time.Now().UnixMilli()
	it.Status = "failed"
	if it.DurationMs <= 0 && it.StartedAtMs > 0 && nowMs > it.StartedAtMs {
		it.DurationMs = nowMs - it.StartedAtMs
	}
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		if strings.TrimSpace(it.Output) != "" {
			it.Output = truncateHeadTailUTF8Bytes(strings.TrimRight(it.Output, "\n")+"\n\n"+trimmed, maxItemOutputBytes)
		} else {
			it.Output = trimmed
		}
	}
	s.updatePersistedAntigravityTurnItem(sessionID, turnID, it)

	cp := cloneTurnItem(it)
	ref.emitMu.Lock()
	ref.settled = true
	s.emitEvent(SessionEvent{
		Type:       "item_completed",
		SessionID:  sessionID,
		ThreadID:   tid,
		TurnID:     turnID,
		ItemID:     cp.ID,
		Status:     cp.Kind,
		Text:       cp.Text,
		DurationMs: cp.DurationMs,
		Item:       &cp,
	})
	ref.emitMu.Unlock()

	if !otherFiniteOnSession && sessionID != "" {
		s.clearIdleAntigravityCycles([]string{sessionID})
	}
	s.notifyBackgroundWorkChanged()

	if !otherFiniteOnThread && curClient != nil {
		_ = curClient.SessionCancel(tid)
	}
}

func (s *Service) startAntigravityDetachedLogTailer(ref *agyDetachedToolRef) {
	if ref == nil || ref.toolCallID == "" {
		return
	}
	if ref.isDaemon && ref.dbPath == "" {
		return
	}
	interval := agyDetachedLogTailInterval
	if interval <= 0 {
		return
	}
	tailCtx, cancel := context.WithCancel(context.Background())
	s.agyRuntimeMu.Lock()
	byTool := s.agyDetachedTools[ref.threadID]
	if byTool == nil || byTool[ref.toolCallID] != ref {
		s.agyRuntimeMu.Unlock()
		cancel()
		return
	}
	ref.tailCancel = cancel
	sessionID := ref.sessionID
	threadID := ref.threadID
	turnID := ref.turnID
	toolCallID := ref.toolCallID
	dbPath := ref.dbPath
	preStepIdx := ref.preStepIdx
	s.agyRuntimeMu.Unlock()

	go func() {
		defer cancel()
		var logPath string
		var offset int64
		var initializedLog bool
		const maxChunkBytes = 32 * 1024

		pollOnce := func() (bool, time.Duration) {
			wantInterval := interval
			s.agyRuntimeMu.Lock()
			stillActive := s.agyDetachedTools[threadID] != nil && s.agyDetachedTools[threadID][toolCallID] == ref
			isDaemon := false
			if stillActive {
				isDaemon = ref.isDaemon
			}
			s.agyRuntimeMu.Unlock()
			if !stillActive {
				return false, wantInterval
			}

			readNewBytes := false
			if dbPath != "" {
				if logPath == "" {
					if logs, err := inspectAntigravityBackgroundTaskLogsFn(dbPath, preStepIdx); err == nil {
						logPath = logs[toolCallID]
					}
				}
				if logPath != "" {
					if fi, err := os.Stat(logPath); err == nil {
						size := fi.Size()
						modTime := fi.ModTime()
						if size < offset {
							offset = 0
						}
						if !initializedLog && size == 0 {
							initializedLog = true
						}
						if size > offset {
							if f, err := os.Open(logPath); err == nil {
								isInitialRead := !initializedLog
								initializedLog = true
								toRead := size - offset
								if toRead > maxChunkBytes {
									// Skip ahead if a burst wrote far more than one chunk so we stay near the live tail.
									offset = size - maxChunkBytes
									toRead = maxChunkBytes
								}
								buf := make([]byte, toRead)
								n, rErr := f.ReadAt(buf, offset)
								_ = f.Close()
								if n > 0 || rErr == nil {
									offset += int64(n)
									if n > 0 {
										now := time.Now()
										// On the initial read of a pre-existing task log, seed lastOutputAt from
										// the file's real ModTime instead of resetting the stall clock to now.
										outputAt := now
										if isInitialRead && !modTime.IsZero() && modTime.Before(now) {
											outputAt = modTime
										} else {
											readNewBytes = true
										}
										delta := sanitizeAntigravityTaskLogDelta(buf[:n])
										clearedStall := false
										ref.emitMu.Lock()
										if ref.settled {
											ref.emitMu.Unlock()
											return false, wantInterval
										}
										s.agyRuntimeMu.Lock()
										if s.agyDetachedTools[threadID] == nil || s.agyDetachedTools[threadID][toolCallID] != ref {
											s.agyRuntimeMu.Unlock()
											ref.emitMu.Unlock()
											return false, wantInterval
										}
										if isInitialRead {
											if !ref.startedAt.IsZero() && outputAt.Before(ref.startedAt) {
												outputAt = ref.startedAt
											}
											ref.lastOutputAt = outputAt
										} else {
											ref.lastOutputAt = now
											if ref.stalledSinceMs != 0 {
												ref.stalledSinceMs = 0
												clearedStall = true
											}
										}
										if delta != "" {
											ref.item.Output = truncateHeadTailUTF8Bytes(ref.item.Output+delta, maxItemOutputBytes)
										}
										s.agyRuntimeMu.Unlock()
										if delta != "" {
											s.emitEvent(SessionEvent{
												Type:      "command_output_delta",
												SessionID: sessionID,
												ThreadID:  threadID,
												TurnID:    turnID,
												ItemID:    toolCallID,
												Delta:     delta,
											})
										}
										ref.emitMu.Unlock()
										if clearedStall {
											s.notifyIndexChanged(s.withPendingCounts(s.store.Snapshot()))
										}
									}
								}
							}
						}
					}
				}
			}

			if isDaemon {
				return true, wantInterval
			}

			now := time.Now()
			var startedAt, lastOutputAt time.Time
			var wasStalled bool
			s.agyRuntimeMu.Lock()
			if s.agyDetachedTools[threadID] == nil || s.agyDetachedTools[threadID][toolCallID] != ref {
				s.agyRuntimeMu.Unlock()
				return false, wantInterval
			}
			if ref.isDaemon {
				s.agyRuntimeMu.Unlock()
				return true, wantInterval
			}
			if ref.startedAt.IsZero() {
				ref.startedAt = now
			}
			if ref.lastOutputAt.IsZero() {
				ref.lastOutputAt = now
			}
			startedAt = ref.startedAt
			lastOutputAt = ref.lastOutputAt
			wasStalled = ref.stalledSinceMs != 0
			s.agyRuntimeMu.Unlock()

			silentFor := now.Sub(lastOutputAt)
			totalElapsed := now.Sub(startedAt)

			if stallTimeout := agyDetachedCommandStallTimeout; stallTimeout > 0 && silentFor >= stallTimeout {
				s.timeoutAntigravityDetachedTool(ref, fmt.Sprintf("Background command timed out after %v without output.", stallTimeout))
				return false, wantInterval
			}
			if maxDur := agyDetachedCommandMaxDuration; maxDur > 0 && totalElapsed >= maxDur {
				s.timeoutAntigravityDetachedTool(ref, fmt.Sprintf("Background command timed out after %v.", maxDur))
				return false, wantInterval
			}

			if warnAfter := agyDetachedCommandStallWarnAfter; warnAfter > 0 && silentFor >= warnAfter && !readNewBytes {
				becameStalled := false
				if !wasStalled {
					s.agyRuntimeMu.Lock()
					if s.agyDetachedTools[threadID] != nil && s.agyDetachedTools[threadID][toolCallID] == ref && !ref.isDaemon && ref.stalledSinceMs == 0 {
						ref.stalledSinceMs = lastOutputAt.UnixMilli()
						becameStalled = true
					}
					s.agyRuntimeMu.Unlock()
				}
				if becameStalled {
					s.notifyIndexChanged(s.withPendingCounts(s.store.Snapshot()))
				}
				if backoff := agyDetachedLogTailBackoffInterval; backoff > interval {
					wantInterval = backoff
				}
			}
			if stallTimeout := agyDetachedCommandStallTimeout; stallTimeout > 0 {
				if rem := stallTimeout - silentFor; rem > 0 && rem < wantInterval {
					wantInterval = max(rem, 10*time.Millisecond)
				}
			}
			if maxDur := agyDetachedCommandMaxDuration; maxDur > 0 {
				if rem := maxDur - totalElapsed; rem > 0 && rem < wantInterval {
					wantInterval = max(rem, 10*time.Millisecond)
				}
			}
			return true, wantInterval
		}

		keepGoing, currentInterval := pollOnce()
		if !keepGoing {
			return
		}
		ticker := time.NewTicker(currentInterval)
		defer ticker.Stop()
		for {
			select {
			case <-tailCtx.Done():
				return
			case <-ticker.C:
				ok, nextInterval := pollOnce()
				if !ok {
					return
				}
				if nextInterval != currentInterval {
					currentInterval = nextInterval
					ticker.Reset(currentInterval)
				}
			}
		}
	}()
}

// sanitizeAntigravityTaskLogDelta normalizes raw PTY task logs into clean UTF-8 lines,
// stripping ANSI CSI/OSC escape sequences and spinner-only carriage-return frames.
func sanitizeAntigravityTaskLogDelta(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var cleaned strings.Builder
	cleaned.Grow(len(raw))
	for i := 0; i < len(raw); {
		b := raw[i]
		if b == 0x1b && i+1 < len(raw) {
			next := raw[i+1]
			if next == '[' {
				i += 2
				for i < len(raw) && !(raw[i] >= 0x40 && raw[i] <= 0x7e) {
					i++
				}
				if i < len(raw) {
					i++
				}
				continue
			}
			if next == ']' {
				i += 2
				for i < len(raw) {
					if raw[i] == 0x07 {
						i++
						break
					}
					if raw[i] == 0x1b && i+1 < len(raw) && raw[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				continue
			}
		}
		if b == '\r' {
			if i+1 < len(raw) && raw[i+1] == '\n' {
				cleaned.WriteByte('\n')
				i += 2
				continue
			}
			cleaned.WriteByte('\n')
			i++
			continue
		}
		cleaned.WriteByte(b)
		i++
	}
	s := strings.ToValidUTF8(cleaned.String(), "")
	lines := strings.Split(s, "\n")
	var kept []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if isSpinnerOnlyLine(trimmed) {
			continue
		}
		kept = append(kept, line)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "\n") + "\n"
}

func isSpinnerOnlyLine(s string) bool {
	for _, r := range s {
		switch {
		case r >= 0x2800 && r <= 0x28ff: // Braille spinner frames (gh, npm, etc.)
		case r == '|' || r == '/' || r == '-' || r == '\\' || r == '.' || r == ' ':
		default:
			return false
		}
	}
	return true
}

func antigravitySiblingDBPath(parentDBPath, childConvID string) string {
	parentDBPath = strings.TrimSpace(parentDBPath)
	childConvID = strings.TrimSpace(childConvID)
	if parentDBPath == "" || !isSafeAntigravityThreadID(childConvID) {
		return ""
	}
	return filepath.Join(filepath.Dir(parentDBPath), childConvID+".db")
}

func (s *Service) upsertAntigravityChildSubagentSession(
	parentSessionID, parentThreadID, parentTurnID string,
	fallbackStartMs int64,
	sub *SubagentStateMeta,
) (created bool, changed bool) {
	if s == nil || sub == nil || strings.TrimSpace(sub.ThreadID) == "" || strings.TrimSpace(parentSessionID) == "" {
		return false, false
	}
	convID := strings.TrimSpace(sub.ThreadID)
	status := strings.ToLower(strings.TrimSpace(sub.Status))
	if status == "" {
		status = SubagentStatusRunning
	}
	if sub.SubagentID == "" || !strings.Contains(sub.SubagentID, convID) {
		sub.SubagentID = "antigravity:" + convID
	}
	if sub.Title == "" {
		sub.Title = FormatSubagentDisplayTitle("", sub.Role, sub.Message, convID)
	}
	startMs := firstNonZeroInt64(sub.StartedAtMs, fallbackStartMs)
	completedMs := sub.CompletedAtMs
	if IsSubagentSettledStatus(status) && completedMs <= 0 {
		completedMs = time.Now().UnixMilli()
		sub.CompletedAtMs = completedMs
	}
	childSess, _, wasCreated, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
		ParentSessionID: parentSessionID,
		ParentThreadID:  parentThreadID,
		ParentTurnID:    parentTurnID,
		ThreadID:        convID,
		SubagentID:      sub.SubagentID,
		Role:            sub.Role,
		Title:           sub.Title,
		Origin:          SubagentOriginProviderNative,
		Model:           sub.Model,
		Status:          status,
		Prompt:          sub.Message,
		Result:          sub.Result,
		StartedAtMs:     startMs,
		CompletedAtMs:   completedMs,
	})
	if uErr != nil {
		return false, false
	}
	prevSessID := sub.SessionID
	sub.SessionID = childSess.ID
	if childSess.UserSelection.Driver != DriverACP || childSess.UserSelection.ProviderInstanceID != "acp:antigravity" {
		_, _, _ = s.store.UpdateSession(childSess.ID, func(st *Session) {
			st.UserSelection.Driver = DriverACP
			st.UserSelection.ProviderInstanceID = "acp:antigravity"
		})
	}
	return wasCreated, wasCreated || prevSessID != sub.SessionID
}

func (s *Service) syncAntigravitySubagentSessions(
	parentSessionID, parentThreadID, parentTurnID string,
	fallbackStartMs int64,
	it *TurnItem,
) (anyCreated bool, anyChanged bool) {
	if it == nil || len(it.Subagents) == 0 {
		return false, false
	}
	for i := range it.Subagents {
		if strings.TrimSpace(it.Subagents[i].ThreadID) == "" {
			continue
		}
		created, changed := s.upsertAntigravityChildSubagentSession(parentSessionID, parentThreadID, parentTurnID, fallbackStartMs, &it.Subagents[i])
		if created {
			anyCreated = true
		}
		if changed {
			anyChanged = true
		}
	}
	return anyCreated, anyChanged
}

func computeAggregateAntigravitySubagentStatus(subs []SubagentStateMeta) (status string, anyActive bool, allWaiting bool) {
	if len(subs) == 0 {
		return SubagentStatusCompleted, false, false
	}
	var runningCount, waitingCount, failedCount, interruptedCount, completedCount int
	for _, sub := range subs {
		switch strings.ToLower(strings.TrimSpace(sub.Status)) {
		case SubagentStatusSpawning, SubagentStatusRunning, "":
			runningCount++
		case SubagentStatusWaiting:
			waitingCount++
		case SubagentStatusFailed:
			failedCount++
		case SubagentStatusInterrupted:
			interruptedCount++
		default:
			completedCount++
		}
	}
	if runningCount > 0 {
		return SubagentStatusRunning, true, false
	}
	if waitingCount > 0 {
		return SubagentStatusWaiting, true, true
	}
	if failedCount > 0 && completedCount == 0 {
		return SubagentStatusFailed, false, false
	}
	if interruptedCount > 0 && completedCount == 0 && failedCount == 0 {
		return SubagentStatusInterrupted, false, false
	}
	return SubagentStatusCompleted, false, false
}

func (s *Service) startAntigravityDetachedSubagentWatcher(ref *agyDetachedToolRef) {
	if ref == nil || ref.toolCallID == "" {
		return
	}
	interval := agyDetachedSubagentPollInterval
	if interval <= 0 {
		return
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	s.agyRuntimeMu.Lock()
	byTool := s.agyDetachedTools[ref.threadID]
	if byTool == nil || byTool[ref.toolCallID] != ref {
		s.agyRuntimeMu.Unlock()
		cancel()
		return
	}
	ref.tailCancel = cancel
	sessionID := ref.sessionID
	threadID := ref.threadID
	turnID := ref.turnID
	toolCallID := ref.toolCallID
	dbPath := ref.dbPath
	preStepIdx := ref.preStepIdx
	s.agyRuntimeMu.Unlock()

	go func() {
		defer cancel()
		waitingSince := make(map[string]time.Time)
		waitingStep := make(map[string]int64)

		pollOnce := func() (bool, time.Duration) {
			wantInterval := interval
			s.agyRuntimeMu.Lock()
			stillActive := s.agyDetachedTools[threadID] != nil && s.agyDetachedTools[threadID][toolCallID] == ref
			var itemSnapshot TurnItem
			var startedAt time.Time
			var prevStalledMs int64
			if stillActive {
				itemSnapshot = cloneTurnItem(ref.item)
				startedAt = ref.startedAt
				prevStalledMs = ref.stalledSinceMs
			}
			s.agyRuntimeMu.Unlock()
			if !stillActive {
				return false, wantInterval
			}

			now := time.Now()
			nowMs := now.UnixMilli()
			if startedAt.IsZero() {
				if itemSnapshot.StartedAtMs > 0 {
					startedAt = time.UnixMilli(itemSnapshot.StartedAtMs)
				} else {
					startedAt = now
				}
			}

			hardTimedOut := agyDetachedCommandMaxDuration > 0 && now.Sub(startedAt) >= agyDetachedCommandMaxDuration
			itemChanged := false
			indexDirty := false

			for i := range itemSnapshot.Subagents {
				sub := &itemSnapshot.Subagents[i]
				if IsSubagentSettledStatus(sub.Status) {
					continue
				}
				childID := strings.TrimSpace(sub.ThreadID)
				if childID == "" {
					if hardTimedOut {
						sub.Status = SubagentStatusFailed
						sub.CompletedAtMs = nowMs
						itemChanged = true
					}
					continue
				}
				if hardTimedOut {
					sub.Status = SubagentStatusFailed
					sub.CompletedAtMs = nowMs
					if sub.Result == "" {
						if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
							sub.Result = resText
						}
					}
					s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
					itemChanged = true
					indexDirty = true
					continue
				}

				childDB := antigravitySiblingDBPath(dbPath, childID)
				st := inspectAntigravityConversationStateFn(childDB, -1)
				if !st.Known {
					childStart := startedAt
					if sub.StartedAtMs > 0 {
						childStart = time.UnixMilli(sub.StartedAtMs)
					}
					if agyDetachedSubagentSpawnGrace > 0 && now.Sub(childStart) < agyDetachedSubagentSpawnGrace {
						continue
					}
					// Child DB never appeared within spawn grace; settle cleanly so background count cannot leak.
					sub.Status = SubagentStatusCompleted
					sub.CompletedAtMs = nowMs
					if sub.Result == "" {
						if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
							sub.Result = resText
						}
					}
					s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
					itemChanged = true
					indexDirty = true
					continue
				}

				if !st.Busy {
					delete(waitingSince, childID)
					delete(waitingStep, childID)
					nextStatus := SubagentStatusCompleted
					if st.Failed {
						nextStatus = SubagentStatusFailed
					}
					sub.Status = nextStatus
					sub.CompletedAtMs = nowMs
					if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
						sub.Result = resText
					}
					s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
					itemChanged = true
					indexDirty = true
					continue
				}

				// Child is still busy; detect persistent WAITING(9) approval stalls.
				if st.WaitingApproval {
					prevStep, seen := waitingStep[childID]
					if !seen || prevStep != st.MaxStepIdx {
						waitingStep[childID] = st.MaxStepIdx
						waitingSince[childID] = now
					}
					if now.Sub(waitingSince[childID]) >= agyDetachedSubagentWaitingGrace && sub.Status != SubagentStatusWaiting {
						sub.Status = SubagentStatusWaiting
						s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
						itemChanged = true
						indexDirty = true
					}
				} else {
					delete(waitingSince, childID)
					delete(waitingStep, childID)
					if sub.Status == SubagentStatusWaiting {
						sub.Status = SubagentStatusRunning
						s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, itemSnapshot.StartedAtMs, sub)
						itemChanged = true
						indexDirty = true
					}
				}
			}

			aggStatus, anyActive, allWaiting := computeAggregateAntigravitySubagentStatus(itemSnapshot.Subagents)
			if itemSnapshot.Status != aggStatus {
				itemSnapshot.Status = aggStatus
				itemChanged = true
			}

			if anyActive {
				nextStalledMs := int64(0)
				if allWaiting {
					if prevStalledMs > 0 {
						nextStalledMs = prevStalledMs
					} else {
						nextStalledMs = nowMs
					}
					if backoff := agyDetachedSubagentBackoffInterval; backoff > interval {
						wantInterval = backoff
					}
				}
				stallChanged := nextStalledMs != prevStalledMs
				if itemChanged || stallChanged {
					ref.emitMu.Lock()
					if ref.settled {
						ref.emitMu.Unlock()
						return false, wantInterval
					}
					s.agyRuntimeMu.Lock()
					if s.agyDetachedTools[threadID] == nil || s.agyDetachedTools[threadID][toolCallID] != ref {
						s.agyRuntimeMu.Unlock()
						ref.emitMu.Unlock()
						return false, wantInterval
					}
					ref.item = cloneTurnItem(itemSnapshot)
					ref.stalledSinceMs = nextStalledMs
					if itemChanged {
						ref.lastOutputAt = now
					}
					s.agyRuntimeMu.Unlock()
					if itemChanged {
						s.updatePersistedAntigravityTurnItem(sessionID, turnID, itemSnapshot)
						cp := cloneTurnItem(itemSnapshot)
						s.emitEvent(SessionEvent{
							Type:       "subagent_updated",
							SessionID:  sessionID,
							ThreadID:   threadID,
							TurnID:     turnID,
							ItemID:     cp.ID,
							Status:     cp.Status,
							Text:       cp.Text,
							DurationMs: cp.DurationMs,
							Item:       &cp,
						})
					}
					ref.emitMu.Unlock()
					if indexDirty || stallChanged {
						s.notifyIndexChanged(s.withPendingCounts(s.store.Snapshot()))
					}
				}
				return true, wantInterval
			}

			// All children in this detached subagent item have settled!
			if itemSnapshot.CompletedAtMs <= 0 {
				itemSnapshot.CompletedAtMs = nowMs
			}
			if itemSnapshot.DurationMs <= 0 && itemSnapshot.StartedAtMs > 0 && nowMs > itemSnapshot.StartedAtMs {
				itemSnapshot.DurationMs = nowMs - itemSnapshot.StartedAtMs
			}

			var activeOutOfTurn *agyActiveTurnState
			hasRemainingNonDaemonBg := false
			armedPendingWakeup := false
			wakeupDBPath := ""
			wakeupStepIdx := int64(-1)
			removed := false

			s.agyRuntimeMu.Lock()
			if curByTool := s.agyDetachedTools[threadID]; curByTool != nil && curByTool[toolCallID] == ref {
				removed = true
				delete(curByTool, toolCallID)
				if len(curByTool) == 0 {
					delete(s.agyDetachedTools, threadID)
				}
				s.recordAntigravitySettledToolsLocked(threadID, []string{toolCallID})
			}
			for _, m := range s.agyDetachedTools {
				for _, r := range m {
					if r != nil && !r.isDaemon && r.sessionID == sessionID {
						hasRemainingNonDaemonBg = true
						break
					}
				}
				if hasRemainingNonDaemonBg {
					break
				}
			}
			if removed {
				curTS := s.agyActiveTurns[threadID]
				if curTS != nil && curTS.isOutOfTurn {
					activeOutOfTurn = curTS
				} else if curTS == nil && !ref.isDaemon && sessionID != "" && agyOutOfTurnWakeupGrace > 0 {
					if s.agyLoadedSessions == nil {
						s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
					}
					meta, hasMeta := s.agyLoadedSessions[threadID]
					if !hasMeta {
						meta.lastKnownStepIdx = -1
					}
					if !now.Before(meta.suppressOutOfTurnUntil) {
						meta.pendingWakeupSessionID = sessionID
						meta.pendingWakeupUntil = now.Add(agyOutOfTurnWakeupGrace)
						if agyPromptInactivityTimeout > 0 {
							meta.pendingWakeupMaxUntil = now.Add(agyPromptInactivityTimeout)
						} else {
							meta.pendingWakeupMaxUntil = time.Time{}
						}
						meta.pendingWakeupDBPath = dbPath
						stepIdx := max(meta.lastKnownStepIdx, preStepIdx)
						meta.pendingWakeupStepIdx = stepIdx
						s.agyLoadedSessions[threadID] = meta
						armedPendingWakeup = true
						wakeupDBPath = dbPath
						wakeupStepIdx = stepIdx
					}
				}
			}
			s.agyRuntimeMu.Unlock()
			if !removed {
				return false, wantInterval
			}

			promotedOutOfTurn := false
			if armedPendingWakeup && !hasRemainingNonDaemonBg && wakeupDBPath != "" {
				if busy, known := inspectAntigravityConversationBusyFn(wakeupDBPath, wakeupStepIdx); known && busy {
					if s.ensureAntigravityOutOfTurnState(threadID) != nil {
						promotedOutOfTurn = true
					}
				}
			}
			if armedPendingWakeup && !promotedOutOfTurn {
				s.ensureAntigravityPendingWakeupWatcher(sessionID)
			}
			if !armedPendingWakeup && !hasRemainingNonDaemonBg && activeOutOfTurn == nil {
				s.clearIdleAntigravityCycles([]string{sessionID})
			}
			if !promotedOutOfTurn {
				s.notifyBackgroundWorkChanged()
			}
			if activeOutOfTurn != nil {
				activeOutOfTurn.touchActivity()
				activeOutOfTurn.mu.Lock()
				activeOutOfTurn.sawAssistantAfterTool = false
				activeOutOfTurn.sawUsageAfterAssistant = false
				activeOutOfTurn.mu.Unlock()
				activeOutOfTurn.signalOutOfTurn()
			}

			s.updatePersistedAntigravityTurnItem(sessionID, turnID, itemSnapshot)
			cp := cloneTurnItem(itemSnapshot)
			ref.emitMu.Lock()
			if !ref.settled {
				ref.settled = true
				s.emitEvent(SessionEvent{
					Type:       "subagent_updated",
					SessionID:  sessionID,
					ThreadID:   threadID,
					TurnID:     turnID,
					ItemID:     cp.ID,
					Status:     cp.Status,
					Text:       cp.Text,
					DurationMs: cp.DurationMs,
					Item:       &cp,
				})
			}
			ref.emitMu.Unlock()
			return false, wantInterval
		}

		keepGoing, currentInterval := pollOnce()
		if !keepGoing {
			return
		}
		ticker := time.NewTicker(currentInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				ok, nextInterval := pollOnce()
				if !ok {
					return
				}
				if nextInterval != currentInterval {
					currentInterval = nextInterval
					ticker.Reset(currentInterval)
				}
			}
		}
	}()
}

func isAntigravitySubagentPlaceholderTitle(s string) bool {
	trimmed := strings.TrimRight(strings.ToLower(strings.TrimSpace(s)), "? ")
	switch trimmed {
	case "", "antigravity subagent", "antigravity subagent batch",
		"invoke_subagent", "run invoke_subagent", "running invoke_subagent",
		"start_subagent", "run start_subagent", "running start_subagent":
		return true
	default:
		return false
	}
}

func (s *Service) reconcileAntigravitySubagentFromDB(
	dbPath string,
	turnStartedAtMs int64,
	it *TurnItem,
	launches []usagesvc.AntigravitySubagentLaunch,
	used map[string]bool,
) bool {
	if it == nil || len(launches) == 0 {
		return false
	}
	bound := s.bindAntigravitySubagentLaunches(it, turnStartedAtMs, SubagentStatusRunning, launches, used)
	if !bound && !hasAntigravityAsyncChildThreads(*it) {
		return false
	}
	now := time.Now()
	nowMs := now.UnixMilli()
	anyActive := false
	for j := range it.Subagents {
		sub := &it.Subagents[j]
		childID := strings.TrimSpace(sub.ThreadID)
		if childID == "" {
			continue
		}
		if sub.Status == SubagentStatusFailed || sub.Status == SubagentStatusInterrupted || sub.Status == "declined" {
			continue
		}
		childDB := antigravitySiblingDBPath(dbPath, childID)
		st := inspectAntigravityConversationStateFn(childDB, -1)
		if st.Known && !st.Busy {
			if st.Failed {
				sub.Status = SubagentStatusFailed
			} else {
				sub.Status = SubagentStatusCompleted
			}
			if sub.CompletedAtMs <= 0 {
				sub.CompletedAtMs = nowMs
			}
			if sub.Result == "" {
				if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			continue
		}
		if (st.Known && st.Busy) || (bound && dbPath != "") {
			childStart := time.UnixMilli(firstNonZeroInt64(sub.StartedAtMs, it.StartedAtMs, turnStartedAtMs))
			if st.Busy || agyDetachedSubagentSpawnGrace <= 0 || now.Sub(childStart) < agyDetachedSubagentSpawnGrace {
				anyActive = true
				sub.Status = SubagentStatusRunning
				sub.CompletedAtMs = 0
				continue
			}
		}
		sub.Status = SubagentStatusCompleted
		if sub.CompletedAtMs <= 0 {
			sub.CompletedAtMs = nowMs
		}
		if sub.Result == "" {
			if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
				sub.Result = resText
			}
		}
	}
	if anyActive {
		it.Status = "running"
		it.CompletedAtMs = 0
		it.DurationMs = 0
		return true
	}
	aggStatus, _, _ := computeAggregateAntigravitySubagentStatus(it.Subagents)
	it.Status = aggStatus
	if it.CompletedAtMs <= 0 {
		it.CompletedAtMs = nowMs
	}
	return false
}

func (s *Service) bindAntigravitySubagentLaunches(
	it *TurnItem,
	turnStartedAtMs int64,
	defaultStatus string,
	launches []usagesvc.AntigravitySubagentLaunch,
	used map[string]bool,
) bool {
	if it == nil || len(launches) == 0 {
		return false
	}
	// Mark any ThreadIDs already attached directly from live ACP launch receipts so fallback matching never duplicates them.
	for _, sub := range it.Subagents {
		if tid := strings.TrimSpace(sub.ThreadID); tid != "" {
			used[tid] = true
		}
	}
	var matched []usagesvc.AntigravitySubagentLaunch
	for _, ln := range launches {
		if ln.ConversationID == "" || used[ln.ConversationID] {
			continue
		}
		if ln.ToolCallID != "" && ln.ToolCallID == it.ID {
			matched = append(matched, ln)
		}
	}
	if len(matched) == 0 {
		need := 0
		for _, sub := range it.Subagents {
			if strings.TrimSpace(sub.ThreadID) == "" {
				need++
			}
		}
		if len(it.Subagents) == 0 {
			need = 1
		}
		if need == 0 {
			return false
		}
		for _, ln := range launches {
			if ln.ConversationID == "" || used[ln.ConversationID] {
				continue
			}
			if ln.ToolCallID != "" && ln.ToolCallID != it.ID {
				continue
			}
			matched = append(matched, ln)
			if len(matched) >= need {
				break
			}
		}
	}
	if len(matched) == 0 {
		return false
	}

	// Count currently unbound placeholder entries before expanding.
	unbound := 0
	for _, sub := range it.Subagents {
		if strings.TrimSpace(sub.ThreadID) == "" {
			unbound++
		}
	}
	for unbound < len(matched) {
		it.Subagents = append(it.Subagents, SubagentStateMeta{
			Origin:      SubagentOriginProviderNative,
			Status:      defaultStatus,
			StartedAtMs: firstNonZeroInt64(it.StartedAtMs, turnStartedAtMs),
		})
		unbound++
	}

	bound := false
	matchIdx := 0
	for j := range it.Subagents {
		if strings.TrimSpace(it.Subagents[j].ThreadID) != "" || matchIdx >= len(matched) {
			continue
		}
		ln := matched[matchIdx]
		matchIdx++
		used[ln.ConversationID] = true
		it.Subagents[j].ThreadID = ln.ConversationID
		it.Subagents[j].SubagentID = "antigravity:" + ln.ConversationID
		if it.Subagents[j].Origin == "" {
			it.Subagents[j].Origin = SubagentOriginProviderNative
		}
		if it.Subagents[j].Role == "" && ln.Role != "" {
			it.Subagents[j].Role = ln.Role
		}
		if (it.Subagents[j].Message == "" || isAntigravitySubagentPlaceholderTitle(it.Subagents[j].Message)) && ln.Prompt != "" {
			it.Subagents[j].Message = ln.Prompt
		}
		if isAntigravitySubagentPlaceholderTitle(it.Subagents[j].Title) {
			it.Subagents[j].Title = FormatSubagentDisplayTitle("", it.Subagents[j].Role, firstNonEmptyString(ln.Prompt, it.Subagents[j].Message), ln.ConversationID)
		}
		if it.Subagents[j].Status == "" {
			it.Subagents[j].Status = defaultStatus
		}
		bound = true
	}
	if bound && isAntigravitySubagentPlaceholderTitle(it.Text) {
		var roles []string
		for _, sub := range it.Subagents {
			if r := strings.TrimSpace(sub.Role); r != "" {
				roles = append(roles, r)
			}
		}
		if len(roles) > 0 {
			it.Text = strings.Join(roles, ", ")
		}
	}
	return bound
}

func (s *Service) enrichAntigravitySubagentItem(
	sessionID, threadID, turnID string,
	turnStartedAtMs int64,
	terminalStatus string,
	it *TurnItem,
	launches []usagesvc.AntigravitySubagentLaunch,
	used map[string]bool,
) bool {
	if it == nil || len(launches) == 0 {
		return false
	}
	bound := s.bindAntigravitySubagentLaunches(it, turnStartedAtMs, terminalStatus, launches, used)
	if !bound {
		return false
	}
	nowMs := time.Now().UnixMilli()
	for j := range it.Subagents {
		convID := strings.TrimSpace(it.Subagents[j].ThreadID)
		if convID == "" {
			continue
		}
		it.Subagents[j].Status = terminalStatus
		if it.Subagents[j].CompletedAtMs <= 0 {
			it.Subagents[j].CompletedAtMs = nowMs
		}
		if it.Subagents[j].Result == "" {
			if resText := s.summarizeAntigravitySubagentTranscript(convID); resText != "" {
				it.Subagents[j].Result = resText
			}
		}
		s.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, turnStartedAtMs, &it.Subagents[j])
	}
	return true
}

func (s *Service) finalizeAntigravityTurnItems(ts *agyActiveTurnState, promptRes agyPromptResult, promptErr error, preserveBackground bool) ([]*agyDetachedToolRef, []string, bool) {
	// Enrich any invoke_subagent items from the trajectory DB before closing items.
	var subagentLaunches []usagesvc.AntigravitySubagentLaunch
	var runningBgTools map[string]bool
	convBusy, convBusyKnown := false, false
	if ts.dbPath != "" {
		subagentLaunches, _ = inspectAntigravitySubagentRecordsFn(ts.dbPath, ts.preStepIdx)
		if preserveBackground {
			convBusy, convBusyKnown = inspectAntigravityConversationBusyFn(ts.dbPath, ts.preStepIdx)
			runningBgTools = inspectAntigravityRunningBackgroundToolsFn(ts.dbPath, ts.preStepIdx)
		}
	}

	ts.mu.Lock()
	var eventsToEmit []SessionEvent
	var detached []*agyDetachedToolRef
	var settledToolIDs []string

	if closedEv, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
		eventsToEmit = append(eventsToEmit, closedEv)
	}

	cancelled := promptRes.StopReason == "cancelled" || errors.Is(promptErr, context.Canceled)
	terminalToolStatus := "completed"
	if cancelled {
		terminalToolStatus = "interrupted"
	} else if promptErr != nil {
		terminalToolStatus = "failed"
	}

	// Detect background tools (shell commands / subagents still running after a later model step)
	// so clean end_turn does not falsely mark them completed while agy is still running them.
	hasLaterModelStep := make([]bool, len(ts.items))
	seenModelStep := false
	for i := len(ts.items) - 1; i >= 0; i-- {
		hasLaterModelStep[i] = seenModelStep
		if isAntigravityModelStepKind(ts.items[i].Kind) {
			seenModelStep = true
		}
	}

	usedSubagentConvs := make(map[string]bool)
	now := time.Now()
	nowMs := now.UnixMilli()
	for i := range ts.items {
		it := &ts.items[i]
		isToolItem := it.Kind != "user" && it.Kind != "thought" && it.Kind != "assistant" && it.Kind != "commentary" && it.Kind != "plan"

		subagentBound := false
		if (it.Kind == "subagent" || it.Kind == "collab") && len(subagentLaunches) > 0 {
			defaultSubStatus := terminalToolStatus
			if preserveBackground && (it.Status == "running" || it.Status == "inProgress" || it.Status == "pending") {
				defaultSubStatus = SubagentStatusRunning
			}
			subagentBound = s.bindAntigravitySubagentLaunches(it, ts.startedAtMs, defaultSubStatus, subagentLaunches, usedSubagentConvs)
		}

		if it.Kind == "subagent" && hasAntigravityAsyncChildThreads(*it) {
			if preserveBackground {
				isAsyncReceipt := subagentBound || len(usagesvc.ParseAntigravitySubagentLaunchOutput(it.Output)) > 0
				anyChildActive := false
				childChanged := subagentBound
				for j := range it.Subagents {
					sub := &it.Subagents[j]
					childID := strings.TrimSpace(sub.ThreadID)
					if childID == "" {
						continue
					}
					// Do not revive explicitly failed/interrupted/declined subagents.
					// Re-verify "completed" against the child DB because agy 1.5+ emits
					// status="completed" on invoke_subagent immediately after spawning
					// without rawOutput while the child conversation keeps running asynchronously.
					if sub.Status == SubagentStatusFailed || sub.Status == SubagentStatusInterrupted || sub.Status == "declined" {
						continue
					}
					wasSettled := IsSubagentSettledStatus(sub.Status)
					childDB := antigravitySiblingDBPath(ts.dbPath, childID)
					st := inspectAntigravityConversationStateFn(childDB, -1)
					if st.Known && st.Busy {
						anyChildActive = true
						if sub.Status != SubagentStatusRunning && sub.Status != SubagentStatusWaiting {
							sub.Status = SubagentStatusRunning
							sub.CompletedAtMs = 0
							childChanged = true
						}
					} else if st.Known && !st.Busy {
						nextSubStatus := SubagentStatusCompleted
						if st.Failed {
							nextSubStatus = SubagentStatusFailed
						}
						if sub.Status != nextSubStatus {
							sub.Status = nextSubStatus
							childChanged = true
						}
						if sub.CompletedAtMs <= 0 {
							sub.CompletedAtMs = nowMs
							childChanged = true
						}
						if sub.Result == "" {
							if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
								sub.Result = resText
								childChanged = true
							}
						}
					} else if isAsyncReceipt && ts.dbPath != "" {
						childStart := time.UnixMilli(firstNonZeroInt64(sub.StartedAtMs, it.StartedAtMs, ts.startedAtMs))
						if agyDetachedSubagentSpawnGrace > 0 && now.Sub(childStart) < agyDetachedSubagentSpawnGrace {
							anyChildActive = true
							if sub.Status != SubagentStatusRunning {
								sub.Status = SubagentStatusRunning
								sub.CompletedAtMs = 0
								childChanged = true
							}
						} else {
							if !wasSettled {
								sub.Status = terminalToolStatus
								childChanged = true
							}
							if sub.CompletedAtMs <= 0 {
								sub.CompletedAtMs = nowMs
								childChanged = true
							}
							if sub.Result == "" {
								if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
									sub.Result = resText
									childChanged = true
								}
							}
						}
					} else {
						if !wasSettled {
							sub.Status = terminalToolStatus
							childChanged = true
						}
						if sub.CompletedAtMs <= 0 {
							sub.CompletedAtMs = nowMs
							childChanged = true
						}
						if sub.Result == "" {
							if resText := s.summarizeAntigravitySubagentTranscript(childID); resText != "" {
								sub.Result = resText
								childChanged = true
							}
						}
					}
					if _, sessChanged := s.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, sub); sessChanged {
						childChanged = true
					}
				}
				if anyChildActive {
					if it.Status != "running" {
						childChanged = true
					}
					it.Status = "running"
					it.CompletedAtMs = 0
					it.DurationMs = 0
					if it.StartedAtMs <= 0 {
						it.StartedAtMs = ts.startedAtMs
					}
					startedAt := now
					if it.StartedAtMs > 0 {
						startedAt = time.UnixMilli(it.StartedAtMs)
					}
					if childChanged {
						cp := cloneTurnItem(*it)
						eventsToEmit = append(eventsToEmit, SessionEvent{
							Type:       "subagent_updated",
							SessionID:  ts.sessionID,
							ThreadID:   ts.threadID,
							TurnID:     ts.turnID,
							ItemID:     cp.ID,
							Status:     cp.Status,
							Text:       cp.Text,
							DurationMs: cp.DurationMs,
							Item:       &cp,
						})
					}
					detached = append(detached, &agyDetachedToolRef{
						client:        ts.client,
						sessionID:     ts.sessionID,
						threadID:      ts.threadID,
						turnID:        ts.turnID,
						toolCallID:    it.ID,
						projectRoot:   ts.projectRoot,
						dbPath:        ts.dbPath,
						preStepIdx:    ts.preStepIdx,
						isDaemon:      false,
						asyncSubagent: true,
						startedAt:     startedAt,
						lastOutputAt:  now,
						item:          cloneTurnItem(*it),
					})
					continue
				}
				// All async children already settled before parent turn ended.
				aggStatus, _, _ := computeAggregateAntigravitySubagentStatus(it.Subagents)
				it.Status = aggStatus
				if it.CompletedAtMs <= 0 {
					it.CompletedAtMs = nowMs
				}
				if it.DurationMs <= 0 {
					it.DurationMs = s.takeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
					if it.DurationMs <= 0 && it.StartedAtMs > 0 && nowMs > it.StartedAtMs {
						it.DurationMs = nowMs - it.StartedAtMs
					}
				}
				cp := cloneTurnItem(*it)
				eventsToEmit = append(eventsToEmit, SessionEvent{
					Type:       "subagent_updated",
					SessionID:  ts.sessionID,
					ThreadID:   ts.threadID,
					TurnID:     ts.turnID,
					ItemID:     cp.ID,
					Status:     cp.Status,
					Text:       cp.Text,
					DurationMs: cp.DurationMs,
					Item:       &cp,
				})
				if it.ID != "" {
					settledToolIDs = append(settledToolIDs, it.ID)
				}
				continue
			}
			// Non-completed parent turn (interrupted/failed): settle children and sync child sessions.
			it.Status = terminalToolStatus
			if it.CompletedAtMs <= 0 {
				it.CompletedAtMs = nowMs
			}
			for j := range it.Subagents {
				if IsSubagentActiveStatus(it.Subagents[j].Status) || it.Subagents[j].Status == "" {
					it.Subagents[j].Status = terminalToolStatus
					if it.Subagents[j].CompletedAtMs <= 0 {
						it.Subagents[j].CompletedAtMs = nowMs
					}
					if it.Subagents[j].Result == "" && strings.TrimSpace(it.Subagents[j].ThreadID) != "" {
						if resText := s.summarizeAntigravitySubagentTranscript(it.Subagents[j].ThreadID); resText != "" {
							it.Subagents[j].Result = resText
						}
					}
					s.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, &it.Subagents[j])
				}
			}
			cp := cloneTurnItem(*it)
			eventsToEmit = append(eventsToEmit, SessionEvent{
				Type:       "subagent_updated",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				ItemID:     cp.ID,
				Status:     cp.Status,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
			if it.ID != "" {
				settledToolIDs = append(settledToolIDs, it.ID)
			}
			continue
		}

		canDetach := preserveBackground && (hasLaterModelStep[i] || runningBgTools[it.ID]) && isAntigravityDetachableBackgroundItem(*it)
		// Match T3 Code subagentsIdleOnTurnCompletion: if DB already confirms the conversation is
		// no longer busy and there are no async child conversations, settle legacy subagent batches at turn end.
		if canDetach && it.Kind == "subagent" && convBusyKnown && !convBusy {
			canDetach = false
		}
		if canDetach {
			it.Status = "running"
			if it.StartedAtMs <= 0 {
				it.StartedAtMs = ts.startedAtMs
			}
			var cachedEdit *agyCachedEditDiff
			if ts.editPatchCache != nil {
				if ce, ok := ts.editPatchCache[it.ID]; ok {
					cp := ce
					cachedEdit = &cp
				}
			}
			startedAt := now
			if it.StartedAtMs > 0 {
				startedAt = time.UnixMilli(it.StartedAtMs)
			}
			detached = append(detached, &agyDetachedToolRef{
				client:       ts.client,
				sessionID:    ts.sessionID,
				threadID:     ts.threadID,
				turnID:       ts.turnID,
				toolCallID:   it.ID,
				projectRoot:  ts.projectRoot,
				dbPath:       ts.dbPath,
				preStepIdx:   ts.preStepIdx,
				isDaemon:     ts.toolIsDaemonByID[it.ID],
				startedAt:    startedAt,
				lastOutputAt: now,
				item:         cloneTurnItem(*it),
				cachedEdit:   cachedEdit,
			})
			continue
		}
		subagentEnriched := subagentBound
		if subagentBound {
			for j := range it.Subagents {
				if convID := strings.TrimSpace(it.Subagents[j].ThreadID); convID != "" {
					it.Subagents[j].Status = terminalToolStatus
					if it.Subagents[j].CompletedAtMs <= 0 {
						it.Subagents[j].CompletedAtMs = nowMs
					}
					if it.Subagents[j].Result == "" {
						if resText := s.summarizeAntigravitySubagentTranscript(convID); resText != "" {
							it.Subagents[j].Result = resText
						}
					}
					s.upsertAntigravityChildSubagentSession(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, &it.Subagents[j])
				}
			}
		}
		if it.Kind == "subagent" {
			wasRunning := it.Status == "running" || it.Status == "inProgress" || it.Status == "pending"
			if wasRunning {
				it.Status = terminalToolStatus
				if it.CompletedAtMs <= 0 {
					it.CompletedAtMs = nowMs
				}
				if it.DurationMs <= 0 {
					it.DurationMs = s.takeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
				}
				for j := range it.Subagents {
					if IsSubagentActiveStatus(it.Subagents[j].Status) || it.Subagents[j].Status == "" {
						it.Subagents[j].Status = terminalToolStatus
						if it.Subagents[j].CompletedAtMs <= 0 {
							it.Subagents[j].CompletedAtMs = nowMs
						}
					}
				}
			}
			if wasRunning || subagentEnriched {
				cp := cloneTurnItem(*it)
				eventsToEmit = append(eventsToEmit, SessionEvent{
					Type:       "subagent_updated",
					SessionID:  ts.sessionID,
					ThreadID:   ts.threadID,
					TurnID:     ts.turnID,
					ItemID:     cp.ID,
					Status:     cp.Status,
					Text:       cp.Text,
					DurationMs: cp.DurationMs,
					Item:       &cp,
				})
			}
			if it.ID != "" {
				settledToolIDs = append(settledToolIDs, it.ID)
			}
			continue
		}
		if it.Status == "running" || it.Status == "inProgress" || it.Status == "pending" {
			it.Status = terminalToolStatus
			if it.DurationMs <= 0 {
				it.DurationMs = s.takeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
			}
			cp := cloneTurnItem(*it)
			eventsToEmit = append(eventsToEmit, SessionEvent{
				Type:       "item_completed",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				ItemID:     cp.ID,
				Status:     cp.Kind,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		}
		if isToolItem && it.ID != "" {
			settledToolIDs = append(settledToolIDs, it.ID)
		}
	}
	ts.mu.Unlock()

	for _, ev := range eventsToEmit {
		if ev.ItemID != "" {
			s.batcher.FlushItem(ts.sessionID, ts.turnID, ev.ItemID)
		}
		s.emitEvent(ev)
	}
	return detached, settledToolIDs, convBusyKnown && convBusy
}

func (s *Service) closeOpenAntigravityStreamItemLocked(ts *agyActiveTurnState) (SessionEvent, bool) {
	if ts.curStreamKind == "" || ts.curStreamID == "" {
		return SessionEvent{}, false
	}
	id := ts.curStreamID
	ts.curStreamKind = ""
	ts.curStreamID = ""

	for i := len(ts.items) - 1; i >= 0; i-- {
		if ts.items[i].ID == id {
			nowMs := time.Now().UnixMilli()
			it := &ts.items[i]
			if it.Kind == "assistant" {
				it.Text = stripAntigravityControlComments(it.Text)
			}
			it.Status = "completed"
			if it.CompletedAtMs <= 0 {
				it.CompletedAtMs = nowMs
			}
			it.DurationMs = s.takeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
			if it.DurationMs <= 0 && it.StartedAtMs > 0 && it.CompletedAtMs > it.StartedAtMs {
				it.DurationMs = it.CompletedAtMs - it.StartedAtMs
			}
			cp := cloneTurnItem(*it)
			return SessionEvent{
				Type:           "item_completed",
				SessionID:      ts.sessionID,
				ThreadID:       ts.threadID,
				TurnID:         ts.turnID,
				ItemID:         cp.ID,
				Status:         cp.Kind,
				Text:           cp.Text,
				ThoughtSummary: cp.ThoughtSummary,
				ThoughtText:    cp.ThoughtText,
				DurationMs:     cp.DurationMs,
				Item:           &cp,
			}, true
		}
	}
	return SessionEvent{}, false
}

func (s *Service) shouldOpenAntigravityOutOfTurn(threadID, sessionUpdate string, raw json.RawMessage) bool {
	s.agyRuntimeMu.Lock()
	loading := s.agyLoadingSessions[threadID] > 0
	meta := s.agyLoadedSessions[threadID]
	s.agyRuntimeMu.Unlock()
	if loading || time.Now().Before(meta.suppressOutOfTurnUntil) {
		return false
	}
	switch sessionUpdate {
	case "agent_thought_chunk", "agent_message_chunk":
		var chunk struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		return json.Unmarshal(raw, &chunk) == nil && chunk.Content.Text != ""
	case "plan":
		var pl struct {
			Entries []json.RawMessage `json:"entries"`
		}
		return json.Unmarshal(raw, &pl) == nil && len(pl.Entries) > 0
	case "tool_call":
		var u struct {
			ToolCallID string `json:"toolCallId"`
		}
		if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
			return false
		}
		if strings.HasPrefix(u.ToolCallID, "interaction_") {
			return false
		}
		return !slices.Contains(meta.recentSettledToolIDs, u.ToolCallID)
	case "tool_call_update":
		var u struct {
			ToolCallID string `json:"toolCallId"`
			Status     string `json:"status"`
		}
		if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
			return false
		}
		if strings.HasPrefix(u.ToolCallID, "interaction_") {
			return false
		}
		if slices.Contains(meta.recentSettledToolIDs, u.ToolCallID) {
			return false
		}
		// Only active tool updates open a continuation turn; stray terminal frames for unknown/prior tools do not.
		st := strings.ToLower(strings.TrimSpace(u.Status))
		return st == "" || st == "in_progress" || st == "inprogress" || st == "pending" || st == "running"
	default:
		return false
	}
}

func (s *Service) handleAntigravitySessionUpdate(notif agySessionNotification) {
	var base struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(notif.Update, &base) != nil || base.SessionUpdate == "" {
		return
	}

	s.agyRuntimeMu.Lock()
	activeTurn := s.agyActiveTurns[notif.SessionID]
	isLoading := s.agyLoadingSessions[notif.SessionID] > 0
	if activeTurn != nil {
		activeTurn.touchActivity()
	}
	s.agyRuntimeMu.Unlock()

	// Updates that apply even outside an active turn (slash commands, session title, config options).
	switch base.SessionUpdate {
	case "available_commands_update":
		var u struct {
			AvailableCommands []struct {
				Name string `json:"name"`
			} `json:"availableCommands"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && len(u.AvailableCommands) > 0 {
			cmds := make([]string, 0, len(u.AvailableCommands))
			for _, c := range u.AvailableCommands {
				if name := strings.TrimSpace(c.Name); name != "" && !slices.Contains(cmds, name) {
					cmds = append(cmds, name)
				}
			}
			if len(cmds) > 0 {
				s.agyRuntimeMu.Lock()
				s.agySlashCommands = cmds
				s.agyRuntimeMu.Unlock()
			}
		}
		return

	case "session_info_update":
		var u struct {
			Title *string `json:"title"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && u.Title != nil {
			cleanTitle := strings.TrimSpace(*u.Title)
			if cleanTitle != "" {
				if sess, _, ok := s.store.FindSessionByThreadID(notif.SessionID); ok {
					if sess.Title == "" || sess.TitleAuto {
						if _, snap, uErr := s.store.UpdateSession(sess.ID, func(st *Session) {
							st.Title = capSessionTitle(cleanTitle)
							st.TitleAuto = false
						}); uErr == nil {
							s.notifyIndexChanged(snap)
							s.emitEvent(SessionEvent{
								Type:      "thread_name_updated",
								SessionID: sess.ID,
								ThreadID:  notif.SessionID,
								Title:     capSessionTitle(cleanTitle),
							})
						}
					}
				}
			}
		}
		return

	case "config_option_update":
		var u struct {
			ConfigOptions []agyConfigOption `json:"configOptions"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && len(u.ConfigOptions) > 0 {
			s.agyRuntimeMu.Lock()
			if s.agyLoadedSessions != nil {
				prev := s.agyLoadedSessions[notif.SessionID]
				prev.configOptions = u.ConfigOptions
				if cm := currentModelFromConfigOptions(u.ConfigOptions); cm != "" {
					prev.currentModel = cm
				}
				s.agyLoadedSessions[notif.SessionID] = prev
			}
			s.agyRuntimeMu.Unlock()
		}
		return

	case "compaction_update":
		var u struct {
			CompactionID string `json:"compactionId"`
			Status       string `json:"status"`
			Summary      string `json:"summary,omitempty"`
		}
		if json.Unmarshal(notif.Update, &u) != nil {
			return
		}
		// Track completed compactions even outside active turns so the next turn re-delivers
		// Kong instructions and <runtime_info> (matching T3 Code adapter.ts:6708-6714).
		if strings.TrimSpace(u.Status) == "completed" {
			s.markAntigravitySessionCompacted(notif.SessionID, strings.TrimSpace(u.CompactionID))
		}
		if isLoading {
			return
		}
		s.agyRuntimeMu.Lock()
		ts := s.agyActiveTurns[notif.SessionID]
		s.agyRuntimeMu.Unlock()
		if ts == nil && strings.TrimSpace(u.Status) == "in_progress" {
			ts = s.ensureAntigravityOutOfTurnState(notif.SessionID)
		}
		if ts != nil {
			ts.touchActivity()
			s.handleAntigravityCompactionItem(ts, strings.TrimSpace(u.CompactionID), strings.TrimSpace(u.Status), u.Summary)
			ts.signalOutOfTurn()
		}
		return

	case "compaction_summary_chunk":
		var u struct {
			CompactionID string `json:"compactionId"`
			Content      struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &u) != nil || u.Content.Text == "" || isLoading {
			return
		}
		s.agyRuntimeMu.Lock()
		ts := s.agyActiveTurns[notif.SessionID]
		s.agyRuntimeMu.Unlock()
		if ts == nil {
			ts = s.ensureAntigravityOutOfTurnState(notif.SessionID)
		}
		if ts != nil {
			ts.touchActivity()
			s.handleAntigravityCompactionItem(ts, strings.TrimSpace(u.CompactionID), "in_progress", u.Content.Text)
			ts.signalOutOfTurn()
		}
		return
	}

	if isLoading {
		return
	}
	s.waitAntigravityTurnFinish(notif.SessionID)

	// Route updates for background tools detached from a completed turn back to their origin turn
	// even if the session is currently idle or running a subsequent wakeup/user turn.
	if base.SessionUpdate == "tool_call" || base.SessionUpdate == "tool_call_update" {
		if s.handleAntigravityDetachedToolUpdate(notif.SessionID, notif.Update) {
			return
		}
	}

	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[notif.SessionID]
	s.agyRuntimeMu.Unlock()
	if ts == nil {
		if !s.shouldOpenAntigravityOutOfTurn(notif.SessionID, base.SessionUpdate, notif.Update) {
			return
		}
		ts = s.ensureAntigravityOutOfTurnState(notif.SessionID)
		if ts == nil {
			return
		}
	}
	ts.touchActivity()
	if ts.silentCollector != nil {
		if base.SessionUpdate == "agent_message_chunk" {
			var chunk struct {
				Content struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			if json.Unmarshal(notif.Update, &chunk) == nil && chunk.Content.Text != "" {
				ts.silentCollector(chunk.Content.Text)
			}
		}
		return
	}

	switch base.SessionUpdate {
	case "agent_thought_chunk":
		var chunk struct {
			Content struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
			return
		}
		delta := chunk.Content.Text
		ts.mu.Lock()
		var preClose *SessionEvent
		var started *TurnItem
		if ts.curStreamKind != "thought" {
			if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
				preClose = &ev
			}
			ts.itemSeq++
			itemID := fmt.Sprintf("%s-thought-%d", ts.turnID, ts.itemSeq)
			s.markThoughtStarted(ts.sessionID, ts.turnID, itemID)
			ti := TurnItem{
				ID:          itemID,
				Kind:        "thought",
				ThoughtText: delta,
				Status:      "running",
				StartedAtMs: time.Now().UnixMilli(),
			}
			ts.items = append(ts.items, ti)
			ts.curStreamKind = "thought"
			ts.curStreamID = itemID
			cp := cloneTurnItem(ti)
			started = &cp
		} else {
			for i := len(ts.items) - 1; i >= 0; i-- {
				if ts.items[i].ID == ts.curStreamID {
					ts.items[i].ThoughtText = truncateUTF8Bytes(ts.items[i].ThoughtText+delta, maxHydrateItemTextBytes)
					break
				}
			}
		}
		curID := ts.curStreamID
		ts.mu.Unlock()

		if preClose != nil {
			s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
			s.emitEvent(*preClose)
		}
		s.noteOutputDelta(ts.sessionID, outputDeltaReasoning, len(delta), time.Now())
		if started != nil {
			startCopy := cloneTurnItem(*started)
			startCopy.ThoughtText = ""
			s.emitEvent(SessionEvent{
				Type:      "item_started",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    curID,
				Status:    "thought",
				Item:      &startCopy,
			})
		}
		s.batcher.Add(SessionEvent{
			Type:      "reasoning_text_delta",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    curID,
			Delta:     delta,
		})

	case "agent_message_chunk":
		var chunk struct {
			Content struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
			return
		}
		delta := chunk.Content.Text
		ts.mu.Lock()
		var preClose *SessionEvent
		var started *TurnItem
		if ts.curStreamKind != "assistant" {
			if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
				preClose = &ev
			}
			ts.itemSeq++
			itemID := fmt.Sprintf("%s-msg-%d", ts.turnID, ts.itemSeq)
			s.markThoughtStarted(ts.sessionID, ts.turnID, itemID)
			ti := TurnItem{
				ID:          itemID,
				Kind:        "assistant",
				Text:        delta,
				Status:      "running",
				StartedAtMs: time.Now().UnixMilli(),
			}
			ts.items = append(ts.items, ti)
			ts.curStreamKind = "assistant"
			ts.curStreamID = itemID
			cp := cloneTurnItem(ti)
			started = &cp
		} else {
			for i := len(ts.items) - 1; i >= 0; i-- {
				if ts.items[i].ID == ts.curStreamID {
					ts.items[i].Text = truncateUTF8Bytes(ts.items[i].Text+delta, maxHydrateItemTextBytes)
					break
				}
			}
		}
		curID := ts.curStreamID
		ts.mu.Unlock()

		if preClose != nil {
			s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
			s.emitEvent(*preClose)
		}
		// Record decode timestamps/bytes for real post-step measurement without emitting
		// chunk-count live rates (Antigravity ACP batches multiple tokens per chunk).
		s.noteOutputDelta(ts.sessionID, outputDeltaText, len(delta), time.Now())
		if started != nil {
			startCopy := cloneTurnItem(*started)
			startCopy.Text = ""
			s.emitEvent(SessionEvent{
				Type:      "item_started",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    curID,
				Status:    "assistant",
				Item:      &startCopy,
			})
		}
		s.batcher.Add(SessionEvent{
			Type:      "agent_delta",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    curID,
			Status:    "assistant",
			Delta:     delta,
		})

	case "plan":
		var pl struct {
			Entries []struct {
				Content string `json:"content"`
				Status  string `json:"status"`
			} `json:"entries"`
		}
		if json.Unmarshal(notif.Update, &pl) != nil || len(pl.Entries) == 0 {
			return
		}
		var lines []string
		allCompleted := true
		for _, e := range pl.Entries {
			c := strings.TrimSpace(e.Content)
			if c == "" {
				continue
			}
			switch e.Status {
			case "completed":
				lines = append(lines, "- [x] "+c)
			case "in_progress":
				allCompleted = false
				lines = append(lines, "- [-] "+c)
			default:
				allCompleted = false
				lines = append(lines, "- [ ] "+c)
			}
		}
		if len(lines) == 0 {
			return
		}
		planText := strings.Join(lines, "\n")
		planID := ts.turnID + "-plan"
		planStatus := "running"
		if allCompleted {
			planStatus = "completed"
		}

		ts.mu.Lock()
		var preClose *SessionEvent
		if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
			preClose = &ev
		}
		planIdx := -1
		for i := range ts.items {
			if ts.items[i].ID == planID {
				planIdx = i
				break
			}
		}
		ti := TurnItem{
			ID:     planID,
			Kind:   "plan",
			Source: "checklist",
			Text:   planText,
			Status: planStatus,
		}
		if planIdx < 0 {
			ts.items = append(ts.items, ti)
		} else {
			ts.items[planIdx] = ti
		}
		ts.mu.Unlock()

		if preClose != nil {
			s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
			s.emitEvent(*preClose)
		}
		cp := cloneTurnItem(ti)
		s.emitEvent(SessionEvent{
			Type:      "turn_plan_updated",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    cp.ID,
			Status:    cp.Status,
			Text:      cp.Text,
			Item:      &cp,
		})

	case "tool_call", "tool_call_update":
		s.handleAntigravityToolUpdate(ts, notif.Update)

	case "usage_update":
		var u struct {
			Used int64 `json:"used"`
			Size int64 `json:"size"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && (u.Used > 0 || u.Size > 0) {
			s.applyAntigravityUsageUpdate(ts, u.Used, u.Size)
		}
	}

	if ts.isOutOfTurn {
		ts.mu.Lock()
		switch base.SessionUpdate {
		case "agent_thought_chunk", "tool_call", "tool_call_update":
			ts.sawAssistantAfterTool = false
			ts.sawUsageAfterAssistant = false
		case "agent_message_chunk":
			ts.sawAssistantAfterTool = true
		case "usage_update":
			if ts.sawAssistantAfterTool {
				ts.sawUsageAfterAssistant = true
			}
		}
		ts.mu.Unlock()
		ts.signalOutOfTurn()
	}
}

func (s *Service) markAntigravitySessionCompacted(threadID, compactionID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	s.agyRuntimeMu.Lock()
	defer s.agyRuntimeMu.Unlock()
	if s.agyLoadedSessions == nil {
		s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := s.agyLoadedSessions[threadID]
	if compactionID != "" {
		if meta.completedCompactions == nil {
			meta.completedCompactions = make(map[string]bool)
		}
		if meta.completedCompactions[compactionID] {
			return
		}
		meta.completedCompactions[compactionID] = true
	}
	meta.compactionSeq++
	s.agyLoadedSessions[threadID] = meta
}

func (s *Service) handleAntigravityCompactionItem(ts *agyActiveTurnState, compactionID, status, delta string) {
	if ts == nil {
		return
	}
	itemID := "acp-compaction:" + firstNonEmptyString(compactionID, ts.turnID)

	ts.mu.Lock()
	var preClose *SessionEvent
	if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
		preClose = &ev
	}
	idx := -1
	for i := range ts.items {
		if ts.items[i].ID == itemID {
			idx = i
			break
		}
	}
	isNew := idx < 0
	var ti TurnItem
	if isNew {
		ti = TurnItem{
			ID:          itemID,
			Kind:        "compaction",
			Status:      "running",
			StartedAtMs: time.Now().UnixMilli(),
		}
	} else {
		ti = cloneTurnItem(ts.items[idx])
	}
	if delta != "" {
		if ti.Text == "" {
			ti.Text = truncateUTF8Bytes(delta, maxHydrateItemTextBytes)
		} else {
			ti.Text = truncateUTF8Bytes(ti.Text+delta, maxHydrateItemTextBytes)
		}
	}
	switch status {
	case "completed":
		ti.Status = "completed"
		nowMs := time.Now().UnixMilli()
		if ti.CompletedAtMs <= 0 {
			ti.CompletedAtMs = nowMs
		}
		if ti.DurationMs <= 0 && ti.StartedAtMs > 0 && ti.CompletedAtMs > ti.StartedAtMs {
			ti.DurationMs = ti.CompletedAtMs - ti.StartedAtMs
		}
	case "failed":
		ti.Status = "failed"
		nowMs := time.Now().UnixMilli()
		if ti.CompletedAtMs <= 0 {
			ti.CompletedAtMs = nowMs
		}
		if ti.DurationMs <= 0 && ti.StartedAtMs > 0 && ti.CompletedAtMs > ti.StartedAtMs {
			ti.DurationMs = ti.CompletedAtMs - ti.StartedAtMs
		}
	default:
		if ti.Status == "" {
			ti.Status = "running"
		}
	}
	if isNew {
		ts.items = append(ts.items, ti)
	} else {
		ts.items[idx] = ti
	}
	ts.mu.Unlock()

	if preClose != nil {
		s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		s.emitEvent(*preClose)
	}

	cp := cloneTurnItem(ti)
	settled := cp.Status == "completed" || cp.Status == "failed"
	if isNew || (!settled && delta != "") {
		s.emitEvent(SessionEvent{
			Type:      "item_started",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    cp.ID,
			Status:    "compaction",
			Text:      cp.Text,
			Item:      &cp,
		})
	}
	if settled {
		cpDone := cloneTurnItem(ti)
		s.emitEvent(SessionEvent{
			Type:      "item_completed",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    cpDone.ID,
			Status:    "compaction",
			Text:      cpDone.Text,
			Item:      &cpDone,
		})
		if cpDone.Status == "completed" {
			s.observeStep(context.Background(), ts.sessionID, StepEvent{
				TurnID: ts.turnID,
				ItemID: cpDone.ID,
				Kind:   StepKindCompaction,
			})
		}
	}
}

type agyRawToolUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ToolCallID    string          `json:"toolCallId"`
	Title         *string         `json:"title,omitempty"`
	Kind          *string         `json:"kind,omitempty"`
	Status        *string         `json:"status,omitempty"`
	RawInput      json.RawMessage `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage `json:"rawOutput,omitempty"`
	Content       json.RawMessage `json:"content,omitempty"`
	Locations     []struct {
		Path string `json:"path"`
		Line *int   `json:"line,omitempty"`
	} `json:"locations,omitempty"`
	Meta map[string]any `json:"_meta,omitempty"`
}

func (s *Service) handleAntigravityToolUpdate(ts *agyActiveTurnState, raw json.RawMessage) {
	var u agyRawToolUpdate
	if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
		return
	}
	// Ignore synthetic interaction_ permission questions; those render as Ask Cards via PendingRequestUserInput.
	if strings.HasPrefix(u.ToolCallID, "interaction_") {
		return
	}

	// Sanitize unbounded tool payloads (strip base64 images, duplicate formatted_output, bound text/nodes).
	if u.Title != nil {
		bounded := boundAntigravityToolText(*u.Title, agyToolTextLimit)
		u.Title = &bounded
	}
	if len(u.RawInput) > 0 {
		u.RawInput = sanitizeAntigravityJSONPayload(u.RawInput, agyPayloadTextBudget)
	}
	if len(u.RawOutput) > 0 {
		u.RawOutput = sanitizeAntigravityJSONPayload(u.RawOutput, agyPayloadTextBudget)
	}
	if len(u.Content) > 0 {
		u.Content = sanitizeAntigravityJSONPayload(u.Content, 32_000)
	}
	if len(u.Meta) > 0 {
		u.Meta = sanitizeAntigravityMetaMap(u.Meta)
	}

	s.closeDecodeWindowAtToolStart(ts.sessionID, time.Now())

	ts.mu.Lock()
	var preClose *SessionEvent
	if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
		preClose = &ev
	}

	idx, exists := ts.toolIdxByID[u.ToolCallID]
	var prev TurnItem
	if exists && idx >= 0 && idx < len(ts.items) {
		prev = ts.items[idx]
	} else {
		s.markThoughtStarted(ts.sessionID, ts.turnID, u.ToolCallID)
		prev = TurnItem{
			ID:          u.ToolCallID,
			Kind:        "command",
			Status:      "running",
			StartedAtMs: time.Now().UnixMilli(),
		}
	}
	if extractAntigravityToolIsDaemon(u.RawInput) {
		if ts.toolIsDaemonByID == nil {
			ts.toolIsDaemonByID = make(map[string]bool)
		}
		ts.toolIsDaemonByID[u.ToolCallID] = true
	}
	var cachedEdit *agyCachedEditDiff
	if ts.editPatchCache != nil {
		if ce, ok := ts.editPatchCache[u.ToolCallID]; ok {
			cp := ce
			cachedEdit = &cp
		}
	}

	merged, diffText, newCachedEdit := mergeAntigravityToolItemWithEditCache(prev, u, ts.projectRoot, cachedEdit)
	if newCachedEdit != nil {
		if ts.editPatchCache == nil {
			ts.editPatchCache = make(map[string]agyCachedEditDiff)
		}
		ts.editPatchCache[u.ToolCallID] = *newCachedEdit
	}
	alreadyRepaired := ts.repairedClientReadIDs[u.ToolCallID]
	repairSubagentClientReadStatusLocked(ts, u, &merged)
	settled := merged.Status == "completed" || merged.Status == "failed" || merged.Status == "declined" || merged.Status == "interrupted"
	if settled {
		removeOpenClientReadLocked(ts, u.ToolCallID)
	} else if isClientViewFileToolUpdate(u) {
		if cand := extractClientViewFilePath(u); cand != "" {
			upsertOpenClientReadLocked(ts, u.ToolCallID, filepath.Clean(cand))
		}
	}
	if settled && merged.DurationMs <= 0 {
		merged.DurationMs = s.takeThoughtDurationMs(ts.sessionID, ts.turnID, merged.ID)
	}
	if !exists {
		idx = len(ts.items)
		ts.toolIdxByID[u.ToolCallID] = idx
		ts.items = append(ts.items, merged)
	} else {
		ts.items[idx] = merged
	}
	if diffText != "" && settled && merged.Status == "completed" {
		ts.cumulativeDif = append(ts.cumulativeDif, diffText)
	}
	cumDiffAll := strings.Join(ts.cumulativeDif, "\n")
	ts.mu.Unlock()

	if alreadyRepaired && prev.Status == "completed" && merged.Status == "completed" {
		return
	}

	if preClose != nil {
		s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		s.emitEvent(*preClose)
	}

	if merged.Kind == "file_change" && len(merged.Changes) > 0 {
		s.setLiveFileChanges(ts.sessionID, ts.turnID, merged.ID, merged.Changes)
	}
	if merged.Kind == "subagent" && merged.Status == "completed" && !hasAntigravityAsyncChildThreads(merged) && ts.dbPath != "" {
		// Real agy 1.5+ ACP tool_call_update for Run invoke_subagent omits rawOutput/content
		// and reports status="completed" immediately after launching the async child conversation.
		// Resolve the launched child conversation from the trajectory DB right away so the card
		// stays running with real role/title and registers its live child session during the turn.
		used := make(map[string]bool)
		ts.mu.Lock()
		for _, existing := range ts.items {
			for _, sub := range existing.Subagents {
				if tid := strings.TrimSpace(sub.ThreadID); tid != "" {
					used[tid] = true
				}
			}
		}
		ts.mu.Unlock()
		if launches, lErr := inspectAntigravitySubagentRecordsFn(ts.dbPath, ts.preStepIdx); lErr == nil && len(launches) > 0 {
			if s.reconcileAntigravitySubagentFromDB(ts.dbPath, ts.startedAtMs, &merged, launches, used) {
				settled = false
			}
			if hasAntigravityAsyncChildThreads(merged) {
				ts.mu.Lock()
				if idx >= 0 && idx < len(ts.items) && ts.items[idx].ID == merged.ID {
					ts.items[idx] = cloneTurnItem(merged)
				}
				ts.mu.Unlock()
			}
		}
	}
	if merged.Kind == "subagent" && hasAntigravityAsyncChildThreads(merged) {
		created, changed := s.syncAntigravitySubagentSessions(ts.sessionID, ts.threadID, ts.turnID, ts.startedAtMs, &merged)
		if changed {
			ts.mu.Lock()
			if idx >= 0 && idx < len(ts.items) && ts.items[idx].ID == merged.ID {
				ts.items[idx] = cloneTurnItem(merged)
			}
			ts.mu.Unlock()
		}
		if created {
			s.notifyIndexChanged(s.withPendingCounts(s.store.Snapshot()))
		}
	}

	cp := cloneTurnItem(merged)
	if !exists {
		s.recordResourceSessionEvent(EngineAntigravity, SessionEvent{
			Type: "item_started", SessionID: ts.sessionID, TurnID: ts.turnID, Item: &cp,
		})
	}
	if settled {
		s.recordResourceSessionEvent(EngineAntigravity, SessionEvent{
			Type: "item_completed", SessionID: ts.sessionID, TurnID: ts.turnID, Item: &cp,
		})
	}
	switch {
	case merged.Kind == "subagent":
		s.emitEvent(SessionEvent{
			Type:       "subagent_updated",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Status,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
	case !exists:
		s.emitEvent(SessionEvent{
			Type:       "item_started",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Kind,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
		if settled {
			cpDone := cloneTurnItem(merged)
			s.emitEvent(SessionEvent{
				Type:       "item_completed",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				ItemID:     cpDone.ID,
				Status:     cpDone.Kind,
				Text:       cpDone.Text,
				DurationMs: cpDone.DurationMs,
				Item:       &cpDone,
			})
		}
	case settled:
		if merged.Kind == "file_change" {
			s.deleteLiveFileChanges(ts.sessionID, ts.turnID, merged.ID)
		}
		s.emitEvent(SessionEvent{
			Type:       "item_completed",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Kind,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
	default:
		if merged.Kind == "file_change" {
			s.emitEvent(SessionEvent{
				Type:      "file_change_updated",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Item:      &cp,
			})
		} else if merged.Kind == "command" && len(merged.Output) > len(prev.Output) && strings.HasPrefix(merged.Output, prev.Output) {
			s.emitEvent(SessionEvent{
				Type:      "command_output_delta",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Delta:     merged.Output[len(prev.Output):],
			})
		} else if merged.Kind == "mcp_tool" && merged.Text != "" && merged.Text != prev.Text {
			s.emitEvent(SessionEvent{
				Type:      "mcp_progress",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Text:      cp.Text,
			})
		} else {
			s.emitEvent(SessionEvent{
				Type:      "item_started",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Status:    cp.Kind,
				Text:      cp.Text,
				Item:      &cp,
			})
		}
	}

	if settled {
		s.resetDecodeWindowAfterTool(ts.sessionID, time.Now())
		switch merged.Kind {
		case "command":
			s.observeStep(context.Background(), ts.sessionID, StepEvent{
				TurnID:     ts.turnID,
				ItemID:     merged.ID,
				Kind:       StepKindCommand,
				Command:    merged.Command,
				Cwd:        merged.Cwd,
				ExitCode:   merged.ExitCode,
				Output:     merged.Output,
				DurationMs: merged.DurationMs,
			})
		case "file_change":
			s.observeStep(context.Background(), ts.sessionID, StepEvent{
				TurnID:  ts.turnID,
				ItemID:  merged.ID,
				Kind:    StepKindFileChange,
				Changes: slices.Clone(merged.Changes),
			})
		case "mcp_tool":
			s.observeStep(context.Background(), ts.sessionID, StepEvent{
				TurnID:   ts.turnID,
				ItemID:   merged.ID,
				Kind:     StepKindToolCall,
				ToolName: merged.ToolName,
				Output:   merged.Output,
			})
		default:
			if merged.Kind != "" && merged.Kind != "reasoning" && merged.Kind != "assistant" && merged.Kind != "user" {
				s.observeStep(context.Background(), ts.sessionID, StepEvent{
					TurnID:   ts.turnID,
					ItemID:   merged.ID,
					Kind:     StepKindToolCall,
					ToolName: firstNonEmptyString(merged.ToolName, merged.Kind),
					Output:   merged.Output,
				})
			}
		}
	}

	if cumDiffAll != "" {
		if capped, changed := s.setSessionTurnDiff(ts.sessionID, cumDiffAll); changed {
			s.emitEvent(SessionEvent{
				Type:      "turn_diff_updated",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				Text:      capped,
			})
		}
	}
}

func mergeAntigravityToolItem(prev TurnItem, u agyRawToolUpdate, projectRoot string) (TurnItem, string) {
	item, patch, _ := mergeAntigravityToolItemWithEditCache(prev, u, projectRoot, nil)
	return item, patch
}

func mergeAntigravityToolItemWithEditCache(prev TurnItem, u agyRawToolUpdate, projectRoot string, cachedEdit *agyCachedEditDiff) (TurnItem, string, *agyCachedEditDiff) {
	out := cloneTurnItem(prev)
	title := ""
	if u.Title != nil {
		title = strings.TrimSpace(*u.Title)
	}
	rawKind := ""
	if u.Kind != nil {
		rawKind = strings.TrimSpace(*u.Kind)
	}
	if u.Status != nil {
		switch strings.TrimSpace(*u.Status) {
		case "completed":
			out.Status = "completed"
		case "failed":
			out.Status = "failed"
		default:
			out.Status = "running"
		}
	}

	var inFields struct {
		Command          string `json:"command"`
		CommandLine      string `json:"CommandLine"`
		CommandLineSnake string `json:"command_line"`
		CommandLineCamel string `json:"commandLine"`
		Cwd              string `json:"cwd"`
		CwdCap           string `json:"Cwd"`
		WorkingDirectory string `json:"WorkingDirectory"`
		WorkingDirSnake  string `json:"working_dir"`
		WorkingDirCamel  string `json:"workingDir"`
		Query            string `json:"query"`
		QueryCap         string `json:"Query"`
		URL              string `json:"url"`
		URLCap           string `json:"Url"`
		URLUpper         string `json:"URL"`
		Path             string `json:"path"`
		PathCap          string `json:"Path"`
		AbsPath          string `json:"absolute_path"`
		TargetFile       string `json:"TargetFile"`
		DirectoryPath    string `json:"DirectoryPath"`
		SearchDirectory  string `json:"SearchDirectory"`
		ServerName       string `json:"ServerName"`
		ToolName         string `json:"ToolName"`
		Subagents        []struct {
			Role   string `json:"Role"`
			Prompt string `json:"Prompt"`
			Model  string `json:"Model"`
		} `json:"Subagents"`
		Role       string `json:"Role"`
		RoleLower  string `json:"role"`
		Prompt     string `json:"Prompt"`
		PromptLow  string `json:"prompt"`
		Model      string `json:"Model"`
		ModelLower string `json:"model"`
		TypeName   string `json:"TypeName"`
	}
	if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &inFields)
	}

	var outFields struct {
		CombinedOutput      string `json:"combinedOutput"`
		CombinedOutputSnake string `json:"combined_output"`
		Output              string `json:"output"`
		Text                string `json:"text"`
		Result              string `json:"result"`
		ExitCode            *int32 `json:"exitCode"`
		ExitCodeSnake       *int32 `json:"exit_code"`
		ImagePath           string `json:"imagePath"`
	}
	if len(u.RawOutput) > 0 {
		_ = json.Unmarshal(u.RawOutput, &outFields)
	}

	cmdStr := firstNonEmptyString(inFields.CommandLine, inFields.CommandLineSnake, inFields.CommandLineCamel, inFields.Command)
	cwdStr := firstNonEmptyString(inFields.CwdCap, inFields.WorkingDirectory, inFields.WorkingDirSnake, inFields.WorkingDirCamel, inFields.Cwd)
	locPath := firstNonEmptyString(inFields.TargetFile, inFields.Path, inFields.PathCap, inFields.AbsPath, inFields.DirectoryPath, inFields.SearchDirectory)
	var locLine *int
	if len(u.Locations) > 0 {
		if locPath == "" {
			locPath = strings.TrimSpace(u.Locations[0].Path)
		}
		locLine = u.Locations[0].Line
	}
	urlStr := firstNonEmptyString(inFields.URL, inFields.URLCap, inFields.URLUpper)

	diffs, unifiedPatch := extractAntigravityDiffContent(u.Content, locPath, projectRoot)
	contentText := extractAntigravityToolContentText(u.Content)
	rawOutText := firstNonEmptyString(outFields.CombinedOutput, outFields.CombinedOutputSnake, outFields.Output)
	if rawOutText == "" && len(u.RawOutput) > 0 {
		var plainStr string
		if json.Unmarshal(u.RawOutput, &plainStr) == nil {
			rawOutText = plainStr
		}
	}
	mergedOutput := firstNonEmptyString(rawOutText, contentText)

	isMCP := u.Meta != nil && u.Meta["is_mcp_tool_call"] == true
	lowerTitle := strings.ToLower(title)
	trimmedTitle := strings.TrimRight(lowerTitle, "? ")
	lowerToolName := strings.ToLower(strings.TrimSpace(inFields.ToolName))
	launchedChildren := usagesvc.ParseAntigravitySubagentLaunchOutput(mergedOutput)
	if len(launchedChildren) == 0 {
		if alt := firstNonEmptyString(outFields.Text, outFields.Result); alt != "" {
			launchedChildren = usagesvc.ParseAntigravitySubagentLaunchOutput(alt)
		}
	}
	isSubagentTitle := lowerToolName == "invoke_subagent" || lowerToolName == "start_subagent" ||
		trimmedTitle == "invoke_subagent" || trimmedTitle == "run invoke_subagent" || trimmedTitle == "running invoke_subagent" ||
		trimmedTitle == "start_subagent" || trimmedTitle == "run start_subagent" || trimmedTitle == "running start_subagent"
	isSubagentCall := !isMCP && (prev.Kind == "subagent" || isSubagentTitle || len(inFields.Subagents) > 0 || len(launchedChildren) > 0)
	isListFiles := rawKind == "list" ||
		strings.Contains(lowerTitle, "list_dir") ||
		strings.Contains(lowerTitle, "find_by_name") ||
		strings.Contains(lowerTitle, "list_files")

	var nextCachedEdit *agyCachedEditDiff

	switch {
	case isSubagentCall:
		out.Kind = "subagent"
		out.ToolName = "invoke_subagent"
		nowMs := time.Now().UnixMilli()
		if out.StartedAtMs <= 0 {
			out.StartedAtMs = nowMs
		}
		isAsyncLaunchReceipt := len(launchedChildren) > 0 && out.Status == "completed"
		if isAsyncLaunchReceipt {
			// Antigravity 1.5+ invoke_subagent returns status="completed" immediately after spawning
			// the child conversation asynchronously. Keep the item active until the child settles.
			out.Status = "running"
			out.CompletedAtMs = 0
		}
		subStatus := SubagentStatusRunning
		switch out.Status {
		case "completed":
			subStatus = SubagentStatusCompleted
			if out.CompletedAtMs <= 0 {
				out.CompletedAtMs = nowMs
			}
		case "failed":
			subStatus = SubagentStatusFailed
			if out.CompletedAtMs <= 0 {
				out.CompletedAtMs = nowMs
			}
		case "interrupted", "declined":
			subStatus = SubagentStatusInterrupted
			if out.CompletedAtMs <= 0 {
				out.CompletedAtMs = nowMs
			}
		}
		inRole := firstNonEmptyString(inFields.Role, inFields.RoleLower)
		inPrompt := firstNonEmptyString(inFields.Prompt, inFields.PromptLow)
		inModel := firstNonEmptyString(inFields.Model, inFields.ModelLower)
		if len(inFields.Subagents) > 0 {
			subs := make([]SubagentStateMeta, 0, len(inFields.Subagents))
			roles := make([]string, 0, len(inFields.Subagents))
			for idx, sb := range inFields.Subagents {
				role := strings.TrimSpace(sb.Role)
				if role != "" {
					roles = append(roles, role)
				}
				subID := fmt.Sprintf("antigravity:%s:%d", u.ToolCallID, idx)
				if len(inFields.Subagents) == 1 {
					subID = "antigravity:" + u.ToolCallID
				}
				var existing SubagentStateMeta
				if idx < len(prev.Subagents) {
					existing = prev.Subagents[idx]
				}
				subs = append(subs, SubagentStateMeta{
					SubagentID:    firstNonEmptyString(existing.SubagentID, subID),
					SessionID:     existing.SessionID,
					ThreadID:      existing.ThreadID,
					Role:          firstNonEmptyString(role, existing.Role),
					Title:         firstNonEmptyString(role, existing.Title, "Antigravity subagent"),
					Origin:        SubagentOriginProviderNative,
					Model:         firstNonEmptyString(strings.TrimSpace(sb.Model), existing.Model),
					Status:        subStatus,
					Message:       firstNonEmptyString(strings.TrimSpace(sb.Prompt), existing.Message),
					Result:        existing.Result,
					StartedAtMs:   firstNonZeroInt64(existing.StartedAtMs, out.StartedAtMs),
					CompletedAtMs: out.CompletedAtMs,
				})
			}
			out.Subagents = subs
			if len(roles) > 0 && out.Text == "" {
				out.Text = strings.Join(roles, ", ")
			}
		} else if inRole != "" || inPrompt != "" {
			var existing SubagentStateMeta
			if len(prev.Subagents) > 0 {
				existing = prev.Subagents[0]
			}
			out.Subagents = []SubagentStateMeta{{
				SubagentID:    firstNonEmptyString(existing.SubagentID, "antigravity:"+u.ToolCallID),
				SessionID:     existing.SessionID,
				ThreadID:      existing.ThreadID,
				Role:          firstNonEmptyString(inRole, existing.Role),
				Title:         firstNonEmptyString(inRole, existing.Title, "Antigravity subagent"),
				Origin:        SubagentOriginProviderNative,
				Model:         firstNonEmptyString(inModel, existing.Model),
				Status:        subStatus,
				Message:       firstNonEmptyString(inPrompt, existing.Message),
				Result:        existing.Result,
				StartedAtMs:   firstNonZeroInt64(existing.StartedAtMs, out.StartedAtMs),
				CompletedAtMs: out.CompletedAtMs,
			}}
			if inRole != "" && out.Text == "" {
				out.Text = inRole
			}
		} else if len(out.Subagents) == 0 {
			defaultMsg := title
			if !isAsyncLaunchReceipt {
				defaultMsg = firstNonEmptyString(mergedOutput, title)
			}
			out.Subagents = []SubagentStateMeta{{
				SubagentID:    "antigravity:" + u.ToolCallID,
				Title:         "Antigravity subagent",
				Origin:        SubagentOriginProviderNative,
				Model:         inModel,
				Status:        subStatus,
				Message:       defaultMsg,
				StartedAtMs:   out.StartedAtMs,
				CompletedAtMs: out.CompletedAtMs,
			}}
		} else {
			for i := range out.Subagents {
				out.Subagents[i].Status = subStatus
				if isAsyncLaunchReceipt {
					out.Subagents[i].CompletedAtMs = 0
				} else if out.CompletedAtMs > 0 && out.Subagents[i].CompletedAtMs <= 0 {
					out.Subagents[i].CompletedAtMs = out.CompletedAtMs
				}
			}
		}
		if len(launchedChildren) > 0 {
			for len(out.Subagents) < len(launchedChildren) {
				out.Subagents = append(out.Subagents, SubagentStateMeta{
					Origin:      SubagentOriginProviderNative,
					Model:       inModel,
					Status:      subStatus,
					StartedAtMs: out.StartedAtMs,
				})
			}
			for i, ln := range launchedChildren {
				out.Subagents[i].ThreadID = ln.ConversationID
				out.Subagents[i].SubagentID = "antigravity:" + ln.ConversationID
				if out.Subagents[i].Origin == "" {
					out.Subagents[i].Origin = SubagentOriginProviderNative
				}
				if out.Subagents[i].Role == "" && ln.Role != "" {
					out.Subagents[i].Role = ln.Role
				}
				if out.Subagents[i].Message == "" && ln.Prompt != "" {
					out.Subagents[i].Message = ln.Prompt
				}
				if out.Subagents[i].Title == "" || out.Subagents[i].Title == "Antigravity subagent" || out.Subagents[i].Title == "Antigravity subagent batch" {
					out.Subagents[i].Title = FormatSubagentDisplayTitle("", out.Subagents[i].Role, out.Subagents[i].Message, ln.ConversationID)
				}
				out.Subagents[i].Status = subStatus
				if isAsyncLaunchReceipt {
					out.Subagents[i].CompletedAtMs = 0
				}
			}
		}
		if mergedOutput != "" {
			bounded := truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
			out.Output = bounded
			if subStatus != SubagentStatusRunning && !isAsyncLaunchReceipt {
				for i := range out.Subagents {
					if out.Subagents[i].Result == "" {
						out.Subagents[i].Result = bounded
					}
				}
			}
		}

	case normalizeAntigravityLocalImagePath(outFields.ImagePath) != "":
		out.Kind = "image_view"
		out.Query = normalizeAntigravityLocalImagePath(outFields.ImagePath)

	case len(diffs) > 0 || rawKind == "edit" || rawKind == "delete" || rawKind == "move" || prev.Kind == "file_change":
		out.Kind = "file_change"
		if cachedEdit != nil && (len(cachedEdit.changes) > 0 || cachedEdit.omitted) {
			out.Changes = append([]FileChangeMeta(nil), cachedEdit.changes...)
			unifiedPatch = cachedEdit.patchText
		} else {
			// Try pre-edit real line location matching from rawInput before the edit mutates disk.
			if rawKind == "edit" && locPath != "" && len(u.RawInput) > 0 {
				var preText string
				var hasPre bool
				if out.Status == "running" {
					preText, hasPre = readAntigravityPreEditFile(locPath)
				}
				if locatedPatch, omitted, matched := buildAntigravityLocatedPatch(locPath, u.RawInput, locLine, preText, hasPre); matched {
					relPath := relativizePathIfUnder(locPath, projectRoot)
					if omitted {
						out.Changes = []FileChangeMeta{{
							Path: relPath,
							Kind: "update",
						}}
						unifiedPatch = ""
						nextCachedEdit = &agyCachedEditDiff{
							changes: append([]FileChangeMeta(nil), out.Changes...),
							omitted: true,
						}
					} else if locatedPatch != "" {
						diffBody, add, del := normalizeFileChangeDiff("update", locatedPatch, false)
						out.Changes = []FileChangeMeta{{
							Path:      relPath,
							Kind:      "update",
							Additions: add,
							Deletions: del,
							Diff:      diffBody,
						}}
						if diffBody != "" {
							unifiedPatch = fmt.Sprintf("--- a/%s\n+++ b/%s\n%s", relPath, relPath, diffBody)
						}
						nextCachedEdit = &agyCachedEditDiff{
							changes:   append([]FileChangeMeta(nil), out.Changes...),
							patchText: unifiedPatch,
						}
					}
				} else if !hasPre {
					if addDiff, addCount, omitted, matched := buildAntigravityNewFileDiff(u.RawInput); matched {
						relPath := relativizePathIfUnder(locPath, projectRoot)
						if omitted {
							out.Changes = []FileChangeMeta{{
								Path: relPath,
								Kind: "add",
							}}
							unifiedPatch = ""
							nextCachedEdit = &agyCachedEditDiff{
								changes: append([]FileChangeMeta(nil), out.Changes...),
								omitted: true,
							}
						} else if addDiff != "" {
							out.Changes = []FileChangeMeta{{
								Path:      relPath,
								Kind:      "add",
								Additions: addCount,
								Diff:      addDiff,
							}}
							unifiedPatch = fmt.Sprintf("--- /dev/null\n+++ b/%s\n%s", relPath, addDiff)
							nextCachedEdit = &agyCachedEditDiff{
								changes:   append([]FileChangeMeta(nil), out.Changes...),
								patchText: unifiedPatch,
							}
						}
					}
				}
			}
			if nextCachedEdit == nil {
				if len(diffs) > 0 {
					out.Changes = diffs
					nextCachedEdit = &agyCachedEditDiff{
						changes:   append([]FileChangeMeta(nil), diffs...),
						patchText: unifiedPatch,
					}
				} else if len(out.Changes) == 0 && locPath != "" {
					changeKind := "update"
					if rawKind == "delete" {
						changeKind = "delete"
					}
					out.Changes = []FileChangeMeta{{
						Path: relativizePathIfUnder(locPath, projectRoot),
						Kind: changeKind,
					}}
				}
			}
		}

	case rawKind == "fetch" || strings.Contains(lowerTitle, "search_web") || strings.Contains(lowerTitle, "read_url") || strings.Contains(lowerTitle, "open_page") || strings.Contains(lowerTitle, "find_in_page"):
		out.Kind = "web_search"
		switch {
		case strings.Contains(lowerTitle, "find_in_page"):
			out.Source = "find_in_page"
		case rawKind == "fetch" || strings.Contains(lowerTitle, "read_url") || strings.Contains(lowerTitle, "open_page") || (urlStr != "" && inFields.Query == "" && inFields.QueryCap == ""):
			out.Source = "open_page"
		}
		if q := firstNonEmptyString(inFields.Query, inFields.QueryCap, urlStr, title); q != "" {
			out.Query = q
		}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	case isMCP || inFields.ServerName != "":
		out.Kind = "mcp_tool"
		out.ToolServer = firstNonEmptyString(inFields.ServerName, out.ToolServer, "mcp")
		out.ToolName = firstNonEmptyString(inFields.ToolName, title, out.ToolName)
		if len(u.RawInput) > 0 && out.Query == "" {
			out.Query = truncateUTF8Bytes(string(u.RawInput), 4096)
		}
		if mergedOutput != "" {
			out.Text = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	case isListFiles:
		out.Kind = "command"
		rel := relativizePathIfUnder(locPath, projectRoot)
		if rel != "" {
			out.Command = firstNonEmptyString(out.Command, "list "+rel)
		} else if title != "" && out.Command == "" {
			out.Command = title
		}
		out.Actions = []CommandActionMeta{{
			Kind: "list_files",
			Path: locPath,
			Name: filepath.Base(locPath),
		}}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	case rawKind == "read":
		out.Kind = "command"
		rel := relativizePathIfUnder(locPath, projectRoot)
		if rel != "" {
			out.Command = firstNonEmptyString(out.Command, "read "+rel)
			out.Actions = []CommandActionMeta{{
				Kind: "read",
				Path: locPath,
				Name: filepath.Base(locPath),
			}}
		} else if title != "" && out.Command == "" {
			out.Command = title
		}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	case rawKind == "search":
		out.Kind = "command"
		q := firstNonEmptyString(inFields.Query, inFields.QueryCap, locPath, title)
		out.Command = firstNonEmptyString(out.Command, firstNonEmptyString(cmdStr, title, "search "+q))
		out.Actions = []CommandActionMeta{{
			Kind:  "search",
			Query: q,
			Path:  locPath,
		}}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	default:
		out.Kind = "command"
		if cmdStr != "" {
			out.Command = UnwrapShellCommand(cmdStr)
		} else if out.Command == "" && title != "" {
			out.Command = title
		}
		if cwdStr != "" {
			out.Cwd = cwdStr
		}
		if outFields.ExitCode != nil {
			v := *outFields.ExitCode
			out.ExitCode = &v
		} else if outFields.ExitCodeSnake != nil {
			v := *outFields.ExitCodeSnake
			out.ExitCode = &v
		}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}
	}
	return out, unifiedPatch, nextCachedEdit
}

func extractAntigravityDiffContent(raw json.RawMessage, fallbackPath, projectRoot string) ([]FileChangeMeta, string) {
	if len(raw) == 0 {
		return nil, ""
	}
	var entries []struct {
		Type    string  `json:"type"`
		Path    string  `json:"path"`
		OldText *string `json:"oldText"`
		NewText string  `json:"newText"`
		Patch   *struct {
			Text string `json:"text"`
		} `json:"patch"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return nil, ""
	}
	var changes []FileChangeMeta
	var allPatches []string
	for _, e := range entries {
		if e.Type != "diff" {
			continue
		}
		pth := firstNonEmptyString(e.Path, fallbackPath)
		if pth == "" {
			continue
		}
		relPath := relativizePathIfUnder(pth, projectRoot)
		kind := "update"
		oldStr := ""
		if e.OldText == nil {
			kind = "add"
		} else {
			oldStr = *e.OldText
			if e.NewText == "" && oldStr != "" {
				kind = "delete"
			}
		}
		var diffBody string
		var add, del int
		switch {
		case e.Patch != nil && strings.TrimSpace(e.Patch.Text) != "" && !isCutAntigravityToolText(e.Patch.Text):
			diffBody, add, del = normalizeFileChangeDiff(kind, e.Patch.Text, false)
		case isCutAntigravityToolText(oldStr) || isCutAntigravityToolText(e.NewText):
			// Omit truncated old/new text instead of rendering truncation markers as file content.
		case kind == "add":
			diffBody, add, del = normalizeFileChangeDiff("add", e.NewText, true)
		case kind == "delete":
			diffBody, add, del = normalizeFileChangeDiff("delete", oldStr, true)
		default:
			synth := buildSimpleUnifiedHunk(oldStr, e.NewText)
			diffBody, add, del = normalizeFileChangeDiff("update", synth, false)
		}
		changes = append(changes, FileChangeMeta{
			Path:      relPath,
			Kind:      kind,
			Additions: add,
			Deletions: del,
			Diff:      diffBody,
		})
		if diffBody != "" {
			allPatches = append(allPatches, fmt.Sprintf("--- a/%s\n+++ b/%s\n%s", relPath, relPath, diffBody))
		}
	}
	return changes, strings.Join(allPatches, "\n")
}

func buildSimpleUnifiedHunk(oldText, newText string) string {
	oldClean := strings.ReplaceAll(oldText, "\r\n", "\n")
	newClean := strings.ReplaceAll(newText, "\r\n", "\n")
	if oldClean == newClean {
		return ""
	}
	oldLines := strings.Split(strings.TrimSuffix(oldClean, "\n"), "\n")
	newLines := strings.Split(strings.TrimSuffix(newClean, "\n"), "\n")
	if oldClean == "" {
		oldLines = nil
	}
	if newClean == "" {
		newLines = nil
	}

	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < (len(oldLines)-prefix) && suffix < (len(newLines)-prefix) &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	ctxStart := max(0, prefix-3)
	oldEnd := len(oldLines) - suffix
	newEnd := len(newLines) - suffix
	oldCtxEnd := min(len(oldLines), oldEnd+3)
	newCtxEnd := min(len(newLines), newEnd+3)

	var b strings.Builder
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@", ctxStart+1, oldCtxEnd-ctxStart, ctxStart+1, newCtxEnd-ctxStart)
	for i := ctxStart; i < prefix; i++ {
		b.WriteString("\n ")
		b.WriteString(oldLines[i])
	}
	for i := prefix; i < oldEnd; i++ {
		b.WriteString("\n-")
		b.WriteString(oldLines[i])
	}
	for i := prefix; i < newEnd; i++ {
		b.WriteString("\n+")
		b.WriteString(newLines[i])
	}
	for i := oldEnd; i < oldCtxEnd; i++ {
		b.WriteString("\n ")
		b.WriteString(oldLines[i])
	}
	return b.String()
}

func extractAntigravityToolContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var entries []struct {
		Type    string `json:"type"`
		Content *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return ""
	}
	var parts []string
	for _, e := range entries {
		if e.Type == "content" && e.Content != nil && e.Content.Type == "text" && strings.TrimSpace(e.Content.Text) != "" {
			parts = append(parts, e.Content.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func relativizePathIfUnder(path, root string) string {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" || root == "" {
		return cleanPath
	}
	if rel, err := filepath.Rel(root, cleanPath); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return cleanPath
}

func isPathWithinWorkspaceSafe(path, root string) bool {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(root) == "" {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	slashed := "/" + filepath.ToSlash(rel) + "/"
	if strings.Contains(slashed, "/.git/") || strings.HasSuffix(slashed, "/.env/") {
		return false
	}
	return true
}

func pickAntigravityPermissionOption(options []agyPermissionOption, wantKind string) string {
	for _, o := range options {
		if o.Kind == wantKind && strings.TrimSpace(o.OptionID) != "" {
			return o.OptionID
		}
	}
	return ""
}

func (s *Service) handleAntigravityPermissionRequest(ctx context.Context, req agyPermissionRequest) (any, error) {
	cancelResp := map[string]any{
		"outcome": map[string]any{"outcome": "cancelled"},
	}

	sess, proj, ok := s.store.FindSessionByThreadID(req.SessionID)
	if !ok {
		return cancelResp, nil
	}

	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[req.SessionID]
	mem := s.agySessionApprovals[sess.ID]
	s.agyRuntimeMu.Unlock()
	if ts == nil {
		ts = s.ensureAntigravityOutOfTurnState(req.SessionID)
	}
	if ts != nil {
		ts.touchActivity()
		ts.signalOutOfTurn()
		defer func() {
			ts.touchActivity()
			ts.signalOutOfTurn()
		}()
	}

	turnID := s.activeTurn(sess.ID)
	if turnID == "" && ts != nil {
		turnID = ts.turnID
	}

	// 1. Questions disguised as interaction_* permission calls -> render as Ask Card!
	if strings.HasPrefix(req.ToolCall.ToolCallID, "interaction_") && len(req.Options) > 0 {
		opts := make([]PendingQuestionOption, 0, len(req.Options))
		labelToOptionID := make(map[string]string, len(req.Options))
		for _, o := range req.Options {
			if strings.TrimSpace(o.OptionID) == "" {
				continue
			}
			lbl := firstNonEmptyString(o.Name, o.OptionID)
			opts = append(opts, PendingQuestionOption{
				Label: lbl,
			})
			labelToOptionID[lbl] = o.OptionID
		}
		if len(opts) > 0 {
			qText := firstNonEmptyString(req.ToolCall.Title, "Choose an option.")
			pReq := PendingRequest{
				Kind:      PendingRequestUserInput,
				SessionID: sess.ID,
				ThreadID:  req.SessionID,
				TurnID:    turnID,
				ItemID:    req.ToolCall.ToolCallID,
				Questions: []PendingQuestion{{
					ID:       req.ToolCall.ToolCallID,
					Header:   "Question",
					Question: qText,
					Options:  opts,
				}},
			}
			return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
				switch strings.TrimSpace(decision.Action) {
				case "decline", "cancel":
					return cancelResp, "cancelled", nil
				case "", "accept", "answer", "answered":
					ansList := decision.Answers[req.ToolCall.ToolCallID]
					if len(ansList) == 0 {
						for _, v := range decision.Answers {
							if len(v) > 0 {
								ansList = v
								break
							}
						}
					}
					if len(ansList) == 0 {
						return nil, "", errors.New("please choose an option")
					}
					picked := strings.TrimSpace(ansList[0])
					for _, o := range req.Options {
						if o.OptionID == picked {
							return map[string]any{
								"outcome": map[string]any{"outcome": "selected", "optionId": o.OptionID},
							}, "answered", nil
						}
					}
					if id, found := labelToOptionID[picked]; found {
						return map[string]any{
							"outcome": map[string]any{"outcome": "selected", "optionId": id},
						}, "answered", nil
					}
					return nil, "", errors.New("selected option does not match available choices")
				default:
					return nil, "", fmt.Errorf("unsupported userInput action %q", decision.Action)
				}
			})
		}
	}

	// 2. Scheduler approval gate & dynamic SandboxMode policy evaluation.
	allowOnceID := firstNonEmptyString(
		pickAntigravityPermissionOption(req.Options, "allow_once"),
		pickAntigravityPermissionOption(req.Options, "allow_always"),
	)
	allowAlwaysID := firstNonEmptyString(
		pickAntigravityPermissionOption(req.Options, "allow_always"),
		allowOnceID,
	)
	sessionScopeWarning := ""
	for _, o := range req.Options {
		if o.Kind == "allow_always" && strings.TrimSpace(o.OptionID) != "" {
			sessionScopeWarning = extractAntigravitySecurityWarning(o)
			break
		}
	}
	rejectID := pickAntigravityPermissionOption(req.Options, "reject_once")

	kind := strings.TrimSpace(req.ToolCall.Kind)
	diffs, _ := extractAntigravityDiffContent(req.ToolCall.Content, firstLocationPath(req.ToolCall.Locations), proj.RootPath)
	isEdit := kind == "edit" || kind == "delete" || kind == "move" || len(diffs) > 0

	if !allSchedulersNil(&sess) {
		if hc := s.HookChain(); hc != nil {
			aReq := ApprovalRequest{
				TurnID:   turnID,
				ItemID:   req.ToolCall.ToolCallID,
				Kind:     PendingRequestCommandExecution,
				ToolName: firstNonEmptyString(req.ToolCall.Title, kind),
			}
			if isEdit {
				aReq.Kind = PendingRequestFileChange
				for _, d := range diffs {
					aReq.Changes = append(aReq.Changes, FileChangeMeta{Path: d.Path, Kind: d.Kind})
				}
				if len(aReq.Changes) == 0 {
					for _, loc := range req.ToolCall.Locations {
						if p := strings.TrimSpace(loc.Path); p != "" {
							aReq.Changes = append(aReq.Changes, FileChangeMeta{Path: p, Kind: kind})
						}
					}
				}
			}
			sessCopy := cloneSession(sess)
			if dec, dErr := hc.RunOnApprovalRequest(ctx, &sessCopy, aReq); dErr == nil {
				if dec.Action == ApprovalDeny {
					if rejectID != "" {
						return map[string]any{
							"outcome": map[string]any{"outcome": "selected", "optionId": rejectID},
						}, nil
					}
					return cancelResp, nil
				}
				if dec.Action == ApprovalAllow && allowOnceID != "" {
					return map[string]any{
						"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
					}, nil
				}
			}
		}
	}

	if _, isCtrl := BuiltInControlToolBaseName(firstNonEmptyString(req.ToolCall.Title, kind)); isCtrl && allowOnceID != "" {
		return map[string]any{
			"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
		}, nil
	}

	runtimeMode := NormalizeRuntimeMode(sess.RuntimeMode)

	if runtimeMode == RuntimeModeFullAccess && allowOnceID != "" {
		return map[string]any{
			"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
		}, nil
	}
	if (kind == "read" || kind == "search") && allowOnceID != "" {
		allSafe := len(req.ToolCall.Locations) > 0
		for _, loc := range req.ToolCall.Locations {
			if !isPathWithinWorkspaceSafe(loc.Path, proj.RootPath) {
				allSafe = false
				break
			}
		}
		if allSafe {
			return map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
			}, nil
		}
	}

	if isEdit && allowOnceID != "" {
		if mem.allowEdits {
			return map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
			}, nil
		}
		if runtimeMode == RuntimeModeWorkspaceWrite && len(req.ToolCall.Locations) > 0 {
			allInside := true
			for _, loc := range req.ToolCall.Locations {
				if !isPathWithinWorkspaceSafe(loc.Path, proj.RootPath) {
					allInside = false
					break
				}
			}
			if allInside {
				return map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
				}, nil
			}
		}
	}

	if !isEdit && mem.allowCommands && allowOnceID != "" {
		return map[string]any{
			"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
		}, nil
	}

	// Build PendingRequest for user approval.
	var pReq PendingRequest
	if isEdit {
		changes := diffs
		if len(changes) == 0 {
			for _, loc := range req.ToolCall.Locations {
				changes = append(changes, FileChangeSummary{
					Path: relativizePathIfUnder(loc.Path, proj.RootPath),
					Kind: "update",
				})
			}
		}
		pReq = PendingRequest{
			Kind:                PendingRequestFileChange,
			SessionID:           sess.ID,
			ThreadID:            req.SessionID,
			TurnID:              turnID,
			ItemID:              req.ToolCall.ToolCallID,
			Reason:              req.ToolCall.Title,
			Changes:             changes,
			AllowSessionScope:   allowAlwaysID != "",
			SessionScopeWarning: sessionScopeWarning,
		}
	} else {
		var inCmd struct {
			Command          string `json:"command"`
			CommandLine      string `json:"CommandLine"`
			CommandLineSnake string `json:"command_line"`
			CommandLineCamel string `json:"commandLine"`
			Cwd              string `json:"cwd"`
			CwdCap           string `json:"Cwd"`
			WorkingDirectory string `json:"WorkingDirectory"`
		}
		if len(req.ToolCall.RawInput) > 0 {
			_ = json.Unmarshal(req.ToolCall.RawInput, &inCmd)
		}
		cmd := firstNonEmptyString(inCmd.CommandLine, inCmd.CommandLineSnake, inCmd.CommandLineCamel, inCmd.Command, req.ToolCall.Title)
		cwd := firstNonEmptyString(inCmd.CwdCap, inCmd.WorkingDirectory, inCmd.Cwd, proj.RootPath)
		pReq = PendingRequest{
			Kind:                PendingRequestCommandExecution,
			SessionID:           sess.ID,
			ThreadID:            req.SessionID,
			TurnID:              turnID,
			ItemID:              req.ToolCall.ToolCallID,
			Reason:              req.ToolCall.Title,
			Command:             UnwrapShellCommand(cmd),
			Cwd:                 cwd,
			AllowSessionScope:   allowAlwaysID != "",
			SessionScopeWarning: sessionScopeWarning,
		}
	}

	return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
		action := strings.TrimSpace(decision.Action)
		grantSession := action == "acceptForSession" || (action == "accept" && strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session"))
		switch action {
		case "accept", "acceptForSession":
			chosen := allowOnceID
			outcome := "accepted"
			if grantSession && allowAlwaysID != "" {
				chosen = allowAlwaysID
				outcome = "acceptedForSession"
				s.agyRuntimeMu.Lock()
				if s.agySessionApprovals == nil {
					s.agySessionApprovals = make(map[string]agySessionApprovalMemory)
				}
				cur := s.agySessionApprovals[sess.ID]
				if isEdit {
					cur.allowEdits = true
				} else {
					cur.allowCommands = true
				}
				s.agySessionApprovals[sess.ID] = cur
				s.agyRuntimeMu.Unlock()
			}
			if chosen == "" {
				return nil, "", errors.New("no allow option offered by Antigravity")
			}
			return map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": chosen},
			}, outcome, nil
		case "decline":
			if rejectID != "" {
				return map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": rejectID},
				}, "declined", nil
			}
			return cancelResp, "declined", nil
		case "cancel":
			return cancelResp, "cancelled", nil
		default:
			return nil, "", fmt.Errorf("unsupported approval action %q", action)
		}
	})
}

func firstLocationPath(locs []struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}) string {
	if len(locs) > 0 {
		return locs[0].Path
	}
	return ""
}

type agyParsedFormField struct {
	id          string
	kind        string // "text", "number", "integer", "boolean", "choice", "multiChoice"
	title       string
	description string
	required    bool
	options     []PendingQuestionOption
	optionVals  map[string]string // label -> raw value
	validValues map[string]bool
	companionID string
}

func parseAntigravityElicitationQuestions(rawSchema json.RawMessage, fallbackMessage string) ([]PendingQuestion, func(map[string][]string) (map[string]any, error), bool) {
	if len(rawSchema) == 0 {
		return nil, nil, false
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if json.Unmarshal(rawSchema, &schema) != nil || len(schema.Properties) == 0 {
		return nil, nil, false
	}
	reqSet := make(map[string]bool, len(schema.Required))
	for _, r := range schema.Required {
		reqSet[r] = true
	}

	rawOrder := orderedObjectKeysFromRaw(rawSchema, "properties")
	keys := make([]string, 0, len(schema.Properties))
	seenKey := make(map[string]bool, len(schema.Properties))
	for _, k := range rawOrder {
		if _, ok := schema.Properties[k]; ok && !seenKey[k] {
			seenKey[k] = true
			keys = append(keys, k)
		}
	}
	if len(keys) < len(schema.Properties) {
		rest := make([]string, 0, len(schema.Properties)-len(keys))
		for k := range schema.Properties {
			if !seenKey[k] {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		keys = append(keys, rest...)
	}

	byID := make(map[string]*agyParsedFormField, len(keys))
	ordered := make([]*agyParsedFormField, 0, len(keys))

	for _, id := range keys {
		var prop struct {
			Type        string          `json:"type"`
			Title       string          `json:"title"`
			Description string          `json:"description"`
			Enum        []string        `json:"enum"`
			OneOf       json.RawMessage `json:"oneOf"`
			Items       *struct {
				Type  string          `json:"type"`
				Enum  []string        `json:"enum"`
				AnyOf json.RawMessage `json:"anyOf"`
			} `json:"items"`
		}
		if json.Unmarshal(schema.Properties[id], &prop) != nil {
			return nil, nil, false
		}
		pf := &agyParsedFormField{
			id:          id,
			title:       strings.TrimSpace(prop.Title),
			description: strings.TrimSpace(prop.Description),
			required:    reqSet[id],
			optionVals:  make(map[string]string),
			validValues: make(map[string]bool),
		}
		switch prop.Type {
		case "string":
			opts, vals := parseSchemaChoiceOptions(prop.Enum, prop.OneOf)
			if len(opts) > 0 {
				pf.kind = "choice"
				pf.options = opts
				for i, o := range opts {
					pf.optionVals[o.Label] = vals[i]
					pf.validValues[vals[i]] = true
				}
			} else {
				pf.kind = "text"
			}
		case "array":
			if prop.Items == nil {
				return nil, nil, false
			}
			opts, vals := parseSchemaChoiceOptions(prop.Items.Enum, prop.Items.AnyOf)
			if len(opts) == 0 {
				return nil, nil, false
			}
			pf.kind = "multiChoice"
			pf.options = opts
			for i, o := range opts {
				pf.optionVals[o.Label] = vals[i]
				pf.validValues[vals[i]] = true
			}
		case "boolean":
			pf.kind = "boolean"
			pf.options = []PendingQuestionOption{
				{Label: "Yes", Description: "true"},
				{Label: "No", Description: "false"},
			}
			pf.optionVals["Yes"] = "true"
			pf.optionVals["No"] = "false"
			pf.validValues["true"] = true
			pf.validValues["false"] = true
		case "number", "integer":
			pf.kind = prop.Type
		default:
			return nil, nil, false
		}
		byID[id] = pf
		ordered = append(ordered, pf)
	}

	// Fold Antigravity's companion `write_in_<N>` (for `select_<N>`), `<id>_other`,
	// or `<id>__other` into IsOther on the choice question.
	folded := make(map[string]bool)
	for _, pf := range ordered {
		if pf.kind != "choice" && pf.kind != "multiChoice" {
			continue
		}
		var candIDs []string
		if strings.HasPrefix(pf.id, "select_") {
			candIDs = append(candIDs, "write_in_"+strings.TrimPrefix(pf.id, "select_"))
		}
		candIDs = append(candIDs, pf.id+"_other", pf.id+"__other")
		for _, cid := range candIDs {
			if comp, exists := byID[cid]; exists && comp.kind == "text" && !comp.required {
				pf.companionID = cid
				folded[cid] = true
				break
			}
		}
	}

	var activeFields []*agyParsedFormField
	for _, pf := range ordered {
		if folded[pf.id] {
			continue
		}
		activeFields = append(activeFields, pf)
	}
	sortIndexedAntigravityFormFields(activeFields)

	questions := make([]PendingQuestion, 0, len(activeFields))
	for _, pf := range activeFields {
		header := pf.title
		if header == "" {
			header = fmt.Sprintf("Question %d", len(questions)+1)
		}
		companionQuestion := ""
		if pf.companionID != "" {
			if comp := byID[pf.companionID]; comp != nil {
				for _, prefix := range []string{"Optional free-form answer to:", "Optional custom answer to:"} {
					if strings.HasPrefix(comp.description, prefix) {
						companionQuestion = strings.TrimSpace(strings.TrimPrefix(comp.description, prefix))
						break
					}
				}
			}
		}
		qText := firstNonEmptyString(pf.description, pf.title, companionQuestion, fallbackMessage, header)
		questions = append(questions, PendingQuestion{
			ID:            pf.id,
			Header:        header,
			Question:      qText,
			IsOther:       pf.companionID != "" || pf.kind == "text" || pf.kind == "number" || pf.kind == "integer",
			IsMultiSelect: pf.kind == "multiChoice",
			Options:       pf.options,
		})
	}
	if len(questions) == 0 {
		return nil, nil, false
	}

	buildContent := func(answers map[string][]string) (map[string]any, error) {
		content := make(map[string]any)
		for _, pf := range activeFields {
			rawAns := answers[pf.id]
			switch pf.kind {
			case "text":
				val := ""
				if len(rawAns) > 0 {
					val = rawAns[0]
				}
				if pf.required && strings.TrimSpace(val) == "" {
					return nil, fmt.Errorf("answer required for %s", firstNonEmptyString(pf.title, pf.id))
				}
				if val != "" || pf.required {
					content[pf.id] = val
				}
			case "number", "integer":
				if len(rawAns) == 0 || strings.TrimSpace(rawAns[0]) == "" {
					if pf.required {
						return nil, fmt.Errorf("numeric answer required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					continue
				}
				numStr := strings.TrimSpace(rawAns[0])
				if pf.kind == "integer" {
					iv, err := strconv.ParseInt(numStr, 10, 64)
					if err != nil {
						return nil, fmt.Errorf("integer required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					content[pf.id] = iv
				} else {
					fv, err := strconv.ParseFloat(numStr, 64)
					if err != nil {
						return nil, fmt.Errorf("number required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					content[pf.id] = fv
				}
			case "boolean":
				if len(rawAns) == 0 {
					if pf.required {
						return nil, fmt.Errorf("selection required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					continue
				}
				mapped := pf.optionVals[rawAns[0]]
				if mapped == "" {
					mapped = strings.ToLower(strings.TrimSpace(rawAns[0]))
				}
				content[pf.id] = (mapped == "true")
			case "choice":
				var chosen string
				var custom []string
				for _, a := range rawAns {
					if strings.TrimSpace(a) == "" {
						continue
					}
					if v, ok := pf.optionVals[a]; ok {
						if chosen == "" {
							chosen = v
						} else if pf.companionID != "" {
							custom = append(custom, a)
						}
					} else if pf.validValues[a] {
						if chosen == "" {
							chosen = a
						} else if pf.companionID != "" {
							custom = append(custom, a)
						}
					} else if pf.companionID != "" {
						custom = append(custom, a)
					} else if chosen == "" {
						return nil, fmt.Errorf("invalid choice for %s", firstNonEmptyString(pf.title, pf.id))
					}
				}
				if chosen == "" && len(custom) == 0 {
					if pf.required {
						return nil, fmt.Errorf("selection required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					continue
				}
				if chosen != "" {
					content[pf.id] = chosen
				}
				if len(custom) > 0 && pf.companionID != "" {
					content[pf.companionID] = strings.Join(custom, ", ")
				}
			case "multiChoice":
				var selected []string
				var custom []string
				for _, a := range rawAns {
					if v, ok := pf.optionVals[a]; ok {
						if !slices.Contains(selected, v) {
							selected = append(selected, v)
						}
					} else if pf.validValues[a] {
						if !slices.Contains(selected, a) {
							selected = append(selected, a)
						}
					} else if pf.companionID != "" && strings.TrimSpace(a) != "" {
						custom = append(custom, a)
					}
				}
				if len(selected) > 0 || (pf.required && len(custom) == 0) {
					content[pf.id] = selected
				}
				if len(custom) > 0 && pf.companionID != "" {
					content[pf.companionID] = strings.Join(custom, ", ")
				}
			}
		}
		return content, nil
	}

	return questions, buildContent, true
}

func sortIndexedAntigravityFormFields(fields []*agyParsedFormField) {
	if len(fields) < 2 {
		return
	}
	parseIndexed := func(id string) (prefix string, idx int, ok bool) {
		i := len(id)
		for i > 0 && id[i-1] >= '0' && id[i-1] <= '9' {
			i--
		}
		if i == 0 || i == len(id) {
			return "", 0, false
		}
		n, err := strconv.Atoi(id[i:])
		if err != nil {
			return "", 0, false
		}
		return id[:i], n, true
	}
	basePrefix, _, ok := parseIndexed(fields[0].id)
	if !ok {
		return
	}
	type indexedField struct {
		pf  *agyParsedFormField
		idx int
	}
	items := make([]indexedField, len(fields))
	for i, pf := range fields {
		pfx, idx, ok := parseIndexed(pf.id)
		if !ok || pfx != basePrefix {
			return
		}
		items[i] = indexedField{pf: pf, idx: idx}
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].idx < items[j].idx
	})
	for i, it := range items {
		fields[i] = it.pf
	}
}

func parseSchemaChoiceOptions(enumVals []string, titledRaw json.RawMessage) ([]PendingQuestionOption, []string) {
	if len(titledRaw) > 0 {
		var entries []struct {
			Const       string `json:"const"`
			Title       string `json:"title"`
			Description string `json:"description"`
		}
		if json.Unmarshal(titledRaw, &entries) == nil && len(entries) > 0 {
			var opts []PendingQuestionOption
			var vals []string
			for _, e := range entries {
				if e.Const == "" {
					continue
				}
				lbl := firstNonEmptyString(e.Title, e.Const)
				opts = append(opts, PendingQuestionOption{
					Label:       lbl,
					Description: strings.TrimSpace(e.Description),
				})
				vals = append(vals, e.Const)
			}
			if len(opts) > 0 {
				return opts, vals
			}
		}
	}
	if len(enumVals) > 0 {
		opts := make([]PendingQuestionOption, 0, len(enumVals))
		vals := make([]string, 0, len(enumVals))
		for _, v := range enumVals {
			if strings.TrimSpace(v) == "" {
				continue
			}
			opts = append(opts, PendingQuestionOption{Label: v})
			vals = append(vals, v)
		}
		return opts, vals
	}
	return nil, nil
}

func (s *Service) handleAntigravityElicitationRequest(ctx context.Context, req agyElicitationRequest) (any, error) {
	cancelResp := map[string]any{"action": "cancel"}
	declineResp := map[string]any{"action": "decline"}

	sessID := ""
	threadID := strings.TrimSpace(req.SessionID)
	turnID := ""

	if threadID != "" {
		if sess, _, ok := s.store.FindSessionByThreadID(threadID); ok {
			sessID = sess.ID
			turnID = s.activeTurn(sess.ID)
		}
	}
	if sessID == "" {
		// Only fall back when exactly one Antigravity turn is active so omitted sessionId
		// never routes an elicitation prompt to an arbitrary wrong session.
		s.agyRuntimeMu.Lock()
		if len(s.agyActiveTurns) == 1 {
			for tid, ts := range s.agyActiveTurns {
				sessID = ts.sessionID
				threadID = tid
				turnID = ts.turnID
				break
			}
		}
		s.agyRuntimeMu.Unlock()
	}
	if sessID == "" {
		return declineResp, nil
	}
	s.agyRuntimeMu.Lock()
	elicitTurn := s.agyActiveTurns[threadID]
	s.agyRuntimeMu.Unlock()
	if elicitTurn == nil && threadID != "" {
		elicitTurn = s.ensureAntigravityOutOfTurnState(threadID)
	}
	if elicitTurn != nil {
		if turnID == "" {
			turnID = elicitTurn.turnID
		}
		elicitTurn.touchActivity()
		elicitTurn.signalOutOfTurn()
		defer func() {
			elicitTurn.touchActivity()
			elicitTurn.signalOutOfTurn()
		}()
	}

	if strings.EqualFold(strings.TrimSpace(req.Mode), "url") || strings.TrimSpace(req.URL) != "" {
		pReq := PendingRequest{
			Kind:            PendingRequestMcpElicitation,
			SessionID:       sessID,
			ThreadID:        threadID,
			TurnID:          turnID,
			Reason:          req.Message,
			ServerName:      "Antigravity",
			ElicitationMode: "url",
			ElicitationURL:  strings.TrimSpace(req.URL),
		}
		return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
			switch strings.TrimSpace(decision.Action) {
			case "accept":
				return map[string]any{"action": "accept"}, "accepted", nil
			case "decline":
				return declineResp, "declined", nil
			case "cancel":
				return cancelResp, "cancelled", nil
			default:
				return nil, "", fmt.Errorf("unsupported elicitation action %q", decision.Action)
			}
		})
	}

	questions, buildContent, ok := parseAntigravityElicitationQuestions(req.RequestedSchema, req.Message)
	if !ok {
		return declineResp, nil
	}
	itemID := firstNonEmptyString(req.ElicitationID, newID("ask"))
	pReq := PendingRequest{
		Kind:      PendingRequestUserInput,
		SessionID: sessID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    itemID,
		Reason:    req.Message,
		Questions: questions,
	}
	return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
		switch strings.TrimSpace(decision.Action) {
		case "", "accept", "answer", "answered":
			content, err := buildContent(decision.Answers)
			if err != nil {
				return nil, "", err
			}
			return map[string]any{
				"action":  "accept",
				"content": content,
			}, "answered", nil
		case "decline":
			return declineResp, "declined", nil
		case "cancel":
			return cancelResp, "cancelled", nil
		default:
			return nil, "", fmt.Errorf("unsupported userInput action %q", decision.Action)
		}
	})
}

func (s *Service) interruptAntigravityTurn(ctx context.Context, sess Session) error {
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	_, queued := s.activeOrRequestInterrupt(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	if queued || threadID == "" {
		return nil
	}

	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[threadID]
	curClient := s.antigravityClientForThreadLocked(threadID)
	if s.agyLoadedSessions == nil {
		s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := s.agyLoadedSessions[threadID]
	hadPendingWakeup := meta.pendingWakeupSessionID != ""
	meta.suppressOutOfTurnUntil = time.Now().Add(3 * time.Second)
	meta.clearPendingWakeup()
	s.agyLoadedSessions[threadID] = meta
	s.agyRuntimeMu.Unlock()

	if ts != nil {
		if ts.isOutOfTurn {
			ts.requestOutOfTurnFinish("interrupted")
		}
		if ts.cancelPrompt != nil {
			ts.cancelPrompt()
		}
		select {
		case <-ts.doneCh:
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
		}
		s.settleAntigravityDetachedTools(threadID, "interrupted")
		return nil
	}
	s.settleAntigravityDetachedTools(threadID, "interrupted")
	s.clearIdleAntigravityCycles([]string{sess.ID})
	if hadPendingWakeup {
		s.notifyBackgroundWorkChanged()
	}
	if curClient != nil {
		return curClient.SessionCancel(threadID)
	}
	return nil
}

func (s *Service) steerAntigravityTurn(ctx context.Context, sess Session, opts StartTurnOptions) (Session, string, bool, error) {
	s.resetSchedulerLoopCount(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[threadID]
	s.agyRuntimeMu.Unlock()

	if ts != nil {
		if ts.isOutOfTurn {
			ts.requestOutOfTurnFinish("interrupted")
		}
		if ts.cancelPrompt != nil {
			ts.cancelPrompt()
		}
		waitGrace := agyPromptCancelGrace + 500*time.Millisecond
		if waitGrace < 2*time.Second {
			waitGrace = 2 * time.Second
		}
		select {
		case <-ts.doneCh:
		case <-time.After(waitGrace):
			s.recycleAntigravityClient()
		case <-ctx.Done():
			return Session{}, "", false, ctx.Err()
		}
	}
	startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.toTurnOptions())
	return startedSess, startedTurn, false, err
}

func (s *Service) hydrateAntigravitySession(ctx context.Context, sess Session) (HydrateResult, error) {
	_ = ctx
	s.FlushSession(sess.ID)
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))

	res := HydrateResult{
		Session:         sess,
		ActiveTurnID:    s.activeTurn(sess.ID),
		PendingRequests: s.PendingRequests(sess.ID),
		AnsweredInputs:  s.answeredInputsForSession(sess.ID),
		QueuedTurns:     s.QueuedTurns(sess.ID),
		TokenUsage:      s.tokenUsageForSession(sess.ID),
		Goal:            cloneGoal(sess.Schedulers.Goal),
		LastSeq:         s.SessionLastSeq(sess.ID),
	}

	hist := s.loadRawAntigravitySessionData(sess.ID)
	threadID := firstNonEmptyString(sess.NativeThreadIDForEngine(EngineAntigravity), hist.ThreadID)
	liveOnlyTurns, liveActiveID := s.overlayLiveStreamOnHydrate(sess.ID, res.ActiveTurnID, nil)
	isNativeSubagent := sess.IsSubagent() && sess.ProviderSubagent != nil && sess.ProviderSubagent.Origin == SubagentOriginProviderNative
	if isNativeSubagent && threadID != "" {
		if importedTurns := s.hydrateExternalAntigravityTranscript(threadID, hist.ExternalAppDataDir); len(importedTurns) > 0 {
			hist.Turns = importedTurns
			hist.ThreadID = threadID
			if IsSubagentSettledStatus(sess.ProviderSubagent.Status) {
				s.saveAntigravitySessionData(sess.ID, hist)
			}
		}
	} else if s.shouldHydrateExternalAntigravityTranscript(sess, hist, firstNonEmptyString(res.ActiveTurnID, liveActiveID), liveOnlyTurns) {
		if importedTurns := s.hydrateExternalAntigravityTranscript(threadID, hist.ExternalAppDataDir); len(importedTurns) > 0 {
			hist.Turns = importedTurns
			hist.ThreadID = threadID
			s.saveAntigravitySessionData(sess.ID, hist)
		}
	}
	if dedupedTurns, changed := dedupeAntigravityTranscriptShadowTurns(hist.Turns, threadID); changed {
		hist.Turns = dedupedTurns
		s.saveAntigravitySessionData(sess.ID, hist)
	}

	turns := make([]HydrateTurn, len(hist.Turns))
	for i, t := range hist.Turns {
		turns[i] = cloneTurnForBudget(t)
	}
	turns, res.ActiveTurnID = s.overlayLiveStreamOnHydrate(sess.ID, res.ActiveTurnID, turns)
	s.overlayAntigravityDetachedToolOutputs(threadID, turns)
	turns, _ = dedupeAntigravityTranscriptShadowTurns(turns, threadID)
	turns = s.overlayPersistedSchedulerEvents(sess.ID, turns)
	if current, _, ok := s.store.FindSessionAny(sess.ID); ok {
		res.Session = current
	}
	stripConversationContextFromTurns(turns, res.Session)

	res.Turns = turns
	hasEarlier := false
	res.HasEarlierTurns = &hasEarlier
	if res.TokenUsage == nil && hist.TokenUsage != nil {
		res.TokenUsage = cloneTokenUsage(hist.TokenUsage)
		s.seedTokenUsageIfAbsent(sess.ID, res.TokenUsage)
	}
	res.TokenUsage = s.healAntigravityHydratedTokenUsage(sess, threadID, res.TokenUsage)
	res.TurnDiff = firstNonEmptyString(s.sessionTurnDiff(sess.ID), hist.TurnDiff)
	res.Session.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&res.Session, s.backgroundTaskStateForSession(sess.ID))
	res.PendingRequests = s.PendingRequests(sess.ID)
	res.AnsweredInputs = s.answeredInputsForSession(sess.ID)
	res.QueuedTurns = s.QueuedTurns(sess.ID)
	res.Warnings = s.sessionWarnings(sess.ID)
	res.LastSeq = s.SessionLastSeq(sess.ID)

	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	return res, nil
}

func (s *Service) hasActiveAntigravityTurn(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	s.agyRuntimeMu.Lock()
	defer s.agyRuntimeMu.Unlock()
	for _, ts := range s.agyActiveTurns {
		if ts != nil && ts.sessionID == sessionID {
			return true
		}
	}
	return false
}

// shouldHydrateExternalAntigravityTranscript prevents scraping agy's live transcript.jsonl while
// Kong's own Turn 1 is still streaming in memory (before finalizeAntigravityTurnItems persists it).
// Otherwise a mid-turn hydrate writes a synthetic "<threadID>-turn-1" containing raw harness XML
// wrappers, causing Turn 1 to appear twice once overlaid/finalized with Kong's real "turn-..." ID.
func (s *Service) shouldHydrateExternalAntigravityTranscript(
	sess Session,
	hist persistedAntigravitySessionData,
	activeTurnID string,
	liveTurns []HydrateTurn,
) bool {
	if len(hist.Turns) > 0 {
		return false
	}
	if strings.TrimSpace(firstNonEmptyString(sess.ActiveNativeThreadID(), hist.ThreadID)) == "" {
		return false
	}
	if strings.TrimSpace(activeTurnID) != "" || len(liveTurns) > 0 {
		return false
	}
	if sess.Status == "running" || s.hasActiveAntigravityTurn(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now()) {
		return false
	}
	return true
}

func firstTurnUserTextNormalized(t HydrateTurn) string {
	for _, it := range t.Items {
		if it.Kind == "user" {
			return strings.Join(strings.Fields(unwrapAntigravityTranscriptUserText(it.Text)), " ")
		}
	}
	return ""
}

// dedupeAntigravityTranscriptShadowTurns self-heals sessions where a mid-turn transcript scrape
// previously stored a synthetic "<threadID>-turn-N" immediately before Kong's real "turn-..."
// for the exact same user message.
func dedupeAntigravityTranscriptShadowTurns(turns []HydrateTurn, threadID string) ([]HydrateTurn, bool) {
	tid := strings.TrimSpace(threadID)
	if len(turns) < 2 || tid == "" {
		return turns, false
	}
	synthPrefix := tid + "-turn-"
	changed := false
	out := make([]HydrateTurn, 0, len(turns))
	for i := 0; i < len(turns); i++ {
		cur := turns[i]
		if i+1 < len(turns) && strings.HasPrefix(cur.TurnID, synthPrefix) && strings.HasPrefix(turns[i+1].TurnID, "turn-") {
			next := turns[i+1]
			curPrompt := firstTurnUserTextNormalized(cur)
			nextPrompt := firstTurnUserTextNormalized(next)
			closeInTime := cur.StartedAtMs == 0 || next.StartedAtMs == 0 ||
				(cur.StartedAtMs-next.StartedAtMs <= 120_000 && next.StartedAtMs-cur.StartedAtMs <= 120_000)
			if curPrompt != "" && curPrompt == nextPrompt && closeInTime {
				changed = true
				continue
			}
		}
		out = append(out, cur)
	}
	if !changed {
		return turns, false
	}
	return out, true
}

func (s *Service) hydrateExternalAntigravityTranscript(threadID, externalAppDir string) []HydrateTurn {
	if !isSafeAntigravityThreadID(threadID) {
		return nil
	}
	var dirs []string
	if strings.TrimSpace(externalAppDir) != "" {
		dirs = append(dirs, externalAppDir)
	}
	if acpDir := s.antigravityACPDataDir(); acpDir != "" {
		dirs = append(dirs, acpDir)
	}
	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir != "" && !s.purePATHOnly {
		for _, name := range []string{"antigravity-cli", "antigravity", "antigravity-ide"} {
			dirs = append(dirs, filepath.Join(homeDir, ".gemini", name))
		}
	}

	for _, dir := range dirs {
		for _, fileName := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
			p := filepath.Join(dir, "brain", threadID, ".system_generated", "logs", fileName)
			if turns := parseAntigravityTranscriptJSONL(p, threadID); len(turns) > 0 {
				return turns
			}
		}
	}
	return nil
}

func (s *Service) summarizeAntigravitySubagentTranscript(conversationID string) string {
	turns := s.hydrateExternalAntigravityTranscript(conversationID, "")
	for i := len(turns) - 1; i >= 0; i-- {
		for j := len(turns[i].Items) - 1; j >= 0; j-- {
			it := turns[i].Items[j]
			if it.Kind == "assistant" && strings.TrimSpace(it.Text) != "" {
				return CleanSubagentResultPreview(it.Text, 400)
			}
		}
		if strings.TrimSpace(turns[i].ErrorMessage) != "" {
			return CleanSubagentResultPreview(turns[i].ErrorMessage, 400)
		}
	}
	return ""
}

func parseAntigravityTranscriptJSONL(path, threadID string) []HydrateTurn {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	var turns []HydrateTurn
	var cur *HydrateTurn
	stepSeq := 0

	flushTurn := func() {
		if cur != nil && len(cur.Items) > 0 {
			turns = append(turns, *cur)
		}
		cur = nil
	}

	for scanner.Scan() {
		var row struct {
			StepIndex int    `json:"step_index"`
			Type      string `json:"type"`
			Status    string `json:"status"`
			CreatedAt string `json:"created_at"`
			Content   string `json:"content"`
			Thinking  string `json:"thinking"`
			Error     string `json:"error"`
			ToolCalls []struct {
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Args      json.RawMessage `json:"args"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			continue
		}
		stepSeq++
		switch strings.ToUpper(strings.TrimSpace(row.Type)) {
		case "SYSTEM_MESSAGE":
			// Skip opening launch-prompt envelope (step_index 0), matching T3 Code AntigravityChildWork.ts.
			continue
		case "USER_INPUT":
			cleanUserText := unwrapAntigravityTranscriptUserText(row.Content)
			if strings.TrimSpace(cleanUserText) == "" {
				continue
			}
			flushTurn()
			tsMs := int64(0)
			if t, tErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(row.CreatedAt)); tErr == nil {
				tsMs = t.UnixMilli()
			}
			turnID := fmt.Sprintf("%s-turn-%d", threadID, len(turns)+1)
			cur = &HydrateTurn{
				TurnID:      turnID,
				Status:      "completed",
				StartedAtMs: tsMs,
				Items: []TurnItem{{
					ID:     fmt.Sprintf("%s-u-%d", turnID, stepSeq),
					Kind:   "user",
					Text:   truncateUTF8Bytes(cleanUserText, maxHydrateItemTextBytes),
					Status: "completed",
				}},
			}
		case "PLANNER_RESPONSE":
			if cur == nil {
				turnID := fmt.Sprintf("%s-turn-%d", threadID, len(turns)+1)
				cur = &HydrateTurn{TurnID: turnID, Status: "completed"}
			}
			if strings.TrimSpace(row.Thinking) != "" {
				cur.Items = append(cur.Items, TurnItem{
					ID:          fmt.Sprintf("%s-th-%d", cur.TurnID, stepSeq),
					Kind:        "thought",
					ThoughtText: truncateUTF8Bytes(row.Thinking, maxHydrateItemTextBytes),
					Status:      "completed",
				})
			}
			for tcIdx, tc := range row.ToolCalls {
				tcID := firstNonEmptyString(tc.ID, fmt.Sprintf("%s-tc-%d-%d", cur.TurnID, stepSeq, tcIdx))
				rawArgs := tc.Args
				if len(rawArgs) == 0 {
					rawArgs = tc.Arguments
				}
				cur.Items = append(cur.Items, buildTranscriptToolTurnItem(tcID, tc.Name, rawArgs))
			}
			if cleanContent := stripAntigravityControlComments(row.Content); strings.TrimSpace(cleanContent) != "" {
				cur.Items = append(cur.Items, TurnItem{
					ID:     fmt.Sprintf("%s-a-%d", cur.TurnID, stepSeq),
					Kind:   "assistant",
					Text:   truncateUTF8Bytes(cleanContent, maxHydrateItemTextBytes),
					Status: "completed",
				})
			}
			if strings.TrimSpace(row.Error) != "" {
				cur.Status = "failed"
				cur.ErrorMessage = truncateUTF8Bytes(strings.TrimSpace(row.Error), 2048)
			}
		default:
			if strings.TrimSpace(row.Error) != "" {
				if cur == nil {
					turnID := fmt.Sprintf("%s-turn-%d", threadID, len(turns)+1)
					cur = &HydrateTurn{TurnID: turnID, Status: "failed"}
				}
				cur.Status = "failed"
				cur.ErrorMessage = truncateUTF8Bytes(strings.TrimSpace(row.Error), 2048)
			}
		}
	}
	flushTurn()
	return turns
}

func buildTranscriptToolTurnItem(id, name string, rawArgs json.RawMessage) TurnItem {
	decoded := decodeAntigravityTranscriptArgs(rawArgs)
	argVal := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(decoded[k]); v != "" {
				return v
			}
		}
		return ""
	}
	pathVal := argVal("AbsolutePath", "absolute_path", "TargetFile", "target_file", "Path", "path", "DirectoryPath", "directory_path", "SearchDirectory", "search_directory")
	cmdVal := argVal("CommandLine", "command_line", "commandLine", "command")
	queryVal := argVal("Query", "query", "Pattern", "pattern")
	urlVal := argVal("Url", "url", "URL")
	lower := strings.ToLower(strings.TrimSpace(name))

	switch lower {
	case "read_file", "view_file", "client_view_file":
		if pathVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "command",
				Command: "Read " + filepath.Base(pathVal),
				Actions: []CommandActionMeta{{Kind: "read", Path: pathVal, Name: filepath.Base(pathVal)}},
				Status:  "completed",
			}
		}
	case "list_dir", "find_by_name", "list_files":
		return TurnItem{
			ID:      id,
			Kind:    "command",
			Command: firstNonEmptyString("List "+filepath.Base(pathVal), name),
			Actions: []CommandActionMeta{{Kind: "list_files", Path: pathVal, Name: filepath.Base(pathVal)}},
			Status:  "completed",
		}
	case "grep_search", "search_files":
		q := firstNonEmptyString(queryVal, pathVal, name)
		return TurnItem{
			ID:      id,
			Kind:    "command",
			Command: "Search " + q,
			Actions: []CommandActionMeta{{Kind: "search", Query: q, Path: pathVal}},
			Status:  "completed",
		}
	case "search_web":
		return TurnItem{
			ID:     id,
			Kind:   "web_search",
			Query:  firstNonEmptyString(queryVal, name),
			Status: "completed",
		}
	case "read_url_content", "open_page":
		return TurnItem{
			ID:     id,
			Kind:   "web_search",
			Source: "open_page",
			Query:  firstNonEmptyString(urlVal, queryVal, name),
			Status: "completed",
		}
	case "invoke_subagent", "start_subagent":
		role := argVal("Role", "role")
		prompt := argVal("Prompt", "prompt")
		model := argVal("Model", "model")
		return TurnItem{
			ID:       id,
			Kind:     "subagent",
			ToolName: "invoke_subagent",
			Text:     role,
			Status:   "completed",
			Subagents: []SubagentStateMeta{{
				SubagentID: "antigravity:" + id,
				Role:       role,
				Title:      firstNonEmptyString(role, "Antigravity subagent"),
				Origin:     SubagentOriginProviderNative,
				Model:      model,
				Status:     SubagentStatusCompleted,
				Message:    prompt,
			}},
		}
	case "run_command":
		if cmdVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "command",
				Command: UnwrapShellCommand(cmdVal),
				Status:  "completed",
			}
		}
	case "write_to_file", "write_file":
		if pathVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "file_change",
				Changes: []FileChangeMeta{{Path: pathVal, Kind: "add"}},
				Status:  "completed",
			}
		}
	case "edit_file", "replace_file_content", "multi_replace_file_content":
		if pathVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "file_change",
				Changes: []FileChangeMeta{{Path: pathVal, Kind: "update"}},
				Status:  "completed",
			}
		}
	}
	return TurnItem{
		ID:      id,
		Kind:    "command",
		Command: firstNonEmptyString(name, "tool"),
		Output:  truncateHeadTailUTF8Bytes(string(rawArgs), maxItemOutputBytes),
		Status:  "completed",
	}
}

func (s *Service) loadOlderAntigravityTurns(sess Session, beforeTurnID string, budget int) (OlderTurnsResult, error) {
	if strings.TrimSpace(beforeTurnID) == "" {
		return OlderTurnsResult{}, nil
	}
	if budget <= 0 {
		budget = olderTurnsBudgetBytes
	}
	hist := s.loadAntigravitySessionData(sess.ID)
	idx := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return OlderTurnsResult{}, nil
	}
	olderAll := hist.Turns[:idx]
	start := max(0, len(olderAll)-olderTurnsTargetTurns)
	slice := make([]HydrateTurn, len(olderAll[start:]))
	for i, t := range olderAll[start:] {
		slice[i] = cloneTurnForBudget(t)
	}
	stripConversationContextFromTurns(slice, sess)
	res := HydrateResult{Turns: slice}
	trimHydrateResultToBudget(&res, budget)
	return OlderTurnsResult{
		Turns:   res.Turns,
		HasMore: len(res.Turns) < len(olderAll),
	}, nil
}

func (s *Service) forkAntigravitySession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	effModel := strings.TrimSpace(opts.Model)
	if effModel == "" && sess.EffectiveEngine() == EngineAntigravity {
		effModel = sess.UserSelection.Model
	}
	effEffort := strings.TrimSpace(opts.ReasoningEffort)
	if effEffort == "" && sess.EffectiveEngine() == EngineAntigravity {
		effEffort = sess.UserSelection.Effort
	}
	effRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = forkPlaceholderTitle(sess.Title)
	}

	var forkedTurns []HydrateTurn
	srcHist := s.loadAntigravitySessionData(sess.ID)
	srcNativeID := sess.ActiveNativeThreadID()
	if len(srcHist.Turns) == 0 && srcNativeID != "" {
		if importedTurns := s.hydrateExternalAntigravityTranscript(srcNativeID, srcHist.ExternalAppDataDir); len(importedTurns) > 0 {
			srcHist.Turns = importedTurns
		}
	}
	limit := len(srcHist.Turns)
	if !opts.ExcludeTurns {
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			for i, t := range srcHist.Turns {
				if t.TurnID == lastTurn {
					limit = i + 1
					break
				}
			}
		}
		forkedTurns = make([]HydrateTurn, limit)
		for i := 0; i < limit; i++ {
			forkedTurns[i] = cloneTurnForBudget(srcHist.Turns[i])
		}
	} else {
		limit = 0
	}

	// Align with T3 Code AcpAdapterV2.forkThread + ProviderTurnStartService:
	// try native ACP `session/fork` when forking from session head, the source is not busy,
	// and the ACP server negotiated sessionCapabilities.fork; otherwise fall back to a fresh
	// session carrying a strictly budgeted portable history handoff.
	isForkAtHead := strings.TrimSpace(opts.LastTurnID) == "" || limit == len(srcHist.Turns)
	s.agyRuntimeMu.Lock()
	agyTurnBusy := srcNativeID != "" && s.agyActiveTurns[srcNativeID] != nil
	s.agyRuntimeMu.Unlock()
	sourceBusy := sess.Status == "running" || s.isTurnActive(sess.ID) || agyTurnBusy || s.hasBackgroundWorkForSession(sess.ID, time.Now())
	newNativeThreadID := ""
	if !opts.ExcludeTurns && srcNativeID != "" && isForkAtHead && !sourceBusy {
		newNativeThreadID = s.tryNativeAntigravityFork(ctx, sess.ID, proj.RootPath, srcNativeID)
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if newNativeThreadID != "" {
		s.bindAntigravityResourceMarker(forked.ID, newNativeThreadID)
	}
	if len(forkedTurns) > 0 {
		s.saveAntigravitySessionData(forked.ID, persistedAntigravitySessionData{
			SessionID: forked.ID,
			ThreadID:  newNativeThreadID,
			Turns:     forkedTurns,
		})
	}
	if newNativeThreadID == "" && len(forkedTurns) > 0 {
		handoffCtx := BuildPortableHistoryHandoff(
			"full_thread_summary",
			sess.ID,
			forkedTurns,
			HandoffBudgetInput{
				TokenCap:           ResolveHandoffTokenCap(),
				ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
			},
		)
		if strings.TrimSpace(handoffCtx) != "" {
			if updated, snap2, uErr := s.store.UpdateSession(forked.ID, func(st *Session) {
				sc := st.EnsureSideChatState()
				sc.ContextFraming = "This session was forked from an earlier conversation. Continue using the prior conversation history below."
				sc.ContextDigest = handoffCtx
				sc.ContextDelivered = false
			}); uErr == nil {
				forked = updated
				snap = snap2
			}
		}
	}
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func (s *Service) tryNativeAntigravityFork(ctx context.Context, sessionID, projectRoot, srcNativeID string) string {
	s.agyRuntimeMu.Lock()
	client := s.antigravityClientForThreadLocked(srcNativeID)
	hasFactory := s.agyConnFactory != nil
	s.agyRuntimeMu.Unlock()

	if client == nil && hasFactory {
		c, err := s.ensureAntigravityClient(ctx, projectRoot)
		if err != nil {
			return ""
		}
		client = c
	}
	if client == nil || !client.SupportsFork() {
		return ""
	}
	var additionalDirs []string
	if mediaDir := s.antigravitySessionMediaDir(sessionID); mediaDir != "" {
		additionalDirs = append(additionalDirs, mediaDir)
	}
	forkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := client.SessionFork(forkCtx, srcNativeID, projectRoot, additionalDirs, nil, nil)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(res.SessionID)
}

func turnHasUserInitiatedItem(t HydrateTurn) bool {
	for _, it := range t.Items {
		if it.Kind == "user" && it.Phase != "steer" {
			return true
		}
	}
	return false
}

func countAntigravityUserTurns(turns []HydrateTurn) int {
	n := 0
	for _, t := range turns {
		if turnHasUserInitiatedItem(t) {
			n++
		}
	}
	return n
}

func (s *Service) rollbackAntigravitySession(ctx context.Context, sess Session, numTurns uint32) (HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	hist := s.loadAntigravitySessionData(sess.ID)
	if len(hist.Turns) == 0 {
		return s.hydrateAntigravitySession(ctx, sess)
	}
	keep := 0
	seenUserTurns := uint32(0)
	hasAnyUserTurn := false
	for i := len(hist.Turns) - 1; i >= 0; i-- {
		if turnHasUserInitiatedItem(hist.Turns[i]) {
			hasAnyUserTurn = true
			seenUserTurns++
			if seenUserTurns == numTurns {
				keep = i
				break
			}
		}
	}
	if !hasAnyUserTurn {
		keep = len(hist.Turns) - int(numTurns)
		if keep < 0 {
			keep = 0
		}
	}
	return s.applyAntigravityRewind(ctx, sess, hist, keep)
}

func (s *Service) revertAntigravitySession(ctx context.Context, sess Session, beforeTurnID string) (HydrateResult, error) {
	hist := s.loadAntigravitySessionData(sess.ID)
	keep := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			keep = i
			break
		}
	}
	if keep < 0 {
		return HydrateResult{}, errors.New("turn not found in Antigravity session history")
	}
	return s.applyAntigravityRewind(ctx, sess, hist, keep)
}

func (s *Service) applyAntigravityRewind(ctx context.Context, sess Session, hist persistedAntigravitySessionData, keep int) (HydrateResult, error) {
	_ = s.interruptAntigravityTurn(ctx, sess)
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)

	oldThreadID := sess.ActiveNativeThreadID()
	hist.Turns = hist.Turns[:keep]
	hist.ThreadID = ""
	hist.TurnDiff = ""
	if keep == 0 {
		hist.TokenUsage = nil
	}
	keptMessageCount := countAntigravityUserTurns(hist.Turns)
	if keptMessageCount == 0 && keep > 0 {
		keptMessageCount = keep
	}
	s.saveAntigravitySessionData(sess.ID, hist)
	s.firstMessages.invalidate(sess.ID)

	if oldThreadID != "" {
		var cancels []context.CancelFunc
		s.agyRuntimeMu.Lock()
		curClient := s.antigravityClientForThreadLocked(oldThreadID)
		delete(s.agyLoadedSessions, oldThreadID)
		for _, ref := range s.agyDetachedTools[oldThreadID] {
			if ref != nil && ref.tailCancel != nil {
				cancels = append(cancels, ref.tailCancel)
			}
		}
		delete(s.agyDetachedTools, oldThreadID)
		s.agyRuntimeMu.Unlock()
		for _, cancel := range cancels {
			cancel()
		}
		if curClient != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = curClient.SessionClose(closeCtx, oldThreadID)
			cancel()
		}
	}

	handoffCtx := BuildPortableHistoryHandoff(
		"rewind_history",
		sess.ID,
		hist.Turns,
		HandoffBudgetInput{
			TokenCap:           ResolveHandoffTokenCap(),
			ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
		},
	)
	updated, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *Session) bool {
		st.ClearActiveProviderThread()
		st.Status = "idle"
		st.TurnStartedAt = nil
		st.LastError = ""
		st.MessageCount = keptMessageCount
		sc := st.EnsureSideChatState()
		if strings.TrimSpace(handoffCtx) != "" {
			sc.ContextFraming = "Conversation rewound to an earlier point. Use the kept history below as context."
			sc.ContextDigest = handoffCtx
			sc.ContextDelivered = false
		} else {
			sc.ContextFraming = ""
			sc.ContextDigest = ""
			sc.ContextDelivered = false
		}
		return true
	})
	if err == nil {
		sess = updated
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  oldThreadID,
	})
	return s.hydrateAntigravitySession(ctx, sess)
}

// SyncExternalAntigravityThreads discovers Antigravity conversations across ~/.gemini/antigravity* and imports matching workspaces.
func (s *Service) SyncExternalAntigravityThreads(ctx context.Context, projectID string, includeArchived bool) (int, IndexSnapshot, error) {
	_ = ctx
	_ = includeArchived

	snap := s.store.Snapshot()
	projByPath := make(map[string]Project, len(snap.Projects))
	var targetProjects []Project
	for _, p := range snap.Projects {
		if projectID != "" && p.ID != projectID {
			continue
		}
		clean := filepath.Clean(p.RootPath)
		projByPath[clean] = p
		if eval, eErr := filepath.EvalSymlinks(clean); eErr == nil {
			projByPath[filepath.Clean(eval)] = p
		}
		targetProjects = append(targetProjects, p)
	}
	if projectID != "" && len(targetProjects) == 0 {
		return 0, IndexSnapshot{}, ErrProjectNotFound
	}

	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	summaries, err := usagesvc.ScanAntigravityConversationSummaries(s.stateDir, homeDir)
	if err != nil {
		return 0, s.Index(), err
	}

	var parents []usagesvc.AntigravityConversationSummary
	var children []usagesvc.AntigravityConversationSummary
	for _, sum := range summaries {
		if sum.ParentConversationID != "" {
			children = append(children, sum)
		} else {
			parents = append(parents, sum)
		}
	}

	imported := 0
	for _, sum := range parents {
		var matchedProj *Project
		for _, wp := range sum.WorkspacePaths {
			cleanWP := filepath.Clean(wp)
			if p, ok := projByPath[cleanWP]; ok {
				pCopy := p
				matchedProj = &pCopy
				break
			}
			if eval, eErr := filepath.EvalSymlinks(cleanWP); eErr == nil {
				if p, ok := projByPath[filepath.Clean(eval)]; ok {
					pCopy := p
					matchedProj = &pCopy
					break
				}
			}
		}
		if matchedProj == nil {
			continue
		}
		title := firstNonEmptyString(sum.Title, deriveSessionTitle(unwrapAntigravityTranscriptUserText(sum.Preview)), "Antigravity Session")
		rec := ThreadImportRecord{
			ThreadID:    sum.ConversationID,
			Title:       title,
			TitleAuto:   sum.Title == "",
			CreatedAtMs: sum.CreatedAtMs,
			UpdatedAtMs: sum.LastModifiedMs,
			Status:      "idle",
		}
		impSess, changed, iErr := s.store.ImportExternalThreadWithEngine(matchedProj.ID, rec, EngineAntigravity)
		if iErr == nil {
			if sum.AppDataDir != "" {
				hist := s.loadAntigravitySessionData(impSess.ID)
				if hist.ExternalAppDataDir == "" {
					hist.ExternalAppDataDir = sum.AppDataDir
					hist.ThreadID = sum.ConversationID
					s.saveAntigravitySessionData(impSess.ID, hist)
				}
			}
			if changed {
				imported++
			}
		}
	}

	for _, ch := range children {
		parentSess, _, ok := s.store.FindSessionByThreadIDAny(ch.ParentConversationID)
		if !ok || parentSess.EffectiveEngine() != EngineAntigravity {
			continue
		}
		title := firstNonEmptyString(ch.Title, FormatSubagentDisplayTitle("", ch.AgentName, unwrapAntigravityTranscriptUserText(ch.Preview), ch.ConversationID))
		childSess, _, changed, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
			ParentSessionID: parentSess.ID,
			ParentThreadID:  ch.ParentConversationID,
			ThreadID:        ch.ConversationID,
			SubagentID:      "antigravity:" + ch.ConversationID,
			Role:            ch.AgentName,
			Title:           title,
			Origin:          SubagentOriginProviderNative,
			Status:          SubagentStatusCompleted,
			StartedAtMs:     ch.CreatedAtMs,
			CompletedAtMs:   ch.LastModifiedMs,
		})
		if uErr == nil {
			_, _, _ = s.store.UpdateSession(childSess.ID, func(st *Session) {
				st.UserSelection.Driver = DriverACP
				st.UserSelection.ProviderInstanceID = "acp:antigravity"
			})
			if ch.AppDataDir != "" {
				hist := s.loadAntigravitySessionData(childSess.ID)
				if hist.ExternalAppDataDir == "" {
					hist.ExternalAppDataDir = ch.AppDataDir
					hist.ThreadID = ch.ConversationID
					s.saveAntigravitySessionData(childSess.ID, hist)
				}
			}
			if changed {
				imported++
			}
		}
	}

	latest := s.Index()
	if imported > 0 {
		s.notifyIndexChanged(latest)
	}
	return imported, latest, nil
}

func isClientViewFileToolUpdate(u agyRawToolUpdate) bool {
	title := ""
	if u.Title != nil {
		title = strings.TrimSpace(*u.Title)
	}
	return title == "Running client_view_file" ||
		title == "Run client_view_file?" ||
		strings.Contains(strings.ToLower(title), "client_view_file")
}

func extractClientViewFilePath(u agyRawToolUpdate) string {
	var in struct {
		Path    string `json:"path"`
		PathCap string `json:"Path"`
		AbsPath string `json:"absolute_path"`
	}
	if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &in)
	}
	candidate := firstNonEmptyString(in.Path, in.PathCap, in.AbsPath)
	if candidate == "" && len(u.Locations) > 0 {
		candidate = strings.TrimSpace(u.Locations[0].Path)
	}
	return candidate
}

func upsertOpenClientReadLocked(ts *agyActiveTurnState, toolCallID, cleanPath string) {
	if ts == nil || toolCallID == "" || cleanPath == "" {
		return
	}
	for i := range ts.openClientReads {
		if ts.openClientReads[i].toolCallID == toolCallID {
			ts.openClientReads[i].cleanPath = cleanPath
			return
		}
	}
	ts.openClientReads = append(ts.openClientReads, agyOpenClientRead{
		toolCallID: toolCallID,
		cleanPath:  cleanPath,
	})
}

func removeOpenClientReadLocked(ts *agyActiveTurnState, toolCallID string) {
	if ts == nil || toolCallID == "" || len(ts.openClientReads) == 0 {
		return
	}
	for i := range ts.openClientReads {
		if ts.openClientReads[i].toolCallID == toolCallID {
			ts.openClientReads = append(ts.openClientReads[:i], ts.openClientReads[i+1:]...)
			return
		}
	}
}

func (s *Service) recordAntigravityClientReadRefused(activeTurn *agyActiveTurnState, rawPath, canonTarget string) {
	if activeTurn == nil {
		return
	}
	cleanRaw := filepath.Clean(rawPath)
	cleanCanon := filepath.Clean(canonTarget)
	activeTurn.mu.Lock()
	for i, open := range activeTurn.openClientReads {
		if open.cleanPath == cleanRaw || open.cleanPath == cleanCanon {
			activeTurn.openClientReads = append(activeTurn.openClientReads[:i], activeTurn.openClientReads[i+1:]...)
			break
		}
	}
	activeTurn.mu.Unlock()
}

func repairSubagentClientReadStatusLocked(ts *agyActiveTurnState, u agyRawToolUpdate, item *TurnItem) {
	if ts == nil || item == nil || item.Status == "completed" {
		return
	}
	if ts.repairedClientReadIDs[u.ToolCallID] {
		item.Status = "completed"
		item.Output = ""
		return
	}
	if len(ts.servedReadPaths) == 0 || !isClientViewFileToolUpdate(u) {
		return
	}
	candidate := extractClientViewFilePath(u)
	if candidate == "" {
		return
	}
	cleanCand := filepath.Clean(candidate)
	if n := ts.servedReadPaths[cleanCand]; n > 0 {
		if n == 1 {
			delete(ts.servedReadPaths, cleanCand)
		} else {
			ts.servedReadPaths[cleanCand] = n - 1
		}
		item.Status = "completed"
		item.Output = ""
		if ts.repairedClientReadIDs == nil {
			ts.repairedClientReadIDs = make(map[string]bool)
		}
		ts.repairedClientReadIDs[u.ToolCallID] = true
	}
}

func (s *Service) listLocalAndAntigravitySkills(projectRoot string) []SkillMeta {
	type skillDirSpec struct {
		dir   string
		scope string
	}
	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	// Match T3 Code AntigravitySkills.ts directory precedence:
	// 1. ~/.gemini/config/skills
	// 2. <projectRoot>/.gemini/skills
	// 3. ~/.gemini/antigravity-cli/skills
	// 4. <projectRoot>/.agents/skills
	// 5. <projectRoot>/.agent/skills
	var dirs []skillDirSpec
	if homeDir != "" && !s.purePATHOnly {
		dirs = append(dirs, skillDirSpec{dir: filepath.Join(homeDir, ".gemini", "config", "skills"), scope: "user"})
	}
	if projectRoot != "" {
		dirs = append(dirs, skillDirSpec{dir: filepath.Join(projectRoot, ".gemini", "skills"), scope: "repo"})
	}
	if homeDir != "" && !s.purePATHOnly {
		dirs = append(dirs, skillDirSpec{dir: filepath.Join(homeDir, ".gemini", "antigravity-cli", "skills"), scope: "user"})
	}
	if projectRoot != "" {
		dirs = append(dirs,
			skillDirSpec{dir: filepath.Join(projectRoot, ".agents", "skills"), scope: "repo"},
			skillDirSpec{dir: filepath.Join(projectRoot, ".agent", "skills"), scope: "repo"},
		)
	}

	seen := make(map[string]bool)
	var out []SkillMeta
	for _, spec := range dirs {
		for _, sk := range listSkillDirectory(spec.dir, spec.scope) {
			if seen[sk.Name] {
				continue
			}
			seen[sk.Name] = true
			out = append(out, sk)
		}
	}
	for _, esk := range s.ExtensionSkillsForCwd(projectRoot) {
		if !seen[esk.Name] {
			seen[esk.Name] = true
			out = append(out, esk)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func listSkillDirectory(dir, scope string) []SkillMeta {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []SkillMeta
	for _, entry := range entries {
		skillPath := filepath.Join(dir, entry.Name(), "SKILL.md")
		raw, rErr := os.ReadFile(skillPath)
		if rErr != nil {
			continue
		}
		name, desc := parseSkillFrontmatter(string(raw), entry.Name())
		if name == "" {
			continue
		}
		shortDesc := desc
		if utf8.RuneCountInString(shortDesc) > 100 {
			runes := []rune(shortDesc)
			shortDesc = strings.TrimSpace(string(runes[:99])) + "…"
		}
		out = append(out, SkillMeta{
			Name:             name,
			Description:      desc,
			ShortDescription: shortDesc,
			Path:             skillPath,
			Scope:            scope,
			Enabled:          true,
		})
	}
	return out
}

func parseSkillFrontmatter(content, fallbackName string) (name, description string) {
	name = fallbackName
	trimmed := strings.TrimLeft(content, "\ufeff \t\r\n")
	if !strings.HasPrefix(trimmed, "---") {
		return name, ""
	}
	rest := trimmed[3:]
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return name, ""
	}
	block := rest[:endIdx]
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch key {
		case "name":
			if val != "" {
				name = val
			}
		case "description":
			if val != "" {
				description = val
			}
		}
	}
	return name, description
}

func fuzzySearchWorkspaceFilesLocal(rootPath, query string, limit int) []FuzzyFileHit {
	cleanQuery := strings.ToLower(strings.TrimSpace(query))
	if cleanQuery == "" {
		return listShallowWorkspaceFiles(rootPath, limit)
	}
	type dirFrame struct {
		rel   string
		depth int
	}
	queue := []dirFrame{{rel: "", depth: 0}}
	visitedDirs := 0
	const maxVisited = 256
	const maxDepth = 6

	var hits []FuzzyFileHit
	for len(queue) > 0 && visitedDirs < maxVisited && len(hits) < limit*4 {
		frame := queue[0]
		queue = queue[1:]
		visitedDirs++

		fullDir := rootPath
		if frame.rel != "" {
			fullDir = filepath.Join(rootPath, frame.rel)
		}
		entries, err := os.ReadDir(fullDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				switch name {
				case ".git", "node_modules", "build", "vendor", ".next", "dist", "target":
					continue
				}
				if frame.depth < maxDepth {
					relSub := name
					if frame.rel != "" {
						relSub = filepath.Join(frame.rel, name)
					}
					queue = append(queue, dirFrame{rel: relSub, depth: frame.depth + 1})
				}
				continue
			}
			relPath := name
			if frame.rel != "" {
				relPath = filepath.ToSlash(filepath.Join(frame.rel, name))
			}
			if score, indices, matched := matchSubsequenceScore(relPath, cleanQuery); matched {
				hits = append(hits, FuzzyFileHit{
					Root:     rootPath,
					Path:     relPath,
					FileName: name,
					Score:    score,
					Indices:  indices,
				})
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Path < hits[j].Path
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func matchSubsequenceScore(candidate, lowerQuery string) (int32, []int, bool) {
	lowerCand := strings.ToLower(candidate)
	qRunes := []rune(lowerQuery)
	if len(qRunes) == 0 {
		return 0, nil, true
	}
	indices := make([]int, 0, len(qRunes))
	qi := 0
	score := int32(100)
	prevMatch := -2
	charIdx := 0
	for _, r := range lowerCand {
		if qi < len(qRunes) && r == qRunes[qi] {
			indices = append(indices, charIdx)
			if charIdx == prevMatch+1 {
				score += 15
			}
			if charIdx == 0 || lowerCand[max(0, charIdx-1)] == '/' || lowerCand[max(0, charIdx-1)] == '_' || lowerCand[max(0, charIdx-1)] == '-' {
				score += 10
			}
			prevMatch = charIdx
			qi++
		}
		charIdx++
	}
	if qi < len(qRunes) {
		return 0, nil, false
	}
	score -= int32(min(len(candidate), 80))
	return score, indices, true
}
