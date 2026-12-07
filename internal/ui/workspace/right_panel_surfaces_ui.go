package workspace

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
)

func (w *Controller) renderRightPanelFilesSurface(c *ui.Context, rc *rightPanelRenderCtx, subBlk *kit.UIBlock) {
	t, p, tones, surf, tx, fadeContent := rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.flags.fadeContent
	root := w.host.ExplorerRoot(subBlk.ID)
	rootLabel := pathfmt.ShortenHome(root)
	if w.UseTouchUI(c) {
		if proj, ok := w.host.PaneProject(subBlk); ok && strings.TrimSpace(proj.Name) != "" {
			rootLabel = proj.Name
		} else if base := filepath.Base(root); base != "" && base != "." && base != "/" {
			rootLabel = base
		}
	}
	barH := w.TouchControlSize(c, 32)
	btnSz := w.TouchControlSize(c, 22)
	btnRadius := float32(6)
	if w.UseTouchUI(c) {
		btnRadius = 8
	}
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	ui.Row(c.Key("rp-files-bar-"+subBlk.ID)).FillWidth().Height(barH).Shrink(0).Padding(0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		kit.ExplorerIcon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, rootLabel).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(pathfmt.ShortenHome(root))

		hidIcon := kit.EyeIcon
		hidTip := tx.ExplorerShowHidden()
		if subBlk.ExplorerShowHidden {
			hidIcon = kit.EyeSlashIcon
			hidTip = tx.ExplorerHideHidden()
		}
		hidBtn := ui.ButtonBase(c.Key("rp-files-hid-"+subBlk.ID)).Size(btnSz, btnSz).Radius(btnRadius).Center().Shrink(0).
			Label(hidTip).Tooltip(hidTip)
		if hidBtn.Pressed() {
			hidBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, hidBtn) {
			hidBtn.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, hidBtn, 0.92, disableMotion)
		hidBtn.Children(func() { hidIcon.ActionView(c, tones.Secondary) })
		hidBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			subBlk.ExplorerShowHidden = !subBlk.ExplorerShowHidden
			c.Services().Invalidate()
		})

		refBtn := ui.ButtonBase(c.Key("rp-files-ref-"+subBlk.ID)).Size(btnSz, btnSz).Radius(btnRadius).Center().Shrink(0).
			Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
		if refBtn.Pressed() {
			refBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, refBtn) {
			refBtn.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, refBtn, 0.92, disableMotion)
		refBtn.Children(func() { kit.RefreshIcon.ActionView(c, tones.Secondary) })
		refBtn.OnClick(func() {
			w.TouchHapticLight(c)
			w.host.RefreshExplorerPane(subBlk.ID)
		})

		if root != "" && !w.UseTouchUI(c) && w.host.CanOpenInLocalHostShell(w.host.ExplorerServerID(subBlk.ID)) {
			revealBtn := ui.ButtonBase(c.Key("rp-files-reveal-"+subBlk.ID)).Size(btnSz, btnSz).Radius(btnRadius).Center().Shrink(0).
				Label(tx.ExplorerRevealRoot()).Tooltip(tx.ExplorerRevealRoot())
			if revealBtn.Pressed() {
				revealBtn.Background(p.Pressed)
			} else if revealBtn.Hovered() {
				revealBtn.Background(p.Hover)
			}
			revealBtn.Children(func() { kit.FolderIcon.ActionView(c, tones.Secondary) })
			revealBtn.OnClick(func() {
				if w.host.RuntimeReady() {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(root)
				}
			})
		}
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}
	ui.Column(c.Key("rp-files-tree-" + subBlk.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		w.host.RenderExplorerBlock(c, t, p, kit.Metrics(w.host.Density() == 1), subBlk.ID, fadeContent)
	})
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

