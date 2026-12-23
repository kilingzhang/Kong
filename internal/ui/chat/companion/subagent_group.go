package companion

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

type subagentMixPart struct {
	text    string
	tone    ui.Color
	useMeta bool
}

type subagentGroupStats struct {
	workingCount int
	waitingCount int
	doneCount    int
	failedCount  int
	stoppedCount int
	anyActive    bool
	wallLabel    string
	countLabel   string
	mixLabel     string
	mixParts     []subagentMixPart
}

func (ctrl *Controller) collectSubagentGroupStats(c *ui.Context, args SubagentGroupArgs) subagentGroupStats {
	p, tx := args.Palette, args.Tx
	nowMs := c.Now().UnixMilli()
	var st subagentGroupStats
	var minStart, maxEnd int64
	for _, it := range args.Items {
		meta, sess := ctrl.SubagentMetaForItem(it)
		status := SubagentEffectiveStatus(it, meta, sess)
		switch status {
		case agentproto.SubagentStatusSpawning, agentproto.SubagentStatusRunning:
			st.workingCount++
			st.anyActive = true
		case agentproto.SubagentStatusWaiting:
			st.waitingCount++
			st.anyActive = true
		case agentproto.SubagentStatusFailed:
			st.failedCount++
		case agentproto.SubagentStatusInterrupted:
			st.stoppedCount++
		default:
			st.doneCount++
		}
		startMs, endMs, _, _ := SubagentTiming(nowMs, it, meta, sess, status)
		if startMs > 0 && (minStart == 0 || startMs < minStart) {
			minStart = startMs
		}
		if endMs > maxEnd {
			maxEnd = endMs
		}
	}
	if st.anyActive && !c.WindowHidden() {
		c.After(time.Second)
	}
	wallEnd := maxEnd
	if st.anyActive {
		wallEnd = nowMs
	}
	var wallMs int64
	if minStart > 0 && wallEnd > minStart {
		wallMs = wallEnd - minStart
	}
	st.wallLabel = ctrl.host.FormatWorkDuration(wallMs)
	var mix []string
	addMix := func(text string, tone ui.Color, useMeta bool) {
		mix = append(mix, text)
		st.mixParts = append(st.mixParts, subagentMixPart{text: text, tone: tone, useMeta: useMeta})
	}
	if st.workingCount > 0 {
		addMix(tx.AgentSubagentMixWorking(strconv.Itoa(st.workingCount)), p.Accent, false)
	}
	if st.waitingCount > 0 {
		addMix(tx.AgentSubagentMixWaiting(strconv.Itoa(st.waitingCount)), p.Warning, false)
	}
	if st.doneCount > 0 {
		addMix(tx.AgentSubagentMixDone(strconv.Itoa(st.doneCount)), ui.Color{}, true)
	}
	if st.failedCount > 0 {
		addMix(tx.AgentSubagentMixFailed(strconv.Itoa(st.failedCount)), p.Danger, false)
	}
	if st.stoppedCount > 0 {
		addMix(tx.AgentSubagentMixStopped(strconv.Itoa(st.stoppedCount)), ui.Color{}, true)
	}
	st.mixLabel = strings.Join(mix, " · ")
	st.countLabel = tx.AgentSubagentsCount(strconv.Itoa(len(args.Items)))
	if args.RunningSummaryOnly {
		st.countLabel = tx.AgentSubagentsRunningCount(len(args.Items))
	}
	return st
}

type subagentGroupHeaderOpts struct {
	args          SubagentGroupArgs
	st            subagentGroupStats
	groupKey      string
	blkSessionID  string
	prog          float32
	disableMotion bool
	flip          func()
}

