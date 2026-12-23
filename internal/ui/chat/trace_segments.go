package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/locales"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/ui/kit"
)

type AgentTimelineGroupKind = agentchat.TimelineGroupKind

const (
	AgentTimelineThinking       = agentchat.TimelineThinking
	AgentTimelineTools          = agentchat.TimelineTools
	agentTimelineSubagents      = agentchat.TimelineSubagents
	AgentTimelineSchedulerEvent = agentchat.TimelineSchedulerEvent
	agentTimelineAnsweredInput  = agentchat.TimelineAnsweredInput
	AgentTimelineText           = agentchat.TimelineText
)

type AgentTimelineGroup = agentchat.TimelineGroup

type AgentTimelineGroupState struct {
	// Override is 0 for automatic (auto-open only while this group is the turn's
	// latest unsuperseded live thinking span; collapsed otherwise), 1 for a
	// user-expanded group, and -1 for a user-collapsed group. The user choice
	// wins until the session is reloaded.
	Override     int8
	activeItemID string
	started      time.Time
	nextTick     time.Time
	Scroll       *ui.ScrollState
	// ScrollRef resolves the group's inner scroll viewport while its disclosure
	// is rendered. Citation jumps need it to scroll a long thought to the quote.
	ScrollRef      ui.Handle
	thoughtItemIDs map[string]struct{}
	followPhase    uint8 // 0 = unprimed, 1 = following, 2 = settled
	PinnedBottom   bool
}

type AgentAnsweredUserInput = agentchat.AnsweredUserInput

func agentTurnItemRunning(it *AgentRenderItem) bool {
	return it != nil && (!it.Completed || it.Status == "running")
}

func agentTurnSliceHasVisibleItems(slice []*AgentRenderItem) bool {
	for _, it := range slice {
		if it != nil && (agentTurnItemRunning(it) || agentTraceItemHasBody(it)) {
			return true
		}
	}
	return false
}

// Some providers send progress notes as ordinary assistant text. Only treat an
// unlabelled note as progress when the next item resumes foreground work. Keep
// explicit answers, standalone reports and replies with their own attachments.
func agentUnphasedNoteBeforeWork(it, next *AgentRenderItem) bool {
	if it.Phase != "" || !it.Completed || it.DetailMeta.DetailTruncated ||
		it.Citations != nil || len(it.Attachments) > 0 || len(it.Media) > 0 || next == nil || next.Background {
		return false
	}
	switch next.Kind {
	case "thought", "command", "file_change", "mcp_tool", "web_search", "image_view", "collab", "subagent":
		return !AgentIsRichCommentary(it.Text)
	}
	return false
}

// agentHookWorthShowing reports a hook run the person needs to see: one that
// did not go through. A hook that ran fine, or is still running, is the
// engine's own setup and nothing the agent did, so the chat passes over it.
func agentHookWorthShowing(it *AgentRenderItem) bool {
	switch strings.TrimSpace(it.Status) {
	case "", "running", "completed":
		return false
	}
	return true
}

