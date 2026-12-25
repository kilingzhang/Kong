package workspace

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"
)

func (w *Controller) renderRightPanelFilesSurface(c *ui.Context, rc *rightPanelRenderCtx, subBlk *kit.UIBlock) {
	w.host.RenderExplorerBlock(c, rc.t, rc.p, kit.Metrics(w.host.Density() == 1), subBlk.ID, rc.flags.fadeContent, rc.contentPaneW)
}

func prStateBadgeColors(p kit.Palette, tx locales.Messages, pr kongrpc.FSGitPullRequestItem) (label string, bg, fg ui.Color) {
	if pr.IsDraft && pr.State == "OPEN" {
		return tx.RpPRStateDraft(), p.SurfaceSubtle, p.Muted
	}
	switch strings.ToUpper(pr.State) {
	case "MERGED":
		return tx.RpPRStateMerged(), p.InfoContainer, p.InfoOnContainer
	case "CLOSED":
		return tx.RpPRStateClosed(), p.DangerContainer, p.DangerOnContainer
	default:
		return tx.RpPRStateOpen(), p.SuccessContainer, p.SuccessOnContainer
	}
}

// requestNumber is a request's number as its code host writes it.
func requestNumber(site string, number int) string {
	if site == "gitlab" {
		return "!" + strconv.Itoa(number)
	}
	return "#" + strconv.Itoa(number)
}

func (w *Controller) renderRightPanelSinglePRSurface(c *ui.Context, rc *rightPanelRenderCtx, s *RightPanelSurface) {
	t, p, tones, surf, tx, rpID, rp, sid, root := rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.blk.ID, rc.rp, rc.sid, rc.root
	if !w.PhoneShell.NavAnimating {
		w.ensureRightPanelPRs(rpID, rp, sid, root, false)
	}
	if rp.PRLoading && !rp.PRLoaded {
		kit.ShowLoadingLate(c, ui.Column(c).Fill().Center().Gap(8)).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 16, t.Dark, p, kit.MotionDisabled(w.host.Motion(), c))
		})
		return
	}
	var target *kongrpc.FSGitPullRequestItem
	for i := range rp.PROut.PullRequests {
		if s.PRNumber > 0 && rp.PROut.PullRequests[i].Number == s.PRNumber {
			target = &rp.PROut.PullRequests[i]
			break
		}
	}
	if target == nil && rp.PROut.CurrentPR != nil {
		target = rp.PROut.CurrentPR
	}
	if target == nil {
		kit.RenderFilePreviewEmptyCard(c, p, kit.WSPullRequestIcon, tx.RpDisabledNoBranchPR(rp.PROut.CodeHost), "", nil)
		return
	}
	pr := *target
	s.Title = tx.RequestName(rp.PROut.CodeHost, strconv.Itoa(pr.Number))
	ui.Scroll(c.Key("rp-pr-scroll-"+s.ID)).Fill().TrackScroll(&rp.PRScroll).ScrollbarAxes(false, true).Children(func() {
		prCol := ui.Column(c.Key("rp-pr-col-" + s.ID)).FillWidth().Padding(16).Gap(10).Selectable()
		w.host.AttachPanelSelectable(c, rpID, kit.TextSelectionSource{Kind: "pr"}, prCol)
		prCol.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				stLabel, stBg, stFg := prStateBadgeColors(p, tx, pr)
				kit.AgentReqPillBadge(c, stBg, ui.Color{}, stFg, stLabel, false)
				ui.Text(c, requestNumber(rp.PROut.CodeHost, pr.Number)).Font(w.host.MonoFontFamily()).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine()
				ui.Box(c).Grow(1)
				if pr.URL != "" {
					openBtn := ui.ButtonBase(c.Key("rp-pr-gh-"+s.ID)).Height(w.TouchControlSize(c, 26)).Padding(0, 10).Radius(8).Gap(5).
						AlignItems(ui.Center).Label(tx.RpPROpenOnHost(rp.PROut.CodeHost)).Background(surf.SegmentTrackBg)
					if openBtn.Pressed() {
						openBtn.Background(p.Pressed)
					} else if kit.TouchHover(c, openBtn) {
						openBtn.Background(p.Hover)
					}
					openBtn.Children(func() {
						kit.ExternalOpenIcon.StandardView(c, tones.Secondary)
						ui.Text(c, tx.RpPROpenOnHost(rp.PROut.CodeHost)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
					})
					openBtn.OnClick(func() {
						anchorID := rc.blk.ID
						if rc.ownerChat != nil {
							anchorID = rc.ownerChat.ID
						}
						w.host.OpenInternalBrowserURL(anchorID, rc.sid, pr.URL)
					})
				}
			})
			ui.Text(c, pr.Title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, pr.HeadRefName+" → "+pr.BaseRefName).Font(w.host.MonoFontFamily()).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine()
				if pr.Additions > 0 || pr.Deletions > 0 {
					ui.Text(c, "+"+kit.FormatGitStatCount(pr.Additions)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Success).FontFeatures("tnum").SingleLine()
					ui.Text(c, "-"+kit.FormatGitStatCount(pr.Deletions)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
				}
			})
			if body := strings.TrimSpace(pr.Body); body != "" {
				ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)
				if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: rc.blk.ID, Source: body,
				}); ok {
					md.FillWidth().MinWidth(0)
				} else {
					ui.Text(c, body).FontSize(kit.FontBody).TextColor(p.Text)
				}
			}
		})
	})
}