func (ctrl *Controller) renderSubagentGroupHeader(c *ui.Context, o subagentGroupHeaderOpts) {
	args, st, groupKey, blkSessionID, prog, disableMotion, flip :=
		o.args, o.st, o.groupKey, o.blkSessionID, o.prog, o.disableMotion, o.flip
	t, p, tones := args.Theme, args.Palette, args.Tones
	rowFont := ctrl.host.ScaledDocFont(kit.FontReading)
	minHeight := kit.WorkspaceControlSize(c, 26)
	if args.RunningSummaryOnly {
		rowFont = max(12.0, ctrl.host.ScaledDocFont(12.5))
	}
	_, secondary, tertiary := kit.PixelAccents(t.Dark, p)
	ui.Row(c.Key("subagent-grp-hdr-wrap-" + groupKey)).FillWidth().MinWidth(0).Children(func() {
		padL, padR, marginL, marginR := float32(6), float32(6), float32(-6), float32(0)
		if args.GutterMode == 1 {
			padL, padR, marginL, marginR = 4, 6, -4, -6
		} else if args.GutterMode == 2 || args.TwoColumn {
			padL, padR, marginL, marginR = 6, 6, -6, -6
		}
		hdrLabel := st.countLabel + " · " + st.mixLabel
		if args.RunningSummaryOnly {
			hdrLabel = st.countLabel
		}
		hdr := ui.ButtonBase(c.Key("subagent-grp-hdr-"+groupKey)).MinWidth(0).
			MinHeight(minHeight).Padding(2, padR, 2, padL).Margin(0, marginR, 0, marginL).Radius(7).Gap(4).
			AlignItems(ui.Center).Justify(ui.Start).Label(hdrLabel)
		if args.TwoColumn {
			hdr.FillWidth()
		} else {
			hdr.MaxWidthPercent(100).Shrink(1)
		}
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		activeRow := hdr.Hovered() || hdr.Pressed()
		labelCol := ctrl.host.TraceLabelColor(t.Dark, p, activeRow)
		if args.RunningSummaryOnly {
			labelCol = p.Text.Alpha(0.60)
			if activeRow {
				labelCol = p.Text.Alpha(0.84)
			}
		}
		metaCol := ctrl.host.TraceMetaColor(t.Dark, p, activeRow)
		hdr.Children(func() {
			switch {
			case args.GutterMode == 1:
				ui.Box(c).Width(20).Height(18).Center().Shrink(0).Children(func() {
					switch {
					case st.failedCount > 0:
						kit.RenderPixelStateDot(c, 6, p.Danger, p.Danger.Mix(p.Warning, 0.25), false, disableMotion)
					case st.waitingCount > 0:
						kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.RGB(255, 255, 255), 0.30), st.anyActive, disableMotion)
					case st.anyActive:
						kit.RenderPixelStateDot(c, 6, secondary.Mix(tertiary, 0.45), tertiary.Mix(ui.RGB(255, 255, 255), 0.30), true, disableMotion)
					default:
						ui.Box(c).Size(3, 3).Background(tones.Tertiary.Alpha(0.45))
					}
				})
			case st.anyActive:
				ctrl.host.RenderTimelineLoader(c, blkSessionID, rowFont, t.Dark, p, disableMotion)
			case st.failedCount > 0 || st.waitingCount > 0:
				dotColor := p.Warning
				if st.failedCount > 0 {
					dotColor = p.Danger
				}
				ctrl.host.TraceStatusGutter(c).Children(func() {
					kit.RenderPixelStateDot(c, 6, dotColor, dotColor.Mix(ui.RGB(255, 255, 255), 0.25), st.waitingCount > 0 && st.failedCount == 0, disableMotion)
				})
			}
			if args.RunningSummaryOnly {
				ui.Text(c, st.countLabel).FontSize(rowFont).TextColor(labelCol).
					FontFeatures("tnum").SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				ui.Row(c).Shrink(0).Gap(3).AlignItems(ui.Center).Children(func() {
					if st.wallLabel != "" {
						ui.Text(c, st.wallLabel).FontSize(max(11.0, rowFont-1)).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
					}
					kit.RenderAgentTraceCompactChevron(c, prog*90, metaCol)
				})
				return
			}
			ui.Text(c, st.countLabel).FontSize(rowFont).TextColor(labelCol).FontFeatures("tnum").SingleLine().Shrink(0)
			if len(st.mixParts) > 0 {
				spans := make([]ui.Span, 0, len(st.mixParts)*2)
				for _, part := range st.mixParts {
					partCol := part.tone
					if part.useMeta {
						partCol = metaCol
					}
					spans = append(spans,
						ui.Span{Text: "· ", Size: rowFont, Color: metaCol},
						ui.Span{Text: part.text + " ", Size: rowFont, Color: partCol, Features: "tnum"},
					)
				}
				spans[len(spans)-1].Text = st.mixParts[len(st.mixParts)-1].text
				ui.RichText(c, spans...).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
			if st.wallLabel != "" && st.anyActive {
				ui.Text(c, st.wallLabel).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
			}
			ctrl.host.RenderTraceChevron(c, prog*90, metaCol)
		})
		hdr.OnClick(func() {
			if flip != nil {
				flip()
			}
			c.Services().Invalidate()
		})
	})
}