func flushAgentTurnSegmentItems(curItems []*AgentRenderItem, curTurnID string, active bool) []AgentTurnSegment {
	curItems = slices.DeleteFunc(slices.Clone(curItems), func(it *AgentRenderItem) bool {
		return it != nil && it.Kind == "hook" && !agentHookWorthShowing(it)
	})
	if len(curItems) == 0 {
		return nil
	}
	// Once work ends the last answer stays an answer, even if a tool result
	// follows it. Never leave a completed exchange with only a folded trace.
	lastAnswer := -1
	if !active {
		for i := len(curItems) - 1; i >= 0; i-- {
			if it := curItems[i]; it != nil && it.Kind == "assistant" && it.Phase != "commentary" && strings.TrimSpace(it.Text) != "" {
				lastAnswer = i
				break
			}
		}
	}
	var out []AgentTurnSegment
	var prefix []*AgentRenderItem
	emittedAnswer := false
	for idx, it := range curItems {
		isAns := it != nil && it.Kind == "assistant" && it.Phase != "commentary" &&
			(strings.TrimSpace(it.Text) != "" || agentTurnItemRunning(it) || (!emittedAnswer && idx == len(curItems)-1))
		if isAns && idx != lastAnswer && idx+1 < len(curItems) && agentUnphasedNoteBeforeWork(it, curItems[idx+1]) {
			isAns = false
		}
		if isAns {
			out = append(out, AgentTurnSegment{
				TurnID:     curTurnID,
				TraceItems: prefix,
				AnswerItem: it,
			})
			prefix = nil
			emittedAnswer = true
			continue
		}
		prefix = append(prefix, it)
	}
	if emittedAnswer {
		// A hook that failed after the answer, such as a Stop hook, belongs
		// to the work that led to it: it joins that work's summary line
		// instead of standing as a step of its own under the answer.
		var rest []*AgentRenderItem
		for _, it := range prefix {
			if it != nil && it.Kind == "hook" {
				last := &out[len(out)-1]
				last.TraceItems = append(slices.Clip(last.TraceItems), it)
				continue
			}
			rest = append(rest, it)
		}
		prefix = rest
	}
	if !emittedAnswer {
		out = append(out, AgentTurnSegment{
			TurnID:     curTurnID,
			TraceItems: curItems,
		})
	} else if agentTurnSliceHasVisibleItems(prefix) {
		out = append(out, AgentTurnSegment{
			TurnID:           curTurnID,
			TraceItems:       prefix,
			IsPostAnswerTail: true,
		})
	}
	return out
}

func markActiveAgentTurnSegment(segs []AgentTurnSegment, activeTurnID string) []AgentTurnSegment {
	if activeTurnID == "" {
		return segs
	}
	lastActiveIdx := -1
	for i := len(segs) - 1; i >= 0; i-- {
		if segs[i].TurnID == activeTurnID {
			lastActiveIdx = i
			break
		}
	}
	switch {
	case lastActiveIdx == -1:
		segs = append(segs, AgentTurnSegment{TurnID: activeTurnID, IsActive: true})
	case segs[lastActiveIdx].UserItem != nil:
		segs = slices.Insert(segs, lastActiveIdx+1, AgentTurnSegment{TurnID: activeTurnID, IsActive: true})
	case segs[lastActiveIdx].CompactionItem != nil:
		if !agentTurnItemRunning(segs[lastActiveIdx].CompactionItem) {
			segs = slices.Insert(segs, lastActiveIdx+1, AgentTurnSegment{TurnID: activeTurnID, IsActive: true})
		} else {
			segs[lastActiveIdx].IsActive = true
		}
	case segs[lastActiveIdx].NotificationItem != nil:
		segs = slices.Insert(segs, lastActiveIdx+1, AgentTurnSegment{TurnID: activeTurnID, IsActive: true})
	default:
		segs[lastActiveIdx].IsActive = true
	}
	return segs
}

