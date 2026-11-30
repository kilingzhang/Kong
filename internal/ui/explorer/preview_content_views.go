package explorer

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (ex *Controller) bindFilePreviewDiffContextMenu(c *ui.Context, sc ui.Element, tx locales.Messages, services ui.Services, fp *filePreviewPane, onDisk bool) {
	if ex.host.UseTouchUI(c) {
		return
	}
	sc.ContextMenu(func(menu *ui.Menu) {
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

func (ex *Controller) ensureFilePreviewDiffSpans(t *ui.Theme, p kit.Palette, tones kit.PreviewTones, fp *filePreviewPane) {
	if fp.diffView.diffSpansCache != nil &&
		fp.diffView.diffSpansDark == t.Dark &&
		fp.diffView.diffSpansRows == len(fp.diffView.diffRows) &&
		fp.diffView.diffSpansRaw == fp.diffView.diffRaw &&
		fp.diffView.diffSpansPath == fp.path {
		return
	}
	edTheme := kit.AppEditorTheme(t, p)
	lang := editor.LanguageFor(filepath.Base(fp.path))
	cache := make([][]ui.Span, len(fp.diffView.diffRows))
	var lexState uint64
	var lastKind string
	for idx, r := range fp.diffView.diffRows {
		if r.Kind == "hunk" {
			lexState = 0
			lastKind = "hunk"
			continue
		}
		var prefixCol, baseTextCol ui.Color
		switch r.Kind {
		case "add":
			prefixCol = p.Success
			baseTextCol = p.Text
			if lastKind == "del" {
				lexState = 0
			}
		case "del":
			prefixCol = p.Danger
			baseTextCol = p.Text.Mix(p.Danger, 0.2)
			lexState = 0
		default:
			baseTextCol = tones.Secondary
		}
		lastKind = r.Kind
		if len(r.Raw) > 0 && (r.Kind == "add" || r.Kind == "del" || r.Raw[0] == ' ') {
			prefix := r.Raw[:1]
			code := r.Raw[1:]
			var codeSpans []ui.Span
			if r.Kind == "del" {
				codeSpans, _ = kit.TokenizeLine(lang, edTheme, 0, code, baseTextCol)
			} else {
				codeSpans, lexState = kit.TokenizeLine(lang, edTheme, lexState, code, baseTextCol)
			}
			if len(codeSpans) == 1 && code == "" {
				codeSpans = nil
			}
			allSpans := make([]ui.Span, 1+len(codeSpans))
			allSpans[0] = ui.Span{Text: prefix, Color: prefixCol, Weight: 600}
			copy(allSpans[1:], codeSpans)
			cache[idx] = allSpans
		}
	}
	fp.diffView.diffSpansCache = cache
	fp.diffView.diffSpansDark = t.Dark
	fp.diffView.diffSpansRows = len(fp.diffView.diffRows)
	fp.diffView.diffSpansRaw = fp.diffView.diffRaw
	fp.diffView.diffSpansPath = fp.path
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
}

func renderFilePreviewDiffRow(c *ui.Context, spec filePreviewDiffRowSpec, rowIdx int) ui.Element {
	fp, p, tones, ct := spec.fp, spec.p, spec.tones, spec.ct
	r := fp.diffView.diffRows[rowIdx]
	if r.Kind == "hunk" {
		return ui.Row(c).Padding(4, 12).FillWidth().Background(ct.HunkBg).MinWidth(0).Children(func() {
			ui.Text(c, r.Raw).Font(spec.monoFont).FontSize(spec.diffMetaFont).TextColor(tones.Tertiary).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		})
	}

	var rowBg, barCol, baseTextCol ui.Color
	switch r.Kind {
	case "add":
		rowBg = ct.AddBg
		barCol = ct.AddBar
		baseTextCol = p.Text
	case "del":
		rowBg = ct.DelBg
		barCol = ct.DelBar
		baseTextCol = p.Text.Mix(p.Danger, 0.2)
	default:
		baseTextCol = tones.Secondary
	}

	rowEl := ui.Row(c).FillWidth().AlignItems(ui.Stretch)
	if fp.softWrap {
		rowEl.MinWidth(0)
	}
	if rowBg.A > 0 {
		rowEl.Background(rowBg)
	}
	rowEl.Children(func() {
		if barCol.A > 0 {
			ui.Box(c).Width(2.5).Shrink(0).Background(barCol)
		} else {
			ui.Box(c).Width(2.5).Shrink(0)
		}

		inner := ui.Row(c).Padding(1.5, 14, 1.5, 8).Gap(8).AlignItems(ui.Start).Grow(1)
		if fp.softWrap {
			inner.MinWidth(0)
		}
		inner.Children(func() {
			if fp.diffView.diffHasHunks {
				oldStr, newStr := "", ""
				if r.OldLine > 0 {
					oldStr = strconv.Itoa(r.OldLine)
				}
				if r.NewLine > 0 {
					newStr = strconv.Itoa(r.NewLine)
				}
				ui.Row(c).Width(spec.gutterW).Gap(4).Shrink(0).Children(func() {
					ui.Text(c, oldStr).Font(spec.monoFont).FontSize(spec.diffMetaFont).TextColor(tones.Tertiary).
						FontFeatures("tnum").TextAlign(ui.End).SingleLine().Width(spec.gutterColW).Unselectable()
					ui.Text(c, newStr).Font(spec.monoFont).FontSize(spec.diffMetaFont).TextColor(tones.Tertiary).
						FontFeatures("tnum").TextAlign(ui.End).SingleLine().Width(spec.gutterColW).Unselectable()
				})
			}

			if rowIdx < len(fp.diffView.diffSpansCache) && len(fp.diffView.diffSpansCache[rowIdx]) > 0 {
				rt := ui.RichText(c, fp.diffView.diffSpansCache[rowIdx]...).Font(spec.monoFont).FontSize(spec.diffTextFont)
				if fp.softWrap {
					rt.MinWidth(0).Grow(1)
				} else {
					rt.SingleLine().Shrink(0)
				}
			} else {
				display := r.Raw
				if display == "" {
					display = " "
				}
				txt := ui.Text(c, display).Font(spec.monoFont).FontSize(spec.diffTextFont).TextColor(baseTextCol)
				if fp.softWrap {
					txt.MinWidth(0).Grow(1)
				} else {
					txt.SingleLine().Shrink(0)
				}
			}
		})
	})
	return rowEl
}

func (ex *Controller) renderFilePreviewDiffView(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, services ui.Services, blockID string, fp *filePreviewPane) {
	if len(fp.diffView.diffRows) == 0 {
		body := tx.FilePreviewEmptyDiffBody()
		if fp.diffView.diffMovePath != "" {
			relMove := kit.FirstNonEmptyString(kit.RelPath(fp.projectRoot, fp.diffView.diffMovePath), fp.diffView.diffMovePath)
			body = "→ " + relMove
		}
		ex.renderEmptyCard(c, p, tx, kit.DiffIcon, filepath.Base(fp.displayPath(tx)), body, nil)
		return
	}

	tones := ex.host.ChatTones(t, p)
	ct := ex.host.CardColors(t, p, tones)
	onDisk := !fp.loading && fp.kind != fileKindNotFound && fp.kind != fileKindEmpty

	digits := max(2, len(strconv.Itoa(fp.diffView.diffMaxLine)))
	gutterColW := float32(digits)*7.4 + 6
	gutterW := gutterColW*2 + 4

	scrollWrap := ui.Box(c.Key("fp-diff-wrap-" + blockID)).Grow(1).MinHeight(0).MinWidth(0)
	scrollWrap.Children(func() {
		var sc ui.Element
		if fp.softWrap {
			sc = ui.Scroll(c.Key("fp-diff-scroll-" + blockID))
		} else {
			sc = ui.ScrollBoth(c.Key("fp-diff-scroll-" + blockID))
		}
		sc.Fill().TrackScroll(&fp.diffView.diffScroll).ScrollbarAxes(!fp.softWrap, true).KeepScrollbars(true).MinWidth(0)
		ex.bindFilePreviewDiffContextMenu(c, sc, tx, services, fp, onDisk)
		sc.Children(func() {
			monoFont := ex.host.MonoFontFamily()
			diffTextFont := ex.host.ScaledCardMonoFont(12)
			diffMetaFont := ex.host.ScaledCardMonoFont(11)
			ex.ensureFilePreviewDiffSpans(t, p, tones, fp)

			listCol := ui.Column(c.Key("fp-diff-list-"+blockID)).Padding(6, 0).MinWidthPercent(100).Selectable()
			ex.host.AttachPanelSelectable(c, blockID, kit.TextSelectionSource{Kind: "diff", FilePath: fp.path}, listCol)
			if fp.softWrap {
				listCol.FillWidth().MinWidth(0)
			}
			scViewH := sc.LayoutBounds().H
			if scViewH <= 0 {
				scViewH = scrollWrap.LayoutBounds().H
			}
			rowH := fp.diffView.diffRowH
			if rowH < 16 {
				rowH = max(float32(20), diffTextFont*1.45+3)
			}
			spec := filePreviewDiffRowSpec{
				p: p, tones: tones, ct: ct, fp: fp,
				monoFont: monoFont, diffTextFont: diffTextFont, diffMetaFont: diffMetaFont,
				gutterW: gutterW, gutterColW: gutterColW,
			}
			listCol.Children(func() {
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

				firstRow, lastRow := 0, len(fp.diffView.diffRows)
				var topPadH, botPadH float32
				if !fp.softWrap && len(fp.diffView.diffRows) > 60 && scViewH > 0 {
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
	fp.edState.ReadOnly = true
	fp.edState.NoScrollPastEnd = true
	fp.edState.KeepScrollbars = true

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
			if menu.Item(tx.FilePreviewGoToLine()).Chosen() {
				fp.edState.Run(editor.GoToLine)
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

	edEl := editor.View(c, &fp.edState).Fill().MinHeight(0).MinWidth(0)
	ex.host.SyncPanelEditorSelection(c, blockID, kit.TextSelectionSource{Kind: "file", FilePath: fp.path}, &fp.edState, edEl)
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
					ui.Text(c, filepath.Base(fp.path)).FontSize(14).FontWeight(600).
						TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(c, tx.AgentAudioPreviewSubtitle()).FontSize(11.5).
						TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
			})

			if meta.Format != "" || meta.SampleRate > 0 || meta.Channels > 0 {
				ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					renderBadge := func(label string) {
						ui.Box(c).Padding(2, 7).Radius(5).Background(p.SurfaceRaised).Border(0.5, p.Border).Children(func() {
							ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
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
					scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
						trackH := float32(4)
						ty := r.Y + (r.H-trackH)*0.5
						pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.Border.Alpha(0.9), 2)
						if frac > 0 {
							pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2)
						}
						if active || scrub.Hovered() {
							kx := r.X + r.W*frac - 5
							ky := r.Y + r.H*0.5 - 5
							pt.Fill(ui.Rect{X: kx, Y: ky, W: 10, H: 10}, p.Accent, 5)
						}
					})
					seekAtPointer := func() {
						if dur <= 0 || meta.Err != "" {
							return
						}
						b := scrub.LayoutBounds()
						px, _, ok := scrub.PointerPosition()
						if !ok || b.W <= 0 {
							return
						}
						targetFrac := max(0.0, min(1.0, float64(px)/float64(b.W)))
						if !active {
							ex.host.ToggleAudioPlayback(audioSource)
						}
						ex.host.SeekAudioPlayback(targetFrac)
					}
					if _, _, held := scrub.Dragged(); held {
						seekAtPointer()
					}
					scrub.OnClick(seekAtPointer)

					shownPos := time.Duration(0)
					if active {
						shownPos = pos
					}
					ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
						ui.Text(c, kit.FormatAudioClock(shownPos)).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
						ui.Text(c, kit.FormatAudioClock(dur)).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
					})
				})
			})

			if errMsg != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(0.08)).Border(0.5, p.Danger.Alpha(0.28)).
					Children(func() {
						ui.Text(c, errMsg).FontSize(11.5).TextColor(p.Danger).Selectable()
					})
			}
		})
	})
}

