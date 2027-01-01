package gitpanel

import (
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderBlock renders the Git Changes split view (summary bar, file list, diff body, and review UI).
func (c *Controller) RenderBlock(ctx *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, fadeContent bool, contentPaneW float32) {
	tx := c.host.Tx(ctx)
	tones := c.host.AgentChatTones(t, p)
	surf := c.host.AgentSurfaces(t, p)
	disableMotion := c.host.MotionDisabled(ctx)
	gp := c.EnsurePane(blockID)

	sid, root, rawBase, ok := c.host.ResolveTarget(blockID)
	base := strings.TrimSpace(rawBase)
	if base == "" {
		base = "HEAD"
	}
	normSID := c.host.NormalizeServerID(sid)
	if ok && (gp.RootPath != root || c.host.NormalizeServerID(gp.ServerID) != normSID || gp.BaseRef != base || (!gp.HasLoaded && !gp.SummaryLoading && gp.SummaryErr == "")) {
		c.RefreshPane(blockID, false)
	} else if gp.SummaryLoading {
		sum, loading, errMsg := c.host.GitSummary(gp.ServerID, gp.RootPath, gp.BaseRef, false)
		gp.SummaryLoading = loading
		if !loading {
			gp.SummaryErr = errMsg
			if errMsg == "" {
				gp.HasLoaded = true
				gp.Summary = sum
				c.syncSelection(blockID, gp)
			}
		}
	}

	if gp.basePickerVal != "" {
		picked := gp.basePickerVal
		gp.basePickerVal = ""
		if picked != rawBase {
			c.host.SetBlockBaseRef(blockID, picked)
			gp.BaseRef = picked
			gp.dropDiffs()
			gp.SplitDrag.DiffScroll = ui.ScrollState{}
			c.RefreshPane(blockID, true)
		}
	}

	col := ui.Column(ctx.Key("git-changes-" + blockID)).Fill().MinWidth(0).MinHeight(0)
	if fadeContent {
		kit.DimPane(ctx, col, 0.75)
	}
	col.Children(func() {
		if gp.RootPath == "" {
			kit.RenderFilePreviewEmptyCard(ctx, p, kit.DiffIcon, tx.GitChangesNoProject(), "", nil)
			return
		}
		if gp.SummaryLoading && !gp.HasLoaded {
			kit.ShowLoadingLate(ctx, ui.Column(ctx.Key("changes-loading-"+blockID)).Fill().Center().Gap(8)).Children(func() {
				kit.RenderPixelOrbitSpinner(ctx, 16, t.Dark, p, disableMotion)
				ui.Text(ctx, tx.GitChangesLoading()).FontSize(kit.FontBody).TextColor(tones.Secondary)
			})
			return
		}
		if gp.SummaryErr != "" && !gp.HasLoaded {
			kit.RenderFilePreviewEmptyCard(ctx, p, kit.StatusErrorIcon, pathfmt.ShortenHomeInText(gp.SummaryErr), "", func() {
				kit.SettingsPrimaryButton(ctx, "changes-summary-retry-"+blockID, p, tx.RemoteRetry()).OnClick(func() {
					c.RefreshPane(blockID, true)
				})
			})
			return
		}
		if !gp.Summary.IsRepo {
			kit.RenderFilePreviewEmptyCard(ctx, p, kit.AgentBranchIcon, tx.WorkspaceNotGitRepo(), "", nil)
			return
		}
		if gp.SummaryErr != "" {
			errBg := surf.PopoverBg
			errBg.A = 255
			errBg = errBg.Mix(p.Danger, kit.MapBoolFloat(t.Dark, 0.11, 0.06))
			errBg.A = 255
			ui.Row(ctx.Key("changes-summary-err-banner-"+blockID)).FillWidth().MinHeight(kit.NoticeRowHeight(ctx)).
				Padding(4, 10, 4, 12).Gap(8).
				AlignItems(ui.Center).Background(errBg).
				BorderWidth(0, 0, 0.5, 0).BorderColor(p.Danger.Alpha(kit.MapBoolFloat(t.Dark, 0.36, 0.30))).Shrink(0).Children(func() {
				kit.StatusErrorIcon.StandardView(ctx, p.Danger).Shrink(0)
				ui.Text(ctx, pathfmt.ShortenHomeInText(gp.SummaryErr)).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				kit.NoticeActionButton(ctx, kit.NoticeActionButtonOpts{
					Palette:       p,
					CardBorder:    tones.CardBorder,
					Key:           "changes-summary-banner-retry-" + blockID,
					Label:         tx.RemoteRetry(),
					Variant:       kit.NoticeActionDangerTint,
					DisableMotion: disableMotion,
					OnClick: func() {
						c.RefreshPane(blockID, true)
					},
				})
			})
		}

		rc := &renderCtx{
			t: t, p: p, tx: tx, tones: tones, surf: surf,
			blockID: blockID, gp: gp, contentPaneW: contentPaneW,
			disableMotion: disableMotion, touchUI: c.host.UseTouchUI(ctx),
		}
		c.renderSummaryBar(ctx, rc)

		if len(gp.Summary.Files) == 0 {
			ui.Column(ctx.Key("changes-clean-" + blockID)).Fill().Center().Padding(24).Gap(8).Children(func() {
				kit.StatusDoneIcon.StandardView(ctx, p.Success)
				ui.Text(ctx, tx.GitChangesCleanTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(ctx, tx.GitChangesCleanDesc()).FontSize(kit.FontLabel).TextColor(tones.Secondary).TextAlign(ui.Center)
			})
			return
		}

		rc.sideBySide = contentPaneW >= 720
		c.computeSplitGeometry(ctx, rc)
		if rc.sideBySide {
			ui.Row(ctx.Key("changes-split-" + blockID)).Grow(1).MinHeight(0).FillWidth().Children(func() {
				fileContainer := ui.Box(ctx.Key("changes-file-pane-" + blockID))
				c.renderFileList(ctx, fileContainer, rc)
				if surf.HeaderHairline.A > 0 {
					ui.Box(ctx).Width(0.5).FillHeight().Shrink(0).Background(surf.HeaderHairline)
				}
				diffContainer := ui.Column(ctx.Key("changes-diff-pane-" + blockID))
				c.renderDiffBody(ctx, diffContainer, rc)
			})
		} else {
			c.renderStackedSplit(ctx, rc)
		}
		c.renderReviewEditorModal(ctx, ReviewEditorModalArgs{Palette: p, Tones: tones, Tx: tx, BlockID: blockID})
		if !c.host.IsRightPanelSubBlock(blockID) {
			c.host.RenderSelectionOverlay(ctx, col, SelectionOverlayArgs{
				Theme:      t,
				Palette:    p,
				Tones:      tones,
				Tx:         tx,
				BlockID:    blockID,
				SurfaceKey: "changes-" + gp.SelectedPath,
			})
		}
	})
	_ = time.Now
}

type renderCtx struct {
	t                 *ui.Theme
	p                 kit.Palette
	tx                locales.Messages
	tones             kit.AgentTones
	surf              kit.AgentSurfaceSpec
	blockID           string
	gp                *Pane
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

func (c *Controller) computeSplitGeometry(ctx *ui.Context, rc *renderCtx) {
	blockID, gp, touchUI := rc.blockID, rc.gp, rc.touchUI
	stackH := gp.SplitDrag.StackHandle.Bounds(ctx).H
	if stackH <= 0 {
		if lastH := c.host.BlockLastHeight(blockID); lastH > 0 {
			stackH = max(float32(0), lastH-64)
		} else if _, winH := ctx.Size(); winH > 0 {
			stackH = max(float32(0), winH-120)
		}
	}
	minListH, maxListH := fileListBounds(stackH, touchUI)
	naturalListH := fileListNaturalH(len(gp.Summary.Files), touchUI)
	desiredListH := c.desiredFileListH(blockID, gp)
	clampedCapH := min(maxListH, max(minListH, desiredListH))
	expandedListH := min(clampedCapH, naturalListH)
	stackedListH := expandedListH
	if gp.SplitDrag.FilesCollapsed {
		stackedListH = 0
	}
	maxDragListH := min(maxListH, max(minListH, naturalListH))
	canResize := !rc.sideBySide && !gp.SplitDrag.FilesCollapsed && maxDragListH > minListH+1
	if !canResize {
		gp.SplitDrag.fileListDragging = false
		gp.SplitDrag.fileListMoving = false
	}
	rc.minFileListH = minListH
	rc.expandedFileListH = expandedListH
	rc.stackedFileListH = stackedListH
	rc.maxDragFileListH = maxDragListH
	rc.canResizeFileList = canResize
}

func (c *Controller) renderSummaryBar(ctx *ui.Context, rc *renderCtx) {
	t, p, tx, tones, surf := rc.t, rc.p, rc.tx, rc.tones, rc.surf
	blockID, gp, disableMotion := rc.blockID, rc.gp, rc.disableMotion
	touchUI := c.host.UseTouchUI(ctx)
	barPadY, barPadX, barGap := float32(8), float32(12), float32(8)
	if touchUI && kit.IsPhoneWorkspace(ctx) {
		barPadY, barPadX, barGap = 7, 10, 6
	}
	ui.Row(ctx.Key("changes-bar-"+blockID)).FillWidth().Padding(barPadY, barPadX).Gap(barGap).AlignItems(ui.Center).Children(func() {
		effBase := gp.Summary.EffectiveBase
		if effBase == "" {
			effBase = gp.BaseRef
		}
		if effBase == "" {
			effBase = "HEAD"
		}
		baseDisplay := effBase
		if effBase == "HEAD" {
			baseDisplay = tx.GitChangesBaseHead()
		}
		c.renderBaseSelector(ctx, rc, effBase, baseDisplay)

		ui.Text(ctx, tx.FilePreviewPatchFiles(gp.Summary.ChangedFiles)).FontSize(kit.FontLabel).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
		ui.Text(ctx, "+"+kit.FormatGitStatCount(gp.Summary.TotalAdditions)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
		ui.Text(ctx, "-"+kit.FormatGitStatCount(gp.Summary.TotalDeletions)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
		ui.Box(ctx).Grow(1).MinWidth(0)

		if gp.SummaryLoading {
			kit.RenderPixelOrbitSpinner(ctx, 12, t.Dark, p, disableMotion)
		}

		if c.host.IsRightPanelSubBlock(blockID) || kit.IsPhoneWorkspace(ctx) {
			tbBtnSize := float32(22)
			if touchUI {
				tbBtnSize = 36
				if kit.IsPhoneWorkspace(ctx) {
					tbBtnSize = 32
				}
			}
			wrapTone := tones.Secondary
			if gp.SoftWrap {
				wrapTone = p.Accent
			}
			wrapBtn := ui.ButtonBase(ctx.Key("changes-rp-wrap-"+blockID)).Size(tbBtnSize, tbBtnSize).Radius(8).Center().Shrink(0).
				Label(tx.FilePreviewToggleWrap()).Tooltip(tx.FilePreviewToggleWrap())
			if gp.SoftWrap {
				wrapBtn.Background(p.AccentContainer)
			} else if wrapBtn.Pressed() {
				wrapBtn.Background(p.Pressed)
			} else if kit.TouchHover(ctx, wrapBtn) {
				wrapBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(ctx, wrapBtn, 0.92, disableMotion)
			wrapBtn.Children(func() { kit.WrapLinesIcon.ActionView(ctx, wrapTone) })
			wrapBtn.OnClick(func() {
				c.host.TouchHapticSelection(ctx)
				gp.SoftWrap = !gp.SoftWrap
				ctx.Services().Invalidate()
			})

			refBtn := ui.ButtonBase(ctx.Key("changes-rp-ref-"+blockID)).Size(tbBtnSize, tbBtnSize).Radius(8).Center().Shrink(0).
				Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
			if refBtn.Pressed() {
				refBtn.Background(p.Pressed)
			} else if kit.TouchHover(ctx, refBtn) {
				refBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(ctx, refBtn, 0.92, disableMotion)
			refBtn.Children(func() { kit.RefreshIcon.ActionView(ctx, tones.Secondary) })
			refBtn.OnClick(func() {
				c.host.TouchHapticLight(ctx)
				c.RefreshPane(blockID, true)
			})
		}

		if len(gp.Summary.Files) > 0 || gp.Summary.Ahead > 0 {
			c.host.RenderSummaryActionButton(ctx, p, surf, tx, blockID, disableMotion)
		}
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(ctx).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}
}

func (c *Controller) renderBaseSelector(ctx *ui.Context, rc *renderCtx, effBase, baseDisplay string) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blockID, gp, disableMotion := rc.blockID, rc.gp, rc.disableMotion
	if kit.IsPhoneWorkspace(ctx) {
		baseBtn := ui.ButtonBase(ctx.Key("changes-base-sheet-btn-"+blockID)).
			Height(c.host.TouchControlSize(ctx, 28)).Padding(0, 10).Radius(8).Gap(5).
			AlignItems(ui.Center).Shrink(1).MinWidth(0).Role(ui.RolePopUpButton).
			Label(tx.GitChangesBasePrefix(baseDisplay))
		if baseBtn.Pressed() {
			baseBtn.Background(p.Pressed)
		} else {
			baseBtn.Background(surf.SegmentTrackBg)
		}
		kit.ApplyTouchPressScale(ctx, baseBtn, 0.96, disableMotion)
		baseBtn.Children(func() {
			kit.AgentBranchIcon.StandardView(ctx, tones.Secondary).Shrink(0)
			ui.Text(ctx, tx.GitChangesBasePrefix(baseDisplay)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			kit.WSChevronDownIcon.StandardView(ctx, tones.Tertiary).Shrink(0)
		})
		baseBtn.OnClick(func() {
			c.host.TouchHapticSelection(ctx)
			gp.baseSheetOpen = true
		})
		kit.PhonePopoverOrSheet(ctx, baseBtn, kit.PhonePopoverSheetOpts{Key: "changes-base-sheet-" + blockID, Open: &gp.baseSheetOpen, Title: tx.GitChangesBasePrefix(baseDisplay),
			SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(panel ui.Element, _ bool) {
			ui.Scroll(ctx.Key("changes-base-scroll-" + blockID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(ctx).FillWidth().Gap(3).Padding(4, 0, 8, 0).Children(func() {
					seen := map[string]bool{}
					addBaseOpt := func(val, label string) {
						if val == "" || seen[val] {
							return
						}
						seen[val] = true
						active := val == effBase
						it := ui.ButtonBase(ctx.Key("changes-base-opt-"+blockID+"-"+val)).
							FillWidth().Height(44).Padding(0, 12).Radius(10).Gap(8).
							AlignItems(ui.Center).Label(label).AccessSelected(active)
						if it.Pressed() {
							it.Background(p.Pressed)
						} else if active {
							it.Background(surf.RowSelected)
						}
						kit.ApplyTouchPressScale(ctx, it, 0.98, disableMotion)
						it.Children(func() {
							kit.AgentBranchIcon.StandardView(ctx, tones.Secondary).Shrink(0)
							ui.Text(ctx, label).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if active {
								kit.CheckIcon.StandardView(ctx, p.Accent).Shrink(0)
							}
						})
						it.OnClick(func() {
							c.host.TouchHapticSelection(ctx)
							gp.basePickerVal = val
							gp.baseSheetOpen = false
							ctx.Invalidate()
						})
					}
					addBaseOpt("HEAD", tx.GitChangesBaseHead())
					if gp.Summary.DefaultBranch != "" && gp.Summary.DefaultBranch != "HEAD" {
						addBaseOpt(gp.Summary.DefaultBranch, gp.Summary.DefaultBranch)
					}
					for _, br := range gp.Branches {
						if !br.Remote {
							addBaseOpt(br.Name, br.Name)
						}
					}
				})
			})
		})
	} else {
		baseSel := ui.SelectBase(ctx, &gp.basePickerVal)
		baseBtn := baseSel.Trigger
		baseBtn.Height(c.host.TouchControlSize(ctx, 24)).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).
			Label(tx.GitChangesBasePrefix(baseDisplay))
		if baseBtn.Pressed() {
			baseBtn.Background(p.Pressed)
		} else if kit.TouchHover(ctx, baseBtn) {
			baseBtn.Background(p.Hover)
		} else {
			baseBtn.Background(surf.SegmentTrackBg)
		}
		baseBtn.Children(func() {
			kit.AgentBranchIcon.StandardView(ctx, tones.Secondary).Shrink(0)
			ui.Text(ctx, tx.GitChangesBasePrefix(baseDisplay)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			kit.WSChevronDownIcon.StandardView(ctx, tones.Tertiary).Shrink(0)
		})
		baseSel.Popup(func(panel ui.Element) {
			panel.Margin(4, 0, 0, 0).Padding(4).Radius(10).MinWidth(180).MaxHeight(260).
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.24))
			kit.ApplyAttachedPopoverMotion(ctx, panel)
			ui.Scroll(ctx.Key("git-changes-base-popup-scroll")).Shrink(1).MinHeight(0).Children(func() {
				seen := map[string]bool{}
				addBaseOpt := func(val, label string) {
					if val == "" || seen[val] {
						return
					}
					seen[val] = true
					it := baseSel.Item(val).Row().AlignItems(ui.Center).Gap(8).Height(kit.WorkspaceControlSize(ctx, 26)).Padding(0, 12, 0, 10).Radius(5).Label(label)
					if it.Highlighted() {
						it.Background(surf.RowSelected)
					}
					it.Children(func() {
						ui.Text(ctx, label).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if val == effBase {
							kit.CheckIcon.StandardView(ctx, p.Accent).Shrink(0)
						}
					})
				}
				addBaseOpt("HEAD", tx.GitChangesBaseHead())
				if gp.Summary.DefaultBranch != "" && gp.Summary.DefaultBranch != "HEAD" {
					addBaseOpt(gp.Summary.DefaultBranch, gp.Summary.DefaultBranch)
				}
				for _, br := range gp.Branches {
					if !br.Remote {
						addBaseOpt(br.Name, br.Name)
					}
				}
			})
		})
	}
}

func (c *Controller) renderFileList(ctx *ui.Context, container ui.Element, rc *renderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blockID, gp := rc.blockID, rc.gp
	sideBySide, touchUI, disableMotion := rc.sideBySide, rc.touchUI, rc.disableMotion
	expandedListH, stackedListH := rc.expandedFileListH, rc.stackedFileListH
	if !gp.SummaryLoading {
		gp.refresh.Refreshing = false
	}
	if sideBySide {
		container.Width(250).FillHeight().Shrink(0)
	} else {
		var openProg float32
		if gp.SplitDrag.fileListDragging || disableMotion {
			openProg = container.Jump("changes-files-open", kit.BoolToFloat(!gp.SplitDrag.FilesCollapsed))
		} else {
			openProg = c.host.AnimateProgress(container, "changes-files-open", !gp.SplitDrag.FilesCollapsed, ctx)
		}
		liveH := expandedListH * openProg
		container.FillWidth().Height(liveH).ClipY().Shrink(0)
		if openProg < 0.999 {
			container.Opacity(openProg)
		}
		if gp.SplitDrag.FilesCollapsed && openProg <= 0.01 {
			return
		}
	}
	container.Children(func() {
		sc := ui.Scroll(ctx.Key("changes-files-"+blockID)).TrackScroll(&gp.SplitDrag.fileListScroll).ScrollbarAxes(false, true).Fill()
		if touchUI && sc.PullToRefresh(&gp.refresh) {
			c.RefreshPane(blockID, true)
			if !gp.SummaryLoading {
				gp.refresh.Refreshing = false
			}
		}
		scViewH := kit.ScrollViewH(ctx, sc)
		if !sideBySide {
			scViewH = max(scViewH, stackedListH)
		}
		sc.Children(func() {
			ui.Column(ctx).FillWidth().Padding(6).Gap(2).Children(func() {
				fileRowH := float32(28)
				fileNameFont := kit.FontLabel
				if touchUI {
					fileRowH = 44
					fileNameFont = kit.FontReading
				}
				firstFile, lastFile, topPadH, botPadH, virtual := kit.VirtualRowRange(gp.SplitDrag.fileListScroll.Y, scViewH, 6, fileRowH, 2, len(gp.Summary.Files), max(200, scViewH*0.6))
				if virtual && firstFile == lastFile {
					if topPadH > 0 {
						ui.Box(ctx.Key("changes-files-vpad-all-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
					}
					return
				}
				if topPadH > 0 {
					ui.Box(ctx.Key("changes-files-vpad-top-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
				}
				for i := firstFile; i < lastFile; i++ {
					fileItem := gp.Summary.Files[i]
					selected := fileItem.Path == gp.SelectedPath
					dirPart := path.Dir(fileItem.Path)
					if dirPart == "." {
						dirPart = ""
					}
					baseName := path.Base(fileItem.Path)
					row := ui.ButtonBase(ctx.Key("changes-file-"+blockID+"-"+strconv.Itoa(i))).
						FillWidth().Height(fileRowH).Padding(0, 10).Radius(8).Gap(7).AlignItems(ui.Center).
						Label(fileItem.Path).AccessSelected(selected)
					if selected {
						row.Background(surf.RowSelected)
					} else if row.Pressed() {
						row.Background(p.Pressed)
					} else if kit.TouchHover(ctx, row) {
						row.Background(surf.RowHover)
					}
					kit.ApplyTouchPressScale(ctx, row, 0.98, disableMotion)
					stBg, stFg := statusColors(p, fileItem.Status)
					row.Children(func() {
						ui.Box(ctx).Size(17, 17).Radius(4).Center().Shrink(0).Background(stBg).Children(func() {
							ui.Text(ctx, fileItem.Status).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(stFg).SingleLine()
						})
						ui.Row(ctx).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(ctx, baseName).FontSize(fileNameFont).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
							if dirPart != "" {
								ui.Text(ctx, dirPart).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
							}
						})
						if fileItem.Binary {
							ui.Text(ctx, tx.GitChangesBinaryBadge()).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						} else {
							if fileItem.Additions > 0 {
								ui.Text(ctx, "+"+kit.FormatGitStatCount(fileItem.Additions)).FontSize(kit.FontCaption).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
							}
							if fileItem.Deletions > 0 {
								ui.Text(ctx, "-"+kit.FormatGitStatCount(fileItem.Deletions)).FontSize(kit.FontCaption).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
							}
						}
					})
					if fileItem.Status != "D" {
						c.host.AttachFileMenu(ctx, p, row, "changes-file-menu-"+blockID+"-"+fileItem.Path, gp.ServerID, gp.RootPath, fileItem.Path)
					}
					row.OnClick(func() {
						c.host.TouchHapticSelection(ctx)
						if gp.SelectedPath != fileItem.Path {
							gp.SelectedPath = fileItem.Path
							gp.SplitDrag.DiffScroll = ui.ScrollState{}
						}
						if !sideBySide && touchUI && len(gp.Summary.Files) > 1 {
							gp.SplitDrag.FilesCollapsed = true
						}
						c.ensureFileDiff(blockID, gp, fileItem)
					})
				}
				if botPadH > 0 {
					ui.Box(ctx.Key("changes-files-vpad-bot-" + blockID)).FillWidth().Height(botPadH).Shrink(0)
				}
			})
		})
	})
}
