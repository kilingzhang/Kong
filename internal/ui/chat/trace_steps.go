package chat

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	approvalsui "kong/internal/ui/chat/approvals"
	companionui "kong/internal/ui/chat/companion"
	toolcards "kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// traceSteps draws what an agent did, a row each.
type traceSteps struct {
	chatPane
	// Trace names the trace they are in.
	Trace string
	Set   traceSet
	// Open has every thought and every group of tools open.
	Open func() bool
	// Auto is the thought that is open while nobody closed it, by its key.
	Auto func() string
	// Flat puts the tools of a group into the list around it.
	Flat bool
	// gap is between the rows, where they have a list of their own.
	gap float32
}

// workStep is a row among the steps: one thing the agent did, or the thoughts
// that follow each other.
type workStep struct {
	Items   []*AgentRenderItem
	Running bool
	Ms      int64
}

func (w workStep) key() string { return agentchat.ItemKey(w.Items[0]) }

// workSteps are the rows of items.
func workSteps(items []*AgentRenderItem) []workStep {
	steps := make([]workStep, 0, len(items))
	for i := 0; i < len(items); {
		it, end := items[i], i+1
		if it == nil {
			i = end
			continue
		}
		step := workStep{}
		if it.Kind == "thought" {
			for end < len(items) && items[end] != nil && items[end].Kind == "thought" {
				end++
			}
			for _, thought := range items[i:end] {
				step.Running = step.Running || agentTurnItemRunning(thought)
				step.Ms += max(0, thought.DurationMs)
			}
			// Work that is done by now came after the thought.
			for _, later := range items[end:] {
				if later != nil && !agentTurnItemRunning(later) {
					step.Running = false
					break
				}
			}
		}
		step.Items = items[i:end:end]
		steps = append(steps, step)
		i = end
	}
	return steps
}

// list draws the steps, gap apart. Only those near what shows are made.
func (t traceSteps) list(items func() []*AgentRenderItem, gap float32) {
	steps := live.Of(func() []workStep { return workSteps(items()) })
	list := kit.NearRows(steps, workStep.key, kit.TraceRowSize(traceRowHigh), gap, func(_ string, step func() workStep) { t.work(step) })
	listsSteps(t.Pv, list, steps, workStep.key)
}

func (t traceSteps) work(step func() workStep) {
	item := live.Which(func() *AgentRenderItem { return step().Items[0] })
	if item.Kind != "thought" {
		t.step(item, t.Set)
		return
	}
	t.thoughts(agentchat.ItemKey(item), func() []*AgentRenderItem { return step().Items }, func() bool { return step().Running },
		func() int64 { return step().Ms })
}

func (t traceSteps) thoughts(key string, items func() []*AgentRenderItem, runs func() bool, ms func() int64) {
	thoughtFold{
		chatPane: t.chatPane, Key: t.Trace + ":think:" + key, Items: live.Of(items), Runs: live.Of(runs), Ms: ms,
		Opens: func() bool { return t.Open() || t.Auto() == key }, Short: func() bool { return !t.Open() },
	}.render()
}

// groupName tells a group of steps from the others in a trace.
type groupName struct {
	Kind AgentTimelineGroupKind
	Key  string
}

func nameOf(g AgentTimelineGroup) groupName { return groupName{g.Kind, g.Key} }

// groups draws groups of steps: gap apart in a list of their own, or as rows of
// the column around them while gap is 0.
func (t traceSteps) groups(groups func() []AgentTimelineGroup, gap float32) {
	live.Else(&t.Open, false)
	live.Else(&t.Auto, "")
	t.gap = gap
	if gap <= 0 {
		live.Each(groups, nameOf, t.group)
		return
	}
	listsSteps(t.Pv, kit.NearRows(groups, nameOf, kit.TraceRowSize(traceRowHigh), gap, t.group), groups, nameOf)
}

