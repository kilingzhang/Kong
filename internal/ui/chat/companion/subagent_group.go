package companion

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// subagentMixPart says how many helpers are in one state, in its colour, or
// where that has none in the row's own.
type subagentMixPart struct {
	text string
	tone s.Color
}

type subagentGroupStats struct {
	waiting, failed int
	active          bool
	// from and to are when the first helper began and the last one ended.
	from, to int64
	count    string
	mix      []subagentMixPart
}

func (st subagentGroupStats) label() string {
	parts := []string{st.count}
	for _, part := range st.mix {
		parts = append(parts, part.text)
	}
	return strings.Join(parts, " · ")
}

func (ctrl *Controller) collectSubagentGroupStats(args SubagentGroupArgs) subagentGroupStats {
	p, tx := args.Palette, args.Tx
	var st subagentGroupStats
	var working, done, stopped int
	items := args.Items()
	for _, it := range items {
		meta, sess := ctrl.SubagentMetaForItem(it)
		status := SubagentEffectiveStatus(it, meta, sess)
		switch status {
		case agentproto.SubagentStatusSpawning, agentproto.SubagentStatusRunning:
			working++
		case agentproto.SubagentStatusWaiting:
			st.waiting++
		case agentproto.SubagentStatusFailed:
			st.failed++
		case agentproto.SubagentStatusInterrupted:
			stopped++
		default:
			done++
		}
		from, to, _, _ := SubagentTiming(0, it, meta, sess, status)
		if from > 0 && (st.from == 0 || from < st.from) {
			st.from = from
		}
		st.to = max(st.to, to)
	}
	st.active = working+st.waiting > 0
	add := func(n int, text func(string) string, tone s.Color) {
		if n > 0 {
			st.mix = append(st.mix, subagentMixPart{text(strconv.Itoa(n)), tone})
		}
	}
	add(working, tx.AgentSubagentMixWorking, p.Accent)
	add(st.waiting, tx.AgentSubagentMixWaiting, p.Warning)
	add(done, tx.AgentSubagentMixDone, s.Color{})
	add(st.failed, tx.AgentSubagentMixFailed, p.Danger)
	add(stopped, tx.AgentSubagentMixStopped, s.Color{})
	st.count = tx.AgentSubagentsCount(strconv.Itoa(len(items)))
	if args.RunningSummaryOnly {
		st.count = tx.AgentSubagentsRunningCount(len(items))
	}
	return st
}

// groupElapsed tells how long the helpers of a group have worked, from the start
// of the first, by a clock that runs only while one does.
func (ctrl *Controller) groupElapsed(st func() subagentGroupStats) func() string {
	hidden := ui.Current().WindowHidden()
	now := live.Every(time.Second, func() bool { return st().active && !hidden.Get() })
	return live.Of(func() string {
		st := st()
		to := st.to
		if st.active {
			to = now().UnixMilli()
		}
		if st.from <= 0 || to <= st.from {
			return ctrl.host.FormatWorkDuration(0)
		}
		return ctrl.host.FormatWorkDuration(to - st.from)
	})
}

