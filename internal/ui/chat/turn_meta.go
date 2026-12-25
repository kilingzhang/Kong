package chat

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"math"
	"strings"
	"time"
)

const (
	agentRollbackMaxRowsPerFile = 40
)

type agentRestoreDraft struct {
	BlockID     string
	Text        string
	Attachments []string
	Media       []agentproto.MediaInput
	Skills      []agentproto.SkillInput
	Mentions    []agentproto.MentionInput
}

type agentRollbackFile struct {
	Path       string
	Rel        string
	change     agentproto.FileChangeMeta
	Rows       []kit.DiffRow
	RowsLoaded bool
	Truncated  int
}

type AgentRollbackConfirm struct {
	Open           bool
	BlockID        string
	SessionID      string
	turnID         string
	Restore        agentRestoreDraft
	Files          []agentRollbackFile
	FileCount      int
	TotalAdditions int
	TotalDeletions int
	TurnCount      int
	ExpandedFiles  map[int]bool
	fileFilter     string
	fileFilterH    ui.Handle
	Scroll         ui.ScrollState
	Err            string
	Summary        bool // the agent cannot return to this exact point
	checking       bool // the server has not said yet what is possible
	filesToken     string
	withFiles      bool
	filesReason    string // why the files have to stay
	filesPath      string
}

func FormatAgentSentTime(ms int64, now time.Time) string {
	return kit.FormatShortTimestamp(ms, now)
}

func FormatAgentWorkDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	sec := int64(math.Round(float64(ms) / 1000.0))
	if sec < 1 {
		sec = 1
	}
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%dh %02dm", sec/3600, (sec%3600)/60)
}

func agentItemsBoundary(items []*AgentRenderItem) (first, last *AgentRenderItem) {
	if len(items) == 0 {
		return nil, nil
	}
	return items[0], items[len(items)-1]
}

func (sv *SessionView) useMetaCache() bool {
	return sv != nil && (sv.ContentSeq > 0 || len(sv.Items) > 8)
}

func (sv *SessionView) ensureTurnMetaCache() {
	if sv == nil {
		return
	}
	first, last := agentItemsBoundary(sv.Items)
	if sv.TurnCache.TurnMetaCacheSeq == sv.ContentSeq &&
		sv.TurnCache.TurnMetaCacheLen == len(sv.Items) &&
		sv.TurnCache.TurnMetaFirst == first &&
		sv.TurnCache.TurnMetaLast == last &&
		sv.TurnCache.TurnFirstUserPtr != nil {
		return
	}
	sv.TurnCache.TurnMetaCacheSeq = sv.ContentSeq
	sv.TurnCache.TurnMetaCacheLen = len(sv.Items)
	sv.TurnCache.TurnMetaFirst = first
	sv.TurnCache.TurnMetaLast = last
	if sv.TurnCache.TurnFirstUserPtr == nil {
		sv.TurnCache.TurnFirstUserPtr = make(map[string]*AgentRenderItem, 32)
		sv.TurnCache.TurnFirstUserID = make(map[string]string, 32)
		sv.TurnCache.TurnStartMsCache = make(map[string]int64, 32)
		sv.TurnCache.TurnStepSumMsCache = make(map[string]int64, 32)
		sv.TurnCache.TurnRestartMsCache = make(map[string][]int64, 32)
		sv.TurnCache.TurnRelayChainCache = make(map[string][]string, 32)
		sv.TurnCache.TurnRealUserCache = make(map[string]bool, 32)
	} else {
		clear(sv.TurnCache.TurnFirstUserPtr)
		clear(sv.TurnCache.TurnFirstUserID)
		clear(sv.TurnCache.TurnStartMsCache)
		clear(sv.TurnCache.TurnStepSumMsCache)
		clear(sv.TurnCache.TurnRestartMsCache)
		clear(sv.TurnCache.TurnRelayChainCache)
		clear(sv.TurnCache.TurnRealUserCache)
	}
	var activeRootTurnID string
	var activeChain []string
	var activeSeen map[string]bool
	flushChain := func() {
		if activeRootTurnID != "" && len(activeChain) > 0 {
			sv.TurnCache.TurnRelayChainCache[activeRootTurnID] = activeChain
		}
	}
	produced := make(map[string]bool, 8)
	for i, it := range sv.Items {
		if it == nil || it.TurnID == "" {
			if it != nil && it.Kind == "user" && it.Phase != "steer" && !IsInternalSchedulerHandoffPrompt(it.Text) {
				flushChain()
				activeRootTurnID = ""
				activeChain = nil
				activeSeen = nil
			}
			continue
		}
		tid := it.TurnID
		if isBotAutoStart(it) {
			flushChain()
			activeRootTurnID = ""
			activeChain = nil
			activeSeen = nil
			continue
		}
		if it.Kind == "user" {
			if _, ok := sv.TurnCache.TurnFirstUserPtr[tid]; !ok {
				sv.TurnCache.TurnFirstUserPtr[tid] = it
				sv.TurnCache.TurnFirstUserID[tid] = it.ID
			}
			if it.SentAtMs > 0 {
				if prev, ok := sv.TurnCache.TurnStartMsCache[tid]; !ok || it.SentAtMs < prev {
					sv.TurnCache.TurnStartMsCache[tid] = it.SentAtMs
				}
			}
			if IsInternalSchedulerHandoffPrompt(it.Text) {
				if activeRootTurnID != "" && !activeSeen[tid] {
					activeSeen[tid] = true
					activeChain = append(activeChain, tid)
				}
			} else {
				sv.TurnCache.TurnRealUserCache[tid] = true
				if activeRootTurnID == "" || !activeSeen[tid] {
					flushChain()
					activeRootTurnID = tid
					activeChain = []string{tid}
					activeSeen = map[string]bool{tid: true}
				}
			}
		} else {
			if activeRootTurnID != "" && it.Kind != "compaction" && it.Kind != "scheduler_event" &&
				it.Kind != agentproto.TurnItemKindAnsweredInput && !activeSeen[tid] {
				activeSeen[tid] = true
				activeChain = append(activeChain, tid)
			}
		}
		if it.DurationMs > 0 {
			sv.TurnCache.TurnStepSumMsCache[tid] += it.DurationMs
		}
		if ms := agentTurnRestartMs(sv.Items, i, produced[tid]); ms > 0 {
			sv.TurnCache.TurnRestartMsCache[tid] = append(sv.TurnCache.TurnRestartMsCache[tid], ms)
		}
		if agentTurnItemProduced(it) {
			produced[tid] = true
		}
	}
	flushChain()
	sv.TurnCache.TurnTrailingRootID = activeRootTurnID
}

