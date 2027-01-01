package chat

import (
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

// trace is what an agent does on the way to an answer. While it works, the trace
// says what it is at, and afterwards it is a line that opens what it did.
type trace struct {
	chatPane
	// Key names the trace in its session.
	Key string
	Seg func() AgentTurnSegment
	Sum func() AgentTurnTraceSummary
	// NoReply says that the turn is over and has no answer.
	NoReply func() bool
}

// traceShape is how a trace shows.
type traceShape uint8

const (
	traceEmpty traceShape = iota
	// traceWaits is a turn that began, and did nothing yet.
	traceWaits
	// traceFocused says what the agent is at, and traceDetailed has every step.
	traceFocused
	traceDetailed
	// traceThought is a turn that only thought, traceRows one whose steps stand
	// in the chat as they are, and traceAlone one with a single step.
	traceThought
	traceRows
	traceAlone
	// traceWorked is the line that opens what the agent did.
	traceWorked
)

func (t trace) shape(groups []AgentTimelineGroup) traceShape {
	disclosures := &t.Sv.Disclosures
	all := disclosures.ExpandedThoughts[t.Key]
	switch {
	case t.Sum().AnyTraceRunning && len(groups) == 0:
		return traceWaits
	case t.Sum().AnyTraceRunning && (all || t.prefs.Developer.ExpandDetailedSteps):
		return traceDetailed
	case t.Sum().AnyTraceRunning:
		return traceFocused
	case len(groups) == 0:
		return traceEmpty
	case len(groups) == 1 && groups[0].Kind == AgentTimelineThinking:
		return traceThought
	}
	onlyText, onlyHelpers := true, true
	for _, g := range groups {
		if g.Kind == AgentTimelineSchedulerEvent || g.Kind == agentTimelineAnsweredInput {
			return traceRows
		}
		onlyText = onlyText && g.Kind == AgentTimelineText
		onlyHelpers = onlyHelpers && g.Kind == agentTimelineSubagents
	}
	switch {
	case onlyText:
		return traceRows
	case onlyHelpers, len(groups) == 1 && groups[0].Kind == AgentTimelineTools && len(groups[0].Items) == 1 && !disclosures.WorkedFor[t.Key] && !all:
		return traceAlone
	}
	return traceWorked
}

func (t trace) render() {
	groups := live.Memo(func() []AgentTimelineGroup { return t.Sv.cachedTimelineGroupsFor(t.Key, t.Seg()) })
	all := live.Of(func() bool { return t.Sv.Disclosures.ExpandedThoughts[t.Key] })
	shape := live.Of(func() traceShape { return t.shape(groups()) })
	still := kit.MotionContextDisabled()
	live.Sync(func() { t.keep(shape(), groups(), all(), still) })
	live.From(shape, func(shape traceShape) {
		if shape == traceEmpty {
			return
		}
		ui.Column().Style(s.MinWidth(0), s.Gap(traceGap)).Children(func() {
			steps := traceSteps{chatPane: t.chatPane, Trace: t.Key, Open: all}
			switch shape {
			case traceWaits:
				t.working()
			case traceFocused:
				t.focused(groups)
			case traceDetailed:
				t.earlier()
				steps.Flat = true
				steps.Auto = func() string { return latestLiveThoughtSpan(t.Seg().TraceItems).key }
				steps.groups(groups, traceGap)
				live.Show(func() bool {
					return !slices.ContainsFunc(groups(), func(g AgentTimelineGroup) bool { return g.Running })
				}, t.working)
			case traceThought:
				t.earlier()
				steps.Auto = func() string {
					if first := groups(); t.NoReply() && len(first) > 0 {
						return first[0].Key
					}
					return ""
				}
				steps.groups(func() []AgentTimelineGroup { return t.timed(groups()) }, 0)
				live.Show(t.NoReply, t.noReplyHint)
			case traceRows:
				t.earlier()
				steps.groups(groups, 0)
			case traceAlone:
				t.earlier()
				steps.Open = nil
				steps.groups(groups, 0)
				live.Show(func() bool { return t.NoReply() && !t.delivered() }, t.noReplyHint)
			default:
				t.worked(groups, all)
			}
		})
	})
}

// traceGap is between the parts of a trace.
const traceGap = 5

// earlier heads the first stretch of a turn's steps, which is where its earlier
// ones belong.
func (t trace) earlier() {
	if turn := live.Read(func() string { return t.Seg().TurnID }); turn == t.Key {
		t.earlierSteps(turn)
	}
}

// timed has the thought of a turn that did nothing else take as long as the turn,
// where its own time is not known.
func (t trace) timed(groups []AgentTimelineGroup) []AgentTimelineGroup {
	if len(groups) != 1 || groups[0].DurationMs > 0 {
		return groups
	}
	one := groups[0]
	one.DurationMs = t.Sum().TraceDurMs
	return []AgentTimelineGroup{one}
}

// delivered reports whether the turn made something that stands for an answer.
func (t trace) delivered() bool { return len(agentCollapsedDeliverableItems(t.Sv, t.Seg())) > 0 }

// keep notes what has to outlast the trace as it is drawn: that it ran, when it
// ended, and that what the user opened in it stays open.
func (t trace) keep(shape traceShape, groups []AgentTimelineGroup, all, still bool) {
	d, seg := &t.Sv.Disclosures, t.Seg()
	t.RecordAgentTraceRenderDiag(AgentTraceDiagArgs{
		SessionID: t.sid(), Sv: t.Sv, TraceKey: t.Key, Seg: seg, Groups: groups,
		WorkedExpanded: d.WorkedFor[t.Key] || all, Running: t.Sum().AnyTraceRunning, Sum: t.Sum(),
	})
	switch shape {
	case traceEmpty:
		return
	case traceWaits, traceFocused, traceDetailed:
		if d.TraceWasRunning == nil {
			d.TraceWasRunning = map[string]bool{}
		}
		d.TraceWasRunning[t.Key] = true
		delete(d.TraceCompletedAt, t.Key)
		return
	case traceWorked:
		if t.Pv.Reveal.waitsFor(seg.TraceItems) {
			t.openWorked(true)
		}
	}
	if !d.TraceWasRunning[t.Key] {
		return
	}
	d.TraceWasRunning[t.Key] = false
	if !d.TraceAutoInherited[t.Key] && !d.WorkedFor[t.Key] && t.openedLive(seg) {
		if d.TraceAutoInherited == nil {
			d.TraceAutoInherited = map[string]bool{}
		}
		d.TraceAutoInherited[t.Key] = true
		t.openWorked(true)
	}
	if !still {
		if d.TraceCompletedAt == nil {
			d.TraceCompletedAt = map[string]time.Time{}
		}
		d.TraceCompletedAt[t.Key] = ui.Current().Now()
	}
}

// openedLive reports whether the user opened something of the trace while the
// agent worked.
func (t trace) openedLive(seg AgentTurnSegment) bool {
	opened := func(key string) bool {
		gs := t.Sv.TimelineGroups[key]
		return gs != nil && gs.Override > 0
	}
	return opened(t.Key+liveHistory) || slices.ContainsFunc(seg.TraceItems, func(it *AgentRenderItem) bool {
		switch {
		case it == nil:
			return false
		case it.Kind == "thought":
			return opened(t.Key + ":think:" + agentchat.ItemKey(it))
		}
		return t.Sv.isToolExpanded(it)
	})
}

func (t trace) openWorked(open bool) {
	d := &t.Sv.Disclosures
	if d.WorkedFor == nil {
		d.WorkedFor = map[string]bool{}
	}
	d.WorkedFor[t.Key] = open
}

// workedFor is what stands beneath and beside the line of a turn that is over.
type workedFor struct {
	// Groups are what the line opens, and Reports the notes that stand beneath it
	// in full.
	Groups, Reports []AgentTimelineGroup
	// Helpers counts those the agent had, and Active are those that still work.
	Helpers int
	Active  []*AgentRenderItem
	Label   string
	// Packed and Failed are about compactions, and hooks that failed.
	Packed, Failed string
}

func (t trace) workedFor(groups []AgentTimelineGroup) workedFor {
	seg, sum, tx := t.Seg(), t.Sum(), t.Tx
	now := workedFor{Groups: groups}
	if !t.prefs.Developer.ExpandDetailedSteps {
		var rest []AgentTimelineGroup
		for _, g := range groups {
			if g.Kind == AgentTimelineText && len(g.Items) > 0 && AgentIsRichCommentary(g.Items[0].Text) {
				now.Reports = append(now.Reports, g)
			} else {
				rest = append(rest, g)
			}
		}
		if len(rest) > 0 {
			now.Groups = rest
		} else {
			now.Reports = nil
		}
	}
	now.Helpers, now.Active = t.collectWorkedSubagents(now.Groups)
	ms := sum.TraceDurMs
	if ms <= 0 {
		for _, g := range groups {
			ms += g.DurationMs
		}
	}
	ms = max(ms, t.Sv.Disclosures.TraceLiveElapsedMs[t.Key])
	switch answers := agentTurnItemRunning(seg.AnswerItem); {
	case answers || ms <= 0:
		now.Label = AgentToolGroupSummary(tx, t.Root, seg.TraceItems)
	case now.Helpers > 0:
		now.Label = tx.AgentWorkedForSubagents(FormatAgentWorkDuration(ms), now.Helpers)
	default:
		now.Label = tx.AgentWorkedFor(FormatAgentWorkDuration(ms))
	}
	if sum.CompactionCount > 0 {
		now.Packed = tx.AgentTraceCompactions(sum.CompactionCount)
	}
	if sum.FailedHookCount > 0 {
		now.Failed = tx.AgentTraceFailedHooks(sum.FailedHookCount)
	}
	return now
}

// says is the line in full.
func (t trace) says(now workedFor) string {
	said := now.Label
	if summary := strings.TrimSpace(strings.TrimPrefix(agentTraceSummaryLabel(t.Tx, t.Seg().TraceItems), "·")); summary != "" && summary != now.Label {
		said += " · " + summary
	}
	for _, more := range []string{now.Packed, now.Failed} {
		if more != "" {
			said += " " + more
		}
	}
	return said
}

// collectWorkedSubagents counts the helpers in groups, and lists those that still
// work.
func (a *Controller) collectWorkedSubagents(groups []AgentTimelineGroup) (total int, active []*AgentRenderItem) {
	for _, g := range groups {
		if g.Kind != agentTimelineSubagents {
			continue
		}
		for _, it := range g.Items {
			if it == nil {
				continue
			}
			total++
			if a.helperWorks(it) {
				active = append(active, it)
			}
		}
	}
	return total, active
}

func (a *Controller) helperWorks(it *AgentRenderItem) bool {
	if a.Host == nil || a.Host.Companion() == nil {
		return !it.Completed || agentproto.IsSubagentActiveStatus(it.Status)
	}
	helper := ToCompanionRenderItem(it)
	meta, sess := a.Host.Companion().SubagentMetaForItem(helper)
	return agentproto.IsSubagentActiveStatus(companionui.SubagentEffectiveStatus(helper, meta, sess))
}

// worked is the line that opens what the agent did.
func (t trace) worked(groups func() []AgentTimelineGroup, all func() bool) {
	now := live.Memo(func() workedFor { return t.workedFor(groups()) })
	open := live.Of(func() bool { return t.Sv.Disclosures.WorkedFor[t.Key] || all() })
	var moves func() bool
	ui.Column().Style(s.MinWidth(0)).Children(func() {
		t.workedLine(now, open)
		moves = kit.Reveal("worked", kit.MotionContextDisabled(), open, func() {
			rail := t.Tones.Rail
			ui.Column().Style(s.MinWidth(0), s.Padding(3, 0, 4, 24), s.Gap(2)).Draw(func(pt *ui.Painter, r ui.Rect) {
				if r.H > 6 {
					pt.FillGradient(ui.Rect{X: r.X + 9.5, Y: r.Y + 3, W: 1, H: r.H - 6}, ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
						{Color: rail.Alpha(0.15), At: 0}, {Color: rail.Alpha(0.72), At: 0.08}, {Color: rail.Alpha(0.72), At: 0.92}, {Color: rail.Alpha(0.15), At: 1},
					}}, 0)
				}
			}).Children(func() {
				t.earlier()
				traceSteps{chatPane: t.chatPane, Trace: t.Key, Set: traceRail, Open: all, Flat: true, Auto: func() string {
					if t.NoReply() {
						return lastThoughtKey(t.Seg().TraceItems)
					}
					return ""
				}}.groups(func() []AgentTimelineGroup { return now().Groups }, 2)
			})
		})
	})
	closed := func() bool { return !open() && !moves() }
	live.Show(closed, func() {
		t.activeHelpers("active-settled", func() []*AgentRenderItem { return now().Active })
		t.background(t.Key+":bg", func() []*AgentRenderItem { return agentBackgroundRunningItems(t.Seg().TraceItems) }, traceLive)
		t.stepsOf(func() []*AgentRenderItem { return agentCollapsedDeliverableItems(t.Sv, t.Seg()) })
	})
	traceSteps{chatPane: t.chatPane, Trace: t.Key}.groups(func() []AgentTimelineGroup { return now().Reports }, 0)
	live.Show(func() bool { return t.NoReply() && !t.delivered() }, func() {
		live.Show(closed, func() { t.lastSaid(func() []AgentTimelineGroup { return now().Reports }) })
		t.noReplyHint()
	})
}

