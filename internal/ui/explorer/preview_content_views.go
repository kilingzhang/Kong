package explorer

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

func (ex *Controller) bindFilePreviewDiffContextMenu(c *ui.Context, sc ui.Element, tx locales.Messages, services ui.Services, blockID string, fp *filePreviewPane, onDisk bool) {
	if ex.host.UseTouchUI(c) {
		return
	}
	sc.ContextMenu(func(menu *ui.Menu) {
		if onDisk {
			ex.appendAddToChatMenu(c, menu, tx, blockID, fp)
		}
		if fp.diffView.diffCopyText != "" && menu.Item(tx.AgentCopyDiff()).Chosen() {
			services.WriteClipboard(fp.diffView.diffCopyText)
			fp.diffView.diffCopiedAt = c.Now()
		}
		if menu.Item(tx.FilePreviewToggleWrap()).Chosen() {
			fp.softWrap = !fp.softWrap
			fp.edState.SoftWrap = fp.softWrap
		}
		if menu.Item(tx.AgentCopyPath()).Chosen() {
			services.WriteClipboard(fp.path)
			fp.copiedAt = c.Now()
			ex.host.QueueToast("success", tx.FilePreviewCopiedPath(), "")
		}
		if filePreviewCanCopyContext(fp) {
			if menu.Item(tx.FilePreviewCopyAsContext()).Chosen() {
				ex.filePreviewCopyContext(c, services, fp)
				ex.host.QueueToast("success", tx.FilePreviewCopiedPath(), "")
			}
		}
		if onDisk && ex.host.CanOpenInLocalHostShell(fp.serverID) {
			if menu.Item(tx.FilePreviewRevealInFinder()).Chosen() && ex.host.RuntimeReady() {
				go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
			}
			if menu.Item(tx.FilePreviewOpenExternal()).Chosen() && ex.host.RuntimeReady() {
				go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
			}
		}
	})
}

type diffWrapMetrics struct {
	windowW, windowH, paneW, textSize, metaSize float32
	font                                        string
}

type diffHighlightBand struct {
	top, bottom, origin float32
	hasLayout           bool
}

func (b diffHighlightBand) includes(row int, bounds ui.Rect) bool {
	if b.hasLayout && bounds.H > 0 {
		y := bounds.Y - b.origin
		return y+bounds.H >= b.top && y <= b.bottom
	}
	// Before the first layout, use padding as a lower bound on row height
	// near the top. A restored offset uses the next frame's measured rows.
	return b.top <= 0 && float32(row)*(2*diffRowTopInset) <= b.bottom
}

func (last *diffWrapMetrics) highlightBand(c *ui.Context, spec filePreviewDiffRowSpec, list ui.Element, paneW float32) diffHighlightBand {
	windowW, viewH := c.Size()
	metrics := diffWrapMetrics{windowW, viewH, paneW, spec.diffTextFont, spec.diffMetaFont, spec.monoFont}
	if *last != metrics {
		if last.paneW <= 0 || !kit.WorkspaceResizeMoving(c) {
			*last = metrics
			// Use the previous row positions during reflow, then update the
			// band once the new layout settles. Keep row IDs and selection.
			c.AnimationFrame()
		}
	}
	bounds := list.LayoutBounds()
	y := spec.fp.diffView.diffScroll.Y
	overscan := max(float32(300), viewH*0.6)
	return diffHighlightBand{top: y - overscan, bottom: y + viewH + overscan, origin: bounds.Y, hasLayout: bounds.H > 0}
}

type filePreviewDiffRowSpec struct {
	p            kit.Palette
	tones        kit.PreviewTones
	ct           kit.PreviewCardColors
	fp           *filePreviewPane
	monoFont     string
	diffTextFont float32
	diffMetaFont float32
	gutterW      float32
	gutterColW   float32
	wrapBand     diffHighlightBand
	addBar       func(*ui.Painter, ui.Rect)
	delBar       func(*ui.Painter, ui.Rect)
}

const (
	diffRowBarWidth = 2.5
	diffRowTopInset = 1.5
	diffGutterGap   = 4
)

func diffRowBar(direction ui.Direction, color ui.Color) func(*ui.Painter, ui.Rect) {
	return func(p *ui.Painter, r ui.Rect) {
		if direction == ui.RightToLeft {
			r.X += r.W - diffRowBarWidth
		}
		r.W = diffRowBarWidth
		p.Fill(r, color, 0)
	}
}

