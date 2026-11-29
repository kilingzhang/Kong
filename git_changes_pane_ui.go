package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/locales"
	"path"
	"strconv"
	"strings"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) renderGitChangesBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *UIBlock, fadeContent bool, contentPaneW float32) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)
	gp := a.ensureGitChangesPane(blk.ID)

	wl := a.ensureLayout()
	sid, root := a.resolveGitChangesTarget(wl, blk)
	base := strings.TrimSpace(blk.GitChangesBaseRef)
	if base == "" {
		base = "HEAD"
	}
	if gp.rootPath != root || normalizeServerID(gp.serverID) != normalizeServerID(sid) || gp.baseRef != base || (!gp.hasLoaded && !gp.summaryLoading && gp.summaryErr == "") {
		a.refreshGitChangesPane(blk.ID, false)
	} else if gp.summaryLoading {
		// Pick up cached completion if another surface finished the request.
		sum, loading, errMsg := a.agentGitSummaryForServer(gp.serverID, gp.rootPath, gp.baseRef, false)
		gp.summaryLoading = loading
		if !loading {
			gp.hasLoaded = true
			gp.summary = sum
			gp.summaryErr = errMsg
			a.syncGitChangesSelection(blk.ID, gp)
		}
	}

	if gp.basePickerVal != "" {
		picked := gp.basePickerVal
		gp.basePickerVal = ""
		if picked != blk.GitChangesBaseRef {
			blk.GitChangesBaseRef = picked
			gp.baseRef = picked
			gp.fileDiffs = make(map[string]*gitChangesFileDiffCache)
			gp.splitDrag.diffScroll = ui.ScrollState{}
			a.refreshGitChangesPane(blk.ID, true)
		}
	}

	col := ui.Column(c.Key("git-changes-" + blk.ID)).Fill().MinWidth(0).MinHeight(0)
	if fadeContent {
		col.Opacity(0.75)
	}
	col.Children(func() {
		if gp.rootPath == "" {
			kit.RenderFilePreviewEmptyCard(c, p, kit.DiffIcon, tx.GitChangesNoProject(), "", nil)
			return
		}
		if gp.summaryLoading && !gp.hasLoaded {
			ui.Column(c.Key("changes-loading-" + blk.ID)).Fill().Center().Gap(8).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 16, t.Dark, p, disableMotion)
				ui.Text(c, tx.GitChangesLoading()).FontSize(12.5).TextColor(tones.Secondary)
			})
			return
		}
		if gp.summaryErr != "" && !gp.hasLoaded {
			kit.RenderFilePreviewEmptyCard(c, p, kit.StatusErrorIcon, pathfmt.ShortenHomeInText(gp.summaryErr), "", func() {
				kit.SettingsPrimaryButton(c, "changes-summary-retry-"+blk.ID, p, tx.RemoteRetry()).OnClick(func() {
					a.refreshGitChangesPane(blk.ID, true)
				})
			})
			return
		}
		if !gp.summary.IsRepo {
			kit.RenderFilePreviewEmptyCard(c, p, kit.AgentBranchIcon, tx.WorkspaceNotGitRepo(), "", nil)
			return
		}

		rc := &gitChangesRenderCtx{
			t: t, p: p, m: m, tx: tx, tones: tones, surf: surf,
			wl: wl, blk: blk, gp: gp, contentPaneW: contentPaneW,
			disableMotion: disableMotion, touchUI: a.useTouchUI(c),
		}
		a.renderGitChangesSummaryBar(c, rc)

		if len(gp.summary.Files) == 0 {
			ui.Column(c.Key("changes-clean-" + blk.ID)).Fill().Center().Padding(24).Gap(8).Children(func() {
				kit.StatusDoneIcon.StandardView(c, p.Success)
				ui.Text(c, tx.GitChangesCleanTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.GitChangesCleanDesc()).FontSize(12).TextColor(tones.Secondary).TextAlign(ui.Center)
			})
			return
		}

		rc.sideBySide = contentPaneW >= 720
		a.computeGitChangesSplitGeometry(c, rc)
		if rc.sideBySide {
			ui.Row(c.Key("changes-split-" + blk.ID)).Grow(1).MinHeight(0).FillWidth().Children(func() {
				fileContainer := ui.Box(c.Key("changes-file-pane-" + blk.ID))
				a.renderGitChangesFileList(c, fileContainer, rc)
				if surf.HeaderHairline.A > 0 {
					ui.Box(c).Width(0.5).FillHeight().Shrink(0).Background(surf.HeaderHairline)
				}
				diffContainer := ui.Column(c.Key("changes-diff-pane-" + blk.ID))
				a.renderGitChangesDiffBody(c, diffContainer, rc)
			})
		} else {
			a.renderGitChangesStackedSplit(c, rc)
		}
		a.renderDiffReviewEditorModal(c, p, tones, tx, blk)
		if a.rightPanelOwningSubBlock(blk.ID) == "" {
			a.renderPanelSelectionOverlay(c, col, panelSelectionOverlayArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, surfaceKey: "changes-" + gp.selectedPath})
		}
	})
	_ = time.Now // keep import cleanly aligned if future timestamps are shown
}

