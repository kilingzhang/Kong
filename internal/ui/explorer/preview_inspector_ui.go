package explorer

import (
	"strconv"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/locales"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

// ============================================================================
// Renderer
// ============================================================================

func (ex *Controller) computeFilePreviewEntranceOpacity(c *ui.Context, fp *filePreviewPane) float32 {
	motionOpacity := float32(1)
	if fp.mediaView.entrancePending {
		fp.mediaView.entrancePending = false
		if ex.host.MotionDisabled(c) {
			fp.mediaView.entranceAt = time.Time{}
		} else {
			fp.mediaView.entranceAt = c.Now()
		}
	}
	if ex.host.MotionDisabled(c) || !ex.host.IsDesktopPlatform() {
		fp.mediaView.entranceAt = time.Time{}
		return 1
	}
	if !fp.mediaView.entranceAt.IsZero() {
		elapsed := c.Now().Sub(fp.mediaView.entranceAt)
		const entranceDur = 140 * time.Millisecond
		if elapsed < entranceDur {
			prog := max(float32(0), float32(elapsed)/float32(entranceDur))
			inv := 1 - prog
			eased := 1 - inv*inv*inv
			motionOpacity = 0.88 + 0.12*eased
			c.After(16 * time.Millisecond)
		} else {
			fp.mediaView.entranceAt = time.Time{}
		}
	}
	return motionOpacity
}

func filePreviewNoticeMessage(tx locales.Messages, fp *filePreviewPane) string {
	showTruncated := !fp.isShowingDiff() && fp.truncated &&
		(fp.kind == fileKindCode || fp.kind == fileKindMarkdown ||
			fp.kind == fileKindJSONL || fp.kind == fileKindNotebook ||
			fp.kind == fileKindPatch || fp.kind == fileKindConfig || fp.kind == fileKindEnv ||
			(fp.kind == fileKindCSV && fp.richView.csvPreviewMode) ||
			(fp.kind == fileKindHTML && !fp.richView.htmlPreviewMode) ||
			(fp.kind == fileKindAsset && !fp.richView.asset.previewMode))
	switch {
	case !fp.isShowingDiff() && fp.kind == fileKindCSV && fp.richView.csvPreviewMode && fp.richView.csvData != nil && fp.richView.csvData.TruncatedRows:
		return tx.FilePreviewCSVRowsLimit(filePreviewCSVMaxRows)
	case !fp.isShowingDiff() && fp.kind == fileKindCSV && fp.richView.csvPreviewMode && fp.richView.csvData != nil && fp.richView.csvData.TruncatedColumns:
		return tx.FilePreviewCSVColumnsLimit(filePreviewCSVMaxCols)
	case showTruncated:
		return tx.FilePreviewLargeFileNotice("2 MB")
	default:
		return ""
	}
}

func (ex *Controller) renderFilePreviewBodyContent(c *ui.Context, args filePreviewViewArgs, blk *BlockRef, canOpenShell bool) {
	t, p, tx, blockID, fp, paneW := args.t, args.p, args.tx, args.blockID, args.fp, args.paneW
	services := c.Services()
	switch {
	case fp.isShowingDiff() && fp.diffView.patch != nil:
		// The bar above counts the lines and turns wrapping on and off.
		fp.diffView.patchUI.SoftWrap = fp.softWrap
		ex.renderPatchFiles(c, t, p, tx, blockID, fp.diffView.patch, &fp.diffView.patchUI)
	case fp.isShowingDiff():
		ex.renderFilePreviewDiffView(c, args, services)
	case fp.load.waiting:
		kit.ShowLoadingLate(c, ui.Column(c.Key("fp-loading-"+blockID)).Fill().Center().Gap(8)).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 18, t.Dark, p, ex.host.MotionDisabled(c))
			ui.Text(c, fp.loadingText(c, tx)).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted)
		})
	case fp.kind == fileKindNotFound:
		ex.renderEmptyCard(c, p, tx, kit.FileDocIcon, tx.FilePreviewNotFoundTitle(), pathfmt.ShortenHome(fp.path)+"\n\n"+tx.FilePreviewNotFoundBody(), ex.retryLoadAction(c, p, tx, blockID, fp))
	case fp.kind == fileKindDirectory:
		var dirActions func()
		if canOpenShell {
			dirActions = func() {
				ex.renderShellBtn(c, p, "fp-reveal-dir-"+blockID, kit.FolderIcon, tx.FilePreviewRevealInFinder(), func() {
					if ex.host.RuntimeReady() {
						go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
					}
				})
			}
		}
		ex.renderEmptyCard(c, p, tx, kit.FolderIcon, tx.FilePreviewDirectoryTitle(), pathfmt.ShortenHome(fp.path)+"\n\n"+tx.FilePreviewDirectoryBody(), dirActions)
	case fp.kind == fileKindError:
		ex.renderEmptyCard(c, p, tx, kit.StatusErrorIcon, tx.FilePreviewPaneTitle(), pathfmt.ShortenHome(fp.path)+"\n\n"+pathfmt.ShortenHomeInText(fp.errText), ex.retryLoadAction(c, p, tx, blockID, fp))
	case fp.kind == fileKindImage:
		ex.renderFilePreviewImageBody(c, p, blk, fp, paneW)
	case fp.kind == fileKindAudio:
		ex.renderFilePreviewAudioView(c, p, tx, blockID, fp)
	case fp.kind == fileKindVideo:
		ex.renderFilePreviewVideoView(c, filePreviewViewArgs{t: t, p: p, tx: tx, blockID: blockID, fp: fp})
	case fp.kind == fileKindCSV && fp.richView.csvPreviewMode:
		ex.renderFilePreviewCSVView(c, filePreviewViewArgs{t: t, p: p, tx: tx, blockID: blockID, fp: fp, paneW: paneW})
	case fp.kind == fileKindHTML && fp.richView.htmlPreviewMode:
		ex.renderFilePreviewDocView(c, t, p, tx, blockID, fp)
	case fp.kind == fileKindAsset && fp.richView.asset.previewMode:
		ex.renderFilePreviewAssetView(c, t, p, tx, blockID, fp)
	case fp.kind == fileKindPDF:
		ex.renderFilePreviewDocView(c, t, p, tx, blockID, fp)
	case fp.kind == fileKindJSONL && fp.richView.structuredPreviewMode:
		ex.renderJSONLPreviewView(c, p, tx, blockID, fp.richView.jsonlData, &fp.richView.jsonlUI)
	case fp.kind == fileKindNotebook && fp.richView.structuredPreviewMode:
		ex.renderNotebookPreviewView(c, notebookPreviewViewArgs{
			t: t, p: p, tx: tx, blockID: blockID, serverID: fp.serverID, path: fp.path,
			data: fp.richView.notebookData, state: &fp.richView.notebookUI,
		})
	case fp.kind == fileKindPatch && fp.richView.structuredPreviewMode:
		ex.renderPatchPreviewView(c, t, p, tx, blockID, fp.richView.patchData, &fp.richView.patchUI)
	case fp.kind == fileKindConfig && fp.richView.structuredPreviewMode:
		ex.renderConfigPreviewView(c, p, tx, blockID, fp.path, fp.richView.configData, &fp.richView.configUI)
	case fp.kind == fileKindEnv:
		ex.renderEnvPreviewView(c, p, tx, blockID, fp.richView.envData, &fp.richView.envUI, fp.git.Tracked)
	case fp.kind == fileKindSQLite:
		ex.renderSQLitePreviewView(c, sqlitePreviewViewArgs{
			t: t, p: p, tx: tx, blockID: blockID, path: fp.path,
			data: fp.richView.sqliteData, state: &fp.richView.sqliteUI,
		})
	case fp.writesFormatted():
		ex.renderFilePreviewMarkdownWriting(c, filePreviewViewArgs{t: t, p: p, tx: tx, blockID: blockID, fp: fp, paneW: paneW})
	case fp.kind == fileKindMarkdown && fp.mdView.mdPreviewMode:
		ex.renderFilePreviewMarkdownBody(c, filePreviewViewArgs{t: t, p: p, tx: tx, blockID: blockID, fp: fp, paneW: paneW})
	case fp.edState.Buffer != nil:
		ex.renderFilePreviewCodeView(c, t, p, tx, services, blockID, fp)
	}
}

