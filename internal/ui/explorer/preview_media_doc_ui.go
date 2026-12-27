package explorer

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

// ============================================================================
// CSV Table View
// ============================================================================

func (fp *filePreviewPane) resetCSVState() {
	fp.richView.csvSort = ui.SortOrder{}
	fp.richView.csvSortApplied = ui.SortOrder{}
	fp.richView.csvSortAppliedOK = false
	fp.richView.csvSelected = -1
	fp.richView.csvSelection.Clear()
	fp.richView.csvList = ui.ListState{
		CellSelect: true,
		Selection:  &fp.richView.csvSelection,
		Selected:   &fp.richView.csvSelected,
		Sort:       &fp.richView.csvSort,
	}
}

func (fp *filePreviewPane) csvTableColumns(tx locales.Messages, paneW float32) []ui.TableColumn {
	if fp.richView.csvData == nil {
		return nil
	}
	cols := make([]ui.TableColumn, 0, len(fp.richView.csvData.Columns)+1)
	cols = append(cols, ui.TableColumn{
		ID:        "row",
		Title:     "",
		Width:     38,
		Fixed:     true,
		RowHeader: true,
		Align:     ui.End,
	})
	for i, col := range fp.richView.csvData.Columns {
		title := col.Title
		if title == "" {
			title = tx.FilePreviewCSVColumnName(strconv.Itoa(i + 1))
		}
		align := ui.Start
		if col.Numeric {
			align = ui.End
		}
		cols = append(cols, ui.TableColumn{
			ID:       "c" + strconv.Itoa(i),
			Title:    title,
			Width:    col.Width,
			MinWidth: 52,
			Align:    align,
			Sortable: true,
		})
	}
	// Shrink content-sized columns to the room the pane leaves, so a
	// narrow preview shows every column instead of hiding the last ones.
	if paneW > 0 && len(cols) > 1 {
		available := paneW - 16 - cols[0].Width
		sum := float32(0)
		for i := 1; i < len(cols); i++ {
			sum += cols[i].Width
		}
		if available > 0 && sum > available {
			scale := available / sum
			for i := 1; i < len(cols); i++ {
				cols[i].Width = max(cols[i].MinWidth, cols[i].Width*scale)
			}
		}
	}
	return cols
}

func (fp *filePreviewPane) csvCell(row, col int) string {
	if fp.richView.csvData == nil {
		return ""
	}
	dataRow := row + fp.richView.csvData.headerOffset()
	if dataRow < 0 || dataRow >= len(fp.richView.csvData.Rows) {
		return ""
	}
	r := fp.richView.csvData.Rows[dataRow]
	if col < 0 || col >= len(r) {
		return ""
	}
	return r[col]
}

func (fp *filePreviewPane) csvRowText(row int) string {
	if fp.richView.csvData == nil {
		return ""
	}
	dataRow := row + fp.richView.csvData.headerOffset()
	if dataRow < 0 || dataRow >= len(fp.richView.csvData.Rows) {
		return ""
	}
	return strings.Join(fp.richView.csvData.Rows[dataRow], "\t")
}

// applyCSVSort orders the rows as the reader chose, or leaves them as in the
// file. Panes share what was read of the file, so the rows of that stay.
func (fp *filePreviewPane) applyCSVSort() {
	read := fp.richView.csvRead
	if read == nil || len(read.Columns) == 0 {
		return
	}
	sortOrder := fp.richView.csvSort
	if fp.richView.csvSortAppliedOK && sortOrder == fp.richView.csvSortApplied {
		return
	}
	col := -1
	if strings.HasPrefix(sortOrder.Column, "c") {
		if n, err := strconv.Atoi(strings.TrimPrefix(sortOrder.Column, "c")); err == nil && n >= 0 && n < len(read.Columns) {
			col = n
		}
	}
	fp.richView.csvData = read
	if col >= 0 {
		sorted := *read
		sorted.Rows = slices.Clone(read.Rows)
		fp.richView.csvData = &sorted
		rows := sorted.Rows[sorted.headerOffset():]
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := "", ""
			if col < len(rows[i]) {
				a = rows[i][col]
			}
			if col < len(rows[j]) {
				b = rows[j][col]
			}
			if sortOrder.Descending {
				return csvCellLess(b, a)
			}
			return csvCellLess(a, b)
		})
	}
	if col >= 0 || fp.richView.csvSortApplied != sortOrder {
		fp.richView.csvSelected = -1
		fp.richView.csvSelection.Clear()
	}
	fp.richView.csvSortApplied = sortOrder
	fp.richView.csvSortAppliedOK = true
}