func (ex *Controller) renderFilePreviewStatusFooter(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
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
			ui.Text(c, "PDF").FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Box(c).Grow(1)
		})
		return
	}
	if fp.kind == fileKindCSV && fp.richView.csvPreviewMode && fp.richView.csvData != nil {
		ex.renderFilePreviewCSVFooter(c, p, tx, blockID, fp)
		return
	}
	langText := fp.langName
	if fp.kind == fileKindCSV {
		langText = "CSV"
		if strings.EqualFold(filepath.Ext(fp.path), ".tsv") || strings.EqualFold(filepath.Ext(fp.path), ".tab") {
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
				ui.Text(c, langText).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
				ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
				ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				if fp.tokenEstimate > 0 {
					ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
					ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
				}
				ui.Box(c).Grow(1)
			})
			return
		}
	}
	if langText == "" && fp.kind == fileKindImage {
		if ext := strings.TrimPrefix(strings.ToUpper(filepath.Ext(fp.path)), "."); ext != "" {
			langText = ext
		}
	}
	if langText == "" {
		langText = tx.FilePreviewPlainText()
	}
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(footerMinH).Shrink(0).Wrap().Padding(footerPadY, 14).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, langText).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
		ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		if fp.kind == fileKindImage && fp.mediaView.imgW > 0 && fp.mediaView.imgH > 0 {
			ui.Text(c, fmt.Sprintf("%d × %d px", fp.mediaView.imgW, fp.mediaView.imgH)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		} else {
			ui.Text(c, tx.FilePreviewStatusLines(strconv.Itoa(fp.lineCount))).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		if fp.tokenEstimate > 0 {
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}

		ui.Box(c).Grow(1)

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
				ui.Text(c, posLabel).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			})
			btn.OnClick(func() { fp.edState.Run(editor.GoToLine) })
		}
	})
}