// agentRelayTurnChainFor returns the user turn's TurnID followed by any
// contiguous automatic scheduler handoff turns that belong to the same user
// request, and whether this turn chain is the latest (trailing) user turn in
// the session.
func agentRelayTurnChainFor(sv *SessionView, item *AgentRenderItem) ([]string, bool) {
	if sv == nil || item == nil || item.TurnID == "" {
		return nil, false
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		if chain, ok := sv.TurnCache.TurnRelayChainCache[item.TurnID]; ok && len(chain) > 0 {
			return chain, sv.TurnCache.TurnTrailingRootID == item.TurnID
		}
		return []string{item.TurnID}, false
	}
	startIdx := -1
	for i, it := range sv.Items {
		if it == nil {
			continue
		}
		if it == item || (item.ID != "" && it.ID == item.ID && it.Kind == "user") {
			startIdx = i
			break
		}
		if startIdx < 0 && it.TurnID == item.TurnID {
			startIdx = i
		}
	}
	if startIdx < 0 {
		return []string{item.TurnID}, false
	}
	chain := []string{item.TurnID}
	seen := map[string]bool{item.TurnID: true}
	isTrailing := true
	for _, it := range sv.Items[startIdx+1:] {
		if it == nil {
			continue
		}
		if isBotAutoStart(it) {
			isTrailing = false
			break
		}
		if it.Kind == "user" {
			if it.TurnID != "" && seen[it.TurnID] {
				continue
			}
			if IsInternalSchedulerHandoffPrompt(it.Text) {
				if it.TurnID != "" && !seen[it.TurnID] {
					seen[it.TurnID] = true
					chain = append(chain, it.TurnID)
				}
				continue
			}
			if it.Phase == "steer" && it.TurnID == "" {
				continue
			}
			isTrailing = false
			break
		}
		if it.TurnID != "" && it.Kind != "compaction" && it.Kind != "scheduler_event" &&
			it.Kind != agentproto.TurnItemKindAnsweredInput && !seen[it.TurnID] {
			seen[it.TurnID] = true
			chain = append(chain, it.TurnID)
		}
	}
	return chain, isTrailing
}

