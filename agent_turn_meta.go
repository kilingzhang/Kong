package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

const (
	agentRollbackMaxFiles       = 500
	agentRollbackMaxRowsPerFile = 40
)

type agentRestoreDraft struct {
	blockID     string
	text        string
	attachments []string
	media       []agentsvc.MediaInput
	skills      []agentsvc.SkillInput
	mentions    []agentsvc.MentionInput
}

type agentRollbackFile struct {
	Path       string
	Rel        string
	MovePath   string
	Kind       string
	Additions  int
	Deletions  int
	Changes    []agentsvc.FileChangeMeta
	Rows       []agentDiffRow
	RowsLoaded bool
	Truncated  int
}

type agentRollbackConfirm struct {
	open           bool
	blockID        string
	sessionID      string
	turnID         string
	projectRoot    string
	restore        agentRestoreDraft
	files          []agentRollbackFile
	fileCount      int
	totalAdditions int
	totalDeletions int
	turnCount      int
	expandedFiles  map[int]bool
	fileFilter     string
	fileFilterH    ui.Handle
	scroll         ui.ScrollState
	err            string
}

func formatAgentSentTime(ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	ts := time.UnixMilli(ms).Local()
	now = now.Local()
	switch {
	case ts.Year() == now.Year() && ts.YearDay() == now.YearDay():
		return ts.Format("15:04")
	case ts.Year() == now.Year():
		return ts.Format("01-02 15:04")
	default:
		return ts.Format("2006-01-02 15:04")
	}
}