// RenderSubagentGroup draws either a single subagent row or a collapsible group of subagent rows.
func (ctrl *Controller) RenderSubagentGroup(c *ui.Context, args SubagentGroupArgs) {
	if ctrl == nil || len(args.Items) == 0 {
		return
	}
	t, p, tones, tx, blockID, traceKey := args.Theme, args.Palette, args.Tones, args.Tx, args.BlockID, args.TraceKey
	if len(args.Items) == 1 {
		ctrl.RenderSubagentRow(c, SubagentRowArgs{
			Theme: t, Palette: p, Tones: tones, Tx: tx, BlockID: blockID, Item: args.Items[0],
			TwoColumn: args.TwoColumn, GutterMode: args.GutterMode, HoverStop: args.HoverStop, ShowRoleTag: args.ShowRoleTag,
		})
		return
	}
	st := ctrl.collectSubagentGroupStats(c, args)
	groupKey := traceKey + ":subgrp:" + args.GroupKey
	expanded, flip := ctrl.host.ToggleSubagentGroupExpanded(args.SessionID, args.SessionView, groupKey, args.ForceOpen)
	col := ui.Column(c.Key("subagent-grp-col-" + groupKey)).FillWidth().MinWidth(0).Gap(5)
	prog := ctrl.host.AgentProgress(col, "subgrp-open-"+groupKey, expanded, c)
	if (expanded && prog < 0.999) || (!expanded && prog > 0.005) {
		ctrl.host.SetDisclosureAnimating(blockID)
	}
	var blkSessionID string
	if blk, ok := ctrl.host.BlockByID(blockID); ok {
		blkSessionID = blk.SessionID
	}
	disableMotion := ctrl.host.MotionDisabled(c)
	col.Children(func() {
		ctrl.renderSubagentGroupHeader(c, subagentGroupHeaderOpts{
			args: args, st: st, groupKey: groupKey, blkSessionID: blkSessionID,
			prog: prog, disableMotion: disableMotion, flip: flip,
		})
		if expanded || prog > 0.005 {
			bodyPadL, childGutter := float32(16), args.GutterMode
			railX := float32(5.0)
			if args.GutterMode == 1 {
				bodyPadL, childGutter, railX = 24, 2, 9.5
			} else if args.GutterMode == 0 && !args.TwoColumn && st.anyActive {
				childGutter = 3
			}
			body := ui.Column(c.Key("subagent-grp-body-"+groupKey)).FillWidth().MinWidth(0).
				Padding(3, 0, 4, bodyPadL).Gap(2).Clip().
				Opacity(max(0, min(1, prog))).IgnoreInput(!expanded)
			body.Draw(func(pt *ui.Painter, r ui.Rect) {
				if r.H > 6 {
					pt.FillGradient(ui.Rect{X: r.X + railX, Y: r.Y + 3, W: 1.0, H: r.H - 6}, ui.LinearGradient{
						Angle: 180,
						Stops: []ui.GradientStop{
							{Color: tones.Rail.Alpha(0.15), At: 0},
							{Color: tones.Rail.Alpha(0.70), At: 0.12},
							{Color: tones.Rail.Alpha(0.70), At: 0.88},
							{Color: tones.Rail.Alpha(0.15), At: 1},
						},
					}, 0)
				}
			})
			if prog < 0.999 {
				body.MaxHeight(max(1, 560*prog))
			}
			body.Children(func() {
				for _, item := range args.Items {
					ctrl.RenderSubagentRow(c, SubagentRowArgs{
						Theme: t, Palette: p, Tones: tones, Tx: tx, BlockID: blockID, Item: item,
						TwoColumn: args.TwoColumn, GutterMode: childGutter, HoverStop: args.HoverStop, ShowRoleTag: args.ShowRoleTag,
					})
				}
			})
		}
	})
}