func promoteTrailingCommentaryReplies(segs []AgentTurnSegment, activeTurnID string) []AgentTurnSegment {
	// OpenAI-compatible / Responses adapters (e.g. DeepSeek) do not always emit
	// phase="final_answer" and can label the final reply as phase="commentary".
	// Once a turn is settled and has no final_answer item, promote a trailing
	// commentary reply out of the collapsed tool trace so the turn does not
	// render as "Worked for …" with blank output below (or lack Copy/Fork on a
	// single-message commentary reply).
	for i := 0; i < len(segs); i++ {
		seg := &segs[i]
		if seg.UserItem != nil || seg.CompactionItem != nil || seg.NotificationItem != nil || seg.AnswerItem != nil || seg.IsActive || seg.IsPostAnswerTail {
			continue
		}
		if seg.TurnID != "" && seg.TurnID == activeTurnID {
			continue
		}
		if seg.TurnID != "" {
			skipTurn := false
			for j := range segs {
				if j == i || segs[j].CompactionItem != nil || segs[j].NotificationItem != nil || segs[j].TurnID != seg.TurnID {
					continue
				}
				if segs[j].AnswerItem != nil || j > i {
					skipTurn = true
					break
				}
			}
			if skipTurn {
				continue
			}
		}
		anyRunning := false
		for _, it := range seg.TraceItems {
			if it != nil && agentTurnItemRunning(it) && !agentchat.ItemBackgroundRunning(it) {
				anyRunning = true
				break
			}
		}
		if anyRunning {
			continue
		}
		commIdx := -1
		for k := len(seg.TraceItems) - 1; k >= 0; k-- {
			it := seg.TraceItems[k]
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
		tail := seg.TraceItems[commIdx+1:]
		seg.AnswerItem = seg.TraceItems[commIdx]
		seg.TraceItems = seg.TraceItems[:commIdx]
		if agentTurnSliceHasVisibleItems(tail) {
			trailing := AgentTurnSegment{
				TurnID:           seg.TurnID,
				TraceItems:       tail,
				IsPostAnswerTail: true,
			}
			segs = slices.Insert(segs, i+1, trailing)
			i++
		}
	}
	return segs
}

func itemIsSettledFinalAnswer(it *AgentRenderItem) bool {
	return it != nil && it.Kind == "assistant" && it.Phase != "commentary" && it.Completed && it.Status != "running"
}

func isMidTurnCompaction(items []*AgentRenderItem, idx int, curItems []*AgentRenderItem, curTurnID, activeTurnID string) bool {
	it := items[idx]
	turnID := it.TurnID
	if turnID == "" {
		turnID = curTurnID
	}
	for j := idx + 1; j < len(items); j++ {
		next := items[j]
		if next == nil || next.Kind == "compaction" {
			continue
		}
		sameTurn := turnID == "" || next.TurnID == "" || turnID == next.TurnID
		if sameTurn && next.Kind != "user" && next.Kind != agentproto.TurnItemKindNotification &&
			(!itemIsSettledFinalAnswer(next) || (activeTurnID != "" && turnID == activeTurnID)) {
			return true
		}
		break
	}
	var last *AgentRenderItem
	for k := len(curItems) - 1; k >= 0; k-- {
		if curItems[k] != nil {
			last = curItems[k]
			break
		}
	}
	if last == nil || itemIsSettledFinalAnswer(last) {
		return false
	}
	if (last.Kind == "assistant" || last.Kind == "commentary") && last.Completed && last.Status != "running" {
		return agentTurnItemRunning(it) || (activeTurnID != "" && turnID == activeTurnID)
	}
	return true
}

func GroupAgentTurnSegments(items []*AgentRenderItem, activeTurnID string) []AgentTurnSegment {
	var segs []AgentTurnSegment
	var curItems []*AgentRenderItem
	curTurnID := ""

	flush := func(activeID string) {
		if flushed := flushAgentTurnSegmentItems(curItems, curTurnID, activeID != "" && curTurnID == activeID); len(flushed) > 0 {
			segs = append(segs, flushed...)
		}
		curItems = nil
		curTurnID = ""
	}

	for idx, it := range items {
		if it == nil {
			continue
		}
		if it.Kind == "user" {
			flush("")
			segs = append(segs, AgentTurnSegment{
				TurnID:   it.TurnID,
				UserItem: it,
			})
			continue
		}
		if it.Kind == agentproto.TurnItemKindNotification {
			flush("")
			segs = append(segs, AgentTurnSegment{
				TurnID:           it.TurnID,
				NotificationItem: it,
			})
			continue
		}
		if it.Kind == "compaction" {
			if len(curItems) > 0 && it.TurnID != "" && curTurnID != "" && it.TurnID != curTurnID {
				flush("")
			}
			if isMidTurnCompaction(items, idx, curItems, curTurnID, activeTurnID) {
				if len(curItems) > 0 {
					prev := curItems[len(curItems)-1]
					if prev != nil && prev.Kind == "compaction" &&
						!agentTurnItemRunning(prev) && !agentTurnItemRunning(it) &&
						(prev.TurnID == it.TurnID || prev.TurnID == "" || it.TurnID == "") {
						if (prev.DetailMeta.CompactedFromTokens == 0 && it.DetailMeta.CompactedFromTokens > 0) ||
							(prev.DurationMs == 0 && it.DurationMs > 0) {
							curItems[len(curItems)-1] = it
						}
						if curTurnID == "" && it.TurnID != "" {
							curTurnID = it.TurnID
						}
						continue
					}
				}
				if curTurnID == "" && it.TurnID != "" {
					curTurnID = it.TurnID
				}
				curItems = append(curItems, it)
				continue
			}
			flush("")
			if len(segs) > 0 {
				prev := &segs[len(segs)-1]
				if prev.CompactionItem != nil &&
					!agentTurnItemRunning(prev.CompactionItem) && !agentTurnItemRunning(it) &&
					(prev.TurnID == it.TurnID || prev.TurnID == "" || it.TurnID == "") {
					if (prev.CompactionItem.DetailMeta.CompactedFromTokens == 0 && it.DetailMeta.CompactedFromTokens > 0) ||
						(prev.CompactionItem.DurationMs == 0 && it.DurationMs > 0) {
						prev.CompactionItem = it
					}
					if prev.TurnID == "" {
						prev.TurnID = it.TurnID
					}
					continue
				}
			}
			segs = append(segs, AgentTurnSegment{
				TurnID:         it.TurnID,
				CompactionItem: it,
			})
			continue
		}
		if len(curItems) > 0 && it.TurnID != "" && curTurnID != "" && it.TurnID != curTurnID {
			flush("")
		}
		if curTurnID == "" && it.TurnID != "" {
			curTurnID = it.TurnID
		}
		curItems = append(curItems, it)
	}
	flush(activeTurnID)

	segs = markActiveAgentTurnSegment(segs, activeTurnID)
	return promoteTrailingCommentaryReplies(segs, activeTurnID)
}

func agentTraceItemHasBody(it *AgentRenderItem) bool {
	switch it.Kind {
	case "thought":
		return strings.TrimSpace(it.ThoughtSummary) != "" || strings.TrimSpace(it.ThoughtText) != ""
	case "commentary", "assistant":
		return strings.TrimSpace(it.Text) != ""
	case "plan":
		return strings.TrimSpace(it.Text) != ""
	case "scheduler_event":
		return !toolcards.IsSuppressedGoalTimelineEvent(ToToolCardItem(it))
	case agentproto.TurnItemKindSessionProposal:
		return it.SessionProposal != nil
	case agentproto.TurnItemKindAnsweredInput:
		return it.AnsweredInput != nil && len(it.AnsweredInput.Questions) > 0
	case "compaction":
		return true
	case "command", "file_change", "mcp_tool", "web_search", "image_view", "collab", "subagent",
		"review_entered", "review_exited", "image_gen", "hook_prompt", "hook", "sleep", "tool_output", "unknown_item":
		return true
	default:
		return false
	}
}

func agentIsToolTraceItem(it *AgentRenderItem) bool {
	switch it.Kind {
	case "command", "file_change", "mcp_tool", "web_search", "image_view", "plan", "collab", "subagent",
		"review_entered", "review_exited", "image_gen", "hook_prompt", "hook", "sleep", "tool_output", "unknown_item":
		return true
	default:
		return false
	}
}

func agentCommandStepTarget(projectRoot string, item *AgentRenderItem) (string, string) {
	if item == nil {
		return "", ""
	}
	for _, act := range item.Actions {
		switch act.Kind {
		case "read":
			target := kit.RelPath(projectRoot, act.Path)
			if target == "" {
				target = strings.TrimSpace(act.Name)
			}
			if target != "" {
				return "read", target
			}
		case "list_files":
			target := kit.RelPath(projectRoot, act.Path)
			if target == "" {
				target = "."
			}
			return "list_files", target
		case "search":
			target := strings.TrimSpace(act.Query)
			if target == "" {
				target = kit.RelPath(projectRoot, act.Path)
			}
			if target != "" {
				return "search", target
			}
		}
	}
	if cmd := FirstSingleLine(agentproto.UnwrapShellCommand(item.Command)); cmd != "" {
		return "command", cmd
	}
	return "", ""
}

func agentToolStepMonoTarget(projectRoot string, item *AgentRenderItem) string {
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
			return kit.FirstNonEmptyString(kit.RelPath(projectRoot, ch.Path), kit.RelPath(projectRoot, ch.MovePath))
		}
	case "mcp_tool":
		if _, isCtrl := NormalizeControlMCPToolName(item.ToolServer, item.ToolName); isCtrl {
			return ""
		}
		name := strings.TrimSpace(item.ToolName)
		if item.ToolServer != "" && name != "" {
			return item.ToolServer + "." + name
		}
		return kit.FirstNonEmptyString(name, strings.TrimSpace(item.ToolServer))
	case "image_view":
		return kit.RelPath(projectRoot, item.Query)
	}
	if mono, matched := agentTraceStepMonoTarget(projectRoot, item); matched {
		return mono
	}
	return ""
}