func csvCellLess(a, b string) bool {
	na, nb := csvCellNumber(a), csvCellNumber(b)
	switch {
	case na != nil && nb != nil:
		return *na < *nb
	case na != nil:
		return true
	case nb != nil:
		return false
	default:
		return strings.ToLower(strings.TrimSpace(a)) < strings.ToLower(strings.TrimSpace(b))
	}
}

func (ex *Controller) renderFilePreviewCSVView(c *ui.Context, args filePreviewViewArgs) {
	t, p, tx, blockID, fp, paneW := args.t, args.p, args.tx, args.blockID, args.fp, args.paneW
	services := c.Services()
	if fp.richView.csvData == nil || len(fp.richView.csvData.Rows) == 0 || len(fp.richView.csvData.Columns) == 0 {
		var csvActions func()
		if ex.host.CanOpenInLocalHostShell(fp.serverID) {
			csvActions = func() {
				ex.renderShellBtn(c, p, "fp-open-csv-"+blockID, kit.ExternalOpenIcon, tx.FilePreviewOpenExternal(), func() {
					if ex.host.RuntimeReady() {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
					}
				})
			}
		}
		ex.renderEmptyCard(c, p, tx, kit.FileTableIcon, tx.FilePreviewCSVEmpty(), "", csvActions)
		return
	}

	fp.applyCSVSort()
	stripeAlpha := float32(0.45)
	if t.Dark {
		stripeAlpha = 0.28
	}
	fp.richView.csvList.CellsStyle = ui.CellsStyle{
		Cell:     p.Accent.Alpha(0.18),
		CellText: p.Text,
		Row:      p.Accent.Alpha(0.08),
		Stripe:   p.SurfaceSubtle.Alpha(stripeAlpha),
	}
	fp.richView.csvList.Label = func(row int) string {
		for col := 1; col < len(fp.richView.csvData.Columns)+1; col++ {
			if v := strings.TrimSpace(fp.csvCell(row, col-1)); v != "" {
				return v
			}
		}
		return ""
	}
	monoFont := ex.host.MonoFontFamily()
	cellFont := ex.host.ScaledCardMonoFont(kit.FontLabel)
	numFont := ex.host.ScaledCardMonoFont(kit.FontCaption)
	headerOffset := fp.richView.csvData.headerOffset()

	type csvResizeFreeze struct {
		frozen      bool
		frozenPaneW float32
	}
	wrap := ui.Column(c.Key("fp-csv-wrap-"+blockID)).Fill().MinHeight(0).MinWidth(0).Padding(0, 8)
	rf := ui.Local(wrap, "fp-csv-resize-freeze", func() csvResizeFreeze {
		return csvResizeFreeze{}
	})
	if kit.WorkspaceResizeMoving(c) {
		if !rf.frozen && paneW > 1 {
			rf.frozen = true
			rf.frozenPaneW = paneW
		}
	} else {
		rf.frozen = false
	}
	effPaneW := paneW
	if rf.frozen && rf.frozenPaneW > 1 {
		effPaneW = rf.frozenPaneW
	}
	columns := fp.csvTableColumns(tx, effPaneW)
	if len(columns) <= 1 {
		ex.renderEmptyCard(c, p, tx, kit.FileTableIcon, tx.FilePreviewCSVEmpty(), "", nil)
		return
	}

	rowCount := fp.richView.csvData.dataRowCount()
	fp.richView.csvList.CellMenu = func(menu *ui.Menu, row, col int) {
		if col > 0 {
			value := fp.csvCell(row, col-1)
			if menu.Item(tx.FilePreviewCopyCell()).Chosen() {
				services.WriteClipboard(value)
			}
		}
		if menu.Item(tx.FilePreviewCopyRow()).Chosen() {
			services.WriteClipboard(fp.csvRowText(row))
		}
	}

	wrap.Children(func() {
		table := ui.Table(c, &fp.richView.csvList, columns, rowCount, func(row, col int) {
			if col == 0 {
				ui.Text(c, strconv.Itoa(row+1+headerOffset)).Font(monoFont).FontSize(numFont).
					TextColor(p.Tertiary).FontFeatures("tnum").SingleLine()
				return
			}
			value := fp.csvCell(row, col-1)
			txt := ui.Text(c, value).Font(monoFont).FontSize(cellFont).TextColor(p.Text).SingleLine()
			if fp.richView.csvData.Columns[col-1].Numeric {
				txt.FontFeatures("tnum")
			}
		})
		table.Grow(1).MinHeight(0).MinWidth(0)
	})
}