// workedGlint is how long the line shines as the agent is done.
const workedGlint = 380 * time.Millisecond

func (t trace) workedLine(now func() workedFor, open func() bool) {
	glint := ui.NewAnimated(0, ui.Animation{})
	ui.Watch(live.Of(func() time.Time { return t.Sv.Disclosures.TraceCompletedAt[t.Key] }), func(at, _ time.Time) {
		if left := workedGlint - ui.Current().Now().Sub(at); !at.IsZero() && left > 0 {
			glint.Jump(float32(left) / float32(workedGlint))
			glint.Animate(0, ui.Animation{Duration: left, Ease: ui.Linear})
		}
	})
	primary, secondary, tertiary := kit.PixelAccents(t.T.Dark, t.P)
	beside := func(text func(workedFor) string, tone func() s.Color) {
		said := live.Of(func() string { return text(now()) })
		live.Show(func() bool { return said() != "" }, func() {
			ui.Text(said).Style(s.FontSize(t.traceFont(tracePlain)), s.TextColor(tone), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true), s.MarginLeft(-1))
		})
	}
	row := foldLine{
		chatPane: t.chatPane, Key: "worked-label-" + t.Key, Small: true, Open: open, Turn: t.openWorked,
		Label: func() string { return now().Label }, Says: func() string { return t.says(now()) },
		Tint: func(tone s.Color) s.Color { return tone.Mix(primary, glint.Get()*0.30) },
		After: func(tone func() s.Color) {
			beside(func(now workedFor) string { return now.Packed }, tone)
			beside(func(now workedFor) string { return now.Failed }, live.Just(t.P.Warning))
		},
	}.render()
	ui.Watch(glint.Get, func(_, _ float32) { row.Repaint() })
	row.Draw(func(pt *ui.Painter, r ui.Rect) {
		if left := glint.Peek(); left > 0.01 {
			paintWorkedForGlint(pt, r, left, primary, secondary, tertiary)
		}
	})
}

