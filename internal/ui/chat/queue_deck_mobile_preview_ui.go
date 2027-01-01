package chat

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"strings"
)

func (a *Controller) renderCompactMobileQueuedTurnRow(c *ui.Context, args agentQueueDeckBodyArgs, item agentproto.QueuedTurn, rowIdx int) {
	t, p, tones, surf, tx := args.T, args.P, args.Tones, args.Surf, args.Tx
	blk, items := args.Blk, args.items
	sessionID := blk.SessionID
	preview := a.agentQueuedTurnPreviewSource(item)
	if preview == "" {
		preview = a.agentQueuedTurnLabel(tx, item)
	}
	cardBg := surf.PopoverBg
	if t.Dark {
		cardBg = surf.PopoverBg.Mix(p.Text, 0.045)
	}
	inlineCompact := a.Host.Viewport().KeyboardOpen || a.Host.Viewport().IsShort()
	renderActions := func(compactBtns bool) {
		a.renderCompactQueuedRowActions(c, args, item, compactBtns)
	}
	if inlineCompact {
		ui.Row(c.Key("queued-turn-row-"+blk.ID+"-"+item.ID)).
			FillWidth().MinWidth(0).MinHeight(42).
			Padding(4, 6, 4, 9).Gap(6).Radius(10).AlignItems(ui.Center).
			Background(cardBg).Border(0.75, tones.CardBorder).
			Children(func() {
				ui.Row(c.Key("queued-message-" + blk.ID + "-" + item.ID)).
					Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
					if len(items) > 1 {
						ui.Box(c).Height(18).Padding(0, 5).Radius(5).Center().Shrink(0).
							Background(surf.SegmentTrackBg).Children(func() {
							ui.Text(c, fmt.Sprintf("#%d", rowIdx+1)).
								Font(a.Host.MonoFontFamily()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
								TextColor(tones.Tertiary).SingleLine()
						})
					}
					if strings.TrimSpace(item.Prompt) != "" {
						inlineMC := userMessageBodyRenderCtx{
							Tones: tones, P: p, Tx: tx, pv: args.Pv,
							location:       a.AgentMessageLocation(blk.ID, args.ProjectRoot),
							Item:           &AgentRenderItem{Text: item.Prompt, Mentions: item.Mentions, Skills: item.Skills},
							sidebarPreview: true,
						}
						if refs := CollectAgentPromptReferences(item.Prompt); len(refs) > 0 {
							lineH := a.Host.ContentFontSize() * a.Host.ProseLineHeight()
							ui.Row(c.Key("queued-inline-preview-" + blk.ID + "-" + item.ID)).
								Grow(1).MinWidth(0).MaxHeight(max(lineH+4, kit.AgentSidebarPreviewControlHeight+2)).
								Clip().AlignItems(ui.Center).Children(func() {
								a.renderAgentUserCitationBody(c, agentCitationCardArgs{
									P: p, Tones: tones, Tx: tx,
									BlockID: blk.ID, ProjectRoot: args.ProjectRoot, Key: "qi-" + item.ID,
									Text: item.Prompt, Pv: args.Pv, refs: refs, Item: inlineMC.Item, sidebarPreview: true,
								})
							})
						} else {
							line := a.agentQueuedTurnPreviewLine(item)
							ui.Box(c.Key("queued-inline-" + blk.ID + "-" + item.ID)).Grow(1).MinWidth(0).Children(func() {
								md := a.renderUserMessageMarkdown(c, inlineMC, line).
									FillWidth().MinWidth(0).MaxHeight(a.Host.ContentFontSize()*a.Host.ProseLineHeight() + 2).Clip()
								a.renderQueuedPreviewFade(c, md, line, 1, cardBg, blk.ID+"-"+item.ID)
							})
						}
					} else {
						ui.Text(c, preview).FontSize(kit.FontBody).TextColor(p.Text).
							Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					}
				})
				ui.Row(c.Key("queued-actions-" + blk.ID + "-" + item.ID)).
					Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
					renderActions(true)
				})
			})
		return
	}
	ui.Column(c.Key("queued-turn-row-"+blk.ID+"-"+item.ID)).
		FillWidth().MinWidth(0).
		Padding(6, 9, 5, 9).Gap(5).Radius(10).
		Background(cardBg).Border(0.75, tones.CardBorder).
		Children(func() {
			ui.Row(c.Key("queued-message-" + blk.ID + "-" + item.ID)).
				FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Start).Children(func() {
				if len(items) > 1 {
					ui.Box(c).Height(18).Padding(0, 5).Radius(5).Center().Shrink(0).
						Background(surf.SegmentTrackBg).Children(func() {
						ui.Text(c, fmt.Sprintf("#%d", rowIdx+1)).
							Font(a.Host.MonoFontFamily()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
							TextColor(tones.Tertiary).SingleLine()
					})
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					if item.ScheduledTaskID != "" || item.FreshContext {
						ui.Row(c).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
							if item.ScheduledTaskID != "" {
								lbl := a.Host.ScheduledTasks().TaskTitleByID(sessionID, item.ScheduledTaskID)
								if lbl == "" {
									lbl = tx.SchedTaskPromptBadge()
								}
								ui.Box(c).Padding(1, 6).Radius(99).Background(p.Accent.Alpha(0.12)).Children(func() {
									a.renderAgentLabelMarkdown(c, blk.ID, args.ProjectRoot, tx, lbl, p.Accent).
										Shrink(1).MaxWidth(160)
								})
							}
							if item.FreshContext {
								ui.Box(c).Padding(1, 6).Radius(99).Background(p.Text.Alpha(0.08)).Children(func() {
									ui.Text(c, tx.SchedTaskFreshContextBadge()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
								})
							}
						})
					}
					previewMC := userMessageBodyRenderCtx{
						Tones: tones, P: p, Tx: tx, pv: args.Pv, location: a.AgentMessageLocation(blk.ID, args.ProjectRoot),
						Item:           &AgentRenderItem{Text: preview, Attachments: item.Attachments, Media: item.Media, Mentions: item.Mentions, Skills: item.Skills},
						sidebarPreview: true,
					}
					a.renderCompactQueuedTurnPreview(c, previewMC, preview, cardBg, blk.ID+"-"+item.ID)
				})
			})
			ui.Row(c.Key("queued-actions-" + blk.ID + "-" + item.ID)).
				FillWidth().MinWidth(0).Gap(6).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				renderActions(false)
			})
		})
}

