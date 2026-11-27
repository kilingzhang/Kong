package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/pathfmt"
)

type agentTimelineGroupKind int

const (
	agentTimelineThinking agentTimelineGroupKind = iota
	agentTimelineTools
	agentTimelineSubagents
	agentTimelineSchedulerEvent
	agentTimelineText
)

type agentTimelineGroup struct {
	kind       agentTimelineGroupKind
	key        string
	items      []*agentRenderItem
	running    bool
	durationMs int64
}

type agentTimelineGroupState struct {
	// override is 0 for automatic (collapsed while running, collapsed when
	// finished), 1 for a user-expanded group, and -1 for a user-collapsed
	// group. The user choice wins until the session is reloaded.
	override     int8
	activeItemID string
	started      time.Time
	nextTick     time.Time
	scroll       *ui.ScrollState
	followPrimed bool
	pinnedBottom bool
}

type agentAnsweredUserInput struct {
	Questions []agentsvc.PendingQuestion
	Answers   map[string][]string
	At        time.Time
	TurnID    string
}

func agentTurnItemRunning(it *agentRenderItem) bool {
	return it != nil && (!it.Completed || it.Status == "running")
}

func agentTurnSliceHasVisibleItems(slice []*agentRenderItem) bool {
	for _, it := range slice {
		if it != nil && (agentTurnItemRunning(it) || agentTraceItemHasBody(it)) {
			return true
		}
	}
	return false
}

func flushAgentTurnSegmentItems(curItems []*agentRenderItem, curTurnID string) []agentTurnSegment {
	if len(curItems) == 0 {
		return nil
	}
	var out []agentTurnSegment
	var prefix []*agentRenderItem
	emittedAnswer := false
	for idx, it := range curItems {
		isAns := it != nil && it.Kind == "assistant" && it.Phase != "commentary" &&
			(strings.TrimSpace(it.Text) != "" || agentTurnItemRunning(it) || (!emittedAnswer && idx == len(curItems)-1))
		if isAns {
			out = append(out, agentTurnSegment{
				turnID:     curTurnID,
				traceItems: prefix,
				answerItem: it,
			})
			prefix = nil
			emittedAnswer = true
			continue
		}
		prefix = append(prefix, it)
	}
	if !emittedAnswer {
		out = append(out, agentTurnSegment{
			turnID:     curTurnID,
			traceItems: curItems,
		})
	} else if agentTurnSliceHasVisibleItems(prefix) {
		out = append(out, agentTurnSegment{
			turnID:           curTurnID,
			traceItems:       prefix,
			isPostAnswerTail: true,
		})
	}
	return out
}

func markActiveAgentTurnSegment(segs []agentTurnSegment, activeTurnID string) []agentTurnSegment {
	if activeTurnID == "" {
		return segs
	}
	lastActiveIdx := -1
	for i := len(segs) - 1; i >= 0; i-- {
		if segs[i].turnID == activeTurnID {
			lastActiveIdx = i
			break
		}
	}
	switch {
	case lastActiveIdx == -1:
		segs = append(segs, agentTurnSegment{turnID: activeTurnID, isActive: true})
	case segs[lastActiveIdx].userItem != nil:
		segs = slices.Insert(segs, lastActiveIdx+1, agentTurnSegment{turnID: activeTurnID, isActive: true})
	case segs[lastActiveIdx].compactionItem != nil:
		if !agentTurnItemRunning(segs[lastActiveIdx].compactionItem) {
			segs = slices.Insert(segs, lastActiveIdx+1, agentTurnSegment{turnID: activeTurnID, isActive: true})
		} else {
			segs[lastActiveIdx].isActive = true
		}
	case segs[lastActiveIdx].notificationItem != nil:
		segs = slices.Insert(segs, lastActiveIdx+1, agentTurnSegment{turnID: activeTurnID, isActive: true})
	default:
		segs[lastActiveIdx].isActive = true
	}
	return segs
}