func renderFilePreviewDiffRow(c *ui.Context, spec filePreviewDiffRowSpec, rowIdx int) ui.Element {
	fp, p, tones, ct := spec.fp, spec.p, spec.tones, spec.ct
	v := &fp.diffView
	r := &v.diffRows[rowIdx]
	rowEl := ui.Row(c.Key(r))
	if r.Kind == "hunk" {
		return rowEl.Padding(4, 12).FillWidth().Background(ct.HunkBg).MinWidth(0).Children(func() {
			ui.Text(c, r.Raw).Font(spec.monoFont).FontSize(spec.diffMetaFont).TextColor(tones.Tertiary).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		})
	}

	textColor := tones.Secondary
	switch r.Kind {
	case "add":
		rowEl.Background(ct.AddBg).Draw(spec.addBar)
		textColor = p.Text
	case "del":
		rowEl.Background(ct.DelBg).Draw(spec.delBar)
		textColor = p.Text.Mix(p.Danger, 0.2)
	}

	const innerLeft, innerRight, codeGap = 8, 14, 8
	left, right := float32(innerLeft), float32(innerRight)
	gutterStart := float32(diffRowBarWidth + innerLeft)
	if c.Direction() == ui.RightToLeft {
		gutterStart = diffRowBarWidth + innerRight
		right = gutterStart
		if v.diffHasHunks {
			right += spec.gutterW + codeGap
		}
	} else {
		left = gutterStart
		if v.diffHasHunks {
			left += spec.gutterW + codeGap
		}
	}
	rowEl.FillWidth().AlignItems(ui.Start).Padding(diffRowTopInset, right, diffRowTopInset, left)
	if fp.softWrap {
		rowEl.MinWidth(0)
	}
	nearViewport := !fp.softWrap || spec.wrapBand.includes(rowIdx, rowEl.LayoutBounds())
	return rowEl.Children(func() {
		var spans []ui.Span
		if fp.softWrap {
			spans = v.highlights.wrappedSpans(v.diffRows, rowIdx, nearViewport)
		} else {
			spans = v.highlights.spans(v.diffRows, rowIdx)
		}
		var txt ui.Element
		if len(spans) > 0 {
			txt = ui.RichText(c, spans...)
		} else {
			display := r.Raw
			if display == "" {
				display = " "
			}
			txt = ui.Text(c, display)
		}
		txt.Font(spec.monoFont).FontSize(spec.diffTextFont).TextColor(textColor)
		if fp.softWrap {
			txt.MinWidth(0).Grow(1)
		} else {
			txt.SingleLine().Shrink(0)
		}
		// Text stays mounted and in order for cross-row selection. Gutters
		// do not affect the wrap geometry and only need widgets near the view.
		if v.diffHasHunks && nearViewport {
			renderDiffGutter(c, spec, rowIdx, gutterStart)
		}
	})
}

func renderDiffGutter(c *ui.Context, spec filePreviewDiffRowSpec, rowIdx int, start float32) {
	v := &spec.fp.diffView
	r, labels := &v.diffRows[rowIdx], &v.gutter[rowIdx]
	if labels.old == "" && r.OldLine > 0 {
		labels.old = strconv.Itoa(r.OldLine)
	}
	if labels.new == "" && r.NewLine > 0 {
		labels.new = strconv.Itoa(r.NewLine)
	}
	for i, label := range [2]string{labels.old, labels.new} {
		if label != "" {
			ui.Text(c.Key(i), label).Absolute().Start(start + float32(i)*(spec.gutterColW+diffGutterGap)).Top(diffRowTopInset).
				Font(spec.monoFont).FontSize(spec.diffMetaFont).TextColor(spec.tones.Tertiary).
				FontFeatures("tnum").TextAlign(ui.End).SingleLine().Width(spec.gutterColW).Unselectable()
		}
	}
}