func paintWorkedForGlint(pt *ui.Painter, r ui.Rect, glintProg float32, primary, secondary, tertiary s.Color) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	u := 1 - glintProg
	sweepA := float32(math.Sin(float64(u) * math.Pi))
	kit.DrawHD2DGlow(pt, r.X+r.W*(0.08+0.84*u), r.Y+r.H*0.5, max(24, r.H*1.5), tertiary.Mix(primary, 0.40), sweepA*0.18)
	cx := float32(math.Round(float64(r.X + 4)))
	cy := float32(math.Round(float64(r.Y + r.H*0.5)))
	lit := glintProg * 0.90
	core := tertiary.Mix(s.RGB(255, 255, 255), 0.45).Alpha(lit)
	arm, tip := primary.Alpha(lit*0.85), secondary.Alpha(lit*0.50)
	pixel := func(dx, dy float32, tone s.Color) {
		pt.Fill(ui.Rect{X: cx + dx - 0.75, Y: cy + dy - 0.75, W: 1.5, H: 1.5}, tone, 0)
	}
	pixel(0, 0, core)
	for _, at := range []struct {
		far  float32
		tone s.Color
	}{{1.5, arm}, {3, tip}} {
		pixel(-at.far, 0, at.tone)
		pixel(at.far, 0, at.tone)
		pixel(0, -at.far, at.tone)
		pixel(0, at.far, at.tone)
	}
}