func promoteTrailingCommentaryReplies(segs []agentTurnSegment, activeTurnID string) []agentTurnSegment {
	// OpenAI-compatible / Responses adapters (e.g. DeepSeek) do not always emit
	// phase="final_answer" and can label the final reply as phase="commentary".
	// Once a turn is settled and has no final_answer item, promote a trailing
	// commentary reply out of the collapsed tool trace so the turn does not
	// render as "Worked for …" with blank output below (or lack Copy/Fork on a
	// single-message commentary reply).
	for i := 0; i < len(segs); i++ {
		seg := &segs[i]
		if seg.userItem != nil || seg.compactionItem != nil || seg.notificationItem != nil || seg.answerItem != nil || seg.isActive || seg.isPostAnswerTail {
			continue
		}
		if seg.turnID != "" && seg.turnID == activeTurnID {
			continue
		}
		if seg.turnID != "" {
			skipTurn := false
			for j := range segs {
				if j == i || segs[j].compactionItem != nil || segs[j].notificationItem != nil || segs[j].turnID != seg.turnID {
					continue
				}
				if segs[j].answerItem != nil || j > i {
					skipTurn = true
					break
				}
			}
			if skipTurn {
				continue
			}
		}
		anyRunning := false
		for _, it := range seg.traceItems {
			if it != nil && agentTurnItemRunning(it) && !agentItemBackgroundRunning(it) {
				anyRunning = true
				break
			}
		}
		if anyRunning {
			continue
		}
		commIdx := -1
		for k := len(seg.traceItems) - 1; k >= 0; k-- {
			it := seg.traceItems[k]
			if it == nil || !agentTraceItemHasBody(it) || it.Kind == "compaction" {
				continue
			}
			if (it.Kind == "commentary" || (it.Kind == "assistant" && it.Phase == "commentary")) &&
				strings.TrimSpace(it.Text) != "" {
				commIdx = k
			}
			break
		}
		if commIdx < 0 {
			continue
		}
		tail := seg.traceItems[commIdx+1:]
		seg.answerItem = seg.traceItems[commIdx]
		seg.traceItems = seg.traceItems[:commIdx]
		if agentTurnSliceHasVisibleItems(tail) {
			trailing := agentTurnSegment{
				turnID:           seg.turnID,
				traceItems:       tail,
				isPostAnswerTail: true,
			}
			segs = slices.Insert(segs, i+1, trailing)
			i++
		}
	}
	return segs
}

func groupAgentTurnSegments(items []*agentRenderItem, activeTurnID string) []agentTurnSegment {
	var segs []agentTurnSegment
	var curItems []*agentRenderItem
	curTurnID := ""

	flush := func() {
		if flushed := flushAgentTurnSegmentItems(curItems, curTurnID); len(flushed) > 0 {
			segs = append(segs, flushed...)
		}
		curItems = nil
		curTurnID = ""
	}

	for _, it := range items {
		if it == nil {
			continue
		}
		if it.Kind == "user" {
			flush()
			segs = append(segs, agentTurnSegment{
				turnID:   it.TurnID,
				userItem: it,
			})
			continue
		}
		if it.Kind == agentsvc.TurnItemKindNotification {
			flush()
			segs = append(segs, agentTurnSegment{
				turnID:           it.TurnID,
				notificationItem: it,
			})
			continue
		}
		if it.Kind == "compaction" {
			flush()
			if len(segs) > 0 {
				prev := &segs[len(segs)-1]
				if prev.compactionItem != nil &&
					!agentTurnItemRunning(prev.compactionItem) && !agentTurnItemRunning(it) &&
					(prev.turnID == it.TurnID || prev.turnID == "" || it.TurnID == "") {
					if (prev.compactionItem.detailMeta.CompactedFromTokens == 0 && it.detailMeta.CompactedFromTokens > 0) ||
						(prev.compactionItem.DurationMs == 0 && it.DurationMs > 0) {
						prev.compactionItem = it
					}
					if prev.turnID == "" {
						prev.turnID = it.TurnID
					}
					continue
				}
			}
			segs = append(segs, agentTurnSegment{
				turnID:         it.TurnID,
				compactionItem: it,
			})
			continue
		}
		if len(curItems) > 0 && it.TurnID != "" && curTurnID != "" && it.TurnID != curTurnID {
			flush()
		}
		if curTurnID == "" && it.TurnID != "" {
			curTurnID = it.TurnID
		}
		curItems = append(curItems, it)
	}
	flush()

	segs = markActiveAgentTurnSegment(segs, activeTurnID)
	return promoteTrailingCommentaryReplies(segs, activeTurnID)
}

