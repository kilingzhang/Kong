package chat

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	"kong/internal/labelmotion"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// liveHistory is the group of what the agent did so far, beneath the line that
// says what it does now.
const liveHistory = ":ephemeral"

// nowTone is the color of the words that say what the agent does now.
func (l look) nowTone() s.Color {
	return l.P.Text.Alpha(kit.MapBoolFloat(l.T.Dark, 0.90, 0.88))
}

// nowWords say what the agent does now.
func (l look) nowWords(key string, text func() string, tone func() s.Color) {
	still := kit.MotionContextDisabled()
	ui.Row().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		labelmotion.RenderMorphLabel(key, text, l.traceFont(tracePlain), func() labelmotion.Style {
			st := kit.AgentShimmerStyle(l.T.Dark, l.P, tone(), true, still)
			st.Color, st.Weight = tone(), kit.WeightMedium
			return st
		}).Style(s.Shrink(1))
	})
}

// working says that the agent works, where there is no more to say about it.
func (t trace) working() {
	label := live.Just(t.Tx.AgentWorkingLive())
	row := ui.Row().Style(s.MinWidth(0), s.MinHeight(kit.TraceRowSize(traceRowHigh)), s.Gap(4))
	if t.prefs.Developer.ExpandDetailedSteps || t.Sv.Disclosures.ExpandedThoughts[t.Key] {
		tone := live.Just(kit.AgentTraceLabelColor(t.T.Dark, t.P, false))
		row.Style(s.MaxWidth(s.Percent(100)), s.PaddingY(3)).Children(func() {
			t.traceLoader(tracePlain)
			t.traceWords("trace-live-label-"+t.Key, tracePlain, label, tone, live.Just(true)).Style(s.Shrink(1))
		})
		return
	}
	row.Style(s.Padding(2, 6, 2, 4), s.Margin(0, -6, 0, -4)).Children(func() {
		t.traceLoader(traceLive)
		t.nowWords("trace-live-label-"+t.Key, label, live.Just(t.nowTone()))
	})
}

// runningNow is what a trace shows while the agent works.
type runningNow struct {
	focusedTraceData
	Thought agentLiveThoughtSpan
	// ShowsThought says that the thought stands beneath the line, rather than
	// among what the agent did.
	ShowsThought bool
	History      []*AgentRenderItem
}

func (now runningNow) steps() int { return now.workStats.toolCount + now.totalSubagents }

// ticks reports whether the line has a time that goes on.
func (now runningNow) ticks() bool {
	return len(now.foldedText) > 0 || now.activeTool != nil || now.workStats.activeCompaction != nil || now.Thought.running || len(now.activeSubagents) > 0
}

func (t trace) runningNow(groups []AgentTimelineGroup) runningNow {
	now := runningNow{focusedTraceData: t.collectFocusedTraceData(groups), Thought: latestLiveThoughtSpan(t.Seg().TraceItems)}
	now.ShowsThought = thoughtsSay(now.Thought.items) && t.group(t.thoughtKey(now.Thought)).Override >= 0
	now.History = traceItemsExcept(now.chronological, func(it *AgentRenderItem) bool {
		switch it.Kind {
		case "thought":
			return now.ShowsThought && holdsItem(now.Thought.items, agentchat.ItemKey(it))
		case "subagent":
			return now.activeSubKeys[agentchat.ItemKey(it)]
		}
		return false
	})
	return now
}

func (t trace) thoughtKey(of agentLiveThoughtSpan) string { return t.Key + ":think:" + of.key }

// focused says what the agent is at, with what it thinks and its helpers beneath,
// and keeps the rest of what it did behind that line.
func (t trace) focused(groups func() []AgentTimelineGroup) {
	now := live.Memo(func() runningNow { return t.runningNow(groups()) })
	history := t.group(t.Key + liveHistory)
	open := live.Of(func() bool { return history.Override > 0 && len(now().History) > 0 })
	clock := ticks(live.Of(func() bool { return now().ticks() }))
	live.Sync(func() {
		// The latest thought opens by itself, though it lies among the rest of
		// what the agent did while it is folded.
		if thought := now().Thought; t.Pv.Reveal.waitsFor(thought.items) {
			t.group(t.thoughtKey(thought)).Override = 1
		} else if t.Pv.Reveal.waitsFor(now().History) {
			history.Override = 1
		}
		t.noteRunTime(ui.Current().Now())
	})
	rows := traceSteps{chatPane: t.chatPane, Trace: t.Key}
	rows.groups(func() []AgentTimelineGroup { return now().leadingScheduler }, 0)
	live.Show(func() bool { return len(now().foldedText) > 0 }, func() {
		t.updates(func() []AgentTimelineGroup { return now().foldedText })
	})
	rows.groups(func() []AgentTimelineGroup { return now().inlineText }, 0)
	rows.groups(func() []AgentTimelineGroup { return now().trailingScheduler }, 0)
	t.nowLine(now, open, clock)
	live.From(func() string {
		if now().ShowsThought {
			return now().Thought.key
		}
		return ""
	}, func(key string) {
		if key != "" {
			t.liveThought(t.Key+":think:"+key, func() agentLiveThoughtSpan { return now().Thought })
		}
	})
	t.activeHelpers("active", func() []*AgentRenderItem { return now().activeSubagents })
	t.historyDrawer(now, open)
}