type filePreviewRenderOpts struct {
	t            *ui.Theme
	p            kit.Palette
	blk          *BlockRef
	previewKey   string
	hostBlockID  string
	fadeContent  bool
	paneW        float32
	inlineMode   bool
	onPinToTab   func()
	onToggleTree func()
}

func (ex *Controller) renderFilePreviewBlock(c *ui.Context, t *ui.Theme, p kit.Palette, blk *BlockRef, fadeContent bool, paneW float32) {
	ex.renderFilePreviewBlockWithHost(c, filePreviewRenderOpts{
		t:           t,
		p:           p,
		blk:         blk,
		previewKey:  blk.ID,
		hostBlockID: blk.ID,
		fadeContent: fadeContent,
		paneW:       paneW,
	})
}

func (ex *Controller) renderFilePreviewBlockWithHost(c *ui.Context, opts filePreviewRenderOpts) {
	t, p, blk := opts.t, opts.p, opts.blk
	previewKey := opts.previewKey
	if previewKey == "" && blk != nil {
		previewKey = blk.ID
	}
	hostID := opts.hostBlockID
	if hostID == "" {
		hostID = previewHostBlockID(previewKey)
	}
	tx := ex.host.Tx(c)
	fp := ex.ensureFilePreviewPane(previewKey)
	if blk != nil {
		if sid := blk.DefaultServerID(); sid != kit.LocalServerID && fp.serverID == kit.LocalServerID {
			fp.serverID = sid
		}
	}
	canOpenShell := ex.host.CanOpenInLocalHostShell(fp.serverID)
	root := ui.Column(c.Key("file-preview-root-" + previewKey)).Grow(1).MinHeight(0).MinWidth(0)
	motionOpacity := ex.computeFilePreviewEntranceOpacity(c, fp)

	root.Children(func() {
		if opts.fadeContent {
			inact := ex.host.InactivePaneSurface(t, p)
			defer kit.RenderInactivePaneFadeScrim(c, t.Dark, p, inact)
		}
		if fp.path == "" {
			ex.renderEmptyCard(c, p, tx, kit.FolderIcon, tx.FilePreviewPaneTitle(), "", nil)
			return
		}

		ex.renderFilePreviewInspectorBar(c, filePreviewInspectorBarArgs{
			t:            t,
			p:            p,
			tx:           tx,
			blockID:      previewKey,
			hostBlockID:  hostID,
			fp:           fp,
			paneW:        opts.paneW,
			inlineMode:   opts.inlineMode,
			onPinToTab:   opts.onPinToTab,
			onToggleTree: opts.onToggleTree,
		})
		ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
		ex.renderDocTranslationBar(c, t, p, tx, previewKey, fp)
		ex.renderFilePreviewEditConflictBanner(c, p, tx, previewKey, fp)

		if notice := filePreviewNoticeMessage(tx, fp); notice != "" {
			ui.Row(c.Key("fp-trunc-"+previewKey)).Height(26).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).
				Background(p.WarningContainer).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.WarningOnContainer)
				ui.Text(c, notice).FontSize(kit.FontCaption).TextColor(p.WarningOnContainer).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
				if canOpenShell {
					openBtn := ui.ButtonBase(c.Key("fp-trunc-open-"+previewKey)).Size(20, 20).Radius(5).
						Center().Label(tx.FilePreviewOpenExternal()).Tooltip(tx.FilePreviewOpenExternal())
					if openBtn.Pressed() {
						openBtn.Background(p.WarningOnContainer.Alpha(0.16))
					} else if openBtn.Hovered() {
						openBtn.Background(p.WarningOnContainer.Alpha(0.10))
					}
					openBtn.Children(func() { kit.ExternalOpenIcon.StandardView(c, p.WarningOnContainer) })
					openBtn.OnClick(func() {
						if ex.host.RuntimeReady() {
							go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
						}
					})
				}
			})
			ui.Box(c).Height(0.5).Shrink(0).Background(p.Border)
		}

		bodyWrap := ui.Column(c.Key("fp-body-" + previewKey)).Grow(1).MinHeight(0).MinWidth(0)
		if motionOpacity < 0.999 {
			bodyWrap.Opacity(motionOpacity)
		}
		bodyWrap.Children(func() {
			ex.renderFilePreviewBodyContent(c, filePreviewViewArgs{t: t, p: p, tx: tx, blockID: previewKey, fp: fp, paneW: opts.paneW}, blk, canOpenShell)
		})

		if fp.isShowingDiff() || fp.kind == fileKindCode || fp.kind == fileKindMarkdown ||
			fp.kind == fileKindImage || fp.kind == fileKindAudio || fp.kind == fileKindVideo ||
			fp.kind == fileKindCSV || fp.kind == fileKindHTML || fp.kind == fileKindPDF ||
			fp.kind == fileKindJSONL || fp.kind == fileKindNotebook || fp.kind == fileKindPatch ||
			fp.kind == fileKindSQLite || fp.kind == fileKindConfig || fp.kind == fileKindEnv || fp.kind == fileKindAsset {
			ui.Box(c).Height(0.5).Shrink(0).Background(p.Border.Alpha(0.85))
			ex.renderFilePreviewStatusFooter(c, p, tx, previewKey, fp)
		}
		ex.renderFilePreviewProblem(c, tx, previewKey, fp)
	})
}