// ============================================================================
// Video View
// ============================================================================

func (ex *Controller) renderFilePreviewVideoUnavailable(c *ui.Context, args filePreviewViewArgs, displayName string) {
	p, tx, blockID, fp := args.p, args.tx, args.blockID, args.fp
	desc := fmt.Sprintf("%s (%s)", displayName, kit.FormatByteSize(fp.fileSize))
	title, icon := tx.FilePreviewVideoTitle(), kit.FileVideoIcon
	if fp.mediaView.videoErr != "" {
		title, icon = tx.FilePreviewVideoError(), kit.StatusErrorIcon
		desc = fp.mediaView.videoErr
	}
	var videoActions func()
	if ex.host.CanOpenInLocalHostShell(fp.serverID) {
		videoActions = func() {
			ex.renderShellBtn(c, p, "fp-open-video-"+blockID, kit.ExternalOpenIcon, tx.FilePreviewOpenExternal(), func() {
				if ex.host.RuntimeReady() {
					go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.videoSourcePath())
				}
			})
			ex.renderShellBtn(c, p, "fp-reveal-video-"+blockID, kit.FolderIcon, tx.FilePreviewRevealInFinder(), func() {
				if ex.host.RuntimeReady() {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
				}
			})
		}
	}
	if videoActions == nil && len(ex.saveItems(fp)) > 0 {
		videoActions = func() { ex.renderSaveButton(c, p, tx, blockID, fp) }
	}
	ex.renderEmptyCard(c, p, tx, icon, title, desc, videoActions)
}