// activeHelpers are the helpers that work now: a line each, or one for all of
// them once there are many.
func (t trace) activeHelpers(key string, active func() []*AgentRenderItem) {
	active = live.Memo(active)
	live.From(func() int { return min(3, len(active())) }, func(n int) {
		if n < 3 {
			live.Each(active, agentchat.ItemKey, func(_ string, item func() *AgentRenderItem) {
				t.Host.Companion().RenderSubagentRow(companionui.SubagentRowArgs{
					Theme: t.T, Palette: t.P, Tones: t.Tones, Tx: t.Tx, BlockID: t.Blk.ID,
					Item:      live.Of(func() *companionui.RenderItem { return ToCompanionRenderItem(item()) }),
					TwoColumn: true, GutterMode: 1, HoverStop: true, ShowRoleTag: true, MetaInline: n == 1,
				})
			})
			return
		}
		t.Host.Companion().RenderSubagentGroup(companionui.SubagentGroupArgs{
			Theme: t.T, Palette: t.P, Tones: t.Tones, Tx: t.Tx, BlockID: t.Blk.ID, SessionID: t.sid(),
			SessionView: func() any { return t.Sv }, TraceKey: t.Key, GroupKey: key,
			Items:     live.Of(func() []*companionui.RenderItem { return ToCompanionRenderItems(active()) }),
			TwoColumn: true, GutterMode: 1, HoverStop: true, ShowRoleTag: true, RunningSummaryOnly: true,
		})
	})
}