const (
	// loadingCounted is how large a file is of which it shows how much has come.
	loadingCounted = 1 << 20
	loadingCounts  = 200 * time.Millisecond
)

// loadingText tells how much of a large file has come.
func (fp *filePreviewPane) loadingText(c *ui.Context, tx locales.Messages) string {
	if on := fp.load.arrived; on != nil {
		c.After(loadingCounts)
		if size := on.size.Load(); size >= loadingCounted {
			return tx.FilePreviewLoadingProgress(kit.FormatByteSize(min(on.arrived.Load(), size)), kit.FormatByteSize(size))
		}
	}
	return tx.FilePreviewLoading()
}

// renderFilePreviewProblem says that no computer could tell whether the file on
// screen is as it was.
func (ex *Controller) renderFilePreviewProblem(c *ui.Context, tx locales.Messages, blockID string, fp *filePreviewPane) {
	l := &fp.load
	if l.missed == "" || l.hushed || l.shown == nil || fp.isShowingDiff() {
		return
	}
	kit.ProblemOver{
		Key: "fp-problem-" + blockID, Message: tx.AgentSessionRefreshFailed(), Detail: pathfmt.ShortenHomeInText(l.missed), Inset: 24,
		Action: tx.ExplorerRefresh(), OnAction: func() { fp.reload(ex) },
		Dismiss: tx.AgentDismissNotice(), OnDismiss: func() { l.hushed = true },
	}.Render(c)
}