func (ex *Controller) renderFilePreviewVideoControls(c *ui.Context, args filePreviewViewArgs, player *ui.VideoPlayer, openLightbox func()) {
	p, tx, blockID, fp := args.p, args.tx, args.blockID, args.fp
	disableMotion := ex.host.MotionDisabled(c)
	ready := player.Ready()
	playing := player.Playing()
	pos := player.Position()
	if at := fp.mediaView.stream.resumeAt; at > 0 {
		pos = at
	}
	dur := player.Duration()
	muted := player.Muted()
	loop := player.Loop()

	controls := ui.Row(c.Key("fp-video-controls-" + blockID)).FillWidth().Height(34).Shrink(0).Gap(10).AlignItems(ui.Center)
	controls.Children(func() {
		playLabel, playIcon := tx.FilePreviewVideoPlay(), kit.PlayIcon
		if playing {
			playLabel, playIcon = tx.FilePreviewVideoPause(), kit.PauseIcon
		}
		playBg, playFg := p.Accent, p.AccentOnSolid
		if !ready {
			playBg, playFg = p.SurfaceRaised, p.Muted
		}
		playBtn := ui.ButtonBase(c.Key("fp-video-play-"+blockID)).Size(32, 32).Radius(16).Center().Shrink(0).
			Background(playBg).Label(playLabel).Tooltip(playLabel).Disabled(!ready)
		if ready {
			if playBtn.Pressed() {
				playBtn.Background(p.Accent.Alpha(0.84))
				if !disableMotion && !kit.UsesTouchControls(c) {
					playBtn.Scale(0.96, 0.96)
				}
			} else if playBtn.Hovered() {
				playBtn.Background(p.Accent.Alpha(0.92))
			}
		}
		playBtn.Children(func() { playIcon.StandardView(c, playFg) })
		playBtn.OnClick(func() {
			if !ready {
				return
			}
			if player.Playing() {
				player.Pause()
			} else {
				ex.host.StopAudioPlayback()
				ex.host.PauseInlineMarkdownVideo()
				player.Play()
			}
		})

		ui.Text(c, kit.FormatMediaClock(pos)).Font(ex.host.MonoFontFamily()).FontSize(ex.host.ScaledCardMonoFont(kit.FontCaption)).
			TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

		scrub := ui.ButtonBase(c.Key("fp-video-scrub-" + blockID)).
			Grow(1).MinWidth(40).Height(22).Radius(6).
			Label(tx.FilePreviewVideoSeek()).Disabled(!ready || dur <= 0)
		scrubbing := kit.BindScrubberDrag(c, scrub, ready && dur > 0, func(frac float64) {
			player.Seek(time.Duration(float64(dur) * frac))
		})
		// The exit transition can paint this scrubber after the element expires.
		showThumb := scrub.Hovered() || playing || scrubbing
		loaded := fp.loadedVideo()
		scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
			trackH := float32(4)
			ty := r.Y + (r.H-trackH)*0.5
			pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.BorderStrong.Alpha(0.9), 2)
			kit.DrawLoaded(pt, ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.Muted.Alpha(0.5), loaded)
			var frac float32
			if dur > 0 {
				frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
			}
			if frac > 0 {
				pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2)
			}
			if showThumb {
				pt.Fill(ui.Rect{X: r.X + r.W*frac - 5, Y: r.Y + r.H*0.5 - 5, W: 10, H: 10}, p.Accent, 5)
			}
		})

		ui.Text(c, kit.FormatMediaClock(dur)).Font(ex.host.MonoFontFamily()).FontSize(ex.host.ScaledCardMonoFont(kit.FontCaption)).
			TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

		ex.renderVideoQuality(c, p, tx, blockID, fp)

		muteLabel := tx.FilePreviewVideoMute()
		if muted {
			muteLabel = tx.FilePreviewVideoUnmute()
		}
		muteBtn := ui.ButtonBase(c.Key("fp-video-mute-"+blockID)).Size(28, 28).Radius(6).Center().Shrink(0).
			Label(muteLabel).Tooltip(muteLabel)
		kit.StyleMediaToggle(p, muteBtn, muted)
		muteBtn.Children(func() {
			icon := kit.SpeakerLoudIcon
			if muted {
				icon = kit.SpeakerMutedIcon
			}
			icon.StandardView(c, p.Muted)
		})
		muteBtn.OnClick(func() {
			fp.mediaView.videoMuted = !player.Muted()
			player.SetMuted(fp.mediaView.videoMuted)
		})

		loopBtn := ui.ButtonBase(c.Key("fp-video-loop-"+blockID)).Size(28, 28).Radius(6).Center().Shrink(0).
			Label(tx.FilePreviewVideoLoop()).Tooltip(tx.FilePreviewVideoLoop())
		kit.StyleMediaToggle(p, loopBtn, loop)
		loopBtn.Children(func() { kit.LoopIcon.StandardView(c, p.Muted) })
		loopBtn.OnClick(func() {
			fp.mediaView.videoLoop = !player.Loop()
			player.SetLoop(fp.mediaView.videoLoop)
		})

		fsBtn := ui.ButtonBase(c.Key("fp-video-lightbox-"+blockID)).Size(28, 28).Radius(6).Center().Shrink(0).
			Label(tx.MdVideoPreviewOpen()).Tooltip(tx.MdVideoPreviewOpen())
		if fsBtn.Pressed() {
			fsBtn.Background(p.Pressed)
		} else if fsBtn.Hovered() {
			fsBtn.Background(p.Hover)
		}
		fsBtn.Children(func() { kit.RDFullScreenIcon.StandardView(c, p.Muted) })
		fsBtn.OnClick(openLightbox)
	})
}