func (w *Controller) renderRightPanelSinglePRSurface(c *ui.Context, rc *rightPanelRenderCtx, s *RightPanelSurface) {
	t, p, tones, surf, tx, rpID, rp, sid, root := rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.blk.ID, rc.rp, rc.sid, rc.root
	if !w.PhoneShell.NavAnimating {
		w.ensureRightPanelPRs(rpID, rp, sid, root, false)
	}
	if rp.PRLoading && !rp.PRLoaded {
		ui.Column(c).Fill().Center().Gap(8).Children(func() {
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
		kit.RenderFilePreviewEmptyCard(c, p, kit.WSPullRequestIcon, tx.RpDisabledNoBranchPR(), "", nil)
		return
	}
	pr := *target
	s.Title = fmt.Sprintf("PR #%d", pr.Number)
	ui.Scroll(c.Key("rp-pr-scroll-"+s.ID)).Fill().TrackScroll(&rp.PRScroll).ScrollbarAxes(false, true).Children(func() {
		prCol := ui.Column(c.Key("rp-pr-col-" + s.ID)).FillWidth().Padding(16).Gap(10).Selectable()
		w.host.AttachPanelSelectable(c, rpID, kit.TextSelectionSource{Kind: "pr"}, prCol)
		prCol.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				stLabel, stBg, stFg := prStateBadgeColors(p, tx, pr)
				kit.AgentReqPillBadge(c, stBg, ui.Color{}, stFg, stLabel, false)
				ui.Text(c, fmt.Sprintf("#%d", pr.Number)).Font(w.host.MonoFontFamily()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				ui.Box(c).Grow(1)
				if pr.URL != "" {
					openBtn := ui.ButtonBase(c.Key("rp-pr-gh-"+s.ID)).Height(w.TouchControlSize(c, 26)).Padding(0, 10).Radius(8).Gap(5).
						AlignItems(ui.Center).Label(tx.RpPROpenInGitHub()).Background(surf.SegmentTrackBg)
					if openBtn.Pressed() {
						openBtn.Background(p.Pressed)
					} else if kit.TouchHover(c, openBtn) {
						openBtn.Background(p.Hover)
					}
					openBtn.Children(func() {
						kit.ExternalOpenIcon.StandardView(c, tones.Secondary)
						ui.Text(c, tx.RpPROpenInGitHub()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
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
			ui.Text(c, pr.Title).FontSize(15).FontWeight(600).TextColor(p.Text)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, pr.HeadRefName+" → "+pr.BaseRefName).Font(w.host.MonoFontFamily()).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
				if pr.Additions > 0 || pr.Deletions > 0 {
					ui.Text(c, "+"+kit.FormatGitStatCount(pr.Additions)).FontSize(11.5).FontWeight(500).TextColor(p.Success).FontFeatures("tnum").SingleLine()
					ui.Text(c, "-"+kit.FormatGitStatCount(pr.Deletions)).FontSize(11.5).FontWeight(500).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
				}
			})
			if strings.TrimSpace(pr.Body) != "" {
				ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)
				ui.Text(c, strings.TrimSpace(pr.Body)).FontSize(12.5).TextColor(p.Text)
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
		ui.Column(c).Fill().Center().Gap(8).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 16, t.Dark, p, kit.MotionDisabled(w.host.Motion(), c))
		})
		return
	}
	if len(rp.PROut.PullRequests) == 0 {
		kit.RenderFilePreviewEmptyCard(c, p, kit.RpLinkedPRIcon, tx.RpDisabledNoLinkedPRs(), "", nil)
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
					Label(fmt.Sprintf("#%d %s", pr.Number, pr.Title))
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if kit.TouchHover(c, row) {
					row.Background(surf.RowHover)
				}
				stLabel, stBg, stFg := prStateBadgeColors(p, tx, pr)
				row.Children(func() {
					kit.WSPullRequestIcon.StandardView(c, stFg).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, pr.Title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Text(c, fmt.Sprintf("#%d · %s → %s", pr.Number, pr.HeadRefName, pr.BaseRefName)).
							Font(w.host.MonoFontFamily()).FontSize(11).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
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