// isBotAutoStart reports what opens a turn a bot started on its own, for a
// routine, a check-in, or a promise it keeps. It is its own turn, so it ends the user turn chain
// before it instead of adding its hours to that turn's worked time.
func isBotAutoStart(it *AgentRenderItem) bool {
	return it != nil && it.Kind == agentproto.TurnItemKindNotification &&
		(it.Source == agentproto.TurnItemSourceBotRoutine || it.Source == agentproto.TurnItemSourceBotCheckIn ||
			it.Source == agentproto.TurnItemSourceBotFollowup)
}

func AgentTurnHasRealUser(sv *SessionView, turnID string) bool {
	if sv == nil || turnID == "" {
		return false
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		return sv.TurnCache.TurnRealUserCache[turnID]
	}
	for _, it := range sv.Items {
		if it != nil && it.Kind == "user" && it.TurnID == turnID && !IsInternalSchedulerHandoffPrompt(it.Text) {
			return true
		}
	}
	return false
}

func AgentSingleTurnWorkedMs(sv *SessionView, turnID string) int64 {
	if sv == nil || turnID == "" {
		return 0
	}
	best := sv.Disclosures.TurnDurationMs[turnID]
	if best <= 0 {
		if sv.useMetaCache() {
			sv.ensureTurnMetaCache()
			best = sv.TurnCache.TurnStepSumMsCache[turnID]
		} else {
			for _, it := range sv.Items {
				if it == nil || it.TurnID != turnID || it.DurationMs <= 0 {
					continue
				}
				best += it.DurationMs
			}
		}
	}
	if liveMs := sv.Disclosures.TraceLiveElapsedMs["turn:"+turnID]; liveMs > best {
		best = liveMs
	}
	if liveMs := sv.Disclosures.TraceLiveElapsedMs[turnID]; liveMs > best {
		best = liveMs
	}
	return best
}

// agentTurnRestartMs reports when items[i] restarted its turn's work clock,
// by the rules that split a turn into segments; produced says whether the
// turn had produced anything before it. A steer restarts the clock when sent,
// but only after the turn has produced something: T3 Code
// (MessagesTimeline.logic.ts, groupTimelineEntriesByTurn) gives a steer its
// own "Continued for" span only then, and an earlier steer stays inside the
// turn's own span. An answer restarts it when it finishes, since Kong also
// splits a turn at each answer, but a progress note kept inside the work
// (agentUnphasedNoteBeforeWork) does not.
func agentTurnRestartMs(items []*AgentRenderItem, i int, produced bool) int64 {
	it := items[i]
	switch {
	case it == nil:
		return 0
	case it.Kind == "user":
		if it.Phase == "steer" && produced {
			return it.SentAtMs
		}
	case it.Kind == "assistant" && it.Phase != "commentary" && it.Completed && strings.TrimSpace(it.Text) != "":
		if i+1 < len(items) {
			if next := items[i+1]; next != nil && next.TurnID == it.TurnID && agentUnphasedNoteBeforeWork(it, next) {
				return 0
			}
		}
		return it.CompletedAtMs
	}
	return 0
}

// agentTurnItemProduced reports whether an item is something its turn
// produced, rather than a message that started or steered it.
func agentTurnItemProduced(it *AgentRenderItem) bool {
	return it != nil && it.Kind != "user" && !isBotAutoStart(it)
}

// agentTurnProducedBefore reports whether the turn produced anything before
// first, the first item of a stretch of its work.
func agentTurnProducedBefore(sv *SessionView, turnID string, first *AgentRenderItem) bool {
	if sv == nil || first == nil {
		return false
	}
	for _, it := range sv.Items {
		if it == first {
			return false
		}
		if it != nil && it.TurnID == turnID && agentTurnItemProduced(it) {
			return true
		}
	}
	return false
}

// agentTurnRestartBeforeMs returns the latest time before atMs at which the
// turn's work restarted, or 0 when nothing did: the work at atMs is then the
// turn's own from its start.
func agentTurnRestartBeforeMs(sv *SessionView, turnID string, atMs int64) int64 {
	if sv == nil || turnID == "" || atMs <= 0 {
		return 0
	}
	var best int64
	consider := func(ms int64) {
		if ms > 0 && ms < atMs && ms > best {
			best = ms
		}
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		for _, ms := range sv.TurnCache.TurnRestartMsCache[turnID] {
			consider(ms)
		}
		return best
	}
	produced := false
	for i, it := range sv.Items {
		if it != nil && it.TurnID == turnID {
			consider(agentTurnRestartMs(sv.Items, i, produced))
			produced = produced || agentTurnItemProduced(it)
		}
	}
	return best
}