func (ex *Controller) renderFilePreviewVideoView(c *ui.Context, args filePreviewViewArgs) {
	t, p, tx, blockID, fp := args.t, args.p, args.tx, args.blockID, args.fp
	ex.followVideoLine(c, fp)
	if fp.renderPlatformVideoView(ex, c, t, p, tx, blockID) {
		return
	}
	player := fp.mediaView.videoPlayer
	if player == nil && fp.mediaView.videoErr == "" {
		fp.ensureVideoPlayer(ex)
		player = fp.mediaView.videoPlayer
		if player == nil && fp.hasPlatformVideoPlayer() {
			if fp.renderPlatformVideoView(ex, c, t, p, tx, blockID) {
				return
			}
		}
	}
	displayName := kit.RemotePathBase(fp.path)
	if player == nil {
		if fp.mediaView.videoErr == "" && ex.host.RuntimeReady() && fp.videoSourcePath() != "" {
			c.After(filePreviewVideoPollDelay)
			kit.ShowLoadingLate(c, ui.Column(c.Key("fp-video-pending-"+blockID)).Fill().Center().Gap(8)).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 18, t.Dark, p, kit.MotionContextDisabled(c))
				ui.Text(c, tx.FilePreviewVideoLoading()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
			})
			return
		}
		ex.renderFilePreviewVideoUnavailable(c, args, displayName)
		return
	}
	if playErr := player.Err(); playErr != nil {
		var errActions func()
		if ex.host.CanOpenInLocalHostShell(fp.serverID) {
			errActions = func() {
				ex.renderShellBtn(c, p, "fp-open-video-"+blockID, kit.ExternalOpenIcon, tx.FilePreviewOpenExternal(), func() {
					if ex.host.RuntimeReady() {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.videoSourcePath())
					}
				})
			}
		}
		ex.renderEmptyCard(c, p, tx, kit.StatusErrorIcon, tx.FilePreviewVideoTitle(), tx.FilePreviewVideoError()+"\n\n"+pathfmt.ShortenHomeInText(playErr.Error()), errActions)
		return
	}

	ready := player.Ready()
	buffering := player.Buffering()
	if !ready || buffering {
		c.After(filePreviewVideoPollDelay)
	}
	backdrop := ui.RGBA(8, 9, 12, 1)
	if !t.Dark {
		backdrop = ui.RGBA(14, 16, 22, 1)
	}
	wrap := ui.Column(c.Key("fp-video-wrap-"+blockID)).Fill().MinHeight(0).MinWidth(0).Padding(14, 16, 12, 16).Gap(10)
	wrap.Children(func() {
		openLightbox := func() {
			ex.host.OpenVideoLightbox(VideoLightboxOpts{
				Title: displayName, WaitDetail: func(tx locales.Messages) string { return ex.videoWaitDetail(fp, tx) },
				Loaded: fp.loadedVideo,
				Path:   fp.videoSourcePath(), Size: fp.fileSize,
				BlockID: blockID, BaseDir: fp.projectRoot, Borrowed: player,
				OnReturn: func(muted, loop bool) {
					fp.mediaView.videoMuted = muted
					fp.mediaView.videoLoop = loop
				},
			})
		}
		inLightbox := ex.host.IsVideoLightboxPlayer(player)
		mediaBox := ui.Box(c.Key("fp-video-media-"+blockID)).Grow(1).MinHeight(120).MinWidth(0).
			Radius(10).Clip().Border(0.5, ui.RGBA(255, 255, 255, .08)).Background(backdrop)
		if mediaBox.DoubleClicked() && !inLightbox {
			openLightbox()
		}
		mediaBox.Children(func() {
			if !inLightbox {
				ui.Video(c, player).Fill().Fit(ui.Contain)
			}
			if inLightbox {
				ui.Column(c).Fill().Center().Gap(8).Children(func() {
					kit.RDFullScreenIcon.StandardView(c, ui.RGBA(255, 255, 255, .72))
					ui.Text(c, tx.MdVideoPreviewTitle()).FontSize(kit.FontLabel).TextColor(ui.RGBA(255, 255, 255, .72)).SingleLine()
				})
			} else if !ready || buffering {
				kit.RenderVideoWaiting(c, tx, buffering, ex.videoWaitDetail(fp, tx))
			}
		})
		ex.renderFilePreviewVideoControls(c, args, player, openLightbox)
	})
}