// historyDrawer is what the agent did so far, and while that is closed what of it
// shows all the same.
func (t trace) historyDrawer(now func() runningNow, open func() bool) {
	primary, _, _ := kit.PixelAccents(t.T.Dark, t.P)
	rail := t.Tones.Rail
	// Closed, it has no height but the gap before it.
	slot := ui.Column().Style(s.MinWidth(0), s.MarginTop(-traceGap))
	var moves func() bool
	slot.Children(func() {
		moves = kit.Reveal("history", kit.MotionContextDisabled(), open, func() {
			ui.Column().Style(s.MinWidth(0), s.Padding(2+traceGap, 0, 6, 24), s.Gap(2)).Draw(func(pt *ui.Painter, r ui.Rect) {
				if r.H > 6+traceGap {
					pt.FillGradient(ui.Rect{X: r.X + 9.5, Y: r.Y + 3 + traceGap, W: 1, H: r.H - 3 - traceGap}, ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
						{Color: primary.Alpha(0.34), At: 0}, {Color: rail.Alpha(0.70), At: 0.92}, {Color: rail.Alpha(0.15), At: 1},
					}}, 0)
				}
			}).Children(func() {
				t.earlier()
				steps := traceSteps{chatPane: t.chatPane, Trace: t.Key, Set: traceRail, Open: live.Just(false), Auto: live.Just("")}
				steps.list(func() []*AgentRenderItem { return now().History }, 2)
			})
		})
	})
	live.Show(func() bool { return !open() && !moves() }, func() {
		t.background(t.Key+liveHistory+":bg", func() []*AgentRenderItem { return now().bgRunning }, traceLive)
		t.stepsOf(func() []*AgentRenderItem { return now().deliverables })
	})
}

// updates is what the agent said on the way, behind a count. It has no clock: the
// line below has the only one that runs.
func (t trace) updates(said func() []AgentTimelineGroup) {
	key := t.Key + ":updates"
	gs := t.group(key)
	open := live.Of(func() bool { return gs.Override > 0 })
	live.Sync(func() {
		for _, g := range said() {
			if t.Pv.Reveal.waitsFor(g.Items) {
				gs.Override = 1
			}
		}
	})
	ui.Column().Style(s.MinWidth(0)).Children(func() {
		foldLine{
			chatPane: t.chatPane, Key: "work-label-" + key, Open: open, Turn: gs.turn,
			Label: live.Of(func() string { return t.Tx.AgentUpdatesCount(len(said())) }),
		}.render()
		t.traceBody("body", open, func() { traceSteps{chatPane: t.chatPane, Trace: t.Key}.groups(said, 2) })
	})
}

// runTime is how long the agent works on this stretch of the turn.
func (t trace) runTime(now time.Time) int64 {
	seg := t.Seg()
	since := t.group(t.Key+":turn-clock").clock(t.Key, func() time.Time {
		if seg.UserItem != nil && seg.UserItem.SentAtMs > 0 {
			return time.UnixMilli(seg.UserItem.SentAtMs)
		}
		// Work after a steer or an answer counts from that point, as it will
		// once it settles (agentSettledTraceMs).
		if restart := agentTurnRestartBeforeMs(t.Sv, seg.TurnID, now.UnixMilli()); restart > 0 {
			return time.UnixMilli(restart)
		}
		if began := t.Sv.Disclosures.TurnStartedAtMs[seg.TurnID]; seg.TurnID != "" && began > 0 {
			return time.UnixMilli(began)
		}
		for _, it := range seg.TraceItems {
			if it == nil {
				continue
			}
			if at := beganAt(it); !at.IsZero() {
				return at
			}
		}
		if sess := t.Sess(); sess.HasActiveWork() && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			return time.UnixMilli(*sess.TurnStartedAt)
		}
		return now
	})
	return max(0, now.Sub(since).Milliseconds(), t.Sum().TraceDurMs)
}