type filePreviewOverflowItem struct {
	label   string
	checked bool
	run     func()
}

type filePreviewStandardActionOptions struct {
	p               kit.Palette
	services        ui.Services
	blockID         string
	tx              locales.Messages
	now             time.Time
	includeCopyPath bool
	allowShell      bool
}

func (ex *Controller) appendFilePreviewStandardOverflowItems(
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
			run:   func() { ex.filePreviewCopyContext(c, opts.services, fp) },
		})
	}
	if opts.allowShell && ex.host.CanOpenInLocalHostShell(fp.serverID) {
		items = append(items,
			filePreviewOverflowItem{
				label: opts.tx.FilePreviewRevealInFinder(),
				run: func() {
					if ex.host.RuntimeReady() {
						go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
					}
				},
			},
			filePreviewOverflowItem{
				label: opts.tx.FilePreviewOpenExternal(),
				run: func() {
					if ex.host.RuntimeReady() {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
					}
				},
			},
		)
	}
	return items
}

func (ex *Controller) renderFilePreviewStandardActions(
	c *ui.Context,
	fp *filePreviewPane,
	opts filePreviewStandardActionOptions,
) {
	ex.renderSaveAction(c, opts.p, opts.tx, opts.blockID, fp)
	if opts.includeCopyPath {
		renderFilePreviewTimedCopy(c, filePreviewTimedCopyOpts{
			p: opts.p, now: opts.now, copiedAt: &fp.copiedAt,
			key: "fp-copy-" + opts.blockID, icon: kit.CopyIcon,
			copyLabel: opts.tx.AgentCopyPath(), copiedLabel: opts.tx.FilePreviewCopiedPath(),
			onCopy: func() { opts.services.WriteClipboard(fp.path) },
		})
	}
	if filePreviewCanCopyContext(fp) {
		renderFilePreviewTimedCopy(c, filePreviewTimedCopyOpts{
			p: opts.p, now: opts.now, copiedAt: &fp.contextCopiedAt,
			key: "fp-copy-context-" + opts.blockID, icon: kit.CopyContextIcon,
			copyLabel: opts.tx.FilePreviewCopyAsContext(), copiedLabel: opts.tx.FilePreviewCopiedContext(),
			onCopy: func() { ex.filePreviewCopyContext(c, opts.services, fp) },
		})
	}
	if opts.allowShell && ex.host.CanOpenInLocalHostShell(fp.serverID) {
		kit.LeafAction(c, opts.p, opts.p.Muted, "fp-reveal-"+opts.blockID, kit.FolderIcon, opts.tx.FilePreviewRevealInFinder(), func() {
			if ex.host.RuntimeReady() {
				go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
			}
		})
		kit.LeafAction(c, opts.p, opts.p.Muted, "fp-ext-"+opts.blockID, kit.ExternalOpenIcon, opts.tx.FilePreviewOpenExternal(), func() {
			if ex.host.RuntimeReady() {
				go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
			}
		})
	}
}