func formatAgentWorkDuration(ms int64) string {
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

func agentItemsBoundary(items []*agentRenderItem) (first, last *agentRenderItem) {
	if len(items) == 0 {
		return nil, nil
	}
	return items[0], items[len(items)-1]
}

func (sv *agentSessionView) useMetaCache() bool {
	return sv != nil && (sv.contentSeq > 0 || len(sv.items) > 8)
}

func (sv *agentSessionView) ensureTurnMetaCache() {
	if sv == nil {
		return
	}
	first, last := agentItemsBoundary(sv.items)
	if sv.turnMetaCacheSeq == sv.contentSeq &&
		sv.turnMetaCacheLen == len(sv.items) &&
		sv.turnMetaFirst == first &&
		sv.turnMetaLast == last &&
		sv.turnFirstUserPtr != nil {
		return
	}
	sv.turnMetaCacheSeq = sv.contentSeq
	sv.turnMetaCacheLen = len(sv.items)
	sv.turnMetaFirst = first
	sv.turnMetaLast = last
	if sv.turnFirstUserPtr == nil {
		sv.turnFirstUserPtr = make(map[string]*agentRenderItem, 32)
		sv.turnFirstUserID = make(map[string]string, 32)
		sv.turnStartMsCache = make(map[string]int64, 32)
		sv.turnStepSumMsCache = make(map[string]int64, 32)
		sv.turnHasSteerCache = make(map[string]bool, 8)
		sv.turnHasFinalCache = make(map[string]bool, 32)
		sv.turnRelayChainCache = make(map[string][]string, 32)
		sv.turnRealUserCache = make(map[string]bool, 32)
	} else {
		clear(sv.turnFirstUserPtr)
		clear(sv.turnFirstUserID)
		clear(sv.turnStartMsCache)
		clear(sv.turnStepSumMsCache)
		clear(sv.turnHasSteerCache)
		clear(sv.turnHasFinalCache)
		clear(sv.turnRelayChainCache)
		clear(sv.turnRealUserCache)
	}
	var activeRootTurnID string
	var activeChain []string
	var activeSeen map[string]bool
	flushChain := func() {
		if activeRootTurnID != "" && len(activeChain) > 0 {
			sv.turnRelayChainCache[activeRootTurnID] = activeChain
		}
	}
	for _, it := range sv.items {
		if it == nil || it.TurnID == "" {
			if it != nil && it.Kind == "user" && it.Phase != "steer" && !isInternalSchedulerHandoffPrompt(it.Text) {
				flushChain()
				activeRootTurnID = ""
				activeChain = nil
				activeSeen = nil
			}
			continue
		}
		tid := it.TurnID
		if it.Kind == "user" {
			if _, ok := sv.turnFirstUserPtr[tid]; !ok {
				sv.turnFirstUserPtr[tid] = it
				sv.turnFirstUserID[tid] = it.ID
			}
			if it.Phase == "steer" {
				sv.turnHasSteerCache[tid] = true
			}
			if it.SentAtMs > 0 {
				if prev, ok := sv.turnStartMsCache[tid]; !ok || it.SentAtMs < prev {
					sv.turnStartMsCache[tid] = it.SentAtMs
				}
			}
			if isInternalSchedulerHandoffPrompt(it.Text) {
				if activeRootTurnID != "" && !activeSeen[tid] {
					activeSeen[tid] = true
					activeChain = append(activeChain, tid)
				}
			} else {
				sv.turnRealUserCache[tid] = true
				if activeRootTurnID == "" || !activeSeen[tid] {
					flushChain()
					activeRootTurnID = tid
					activeChain = []string{tid}
					activeSeen = map[string]bool{tid: true}
				}
			}
		} else {
			if it.Kind == "assistant" && it.Phase != "commentary" && strings.TrimSpace(it.Text) != "" {
				sv.turnHasFinalCache[tid] = true
			}
			if activeRootTurnID != "" && it.Kind != "compaction" && it.Kind != "scheduler_event" &&
				it.Kind != agentsvc.TurnItemKindExtensionArtifact && it.Kind != agentsvc.TurnItemKindExtensionEvent && !activeSeen[tid] {
				activeSeen[tid] = true
				activeChain = append(activeChain, tid)
			}
		}
		if it.DurationMs > 0 {
			sv.turnStepSumMsCache[tid] += it.DurationMs
		}
	}
	flushChain()
	sv.turnTrailingRootID = activeRootTurnID
}

// agentRelayTurnChainFor returns the user turn's TurnID followed by any
// contiguous automatic scheduler handoff turns that belong to the same user
// request, and whether this turn chain is the latest (trailing) user turn in
// the session.
func agentRelayTurnChainFor(sv *agentSessionView, item *agentRenderItem) ([]string, bool) {
	if sv == nil || item == nil || item.TurnID == "" {
		return nil, false
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		if chain, ok := sv.turnRelayChainCache[item.TurnID]; ok && len(chain) > 0 {
			return chain, sv.turnTrailingRootID == item.TurnID
		}
		return []string{item.TurnID}, false
	}
	startIdx := -1
	for i, it := range sv.items {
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
	for _, it := range sv.items[startIdx+1:] {
		if it == nil {
			continue
		}
		if it.Kind == "user" {
			if it.TurnID != "" && seen[it.TurnID] {
				continue
			}
			if isInternalSchedulerHandoffPrompt(it.Text) {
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
			it.Kind != agentsvc.TurnItemKindExtensionArtifact && it.Kind != agentsvc.TurnItemKindExtensionEvent && !seen[it.TurnID] {
			seen[it.TurnID] = true
			chain = append(chain, it.TurnID)
		}
	}
	return chain, isTrailing
}

func agentTurnHasRealUser(sv *agentSessionView, turnID string) bool {
	if sv == nil || turnID == "" {
		return false
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		return sv.turnRealUserCache[turnID]
	}
	for _, it := range sv.items {
		if it != nil && it.Kind == "user" && it.TurnID == turnID && !isInternalSchedulerHandoffPrompt(it.Text) {
			return true
		}
	}
	return false
}

func agentSingleTurnWorkedMs(sv *agentSessionView, turnID string) int64 {
	if sv == nil || turnID == "" {
		return 0
	}
	best := sv.turnDurationMs[turnID]
	if best <= 0 {
		if sv.useMetaCache() {
			sv.ensureTurnMetaCache()
			best = sv.turnStepSumMsCache[turnID]
		} else {
			for _, it := range sv.items {
				if it == nil || it.TurnID != turnID || it.DurationMs <= 0 {
					continue
				}
				best += it.DurationMs
			}
		}
	}
	if liveMs := sv.traceLiveElapsedMs[turnID]; liveMs > best {
		best = liveMs
	}
	return best
}

// codexTurnStartMsFor reports when the turn began: the earliest user message
// recorded for the turn, falling back to the given item's send time. Mid-turn
// guidance carries the same turn ID, so its own send time must not decide when
// the turn's clock starts.
func agentTurnStartMsFor(sv *agentSessionView, item *agentRenderItem) int64 {
	if sv == nil || item == nil {
		return 0
	}
	startMs := item.SentAtMs
	if item.TurnID == "" {
		return startMs
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		if cached, ok := sv.turnStartMsCache[item.TurnID]; ok && cached > 0 && (startMs <= 0 || cached < startMs) {
			return cached
		}
		return startMs
	}
	for _, it := range sv.items {
		if it == nil || it.Kind != "user" || it.TurnID != item.TurnID || it.SentAtMs <= 0 {
			continue
		}
		if startMs <= 0 || it.SentAtMs < startMs {
			startMs = it.SentAtMs
		}
	}
	return startMs
}

// codexTurnWorkedMsFor reports the turn's working time: the live elapsed time
// while the turn (or any automatic scheduler continuation of it) runs, the
// total elapsed time across all turns in an automatic scheduler relay once
// complete, or the turn's recorded/summed duration for ordinary single turns.
func agentTurnWorkedMsFor(sv *agentSessionView, item *agentRenderItem, now time.Time) (int64, bool) {
	return agentTurnWorkedMsWithSession(sv, agentsvc.Session{}, false, item, now)
}

func agentTurnWorkedMsWithSession(sv *agentSessionView, sess agentsvc.Session, hasSess bool, item *agentRenderItem, now time.Time) (int64, bool) {
	if sv == nil || item == nil {
		return 0, false
	}
	chain, isTrailing := agentRelayTurnChainFor(sv, item)
	running := false
	if sv.status == "running" || (isTrailing && hasSess && sess.HasActiveWork()) {
		if item.TurnID == "" {
			running = true
		} else if sv.activeTurnID == "" {
			running = isTrailing
		} else {
			for _, tid := range chain {
				if tid == sv.activeTurnID {
					running = true
					break
				}
			}
			if !running && isTrailing && !agentTurnHasRealUser(sv, sv.activeTurnID) {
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
			sumMs += agentSingleTurnWorkedMs(sv, tid)
		}
		startMs := agentTurnStartMsFor(sv, item)
		lastEndMs := agentTurnEndMsFor(sv, &agentRenderItem{TurnID: chain[len(chain)-1]})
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
	if d := agentSingleTurnWorkedMs(sv, item.TurnID); d > 0 {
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
func agentIsMidTurnSteer(sv *agentSessionView, item *agentRenderItem) bool {
	if sv == nil || item == nil || item.Phase != "steer" {
		return false
	}
	if item.TurnID == "" {
		// Optimistic guidance sent into a running turn, before the server
		// reports its turn ID. It belongs to the turn already on screen.
		return sv.status == "running"
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		firstPtr, ok := sv.turnFirstUserPtr[item.TurnID]
		if !ok || firstPtr == nil {
			return false
		}
		if firstPtr == item {
			return false
		}
		firstID := sv.turnFirstUserID[item.TurnID]
		if item.ID != "" && firstID == item.ID {
			return false
		}
		return true
	}
	idx := -1
	for i, it := range sv.items {
		if it == item || (it != nil && item.ID != "" && it.ID == item.ID && it.Kind == "user") {
			idx = i
			break
		}
	}
	if idx < 0 {
		for _, it := range sv.items {
			if it != nil && it.Kind == "user" && it.TurnID == item.TurnID {
				return true
			}
		}
		return false
	}
	for _, it := range sv.items[:idx] {
		if it != nil && it.Kind == "user" && it.TurnID == item.TurnID {
			return true
		}
	}
	return false
}

// codexTurnHasMidTurnSteer reports whether a turn carries guidance folded into
// it. The turn's total duration then covers several user messages and must not
// stand in for one trace segment's working time.
func agentTurnHasMidTurnSteer(sv *agentSessionView, turnID string) bool {
	if sv == nil || turnID == "" {
		return false
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		return sv.turnHasSteerCache[turnID]
	}
	for _, it := range sv.items {
		if it != nil && it.Kind == "user" && it.TurnID == turnID && it.Phase == "steer" {
			return true
		}
	}
	return false
}

// codexUserMetaWorkedMsFor reports the working time shown under a user bubble.
// Mid-turn guidance belongs to a turn that already has its timer on the message
// that started it, so guidance bubbles never run a second clock.
func agentUserMetaWorkedMsFor(sv *agentSessionView, item *agentRenderItem, now time.Time) (int64, bool) {
	return agentUserMetaWorkedMsWithSession(sv, agentsvc.Session{}, false, item, now)
}

func agentUserMetaWorkedMsWithSession(sv *agentSessionView, sess agentsvc.Session, hasSess bool, item *agentRenderItem, now time.Time) (int64, bool) {
	if sv == nil || item == nil || agentIsMidTurnSteer(sv, item) {
		return 0, false
	}
	return agentTurnWorkedMsWithSession(sv, sess, hasSess, item, now)
}

// codexTurnEndMsFor reports when a turn finished: the recorded completion time,
// or its start plus the recorded or summed working time.
func agentTurnEndMsFor(sv *agentSessionView, item *agentRenderItem) int64 {
	if sv == nil || item == nil {
		return 0
	}
	if item.TurnID != "" {
		if ms := sv.turnCompletedAtMs[item.TurnID]; ms > 0 {
			return ms
		}
	}
	if item.CompletedAtMs > 0 {
		return item.CompletedAtMs
	}
	if item.TurnID != "" {
		var maxItemEnd int64
		for _, it := range sv.items {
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
		if sv.turnStartedAtMs != nil {
			if ts := sv.turnStartedAtMs[item.TurnID]; ts > 0 {
				startMs = ts
			}
		}
		if startMs <= 0 {
			for _, it := range sv.items {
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
	if d := sv.turnDurationMs[item.TurnID]; d > 0 {
		return startMs + d
	}
	var sum int64
	for _, it := range sv.items {
		if it != nil && it.TurnID == item.TurnID && it.DurationMs > 0 {
			sum += it.DurationMs
		}
	}
	if sum > 0 {
		return startMs + sum
	}
	return 0
}

var turnActionFadeAnim = ui.Animation{Duration: 120 * time.Millisecond, Ease: pixelEaseOut}

func turnActionVisibility(el ui.Element, key string, target float32, disableMotion bool) float32 {
	if disableMotion {
		return el.Jump(key, target)
	}
	return el.AnimateTo(key, target, turnActionFadeAnim)
}

func styleTurnGhostAction(c *ui.Context, btn ui.Element, p uiPalette, activeAccent, disableMotion bool) ui.Element {
	switch {
	case btn.Pressed():
		if activeAccent {
			btn.Background(p.Accent.Alpha(0.20))
		} else {
			btn.Background(p.Pressed)
		}
	case touchHover(c, btn):
		if activeAccent {
			btn.Background(p.Accent.Alpha(0.16))
		} else {
			btn.Background(p.Hover)
		}
	case activeAccent:
		btn.Background(p.Accent.Alpha(0.12))
	}

	pressTarget := float32(1)
	if btn.Pressed() {
		pressTarget = 0.94
		if usesTouchControls(c) {
			pressTarget = 0.90
		}
	}
	var pressScale float32
	if disableMotion {
		pressScale = btn.Jump("pill-press", pressTarget)
	} else {
		pressScale = btn.AnimateTo("pill-press", pressTarget, pillPressAnim)
	}
	if pressScale != 1 {
		btn.Scale(pressScale, pressScale)
	}
	return btn
}

func agentItemCopyState(c *ui.Context, sv *agentSessionView, itemID string) bool {
	if sv == nil || sv.copiedItemID != itemID {
		return false
	}
	if sv.copiedAt.IsZero() {
		sv.copiedAt = c.Now()
	}
	rem := 1260*time.Millisecond - c.Now().Sub(sv.copiedAt)
	if rem > 0 {
		c.After(rem)
		return true
	}
	sv.copiedItemID = ""
	sv.copiedAt = time.Time{}
	return false
}

func turnFooterActionSize(c *ui.Context) (w, h float32) {
	if usesTouchControls(c) {
		return 22, 30
	}
	return 22, 22
}

func renderTurnCopyButton(
	c *ui.Context,
	tones agentTones,
	p uiPalette,
	btnKey, swapKey, copyLabel, copiedLabel, textToCopy string,
	copied, disableMotion bool,
	sv *agentSessionView,
	itemID string,
) {
	label := copyLabel
	icon := copyIcon
	iconColor := tones.Secondary
	if copied {
		label = copiedLabel
		icon = copiedIcon
		iconColor = p.Accent
	}
	btnW, btnH := turnFooterActionSize(c)
	cb := ui.ButtonBase(c.Key(btnKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
		Label(label).Tooltip(label)
	styleTurnGhostAction(c, cb, p, copied, disableMotion)
	if !copied && (touchHover(c, cb) || cb.Pressed()) {
		iconColor = p.Text
	}
	cb.Children(func() {
		renderPillSwap(c, swapKey, strconv.FormatBool(copied), disableMotion, func(ctx *ui.Context) {
			icon.standardView(ctx, iconColor)
		})
	})
	services := c.Services()
	cb.OnClick(func() {
		playTouchHapticSuccess(c)
		services.WriteClipboard(textToCopy)
		if sv != nil {
			sv.copiedItemID = itemID
			sv.copiedAt = time.Time{}
		}
	})
}

func (a *app) renderAgentUserMetaRow(c *ui.Context, tones agentTones, p uiPalette, tx locales.Messages, blockID string, item *agentRenderItem, sv *agentSessionView, turnHovered bool) {
	if item == nil {
		return
	}
	now := c.Now()
	sessID := ""
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	sess, hasSess := a.agentFindSession(sessID)
	workMs, live := agentUserMetaWorkedMsWithSession(sv, sess, hasSess, item, now)
	if live && !c.WindowHidden() {
		// The elapsed time ticks once a second while the turn is still running.
		c.After(time.Second)
	}
	sentAtMs := item.SentAtMs
	if sentAtMs <= 0 && live && hasSess && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
		sentAtMs = *sess.TurnStartedAt
	}
	sentAt := formatAgentSentTime(sentAtMs, now)
	showWork := workMs > 0
	canCopy := strings.TrimSpace(item.Text) != ""
	// Rolling back is turn-level: it rewinds to before the message that started
	// the turn. Mid-turn guidance and read-only subagent prompts show no rollback.
	isSubagentSess := hasSess && sess.IsSubagent()
	canRollback := !isSubagentSess && sessID != "" && sv != nil && sv.status != "running" && !(hasSess && sess.HasActiveWork()) && strings.TrimSpace(item.TurnID) != "" &&
		!agentIsMidTurnSteer(sv, item)
	if sentAt == "" && !showWork && !canCopy && !canRollback {
		return
	}

	itemKey := agentItemKey(item)
	copied := canCopy && agentItemCopyState(c, sv, itemKey)
	disableMotion := a.pillMotionDisabled(c)

	touchControls := usesTouchControls(c)
	btnW, btnH := turnFooterActionSize(c)
	metaGap := float32(4)
	actionGap := float32(1)
	if touchControls {
		metaGap = 2
		actionGap = 0
	}
	userMetaRow := ui.Row(c.Key("user-meta-" + itemKey)).Shrink(0).MinWidth(0).Gap(metaGap).
		AlignItems(ui.Center)
	if touchControls {
		userMetaRow.MinHeight(btnH).Wrap()
	} else {
		userMetaRow.Height(btnH)
	}
	metaTarget := float32(0)
	if touchControls || turnHovered || copied || userMetaRow.Hovered() {
		metaTarget = 1
	}
	if vis := turnActionVisibility(userMetaRow, "umeta-vis", metaTarget, disableMotion); vis < 0.999 {
		userMetaRow.Opacity(vis)
	}
	userMetaRow.Children(func() {
		if sentAt != "" {
			full := time.UnixMilli(sentAtMs).Local().Format("2006-01-02 15:04:05")
			ui.Text(c, sentAt).FontSize(11).FontFeatures("tnum").TextColor(tones.Secondary).
				SingleLine().Tooltip(tx.AgentTurnSentAt(full))
		}
		if showWork {
			if label := formatAgentWorkDuration(workMs); label != "" {
				if sentAt != "" {
					ui.Text(c, "·").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
				ui.Text(c, tx.AgentTurnWorkedFor(label)).FontSize(11).FontFeatures("tnum").
					TextColor(tones.Secondary).SingleLine()
			}
		}

		if canCopy || canRollback {
			ui.Row(c).Gap(actionGap).AlignItems(ui.Center).Shrink(0).Children(func() {
				if canCopy {
					renderTurnCopyButton(
						c, tones, p,
						"user-copy-"+itemKey, "user-copy-swap-"+itemKey,
						tx.AgentCopyUserMessage(), tx.AgentCopiedUserMessage(), a.userBubbleDisplayText(item),
						copied, disableMotion, sv, itemKey,
					)
				}

				if canRollback {
					rewindKey := agentPendingOpKey(agentPendingRewind, sessID)
					rewindActive := a.agentPendingOpActive(c, rewindKey)
					rewindTarget := a.agentPendingOpDetail(rewindKey)
					rewindThis := rewindActive && rewindTarget != "" && rewindTarget == item.TurnID
					rollbackLabel := tx.AgentTurnRollbackAction()
					if rewindThis {
						rollbackLabel = tx.AgentRollingBackAction()
					}
					rb := ui.ButtonBase(c.Key("user-rollback-"+itemKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
						Label(rollbackLabel).Tooltip(tx.AgentTurnRollbackTooltip()).Disabled(rewindThis)
					styleTurnGhostAction(c, rb, p, false, disableMotion)
					rbColor := tones.Secondary
					if rb.Hovered() || rb.Pressed() {
						rbColor = p.Text
					}
					rb.Children(func() {
						if rewindThis {
							renderPixelOrbitSpinner(c, 12.5, c.Theme().Dark, p, disableMotion)
							return
						}
						agentRollbackIcon.standardView(c, rbColor)
					})
					if !rewindThis {
						rb.OnClick(func() {
							a.agentOpenRollbackConfirm(blockID, sv, item)
						})
					}
				}
			})
		}
	})
}

func (a *app) agentOpenRollbackConfirm(blockID string, sv *agentSessionView, item *agentRenderItem) {
	if sv == nil || item == nil || sv.status == "running" || strings.TrimSpace(item.TurnID) == "" {
		return
	}
	sessID := ""
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	if sessID == "" {
		return
	}
	if sess, ok := a.agentFindSession(sessID); ok && sess.HasActiveWork() {
		return
	}
	start := -1
	for i, it := range sv.items {
		if it == nil {
			continue
		}
		if it == item || (item.ID != "" && it.ID == item.ID && (item.TurnID == "" || it.TurnID == item.TurnID)) {
			start = i
			break
		}
	}
	if start < 0 {
		return
	}

	projectRoot := ""
	if sess, ok := a.agentFindSession(sessID); ok {
		if proj, ok := a.agentFindProject(sess.ProjectID); ok {
			projectRoot = proj.RootPath
		}
	}

	st := &a.agent.rollbackConfirm
	*st = agentRollbackConfirm{
		open:        true,
		blockID:     blockID,
		sessionID:   sessID,
		turnID:      item.TurnID,
		projectRoot: projectRoot,
		restore: agentRestoreDraft{
			blockID:     blockID,
			text:        a.userOriginalPromptForItem(sessID, item),
			attachments: cloneAgentStrings(item.Attachments),
			media:       cloneAgentMedia(item.Media),
			skills:      cloneAgentSkills(item.Skills),
			mentions:    cloneAgentMentions(item.Mentions),
		},
		expandedFiles: make(map[int]bool),
	}

	allFiles := make(map[string]struct{})
	shownFiles := make(map[string]int)
	userTurnCount := 0
	for i := start; i < len(sv.items); i++ {
		it := sv.items[i]
		if it == nil {
			continue
		}
		if it.Kind == "user" && it.Phase != "steer" && !isInternalSchedulerHandoffPrompt(it.Text) {
			userTurnCount++
		}
		if it.Kind != "file_change" {
			continue
		}
		for _, ch := range it.Changes {
			rawPath := firstNonEmpty(ch.Path, ch.MovePath)
			if rawPath == "" {
				continue
			}
			adds, dels := ch.Additions, ch.Deletions
			if adds == 0 && dels == 0 {
				_, _, adds, dels = parseFileChangeDiffRows(ch)
			}
			idx, shown := shownFiles[rawPath]
			if !shown {
				if _, seen := allFiles[rawPath]; !seen {
					allFiles[rawPath] = struct{}{}
				}
				if len(st.files) >= agentRollbackMaxFiles {
					continue
				}
				idx = len(st.files)
				shownFiles[rawPath] = idx
				st.files = append(st.files, agentRollbackFile{
					Path: rawPath,
					Rel:  firstNonEmpty(agentRelPath(projectRoot, rawPath), rawPath),
					Kind: ch.Kind,
				})
			}
			f := &st.files[idx]
			if ch.MovePath != "" {
				f.MovePath = ch.MovePath
				if f.Kind == "" {
					f.Kind = "move"
				}
			} else if ch.Kind == "delete" {
				f.Kind = "delete"
			} else if ch.Kind == "add" && f.Kind == "" {
				f.Kind = "add"
			}
			f.Additions += adds
			f.Deletions += dels
			f.Changes = append(f.Changes, ch)
			st.totalAdditions += adds
			st.totalDeletions += dels
		}
	}
	st.fileCount = len(allFiles)
	st.turnCount = userTurnCount
	if st.turnCount < 1 {
		st.turnCount = 1
	}
	a.invalidateAllWindows()
}

func (a *app) agentRestoreDraft(sessionID string, restore *agentRestoreDraft) {
	if restore == nil || sessionID == "" {
		return
	}
	apply := func(blk *UIBlock) {
		pv := a.agent.ensurePaneView(blk.ID)
		pv.draft = restore.text
		pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: restore.text}
		pv.attachments = cloneAgentStrings(restore.attachments)
		pv.media = cloneAgentMedia(restore.media)
		pv.selectedSkills = cloneAgentSkills(restore.skills)
		pv.mentions = cloneAgentMentions(restore.mentions)
		pv.composerHandle.Focus()
		a.savePersistedPaneDraft(blk, pv, "")
	}
	if blk := a.ensureLayout().Blocks[restore.blockID]; blk != nil && blk.SessionID == sessionID {
		apply(blk)
		a.invalidateAllWindows()
		return
	}
	applied := false
	for _, blk := range a.ensureLayout().Blocks {
		if blk != nil && blk.SessionID == sessionID {
			apply(blk)
			applied = true
		}
	}
	if !applied {
		a.restoreAgentFailedDraftToSessionView(sessionID, restore.text, restore.attachments, restore.media, restore.skills, restore.mentions)
	}
	a.invalidateAllWindows()
}

func (a *app) agentRollbackOverlay(c *ui.Context, t *ui.Theme, p uiPalette) {
	st := &a.agent.rollbackConfirm
	if !st.open {
		return
	}
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)
	ct := a.agentCardColors(t, p, tones)
	monoFont := a.monoFontFamily()
	codeFont := a.scaledCardMonoFont(11.5)
	headerFont := a.scaledCardMonoFont(12)

	rewindPending := a.agentPendingOpActive(c, agentPendingOpKey(agentPendingRewind, st.sessionID))
	closeDialog := func() {
		st.open = false
		a.invalidateAllWindows()
	}
	confirmDialog := func() {
		if !st.open || rewindPending {
			return
		}
		sessionID := st.sessionID
		turnID := st.turnID
		restore := st.restore
		st.err = ""
		a.agentRevertSession(sessionID, turnID, &restore, func(err error) {
			if a.agent.rollbackConfirm.sessionID != sessionID {
				return
			}
			if err != nil {
				// Keep the dialog open with the reason here: it is where the
				// user just confirmed, and the transcript banner may be far away.
				a.agent.rollbackConfirm.err = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.agent.rollbackConfirm.open = false
			a.invalidateAllWindows()
		})
	}

	ui.DialogBase(c.Key("codex-rollback-confirm"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 600)
		panel.Column().
			Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.30)).
			Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, surf.PopoverBorder, 14, 18, 18, 18)
		if !st.open {
			return
		}
		if a.bindAdaptiveSheetGesture(c, "codex-rollback-confirm", sheet, &st.open, closeDialog, backdrop, panel, 0.36, surf.PopoverBorder) {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, closeDialog)
		btnH := a.touchControlSize(c, 28)
		listMaxH := min(float32(330), max(float32(120), bodyMaxH-80))

		panel.Children(func() {
			ui.Text(c, tx.AgentRollbackConfirmTitle()).FontSize(15).FontWeight(600).TextColor(p.Text).Shrink(0)
			ui.Text(c, tx.AgentRollbackConfirmBody(st.turnCount)).FontSize(12.5).TextColor(tones.Secondary).Shrink(0)
			ui.Text(c, tx.AgentRollbackFilesNote()).FontSize(11).TextColor(tones.Tertiary).Shrink(0)

			if st.fileCount == 0 {
				ui.Text(c, tx.AgentRollbackNoFiles()).FontSize(12).TextColor(tones.Secondary)
			} else {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, tx.AgentRollbackFilesTitle()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)
					ui.Text(c, tx.AgentRollbackFileCount(st.fileCount)).FontSize(11.5).
						FontFeatures("tnum").TextColor(tones.Tertiary)
					if st.totalAdditions > 0 {
						ui.Text(c, "+"+fmt.Sprint(st.totalAdditions)).FontSize(11.5).
							TextColor(p.Success).FontFeatures("tnum").SingleLine()
					}
					if st.totalDeletions > 0 {
						ui.Text(c, "-"+fmt.Sprint(st.totalDeletions)).FontSize(11.5).
							TextColor(p.Danger).FontFeatures("tnum").SingleLine()
					}
					ui.Box(c).Grow(1)
					ui.Text(c, tx.AgentRollbackFilesHint()).FontSize(10.5).TextColor(tones.Tertiary.Alpha(0.8)).SingleLine()
				})

				if st.fileCount > 8 {
					ui.TextInputBase(c.Key("codex-rollback-file-filter"), &st.fileFilter).
						Bind(&st.fileFilterH).FillWidth().Height(a.touchControlSize(c, 26)).Radius(7).Padding(0, 8).FontSize(11.5).
						Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
						TextColor(p.Text).PlaceholderColor(tones.Tertiary).
						Placeholder(tx.AgentRollbackFileFilter()).Label(tx.AgentRollbackFileFilter()).Shrink(0)
				}

				filter := strings.ToLower(strings.TrimSpace(st.fileFilter))
				matchesFilter := func(f *agentRollbackFile) bool {
					if filter == "" {
						return true
					}
					return strings.Contains(strings.ToLower(f.Rel), filter) ||
						strings.Contains(strings.ToLower(f.Path), filter)
				}

				ui.Scroll(c.Key("codex-rollback-files-scroll")).FillWidth().MaxHeight(listMaxH).Shrink(1).MinWidth(0).Children(func() {
					ui.Column(c).FillWidth().MinWidth(0).Radius(8).Clip().
						Background(ct.HeaderBg).Border(0.5, surf.PopoverBorder).Children(func() {
						shownAny := false
						for idx := range st.files {
							f := &st.files[idx]
							if !matchesFilter(f) {
								continue
							}
							if shownAny {
								ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
							}
							shownAny = true
							expanded := st.expandedFiles[idx]
							hdr := ui.ButtonBase(c.Key("codex-rollback-file-"+strconv.Itoa(idx))).
								Height(30).Padding(5, 8).Gap(6).AlignItems(ui.Center).Justify(ui.Start).
								FillWidth().MinWidth(0).Label(f.Rel).Tooltip(tx.AgentRollbackFilesHint())
							if hdr.Pressed() {
								hdr.Background(p.Pressed)
							} else if hdr.Hovered() {
								hdr.Background(p.Hover)
							}
							openProg := a.agentProgress(hdr, "rollback-file-open-"+strconv.Itoa(idx), expanded, c)
							hdr.Children(func() {
								switch f.Kind {
								case "add":
									renderToolCardBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
								case "delete":
									renderToolCardBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
								case "move":
									renderToolCardBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
								}
								ui.Text(c, f.Rel).Font(monoFont).FontSize(headerFont).FontWeight(500).TextColor(p.Text).
									SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
								ui.Box(c).Grow(1)
								if f.Additions > 0 {
									ui.Text(c, "+"+fmt.Sprint(f.Additions)).Font(monoFont).FontSize(11.5).
										TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
								}
								if f.Deletions > 0 {
									ui.Text(c, "-"+fmt.Sprint(f.Deletions)).Font(monoFont).FontSize(11.5).
										TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
								}
								renderAgentDisclosureChevron(c, 12, 1, openProg*90, tones.Tertiary)
							})
							hdr.OnClick(func() {
								st.expandedFiles[idx] = !st.expandedFiles[idx]
								a.invalidateAllWindows()
							})
							if !expanded {
								continue
							}
							if !f.RowsLoaded {
								var rows []agentDiffRow
								for _, ch := range f.Changes {
									parsed, _, _, _ := parseFileChangeDiffRows(ch)
									rows = append(rows, parsed...)
								}
								if len(rows) > agentRollbackMaxRowsPerFile {
									f.Truncated = len(rows) - agentRollbackMaxRowsPerFile
									rows = rows[:agentRollbackMaxRowsPerFile]
								}
								f.Rows = rows
								f.RowsLoaded = true
							}
							for _, r := range f.Rows {
								switch r.kind {
								case "hunk":
									ui.Row(c).Padding(2, 8).FillWidth().Background(ct.HunkBg).MinWidth(0).Children(func() {
										ui.Text(c, r.raw).Font(monoFont).FontSize(10.5).TextColor(tones.Tertiary).
											SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
									})
								default:
									rowBg := ui.Color{}
									barCol := ui.Color{}
									textCol := tones.Secondary
									switch r.kind {
									case "add":
										rowBg = ct.AddBg
										barCol = ct.AddBar
										textCol = p.Text
									case "del":
										rowBg = ct.DelBg
										barCol = ct.DelBar
										textCol = p.Text.Mix(p.Danger, 0.2)
									}
									row := ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Stretch)
									if rowBg.A > 0 {
										row.Background(rowBg)
									}
									row.Children(func() {
										if barCol.A > 0 {
											ui.Box(c).Width(2).Shrink(0).Background(barCol)
										}
										ui.Text(c, r.raw).Font(monoFont).FontSize(codeFont).TextColor(textCol).
											SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Padding(1, 8, 1, 6)
									})
								}
							}
							if f.Truncated > 0 {
								ui.Row(c).Padding(2, 8).MinWidth(0).Children(func() {
									ui.Text(c, tx.AgentRollbackMoreLines(f.Truncated)).Font(monoFont).FontSize(10).
										TextColor(tones.Tertiary).SingleLine()
								})
							}
						}
						if !shownAny {
							ui.Row(c).Padding(8, 10).MinWidth(0).Children(func() {
								ui.Text(c, tx.AgentRollbackNoMatches()).FontSize(11.5).
									TextColor(tones.Secondary).SingleLine()
							})
						}
						if hidden := st.fileCount - len(st.files); hidden > 0 && filter == "" {
							ui.Row(c).Padding(4, 8).MinWidth(0).Children(func() {
								ui.Text(c, tx.AgentRollbackMoreFiles(hidden)).FontSize(10.5).
									TextColor(tones.Tertiary).SingleLine()
							})
						}
					})
				})
			}

			if st.err != "" && !rewindPending {
				ui.Row(c.Key("codex-rollback-error")).FillWidth().Padding(7, 10).Radius(8).Gap(8).AlignItems(ui.Center).
					Background(p.DangerContainer.Alpha(0.72)).Border(0.5, p.Danger.Alpha(0.30)).Children(func() {
					statusErrorIcon.standardView(c, p.Danger).Shrink(0)
					ui.Text(c, displayHomeText(st.err)).FontSize(12).FontWeight(500).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
				})
			}

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1)
				if rewindPending {
					ui.Row(c.Key("codex-rollback-busy")).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
						renderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
						ui.Text(c, tx.AgentRollingBackAction()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
					})
					return
				}
				settingsButton(c, "codex-rollback-cancel", p, tx.AgentRollbackCancelAction()).
					MinHeight(btnH).OnClick(closeDialog)
				settingsDangerButton(c, "codex-rollback-confirm", p, tx.AgentRollbackConfirmAction()).
					MinHeight(btnH).OnClick(confirmDialog)
			})
		})
	})
}