func (t traceSteps) group(name groupName, group func() AgentTimelineGroup) {
	items := live.Of(func() []*AgentRenderItem { return group().Items })
	first := func() *AgentRenderItem {
		return live.Which(func() *AgentRenderItem {
			if all := items(); len(all) > 0 {
				return all[0]
			}
			return nil
		})
	}
	switch name.Kind {
	case AgentTimelineText:
		if item := first(); item != nil {
			t.note(item)
		}
	case AgentTimelineThinking:
		t.thoughts(name.Key, items, func() bool { return group().Running }, func() int64 { return group().DurationMs })
	case agentTimelineSubagents:
		if t.Flat && t.Set == traceRail {
			live.Each(items, agentchat.ItemKey, func(_ string, item func() *AgentRenderItem) {
				if it := live.Which(item); it != nil {
					t.helperStep(it, traceRail)
				}
			})
			return
		}
		t.helpers(t.Trace, name.Key, items, t.Open, t.Set)
	case AgentTimelineSchedulerEvent:
		item := first()
		switch {
		case item == nil:
		case item.Kind == agentproto.TurnItemKindSessionProposal:
			t.sessionProposal(item)
		default:
			t.schedulerEvent(item)
		}
	case agentTimelineAnsweredInput:
		if item := first(); item != nil {
			t.answeredInput(item, name.Key)
		}
	case AgentTimelineTools:
		t.tools(name.Key, group)
	}
}

// helpers are the helpers that work at the same time, folded.
func (cp chatPane) helpers(trace, key string, items func() []*AgentRenderItem, open func() bool, set traceSet) {
	rail := set == traceRail
	live.From(open, func(open bool) {
		cp.Host.Companion().RenderSubagentGroup(companionui.SubagentGroupArgs{
			Theme: cp.T, Palette: cp.P, Tones: cp.Tones, Tx: cp.Tx, BlockID: cp.Blk.ID, SessionID: cp.sid(),
			SessionView: func() any { return cp.Sv }, TraceKey: trace, GroupKey: key,
			Items:     live.Of(func() []*companionui.RenderItem { return ToCompanionRenderItems(items()) }),
			ForceOpen: open, TwoColumn: rail, HoverStop: rail, ShowRoleTag: rail,
		})
	})
}

func (cp chatPane) schedulerEvent(item *AgentRenderItem) {
	at := cp.place()
	cp.Host.ToolCards().RenderSchedulerEventCard(toolcards.SchedulerEventCardArgs{
		P: cp.P, Tones: cp.Tones, Tx: cp.Tx, Session: cp.cardsOf(item), BlockID: cp.Blk.ID, ProjectRoot: cp.Root,
		ProseMdOpts: cp.answerMarkdown(at), PreviewMdOpts: cp.excerptMarkdown(at),
		Item: live.Of(func() toolcards.Item { return ToToolCardItem(item) }),
	})
}

// answeredInput is what the agent asked and the user answered.
func (cp chatPane) answeredInput(item *AgentRenderItem, key string) {
	live.Show(func() bool { return item.AnsweredInput != nil }, func() {
		cp.Host.Approvals().RenderAnsweredInputCard(approvalsui.AnsweredInputCardOpts{
			Palette: cp.P, Tones: cp.Tones, Tx: cp.Tx, BlockID: cp.Blk.ID,
			ID: live.Read(func() string {
				if rec := item.AnsweredInput; rec != nil && rec.ID != "" {
					return rec.ID
				}
				return kit.FirstNonEmptyString(strings.TrimPrefix(item.ID, "answered-input:"), key)
			}),
			Record: live.Of(func() AgentAnsweredUserInput {
				rec := item.AnsweredInput
				if rec == nil {
					return AgentAnsweredUserInput{}
				}
				said := AgentAnsweredUserInput{
					SessionID: cp.sid(), Questions: rec.Questions, Answers: rec.Answers, ExtensionOverlays: rec.ExtensionOverlays,
					TurnID: kit.FirstNonEmptyString(rec.TurnID, item.TurnID), ItemID: rec.ItemID,
				}
				if len(said.ExtensionOverlays) == 0 {
					said.ExtensionOverlays = item.ExtensionOverlays
				}
				if rec.AtMs > 0 {
					said.At = time.UnixMilli(rec.AtMs)
				}
				return said
			}),
		})
	})
}