func (ex *Controller) renderFilePreviewMoreMenu(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, overflowItems []filePreviewOverflowItem) {
	moreBtn := ex.previewMenuButton(c, p, "fp-actions-more-"+blockID, kit.IconRef{Symbol: "ellipsis"}, tx.FilePreviewMoreActions())
	ex.attachPreviewMenu(c, p, moreBtn, "fp-more-"+blockID, tx.FilePreviewMoreActions(), overflowItems)
}

// previewMenuButton is a button of the bar that opens a menu.
func (ex *Controller) previewMenuButton(c *ui.Context, p kit.Palette, key string, icon kit.IconRef, label string) ui.Element {
	size := ex.host.TouchControlSize(c, 24)
	btn := ui.ButtonBase(c.Key(key)).Size(size, size).Radius(8).Center().Shrink(0).Label(label).Tooltip(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, btn, 0.92, ex.host.MotionDisabled(c))
	btn.Children(func() { icon.StandardView(c, p.Muted) })
	return btn
}

// attachPreviewMenu opens items from button: as a menu, or on a phone as a
// sheet named title.
func (ex *Controller) attachPreviewMenu(c *ui.Context, p kit.Palette, button ui.Element, key, title string, items []filePreviewOverflowItem) {
	if kit.IsPhoneWorkspace(c) {
		sheetOpen := ui.Local(c.Root(), key+"-sheet", func() bool { return false })
		button.OnClick(func() {
			ex.host.TouchHapticSelection(c)
			*sheetOpen = !*sheetOpen
		})
		surf := ex.host.AgentSurfaces(c.Theme(), p)
		kit.PhonePopoverOrSheet(c, button, kit.PhonePopoverSheetOpts{Key: key, Open: sheetOpen, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(_ ui.Element, _ bool) {
			ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(5).Children(func() {
				for idx, item := range items {
					item := item
					row := ui.ButtonBase(c.Key(key+"-row-"+strconv.Itoa(idx))).
						FillWidth().MinHeight(46).Padding(8, 14).Radius(11).
						Background(p.SurfaceSubtle).Border(0.5, p.Border).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Label(item.label)
					if row.Pressed() {
						row.Background(p.Pressed)
					}
					kit.ApplyTouchPressScale(c, row, 0.98, ex.host.MotionDisabled(c))
					row.Children(func() {
						ui.Text(c, item.label).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
						if item.checked {
							kit.CheckIcon.StandardView(c, p.Accent)
						}
					})
					row.OnClick(func() {
						ex.host.TouchHapticSelection(c)
						*sheetOpen = false
						item.run()
					})
				}
			})
		})
	} else {
		button.Menu(func(menu *ui.Menu) {
			for _, item := range items {
				if menu.Item(item.label).Checked(item.checked).Chosen() {
					item.run()
				}
			}
		})
	}
}

// retryLoadAction is the button under a file that did not load.
func (ex *Controller) retryLoadAction(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) func() {
	return func() {
		ex.renderShellBtn(c, p, "fp-retry-"+blockID, kit.RefreshIcon, tx.AgentRetryAction(), func() {
			fp.reload(ex)
		})
		ex.renderSaveButton(c, p, tx, blockID, fp)
	}
}