func (w *Controller) renderRightPanelLinkedPRsSurface(c *ui.Context, rc *rightPanelRenderCtx) {
	t, p, tones, surf, tx, rpID, rp, ownerChat, sid, root :=
		rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.blk.ID, rc.rp, rc.ownerChat, rc.sid, rc.root
	if !w.PhoneShell.NavAnimating {
		w.ensureRightPanelPRs(rpID, rp, sid, root, false)
	}
	if rp.PRLoading && !rp.PRLoaded {
		kit.ShowLoadingLate(c, ui.Column(c).Fill().Center().Gap(8)).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 16, t.Dark, p, kit.MotionDisabled(w.host.Motion(), c))
		})
		return
	}
	if len(rp.PROut.PullRequests) == 0 {
		kit.RenderFilePreviewEmptyCard(c, p, kit.RpLinkedPRIcon, tx.RpDisabledNoLinkedPRs(rp.PROut.CodeHost), "", nil)
		return
	}
	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}
	ui.Scroll(c.Key("rp-prs-list-"+rpID)).Fill().TrackScroll(&rp.PRScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(10).Gap(4).Children(func() {
			for _, item := range rp.PROut.PullRequests {
				pr := item
				row := ui.ButtonBase(c.Key(fmt.Sprintf("rp-pr-row-%s-%d", rpID, pr.Number))).
					FillWidth().MinHeight(w.TouchControlSize(c, 40)).Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).
					Label(requestNumber(rp.PROut.CodeHost, pr.Number) + " " + pr.Title)
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if kit.TouchHover(c, row) {
					row.Background(surf.RowHover)
				}
				stLabel, stBg, stFg := prStateBadgeColors(p, tx, pr)
				row.Children(func() {
					kit.WSPullRequestIcon.StandardView(c, stFg).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, pr.Title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Text(c, fmt.Sprintf("%s · %s → %s", requestNumber(rp.PROut.CodeHost, pr.Number), pr.HeadRefName, pr.BaseRefName)).
							Font(w.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
					})
					kit.AgentReqPillBadge(c, stBg, ui.Color{}, stFg, stLabel, false)
				})
				row.OnClick(func() {
					w.OpenRightPanelSurface(anchorID, RPKindPR, strconv.Itoa(pr.Number))
				})
			}
		})
	})
}

func (w *Controller) renderRightPanelRemoteDesktopSurface(c *ui.Context, rc *rightPanelRenderCtx, s *RightPanelSurface) {
	p, tx, rpID, rp, ownerChat, contentPaneW := rc.p, rc.tx, rc.blk.ID, rc.rp, rc.ownerChat, rc.contentPaneW
	if w.host.RDRenderEmbeddedSurface(c, RDEmbeddedSurfaceOpts{
		Pal: p, Tx: tx, RPID: rpID, SurfID: s.ID, ContentPaneW: contentPaneW,
		SetTitle: func(title string) { s.Title = title },
		OnClose:  func() { w.CloseRightPanelSurface(rpID, rp, s.ID) },
	}) {
		return
	}

	// Fallback if the embedded session was disconnected or moved elsewhere.
	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}
	kit.RenderFilePreviewEmptyCard(c, p, kit.WSRemoteDesktopIcon, tx.RpSurfaceRemoteDesktop(), tx.RemoteDesktopSessionTooltip(), func() {
		kit.SettingsPrimaryButton(c, "rp-rd-reopen-"+rpID, p, tx.RemoteRetry()).OnClick(func() {
			w.OpenRightPanelSurface(anchorID, RPKindRemoteDesktop, "")
		})
	})
}