func (ex *Controller) renderFilePreviewDiffView(c *ui.Context, args filePreviewViewArgs, services ui.Services) {
	t, p, tx, blockID, fp := args.t, args.p, args.tx, args.blockID, args.fp
	if len(fp.diffView.diffRows) == 0 {
		body := tx.FilePreviewEmptyDiffBody()
		if fp.diffView.diffMovePath != "" {
			relMove := kit.FirstNonEmptyString(kit.RelPath(fp.projectRoot, fp.diffView.diffMovePath), fp.diffView.diffMovePath)
			body = "→ " + relMove
		}
		ex.renderEmptyCard(c, p, tx, kit.DiffIcon, kit.RemotePathBase(fp.displayPath(tx)), body, nil)
		return
	}

	tones := ex.host.ChatTones(t, p)
	ct := ex.host.CardColors(t, p, tones)
	onDisk := fp.onDisk()

	digits := max(2, len(strconv.Itoa(fp.diffView.diffMaxLine)))
	gutterColW := float32(digits)*7.4 + 6
	gutterW := gutterColW*2 + diffGutterGap
	direction := c.Direction()

	scrollWrap := ui.Box(c.Key("fp-diff-wrap-" + blockID)).Grow(1).MinHeight(0).MinWidth(0)
	scrollWrap.Children(func() {
		var sc ui.Element
		if fp.softWrap {
			sc = ui.Scroll(c.Key("fp-diff-scroll-" + blockID))
		} else {
			sc = ui.ScrollBoth(c.Key("fp-diff-scroll-" + blockID))
		}
		sc.Fill().TrackScroll(&fp.diffView.diffScroll).ScrollbarAxes(!fp.softWrap, true).KeepScrollbars(true).MinWidth(0)
		ex.bindFilePreviewDiffContextMenu(c, sc, tx, services, blockID, fp, onDisk)
		sc.Children(func() {
			monoFont := ex.host.MonoFontFamily()
			diffTextFont := ex.host.ScaledCardMonoFont(kit.FontLabel)
			diffMetaFont := ex.host.ScaledCardMonoFont(kit.FontCaption)
			fp.diffView.highlights.prepare(fp.path, fp.diffView.diffRows, t, p, tones)

			type fpDiffResizeFreeze struct {
				colHandle   ui.Handle
				frozen      bool
				frozenColW  float32
				frozenPaneW float32
			}
			rf := ui.Local(scrollWrap, "fp-diff-resize-freeze", func() fpDiffResizeFreeze {
				return fpDiffResizeFreeze{}
			})
			if fp.softWrap && kit.WorkspaceResizeMoving(c) {
				if !rf.frozen {
					if curColW := rf.colHandle.Bounds(c).W; curColW > 1 {
						rf.frozen = true
						rf.frozenColW = curColW
						rf.frozenPaneW = args.paneW
					}
				}
			} else {
				rf.frozen = false
			}
			effPaneW := args.paneW
			if rf.frozen && rf.frozenPaneW > 1 {
				effPaneW = rf.frozenPaneW
			}

			listCol := ui.Column(c.Key(fp.diffView.revision)).Bind(&rf.colHandle).Padding(6, 0).Selectable()
			ex.host.AttachPanelSelectable(c, previewHostBlockID(blockID), ex.selectionSource(blockID, "diff"), listCol)
			if fp.softWrap {
				if rf.frozen && rf.frozenColW > 1 {
					listCol.Width(rf.frozenColW).MinWidth(0).Shrink(0)
				} else {
					listCol.FillWidth().MinWidth(0)
				}
			} else {
				kit.FillScrollViewWidth(listCol, sc)
			}
			scViewH := kit.ScrollViewH(c, sc)
			rowH := fp.diffView.diffRowH
			if rowH < 16 {
				rowH = max(float32(20), diffTextFont*1.45+3)
			}
			spec := filePreviewDiffRowSpec{
				p: p, tones: tones, ct: ct, fp: fp,
				monoFont: monoFont, diffTextFont: diffTextFont, diffMetaFont: diffMetaFont,
				gutterW: gutterW, gutterColW: gutterColW,
				addBar: diffRowBar(direction, ct.AddBar), delBar: diffRowBar(direction, ct.DelBar),
			}
			lastWrap := ui.Local(listCol, "diff-wrap-metrics", func() diffWrapMetrics { return diffWrapMetrics{} })
			listCol.Children(func() {
				if fp.softWrap {
					spec.wrapBand = lastWrap.highlightBand(c, spec, listCol, effPaneW)
				} else {
					*lastWrap = diffWrapMetrics{}
				}
				sectionY := float32(6)
				if fp.diffView.diffMovePath != "" {
					relMove := kit.FirstNonEmptyString(kit.RelPath(fp.projectRoot, fp.diffView.diffMovePath), fp.diffView.diffMovePath)
					ui.Row(c.Key("fp-diff-move-"+blockID)).Padding(4, 12).Gap(6).FillWidth().Background(ct.HunkBg).
						AlignItems(ui.Center).MinWidth(0).Children(func() {
						kit.AgentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
						ui.Text(c, "→ "+relMove).Font(monoFont).FontSize(diffMetaFont).TextColor(tones.Secondary).
							SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					})
					sectionY += 28
				}

				if fp.softWrap && len(fp.diffView.diffRows) > 60 {
					revision := strconv.FormatUint(fp.diffView.revision, 10)
					kit.RenderVirtualChunks(c, kit.VirtualChunkOpts{
						CacheKey:  "fp-diff-vchunk-" + blockID,
						KeySig:    revision,
						KeepAll:   kit.TextInUse(listCol, "diff-"+revision),
						Total:     len(fp.diffView.diffRows),
						Scroll:    &fp.diffView.diffScroll,
						ListY:     sectionY,
						ViewH:     scViewH,
						FillWidth: true,
						EstRowH:   func(int) float32 { return rowH },
						RenderRow: func(i int) { renderFilePreviewDiffRow(c, spec, i) },
					})
					return
				}
				firstRow, lastRow := 0, len(fp.diffView.diffRows)
				var topPadH, botPadH float32
				if !fp.softWrap && len(fp.diffView.diffRows) > 60 {
					var active bool
					firstRow, lastRow, topPadH, botPadH, active = kit.VirtualRowRange(fp.diffView.diffScroll.Y, scViewH, sectionY, rowH, 0, len(fp.diffView.diffRows), max(300, scViewH*0.6))
					if active && firstRow == lastRow {
						if topPadH > 0 {
							ui.Box(c.Key("fp-diff-vpad-all-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
						}
						return
					}
				}
				if topPadH > 0 {
					ui.Box(c.Key("fp-diff-vpad-top-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
				}
				measured := false
				for rowIdx := firstRow; rowIdx < lastRow; rowIdx++ {
					rowEl := renderFilePreviewDiffRow(c, spec, rowIdx)
					if !measured && !fp.softWrap && fp.diffView.diffRows[rowIdx].Kind != "hunk" {
						if h := rowEl.LayoutBounds().H; h >= 16 && h <= 48 {
							fp.diffView.diffRowH = h
							measured = true
						}
					}
				}
				if botPadH > 0 {
					ui.Box(c.Key("fp-diff-vpad-bot-" + blockID)).FillWidth().Height(botPadH).Shrink(0)
				}
			})
		})
		kit.BackSwipeSideways(c, "fp-diff-back", &fp.diffView.diffScroll)
	})
}

func (ex *Controller) renderFilePreviewCodeView(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, services ui.Services, blockID string, fp *filePreviewPane) {
	fp.edState.Theme = kit.AppEditorTheme(t, p)
	if strings.TrimSpace(ex.host.MonoFontFamilyPref()) == "" && ex.host.ContentFontDelta() == 0 {
		fp.edState.Font = ui.Font{}
	} else {
		fp.edState.Font = ui.Font{Family: ex.host.MonoFontFamily(), Size: max(10, 13+ex.host.ContentFontDelta())}
	}
	if math.Abs(float64(ex.host.ProseLineHeight()-kit.DefaultProseLineHeight)) < 0.005 {
		fp.edState.LineHeight = 0
	} else {
		fp.edState.LineHeight = max(1.2, ex.host.ProseLineHeight()-0.02)
	}
	fp.edState.SoftWrap = fp.softWrap
	fp.edState.ReadOnly = !fp.edit.editing
	if buf := fp.edState.Buffer; buf != nil && fp.mdView.writing.Colors(buf) {
		buf.SetLanguage(editor.LanguageForText(kit.RemotePathBase(fp.path), buf.String()))
	}
	fp.edState.NoScrollPastEnd = true
	fp.edState.KeepScrollbars = true
	ex.bindFilePreviewEditorSaveShortcut(fp)

	if fp.targetLine > 0 && fp.edState.Buffer != nil {
		total := max(1, fp.edState.Buffer.LineCount())
		start0 := max(0, min(fp.targetLine-1, total-1))
		end0 := start0
		if fp.targetEndLine > fp.targetLine {
			end0 = max(start0, min(fp.targetEndLine-1, total-1))
		}
		wash := p.Accent.Alpha(0.12)
		if t.Dark {
			wash = p.Accent.Alpha(0.18)
		}
		fp.edState.LineBackgrounds = []editor.LineBackground{{First: start0, Last: end0, Color: wash}}
		markEnd := min(end0, start0+50)
		marks := make([]editor.GutterMark, 0, markEnd-start0+1)
		for ln := start0; ln <= markEnd; ln++ {
			marks = append(marks, editor.GutterMark{Line: ln, Color: p.Accent})
		}
		fp.edState.GutterMarks = marks
	} else {
		fp.edState.LineBackgrounds = nil
		fp.edState.GutterMarks = nil
	}

	fp.edState.RenderFindBar = func(ctx *ui.Context, bar ui.Element, f *editor.FindBar) {
		renderEditorFindBar(ctx, p, tx, bar, f)
	}
	fp.edState.RenderGoToLine = func(ctx *ui.Context, bar ui.Element, g *editor.GoToLineBar) {
		renderEditorGoToLine(ctx, p, tx, bar, g)
	}
	if ex.host.UseTouchUI(c) {
		fp.edState.ContextMenu = nil
	} else {
		fp.edState.ContextMenu = func(menu *ui.Menu) {
			ex.appendAddToChatMenu(c, menu, tx, blockID, fp)
			if menu.Item(tx.FilePreviewGoToLine()).Chosen() {
				fp.edState.Run(editor.GoToLine)
			}
			if fp.edState.Buffer != nil && !fp.partly() && menu.Item(tx.FilePreviewCopyContent()).Chosen() {
				services.WriteClipboard(fp.edState.Buffer.String())
				ex.host.QueueToast("success", tx.FilePreviewCopiedContent(), "")
			}
			if menu.Item(tx.AgentCopyPath()).Chosen() {
				services.WriteClipboard(fp.path)
				ex.host.QueueToast("success", tx.FilePreviewCopiedPath(), "")
			}
			if filePreviewCanCopyContext(fp) {
				if menu.Item(tx.FilePreviewCopyAsContext()).Chosen() {
					ex.filePreviewCopyContext(c, services, fp)
					ex.host.QueueToast("success", tx.FilePreviewCopiedPath(), "")
				}
			}
			if fp.targetLine > 0 {
				tgt := kit.FilePreviewTarget{Path: fp.path, Line: fp.targetLine, EndLine: fp.targetEndLine, Col: fp.targetCol}
				if menu.Item(tx.FilePreviewCopyPathWithLine()).Chosen() {
					services.WriteClipboard(tgt.FormatPathWithLine())
					ex.host.QueueToast("success", tx.FilePreviewCopiedPath(), "")
				}
			}
			if ex.host.CanOpenInLocalHostShell(fp.serverID) && menu.Item(tx.FilePreviewRevealInFinder()).Chosen() && ex.host.RuntimeReady() {
				go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
			}
		}
	}

	if fp.appliedJumpSeq != fp.pendingJumpSeq && fp.edState.ViewportHeight() > 0 {
		if fp.targetLine > 0 {
			fp.edState.GoTo(fp.clampedTargetPos())
			fp.edState.Run(editor.ScrollCursorCenter)
		} else {
			fp.edState.SetScrollY(0)
		}
		fp.appliedJumpSeq = fp.pendingJumpSeq
	}

	var edEl ui.Element
	kit.RenderResizeSmoothSurface(c, "fp-code-wrap-"+blockID, fp.softWrap, kit.ResizeSmoothWebViewOpts{BackSwipe: !fp.softWrap}, func() ui.Element {
		edEl = editor.View(c, &fp.edState).MinHeight(0).MinWidth(0)
		return edEl
	})
	ex.host.SyncPanelEditorSelection(c, previewHostBlockID(blockID), ex.selectionSource(blockID, "file"), &fp.edState, edEl)
}

func (ex *Controller) renderFilePreviewAudioView(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	disableMotion := ex.host.MotionDisabled(c)
	ex.host.ScheduleAudioPlaybackRefresh(c, disableMotion)

	audioSource := fp.mediaSourcePath()
	meta := ex.host.ProbeAudioMeta(audioSource)
	active, playing, pos, dur, playErr := ex.host.AudioPlaybackState(audioSource)
	if dur <= 0 {
		dur = meta.Duration
	}
	errMsg := kit.FirstNonEmptyString(playErr, meta.Err)

	wrap := ui.Column(c.Key("fp-audio-wrap-" + blockID)).Fill().Center().Padding(24)
	wrap.Children(func() {
		card := ui.Column(c.Key("fp-audio-card-"+blockID)).
			WidthPercent(100).MaxWidth(440).Padding(22, 24).Radius(14).Gap(16).
			Background(p.SurfaceSubtle).Border(0.5, p.Border)
		card.Children(func() {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(34, 34).Radius(10).Center().Shrink(0).
					Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.24)).
					Children(func() {
						kit.AudioWaveIcon.StandardView(c, p.AccentOnContainer)
					})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, kit.RemotePathBase(fp.path)).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).
						TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(c, tx.AgentAudioPreviewSubtitle()).FontSize(kit.FontLabel).
						TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
			})

			if meta.Format != "" || meta.SampleRate > 0 || meta.Channels > 0 {
				ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					renderBadge := func(label string) {
						ui.Box(c).Padding(2, 7).Radius(5).Background(p.SurfaceRaised).Border(0.5, p.Border).Children(func() {
							ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
						})
					}
					if meta.Format != "" {
						renderBadge(strings.ToUpper(meta.Format))
					}
					if meta.SampleRate > 0 {
						renderBadge(fmt.Sprintf("%d Hz", meta.SampleRate))
					}
					if meta.Channels > 0 {
						renderBadge(strconv.Itoa(meta.Channels) + "ch")
					}
				})
			}

			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				playLabel := tx.AgentAudioPlay()
				playIcon := kit.PlayIcon
				if playing {
					playLabel = tx.AgentAudioStop()
					playIcon = kit.PauseIcon
				}
				canPlay := meta.Err == "" || active
				playBg := p.Accent
				playFg := p.AccentOnSolid
				if !canPlay {
					playBg = p.SurfaceRaised
					playFg = p.Muted
				}
				playBtn := ui.ButtonBase(c.Key("fp-audio-play-"+blockID)).
					Size(38, 38).Radius(19).Center().Shrink(0).
					Background(playBg).Label(playLabel).Tooltip(playLabel).Disabled(!canPlay)
				if canPlay {
					if playBtn.Pressed() {
						playBtn.Background(p.Accent.Alpha(0.84))
						if !disableMotion && !kit.UsesTouchControls(c) {
							playBtn.Scale(0.96, 0.96)
						}
					} else if playBtn.Hovered() {
						playBtn.Background(p.Accent.Alpha(0.92))
					}
				}
				playBtn.Children(func() {
					playIcon.StandardView(c, playFg)
				})
				playBtn.OnClick(func() {
					if !canPlay {
						return
					}
					ex.host.ToggleAudioPlayback(audioSource)
				})

				ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
					var frac float32
					if active && dur > 0 {
						frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
					}
					scrub := ui.ButtonBase(c.Key("fp-audio-scrub-" + blockID)).
						FillWidth().Height(20).Radius(6).
						Label(tx.AgentAudioPreviewSubtitle()).Disabled(dur <= 0 || meta.Err != "")
					scrubbing := kit.BindScrubberDrag(c, scrub, dur > 0 && meta.Err == "", func(targetFrac float64) {
						if !active {
							ex.host.ToggleAudioPlayback(audioSource)
						}
						ex.host.SeekAudioPlayback(targetFrac)
					})
					// The exit transition can paint this scrubber after the element expires.
					showThumb := active || scrub.Hovered() || scrubbing
					scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
						trackH := float32(4)
						ty := r.Y + (r.H-trackH)*0.5
						pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.Border.Alpha(0.9), 2)
						if frac > 0 {
							pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2)
						}
						if showThumb {
							kx := r.X + r.W*frac - 5
							ky := r.Y + r.H*0.5 - 5
							pt.Fill(ui.Rect{X: kx, Y: ky, W: 10, H: 10}, p.Accent, 5)
						}
					})

					shownPos := time.Duration(0)
					if active {
						shownPos = pos
					}
					ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
						ui.Text(c, kit.FormatAudioClock(shownPos)).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
						ui.Text(c, kit.FormatAudioClock(dur)).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
					})
				})
			})

			if errMsg != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(0.08)).Border(0.5, p.Danger.Alpha(0.28)).
					Children(func() {
						ui.Text(c, errMsg).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
					})
			}
		})
	})
}