type gitChangesRenderCtx struct {
	t                 *ui.Theme
	p                 kit.Palette
	m                 kit.UIMetrics
	tx                locales.Messages
	tones             agentTones
	surf              kit.AgentSurfaceSpec
	wl                *workspaceLayout
	blk               *UIBlock
	gp                *gitChangesPane
	contentPaneW      float32
	minFileListH      float32
	expandedFileListH float32
	stackedFileListH  float32
	maxDragFileListH  float32
	disableMotion     bool
	touchUI           bool
	sideBySide        bool
	canResizeFileList bool
}

func (a *app) computeGitChangesSplitGeometry(c *ui.Context, rc *gitChangesRenderCtx) {
	blk, gp, touchUI := rc.blk, rc.gp, rc.touchUI
	stackH := gp.splitDrag.stackHandle.Bounds(c).H
	if stackH <= 0 {
		if blk.lastBounds.H > 0 {
			stackH = max(float32(0), blk.lastBounds.H-64)
		} else if _, winH := c.Size(); winH > 0 {
			stackH = max(float32(0), winH-120)
		}
	}
	minFileListH, maxFileListH := gitChangesFileListBounds(stackH, touchUI)
	naturalFileListH := gitChangesFileListNaturalH(len(gp.summary.Files), touchUI)
	desiredFileListH := a.gitChangesDesiredFileListH(blk, gp)
	clampedListCapH := min(maxFileListH, max(minFileListH, desiredFileListH))
	expandedFileListH := min(clampedListCapH, naturalFileListH)
	stackedFileListH := expandedFileListH
	if gp.splitDrag.filesCollapsed {
		stackedFileListH = 0
	}
	maxDragFileListH := min(maxFileListH, max(minFileListH, naturalFileListH))
	canResize := !rc.sideBySide && !gp.splitDrag.filesCollapsed && maxDragFileListH > minFileListH+1
	if !canResize {
		gp.splitDrag.fileListDragging = false
		gp.splitDrag.fileListDragTotal = 0
	}
	rc.minFileListH = minFileListH
	rc.expandedFileListH = expandedFileListH
	rc.stackedFileListH = stackedFileListH
	rc.maxDragFileListH = maxDragFileListH
	rc.canResizeFileList = canResize
}

