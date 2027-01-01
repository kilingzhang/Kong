package approvals

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type fileChangeDiffPreview struct {
	ch        agentproto.FileChangeSummary
	target    kit.FilePreviewTarget
	canOpen   bool
	rootFound string
	rel       string
}

func (ctrl *Controller) renderFileChangeApprovalBody(c *ui.Context, rc reqRenderCtx) {
	p, req := rc.Palette, rc.Req
	ui.Column(c.Key("req-fc-body")).FillWidth().Padding(5, 14, 10, 14).Gap(7).MinWidth(0).Children(func() {
		ctrl.renderApprovalReason(c, rc, "req-fc-reason-"+req.ID, ctrl.host.ScaledDocFont(kit.FontLabel))

		ctrl.renderFileChangeDetails(c, rc)

		allowSession := req.AllowSessionScope
		if allowSession && strings.TrimSpace(req.SessionScopeWarning) != "" {
			renderSessionScopeWarningRow(c, p, "req-fc-warn-"+req.ID, strings.TrimSpace(req.SessionScopeWarning))
		}
		ctrl.renderApproveDeclineFooter(c, rc, approveDeclineOpts{
			Prefix:         "fc",
			SessionID:      rc.SessionID,
			ReqID:          req.ID,
			AllowSession:   allowSession,
			SessionWarning: req.SessionScopeWarning,
		})
	})
}

// renderFileChangeDetails lists the files a request changes, with a look at
// the first change, or the folder it wants to write in.
func (ctrl *Controller) renderFileChangeDetails(c *ui.Context, rc reqRenderCtx) {
	dark, p, tones, req := rc.dark(), rc.Palette, rc.Tones, rc.Req
	previewRoot := ctrl.host.PaneProjectRoot(rc.BlockID)
	if previewRoot == "" {
		previewRoot = kit.FirstNonEmptyString(req.GrantRoot, req.Cwd)
	}

	monoFont := ctrl.host.MonoFontFamily()
	monoMedium := ctrl.host.ScaledCardMonoFont(kit.FontLabel)
	if len(req.Changes) > 0 {
		diffPrev, hasDiffPreview := ctrl.renderFileChangeList(c, rc, previewRoot)
		if hasDiffPreview && len(req.Changes) <= 3 {
			ctrl.renderFileChangeMicroPreview(c, rc, diffPrev)
		}
	} else if strings.TrimSpace(req.GrantRoot) != "" {
		rootRow := ui.Row(c.Key("req-fc-grant-root")).FillWidth().Padding(6, 9).Radius(7).Gap(6).AlignItems(ui.Center).
			MinWidth(0)
		kit.AgentTrayFieldSurface(rootRow, dark, p, tones, false, false)
		rootRow.Children(func() {
			ctrl.host.FolderIcon().StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, pathfmt.ShortenHome(strings.TrimSpace(req.GrantRoot))).Font(monoFont).FontSize(monoMedium).
				TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		})
	}
}