func (ex *Controller) renderFilePreviewStatusFooter(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if fp.load.waiting && !fp.isShowingDiff() {
		// What it says comes with the file.
		ui.Row(c.Key("fp-footer-" + blockID)).MinHeight(24).Shrink(0)
		return
	}
	if ex.renderStructuredPreviewFooter(c, p, tx, blockID, fp) {
		return
	}
	if fp.isShowingDiff() {
		ex.renderFilePreviewDiffFooter(c, p, tx, blockID, fp)
		return
	}
	if fp.kind == fileKindAudio {
		ex.renderFilePreviewAudioFooter(c, p, blockID, fp)
		return
	}
	if fp.kind == fileKindVideo {
		ex.renderFilePreviewVideoFooter(c, p, tx, blockID, fp)
		return
	}
	if fp.kind == fileKindPDF {
		row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
		row.Children(func() {
			ui.Text(c, "PDF").FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Box(c).Grow(1)
		})
		return
	}
	if fp.kind == fileKindCSV && fp.richView.csvPreviewMode && fp.richView.csvData != nil {
		ex.renderFilePreviewCSVFooter(c, p, tx, blockID, fp)
		return
	}
	if fp.kind == fileKindAsset && (fp.richView.asset.previewMode || fp.textContent == "") {
		row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
		row.Children(func() {
			ui.Text(c, assetKindLabel(tx, fp.richView.asset.kind, fp.path)).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			if !fp.modTime.IsZero() {
				if mt := explorerFormatCompactTime(tx, fp.modTime); mt != "" {
					ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, tx.FilePreviewModifiedAt(mt)).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
				}
			}
		})
		return
	}
	langText := fp.langName
	if fp.kind == fileKindCSV {
		langText = "CSV"
		if strings.EqualFold(kit.RemotePathExt(fp.path), ".tsv") || strings.EqualFold(kit.RemotePathExt(fp.path), ".tab") {
			langText = "TSV"
		}
	}
	if fp.kind == fileKindMarkdown && fp.frontMatter != nil && fp.frontMatter.IsSkill {
		langText = tx.FilePreviewSkillLabel()
	}
	if fp.kind == fileKindMarkdown && fp.agentContext != nil {
		langText = tx.FilePreviewAgentContext()
	}
	footerMinH, footerPadY := float32(24), float32(4)
	if ex.host.UseTouchUI(c) {
		footerMinH, footerPadY = 28, 5
	}
	if fp.kind == fileKindHTML {
		langText = "HTML"
		if fp.richView.htmlPreviewMode {
			row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(footerMinH).Shrink(0).Wrap().Padding(footerPadY, 14).Gap(8).AlignItems(ui.Center)
			row.Children(func() {
				ui.Text(c, langText).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
				ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
				ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				if fp.tokenEstimate > 0 {
					ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				}
				ui.Box(c).Grow(1)
			})
			return
		}
	}
	if langText == "" && fp.kind == fileKindImage {
		if ext := strings.TrimPrefix(strings.ToUpper(kit.RemotePathExt(fp.path)), "."); ext != "" {
			langText = ext
		}
	}
	if langText == "" {
		langText = tx.FilePreviewPlainText()
	}
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(footerMinH).Shrink(0).Wrap().Padding(footerPadY, 14).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, langText).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
		ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		if fp.kind == fileKindImage && fp.mediaView.imgW > 0 && fp.mediaView.imgH > 0 {
			ui.Text(c, fmt.Sprintf("%d × %d px", fp.mediaView.imgW, fp.mediaView.imgH)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		} else {
			lines := strconv.Itoa(fp.lineCount)
			if fp.partly() {
				lines = "…"
			}
			ui.Text(c, tx.FilePreviewStatusLines(lines)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		if fp.tokenEstimate > 0 {
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		if !fp.modTime.IsZero() {
			if mt := explorerFormatCompactTime(tx, fp.modTime); mt != "" {
				ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
				ui.Text(c, tx.FilePreviewModifiedAt(mt)).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			}
		}

		ui.Box(c).Grow(1)

		if fp.edit.editing {
			if fp.isDirty() {
				ui.Text(c, tx.FilePreviewUnsaved()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Warning).SingleLine()
			} else if !fp.edit.savedAt.IsZero() && time.Since(fp.edit.savedAt) < 3*time.Second {
				ui.Text(c, tx.FilePreviewSaved()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Success).SingleLine()
			}
		} else if fp.showingSourceText() && fp.edState.Buffer != nil {
			ui.Text(c, tx.FilePreviewReadOnly()).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		}

		if fp.showingSourceText() && fp.edState.Buffer != nil {
			cur := fp.edState.CursorPos()
			posLabel := tx.FilePreviewStatusCursor(strconv.Itoa(cur.Line+1), strconv.Itoa(cur.Col+1))
			btn := ui.ButtonBase(c.Key("fp-cursor-btn-"+blockID)).Height(18).Padding(0, 6).Radius(4).Center().
				Label(tx.FilePreviewGoToLine()).Tooltip(tx.FilePreviewGoToLine())
			if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if btn.Hovered() {
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				ui.Text(c, posLabel).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			})
			btn.OnClick(func() { fp.edState.Run(editor.GoToLine) })
		}
	})
}