// codexTurnStartMsFor reports when the turn began: the earliest user message
// recorded for the turn, falling back to the given item's send time. Mid-turn
// guidance carries the same turn ID, so its own send time must not decide when
// the turn's clock starts.
func agentTurnStartMsFor(sv *SessionView, item *AgentRenderItem) int64 {
	if sv == nil || item == nil {
		return 0
	}
	startMs := item.SentAtMs
	if item.TurnID == "" {
		return startMs
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		if cached, ok := sv.TurnCache.TurnStartMsCache[item.TurnID]; ok && cached > 0 && (startMs <= 0 || cached < startMs) {
			return cached
		}
		return startMs
	}
	for _, it := range sv.Items {
		if it == nil || it.Kind != "user" || it.TurnID != item.TurnID || it.SentAtMs <= 0 {
			continue
		}
		if startMs <= 0 || it.SentAtMs < startMs {
			startMs = it.SentAtMs
		}
	}
	return startMs
}

func AgentTurnWorkedMsWithSession(sv *SessionView, sess agentproto.Session, hasSess bool, item *AgentRenderItem, now time.Time) (int64, bool) {
	if sv == nil || item == nil {
		return 0, false
	}
	chain, isTrailing := agentRelayTurnChainFor(sv, item)
	running := false
	if sv.Status == "running" || (isTrailing && hasSess && sess.HasActiveWork()) {
		if item.TurnID == "" {
			running = true
		} else if sv.ActiveTurnID == "" {
			running = isTrailing
		} else {
			for _, tid := range chain {
				if tid == sv.ActiveTurnID {
					running = true
					break
				}
			}
			if !running && isTrailing && !AgentTurnHasRealUser(sv, sv.ActiveTurnID) {
				running = true
			}
		}
	}
	if running {
		startMs := agentTurnStartMsFor(sv, item)
		if startMs <= 0 && isTrailing && hasSess && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			startMs = *sess.TurnStartedAt
		}
		if startMs > 0 {
			d := now.UnixMilli() - startMs
			if d < 1000 {
				d = 1000
			}
			return d, true
		}
	}
	if len(chain) > 1 {
		var sumMs int64
		for _, tid := range chain {
			sumMs += AgentSingleTurnWorkedMs(sv, tid)
		}
		startMs := agentTurnStartMsFor(sv, item)
		lastEndMs := AgentTurnEndMsFor(sv, &AgentRenderItem{TurnID: chain[len(chain)-1]})
		var wallMs int64
		if startMs > 0 && lastEndMs > startMs {
			wallMs = lastEndMs - startMs
		}
		if wallMs > 0 && wallMs >= sumMs {
			return wallMs, false
		}
		if sumMs > 0 {
			return sumMs, false
		}
		if wallMs > 0 {
			return wallMs, false
		}
		return 0, false
	}
	if d := AgentSingleTurnWorkedMs(sv, item.TurnID); d > 0 {
		return d, false
	}
	return 0, false
}

// codexIsMidTurnSteer reports whether item is guidance folded into a turn that
// an earlier user message already started. Such an item shares that turn's
// timer and turn-level actions instead of owning its own turn. A steer that
// fell back to starting a fresh turn has no earlier message with its turn ID
// and keeps both. Order in the timeline decides this, not the phase flag, so a
// steer-phase message that actually started a turn still counts as its start.
func AgentIsMidTurnSteer(sv *SessionView, item *AgentRenderItem) bool {
	if sv == nil || item == nil || item.Phase != "steer" {
		return false
	}
	if item.TurnID == "" {
		// Optimistic guidance sent into a running turn, before the server
		// reports its turn ID. It belongs to the turn already on screen.
		return sv.Status == "running"
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		firstPtr, ok := sv.TurnCache.TurnFirstUserPtr[item.TurnID]
		if !ok || firstPtr == nil {
			return false
		}
		if firstPtr == item {
			return false
		}
		firstID := sv.TurnCache.TurnFirstUserID[item.TurnID]
		if item.ID != "" && firstID == item.ID {
			return false
		}
		return true
	}
	idx := -1
	for i, it := range sv.Items {
		if it == item || (it != nil && item.ID != "" && it.ID == item.ID && it.Kind == "user") {
			idx = i
			break
		}
	}
	if idx < 0 {
		for _, it := range sv.Items {
			if it != nil && it.Kind == "user" && it.TurnID == item.TurnID {
				return true
			}
		}
		return false
	}
	for _, it := range sv.Items[:idx] {
		if it != nil && it.Kind == "user" && it.TurnID == item.TurnID {
			return true
		}
	}
	return false
}