// renderSubagentGroupHeader draws the row that says how the helpers of a group
// go, and opens and closes their rows.
func (ctrl *Controller) renderSubagentGroupHeader(args SubagentGroupArgs, st func() subagentGroupStats, groupKey string, expanded func() bool) {
	t, p := args.Theme, args.Palette
	base := kit.FontReading
	if args.RunningSummaryOnly {
		base = kit.FontBody
	}
	rowFont := live.Of(func() float32 { return ctrl.host.ScaledDocFont(base) })
	disableMotion := kit.MotionContextDisabled()
	elapsed := ctrl.groupElapsed(st)
	ui.Row().Key("subagent-grp-hdr-wrap-"+groupKey).Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		padL, marginL, marginR := float32(6), float32(-6), float32(0)
		if args.GutterMode == 1 {
			padL, marginL, marginR = 4, -4, -6
		} else if args.GutterMode == 2 || args.TwoColumn {
			marginR = -6
		}
		hdr := ui.ButtonBase().Key("subagent-grp-hdr-"+groupKey).
			Style(s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(26)), s.Padding(2, 6, 2, padL), s.Margin(0, marginR, 0, marginL), s.Radius(7), s.Gap(4), s.Align(s.Center), s.Justify(s.Start),
				s.Hover(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
			Label(live.Of(func() string {
				if args.RunningSummaryOnly {
					return st().count
				}
				return st().label()
			})).
			OnClick(func() {
				_, flip := ctrl.host.ToggleSubagentGroupExpanded(args.SessionID, args.SessionView(), groupKey, args.ForceOpen)
				if flip != nil {
					flip()
				}
			})
		if args.TwoColumn {
			hdr.Style(s.Width(s.Fill))
		} else {
			hdr.Style(s.MaxWidth(s.Percent(100)), s.Shrink(1))
		}
		over, down := kit.Over(hdr), kit.Down(hdr)
		touched := live.Of(func() bool { return over() || down() })
		labelCol := live.Of(func() s.Color {
			switch {
			case !args.RunningSummaryOnly:
				return ctrl.host.TraceLabelColor(t.Dark, p, touched())
			case touched():
				return p.Text.Alpha(0.84)
			}
			return p.Text.Alpha(0.60)
		})
		metaCol := live.Of(func() s.Color { return ctrl.host.TraceMetaColor(t.Dark, p, touched()) })
		hdr.Children(func() {
			ctrl.renderSubagentGroupMark(args, st, rowFont, disableMotion)
			count := live.Of(func() string { return st().count })
			line := s.Of(s.FontFeatures("tnum"), s.SingleLine(true))
			if args.RunningSummaryOnly {
				ui.Text(count).Style(s.FontSize(rowFont), s.TextColor(labelCol), line, s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
				ui.Row().Style(s.NoShrink(true), s.Gap(3), s.Align(s.Center)).Children(func() {
					live.Show(func() bool { return elapsed() != "" }, func() {
						ui.Text(elapsed).Style(s.FontSize(live.Of(func() float32 { return kit.Smaller(rowFont()) })), s.TextColor(metaCol), line, s.NoShrink(true))
					})
					kit.RenderAgentTraceCompactChevron(expanded, metaCol)
				})
				return
			}
			ui.Text(count).Style(s.FontSize(rowFont), s.TextColor(labelCol), line, s.NoShrink(true))
			live.Show(func() bool { return len(st().mix) > 0 }, func() {
				ui.Spans(live.Of(func() []ui.Span {
					mix := st().mix
					meta := s.Of(s.FontSize(rowFont()), s.TextColor(metaCol()))
					spans := make([]ui.Span, 0, len(mix)*2)
					for i, part := range mix {
						look := s.Of(s.FontSize(rowFont()), s.TextColor(part.tone), s.FontFeatures("tnum"))
						if part.tone.A == 0 {
							look = s.Of(meta, s.FontFeatures("tnum"))
						}
						dot := " · "
						if i == 0 {
							dot = "· "
						}
						spans = append(spans, ui.Span{Text: dot, Style: meta}, ui.Span{Text: part.text, Style: look})
					}
					return spans
				})).Style(s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			})
			live.Show(func() bool { return elapsed() != "" && st().active }, func() {
				ui.Text(elapsed).Style(s.FontSize(rowFont), s.TextColor(metaCol), line, s.NoShrink(true))
			})
			ctrl.host.RenderTraceChevron(expanded, metaCol)
		})
	})
}

// renderSubagentGroupMark draws the mark before a group's row that says how its
// helpers go.
func (ctrl *Controller) renderSubagentGroupMark(args SubagentGroupArgs, st func() subagentGroupStats, rowFont func() float32, disableMotion bool) {
	t, p, tones := args.Theme, args.Palette, args.Tones
	_, secondary, tertiary := kit.PixelAccents(t.Dark, p)
	white := s.RGB(255, 255, 255)
	type mark struct{ active, failed, waiting bool }
	live.From(func() mark {
		st := st()
		return mark{st.active, st.failed > 0, st.waiting > 0}
	}, func(now mark) {
		switch {
		case args.GutterMode == 1:
			ui.Box().Style(s.Width(20), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				switch {
				case now.failed:
					kit.RenderPixelStateDot(6, p.Danger, p.Danger.Mix(p.Warning, 0.25), false, disableMotion)
				case now.waiting:
					kit.RenderPixelStateDot(6, p.Warning, p.Warning.Mix(white, 0.30), now.active, disableMotion)
				case now.active:
					kit.RenderPixelStateDot(6, secondary.Mix(tertiary, 0.45), tertiary.Mix(white, 0.30), true, disableMotion)
				default:
					ui.Box().Style(s.Width(3), s.Height(3), s.Background(tones.Tertiary.Alpha(0.45)))
				}
			})
		case now.active:
			ctrl.host.RenderTimelineLoader(ctrl.blockSessionID(args.BlockID), live.Read(rowFont), t.Dark, p, disableMotion)
		case now.failed || now.waiting:
			col := p.Warning
			if now.failed {
				col = p.Danger
			}
			ctrl.host.TraceStatusGutter().Children(func() {
				kit.RenderPixelStateDot(6, col, col.Mix(white, 0.25), now.waiting && !now.failed, disableMotion)
			})
		}
	})
}