func (a *app) renderGitChangesSummaryBar(c *ui.Context, rc *gitChangesRenderCtx) {
	t, p, tx, tones, surf := rc.t, rc.p, rc.tx, rc.tones, rc.surf
	wl, blk, gp, disableMotion := rc.wl, rc.blk, rc.gp, rc.disableMotion
	// Summary bar: comparison base selector, totals, and quick Commit button.
	ui.Row(c.Key("changes-bar-"+blk.ID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		effBase := gp.summary.EffectiveBase
		if effBase == "" {
			effBase = gp.baseRef
		}
		if effBase == "" {
			effBase = "HEAD"
		}
		baseDisplay := effBase
		if effBase == "HEAD" {
			baseDisplay = tx.GitChangesBaseHead()
		}
		touchUI := a.useTouchUI(c)
		a.renderGitChangesBaseSelector(c, rc, effBase, baseDisplay)

		ui.Text(c, tx.FilePreviewPatchFiles(gp.summary.ChangedFiles)).FontSize(11.5).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
		ui.Text(c, "+"+formatGitStatCount(gp.summary.TotalAdditions)).FontSize(11.5).FontWeight(500).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
		ui.Text(c, "-"+formatGitStatCount(gp.summary.TotalDeletions)).FontSize(11.5).FontWeight(500).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
		ui.Box(c).Grow(1)

		if gp.summaryLoading {
			kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, disableMotion)
		}

		if a.rightPanelOwningSubBlock(blk.ID) != "" {
			tbBtnSize := float32(22)
			if touchUI {
				tbBtnSize = 38
			}
			wrapTone := tones.Secondary
			if gp.softWrap {
				wrapTone = p.Accent
			}
			wrapBtn := ui.ButtonBase(c.Key("changes-rp-wrap-"+blk.ID)).Size(tbBtnSize, tbBtnSize).Radius(8).Center().Shrink(0).
				Label(tx.FilePreviewToggleWrap()).Tooltip(tx.FilePreviewToggleWrap())
			if gp.softWrap {
				wrapBtn.Background(p.AccentContainer)
			} else if wrapBtn.Pressed() {
				wrapBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, wrapBtn) {
				wrapBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, wrapBtn, 0.92, disableMotion)
			wrapBtn.Children(func() { kit.WrapLinesIcon.ActionView(c, wrapTone) })
			wrapBtn.OnClick(func() {
				a.touchHapticSelection(c)
				gp.softWrap = !gp.softWrap
				c.Services().Invalidate()
			})

			refBtn := ui.ButtonBase(c.Key("changes-rp-ref-"+blk.ID)).Size(tbBtnSize, tbBtnSize).Radius(8).Center().Shrink(0).
				Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
			if refBtn.Pressed() {
				refBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, refBtn) {
				refBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, refBtn, 0.92, disableMotion)
			refBtn.Children(func() { kit.RefreshIcon.ActionView(c, tones.Secondary) })
			refBtn.OnClick(func() {
				a.touchHapticLight(c)
				a.refreshGitChangesPane(blk.ID, true)
			})
		}

		if len(gp.summary.Files) > 0 || gp.summary.Ahead > 0 {
			var ownerChat *UIBlock
			if win := wl.windowContainingBlock(blk.ID); win != nil {
				ownerChat = a.owningChatBlockInWindow(win, blk)
				if ownerChat == nil {
					ownerChat = a.primaryChatBlockInWindow(win)
				}
			}
			if ownerChat != nil {
				actMode := prefs.NormalizeDefaultGitAction(a.prefs.Interface.DefaultGitAction)
				actLabel := a.gitActionLabel(tx, actMode)
				actBtn := agentReqGhostButton(c, agentReqButtonOpts{
					Palette: p, Surface: surf,
					Key: "changes-commit-" + blk.ID, Label: actLabel,
					DisableMotion: disableMotion,
					OnClick: func() {
						a.openAgentWorkspaceGitAction(c, ownerChat.ID, actMode)
					},
				})
				actBtn.Padding(0, 8).Background(p.AccentContainer).Children(func() {
					ui.Text(c, actLabel).FontSize(11).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
				})
			}
		}
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}

}

