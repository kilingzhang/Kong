package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"path/filepath"
	"strconv"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type gitDiffGutterArgs struct {
	reviewScope   string
	filePath      string
	monoFont      string
	row           kit.DiffRow
	rowIdx        int
	lineNum       int
	maxDiffLine   int
	side          string
	hasHunks      bool
	touchDiff     bool
	inReviewRange bool
}

func (a *app) renderGitChangesDiffBody(c *ui.Context, container ui.Element, rc *gitChangesRenderCtx) {
	t, p, tx, tones := rc.t, rc.p, rc.tx, rc.tones
	ct := a.agentCardColors(t, p, tones)
	wl, blk, gp := rc.wl, rc.blk, rc.gp
	sideBySide, disableMotion := rc.sideBySide, rc.disableMotion
	container.Grow(1).MinWidth(0).MinHeight(0).Fill().Children(func() {
		var selFile kongrpc.FSGitFileChange
		hasSel := false
		for _, f := range gp.summary.Files {
			if f.Path == gp.selectedPath {
				selFile = f
				hasSel = true
				break
			}
		}
		if !hasSel && len(gp.summary.Files) > 0 {
			selFile = gp.summary.Files[0]
			gp.selectedPath = selFile.Path
			hasSel = true
		}
		if !hasSel {
			return
		}
		a.ensureGitChangesFileDiff(blk.ID, gp, selFile.Path, selFile.Status == "U")
		entry := gp.fileDiffs[selFile.Path]
		reviewScope := gitReviewScopeKey(gp.serverID, gp.rootPath)
		scopeReviewComments := a.reviewCommentsForScope(reviewScope)

		ui.Row(c.Key("changes-diff-hdr-"+blk.ID)).FillWidth().MinHeight(a.touchControlSize(c, 32)).Padding(4, 10).Gap(6).AlignItems(ui.Center).
			Background(ct.HeaderBg).Children(func() {
			if !sideBySide && len(gp.summary.Files) > 1 {
				toggleList := ui.ButtonBase(c.Key("changes-files-toggle-"+blk.ID)).
					Grow(1).MinWidth(0).MinHeight(a.touchControlSize(c, 24)).Padding(0, 6).Radius(7).Gap(6).
					AlignItems(ui.Center).Justify(ui.Start).Label(selFile.Path)
				if toggleList.Pressed() {
					toggleList.Background(p.Pressed)
				} else if kit.TouchHover(c, toggleList) {
					toggleList.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(c, toggleList, 0.98, disableMotion)
				toggleList.Children(func() {
					targetDeg := float32(90)
					if gp.splitDrag.filesCollapsed {
						targetDeg = 0
					}
					var chevDeg float32
					if disableMotion {
						chevDeg = toggleList.Jump("changes-chev-deg", targetDeg)
					} else {
						chevDeg = toggleList.AnimateTo("changes-chev-deg", targetDeg, a.agentDisclosureAnim())
					}
					kit.RenderDisclosureChevron(c, 12, 0.72, chevDeg, tones.Secondary)
					ui.Text(c, selFile.Path).Font(a.monoFontFamily()).FontSize(12).FontWeight(500).
						TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
				toggleList.OnClick(func() {
					a.touchHapticSelection(c)
					gp.splitDrag.filesCollapsed = !gp.splitDrag.filesCollapsed
				})
			} else {
				ui.Text(c, selFile.Path).Font(a.monoFontFamily()).FontSize(11.5).FontWeight(500).
					TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}
			if len(scopeReviewComments) > 0 {
				kit.AgentReqPillBadge(c, p.AccentContainer, ui.Color{}, p.AccentOnContainer, tx.GitReviewCommentCount(len(scopeReviewComments)), false)
			}
			if entry != nil && entry.truncated {
				kit.AgentReqPillBadge(c, p.WarningContainer, ui.Color{}, p.WarningOnContainer, tx.GitChangesTruncatedBadge(), false)
			}
			openBtnSz := a.touchControlSize(c, 22)
			openFileBtn := ui.ButtonBase(c.Key("changes-open-file-"+blk.ID)).Size(openBtnSz, openBtnSz).Radius(8).Center().Shrink(0).
				Label(tx.GitChangesOpenFileTooltip()).Tooltip(tx.GitChangesOpenFileTooltip())
			if openFileBtn.Pressed() {
				openFileBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, openFileBtn) {
				openFileBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, openFileBtn, 0.92, disableMotion)
			openFileBtn.Children(func() {
				kit.ExternalOpenIcon.ActionView(c, tones.Secondary)
			})
			openFileBtn.OnClick(func() {
				a.touchHapticSelection(c)
				anchorID := blk.ID
				if win := wl.windowContainingBlock(blk.ID); win != nil {
					if owner := a.owningChatBlockInWindow(win, blk); owner != nil {
						anchorID = owner.ID
					}
				}
				fullPath := filepath.Join(gp.rootPath, filepath.FromSlash(selFile.Path))
				a.explorer().OpenFilePreviewFromBlock(anchorID, gp.rootPath, kit.FilePreviewTarget{
					Path:     fullPath,
					ServerID: gp.serverID,
				})
			})
		})
		if ct.Sep.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(ct.Sep)
		}

		if entry == nil || entry.loading {
			ui.Column(c.Key("changes-diff-loading-" + blk.ID)).Fill().Center().Gap(8).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 15, t.Dark, p, disableMotion)
				ui.Text(c, tx.GitChangesLoadingDiff()).FontSize(12).TextColor(tones.Secondary)
			})
			return
		}
		if entry.err != "" {
			kit.RenderFilePreviewEmptyCard(c, p, kit.StatusErrorIcon, pathfmt.ShortenHomeInText(entry.err), "", func() {
				kit.SettingsPrimaryButton(c, "changes-diff-retry-"+blk.ID, p, tx.RemoteRetry()).OnClick(func() {
					delete(gp.fileDiffs, selFile.Path)
					a.ensureGitChangesFileDiff(blk.ID, gp, selFile.Path, selFile.Status == "U")
				})
			})
			return
		}
		if entry.binary || selFile.Binary {
			kit.RenderFilePreviewEmptyCard(c, p, kit.DiffIcon, tx.GitChangesBinaryFile(), "", nil)
			return
		}
		if entry.data == nil || len(entry.data.Files) == 0 {
			kit.RenderFilePreviewEmptyCard(c, p, kit.DiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
			return
		}
		f := entry.data.Files[0]
		if len(f.Rows) == 0 {
			kit.RenderFilePreviewEmptyCard(c, p, kit.DiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
			return
		}

		maxDiffLine := 0
		for _, r := range f.Rows {
			if r.NewLine > maxDiffLine {
				maxDiffLine = r.NewLine
			}
			if r.OldLine > maxDiffLine {
				maxDiffLine = r.OldLine
			}
		}
		a.renderGitChangesDiffViewport(c, rc, selFile, entry.data, reviewScope, maxDiffLine)

		a.renderDiffReviewBottomBar(c, p, tones, tx, blk, reviewScope, disableMotion)
	})
}

func (a *app) renderGitChangesDiffViewport(
	c *ui.Context,
	rc *gitChangesRenderCtx,
	selFile kongrpc.FSGitFileChange,
	data *kit.PatchPreviewData,
	reviewScope string,
	maxDiffLine int,
) {
	t, p, tx, tones := rc.t, rc.p, rc.tx, rc.tones
	ct := a.agentCardColors(t, p, tones)
	blk, gp, disableMotion := rc.blk, rc.gp, rc.disableMotion
	f := data.Files[0]
	touchDiff := a.useTouchUI(c)
	ui.Box(c.Key("changes-diff-wrap-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0).FillWidth().Children(func() {
		var sc ui.Element
		scrollKey := "changes-diff-scroll-" + blk.ID + "-" + selFile.Path
		if gp.softWrap {
			sc = ui.Scroll(c.Key(scrollKey))
		} else {
			sc = ui.ScrollBoth(c.Key(scrollKey))
		}
		sc.Fill().TrackScroll(&gp.splitDrag.diffScroll).ScrollbarAxes(!gp.softWrap, true).Children(func() {
			diffPadBot := float32(12)
			if a.viewport.DockedComposer && !a.viewport.KeyboardOpen && a.viewport.HWBottom > 0 {
				diffPadBot += a.viewport.HWBottom
			}
			diffCol := ui.Column(c.Key("changes-diff-col-"+blk.ID+"-"+selFile.Path)).MinWidthPercent(100).Padding(0, 0, diffPadBot, 0).Selectable()
			a.attachPanelSelectable(c, blk.ID, kit.TextSelectionSource{Kind: "diff", FilePath: selFile.Path}, diffCol)
			if gp.softWrap {
				diffCol.FillWidth().MinWidth(0)
			}
			diffViewH := sc.LayoutBounds().H
			rowH := gp.diffRowH
			if rowH < 18 {
				minRowH := float32(24)
				if touchDiff {
					minRowH = 30
				}
				rowH = max(minRowH, a.scaledCardMonoFont(12)*1.45+4)
			}
			hasFileComments := false
			for i := range a.agent.mediaModals.reviewComments.comments {
				cm := &a.agent.mediaModals.reviewComments.comments[i]
				if cm.ScopeKey == reviewScope && cm.FilePath == selFile.Path {
					hasFileComments = true
					break
				}
			}
			diffCol.Children(func() {
				firstRow, lastRow := 0, len(f.Rows)
				var topPadH, botPadH float32
				if !gp.softWrap && !hasFileComments && len(f.Rows) > 60 && diffViewH > 0 {
					var active bool
					firstRow, lastRow, topPadH, botPadH, active = kit.VirtualRowRange(gp.splitDrag.diffScroll.Y, diffViewH, 0, rowH, 0, len(f.Rows), max(300, diffViewH*0.6))
					if active && firstRow == lastRow {
						if topPadH > 0 {
							ui.Box(c.Key("changes-diff-vpad-all-" + blk.ID)).FillWidth().Height(topPadH).Shrink(0)
						}
						return
					}
				}
				if topPadH > 0 {
					ui.Box(c.Key("changes-diff-vpad-top-" + blk.ID)).FillWidth().Height(topPadH).Shrink(0)
				}
				var renderedComments map[string]bool
				if hasFileComments {
					renderedComments = make(map[string]bool)
				}
				monoFont := a.monoFontFamily()
				monoSz := a.scaledCardMonoFont(12)
				measured := false
				for rowIdx := firstRow; rowIdx < lastRow; rowIdx++ {
					row := f.Rows[rowIdx]
					bg, fg := ui.Color{}, tones.Secondary
					switch row.Kind {
					case "hunk":
						bg = ct.HunkBg
						fg = tones.Tertiary
					case "add":
						bg = ct.AddBg
						fg = p.Text
					case "del":
						bg = ct.DelBg
						fg = p.Text.Mix(p.Danger, 0.2)
					}
					if row.Kind == "hunk" {
						label := kit.PatchHunkLabel(row.Raw)
						ui.Row(c).FillWidth().Background(bg).Padding(2, 8).Children(func() {
							ui.Text(c, label).Font(monoFont).FontSize(monoSz).TextColor(fg).
								SingleLine().Ellipsis("…").Tooltip(row.Raw).MinWidth(0)
						})
						continue
					}
					r := row
					lineNum, side := diffRowLineAndSide(r)
					inReviewRange := hasFileComments && a.isDiffRowInReviewRange(reviewScope, selFile.Path, r)
					if inReviewRange {
						if bg.A == 0 {
							bg = p.AccentContainer.Alpha(0.24)
						} else {
							bg = bg.Mix(p.AccentContainer, 0.35)
						}
					}
					rowEl := ui.Row(c).FillWidth().Background(bg).Padding(2, 8).Gap(8).AlignItems(ui.Center)
					if touchDiff {
						rowEl.MinHeight(28)
					}
					if inReviewRange {
						rowEl.BorderWidth(0, 0, 0, 2.5).BorderColor(p.Accent)
					}
					rowEl.Children(func() {
						a.renderGitChangesDiffGutter(c, rc, gitDiffGutterArgs{
							reviewScope: reviewScope, filePath: selFile.Path, monoFont: monoFont,
							row: r, rowIdx: rowIdx, lineNum: lineNum, maxDiffLine: maxDiffLine, side: side,
							hasHunks: f.HasHunks, touchDiff: touchDiff, inReviewRange: inReviewRange,
						})

						txt := ui.Text(c, r.Raw).Font(monoFont).FontSize(monoSz).TextColor(fg)
						if gp.softWrap {
							txt.Grow(1).MinWidth(0)
						} else {
							txt.SingleLine().Shrink(0)
						}
					})
					if !measured && !gp.softWrap {
						if h := rowEl.LayoutBounds().H; h >= 18 && h <= 48 {
							gp.diffRowH = h
							measured = true
						}
					}
					if hasFileComments {
						a.renderDiffRowInlineComments(c, diffRowCommentsArgs{
							p: p, tones: tones, tx: tx, blk: blk, scopeKey: reviewScope,
							filePath: selFile.Path, maxLine: maxDiffLine, row: r,
							rendered: renderedComments, disableMotion: disableMotion,
						})
					}
				}
				if botPadH > 0 {
					ui.Box(c.Key("changes-diff-vpad-bot-" + blk.ID)).FillWidth().Height(botPadH).Shrink(0)
				}
			})
		})
		if touchDiff {
			a.renderMobileTopScrollEdge(c, "changes-diff-top-edge-"+blk.ID, p.Canvas, 14)
		}
	})
}

func (a *app) renderGitChangesDiffGutter(c *ui.Context, rc *gitChangesRenderCtx, ga gitDiffGutterArgs) {
	p, tx, tones, blk := rc.p, rc.tx, rc.tones, rc.blk
	reviewScope, monoFont := ga.reviewScope, ga.monoFont
	r, rowIdx, lineNum, maxDiffLine, side := ga.row, ga.rowIdx, ga.lineNum, ga.maxDiffLine, ga.side
	touchDiff, inReviewRange := ga.touchDiff, ga.inReviewRange
	selFile := kongrpc.FSGitFileChange{Path: ga.filePath}
	f := struct{ HasHunks bool }{HasHunks: ga.hasHunks}
	if f.HasHunks {
		if lineNum > 0 {
			gutterMinH := float32(20)
			gutterPadX := float32(2)
			if touchDiff {
				gutterMinH = 28
				gutterPadX = 4
			}
			gutterBtn := ui.ButtonBase(c.Key(fmt.Sprintf("changes-gutter-%s-%d", blk.ID, rowIdx))).
				MinHeight(gutterMinH).Padding(0, gutterPadX).Radius(5).Gap(4).AlignItems(ui.Center).Shrink(0).
				Label(tx.GitReviewAnnotateLine(strconv.Itoa(lineNum)))
			if gutterBtn.Pressed() {
				gutterBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, gutterBtn) {
				gutterBtn.Background(p.Hover)
			}
			gutterBtn.Children(func() {
				if touchDiff {
					plusCol := p.Accent.Alpha(0.65)
					if inReviewRange {
						plusCol = p.Accent
					}
					ui.Text(c, "+").Width(10).Font(monoFont).FontSize(11).FontWeight(600).TextColor(plusCol).TextAlign(ui.Center)
				}
				for _, n := range []int{r.OldLine, r.NewLine} {
					s := ""
					if n > 0 {
						s = strconv.Itoa(n)
					}
					ui.Text(c, s).Width(32).Font(monoFont).FontSize(10.5).TextColor(tones.Tertiary).TextAlign(ui.End)
				}
			})
			gutterBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.openDiffReviewCommentEditor(diffReviewCommentEditorArgs{
					blockID: blk.ID, scopeKey: reviewScope, filePath: selFile.Path,
					line: lineNum, maxLine: maxDiffLine, side: side, snippet: r.Raw,
				})
			})
		} else {
			for _, n := range []int{r.OldLine, r.NewLine} {
				s := ""
				if n > 0 {
					s = strconv.Itoa(n)
				}
				ui.Text(c, s).Width(35).Font(monoFont).FontSize(10.5).TextColor(tones.Tertiary).TextAlign(ui.End)
			}
		}
	}
}