func (ctrl *Controller) renderFileChangeList(c *ui.Context, rc reqRenderCtx, previewRoot string) (fileChangeDiffPreview, bool) {
	p, tones, surf, tx, st, req, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Deck, rc.Req, rc.DisableMotion
	monoFont := ctrl.host.MonoFontFamily()
	monoSmall := ctrl.host.ScaledCardMonoFont(kit.FontCaption)
	monoMedium := ctrl.host.ScaledCardMonoFont(kit.FontLabel)
	var diffPrev fileChangeDiffPreview
	hasDiffPreview := false
	const bleed = 7 // the buttons at the ends reach past the text, and the list cuts what is outside it
	sc := ui.Scroll(c.Key("fc-scroll-"+req.ID)).AlignSelf(ui.Stretch).Margin(0, -bleed).MaxHeight(132).
		TrackScroll(st.scrollForChanges(req.ID)).ScrollbarAxes(false, true).
		ScrollbarStyle(kit.AgentReqScrollbarStyle(tones)).MinWidth(0)
	sc.Children(func() {
		ui.Column(c.Key("req-fc-list")).FillWidth().Padding(0, bleed).MinWidth(0).Children(func() {
			for i, ch := range req.Changes {
				idx := i
				rawPath := kit.FirstNonEmptyString(ch.Path, ch.MovePath)
				targetRoot := previewRoot
				tgt, canOpen := kit.MakeFileChangePreviewTarget(ch, targetRoot)
				if !canOpen {
					if altRoot := kit.FirstNonEmptyString(req.GrantRoot, req.Cwd); altRoot != "" && altRoot != targetRoot {
						if altTgt, altOK := kit.MakeFileChangePreviewTarget(ch, altRoot); altOK {
							tgt = altTgt
							targetRoot = altRoot
							canOpen = true
						}
					}
				}
				rel := kit.FirstNonEmptyString(kit.RelPath(targetRoot, rawPath), rawPath)
				if !hasDiffPreview && strings.TrimSpace(ch.Diff) != "" {
					hasDiffPreview = true
					diffPrev = fileChangeDiffPreview{
						ch:        ch,
						target:    tgt,
						canOpen:   canOpen,
						rootFound: targetRoot,
						rel:       rel,
					}
				}
				effAdd, effDel := kit.EffectiveFileChangeCounts(ch)
				if idx > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder.Alpha(0.6))
				}
				row := ui.Row(c.Key("req-fc-row-"+strconv.Itoa(idx))).FillWidth().Padding(2, 0).Gap(6).
					Wrap().AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0)
				row.Children(func() {
					openBtn := ui.ButtonBase(c.Key("fc-file-"+strconv.Itoa(idx))).Height(ctrl.host.TouchControlSize(c, 24)).Padding(0, 6).Margin(0, 0, 0, -6).Radius(6).
						Gap(6).AlignItems(ui.Center).Justify(ui.Start).MinWidth(130).Grow(1).Shrink(1).
						Label(rel)
					if canOpen {
						if openBtn.Pressed() {
							openBtn.Background(p.Pressed)
						} else if kit.TouchHover(c, openBtn) {
							openBtn.Background(surf.RowHover)
						}
						kit.ApplyTouchPressScale(c, openBtn, 0.98, disableMotion)
					}
					openBtn.OnClick(func() {
						ctrl.host.TouchHapticSelection(c)
						if canOpen {
							ctrl.host.OpenFilePreviewFromBlock(rc.BlockID, targetRoot, tgt)
						} else {
							ctrl.host.ActionBlockedToast(tx.AgentOpenFileAction(), tx.AgentOpenFileBlocked())
						}
					})
					openBtn.Children(func() {
						switch ch.Kind {
						case "add":
							kit.AgentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
						case "delete":
							kit.AgentReqPillBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
						default:
							if ch.MovePath != "" {
								kit.AgentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
							} else {
								kit.DiffIcon.StandardView(c, p.Info).Shrink(0)
							}
						}
						ctrl.host.ToolFileIcon(rawPath).StandardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, rel).Font(monoFont).FontSize(monoMedium).FontWeight(kit.WeightMedium).TextColor(p.Text).
							SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
						if effAdd > 0 {
							ui.Text(c, "+"+strconv.Itoa(effAdd)).Font(monoFont).FontSize(monoSmall).
								TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
						}
						if effDel > 0 {
							ui.Text(c, "-"+strconv.Itoa(effDel)).Font(monoFont).FontSize(monoSmall).
								TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
						}
					})

					if canOpen {
						diffBtn := ui.ButtonBase(c.Key("fc-view-diff-"+strconv.Itoa(idx))).Height(ctrl.host.TouchControlSize(c, 22)).Padding(0, 9).Margin(0, -7, 0, 0).Radius(7).
							Gap(4).Center().Shrink(0).Label(tx.AgentReqViewDiff())
						if diffBtn.Pressed() {
							diffBtn.Background(p.Pressed)
						} else if kit.TouchHover(c, diffBtn) {
							diffBtn.Background(surf.RowHover)
						}
						kit.ApplyTouchPressScale(c, diffBtn, 0.95, disableMotion)
						diffBtn.Children(func() {
							ui.Text(c, tx.AgentReqViewDiff()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
							kit.ExternalOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
						})
						diffBtn.OnClick(func() {
							ctrl.host.TouchHapticSelection(c)
							ctrl.host.OpenFilePreviewFromBlock(rc.BlockID, targetRoot, tgt)
						})
					}
				})
			}
		})
	})
	return diffPrev, hasDiffPreview
}