func agentTraceItemHasBody(it *agentRenderItem) bool {
	switch it.Kind {
	case "thought":
		return strings.TrimSpace(it.ThoughtSummary) != "" || strings.TrimSpace(it.ThoughtText) != ""
	case "commentary", "assistant":
		return strings.TrimSpace(it.Text) != ""
	case "plan":
		return strings.TrimSpace(it.Text) != ""
	case "scheduler_event":
		return !isSuppressedGoalTimelineEvent(it)
	case agentsvc.TurnItemKindExtensionArtifact:
		return it.ArtifactCard != nil
	case agentsvc.TurnItemKindExtensionEvent:
		return it.ExtensionEvent != nil
	case "command", "file_change", "mcp_tool", "web_search", "image_view", "collab", "subagent",
		"review_entered", "review_exited", "image_gen", "hook_prompt", "hook", "sleep", "tool_output", "unknown_item":
		return true
	default:
		return false
	}
}

func agentIsToolTraceItem(it *agentRenderItem) bool {
	switch it.Kind {
	case "command", "file_change", "mcp_tool", "web_search", "image_view", "plan", "collab", "subagent",
		"review_entered", "review_exited", "image_gen", "hook_prompt", "hook", "sleep", "tool_output", "unknown_item":
		return true
	default:
		return false
	}
}

func relIfInside(root, target string) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "" || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func agentRelPath(projectRoot, target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	cleanTarget := filepath.Clean(target)
	if projectRoot != "" && filepath.IsAbs(cleanTarget) {
		cleanRoot := filepath.Clean(projectRoot)
		if rel, ok := relIfInside(cleanRoot, cleanTarget); ok {
			return rel
		}
		normPrivate := func(p string) string {
			if strings.HasPrefix(p, "/private/") {
				return strings.TrimPrefix(p, "/private")
			}
			return p
		}
		if rel, ok := relIfInside(normPrivate(cleanRoot), normPrivate(cleanTarget)); ok {
			return rel
		}
		if rr, err := filepath.EvalSymlinks(cleanRoot); err == nil {
			if rt, err := filepath.EvalSymlinks(cleanTarget); err == nil {
				if rel, ok := relIfInside(filepath.Clean(rr), filepath.Clean(rt)); ok {
					return rel
				}
			} else if rdir, err := filepath.EvalSymlinks(filepath.Dir(cleanTarget)); err == nil {
				joined := filepath.Join(rdir, filepath.Base(cleanTarget))
				if rel, ok := relIfInside(filepath.Clean(rr), filepath.Clean(joined)); ok {
					return rel
				}
			}
		}
	}
	return pathfmt.ShortenHome(filepath.ToSlash(cleanTarget))
}

func agentCleanUnifiedDiff(diff string) string {
	lines := strings.Split(strings.TrimRight(diff, "\r\n"), "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		clean := strings.TrimRight(line, "\r")
		if strings.HasPrefix(clean, "diff --git ") ||
			strings.HasPrefix(clean, "index ") ||
			strings.HasPrefix(clean, "--- ") ||
			strings.HasPrefix(clean, "+++ ") {
			continue
		}
		filtered = append(filtered, clean)
	}
	if n := len(filtered); n > 0 && strings.HasPrefix(filtered[n-1], "Moved to: ") {
		if n == 1 {
			filtered = filtered[:0]
		} else if filtered[n-2] == "" {
			filtered = filtered[:n-2]
		}
	}
	return strings.Join(filtered, "\n")
}