func (a *app) renderGitChangesBaseSelector(c *ui.Context, rc *gitChangesRenderCtx, effBase, baseDisplay string) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, gp, disableMotion := rc.blk, rc.gp, rc.disableMotion
	if kit.IsPhoneWorkspace(c) {
		baseBtn := ui.ButtonBase(c.Key("changes-base-sheet-btn-"+blk.ID)).
			Height(a.touchControlSize(c, 28)).Padding(0, 10).Radius(8).Gap(5).
			AlignItems(ui.Center).Shrink(1).MinWidth(0).Role(ui.RolePopUpButton).
			Label(tx.GitChangesBasePrefix(baseDisplay))
		if baseBtn.Pressed() {
			baseBtn.Background(p.Pressed)
		} else {
			baseBtn.Background(surf.SegmentTrackBg)
		}
		kit.ApplyTouchPressScale(c, baseBtn, 0.96, disableMotion)
		baseBtn.Children(func() {
			kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, tx.GitChangesBasePrefix(baseDisplay)).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			kit.WSChevronDownIcon.StandardView(c, tones.Tertiary).Shrink(0)
		})
		baseBtn.OnClick(func() {
			a.touchHapticSelection(c)
			gp.baseSheetOpen = true
		})
		kit.PhonePopoverOrSheet(c, baseBtn, kit.PhonePopoverSheetOpts{Key: "changes-base-sheet-" + blk.ID, Open: &gp.baseSheetOpen, Title: tx.GitChangesBasePrefix(baseDisplay),
			SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(panel ui.Element, _ bool) {
			ui.Scroll(c.Key("changes-base-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Gap(3).Padding(4, 0, 8, 0).Children(func() {
					seen := map[string]bool{}
					addBaseOpt := func(val, label string) {
						if val == "" || seen[val] {
							return
						}
						seen[val] = true
						active := val == effBase
						it := ui.ButtonBase(c.Key("changes-base-opt-"+blk.ID+"-"+val)).
							FillWidth().Height(44).Padding(0, 12).Radius(10).Gap(8).
							AlignItems(ui.Center).Label(label).AccessSelected(active)
						if it.Pressed() {
							it.Background(p.Pressed)
						} else if active {
							it.Background(surf.RowSelected)
						}
						kit.ApplyTouchPressScale(c, it, 0.98, disableMotion)
						it.Children(func() {
							kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
							ui.Text(c, label).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if active {
								kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
							}
						})
						it.OnClick(func() {
							a.touchHapticSelection(c)
							gp.basePickerVal = val
							gp.baseSheetOpen = false
							c.Invalidate()
						})
					}
					addBaseOpt("HEAD", tx.GitChangesBaseHead())
					if gp.summary.DefaultBranch != "" && gp.summary.DefaultBranch != "HEAD" {
						addBaseOpt(gp.summary.DefaultBranch, gp.summary.DefaultBranch)
					}
					for _, br := range gp.branches {
						if !br.Remote {
							addBaseOpt(br.Name, br.Name)
						}
					}
				})
			})
		})
	} else {
		baseSel := ui.SelectBase(c, &gp.basePickerVal)
		baseBtn := baseSel.Trigger
		baseBtn.Height(a.touchControlSize(c, 24)).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).
			Label(tx.GitChangesBasePrefix(baseDisplay))
		if baseBtn.Pressed() {
			baseBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, baseBtn) {
			baseBtn.Background(p.Hover)
		} else {
			baseBtn.Background(surf.SegmentTrackBg)
		}
		baseBtn.Children(func() {
			kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, tx.GitChangesBasePrefix(baseDisplay)).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			kit.WSChevronDownIcon.StandardView(c, tones.Tertiary).Shrink(0)
		})
		baseSel.Popup(func(panel ui.Element) {
			panel.Margin(4, 0, 0, 0).Padding(4).Radius(10).MinWidth(180).MaxHeight(260).
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.24))
			ui.Scroll(c.Key("git-changes-base-popup-scroll")).Shrink(1).MinHeight(0).Children(func() {
				seen := map[string]bool{}
				addBaseOpt := func(val, label string) {
					if val == "" || seen[val] {
						return
					}
					seen[val] = true
					it := baseSel.Item(val).Row().AlignItems(ui.Center).Gap(8).Height(kit.WorkspaceControlSize(c, 26)).Padding(0, 12, 0, 10).Radius(5).Label(label)
					if it.Highlighted() {
						it.Background(surf.RowSelected)
					}
					it.Children(func() {
						ui.Text(c, label).FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if val == effBase {
							kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
						}
					})
				}
				addBaseOpt("HEAD", tx.GitChangesBaseHead())
				if gp.summary.DefaultBranch != "" && gp.summary.DefaultBranch != "HEAD" {
					addBaseOpt(gp.summary.DefaultBranch, gp.summary.DefaultBranch)
				}
				for _, br := range gp.branches {
					if !br.Remote {
						addBaseOpt(br.Name, br.Name)
					}
				}
			})
		})
	}

}