func (ctrl *Controller) renderFileChangeMicroPreview(c *ui.Context, rc reqRenderCtx, prev fileChangeDiffPreview) {
	dark, p, tones, tx, req := rc.dark(), rc.Palette, rc.Tones, rc.Tx, rc.Req
	monoFont := ctrl.host.MonoFontFamily()
	monoTiny := ctrl.host.ScaledCardMonoFont(kit.FontMicro)
	monoSmall := ctrl.host.ScaledCardMonoFont(kit.FontCaption)
	monoMedium := ctrl.host.ScaledCardMonoFont(kit.FontLabel)
	rows, _, _, _ := kit.ParseFileChangeDiffRows(agentproto.FileChangeMeta{
		Path:     prev.ch.Path,
		Kind:     prev.ch.Kind,
		MovePath: prev.ch.MovePath,
		Diff:     prev.ch.Diff,
	})
	var microRows []kit.DiffRow
	totalChanged := 0
	for _, r := range rows {
		if r.Kind == "add" || r.Kind == "del" {
			totalChanged++
			if len(microRows) < 4 {
				microRows = append(microRows, r)
			}
		}
	}
	if len(microRows) == 0 {
		for _, r := range rows {
			if r.Kind == "ctx" {
				microRows = append(microRows, r)
				if len(microRows) >= 4 {
					break
				}
			}
		}
	}
	if len(microRows) == 0 {
		return
	}
	previewBox := ui.ButtonBase(c.Key("fc-micro-preview-"+req.ID)).FillWidth().Padding(6, 7).
		Column().Gap(3).AlignItems(ui.Stretch).Justify(ui.Start).MinWidth(0).
		Label(prev.rel + " — " + tx.AgentReqViewDiff())
	hovered := previewBox.Hovered()
	kit.AgentPixelBracketSurface(previewBox, dark, p, tones, hovered)
	previewBox.OnClick(func() {
		if prev.canOpen {
			ctrl.host.OpenFilePreviewFromBlock(rc.BlockID, prev.rootFound, prev.target)
		} else {
			ctrl.host.ActionBlockedToast(tx.AgentReqViewDiff(), tx.AgentOpenFileBlocked())
		}
	})
	previewBox.Children(func() {
		ui.Column(c.Key("fc-micro-hunk-" + req.ID)).FillWidth().Gap(0).Clip().Radius(4).MinWidth(0).Children(func() {
			for idx, r := range microRows {
				ln := r.NewLine
				sign := " "
				signCol := tones.Tertiary
				codeCol := tones.Secondary
				rowTint := ui.Color{}
				code := strings.TrimPrefix(r.Raw, " ")
				switch r.Kind {
				case "add":
					sign = "+"
					signCol = p.Success
					codeCol = p.Text
					rowTint = p.Success.Alpha(0.068)
					code = strings.TrimPrefix(r.Raw, "+")
				case "del":
					ln = r.OldLine
					sign = "-"
					signCol = p.Danger
					codeCol = p.Text.Mix(p.Danger, 0.25)
					rowTint = p.Danger.Alpha(0.068)
					code = strings.TrimPrefix(r.Raw, "-")
				}
				if code == "" {
					code = " "
				}
				lnText := ""
				if ln > 0 {
					lnText = strconv.Itoa(ln)
				}
				lineRow := ui.Row(c.Key("fc-micro-line-"+strconv.Itoa(idx))).FillWidth().Padding(2.2, 6).Gap(5).
					AlignItems(ui.Center).MinWidth(0)
				if rowTint.A > 0 {
					lineRow.Background(rowTint)
				}
				lineRow.Children(func() {
					ui.Row(c).Width(16).Shrink(0).Justify(ui.End).Children(func() {
						ui.Text(c, lnText).Font(monoFont).FontSize(monoTiny).
							TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine()
					})
					ui.Row(c).Width(10).Shrink(0).Justify(ui.Center).Children(func() {
						ui.Text(c, sign).Font(monoFont).FontSize(monoMedium).FontWeight(kit.WeightStrong).
							TextColor(signCol).SingleLine()
					})
					ui.Text(c, code).Font(monoFont).FontSize(monoMedium).
						TextColor(codeCol).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
				})
			}
		})
		if overflow := totalChanged - len(microRows); overflow > 0 {
			ui.Row(c.Key("fc-micro-more")).FillWidth().Padding(0, 6).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Box(c).Width(31).Height(1).Shrink(0)
				ui.Text(c, "… +"+strconv.Itoa(overflow)).Font(monoFont).FontSize(monoSmall).
					TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine()
			})
		}
	})
}