// noteRunTime keeps how long the work took so far, for once it is over.
func (t trace) noteRunTime(now time.Time) {
	ms, turn, d := t.runTime(now), t.Seg().TurnID, &t.Sv.Disclosures
	if ms <= 0 {
		return
	}
	if d.TraceLiveElapsedMs == nil {
		d.TraceLiveElapsedMs = map[string]int64{}
	}
	d.TraceLiveElapsedMs[t.Key] = max(ms, d.TraceLiveElapsedMs[t.Key])
	// Only work timed from the turn's start says how long the turn has run.
	if turn != "" && agentTurnRestartBeforeMs(t.Sv, turn, now.UnixMilli()) == 0 {
		d.TraceLiveElapsedMs["turn:"+turn] = max(ms, d.TraceLiveElapsedMs["turn:"+turn])
	}
}

// does says what the agent is at.
func (t trace) does(now runningNow) string {
	switch {
	case now.activeTool != nil:
		if label := AgentToolStepLabel(t.Tx, t.Root, now.activeTool); strings.TrimSpace(label) != "" {
			return label
		}
	case now.workStats.activeCompaction != nil:
		return formatAgentCompactionNoticeText(t.Tx, now.workStats.activeCompaction)
	case now.Thought.running:
		return t.Tx.AgentThinkingNow()
	}
	return t.Tx.AgentWorkingLive()
}

// did counts what the agent did so far.
func (t trace) did(now runningNow) string {
	steps, packed := now.steps(), now.workStats.compactionCount
	switch {
	case steps >= 2, steps == 1 && (now.settledSubagents > 0 || packed > 0):
		return t.Tx.AgentTraceExecutedSteps(steps)
	case packed > 0:
		return t.Tx.AgentTraceCompactions(packed)
	}
	return ""
}

