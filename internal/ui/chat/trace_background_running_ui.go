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
	c *ui.Context, tc AgentTimelineTraceCtx, mdOpts *markdown.Options, items []*AgentRenderItem, stateKey string,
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
			Item: items[0], showStepTimer: true,
		})
		return
	}

	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(13.5)
	gs := sv.TimelineGroupState(stateKey)
	if agentRevealPendingTargets(pv, items) {
		gs.Override = 1
	}
	expanded := AgentResolveGroupExpanded(gs, false)
	label := tx.AgentBackgroundTasksRunning(len(items))
	ui.Column(c.Key("timeline-bg-running-" + stateKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var rowProg float32
		ui.Row(c.Key("timeline-row-wrap-" + stateKey)).FillWidth().MinWidth(0).Children(func() {
			row := ui.ButtonBase(c.Key("timeline-row-"+stateKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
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
				AgentTraceStatusGutter(c).Children(func() {
					ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent)
				})
				activeRow := kit.TouchHover(c, row) || row.Pressed()
				color := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				metaCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
				labelmotion.RenderMorphLabel(c, "bg-running-label-"+stateKey, label, traceFont, color,
					kit.AgentShimmerStyle(t.Dark, p, color, false, disableMotion)).Shrink(1)
				kit.RenderAgentTraceChevron(c, rowProg*90, metaCol)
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
