package companion

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func (ctrl *Controller) renderSubagentRowFields(
	c *ui.Context, args SubagentRowArgs, v subagentRowView, rowFont float32, labelCol, metaCol ui.Color,
) {
	p, tones := args.Palette, args.Tones
	renderEnvBadge := func() {
		badge := ui.Box(c).Padding(1, 5).Radius(99).
			Background(p.Accent.Alpha(0.10)).Border(0.5, p.Accent.Alpha(0.24)).Shrink(0)
		badge.Children(func() {
			ui.Text(c, v.envLabel).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
		})
	}
	if args.TwoColumn {
		titleRow := ui.Row(c).MinWidth(0).Gap(6).AlignItems(ui.Center)
		if args.MetaInline {
			titleRow.Shrink(1)
		} else {
			titleRow.Grow(1)
		}
		titleRow.Children(func() {
			if md, ok := ctrl.renderAgentName(c, args.BlockID, v.title, labelCol, rowFont); ok {
				md.Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, v.title).FontSize(rowFont).TextColor(labelCol).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
			if args.ShowRoleTag && v.roleTag != "" {
				pillBg := p.Text.Alpha(0.045)
				pillBorder := p.Text.Alpha(0.08)
				pillFg := p.Text.Alpha(0.50)
				if args.Theme != nil && args.Theme.Dark {
					pillBg = p.Text.Alpha(0.065)
					pillBorder = p.Text.Alpha(0.10)
					pillFg = p.Text.Alpha(0.54)
				}
				ui.Box(c).Padding(1.5, 6).Radius(99).Background(pillBg).Border(0.5, pillBorder).Shrink(0).Children(func() {
					ui.Text(c, v.roleTag).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(pillFg).SingleLine()
				})
			}
			if v.envLabel != "" {
				renderEnvBadge()
			}
			if v.wfSummary != "" {
				ui.Text(c, v.wfSummary).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		})
		metaRow := ui.Row(c).Shrink(0).Gap(4).AlignItems(ui.Center)
		if args.MetaInline {
			metaRow.Margin(0, 0, 0, 8)
		}
		metaRow.Children(func() {
			hasStatus := v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting || v.status == agentproto.SubagentStatusInterrupted
			if hasStatus {
				statusColor := metaCol
				if v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting {
					statusColor = SubagentStatusTone(p, tones, v.status)
				}
				ui.Text(c, v.statusLabel).FontSize(kit.Smaller(rowFont)).TextColor(statusColor).SingleLine().Shrink(0)
			}
			if hasStatus && v.elapsedLabel != "" {
				ui.Text(c, "·").FontSize(kit.Smaller(rowFont)).TextColor(metaCol).SingleLine().Shrink(0)
			}
			if v.elapsedLabel != "" || v.canOpen {
				ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
					if v.elapsedLabel != "" {
						ui.Text(c, v.elapsedLabel).FontSize(kit.Smaller(rowFont)).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
					}
					if v.canOpen {
						ctrl.host.RenderTraceExternalArrow(c, metaCol)
					}
				})
			}
		})
		if args.MetaInline {
			// Fill the rest of the row so the whole line stays clickable.
			ui.Box(c).Grow(1).MinWidth(0)
		}
		return
	}
	if md, ok := ctrl.renderAgentName(c, args.BlockID, v.title, labelCol, rowFont); ok {
		md.Grow(1).Shrink(1).MinWidth(0)
	} else {
		ui.Text(c, v.title).FontSize(rowFont).TextColor(labelCol).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	}
	if v.envLabel != "" {
		renderEnvBadge()
	}
	if v.wfSummary != "" {
		ui.RichText(c,
			ui.Span{Text: "· ", Size: rowFont, Color: metaCol},
			ui.Span{Text: v.wfSummary, Size: rowFont, Color: metaCol, Features: "tnum"},
		).SingleLine().Shrink(0)
	}
	statusColor := metaCol
	if v.active || v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting {
		statusColor = SubagentStatusTone(p, tones, v.status)
	}
	ui.RichText(c,
		ui.Span{Text: "· ", Size: rowFont, Color: metaCol},
		ui.Span{Text: v.statusLabel, Size: rowFont, Color: statusColor},
	).SingleLine().Shrink(0)
	if v.elapsedLabel != "" && v.active {
		ui.Text(c, v.elapsedLabel).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
	}
	if v.canOpen {
		ctrl.host.RenderTraceExternalArrow(c, metaCol)
	}
}