// note is what the agent says between two steps.
func (cp chatPane) note(item *AgentRenderItem) {
	text := live.Of(func() string { return strings.TrimSpace(item.Text) })
	short := live.Of(func() bool { return item.DetailMeta.DetailTruncated })
	live.Show(func() bool { return text() != "" || short() }, func() {
		col := ui.Column().Style(s.MinWidth(0), s.PaddingBottom(4))
		col.Children(func() {
			trans := cp.Host.Translation()
			at := cp.place()
			at.Item = item.ID
			live.Show(func() bool { return text() != "" }, func() {
				reply := trans.RenderReply(translationui.ReplyOpts{
					P: cp.P, Secondary: cp.Tones.Secondary, Tertiary: cp.Tones.Tertiary, Text: text,
					Streaming: live.Of(func() bool { return agentTurnItemRunning(item) }),
					Reading: func() translationui.Reading {
						return trans.ItemReading(cp.TranslationSnapshotForBlock(cp.Blk.ID, item))
					},
					MdOpts: cp.noteMarkdown(at), Trace: true, Written: cp.Written,
				})
				cp.quotable(item, reply.Element)
			})
			live.Show(short, func() {
				ui.Column().Style(s.MinWidth(0), s.PaddingTop(4)).Children(func() { cp.itemPullStatus(item) })
			})
			cp.itemTranslation(item, 0, col, live.Just(true))
		})
	})
}

// toolsNow is what the line over the tools of a group says.
type toolsNow struct {
	Label  string
	Steps  int
	Failed string // how its steps failed, empty for one that did not
	Shines bool
	// Thinks says that the line is about a thought, and Ms how long the tool
	// goes on that it is about instead.
	Thinks bool
	Ms     int64
}

// tools are the tools an agent used between two things it said.
func (t traceSteps) tools(key string, group func() AgentTimelineGroup) {
	items := live.Of(func() []*AgentRenderItem { return group().Items })
	type shape uint8
	const (
		alone shape = iota // one step
		rows               // steps without a line over them
		folded
	)
	live.From(func() shape {
		now := group()
		if len(now.Items) == 1 {
			return alone
		}
		if st := inspectAgentWorkGroup(now.Items); t.Flat || st.toolCount == 1 && st.compactionCount == 0 && !now.Running {
			return rows
		}
		return folded
	}, func(as shape) {
		switch as {
		case alone:
			if item := live.Which(func() *AgentRenderItem { return items()[0] }); item != nil {
				t.step(item, tracePlain)
			}
		case rows:
			if t.gap > 0 {
				t.list(items, t.gap)
				return
			}
			live.Each(live.Of(func() []workStep { return workSteps(items()) }), workStep.key, func(_ string, step func() workStep) { t.work(step) })
		default:
			t.toolsFold(t.Trace+":tools:"+key, group)
		}
	})
}

func (t traceSteps) toolsFold(key string, group func() AgentTimelineGroup) {
	gs, disclosures := t.chatPane.group(key), &t.Sv.Disclosures
	items := live.Of(func() []*AgentRenderItem { return group().Items })
	stats := live.Of(func() agentWorkGroupStats { return inspectAgentWorkGroup(items()) })
	runs := live.Of(func() bool { return group().Running })
	clock := ticks(runs)
	now := live.Memo(func() toolsNow { return t.toolsSay(gs, key, items(), stats(), runs(), clock()) })
	open := live.Of(func() bool {
		return AgentResolveGroupExpanded(gs, t.Open() || t.anyStepOpen(items()))
	})
	live.Sync(func() {
		if t.Pv.Reveal.waitsFor(items()) {
			gs.Override = 1
		}
		if ms := now().Ms; ms > disclosures.TraceLiveElapsedMs[t.Trace] {
			if disclosures.TraceLiveElapsedMs == nil {
				disclosures.TraceLiveElapsedMs = map[string]int64{}
			}
			disclosures.TraceLiveElapsedMs[t.Trace] = ms
		}
	})
	closedOn := func(what func(toolsNow) bool) func() bool { return func() bool { return !open() && what(now()) } }
	failed := closedOn(func(now toolsNow) bool { return now.Failed != "" && !now.Thinks })
	ui.Column().Style(s.MinWidth(0)).Children(func() {
		foldLine{
			chatPane: t.chatPane, Key: "work-label-" + key, Open: open, Turn: gs.turn,
			Label: func() string { return now().Label }, Shines: func() bool { return now().Shines },
			Says: func() string {
				if now := now(); now.Steps >= 2 {
					return now.Label + " " + t.Tx.AgentTraceSteps(now.Steps)
				}
				return now().Label
			},
			Before: func() {
				live.Show(failed, func() { t.failedDot(tracePlain) })
				live.Show(closedOn(func(now toolsNow) bool { return now.Shines }), func() { t.traceLoader(tracePlain) })
			},
			After: func(tone func() s.Color) {
				t.traceTime(tracePlain, func() int64 { return now().Ms }, tone)
				live.Show(failed, func() {
					traceBadge(live.Read(func() string { return now().Failed }), t.P.DangerContainer, t.P.DangerOnContainer)
				})
				live.Show(closedOn(func(now toolsNow) bool { return !now.Thinks }), func() {
					if tool := live.Which(func() *AgentRenderItem { return stats().activeTool }); tool != nil {
						t.approval(tool)
					}
				})
			},
		}.render()
		moves := t.traceBody("body", open, func() {
			body := t
			body.Set = tracePlain
			body.list(items, 2)
		})
		live.Show(func() bool { return !open() && !moves() }, func() {
			t.background(key+":bg", func() []*AgentRenderItem { return agentBackgroundRunningItems(items()) }, tracePlain)
			t.stepsOf(func() []*AgentRenderItem { return agentGroupCollapsedDeliverableItems(items()) })
		})
	})
}