// renderCompactQueuedTurnPreview shows a phone queued turn's prompt clipped
// to two lines. When the prompt runs past them, the end of the last line
// fades out, so it never stops mid-word with no sign that more follows.
func (a *Controller) renderCompactQueuedTurnPreview(c *ui.Context, mc userMessageBodyRenderCtx, preview string, cardBg ui.Color, key string) {
	lineH := a.Host.ContentFontSize() * a.Host.ProseLineHeight()
	refs := CollectAgentPromptReferences(preview)
	ui.Box(c.Key("queued-preview-" + key)).FillWidth().MinWidth(0).Children(func() {
		var md ui.Element
		if len(refs) > 0 {
			box := ui.Column(c.Key("queued-preview-cit-" + key)).FillWidth().MinWidth(0).
				MaxHeight(max(2*lineH, kit.AgentSidebarPreviewControlHeight+4)).Clip()
			box.Children(func() {
				a.renderAgentUserCitationBody(c, agentCitationCardArgs{
					P: mc.P, Tones: mc.Tones, Tx: mc.Tx,
					BlockID: mc.location.BlockID, ProjectRoot: mc.location.ProjectRoot,
					Key: key, Text: preview, Pv: mc.pv, refs: refs, Item: mc.Item, sidebarPreview: true,
				})
			})
			md = box
		} else {
			md = a.renderUserMessageMarkdown(c, mc, preview).
				FillWidth().MinWidth(0).MaxHeight(2 * lineH).Clip()
		}
		measurePreview := preview
		if len(refs) > 0 {
			measurePreview = AgentSessionTitleText(preview)
		}
		a.renderQueuedPreviewFade(c, md, measurePreview, 2, cardBg, key)
	})
}

// renderQueuedPreviewFade fades out the end of the last line of md where text
// has more lines than it shows.
func (a *Controller) renderQueuedPreviewFade(c *ui.Context, md ui.Element, text string, lines int, cardBg ui.Color, key string) {
	w := md.LayoutBounds().W
	if w <= 0 {
		return
	}
	span := ui.Span{Text: text, Size: a.Host.ContentFontSize()}
	_, oneH := c.MeasureText(0, ui.Span{Text: "Ag", Size: span.Size})
	if _, h := c.MeasureText(w, span); oneH <= 0 || h <= (float32(lines)+.5)*oneH {
		return
	}
	ui.Box(c.Key("queued-preview-fade-" + key)).Absolute().Right(0).Bottom(0).
		Width(64).Height(a.Host.ContentFontSize() * a.Host.ProseLineHeight()).IgnoreInput(true).
		LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
			{Color: cardBg.Alpha(0), At: 0},
			{Color: cardBg, At: 0.75},
		}})
}