// noReplyHint says that the turn ended without an answer.
func (t trace) noReplyHint() {
	if hint := strings.TrimSpace(t.Tx.AgentNoFinalReplyHint()); hint != "" {
		ui.Text(hint).Style(s.FontSize(t.Host.ScaledDocFont(kit.FontBody)), s.TextColor(kit.AgentTraceMetaColor(t.T.Dark, t.P, false)))
	}
}

// lastThoughtKey is the thought that items end with, before anything was said.
func lastThoughtKey(items []*AgentRenderItem) string {
	for _, it := range slices.Backward(items) {
		switch {
		case it == nil:
		case agentThoughtHasRenderableContent(it):
			return agentchat.ItemKey(it)
		case it.Kind == "commentary" || it.Kind == "assistant":
			return ""
		}
	}
	return ""
}

// lastSaidOf is the last thing among items that the agent thought or said and
// that reports does not have.
func lastSaidOf(items []*AgentRenderItem, reports []AgentTimelineGroup) *AgentRenderItem {
	for _, it := range slices.Backward(items) {
		if it == nil || slices.ContainsFunc(reports, func(g AgentTimelineGroup) bool { return holdsItem(g.Items, agentchat.ItemKey(it)) }) {
			continue
		}
		says := it.Kind == "commentary" || it.Kind == "assistant"
		if agentThoughtHasRenderableContent(it) || says && (strings.TrimSpace(it.Text) != "" || it.DetailMeta.DetailTruncated) {
			return it
		}
	}
	return nil
}

// lastSaid stands in for the answer of a turn that ended without one.
func (t trace) lastSaid(reports func() []AgentTimelineGroup) {
	live.View(func() {
		item := live.Which(func() *AgentRenderItem { return lastSaidOf(t.Seg().TraceItems, reports()) })
		if item == nil {
			return
		}
		live.Sync(func() {
			if d := &item.DetailMeta; d.DetailTruncated && !d.DetailLoading && !d.DetailError && t.sid() != "" {
				t.agentPullItemDetailDeferred(t.sid(), item.TurnID, item.ID)
			}
		})
		if item.Kind != "thought" {
			text := live.Of(func() string { return citation.ReadableLinks(strings.TrimSpace(item.Text)) })
			live.Show(func() bool { return text() != "" }, func() {
				t.quotable(item, workbench.ShowMarkdown(text, t.answerMarkdown(t.place())).Style(s.MinWidth(0)))
			})
			return
		}
		live.Show(func() bool { return agentThoughtItemBody(item) != "" }, func() {
			rail := t.Tones.Rail.Alpha(0.55)
			ui.Column().Style(s.MinWidth(0), s.Padding(2, 0, 2, 12)).Draw(func(pt *ui.Painter, r ui.Rect) {
				if r.H > 6 {
					pt.Fill(ui.Rect{X: r.X + 2, Y: r.Y + 3, W: 1.5, H: r.H - 6}, rail, 1)
				}
			}).Children(func() { t.quietText(live.Just([]*AgentRenderItem{item}), live.Just(false)) })
		})
	})
}