func AgentUserMetaWorkedMsWithSession(sv *SessionView, sess agentproto.Session, hasSess bool, item *AgentRenderItem, now time.Time) (int64, bool) {
	if sv == nil || item == nil || AgentIsMidTurnSteer(sv, item) {
		return 0, false
	}
	return AgentTurnWorkedMsWithSession(sv, sess, hasSess, item, now)
}

// codexTurnEndMsFor reports when a turn finished: the recorded completion time,
// or its start plus the recorded or summed working time.
func AgentTurnEndMsFor(sv *SessionView, item *AgentRenderItem) int64 {
	if sv == nil || item == nil {
		return 0
	}
	if item.TurnID != "" {
		if ms := sv.Disclosures.TurnCompletedAtMs[item.TurnID]; ms > 0 {
			return ms
		}
	}
	if item.CompletedAtMs > 0 {
		return item.CompletedAtMs
	}
	if item.TurnID != "" {
		var maxItemEnd int64
		for _, it := range sv.Items {
			if it != nil && it.TurnID == item.TurnID && it.CompletedAtMs > maxItemEnd {
				maxItemEnd = it.CompletedAtMs
			}
		}
		if maxItemEnd > 0 {
			return maxItemEnd
		}
	}
	startMs := item.SentAtMs
	if item.TurnID != "" {
		if sv.Disclosures.TurnStartedAtMs != nil {
			if ts := sv.Disclosures.TurnStartedAtMs[item.TurnID]; ts > 0 {
				startMs = ts
			}
		}
		if startMs <= 0 {
			for _, it := range sv.Items {
				if it != nil && it.Kind == "user" && it.TurnID == item.TurnID && it.SentAtMs > 0 {
					startMs = it.SentAtMs
					break
				}
			}
		}
	}
	if startMs <= 0 {
		startMs = item.StartedAtMs
	}
	if startMs <= 0 {
		return 0
	}
	if d := sv.Disclosures.TurnDurationMs[item.TurnID]; d > 0 {
		return startMs + d
	}
	var sum int64
	for _, it := range sv.Items {
		if it != nil && it.TurnID == item.TurnID && it.DurationMs > 0 {
			sum += it.DurationMs
		}
	}
	if sum > 0 {
		return startMs + sum
	}
	return 0
}

var turnActionFadeAnim = ui.Animation{Duration: 120 * time.Millisecond, Ease: kit.PixelEaseOut}

func turnActionVisibility(el ui.Element, key string, target float32, disableMotion bool) float32 {
	if disableMotion {
		return el.Jump(key, target)
	}
	return el.AnimateTo(key, target, turnActionFadeAnim)
}

func StyleTurnGhostAction(c *ui.Context, btn ui.Element, p kit.Palette, activeAccent, disableMotion bool) ui.Element {
	switch {
	case btn.Pressed():
		if activeAccent {
			btn.Background(p.Accent.Alpha(0.20))
		} else {
			btn.Background(p.Pressed)
		}
	case kit.TouchHover(c, btn):
		if activeAccent {
			btn.Background(p.Accent.Alpha(0.16))
		} else {
			btn.Background(p.Hover)
		}
	case activeAccent:
		btn.Background(p.Accent.Alpha(0.12))
	}
	if !disableMotion {
		kit.ApplyHoverColorTransition(c, btn)
	}

	pressTarget := float32(1)
	if btn.Pressed() {
		pressTarget = 0.94
		if kit.UsesTouchControls(c) {
			pressTarget = 0.90
		}
	}
	var pressScale float32
	if disableMotion {
		pressScale = btn.Jump("pill-press", pressTarget)
	} else {
		pressScale = btn.AnimateTo("pill-press", pressTarget, kit.PillPressAnim)
	}
	if pressScale != 1 && !kit.UsesTouchControls(c) {
		btn.Scale(pressScale, pressScale)
	}
	return btn
}