func (a *app) renderGitChangesFileList(c *ui.Context, container ui.Element, rc *gitChangesRenderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, gp := rc.blk, rc.gp
	sideBySide, touchUI, disableMotion := rc.sideBySide, rc.touchUI, rc.disableMotion
	expandedFileListH, stackedFileListH := rc.expandedFileListH, rc.stackedFileListH
	if !gp.summaryLoading {
		gp.refresh.Refreshing = false
	}
	if sideBySide {
		container.Width(250).FillHeight().Shrink(0)
	} else {
		var openProg float32
		if gp.splitDrag.fileListDragging || disableMotion {
			openProg = container.Jump("changes-files-open", kit.BoolToFloat(!gp.splitDrag.filesCollapsed))
		} else {
			openProg = a.agentProgress(container, "changes-files-open", !gp.splitDrag.filesCollapsed, c)
		}
		liveH := expandedFileListH * openProg
		container.FillWidth().Height(liveH).ClipY().Shrink(0)
		if openProg < 0.999 {
			container.Opacity(openProg)
		}
		if gp.splitDrag.filesCollapsed && openProg <= 0.01 {
			return
		}
	}
	container.Children(func() {
		sc := ui.Scroll(c.Key("changes-files-"+blk.ID)).TrackScroll(&gp.splitDrag.fileListScroll).ScrollbarAxes(false, true).Fill()
		if touchUI && sc.PullToRefresh(&gp.refresh) {
			a.refreshGitChangesPane(blk.ID, true)
			if !gp.summaryLoading {
				gp.refresh.Refreshing = false
			}
		}
		scViewH := sc.LayoutBounds().H
		if !sideBySide {
			scViewH = max(scViewH, stackedFileListH)
		}
		sc.Children(func() {
			ui.Column(c).FillWidth().Padding(6).Gap(2).Children(func() {
				fileRowH := float32(28)
				fileNameFont := float32(12)
				if touchUI {
					fileRowH = 44
					fileNameFont = 13.5
				}
				firstFile, lastFile, topPadH, botPadH, virtual := kit.VirtualRowRange(gp.splitDrag.fileListScroll.Y, scViewH, 6, fileRowH, 2, len(gp.summary.Files), max(200, scViewH*0.6))
				if virtual && firstFile == lastFile {
					if topPadH > 0 {
						ui.Box(c.Key("changes-files-vpad-all-" + blk.ID)).FillWidth().Height(topPadH).Shrink(0)
					}
					return
				}
				if topPadH > 0 {
					ui.Box(c.Key("changes-files-vpad-top-" + blk.ID)).FillWidth().Height(topPadH).Shrink(0)
				}
				for i := firstFile; i < lastFile; i++ {
					fileItem := gp.summary.Files[i]
					selected := fileItem.Path == gp.selectedPath
					dirPart := path.Dir(fileItem.Path)
					if dirPart == "." {
						dirPart = ""
					}
					baseName := path.Base(fileItem.Path)
					row := ui.ButtonBase(c.Key("changes-file-"+blk.ID+"-"+strconv.Itoa(i))).
						FillWidth().Height(fileRowH).Padding(0, 10).Radius(8).Gap(7).AlignItems(ui.Center).
						Label(fileItem.Path).AccessSelected(selected)
					if selected {
						row.Background(surf.RowSelected)
					} else if row.Pressed() {
						row.Background(p.Pressed)
					} else if kit.TouchHover(c, row) {
						row.Background(surf.RowHover)
					}
					kit.ApplyTouchPressScale(c, row, 0.98, disableMotion)
					stBg, stFg := gitChangeStatusColors(p, fileItem.Status)
					row.Children(func() {
						ui.Box(c).Size(17, 17).Radius(4).Center().Shrink(0).Background(stBg).Children(func() {
							ui.Text(c, fileItem.Status).FontSize(10).FontWeight(700).TextColor(stFg).SingleLine()
						})
						ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, baseName).FontSize(fileNameFont).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
							if dirPart != "" {
								ui.Text(c, dirPart).FontSize(11).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
							}
						})
						if fileItem.Binary {
							ui.Text(c, tx.GitChangesBinaryBadge()).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						} else {
							if fileItem.Additions > 0 {
								ui.Text(c, "+"+formatGitStatCount(fileItem.Additions)).FontSize(11).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
							}
							if fileItem.Deletions > 0 {
								ui.Text(c, "-"+formatGitStatCount(fileItem.Deletions)).FontSize(11).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
							}
						}
					})
					row.OnClick(func() {
						a.touchHapticSelection(c)
						if gp.selectedPath != fileItem.Path {
							gp.selectedPath = fileItem.Path
							gp.splitDrag.diffScroll = ui.ScrollState{}
						}
						if !sideBySide && touchUI && len(gp.summary.Files) > 1 {
							gp.splitDrag.filesCollapsed = true
						}
						a.ensureGitChangesFileDiff(blk.ID, gp, fileItem.Path, fileItem.Status == "U")
					})
				}
				if botPadH > 0 {
					ui.Box(c.Key("changes-files-vpad-bot-" + blk.ID)).FillWidth().Height(botPadH).Shrink(0)
				}
			})
		})
	})
}