func (ex *Controller) renderFilePreviewDiffFooter(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	langText := fp.langName
	if langText == "" {
		if l := editor.LanguageFor(filepath.Base(fp.path)); l != nil {
			langText = l.Name
		} else {
			langText = tx.FilePreviewPlainText()
		}
	}
	onDisk := !fp.loading && fp.kind != fileKindNotFound && fp.kind != fileKindEmpty
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, langText).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
		ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		if fp.diffView.diffAdditions > 0 || fp.diffView.diffDeletions > 0 {
			monoFont := ex.host.MonoFontFamily()
			badgeFont := ex.host.ScaledCardMonoFont(11)
			if fp.diffView.diffAdditions > 0 {
				ui.Text(c, "+"+strconv.Itoa(fp.diffView.diffAdditions)).Font(monoFont).FontSize(badgeFont).
					TextColor(p.Success).FontFeatures("tnum").SingleLine()
			}
			if fp.diffView.diffDeletions > 0 {
				ui.Text(c, "-"+strconv.Itoa(fp.diffView.diffDeletions)).Font(monoFont).FontSize(badgeFont).
					TextColor(p.Danger).FontFeatures("tnum").SingleLine()
			}
		} else {
			ui.Text(c, tx.FilePreviewStatusLines("0")).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		if fp.turnDiffSessionID == "" {
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			switch {
			case onDisk:
				ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			case fp.diffView.diffKind == "delete":
				ui.Text(c, tx.AgentToolDiffDeleted()).FontSize(11).TextColor(p.Muted).SingleLine()
			default:
				ui.Text(c, tx.FilePreviewNotOnDiskYet()).FontSize(11).TextColor(p.Muted).SingleLine()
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
	} else if ext := strings.TrimPrefix(strings.ToUpper(filepath.Ext(fp.path)), "."); ext != "" {
		langText = ext
	}
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		if langText != "" {
			ui.Text(c, langText).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		}
		if meta.SampleRate > 0 {
			ui.Text(c, fmt.Sprintf("%d Hz", meta.SampleRate)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		}
		if meta.Channels > 0 {
			ui.Text(c, strconv.Itoa(meta.Channels)+"ch").FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		}
		if meta.Duration > 0 {
			ui.Text(c, kit.FormatAudioClock(meta.Duration)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		}
		ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		ui.Box(c).Grow(1)
	})
}

func (ex *Controller) renderFilePreviewVideoFooter(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	ext := strings.TrimPrefix(strings.ToUpper(filepath.Ext(fp.path)), ".")
	if ext == "" {
		ext = tx.FilePreviewVideoTitle()
	}
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, ext).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
		vw, vh, vd := fp.platformVideoFooterMetrics()
		if fp.mediaView.videoPlayer != nil {
			vw, vh = fp.mediaView.videoPlayer.Size()
			vd = fp.mediaView.videoPlayer.Duration()
		}
		if vw > 0 && vh > 0 {
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, fmt.Sprintf("%d × %d px", vw, vh)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		if vd > 0 {
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, kit.FormatMediaClock(vd)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		ui.Box(c).Grow(1)
	})
}

func (ex *Controller) renderFilePreviewCSVFooter(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	label := "CSV"
	if fp.richView.csvData.Delimiter == '\t' || strings.EqualFold(filepath.Ext(fp.path), ".tsv") || strings.EqualFold(filepath.Ext(fp.path), ".tab") {
		label = "TSV"
	}
	row := ui.Row(c.Key("fp-footer-"+blockID)).MinHeight(24).Shrink(0).Wrap().Padding(4, 12).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
		ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, tx.FilePreviewStatusRows(fp.richView.csvData.dataRowCount())).
			FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, tx.FilePreviewStatusColumns(len(fp.richView.csvData.Columns))).
			FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
		ui.Text(c, kit.FormatByteSize(fp.fileSize)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		if fp.tokenEstimate > 0 {
			ui.Text(c, "·").FontSize(11).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, filePreviewTokenLabel(tx, fp.tokenEstimate)).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
		}
		ui.Box(c).Grow(1)
	})
}