// blockSessionID is the chat a pane shows.
func (ctrl *Controller) blockSessionID(blockID string) string {
	return live.Read(func() string {
		blk, _ := ctrl.host.BlockByID(blockID)
		return blk.SessionID
	})
}

// RenderSubagentGroup draws either a single subagent row or a collapsible group of subagent rows.
func (ctrl *Controller) RenderSubagentGroup(args SubagentGroupArgs) {
	row := func(item func() *RenderItem, gutter uint8) {
		ctrl.RenderSubagentRow(SubagentRowArgs{
			Theme: args.Theme, Palette: args.Palette, Tones: args.Tones, Tx: args.Tx, BlockID: args.BlockID, Item: item,
			TwoColumn: args.TwoColumn, GutterMode: gutter, HoverStop: args.HoverStop, ShowRoleTag: args.ShowRoleTag,
		})
	}
	live.View(func() {
		switch live.Read(func() int { return min(2, len(args.Items())) }) {
		case 0:
			return
		case 1:
			row(live.Of(func() *RenderItem {
				if items := args.Items(); len(items) > 0 {
					return items[0]
				}
				return nil
			}), args.GutterMode)
			return
		}
		st := live.Memo(func() subagentGroupStats { return ctrl.collectSubagentGroupStats(args) })
		groupKey := args.TraceKey + ":subgrp:" + args.GroupKey
		expanded := live.Of(func() bool {
			open, _ := ctrl.host.ToggleSubagentGroupExpanded(args.SessionID, args.SessionView(), groupKey, args.ForceOpen)
			return open
		})
		ui.Column().Key("subagent-grp-col-"+groupKey).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(5)).Children(func() {
			ctrl.renderSubagentGroupHeader(args, st, groupKey, expanded)
			open := kit.Progress(expanded)
			live.Show(func() bool { return expanded() || open.Get() > 0.005 }, func() {
				ctrl.renderSubagentGroupBody(args, st, groupKey, open, row)
			})
		})
	})
}

func (ctrl *Controller) renderSubagentGroupBody(args SubagentGroupArgs, st func() subagentGroupStats, groupKey string, open *ui.Animated, row func(item func() *RenderItem, gutter uint8)) {
	padL, railX := float32(16), float32(5)
	if args.GutterMode == 1 {
		padL, railX = 24, 9.5
	}
	rail := args.Tones.Rail
	body := ui.Column().Key("subagent-grp-body-"+groupKey).
		Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(3, 0, 4, padL), s.Gap(2), s.Overflow(s.Clip), s.Dynamic(func() s.Attr {
			at := max(0, min(1, open.Get()))
			if at >= 0.999 {
				return s.Of()
			}
			return s.Of(s.Opacity(at), s.MaxHeight(max(1, 560*at)))
		})).
		IgnoreInput(func() bool { return open.Get() < 0.5 })
	body.Draw(func(pt *ui.Painter, r ui.Rect) {
		if r.H > 6 {
			pt.FillGradient(ui.Rect{X: r.X + railX, Y: r.Y + 3, W: 1, H: r.H - 6}, ui.LinearGradient{
				Angle: 180,
				Stops: []ui.GradientStop{
					{Color: rail.Alpha(0.15), At: 0},
					{Color: rail.Alpha(0.70), At: 0.12},
					{Color: rail.Alpha(0.70), At: 0.88},
					{Color: rail.Alpha(0.15), At: 1},
				},
			}, 0)
		}
	})
	body.Children(func() {
		live.From(func() uint8 {
			switch {
			case args.GutterMode == 1:
				return 2
			case args.GutterMode == 0 && !args.TwoColumn && st().active:
				return 3
			}
			return args.GutterMode
		}, func(gutter uint8) {
			live.Each(args.Items, func(it *RenderItem) string { return firstNonEmptyString(it.ItemKey, it.ID) }, func(_ string, item func() *RenderItem) {
				row(item, gutter)
			})
		})
	})
}