func agentCommandStepTarget(projectRoot string, item *agentRenderItem) (string, string) {
	if item == nil {
		return "", ""
	}
	for _, act := range item.Actions {
		switch act.Kind {
		case "read":
			target := agentRelPath(projectRoot, act.Path)
			if target == "" {
				target = strings.TrimSpace(act.Name)
			}
			if target != "" {
				return "read", target
			}
		case "list_files":
			target := agentRelPath(projectRoot, act.Path)
			if target == "" {
				target = "."
			}
			return "list_files", target
		case "search":
			target := strings.TrimSpace(act.Query)
			if target == "" {
				target = agentRelPath(projectRoot, act.Path)
			}
			if target != "" {
				return "search", target
			}
		}
	}
	if cmd := firstSingleLine(agentsvc.UnwrapShellCommand(item.Command)); cmd != "" {
		return "command", cmd
	}
	return "", ""
}

func agentToolStepMonoTarget(projectRoot string, item *agentRenderItem) string {
	if item == nil {
		return ""
	}
	switch item.Kind {
	case "command":
		_, target := agentCommandStepTarget(projectRoot, item)
		return target
	case "file_change":
		if len(item.Changes) == 1 {
			ch := item.Changes[0]
			return firstNonEmpty(agentRelPath(projectRoot, ch.Path), agentRelPath(projectRoot, ch.MovePath))
		}
	case "mcp_tool":
		if _, isSched := scheduledTaskMCPToolLabel(locales.In(""), item.ToolName, false); isSched {
			return ""
		}
		name := strings.TrimSpace(item.ToolName)
		if item.ToolServer != "" && name != "" {
			return item.ToolServer + "." + name
		}
		return firstNonEmpty(name, strings.TrimSpace(item.ToolServer))
	case "image_view":
		return agentRelPath(projectRoot, item.Query)
	}
	if mono, matched := agentTraceStepMonoTarget(projectRoot, item); matched {
		return mono
	}
	return ""
}

func agentToolStepLabelParts(tx locales.Messages, projectRoot string, item *agentRenderItem) (string, string) {
	return agentToolStepLabel(tx, projectRoot, item), agentToolStepMonoTarget(projectRoot, item)
}