func (ex *Controller) renderFilePreviewDiffFooter(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	langText := fp.langName
	if langText == "" {
		if l := editor.LanguageFor(kit.RemotePathBase(fp.path)); l != nil {
			langText = l.Name
		} else {
			langText = tx.FilePreviewPlainText()
		}
	}
	onDisk := fp.onDisk()
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, langText).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
		ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		if fp.diffView.diffAdditions > 0 || fp.diffView.diffDeletions > 0 {
			monoFont := ex.host.MonoFontFamily()
			badgeFont := ex.host.ScaledCardMonoFont(kit.FontCaption)
			if fp.diffView.diffAdditions > 0 {
				ui.Text(c, "+"+strconv.Itoa(fp.diffView.diffAdditions)).Font(monoFont).FontSize(badgeFont).
					TextColor(p.Success).FontFeatures("tnum").SingleLine()
			}
			if fp.diffView.diffDeletions > 0 {
				ui.Text(c, "-"+strconv.Itoa(fp.diffView.diffDeletions)).Font(monoFont).FontSize(badgeFont).
					TextColor(p.Danger).FontFeatures("tnum").SingleLine()
			}
		} else {
			ui.Text(c, tx.FilePreviewStatusLines("0")).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		if fp.turnDiffSessionID == "" {
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
			switch {
			case onDisk:
				ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			case fp.diffView.diffKind == "delete":
				ui.Text(c, tx.AgentToolDiffDeleted()).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			default:
				ui.Text(c, tx.FilePreviewNotOnDiskYet()).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			}
		}
		ui.Box(c).Grow(1)
	})
}