// toolsSay is what the line over items says: what the agent does now, or what it
// did.
func (t traceSteps) toolsSay(gs *AgentTimelineGroupState, key string, items []*AgentRenderItem, st agentWorkGroupStats, runs bool, clock time.Time) toolsNow {
	now := toolsNow{Label: AgentToolGroupSummary(t.Tx, t.Root, items), Steps: st.toolCount}
	if st.hasFailed {
		now.Failed = t.Tx.AgentToolFailed()
		if st.failedCount == 1 && st.failedExitCode != nil {
			now.Failed = t.Tx.AgentToolExitCode(strconv.Itoa(int(*st.failedExitCode)))
		}
	}
	if !runs {
		return now
	}
	switch thought := st.runningTailThought; {
	case st.activeTool != nil:
		if label := AgentToolStepLabel(t.Tx, t.Root, st.activeTool); strings.TrimSpace(label) != "" {
			now.Label = label
		}
		now.Shines, now.Ms = true, gs.worksFor(clock, key, items)
	case st.activeCompaction != nil:
		now.Label, now.Shines = formatAgentCompactionNoticeText(t.Tx, st.activeCompaction), true
	case thought != nil:
		now.Shines = true
		// What the agent did stays for the first second of a thought.
		if ms := gs.thinksFor(clock, agentchat.ItemKey(thought), []*AgentRenderItem{thought}); ms >= 1000 || st.toolCount == 0 {
			now.Label, now.Thinks = t.thinkingFor(ms), true
		}
	}
	return now
}

func (l look) thinkingFor(ms int64) string {
	if ms < 1000 {
		return l.Tx.AgentThinkingBare()
	}
	return l.Tx.AgentThinkingFor(FormatAgentWorkDuration(ms))
}

func (cp chatPane) anyStepOpen(items []*AgentRenderItem) bool {
	for _, item := range items {
		if item != nil && cp.Sv.isToolExpanded(item) {
			return true
		}
	}
	return false
}

// stepsOf draws items one under the other, as rows of the column around them.
func (cp chatPane) stepsOf(items func() []*AgentRenderItem) {
	live.Each(items, agentchat.ItemKey, func(_ string, item func() *AgentRenderItem) { cp.step(live.Which(item), tracePlain) })
}

// background are the commands that run beside what the agent does. Several of them
// are one line, which opens.
func (cp chatPane) background(key string, items func() []*AgentRenderItem, set traceSet) {
	items = live.Memo(items)
	live.From(func() int { return min(2, len(items())) }, func(n int) {
		switch n {
		case 0:
		case 1:
			cp.step(live.Which(func() *AgentRenderItem { return items()[0] }), set)
		default:
			gs := cp.group(key)
			live.Sync(func() {
				if cp.Pv.Reveal.waitsFor(items()) {
					gs.Override = 1
				}
			})
			open := live.Of(func() bool { return gs.Override > 0 })
			ui.Column().Style(s.MinWidth(0)).Children(func() {
				foldLine{
					chatPane: cp, Key: "bg-running-label-" + key, Set: set, Open: open, Turn: gs.turn,
					Label:  live.Of(func() string { return cp.Tx.AgentBackgroundTasksRunning(len(items())) }),
					Before: func() { cp.busyDot(set) },
				}.render()
				cp.traceBody("body", open, func() {
					ui.Column().Style(s.MinWidth(0), s.Gap(2)).Children(func() { cp.stepsOf(items) })
				})
			})
		}
	})
}

// turn opens or closes a group, as the user wants it from then on.
func (gs *AgentTimelineGroupState) turn(open bool) {
	gs.Override = -1
	if open {
		gs.Override = 1
	}
}