func (a *app) renderStepInlineMetaSummary(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	projectRoot string, item *agentRenderItem,
) {
	if item == nil {
		return
	}
	ct := a.agentCardColors(t, p, tones)
	switch item.Kind {
	case "command":
		cmdKind, primaryAct := classifyAgentCommandCard(item)
		switch cmdKind {
		case "search":
			if n := countAgentSearchMatches(item.Output); n > 0 {
				ui.Text(c, tx.AgentToolMatchCount(n)).FontSize(10.5).TextColor(tones.Tertiary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
		case "list_files":
			if entries := collectAgentListEntries(item.Output); len(entries) > 0 {
				ui.Text(c, tx.AgentToolItemCount(len(entries))).FontSize(10.5).TextColor(tones.Tertiary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
		case "read":
			_, _, langName, _ := agentReadActionMeta(projectRoot, item, primaryAct)
			if langName != "" {
				renderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Tertiary, langName, false)
			}
		}
	case "plan":
		doneCount, totalCount := agentPlanProgress(strings.TrimSpace(item.Text))
		if totalCount > 0 {
			bg, fg := ct.BadgeBg, tones.Secondary
			if doneCount == totalCount {
				bg, fg = p.SuccessContainer, p.SuccessOnContainer
			}
			renderToolCardBadge(c, bg, ui.Color{}, fg, tx.AgentToolPlanProgress(strconv.Itoa(doneCount), strconv.Itoa(totalCount)), true)
		}
	case "collab":
		if modelName := strings.TrimSpace(item.Query); modelName != "" {
			renderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Tertiary, modelName, false)
		}
	}
}

func agentToolStepLabel(tx locales.Messages, projectRoot string, item *agentRenderItem) string {
	running := !item.Completed || item.Status == "running"
	switch item.Kind {
	case "command":
		actKind, target := agentCommandStepTarget(projectRoot, item)
		background := running && item.Background
		userShell := item.Source == "user_shell" || item.Source == "userShell"
		if userShell && !running && !background {
			if target != "" {
				return tx.AgentToolUserShellFmt(target)
			}
			return tx.AgentToolUserShellDefault()
		}
		switch actKind {
		case "read":
			if background {
				return tx.AgentToolBackgroundReadFile(target)
			}
			if running {
				return tx.AgentToolRunningReadFile(target)
			}
			return tx.AgentToolReadFile(target)
		case "list_files":
			if background {
				return tx.AgentToolBackgroundListFiles(target)
			}
			if running {
				return tx.AgentToolRunningListFiles(target)
			}
			return tx.AgentToolListFiles(target)
		case "search":
			if background {
				return tx.AgentToolBackgroundSearch(target)
			}
			if running {
				return tx.AgentToolRunningSearch(target)
			}
			return tx.AgentToolSearch(target)
		case "command":
			if background {
				return tx.AgentToolBackgroundCommand(target)
			}
			if running {
				return tx.AgentToolRunningCommand(target)
			}
			return tx.AgentToolRunCommand(target)
		}
		if background {
			return tx.AgentToolBackgroundCommandDefault()
		}
		if running {
			return tx.AgentToolRunningCommandDefault()
		}
		return tx.AgentToolCommandDefault()

	case "file_change":
		if len(item.Changes) == 1 {
			ch := item.Changes[0]
			rel := agentRelPath(projectRoot, ch.Path)
			if rel == "" {
				rel = agentRelPath(projectRoot, ch.MovePath)
			}
			if running {
				return tx.AgentToolRunningFileUpdate(rel)
			}
			switch ch.Kind {
			case "add":
				return tx.AgentToolFileAdded(rel)
			case "delete":
				return tx.AgentToolFileDeleted(rel)
			default:
				return tx.AgentToolFileUpdated(rel)
			}
		}
		if running {
			return tx.AgentToolRunningFilesChanged(len(item.Changes))
		}
		return tx.AgentToolFilesChanged(len(item.Changes))

	case "mcp_tool":
		if schedLabel, ok := scheduledTaskMCPToolLabel(tx, item.ToolName, running); ok {
			return schedLabel
		}
		name := strings.TrimSpace(item.ToolName)
		if item.ToolServer != "" && name != "" {
			name = item.ToolServer + "." + name
		} else if name == "" {
			name = strings.TrimSpace(item.ToolServer)
		}
		if name == "" {
			name = "MCP"
		}
		if running {
			return tx.AgentToolRunningMcpCall(name)
		}
		return tx.AgentToolMcpCall(name)

	case "web_search":
		q := firstSingleLine(item.Query)
		switch strings.TrimSpace(item.Source) {
		case "open_page":
			if q != "" {
				if running {
					return tx.AgentToolRunningOpenPageFmt(q)
				}
				return tx.AgentToolOpenPageFmt(q)
			}
			if running {
				return tx.AgentToolRunningOpenPageDefault()
			}
			return tx.AgentToolOpenPageDefault()
		case "find_in_page":
			if q != "" {
				if running {
					return tx.AgentToolRunningFindInPageFmt(q)
				}
				return tx.AgentToolFindInPageFmt(q)
			}
			if running {
				return tx.AgentToolRunningFindInPageDefault()
			}
			return tx.AgentToolFindInPageDefault()
		default:
			if q != "" {
				if running {
					return tx.AgentToolRunningWebSearch(q)
				}
				return tx.AgentToolWebSearch(q)
			}
			if running {
				return tx.AgentToolRunningWebSearchDefault()
			}
			return tx.AgentToolWebSearchDefault()
		}

	case "image_view":
		rel := agentRelPath(projectRoot, item.Query)
		return tx.AgentToolViewImage(rel)

	case "plan":
		if item.Source == "proposed" {
			if running {
				return tx.AgentToolRunningProposedPlan()
			}
			return tx.AgentToolProposedPlan()
		}
		if running {
			return tx.AgentToolRunningPlan()
		}
		return tx.AgentToolPlan()

	case "collab":
		name := strings.TrimSpace(item.ToolName)
		if name == "" {
			name = "subagent"
		}
		return tx.AgentToolSubagent(name)

	case "compaction":
		if running {
			return tx.AgentToolCompacting()
		}
		switch item.Status {
		case "failed":
			return tx.AgentToolCompactFailed()
		case "interrupted":
			return tx.AgentToolCompactInterrupted()
		default:
			return tx.AgentToolCompacted()
		}

	default:
		if lbl, matched := agentTraceStepLabel(tx, projectRoot, item); matched {
			return lbl
		}
		return tx.AgentThinkingLive()
	}
}

// groupAgentDisplayTurns merges segments belonging to one user turn (including
// trace/tool segments, mid-turn steers, out-of-turn wakeup continuations, and
// internal scheduler handoffs) into a single visual turn group, matching
// agentRelayTurnChainFor and agentIsMidTurnSteer.
func groupAgentDisplayTurns(segs []agentTurnSegment) [][]agentTurnSegment {
	var turns [][]agentTurnSegment
	var seenUserTurnIDs map[string]bool
	for _, seg := range segs {
		startsNewTurn := len(turns) == 0
		if !startsNewTurn && seg.userItem != nil && !isInternalSchedulerHandoffPrompt(seg.userItem.Text) {
			if seg.userItem.Phase != "steer" {
				startsNewTurn = true
			} else if seg.turnID != "" && !seenUserTurnIDs[seg.turnID] {
				// A steer that fell back to starting its own TurnID owns a new turn.
				startsNewTurn = true
			}
		}
		if seg.userItem != nil && seg.turnID != "" && !isInternalSchedulerHandoffPrompt(seg.userItem.Text) {
			if seenUserTurnIDs == nil {
				seenUserTurnIDs = make(map[string]bool, 8)
			}
			seenUserTurnIDs[seg.turnID] = true
		}
		if startsNewTurn {
			turns = append(turns, []agentTurnSegment{seg})
			continue
		}
		last := len(turns) - 1
		turns[last] = append(turns[last], seg)
	}
	return turns
}

// agentTerminalAnswerKey returns the last assistant answer in a visual turn.
// A turn may contain several final-answer items when the agent continues after
// a milestone; only that terminal item owns the turn-level footer. While a
// trailing continuation or post-answer trace segment is still actively running,
// suppress the earlier answer's footer so "Ended …" does not flash mid-turn.
func agentTerminalAnswerKey(turn []agentTurnSegment) string {
	for i := len(turn) - 1; i >= 0; i-- {
		seg := turn[i]
		if seg.answerItem != nil {
			return agentItemKey(seg.answerItem)
		}
		if seg.isActive {
			return ""
		}
		for _, it := range seg.traceItems {
			if it != nil && (!it.Completed || it.Status == "running") && !agentItemBackgroundRunning(it) {
				return ""
			}
		}
	}
	return ""
}

func agentTurnContainsID(turn []agentTurnSegment, turnID string) bool {
	if turnID == "" {
		return false
	}
	for _, seg := range turn {
		if seg.turnID == turnID {
			return true
		}
	}
	return false
}

func agentDisplayTurnKey(turn []agentTurnSegment, turnIdx int) string {
	for _, seg := range turn {
		if seg.userItem != nil {
			if k := agentItemKey(seg.userItem); k != "" {
				return "u-" + k
			}
		}
		if seg.turnID != "" {
			return "t-" + seg.turnID
		}
		if seg.compactionItem != nil {
			if k := agentItemKey(seg.compactionItem); k != "" {
				return "c-" + k
			}
		}
		if seg.notificationItem != nil {
			if k := agentItemKey(seg.notificationItem); k != "" {
				return "n-" + k
			}
		}
		if len(seg.traceItems) > 0 {
			if k := agentItemKey(seg.traceItems[0]); k != "" {
				return "i-" + k
			}
		}
		if seg.answerItem != nil {
			if k := agentItemKey(seg.answerItem); k != "" {
				return "a-" + k
			}
		}
	}
	return "idx-" + strconv.Itoa(turnIdx)
}

func agentSegmentAnswerReady(it *agentRenderItem) bool {
	if it == nil {
		return false
	}
	return strings.TrimSpace(it.Text) != "" || (it.Completed && it.Status != "running")
}

type agentTurnTraceSummary struct {
	anyTraceRunning    bool
	hasExpandableSteps bool
	toolCount          int
	readCount          int
	editCount          int
	traceDurMs         int64
	show               bool
}

func agentAllocateTraceKey(seg agentTurnSegment, curIdx int, seenTraceKeys map[string]int) string {
	traceKey := seg.turnID
	if traceKey == "" && len(seg.traceItems) > 0 {
		traceKey = agentItemKey(seg.traceItems[0])
	}
	if traceKey == "" {
		traceKey = "idx-" + strconv.Itoa(curIdx)
	}
	if count := seenTraceKeys[traceKey]; count > 0 {
		seenTraceKeys[traceKey] = count + 1
		traceKey = traceKey + "-" + strconv.Itoa(count)
	} else {
		seenTraceKeys[traceKey] = 1
	}
	return traceKey
}

func agentDisplayTurnSettled(sv *agentSessionView, turn []agentTurnSegment) bool {
	if sv != nil && (len(sv.disclosures.traceCompletedAt) > 0 || sv.disclosures.copiedItemID != "") {
		return false
	}
	for _, seg := range turn {
		if seg.isActive {
			return false
		}
		if seg.userItem != nil {
			it := seg.userItem
			if !it.Completed || it.Status == "running" || it.optimistic {
				return false
			}
			if sv != nil && agentUserMessageMeasureCandidate(it.Text) {
				uKey := agentItemKey(it)
				if !sv.disclosures.userMsgMeasured[uKey] && (it.ID == "" || !sv.disclosures.userMsgMeasured[it.ID]) {
					return false
				}
			}
		}
		if seg.compactionItem != nil && (!seg.compactionItem.Completed || seg.compactionItem.Status == "running") {
			return false
		}
		if seg.notificationItem != nil && (!seg.notificationItem.Completed || seg.notificationItem.Status == "running") {
			return false
		}
		if seg.answerItem != nil && (!seg.answerItem.Completed || seg.answerItem.Status == "running") {
			return false
		}
		for _, it := range seg.traceItems {
			if it != nil && (!it.Completed || it.Status == "running") {
				return false
			}
		}
	}
	return true
}

func agentAdvanceCollapsedTurnBookkeeping(sv *agentSessionView, turn []agentTurnSegment, seenTraceKeys map[string]int, segIdx *int, seenAnswered map[string]bool) {
	for _, seg := range turn {
		curIdx := *segIdx
		*segIdx = curIdx + 1
		if seg.userItem != nil || seg.compactionItem != nil || seg.notificationItem != nil {
			continue
		}
		_ = agentAllocateTraceKey(seg, curIdx, seenTraceKeys)
		if sv != nil && len(sv.disclosures.answeredUserInputs) > 0 {
			for id, rec := range sv.disclosures.answeredUserInputs {
				if seenAnswered[id] {
					continue
				}
				if seg.turnID == "" || rec.TurnID == seg.turnID {
					seenAnswered[id] = true
				}
			}
		}
	}
}