func agentToolStepLabelParts(tx locales.Messages, projectRoot string, item *AgentRenderItem) (string, string) {
	return AgentToolStepLabel(tx, projectRoot, item), agentToolStepMonoTarget(projectRoot, item)
}

func (a *Controller) renderStepInlineMetaSummary(
	c *ui.Context, t *ui.Theme, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	projectRoot string, item *AgentRenderItem,
) {
	if item == nil {
		return
	}
	ct := a.Host.AgentCardColors(t, p, tones)
	switch item.Kind {
	case "command":
		tcItem := ToToolCardItem(item)
		cmdKind, primaryAct := toolcards.ClassifyCommandCard(tcItem)
		tcCtrl := a.Host.ToolCards()
		switch cmdKind {
		case "search":
			if n := tcCtrl.SearchMatchCount(tcItem.ItemKey, item.Output); n > 0 {
				ui.Text(c, tx.AgentToolMatchCount(n)).FontSize(kit.FontCaption).TextColor(tones.Tertiary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
		case "list_files":
			if n := tcCtrl.ListEntriesCount(tcItem.ItemKey, item.Output); n > 0 {
				ui.Text(c, tx.AgentToolItemCount(n)).FontSize(kit.FontCaption).TextColor(tones.Tertiary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
		case "read":
			_, _, langName, _ := tcCtrl.ReadActionMetaMemo(projectRoot, tcItem, primaryAct)
			if langName != "" {
				kit.RenderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Tertiary, langName, false)
			}
		}
	case "plan":
		if item.Source == "proposed" && toolcards.ProposedPlanTitle(item.Text) != "" {
			kit.RenderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Secondary, tx.AgentToolPlanBadge(), false)
		}
	case "collab":
		if modelName := strings.TrimSpace(item.Query); modelName != "" {
			kit.RenderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Tertiary, modelName, false)
		}
	}
}

func AgentToolStepLabel(tx locales.Messages, projectRoot string, item *AgentRenderItem) string {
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
			rel := kit.RelPath(projectRoot, ch.Path)
			if rel == "" {
				rel = kit.RelPath(projectRoot, ch.MovePath)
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
		if ctrlLabel, ok := ControlMCPToolStepLabel(tx, item, running); ok {
			return ctrlLabel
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
		q := FirstSingleLine(item.Query)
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
		rel := kit.RelPath(projectRoot, item.Query)
		return tx.AgentToolViewImage(rel)

	case "plan":
		return toolcards.PlanStepLabel(tx, ToToolCardItem(item))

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
func GroupAgentDisplayTurns(segs []AgentTurnSegment) [][]AgentTurnSegment {
	var turns [][]AgentTurnSegment
	var seenUserTurnIDs map[string]bool
	for _, seg := range segs {
		startsNewTurn := len(turns) == 0 || isBotTimelineRow(seg.NotificationItem)
		if !startsNewTurn && seg.UserItem != nil && !IsInternalSchedulerHandoffPrompt(seg.UserItem.Text) {
			if seg.UserItem.Phase != "steer" {
				startsNewTurn = true
			} else if seg.TurnID != "" && !seenUserTurnIDs[seg.TurnID] {
				// A steer that fell back to starting its own TurnID owns a new turn.
				startsNewTurn = true
			}
		}
		if seg.UserItem != nil && seg.TurnID != "" && !IsInternalSchedulerHandoffPrompt(seg.UserItem.Text) {
			if seenUserTurnIDs == nil {
				seenUserTurnIDs = make(map[string]bool, 8)
			}
			seenUserTurnIDs[seg.TurnID] = true
		}
		if startsNewTurn {
			turns = append(turns, []AgentTurnSegment{seg})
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
func AgentTerminalAnswerKey(turn []AgentTurnSegment) string {
	for i := len(turn) - 1; i >= 0; i-- {
		seg := turn[i]
		if seg.AnswerItem != nil {
			return agentchat.ItemKey(seg.AnswerItem)
		}
		if seg.IsActive {
			return ""
		}
		for _, it := range seg.TraceItems {
			if it != nil && (!it.Completed || it.Status == "running") && !agentchat.ItemBackgroundRunning(it) {
				return ""
			}
		}
	}
	return ""
}

func agentTurnContainsID(turn []AgentTurnSegment, turnID string) bool {
	if turnID == "" {
		return false
	}
	for _, seg := range turn {
		if seg.TurnID == turnID {
			return true
		}
	}
	return false
}

func agentDisplayTurnKey(turn []AgentTurnSegment, turnIdx int) string {
	for _, seg := range turn {
		if seg.UserItem != nil {
			if k := agentchat.ItemKey(seg.UserItem); k != "" {
				return "u-" + k
			}
		}
		if seg.TurnID != "" {
			return "t-" + seg.TurnID
		}
		if seg.CompactionItem != nil {
			if k := agentchat.ItemKey(seg.CompactionItem); k != "" {
				return "c-" + k
			}
		}
		if seg.NotificationItem != nil {
			if k := agentchat.ItemKey(seg.NotificationItem); k != "" {
				return "n-" + k
			}
		}
		if len(seg.TraceItems) > 0 {
			if k := agentchat.ItemKey(seg.TraceItems[0]); k != "" {
				return "i-" + k
			}
		}
		if seg.AnswerItem != nil {
			if k := agentchat.ItemKey(seg.AnswerItem); k != "" {
				return "a-" + k
			}
		}
	}
	return "idx-" + strconv.Itoa(turnIdx)
}

func agentSegmentAnswerReady(it *AgentRenderItem) bool {
	if it == nil {
		return false
	}
	return strings.TrimSpace(it.Text) != "" || (it.Completed && it.Status != "running")
}

type AgentTurnTraceSummary = agentchat.TurnTraceSummary

func agentAllocateTraceKey(seg AgentTurnSegment, curIdx int, seenTraceKeys map[string]int) string {
	traceKey := seg.TurnID
	if traceKey == "" && len(seg.TraceItems) > 0 {
		traceKey = agentchat.ItemKey(seg.TraceItems[0])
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

func agentRenderItemSettled(it *AgentRenderItem) bool {
	if it == nil {
		return true
	}
	if !it.Completed || it.Status == "running" || it.DetailMeta.DetailLoading {
		return false
	}
	for _, ov := range it.ExtensionOverlays {
		if ov != nil && gateway.TransientOverlayStatus(ov.Status) {
			return false
		}
	}
	return true
}

func agentKeyMatchesIndexedBase(k, base string) bool {
	if base == "" {
		return false
	}
	if k == base {
		return true
	}
	if len(k) <= len(base)+1 || !strings.HasPrefix(k, base) || k[len(base)] != '-' {
		return false
	}
	for i := len(base) + 1; i < len(k); i++ {
		if k[i] < '0' || k[i] > '9' {
			return false
		}
	}
	return true
}

func agentTurnHasCompletedTraceGlint(completed map[string]time.Time, turn []AgentTurnSegment) bool {
	for k := range completed {
		for _, seg := range turn {
			if agentKeyMatchesIndexedBase(k, seg.TurnID) {
				return true
			}
			if len(seg.TraceItems) > 0 && seg.TraceItems[0] != nil && agentKeyMatchesIndexedBase(k, agentchat.ItemKey(seg.TraceItems[0])) {
				return true
			}
			if seg.TurnID == "" && len(seg.TraceItems) == 0 && strings.HasPrefix(k, "idx-") {
				return true
			}
		}
	}
	return false
}

func agentItemMatchesID(it *AgentRenderItem, itemID string) bool {
	if it == nil || itemID == "" {
		return false
	}
	return it.ID == itemID || agentchat.ItemKey(it) == itemID
}

func agentTurnContainsItemID(turn []AgentTurnSegment, itemID string) bool {
	if itemID == "" {
		return false
	}
	for _, seg := range turn {
		if agentItemMatchesID(seg.UserItem, itemID) ||
			agentItemMatchesID(seg.CompactionItem, itemID) ||
			agentItemMatchesID(seg.NotificationItem, itemID) ||
			agentItemMatchesID(seg.AnswerItem, itemID) {
			return true
		}
		for _, it := range seg.TraceItems {
			if agentItemMatchesID(it, itemID) {
				return true
			}
		}
	}
	return false
}

func agentDisplayTurnSettledMode(sv *SessionView, turn []AgentTurnSegment, requireUserMsgMeasured bool) bool {
	if sv != nil {
		if len(sv.Disclosures.TraceCompletedAt) > 0 && agentTurnHasCompletedTraceGlint(sv.Disclosures.TraceCompletedAt, turn) {
			return false
		}
		if sv.Disclosures.CopiedItemID != "" && agentTurnContainsItemID(turn, sv.Disclosures.CopiedItemID) {
			return false
		}
	}
	for _, seg := range turn {
		if seg.IsActive {
			return false
		}
		if seg.UserItem != nil {
			it := seg.UserItem
			if !agentRenderItemSettled(it) || it.Optimistic {
				return false
			}
			if requireUserMsgMeasured && sv != nil && agentUserMessageMeasureCandidate(it.Text) {
				uKey := agentchat.ItemKey(it)
				if !sv.Disclosures.UserMsgMeasured[uKey] && (it.ID == "" || !sv.Disclosures.UserMsgMeasured[it.ID]) {
					return false
				}
			}
		}
		if !agentRenderItemSettled(seg.CompactionItem) ||
			!agentRenderItemSettled(seg.NotificationItem) ||
			!agentRenderItemSettled(seg.AnswerItem) {
			return false
		}
		for _, it := range seg.TraceItems {
			if !agentRenderItemSettled(it) {
				return false
			}
		}
	}
	return true
}

func agentAdvanceCollapsedTurnBookkeeping(sv *SessionView, turn []AgentTurnSegment, seenTraceKeys map[string]int, segIdx *int, seenAnswered map[string]bool) {
	for _, seg := range turn {
		curIdx := *segIdx
		*segIdx = curIdx + 1
		if seg.UserItem != nil || seg.CompactionItem != nil || seg.NotificationItem != nil {
			continue
		}
		_ = agentAllocateTraceKey(seg, curIdx, seenTraceKeys)
		for _, it := range seg.TraceItems {
			if it != nil && it.Kind == agentproto.TurnItemKindAnsweredInput {
				markAnsweredInputItemSeen(seenAnswered, it)
			}
		}
		if sv != nil && len(sv.Disclosures.AnsweredUserInputs) > 0 {
			for id, rec := range sv.Disclosures.AnsweredUserInputs {
				if seenAnswered[id] {
					continue
				}
				if rec.TurnID == seg.TurnID {
					seenAnswered[id] = true
				}
			}
		}
	}
}
