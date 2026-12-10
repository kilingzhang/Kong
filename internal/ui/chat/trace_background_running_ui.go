package chat

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/labelmotion"
	"kong/internal/ui/kit"
)

// renderAgentBackgroundRunningSection keeps one running background command
// visible as its own step, but folds several of them into one compact summary.
// The individual rows, including their stop controls, stay available when the
// summary is expanded.
func (a *Controller) renderAgentBackgroundRunningSection(
	c *ui.Context, tc AgentTimelineTraceCtx, mdOpts *markdown.Options, items []*AgentRenderItem, stateKey string, focusedGutter bool,
) {
	if len(items) == 0 {
		return
	}
	t, p, tones, tx := tc.T, tc.P, tc.Tones, tc.Tx
	pv, blockID, sv := tc.Pv, tc.BlockID, tc.Sv
	if len(items) == 1 {
		a.RenderAgentTraceToolStep(c, AgentTraceToolStepArgs{
			T: t, P: p, Tones: tones, Tx: tx, traceMdOpts: mdOpts,
			Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: tc.ProjectRoot,
			Item: items[0], showStepTimer: true, focusedGutter: focusedGutter,
		})
		return
	}

	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(13.5)
	minHeight := kit.WorkspaceControlSize(c, 26)
	padY, padL, padR, marginL, marginR := float32(3), float32(6), float32(8), float32(-6), float32(0)
	if focusedGutter {
		traceFont = max(12.0, a.Host.ScaledDocFont(12.5))
		minHeight = kit.WorkspaceControlSize(c, 24)
		padY, padL, padR, marginL, marginR = 2, 4, 6, -4, -6
	}
	gs := sv.TimelineGroupState(stateKey)
	if agentRevealPendingTargets(pv, items) {
		gs.Override = 1
	}
	expanded := AgentResolveGroupExpanded(gs, false)
	label := tx.AgentBackgroundTasksRunning(len(items))
	ui.Column(c.Key("timeline-bg-running-" + stateKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var rowProg float32
		ui.Row(c.Key("timeline-row-wrap-" + stateKey)).FillWidth().MinWidth(0).Children(func() {
			row := ui.ButtonBase(c.Key("timeline-row-"+stateKey)).MaxWidthPercent(100).MinHeight(minHeight).
				Padding(padY, padR, padY, padL).Margin(0, marginR, 0, marginL).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(label)
			TrackAgentDisclosureAnchor(pv, "bg-running:"+stateKey, row)
			rowProg = a.Host.AgentProgress(row, "timeline-expand-"+stateKey, expanded, c)
			if pv != nil && ((expanded && rowProg < 0.999) || (!expanded && rowProg > 0.005)) {
				pv.ScrollAnchor.DisclosureAnimating = true
			}
			if row.Pressed() {
				row.Background(p.Pressed)
			} else if kit.TouchHover(c, row) {
				row.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, row, 0.985, disableMotion)
			row.Children(func() {
				primary, _, tertiary := kit.PixelAccents(t.Dark, p)
				if focusedGutter {
					ui.Box(c).Width(20).Height(18).Center().Shrink(0).Children(func() {
						kit.RenderPixelStateDot(c, 6, primary, tertiary, true, disableMotion)
					})
				} else {
					AgentTraceStatusGutter(c).Children(func() {
						kit.RenderPixelStateDot(c, 6, primary, tertiary, true, disableMotion)
					})
				}
				activeRow := kit.TouchHover(c, row) || row.Pressed()
				color := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				if focusedGutter {
					color = p.Text.Alpha(0.60)
					if activeRow {
						color = p.Text.Alpha(0.84)
					}
				}
				metaCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
				labelmotion.RenderMorphLabel(c, "bg-running-label-"+stateKey, label, traceFont, color,
					kit.AgentShimmerStyle(t.Dark, p, color, false, disableMotion)).Shrink(1)
				if focusedGutter {
					kit.RenderAgentTraceCompactChevron(c, rowProg*90, metaCol)
				} else {
					kit.RenderAgentTraceChevron(c, rowProg*90, metaCol)
				}
			})
			row.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				next := !expanded
				ArmAgentDisclosureAnchor(pv, "bg-running:"+stateKey, row, disableMotion)
				if pv != nil && pv.Scroll.MaxY > 2 {
					pv.Creating.PinnedBottom = false
				}
				if next {
					gs.Override = 1
					sv.Disclosures.DisclosureExpandSeq++
				} else {
					gs.Override = -1
					if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
						pv.ScrollAnchor.HoldScrollFrames = 2
					}
				}
			})
		})
		if expanded || rowProg > 0.005 {
			a.renderAgentTimelineBody(c, tc, agentTimelineBodySpec{stateKey: stateKey, prog: rowProg, Expanded: expanded}, func() {
				for _, it := range items {
					a.RenderAgentTraceToolStep(c, AgentTraceToolStepArgs{
						T: t, P: p, Tones: tones, Tx: tx, traceMdOpts: mdOpts,
						Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: tc.ProjectRoot,
						Item: it, showStepTimer: true,
					})
				}
			})
		}
	})
}