func (ex *Controller) renderFilePreviewAudioFooter(c *ui.Context, p kit.Palette, blockID string, fp *filePreviewPane) {
	langText := fp.langName
	meta := ex.host.ProbeAudioMeta(fp.mediaSourcePath())
	if meta.Format != "" {
		langText = strings.ToUpper(meta.Format)
	} else if ext := strings.TrimPrefix(strings.ToUpper(kit.RemotePathExt(fp.path)), "."); ext != "" {
		langText = ext
	}
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		if langText != "" {
			ui.Text(c, langText).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		}
		if meta.SampleRate > 0 {
			ui.Text(c, fmt.Sprintf("%d Hz", meta.SampleRate)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		}
		if meta.Channels > 0 {
			ui.Text(c, strconv.Itoa(meta.Channels)+"ch").FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		}
		if meta.Duration > 0 {
			ui.Text(c, kit.FormatAudioClock(meta.Duration)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		}
		ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		ui.Box(c).Grow(1)
	})
}

func (ex *Controller) renderFilePreviewVideoFooter(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	ext := strings.TrimPrefix(strings.ToUpper(kit.RemotePathExt(fp.path)), ".")
	if ext == "" {
		ext = tx.FilePreviewVideoTitle()
	}
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, ext).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
		vw, vh, vd := fp.platformVideoFooterMetrics()
		if fp.mediaView.videoPlayer != nil {
			vw, vh = fp.mediaView.videoPlayer.Size()
			vd = fp.mediaView.videoPlayer.Duration()
		}
		if look := fp.mediaView.stream.look; look.Width > 0 {
			// The file's own size, also while a smaller version plays.
			vw, vh = look.Width, look.Height
		}
		if vw > 0 && vh > 0 {
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, fmt.Sprintf("%d × %d px", vw, vh)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		if vd > 0 {
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, kit.FormatMediaClock(vd)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		ui.Box(c).Grow(1)
	})
}

func (ex *Controller) renderFilePreviewCSVFooter(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	label := "CSV"
	if fp.richView.csvData.Delimiter == '\t' || strings.EqualFold(kit.RemotePathExt(fp.path), ".tsv") || strings.EqualFold(kit.RemotePathExt(fp.path), ".tab") {
		label = "TSV"
	}
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
		ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, tx.FilePreviewStatusRows(fp.richView.csvData.dataRowCount())).
			FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, tx.FilePreviewStatusColumns(len(fp.richView.csvData.Columns))).
			FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		if fp.tokenEstimate > 0 {
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		ui.Box(c).Grow(1)
	})
}