// ============================================================================
// HTML / PDF Document View
// ============================================================================

func (ex *Controller) renderFilePreviewDocView(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if fp.richView.docView == nil || fp.richView.docView.IsDestroyed() {
		if fp.richView.docErr == "" {
			fp.ensureDocView(ex)
		}
		if fp.richView.docView == nil || fp.richView.docView.IsDestroyed() {
			switch {
			case fp.richView.docErr == "" && (ex.host.RuntimeReady() || fp.richView.docRoute != nil):
				kit.ShowLoadingLate(c, ui.Column(c.Key("fp-doc-pending-"+blockID)).Fill().Center()).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 18, t.Dark, p, kit.MotionContextDisabled(c))
				})
				return
			case fp.kind == fileKindPDF || fp.kind == fileKindAsset || fp.richView.docErr != "":
				ex.renderFilePreviewDocUnavailable(c, p, tx, blockID, fp)
				return
			default:
				// No native web view in this environment: the HTML source is
				// still useful, so fall back to the code view.
				ex.renderFilePreviewCodeView(c, t, p, tx, c.Services(), blockID, fp)
				return
			}
		}
	}

	ex.renderFilePreviewDocPage(c, p, tx, blockID, fp)
}

// renderFilePreviewDocPage draws the document, and over it what is wrong with
// it.
func (ex *Controller) renderFilePreviewDocPage(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	wrap := ui.Column(c.Key("fp-doc-wrap-" + blockID)).Fill().MinHeight(0).MinWidth(0).Padding(10)
	wrap.Children(func() {
		kit.RenderResizeSmoothWebView(c, "fp-doc-wv-"+blockID, fp.richView.docView, kit.ResizeSmoothWebViewOpts{
			Radius:     8,
			Background: p.Canvas,
			BackSwipe:  true,
		})
		if fp.richView.docErr != "" {
			kit.ProblemOver{
				Key: "fp-doc-err-" + blockID, Message: pathfmt.ShortenHomeInText(fp.richView.docErr), Inset: 10,
				Dismiss: tx.AgentDismissNotice(), OnDismiss: func() {
					fp.richView.docErr = ""
					ex.host.InvalidateAllWindows()
				},
			}.Render(c)
		}
	})
}

func (ex *Controller) renderFilePreviewDocUnavailable(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	baseName := kit.RemotePathBase(fp.path)
	desc := fmt.Sprintf("%s (%s)", baseName, kit.FormatByteSize(fp.fileSize))
	if fp.richView.docErr != "" {
		desc = fmt.Sprintf("%s (%s)\n\n%s", baseName, kit.FormatByteSize(fp.fileSize), pathfmt.ShortenHomeInText(fp.richView.docErr))
	}
	icon := kit.FileHTMLIcon
	switch fp.kind {
	case fileKindPDF:
		icon = kit.FilePDFIcon
	case fileKindAsset:
		icon = kit.FilePreviewIconForPath(fp.path)
	}
	var docActions func()
	if ex.host.CanOpenInLocalHostShell(fp.serverID) {
		docActions = func() {
			ex.renderShellBtn(c, p, "fp-open-doc-"+blockID, kit.ExternalOpenIcon, tx.FilePreviewOpenExternal(), func() {
				if ex.host.RuntimeReady() {
					go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.mediaSourcePath())
				}
			})
			ex.renderShellBtn(c, p, "fp-reveal-doc-"+blockID, kit.FolderIcon, tx.FilePreviewRevealInFinder(), func() {
				if ex.host.RuntimeReady() {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
				}
			})
		}
	}
	if docActions == nil && len(ex.saveItems(fp)) > 0 {
		docActions = func() { ex.renderSaveButton(c, p, tx, blockID, fp) }
	}
	ex.renderEmptyCard(c, p, tx, icon, tx.FilePreviewRenderUnavailable(), desc, docActions)
}
