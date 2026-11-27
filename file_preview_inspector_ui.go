package main

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/locales"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// Renderer
// ============================================================================

func (a *app) renderFilePreviewBlock(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, blk *UIBlock, fadeContent bool, paneW float32) {
	tx := a.tx(c)
	services := c.Services()
	fp := a.ensureFilePreviewPane(blk.ID)
	if sid := serverIDForBlock(blk); sid != localServerID && fp.serverID == localServerID {
		fp.serverID = sid
	}
	canOpenShell := a.canOpenInLocalHostShell(fp.serverID)

	root := ui.Column(c.Key("file-preview-root-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)

	var motionOpacity float32 = 1
	if fp.mediaView.entrancePending {
		fp.mediaView.entrancePending = false
		if a.agentMotionDisabled(c) {
			fp.mediaView.entranceAt = time.Time{}
		} else {
			fp.mediaView.entranceAt = c.Now()
		}
	}
	if a.agentMotionDisabled(c) || !a.isDesktopPlatform() {
		fp.mediaView.entranceAt = time.Time{}
	} else if !fp.mediaView.entranceAt.IsZero() {
		elapsed := c.Now().Sub(fp.mediaView.entranceAt)
		const entranceDur = 140 * time.Millisecond
		if elapsed < entranceDur {
			prog := float32(elapsed) / float32(entranceDur)
			if prog < 0 {
				prog = 0
			}
			inv := 1 - prog
			eased := 1 - inv*inv*inv
			motionOpacity = 0.88 + 0.12*eased
			c.After(16 * time.Millisecond)
		} else {
			fp.mediaView.entranceAt = time.Time{}
		}
	}

	root.Children(func() {
		if fadeContent {
			defer a.renderInactivePaneFadeScrim(c, t, p)
		}
		if fp.path == "" {
			a.renderFilePreviewEmptyCard(c, p, tx, folderIcon, tx.FilePreviewPaneTitle(), "", nil)
			return
		}

		// Inspector Subheader Chrome
		ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
		a.renderFilePreviewInspectorBar(c, filePreviewInspectorBarArgs{p: p, m: m, tx: tx, blockID: blk.ID, fp: fp, paneW: paneW})
		ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))

		showTruncated := !fp.isShowingDiff() && fp.truncated &&
			(fp.kind == fileKindCode || fp.kind == fileKindMarkdown ||
				fp.kind == fileKindJSONL || fp.kind == fileKindNotebook ||
				fp.kind == fileKindPatch || fp.kind == fileKindConfig || fp.kind == fileKindEnv ||
				(fp.kind == fileKindCSV && fp.richView.csvPreviewMode) ||
				(fp.kind == fileKindHTML && !fp.richView.htmlPreviewMode))
		notice := ""
		if !fp.isShowingDiff() && fp.kind == fileKindCSV && fp.richView.csvPreviewMode && fp.richView.csvData != nil && fp.richView.csvData.TruncatedRows {
			notice = tx.FilePreviewCSVRowsLimit(filePreviewCSVMaxRows)
		} else if !fp.isShowingDiff() && fp.kind == fileKindCSV && fp.richView.csvPreviewMode && fp.richView.csvData != nil && fp.richView.csvData.TruncatedColumns {
			notice = tx.FilePreviewCSVColumnsLimit(filePreviewCSVMaxCols)
		} else if showTruncated {
			notice = tx.FilePreviewLargeFileNotice("2 MB")
		}
		if notice != "" {
			ui.Row(c.Key("fp-trunc-"+blk.ID)).Height(26).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).
				Background(p.WarningContainer).Children(func() {
				statusErrorIcon.standardView(c, p.WarningOnContainer)
				ui.Text(c, notice).FontSize(11).TextColor(p.WarningOnContainer).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
				if canOpenShell {
					openBtn := ui.ButtonBase(c.Key("fp-trunc-open-"+blk.ID)).Size(20, 20).Radius(5).
						Center().Label(tx.FilePreviewOpenExternal()).Tooltip(tx.FilePreviewOpenExternal())
					if openBtn.Pressed() {
						openBtn.Background(p.WarningOnContainer.Alpha(0.16))
					} else if openBtn.Hovered() {
						openBtn.Background(p.WarningOnContainer.Alpha(0.10))
					}
					openBtn.Children(func() {
						externalOpenIcon.standardView(c, p.WarningOnContainer)
					})
					openBtn.OnClick(func() {
						if a.winLifecycle.runtimeReady {
							go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
						}
					})
				}
			})
			ui.Box(c).Height(0.5).Shrink(0).Background(p.Border)
		}

		bodyWrap := ui.Column(c.Key("fp-body-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
		if motionOpacity < 0.999 {
			// Pure opacity reveal avoids fractional Y Translate forcing every glyph
			// and diff line through CPU raster.(*renderer).transformed.
			bodyWrap.Opacity(motionOpacity)
		}

		bodyWrap.Children(func() {
			switch {
			case fp.isShowingDiff():
				a.renderFilePreviewDiffView(c, t, p, tx, services, blk.ID, fp)

			case fp.loading:
				ui.Column(c.Key("fp-loading-" + blk.ID)).Fill().Center().Gap(8).Children(func() {
					statusWorkingIcon.standardView(c, p.Accent)
					ui.Text(c, tx.FilePreviewLoading()).FontSize(m.SmallFont).TextColor(p.Muted)
				})

			case fp.kind == fileKindNotFound:
				a.renderFilePreviewEmptyCard(c, p, tx, fileDocIcon, tx.FilePreviewNotFoundTitle(), displayHomePath(fp.path)+"\n\n"+tx.FilePreviewNotFoundBody(), nil)

			case fp.kind == fileKindDirectory:
				var dirActions func()
				if canOpenShell {
					dirActions = func() {
						a.renderPreviewShellButton(c, p, "fp-reveal-dir-"+blk.ID, folderIcon, tx.FilePreviewRevealInFinder(), func() {
							if a.winLifecycle.runtimeReady {
								go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
							}
						})
					}
				}
				a.renderFilePreviewEmptyCard(c, p, tx, folderIcon, tx.FilePreviewDirectoryTitle(), displayHomePath(fp.path)+"\n\n"+tx.FilePreviewDirectoryBody(), dirActions)

			case fp.kind == fileKindBinary:
				desc := fmt.Sprintf("%s (%s)\n\n%s", displayHomePath(fp.path), formatByteSize(fp.fileSize), tx.FilePreviewBinaryBody())
				var binActions func()
				if canOpenShell {
					binActions = func() {
						a.renderPreviewShellButton(c, p, "fp-open-bin-"+blk.ID, externalOpenIcon, tx.FilePreviewOpenExternal(), func() {
							if a.winLifecycle.runtimeReady {
								go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
							}
						})
						a.renderPreviewShellButton(c, p, "fp-reveal-bin-"+blk.ID, folderIcon, tx.FilePreviewRevealInFinder(), func() {
							if a.winLifecycle.runtimeReady {
								go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
							}
						})
					}
				}
				a.renderFilePreviewEmptyCard(c, p, tx, fileDocIcon, tx.FilePreviewBinaryTitle(), desc, binActions)

			case fp.kind == fileKindError:
				a.renderFilePreviewEmptyCard(c, p, tx, statusErrorIcon, tx.FilePreviewPaneTitle(), displayHomePath(fp.path)+"\n\n"+displayHomeText(fp.errText), nil)

			case fp.kind == fileKindImage:
				viewW := fp.mediaView.imgViewport.Bounds(c).W
				viewH := fp.mediaView.imgViewport.Bounds(c).H
				if viewW <= 0 {
					viewW = max(float32(120), paneW)
				}
				if viewH <= 0 {
					if blk.lastBounds.H > 0 {
						viewH = max(float32(160), blk.lastBounds.H-80)
					} else if _, winH := c.Size(); winH > 0 {
						viewH = max(float32(160), winH-160)
					}
				}
				imgW, imgH := float32(fp.mediaView.imgW), float32(fp.mediaView.imgH)
				if imgW <= 0 || imgH <= 0 {
					imgW, imgH = ui.ImageSize(fp.mediaView.imgSrc)
				}
				if imgW <= 0 || imgH <= 0 {
					imgW, imgH = 320, 240
				}
				maxW := max(float32(80), min(viewW-76, 640))
				maxH := max(float32(60), min(viewH-76, 460))
				scale := min(maxW/imgW, maxH/imgH)
				if scale > 1 {
					scale = 1
				}
				drawW := max(float32(1), float32(math.Round(float64(imgW*scale))))
				drawH := max(float32(1), float32(math.Round(float64(imgH*scale))))
				ui.Column(c.Key("fp-img-wrap-" + blk.ID)).Fill().Padding(24).Center().
					Bind(&fp.mediaView.imgViewport).Children(func() {
					card := ui.Box(c.Key("fp-img-card-"+blk.ID)).Padding(14).Radius(10).
						Background(p.SurfaceSubtle).Border(0.5, p.Border)
					card.Children(func() {
						src := fp.mediaView.imgSrc
						if src == nil {
							return
						}
						name := filepath.Base(fp.path)
						width, height, size := fp.mediaView.imgW, fp.mediaView.imgH, fp.fileSize
						gifData := fp.mediaView.imgGIF
						btn := ui.ButtonBase(c.Key("fp-img-open-"+blk.ID)).Size(drawW, drawH).
							Label(name).Cursor(ui.CursorZoomIn)
						btn.Children(func() {
							ui.Image(c, src).Fill().Radius(6)
						})
						btn.OnClick(func() {
							a.openImagePreview(name, src, width, height, size, gifData)
						})
					})
				})

			case fp.kind == fileKindAudio:
				a.renderFilePreviewAudioView(c, p, tx, blk.ID, fp)

			case fp.kind == fileKindVideo:
				a.renderFilePreviewVideoView(c, filePreviewViewArgs{t: t, p: p, tx: tx, blockID: blk.ID, fp: fp})

			case fp.kind == fileKindCSV && fp.richView.csvPreviewMode:
				a.renderFilePreviewCSVView(c, filePreviewViewArgs{t: t, p: p, tx: tx, blockID: blk.ID, fp: fp, paneW: paneW})

			case fp.kind == fileKindHTML && fp.richView.htmlPreviewMode:
				a.renderFilePreviewDocView(c, t, p, tx, blk.ID, fp)

			case fp.kind == fileKindPDF:
				a.renderFilePreviewDocView(c, t, p, tx, blk.ID, fp)

			case fp.kind == fileKindJSONL && fp.richView.structuredPreviewMode:
				a.renderJSONLPreviewView(c, p, tx, blk.ID, fp.richView.jsonlData, &fp.richView.jsonlUI)

			case fp.kind == fileKindNotebook && fp.richView.structuredPreviewMode:
				a.renderNotebookPreviewView(c, notebookPreviewViewArgs{
					t: t, p: p, tx: tx, blockID: blk.ID, serverID: fp.serverID, path: fp.path,
					data: fp.richView.notebookData, state: &fp.richView.notebookUI,
				})

			case fp.kind == fileKindPatch && fp.richView.structuredPreviewMode:
				a.renderPatchPreviewView(c, t, p, tx, blk.ID, fp.richView.patchData, &fp.richView.patchUI)

			case fp.kind == fileKindConfig && fp.richView.structuredPreviewMode:
				a.renderConfigPreviewView(c, p, tx, blk.ID, fp.path, fp.richView.configData, &fp.richView.configUI)

			case fp.kind == fileKindEnv:
				a.renderEnvPreviewView(c, p, tx, blk.ID, fp.richView.envData, &fp.richView.envUI, fp.git.Tracked)

			case fp.kind == fileKindSQLite:
				a.renderSQLitePreviewView(c, sqlitePreviewViewArgs{
					t: t, p: p, tx: tx, blockID: blk.ID, path: fp.path,
					data: fp.richView.sqliteData, state: &fp.richView.sqliteUI,
				})

			case fp.kind == fileKindMarkdown && fp.mdView.mdPreviewMode:
				a.renderFilePreviewMarkdownBody(c, filePreviewViewArgs{t: t, p: p, tx: tx, blockID: blk.ID, fp: fp, paneW: paneW})

			case fp.edState.Buffer != nil:
				a.renderFilePreviewCodeView(c, t, p, tx, services, blk.ID, fp)
			}
			if a.rightPanelOwningSubBlock(blk.ID) == "" {
				viewKey := fmt.Sprintf("%s|%v|%v", fp.path, fp.isShowingDiff(), fp.mdView.mdPreviewMode)
				a.renderPanelSelectionOverlay(c, t, p, a.agentChatTones(t, p), tx, blk, nil, bodyWrap, viewKey)
			}
		})

		if fp.isShowingDiff() || fp.kind == fileKindCode || fp.kind == fileKindMarkdown ||
			fp.kind == fileKindImage || fp.kind == fileKindAudio || fp.kind == fileKindVideo ||
			fp.kind == fileKindCSV || fp.kind == fileKindHTML || fp.kind == fileKindPDF ||
			fp.kind == fileKindJSONL || fp.kind == fileKindNotebook || fp.kind == fileKindPatch ||
			fp.kind == fileKindSQLite || fp.kind == fileKindConfig || fp.kind == fileKindEnv {
			ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
			a.renderFilePreviewStatusFooter(c, p, tx, blk.ID, fp)
		}
	})
}

type filePreviewSegItem struct {
	key     string
	label   string
	active  bool
	onClick func()
}

func renderFilePreviewModeSeg(c *ui.Context, p uiPalette, segKey string, items []filePreviewSegItem) {
	if len(items) == 0 {
		return
	}
	seg := ui.Row(c.Key(segKey)).Height(22).Shrink(0).Padding(2).Radius(6).Gap(2).
		Background(p.SurfaceSubtle).Border(0.5, p.Border)
	seg.Children(func() {
		for _, item := range items {
			it := item
			sb := ui.ButtonBase(c.Key(it.key)).Height(18).Padding(0, 8).Radius(4.5).Center().Label(it.label)
			fg := p.Muted
			if it.active {
				sb.Background(p.SurfaceRaised).Border(0.5, p.Border)
				fg = p.Text
			} else if sb.Hovered() {
				sb.Background(p.Hover)
			}
			sb.Children(func() {
				txt := ui.Text(c, it.label).FontSize(11).TextColor(fg).SingleLine()
				if it.active {
					txt.FontWeight(500)
				}
			})
			sb.OnClick(it.onClick)
		}
	})
}

func renderFilePreviewWrapButton(c *ui.Context, p uiPalette, blockID string, tx locales.Messages, fp *filePreviewPane) {
	touch := usesTouchControls(c)
	sz := workspaceControlSize(c, 24)
	r := float32(6)
	if touch {
		sz = max(sz, 40)
		r = 8
	}
	wrapBtn := ui.ButtonBase(c.Key("fp-wrap-"+blockID)).Size(sz, sz).Radius(r).Center().
		Label(tx.FilePreviewToggleWrap()).Tooltip(tx.FilePreviewToggleWrap())
	wrapTone := p.Muted
	if touch {
		if fp.softWrap {
			wrapTone = p.Accent
		} else if wrapBtn.Pressed() {
			wrapBtn.Background(p.Pressed)
		} else if touchHover(c, wrapBtn) {
			wrapBtn.Background(p.Hover)
		}
		applyTouchPressScale(c, wrapBtn, 0.92, c.Preferences().ReduceMotion)
		wrapBtn.Children(func() {
			chip := ui.Box(c).Size(30, 30).Radius(8).Center()
			if fp.softWrap {
				chip.Background(p.Accent.Alpha(0.14)).Border(0.75, p.Accent.Alpha(0.32))
			}
			chip.Children(func() { wrapLinesIcon.actionView(c, wrapTone) })
		})
	} else {
		if fp.softWrap {
			wrapBtn.Background(p.AccentContainer)
			wrapTone = p.AccentOnContainer
		} else if wrapBtn.Pressed() {
			wrapBtn.Background(p.Pressed)
		} else if touchHover(c, wrapBtn) {
			wrapBtn.Background(p.Hover)
		}
		wrapBtn.Children(func() { wrapLinesIcon.actionView(c, wrapTone) })
	}
	wrapBtn.OnClick(func() {
		playTouchHapticSelection(c)
		fp.softWrap = !fp.softWrap
		fp.edState.SoftWrap = fp.softWrap
	})
}

type filePreviewTimedCopyOpts struct {
	p           uiPalette
	now         time.Time
	copiedAt    *time.Time
	key         string
	icon        iconRef
	copyLabel   string
	copiedLabel string
	onCopy      func()
}

func renderFilePreviewTimedCopy(c *ui.Context, o filePreviewTimedCopyOpts) {
	rem := 1500*time.Millisecond - o.now.Sub(*o.copiedAt)
	copied := !o.copiedAt.IsZero() && rem > 0
	if copied {
		c.After(rem)
	}
	label := o.copyLabel
	icon := o.icon
	tone := o.p.Muted
	if copied {
		label = o.copiedLabel
		icon = copiedIcon
		tone = o.p.Success
	}
	leafAction(c, o.p, tone, o.key, icon, label, func() {
		o.onCopy()
		*o.copiedAt = o.now
	})
}

type filePreviewInspectorBarArgs struct {
	p       uiPalette
	m       UIMetrics
	tx      locales.Messages
	blockID string
	fp      *filePreviewPane
	paneW   float32
}

func (a *app) renderFilePreviewInspectorBar(c *ui.Context, args filePreviewInspectorBarArgs) {
	p, tx, blockID, fp, paneW := args.p, args.tx, args.blockID, args.fp, args.paneW
	services := c.Services()
	displayPath := fp.displayPath(tx)
	dirPart, basePart := splitDisplayPath(displayPath, fp.projectRoot)
	hasDiff := fp.hasDiff()
	showingDiff := fp.isShowingDiff()
	onDisk := !fp.loading && fp.kind != fileKindNotFound && fp.kind != fileKindEmpty

	bar := ui.Row(c.Key("fp-inspector-"+blockID)).MinHeight(a.touchControlSize(c, 34)).Shrink(0).Padding(5, 10, 5, 14).
		GapX(8).GapY(3).AlignItems(ui.Center)
	// A narrow touch pane leaves no room for folder crumbs; keep the file name
	// and full-path tooltip instead of squeezing the crumbs to slivers.
	barW := bar.Bounds().W
	if barW <= 0 && paneW > 0 {
		barW = paneW
	}
	compactBar := a.useTouchUI(c) && barW > 0 && barW < 520
	if !compactBar {
		bar.Wrap().AlignContent(ui.Center)
	}
	bar.Children(func() {
		// Breadcrumb path + basename (+ diff badge & counts when attached)
		if hasDiff {
			switch fp.diffView.diffKind {
			case "add":
				agentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
			case "delete":
				agentReqPillBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
			default:
				if fp.diffView.diffMovePath != "" {
					agentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
				}
			}
		}
		if !compactBar && (barW <= 0 || barW >= 430) {
			crumbRow := ui.Row(c.Key("fp-crumb-" + blockID)).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Tooltip(displayHomePath(displayPath))
			crumbRow.Children(func() {
				if labels, dirs := filePreviewCrumbSegments(displayPath, fp.projectRoot); len(labels) > 0 {
					start := 0
					if len(labels) > 3 && !fp.crumbExpanded {
						start = len(labels) - 2
						expand := ui.ButtonBase(c.Key("fp-crumb-expand-"+blockID)).Height(20).Padding(0, 3).Radius(4).
							Center().Shrink(0).Label(tx.FilePreviewCrumbExpand()).Tooltip(displayHomePath(displayPath))
						if expand.Hovered() {
							expand.Background(p.Hover)
						}
						expand.Children(func() {
							ui.Text(c, "…").FontSize(11.5).TextColor(p.Muted).SingleLine()
						})
						expand.OnClick(func() {
							fp.crumbExpanded = true
							c.Services().Invalidate()
						})
						ui.Text(c, "›").FontSize(11.5).TextColor(p.Tertiary).SingleLine().Shrink(0)
					}
					for i := start; i < len(labels); i++ {
						label, dir := labels[i], dirs[i]
						seg := ui.ButtonBase(c.Key("fp-crumb-seg-"+blockID+"-"+strconv.Itoa(i))).Height(20).Padding(0, 3).
							Radius(4).Shrink(1).MinWidth(0).Label(label).Tooltip(displayHomePath(dir))
						if seg.Hovered() {
							seg.Background(p.Hover)
						}
						seg.Children(func() {
							ui.Text(c, label).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
						})
						seg.OnClick(func() {
							a.openExplorerInWorkspaceForServer(blockID, dir, fp.serverID)
						})
						ui.Text(c, "›").FontSize(11.5).TextColor(p.Tertiary).SingleLine().Shrink(0)
					}
				}
			})
		}
		hideDupName := compactBar && (a.compactNavA.phoneWorkspace || a.rightPanelOwningSubBlock(blockID) != "")
		if !hideDupName {
			ui.Text(c, basePart).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().
				Ellipsis("…").MaxWidthPercent(100).MinWidth(0).Shrink(1).Tooltip(displayHomePath(displayPath))
		} else {
			subContext := strings.TrimSuffix(dirPart, "/")
			if subContext == "" && fp.langName != "" {
				subContext = fp.langName
			}
			if subContext != "" {
				ui.Text(c, subContext).Font(a.monoFontFamily()).FontSize(11).TextColor(p.Muted).SingleLine().
					Ellipsis("…").MaxWidthPercent(100).MinWidth(0).Shrink(1).Tooltip(displayHomePath(displayPath))
			}
		}
		if hasDiff {
			monoFont := a.monoFontFamily()
			badgeFont := a.scaledCardMonoFont(10.5)
			if fp.diffView.diffAdditions > 0 {
				ui.Text(c, "+"+strconv.Itoa(fp.diffView.diffAdditions)).Font(monoFont).FontSize(badgeFont).
					TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
			}
			if fp.diffView.diffDeletions > 0 {
				ui.Text(c, "-"+strconv.Itoa(fp.diffView.diffDeletions)).Font(monoFont).FontSize(badgeFont).
					TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		}
		ui.Box(c).Grow(1).MinWidth(0)

		// Target line jump pill
		if fp.targetLine > 0 && !showingDiff {
			chipText := "L" + strconv.Itoa(fp.targetLine)
			jumpTip := tx.FilePreviewJumpTarget(strconv.Itoa(fp.targetLine))
			if fp.targetEndLine > fp.targetLine {
				chipText = fmt.Sprintf("L%d–%d", fp.targetLine, fp.targetEndLine)
				jumpTip = tx.FilePreviewJumpRange(strconv.Itoa(fp.targetLine), strconv.Itoa(fp.targetEndLine))
			}
			pill := ui.ButtonBase(c.Key("fp-jump-"+blockID)).Height(a.touchControlSize(c, 22)).Shrink(0).Padding(0, 8).Radius(11).
				Gap(4).AlignItems(ui.Center).Border(0.5, p.Accent.Alpha(0.28)).
				Label(jumpTip).Tooltip(jumpTip)
			stylePillControl(c, pill, p.Accent, false, a.pillMotionDisabled(c), false)
			pill.Children(func() {
				targetLineIcon.standardView(c, p.AccentOnContainer)
				ui.Text(c, chipText).FontSize(11).FontWeight(600).TextColor(p.AccentOnContainer).FontFeatures("tnum").SingleLine()
			})
			pill.OnClick(func() {
				fp.diffView.diffViewMode = false
				if fp.supportsPreviewMode() {
					fp.setPreviewMode(false)
				}
				fp.triggerJump()
			})
		}

		// Diff / Rendered / Source segmented pill
		var segItems []filePreviewSegItem
		segKey := "fp-md-seg-" + blockID
		if hasDiff && fp.diskHasReadableText() {
			segKey = "fp-mode-seg-" + blockID
			segItems = append(segItems, filePreviewSegItem{
				key:     "fp-diff-mode-" + blockID,
				label:   tx.FilePreviewModeDiff(),
				active:  fp.diffView.diffViewMode,
				onClick: func() { fp.diffView.diffViewMode = true },
			})
			if fp.supportsPreviewMode() {
				segItems = append(segItems,
					filePreviewSegItem{
						key:    "fp-render-mode-" + blockID,
						label:  tx.FilePreviewModeRendered(),
						active: !fp.diffView.diffViewMode && fp.previewModeActive(),
						onClick: func() {
							fp.diffView.diffViewMode = false
							fp.setPreviewMode(true)
						},
					},
					filePreviewSegItem{
						key:    "fp-source-mode-" + blockID,
						label:  tx.FilePreviewModeSource(),
						active: !fp.diffView.diffViewMode && !fp.previewModeActive(),
						onClick: func() {
							fp.diffView.diffViewMode = false
							fp.setPreviewMode(false)
							if fp.targetLine > 0 {
								fp.triggerJump()
							}
						},
					},
				)
			} else {
				segItems = append(segItems, filePreviewSegItem{
					key:    "fp-diff-source-" + blockID,
					label:  tx.FilePreviewModeSource(),
					active: !fp.diffView.diffViewMode,
					onClick: func() {
						fp.diffView.diffViewMode = false
						if fp.targetLine > 0 {
							fp.triggerJump()
						}
					},
				})
			}
		} else if !hasDiff && fp.supportsPreviewMode() {
			segItems = []filePreviewSegItem{
				{
					key:     "fp-render-mode-" + blockID,
					label:   tx.FilePreviewModeRendered(),
					active:  fp.previewModeActive(),
					onClick: func() { fp.setPreviewMode(true) },
				},
				{
					key:    "fp-source-mode-" + blockID,
					label:  tx.FilePreviewModeSource(),
					active: !fp.previewModeActive(),
					onClick: func() {
						fp.setPreviewMode(false)
						if fp.targetLine > 0 {
							fp.triggerJump()
						}
					},
				},
			}
		}
		renderFilePreviewModeSeg(c, p, segKey, segItems)

		// Action icons (collapse secondary actions into a more menu on narrow bars)
		actions := ui.Row(c.Key("fp-actions-" + blockID)).Shrink(0).MinWidth(0).MaxWidthPercent(100).
			Gap(2).Wrap().AlignItems(ui.Center)
		actions.Children(func() {
			now := c.Now()
			if fp.git.dirty() {
				gitLabel := tx.FilePreviewGitModified()
				gitTone := p.Warning
				gitLetter := "M"
				switch fp.git.Status {
				case "A":
					gitLabel, gitTone, gitLetter = tx.FilePreviewGitAdded(), p.Success, "A"
				case "U":
					gitLabel, gitTone, gitLetter = tx.FilePreviewGitUntracked(), p.Info, "U"
				case "D":
					gitTone, gitLetter = p.Danger, "D"
				case "R":
					gitTone, gitLetter = p.Info, "R"
				}
				tip := gitLabel
				if fp.git.CommitHash != "" && !fp.git.CommitTime.IsZero() {
					age := formatSidebarRelativeAge(tx, c.Now(), fp.git.CommitTime.UnixMilli())
					tip += " · " + tx.FilePreviewGitLastCommit(fp.git.CommitHash, age)
				}
				if fp.gitDiffLoading {
					tip += " · …"
				} else if fp.gitDiffErr != "" {
					tip += " · " + displayHomeText(fp.gitDiffErr)
				}
				gitBtn := ui.ButtonBase(c.Key("fp-git-"+blockID)).Height(a.touchControlSize(c, 20)).Shrink(0).Padding(0, 8).Radius(7).
					Gap(4).AlignItems(ui.Center).Label(tip).Tooltip(tip)
				if gitBtn.Pressed() {
					gitBtn.Background(gitTone.Alpha(0.20))
				} else if touchHover(c, gitBtn) {
					gitBtn.Background(gitTone.Alpha(0.12))
				}
				applyTouchPressScale(c, gitBtn, 0.94, a.agentMotionDisabled(c))
				gitBtn.Children(func() {
					gitIcon.standardView(c, gitTone)
					ui.Text(c, gitLetter).FontSize(10.5).FontWeight(600).TextColor(gitTone).SingleLine()
				})
				gitBtn.OnClick(func() {
					a.touchHapticSelection(c)
					a.openFilePreviewGitDiff(fp)
				})
			}

			type fpMenuItem = filePreviewOverflowItem
			var overflowItems []fpMenuItem
			if showingDiff {
				if !compactBar || barW >= 360 {
					renderFilePreviewWrapButton(c, p, blockID, tx, fp)
				} else {
					overflowItems = append(overflowItems, fpMenuItem{
						label: tx.FilePreviewToggleWrap(),
						run: func() {
							fp.softWrap = !fp.softWrap
							fp.edState.SoftWrap = fp.softWrap
						},
					})
				}
				if fp.diffView.diffCopyText != "" {
					overflowItems = append(overflowItems, fpMenuItem{
						label: tx.AgentCopyDiff(),
						run: func() {
							services.WriteClipboard(fp.diffView.diffCopyText)
							fp.diffView.diffCopiedAt = now
						},
					})
				}
				stdOpts := filePreviewStandardActionOptions{
					p:               p,
					services:        services,
					blockID:         blockID,
					tx:              tx,
					now:             now,
					includeCopyPath: fp.turnDiffSessionID == "",
					allowShell:      onDisk,
				}
				if compactBar {
					overflowItems = a.appendFilePreviewStandardOverflowItems(c, fp, overflowItems, stdOpts)
					a.renderFilePreviewMoreMenu(c, p, tx, blockID, overflowItems)
					return
				}
				if fp.diffView.diffCopyText != "" {
					renderFilePreviewTimedCopy(c, filePreviewTimedCopyOpts{
						p: p, now: now, copiedAt: &fp.diffView.diffCopiedAt,
						key: "fp-copy-diff-" + blockID, icon: copyIcon,
						copyLabel: tx.AgentCopyDiff(), copiedLabel: tx.AgentCopiedMessage(),
						onCopy: func() { services.WriteClipboard(fp.diffView.diffCopyText) },
					})
				}
				a.renderFilePreviewStandardActions(c, fp, stdOpts)
				return
			}

			showingCode := fp.showingSourceText()
			if showingCode && fp.edState.Buffer != nil {
				if !compactBar || barW >= 360 {
					renderFilePreviewWrapButton(c, p, blockID, tx, fp)
					leafAction(c, p, p.Muted, "fp-find-"+blockID, searchIcon, tx.FilePreviewFind(), func() {
						fp.edState.Run(editor.Find)
					})
				} else {
					overflowItems = append(overflowItems,
						fpMenuItem{
							label: tx.FilePreviewToggleWrap(),
							run: func() {
								fp.softWrap = !fp.softWrap
								fp.edState.SoftWrap = fp.softWrap
							},
						},
						fpMenuItem{
							label: tx.FilePreviewFind(),
							run:   func() { fp.edState.Run(editor.Find) },
						},
					)
				}
			}

			stdOpts := filePreviewStandardActionOptions{
				p:               p,
				services:        services,
				blockID:         blockID,
				tx:              tx,
				now:             now,
				includeCopyPath: true,
				allowShell:      true,
			}
			if compactBar {
				overflowItems = a.appendFilePreviewStandardOverflowItems(c, fp, overflowItems, stdOpts)
				a.renderFilePreviewMoreMenu(c, p, tx, blockID, overflowItems)
				return
			}

			a.renderFilePreviewStandardActions(c, fp, stdOpts)
		})
	})
}

type filePreviewOverflowItem struct {
	label string
	run   func()
}

type filePreviewStandardActionOptions struct {
	p               uiPalette
	services        ui.Services
	blockID         string
	tx              locales.Messages
	now             time.Time
	includeCopyPath bool
	allowShell      bool
}

func (a *app) appendFilePreviewStandardOverflowItems(
	c *ui.Context,
	fp *filePreviewPane,
	items []filePreviewOverflowItem,
	opts filePreviewStandardActionOptions,
) []filePreviewOverflowItem {
	if opts.includeCopyPath {
		items = append(items, filePreviewOverflowItem{
			label: opts.tx.AgentCopyPath(),
			run: func() {
				opts.services.WriteClipboard(fp.path)
				fp.copiedAt = opts.now
			},
		})
	}
	if filePreviewCanCopyContext(fp) {
		items = append(items, filePreviewOverflowItem{
			label: opts.tx.FilePreviewCopyAsContext(),
			run:   func() { a.filePreviewCopyContext(c, opts.services, fp) },
		})
	}
	if opts.allowShell && a.canOpenInLocalHostShell(fp.serverID) {
		items = append(items,
			filePreviewOverflowItem{
				label: opts.tx.FilePreviewRevealInFinder(),
				run: func() {
					if a.winLifecycle.runtimeReady {
						go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
					}
				},
			},
			filePreviewOverflowItem{
				label: opts.tx.FilePreviewOpenExternal(),
				run: func() {
					if a.winLifecycle.runtimeReady {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
					}
				},
			},
		)
	}
	return items
}

func (a *app) renderFilePreviewStandardActions(
	c *ui.Context,
	fp *filePreviewPane,
	opts filePreviewStandardActionOptions,
) {
	if opts.includeCopyPath {
		renderFilePreviewTimedCopy(c, filePreviewTimedCopyOpts{
			p: opts.p, now: opts.now, copiedAt: &fp.copiedAt,
			key: "fp-copy-" + opts.blockID, icon: copyIcon,
			copyLabel: opts.tx.AgentCopyPath(), copiedLabel: opts.tx.FilePreviewCopiedPath(),
			onCopy: func() { opts.services.WriteClipboard(fp.path) },
		})
	}
	if filePreviewCanCopyContext(fp) {
		renderFilePreviewTimedCopy(c, filePreviewTimedCopyOpts{
			p: opts.p, now: opts.now, copiedAt: &fp.contextCopiedAt,
			key: "fp-copy-context-" + opts.blockID, icon: copyContextIcon,
			copyLabel: opts.tx.FilePreviewCopyAsContext(), copiedLabel: opts.tx.FilePreviewCopiedContext(),
			onCopy: func() { a.filePreviewCopyContext(c, opts.services, fp) },
		})
	}
	if opts.allowShell && a.canOpenInLocalHostShell(fp.serverID) {
		leafAction(c, opts.p, opts.p.Muted, "fp-reveal-"+opts.blockID, folderIcon, opts.tx.FilePreviewRevealInFinder(), func() {
			if a.winLifecycle.runtimeReady {
				go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
			}
		})
		leafAction(c, opts.p, opts.p.Muted, "fp-ext-"+opts.blockID, externalOpenIcon, opts.tx.FilePreviewOpenExternal(), func() {
			if a.winLifecycle.runtimeReady {
				go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
			}
		})
	}
}

func (a *app) renderFilePreviewMoreMenu(c *ui.Context, p uiPalette, tx locales.Messages, blockID string, overflowItems []filePreviewOverflowItem) {
	moreSz := a.touchControlSize(c, 24)
	moreBtn := ui.ButtonBase(c.Key("fp-actions-more-"+blockID)).
		Size(moreSz, moreSz).
		Radius(8).Center().Shrink(0).Label(tx.FilePreviewMoreActions()).Tooltip(tx.FilePreviewMoreActions())
	if moreBtn.Pressed() {
		moreBtn.Background(p.Pressed)
	} else if touchHover(c, moreBtn) {
		moreBtn.Background(p.Hover)
	}
	applyTouchPressScale(c, moreBtn, 0.92, a.agentMotionDisabled(c))
	moreBtn.Children(func() { (iconRef{symbol: "ellipsis"}).standardView(c, p.Muted) })
	if isPhoneWorkspace(c) {
		sheetOpen := ui.Local(c.Root(), "fp-more-sheet-"+blockID, func() bool { return false })
		moreBtn.OnClick(func() {
			a.touchHapticSelection(c)
			*sheetOpen = !*sheetOpen
		})
		surf := a.agentSurfaces(c.Theme(), p)
		phonePopoverOrSheet(c, "fp-more-actions-"+blockID, moreBtn, sheetOpen, tx.FilePreviewMoreActions(), surf.PopoverBg, surf.PopoverBorder, nil, func(_ ui.Element, _ bool) {
			ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(5).Children(func() {
				for idx, item := range overflowItems {
					item := item
					row := ui.ButtonBase(c.Key("fp-more-row-"+blockID+"-"+strconv.Itoa(idx))).
						FillWidth().MinHeight(46).Padding(8, 14).Radius(11).
						Background(p.SurfaceSubtle).Border(0.5, p.Border).
						AlignItems(ui.Center).Justify(ui.Start).Label(item.label)
					if row.Pressed() {
						row.Background(p.Pressed)
					}
					applyTouchPressScale(c, row, 0.98, a.agentMotionDisabled(c))
					row.Children(func() {
						ui.Text(c, item.label).FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					row.OnClick(func() {
						a.touchHapticSelection(c)
						*sheetOpen = false
						item.run()
					})
				}
			})
		})
	} else {
		moreBtn.Menu(func(menu *ui.Menu) {
			for _, item := range overflowItems {
				if menu.Item(item.label).Chosen() {
					item.run()
				}
			}
		})
	}
}