func (a *app) renderGitChangesStackedSplit(c *ui.Context, rc *gitChangesRenderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, gp, touchUI := rc.blk, rc.gp, rc.touchUI
	canResizeFileList, stackedFileListH := rc.canResizeFileList, rc.stackedFileListH
	minFileListH, maxDragFileListH := rc.minFileListH, rc.maxDragFileListH
	ui.Column(c.Key("changes-stack-" + blk.ID)).Bind(&gp.splitDrag.stackHandle).Grow(1).MinHeight(0).FillWidth().Children(func() {
		fileContainer := ui.Box(c.Key("changes-file-pane-" + blk.ID)).Bind(&gp.splitDrag.filePaneHandle)
		a.renderGitChangesFileList(c, fileContainer, rc)
		sepH := float32(0)
		if touchUI && canResizeFileList {
			sepH = 14
			ui.Box(c.Key("changes-file-sep-" + blk.ID)).FillWidth().Height(sepH).Shrink(0).Children(func() {
				if surf.HeaderHairline.A > 0 {
					ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(surf.HeaderHairline)
				}
			})
		} else if surf.HeaderHairline.A > 0 {
			sepH = 0.5
			ui.Box(c.Key("changes-file-sep-" + blk.ID)).FillWidth().Height(sepH).Shrink(0).Background(surf.HeaderHairline)
		}
		diffContainer := ui.Column(c.Key("changes-diff-pane-" + blk.ID))
		a.renderGitChangesDiffBody(c, diffContainer, rc)

		if canResizeFileList {
			gripH := float32(9)
			if touchUI {
				gripH = 24
			}
			dividerCenterY := stackedFileListH + sepH/2
			gripTop := max(float32(0), dividerCenterY-gripH/2)
			grip := ui.Box(c.Key("changes-file-resizer-" + blk.ID)).Bind(&gp.splitDrag.resizerHandle).
				Absolute().Left(0).Right(0).Top(gripTop).Height(gripH).ZIndex(6).
				Cursor(ui.CursorResizeNS).Role(ui.RoleSplitter).Label(tx.GitChangesResizeFileList()).Focusable()
			_, dy, held := grip.Dragged()
			if grip.DoubleClicked() {
				gp.splitDrag.fileListDragging = false
				gp.splitDrag.fileListDragTotal = 0
				a.setGitChangesFileListH(blk, gp, gitChangesDefaultFileListH)
				c.Invalidate()
			} else if held {
				if !gp.splitDrag.fileListDragging {
					gp.splitDrag.fileListDragging = true
					gp.splitDrag.fileListDragBase = stackedFileListH
					gp.splitDrag.fileListDragTotal = 0
				}
				if dy != 0 {
					gp.splitDrag.fileListDragTotal += dy
					nextH := min(maxDragFileListH, max(minFileListH, gp.splitDrag.fileListDragBase+gp.splitDrag.fileListDragTotal))
					a.setGitChangesFileListH(blk, gp, nextH)
				}
			} else {
				gp.splitDrag.fileListDragging = false
				gp.splitDrag.fileListDragTotal = 0
			}
			if _, _, ended := grip.DragEnded(); ended {
				gp.splitDrag.fileListDragging = false
				gp.splitDrag.fileListDragTotal = 0
			}
			nudge := func(delta float32) {
				nextH := min(maxDragFileListH, max(minFileListH, stackedFileListH+delta))
				a.setGitChangesFileListH(blk, gp, nextH)
				c.Invalidate()
			}
			grip.OnShortcut(0, ui.KeyUp, func() { nudge(-20) })
			grip.OnShortcut(0, ui.KeyDown, func() { nudge(20) })

			gripHovered := kit.TouchHover(c, grip)
			gripFocus := grip.FocusVisible()
			grip.Draw(func(pt *ui.Painter, r ui.Rect) {
				if touchUI {
					pillW := float32(36)
					pillH := float32(3.5)
					col := tones.Tertiary.Alpha(0.35)
					if held || gripFocus {
						col = p.Accent
					}
					pt.Fill(ui.Rect{
						X: r.X + (r.W-pillW)/2,
						Y: r.Y + (r.H-pillH)/2,
						W: pillW,
						H: pillH,
					}, col, pillH/2)
					return
				}
				if held || gripHovered || gripFocus {
					col := p.Accent
					if !held && !gripFocus {
						col = p.Accent.Alpha(0.75)
					}
					pt.Fill(ui.Rect{
						X: r.X,
						Y: r.Y + (r.H-2)/2,
						W: r.W,
						H: 2,
					}, col, 0)
				}
			})
		}
	})
}