// nowLine is the line that says what the agent is at, and opens what it did.
func (t trace) nowLine(now func() runningNow, open func() bool, clock func() time.Time) {
	history := t.group(t.Key + liveHistory)
	can := live.Of(func() bool { return len(now().History) > 0 })
	does, did := live.Of(func() string { return t.does(now()) }), live.Of(func() string { return t.did(now()) })
	row := t.traceLine(traceLive, func() string {
		if did := did(); did != "" {
			return does() + " · " + did
		}
		return does()
	}).Style(s.MinHeight(kit.TraceRowSize(traceRowHigh))).Expanded(open)
	lit := t.lit(row, can)
	kit.ApplyHoverColorTransition(row)
	kit.ApplyTouchPressScale(row, 0.99, kit.MotionContextDisabled())
	row.Children(func() {
		t.traceLoader(traceLive)
		t.nowWords("work-label-"+t.Key+liveHistory, does, func() s.Color {
			if lit() {
				return t.P.Text
			}
			return t.nowTone()
		})
		ui.Row().Style(s.NoShrink(true), s.Gap(6)).Children(func() {
			tone := func() s.Color { return kit.AgentTraceMetaColor(t.T.Dark, t.P, lit()) }
			ms := live.Of(func() int64 {
				if now := now(); now.activeTool == nil && now.workStats.activeCompaction == nil && now.Thought.running && now.steps() == 0 {
					return history.thinksFor(clock(), now.Thought.activeID, now.Thought.items)
				}
				return t.runTime(clock())
			})
			live.Show(func() bool { return ms() >= 1000 }, func() {
				ui.Text(func() string { return FormatAgentWorkDuration(ms()) }).Style(s.FontSize(t.Host.ScaledDocFont(kit.FontLabel)),
					s.TextColor(tone), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
			})
			live.Show(can, func() {
				live.Show(func() bool { return did() != "" }, func() { t.stepsChip(did, lit, open) }, func() {
					kit.RenderAgentTraceCompactChevron(open, tone)
				})
			})
		})
	})
	row.OnClick(func() {
		if !can() {
			return
		}
		kit.PlayTouchHapticSelection()
		opens := !open()
		if opens {
			// What opens stands beneath the line, so that goes up with it.
			t.Pv.liftRow(row)
		} else {
			t.Pv.holdPlace()
		}
		history.turn(opens)
	})
}

// stepsChip counts the steps at the end of the line.
func (t trace) stepsChip(did func() string, lit, open func() bool) {
	dark, text := t.T.Dark, t.P.Text
	primary, _, _ := kit.PixelAccents(dark, t.P)
	on := func() bool { return lit() || open() }
	tone := func() s.Color {
		if on() {
			return text.Alpha(0.88)
		}
		return text.Alpha(kit.MapBoolFloat(dark, 0.58, 0.56))
	}
	ui.Row().Style(
		s.Padding(2, 6, 2, 8), s.Radius(99), s.Gap(2), s.NoShrink(true), s.BorderWidth(0.5),
		s.Background(text.Alpha(kit.MapBoolFloat(dark, 0.065, 0.045))), s.BorderColor(text.Alpha(kit.MapBoolFloat(dark, 0.10, 0.08))),
		s.When(on, s.Background(primary.Alpha(kit.MapBoolFloat(dark, 0.15, 0.10))), s.BorderColor(primary.Alpha(kit.MapBoolFloat(dark, 0.38, 0.30))),
			kit.CrystalRim(dark, false, t.P, 0.35), s.BorderWidth(0.5)),
	).Children(func() {
		ui.Text(did).Style(s.FontSize(t.Host.ScaledDocFont(kit.FontLabel)), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.FontFeatures("tnum"), s.SingleLine(true))
		kit.RenderAgentTraceCompactChevron(open, tone)
	})
}

// liveThought is what the agent thinks, a few lines high, in the order it comes.
func (t trace) liveThought(key string, span func() agentLiveThoughtSpan) {
	gs := t.group(key)
	th := thoughtFold{chatPane: t.chatPane, Key: key, Items: live.Of(func() []*AgentRenderItem { return span().items }), Runs: live.Of(func() bool { return span().running })}
	th.pulls(live.Just(true))
	box := ui.Column().Style(s.MinWidth(0), s.PaddingLeft(24))
	t.thoughtRail(box, th.Runs)
	box.Children(func() {
		ui.Box().Style(s.MinWidth(0)).Children(func() {
			at := th.scroller(2, func() float32 {
				if gs.Override > 0 {
					return agentThoughtExpandedMaxHeight
				}
				return agentLiveThoughtCompactMaxHeight
			}, live.Just(true))
			if t.Host.Material() == 0 && t.Host.IsDesktopPlatform() {
				return // behind glass there is no color to fade into
			}
			canvas := t.P.Canvas
			edge := func(shows func() bool, side s.Attr, angle float32) {
				ui.Show(shows, func() {
					ui.Box().Style(s.Position(s.Absolute), side, s.Left(0), s.Right(0), s.Height(10)).IgnoreInput(true).AccessHidden(true).Draw(func(pt *ui.Painter, r ui.Rect) {
						pt.FillGradient(r, ui.LinearGradient{Angle: angle, Stops: []ui.GradientStop{
							{Color: canvas.Alpha(kit.MapBoolFloat(canvas.A == 255, 0.92, 0.70)), At: 0}, {Color: canvas.Alpha(0), At: 1},
						}}, 0)
					})
				})
			}
			edge(func() bool { return at.Y() > 1 }, s.Top(0), 180)
			edge(func() bool { return at.MaxY()-at.Y() > 1 }, s.Bottom(0), 0)
		})
	})
}

// thoughtRail stands beside what the agent thinks. A light runs down along it
// while it does.
func (t trace) thoughtRail(box ui.Element, runs func() bool) {
	_, secondary, tertiary := kit.PixelAccents(t.T.Dark, t.P)
	still, hidden, over := kit.MotionContextDisabled(), ui.Current().WindowHidden(), box.Hovering()
	top, middle, bottom := float32(0.42), float32(0.24), float32(0.06)
	overTop, overMiddle, overBottom := float32(0.64), float32(0.40), float32(0.16)
	if t.T.Dark {
		top, middle, bottom = 0.52, 0.30, 0.08
		overTop, overMiddle, overBottom = 0.74, 0.46, 0.18
	}
	ui.Watch(func() [3]bool { return [3]bool{over.Get(), runs(), hidden.Get()} }, func(_, _ [3]bool) { box.Repaint() })
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		if r.H <= 10 {
			return
		}
		a, b, c := top, middle, bottom
		if over.Peek() {
			a, b, c = overTop, overMiddle, overBottom
		}
		y, high := r.Y+4, r.H-8
		pt.FillGradient(ui.Rect{X: r.X + 9.5, Y: y, W: 1, H: high}, ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: secondary.Alpha(a), At: 0}, {Color: tertiary.Alpha(b), At: 0.55}, {Color: tertiary.Alpha(c), At: 1},
		}}, 0)
		if still || high < 10 || !runs() || hidden.Peek() {
			return
		}
		const round = 2200
		phase := float32(pt.Now().UnixMilli()%round) / round
		light := float32(math.Sin(float64(phase) * math.Pi))
		at := y + phase*max(0, high-6)
		pt.Fill(ui.Rect{X: r.X + 9.5, Y: at, W: 1, H: 6}, tertiary.Alpha(0.75*light), 0)
		kit.DrawHD2DGlow(pt, r.X+10, at+3, 4.5, tertiary, 0.22*light)
		pt.AnimationFrameRate(kit.MotionFrameRate)
	})
}
