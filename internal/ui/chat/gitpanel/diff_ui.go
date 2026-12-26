package gitpanel

import (
	"fmt"
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type diffGutterArgs struct {
	reviewScope   string
	filePath      string
	monoFont      string
	row           kit.DiffRow
	rowIdx        int
	lineNum       int
	maxDiffLine   int
	numNeed       float32
	side          string
	hasHunks      bool
	touchDiff     bool
	inReviewRange bool
}

func (c *Controller) renderDiffBody(ctx *ui.Context, container ui.Element, rc *renderCtx) {
	t, p, tx, tones := rc.t, rc.p, rc.tx, rc.tones
	ct := c.host.CardColors(t, p, tones)
	blockID, gp := rc.blockID, rc.gp
	sideBySide, disableMotion := rc.sideBySide, rc.disableMotion
	container.Grow(1).MinWidth(0).MinHeight(0).Fill().Children(func() {
		var selFile kongrpc.FSGitFileChange
		hasSel := false
		for _, f := range gp.Summary.Files {
			if f.Path == gp.SelectedPath {
				selFile = f
				hasSel = true
				break
			}
		}
		if !hasSel && len(gp.Summary.Files) > 0 {
			selFile = gp.Summary.Files[0]
			gp.SelectedPath = selFile.Path
			hasSel = true
		}
		if !hasSel {
			return
		}
		c.ensureFileDiff(blockID, gp, selFile)
		entry := gp.FileDiffs[selFile.Path].shown()
		if entry != nil || selFile.Binary {
			c.loadNeighbourDiffs(blockID, gp)
		}
		reviewScope := ReviewScopeKey(gp.ServerID, gp.RootPath)
		scopeCommentCount := len(c.ReviewCommentsForScope(reviewScope))

		ui.Row(ctx.Key("changes-diff-hdr-"+blockID)).FillWidth().MinHeight(c.host.TouchControlSize(ctx, 32)).Padding(4, 10).Gap(6).AlignItems(ui.Center).
			Background(ct.HeaderBg).Children(func() {
			if !sideBySide && len(gp.Summary.Files) > 1 {
				toggleList := ui.ButtonBase(ctx.Key("changes-files-toggle-"+blockID)).
					Grow(1).MinWidth(0).MinHeight(c.host.TouchControlSize(ctx, 24)).Padding(0, 6).Radius(7).Gap(6).
					AlignItems(ui.Center).Justify(ui.Start).Label(selFile.Path)
				if toggleList.Pressed() {
					toggleList.Background(p.Pressed)
				} else if kit.TouchHover(ctx, toggleList) {
					toggleList.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(ctx, toggleList, 0.98, disableMotion)
				toggleList.Children(func() {
					targetDeg := float32(90)
					if gp.SplitDrag.FilesCollapsed {
						targetDeg = 0
					}
					var chevDeg float32
					if disableMotion {
						chevDeg = toggleList.Jump("changes-chev-deg", targetDeg)
					} else {
						chevDeg = toggleList.AnimateTo("changes-chev-deg", targetDeg, c.host.DisclosureAnim())
					}
					kit.RenderDisclosureChevron(ctx, 12, 0.72, chevDeg, tones.Secondary)
					ui.Text(ctx, selFile.Path).Font(c.host.MonoFontFamily()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
						TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
				toggleList.OnClick(func() {
					c.host.TouchHapticSelection(ctx)
					gp.SplitDrag.FilesCollapsed = !gp.SplitDrag.FilesCollapsed
				})
			} else {
				ui.Text(ctx, selFile.Path).Font(c.host.MonoFontFamily()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
					TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}
			if scopeCommentCount > 0 {
				kit.AgentReqPillBadge(ctx, p.AccentContainer, ui.Color{}, p.AccentOnContainer, tx.GitReviewCommentCount(scopeCommentCount), false)
			}
			if entry != nil && entry.truncated {
				kit.AgentReqPillBadge(ctx, p.WarningContainer, ui.Color{}, p.WarningOnContainer, tx.GitChangesTruncatedBadge(), false)
			}
			openBtnSz := c.host.TouchControlSize(ctx, 22)
			openFileBtn := ui.ButtonBase(ctx.Key("changes-open-file-"+blockID)).Size(openBtnSz, openBtnSz).Radius(8).Center().Shrink(0).
				Label(tx.GitChangesOpenFileTooltip()).Tooltip(tx.GitChangesOpenFileTooltip())
			if openFileBtn.Pressed() {
				openFileBtn.Background(p.Pressed)
			} else if kit.TouchHover(ctx, openFileBtn) {
				openFileBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(ctx, openFileBtn, 0.92, disableMotion)
			openFileBtn.Children(func() {
				kit.ExternalOpenIcon.ActionView(ctx, tones.Secondary)
			})
			openFileBtn.OnClick(func() {
				c.host.TouchHapticSelection(ctx)
				c.host.OpenFilePreview(blockID, gp.ServerID, gp.RootPath, selFile.Path)
			})
		})
		if ct.Sep.A > 0 {
			ui.Box(ctx).FillWidth().Height(0.5).Shrink(0).Background(ct.Sep)
		}

		if selFile.Binary || entry != nil && entry.Binary {
			kit.RenderFilePreviewEmptyCard(ctx, p, kit.DiffIcon, tx.GitChangesBinaryFile(), "", nil)
			return
		}
		if entry == nil {
			kit.ShowLoadingLate(ctx, ui.Column(ctx.Key("changes-diff-loading-"+blockID)).Fill().Center().Gap(8)).Children(func() {
				kit.RenderPixelOrbitSpinner(ctx, 15, t.Dark, p, disableMotion)
				ui.Text(ctx, tx.GitChangesLoadingDiff()).FontSize(kit.FontLabel).TextColor(tones.Secondary)
			})
			return
		}
		if entry.err != "" {
			kit.RenderFilePreviewEmptyCard(ctx, p, kit.StatusErrorIcon, pathfmt.ShortenHomeInText(entry.err), "", func() {
				kit.SettingsPrimaryButton(ctx, "changes-diff-retry-"+blockID, p, tx.RemoteRetry()).OnClick(func() {
					delete(gp.FileDiffs, selFile.Path)
					c.ensureFileDiff(blockID, gp, selFile)
				})
			})
			return
		}
		if entry.Data == nil || len(entry.Data.Files) == 0 {
			kit.RenderFilePreviewEmptyCard(ctx, p, kit.DiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
			return
		}
		f := entry.Data.Files[0]
		if len(f.Rows) == 0 {
			kit.RenderFilePreviewEmptyCard(ctx, p, kit.DiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
			return
		}

		if !entry.maxLineComputed {
			entry.maxLine = computeMaxDiffLine(entry.Data)
			entry.maxLineComputed = true
		}
		c.renderDiffViewport(ctx, rc, selFile, entry.Data, reviewScope, entry.maxLine)
		c.renderReviewBottomBar(ctx, ReviewBottomBarArgs{Palette: p, Tones: tones, Tx: tx, BlockID: blockID, ScopeKey: reviewScope, DisableMotion: disableMotion})
	})
}

type diffResizeFreeze struct {
	frozen      bool
	frozenColW  float32
	frozenViewW float32
}

func prepareDiffResizeFreeze(ctx *ui.Context, sc ui.Element, gp *Pane, diffViewW float32) (*diffResizeFreeze, float32) {
	rf := ui.Local(sc, "changes-diff-resize-freeze", func() diffResizeFreeze {
		return diffResizeFreeze{}
	})
	if gp.SoftWrap && kit.WorkspaceResizeMoving(ctx) {
		if !rf.frozen {
			if curColW := gp.SplitDrag.diffColHandle.Bounds(ctx).W; curColW > 1 {
				rf.frozen = true
				rf.frozenColW = curColW
				rf.frozenViewW = diffViewW
			}
		}
	} else {
		rf.frozen = false
	}
	effDiffViewW := diffViewW
	if rf.frozen && rf.frozenViewW > 1 {
		effDiffViewW = rf.frozenViewW
	}
	return rf, effDiffViewW
}

type diffViewportRowRenderCtx struct {
	rc               *renderCtx
	ct               CardPalette
	selFile          kongrpc.FSGitFileChange
	f                kit.PatchFilePreview
	reviewScope      string
	maxDiffLine      int
	numNeed          float32
	monoFont         string
	monoSz           float32
	touchDiff        bool
	hasFileComments  bool
	renderedComments map[string]bool
	effDiffViewW     float32
	diffScrollX      float32
	measured         *bool
}

func (c *Controller) renderDiffViewportRow(ctx *ui.Context, vr *diffViewportRowRenderCtx, rowIdx int) {
	rc, ct, gp := vr.rc, vr.ct, vr.rc.gp
	p, tx, tones, blockID, disableMotion := rc.p, rc.tx, rc.tones, rc.blockID, rc.disableMotion
	row := vr.f.Rows[rowIdx]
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
		ui.Row(ctx).FillWidth().Background(bg).Padding(2, 8).Children(func() {
			ui.Text(ctx, label).Font(vr.monoFont).FontSize(vr.monoSz).TextColor(fg).
				SingleLine().Ellipsis("…").Tooltip(row.Raw).MinWidth(0)
		})
		return
	}
	lineNum, side := kit.DiffRowLineAndSide(row)
	inReviewRange := vr.hasFileComments && c.IsDiffRowInReviewRange(vr.reviewScope, vr.selFile.Path, row)
	if inReviewRange {
		if bg.A == 0 {
			bg = p.AccentContainer.Alpha(0.24)
		} else {
			bg = bg.Mix(p.AccentContainer, 0.35)
		}
	}
	rowGap := float32(8)
	if vr.touchDiff {
		rowGap = 6
	}
	rowEl := ui.Row(ctx).FillWidth().Background(bg).Padding(2, 8).Gap(rowGap).AlignItems(ui.Center)
	if vr.touchDiff {
		rowEl.MinHeight(28)
	}
	if gp.SoftWrap {
		rowEl.MinWidth(0)
	}
	if inReviewRange {
		rowEl.BorderWidth(0, 0, 0, 2.5).BorderColor(p.Accent)
	}
	rowEl.Children(func() {
		c.renderDiffGutter(ctx, rc, diffGutterArgs{
			reviewScope: vr.reviewScope, filePath: vr.selFile.Path, monoFont: vr.monoFont,
			row: row, rowIdx: rowIdx, lineNum: lineNum, maxDiffLine: vr.maxDiffLine, numNeed: vr.numNeed, side: side,
			hasHunks: vr.f.HasHunks, touchDiff: vr.touchDiff, inReviewRange: inReviewRange,
		})
		txt := ui.Text(ctx, row.Raw).Font(vr.monoFont).FontSize(vr.monoSz).TextColor(fg)
		if gp.SoftWrap {
			txt.Grow(1).MinWidth(0)
		} else {
			txt.SingleLine().Shrink(0)
		}
	})
	if !*vr.measured && !gp.SoftWrap {
		if h := rowEl.LayoutBounds().H; h >= 18 && h <= 48 {
			gp.diffRowH = h
			*vr.measured = true
		}
	}
	if vr.hasFileComments {
		c.renderDiffRowInlineComments(ctx, DiffRowCommentsArgs{
			Palette:       p,
			Tones:         tones,
			Tx:            tx,
			BlockID:       blockID,
			ScopeKey:      vr.reviewScope,
			FilePath:      vr.selFile.Path,
			MaxLine:       vr.maxDiffLine,
			Row:           row,
			Rendered:      vr.renderedComments,
			DisableMotion: disableMotion,
			ViewportW:     vr.effDiffViewW,
			ScrollX:       vr.diffScrollX,
			SoftWrap:      gp.SoftWrap,
		})
	}
}

func (c *Controller) renderDiffViewport(
	ctx *ui.Context,
	rc *renderCtx,
	selFile kongrpc.FSGitFileChange,
	data *kit.PatchPreviewData,
	reviewScope string,
	maxDiffLine int,
) {
	t, p, tones := rc.t, rc.p, rc.tones
	ct := c.host.CardColors(t, p, tones)
	blockID, gp := rc.blockID, rc.gp
	f := data.Files[0]
	touchDiff := c.host.UseTouchUI(ctx)
	ui.Box(ctx.Key("changes-diff-wrap-" + blockID)).Grow(1).MinHeight(0).MinWidth(0).FillWidth().Children(func() {
		var sc ui.Element
		scrollKey := "changes-diff-scroll-" + blockID + "-" + selFile.Path
		if gp.SoftWrap {
			sc = ui.Scroll(ctx.Key(scrollKey))
		} else {
			sc = ui.ScrollBoth(ctx.Key(scrollKey))
		}
		sc.Fill().TrackScroll(&gp.SplitDrag.DiffScroll).ScrollbarAxes(!gp.SoftWrap, true).Children(func() {
			diffViewH := kit.ScrollViewH(ctx, sc)
			diffViewW := sc.LayoutBounds().W
			if diffViewW <= 0 {
				diffViewW = rc.contentPaneW
			}
			rf, effDiffViewW := prepareDiffResizeFreeze(ctx, sc, gp, diffViewW)
			diffPadBot := float32(12) + c.host.DockedComposerBottomInset()
			diffCol := ui.Column(ctx.Key("changes-diff-col-"+blockID+"-"+selFile.Path)).Bind(&gp.SplitDrag.diffColHandle).Padding(0, 0, diffPadBot, 0).Selectable()
			c.host.AttachSelectable(ctx, blockID, kit.TextSelectionSource{Kind: "diff", FilePath: selFile.Path}, diffCol)
			if gp.SoftWrap {
				if rf.frozen && rf.frozenColW > 1 {
					diffCol.Width(rf.frozenColW).MinWidth(0).Shrink(0)
				} else {
					diffCol.FillWidth().MinWidth(0)
				}
			} else {
				kit.FillScrollViewWidth(diffCol, sc)
			}
			rowH := gp.diffRowH
			if rowH < 18 {
				minRowH := float32(24)
				if touchDiff {
					minRowH = 30
				}
				rowH = max(minRowH, c.host.ScaledCardMonoFont(kit.FontLabel)*1.45+4)
			}
			hasFileComments := c.HasFileReviewComments(reviewScope, selFile.Path)
			diffCol.Children(func() {
				var renderedComments map[string]bool
				if hasFileComments {
					renderedComments = make(map[string]bool)
				}
				measured := false
				monoFont := c.host.MonoFontFamily()
				vr := diffViewportRowRenderCtx{
					rc: rc, ct: ct, selFile: selFile, f: f,
					reviewScope: reviewScope, maxDiffLine: maxDiffLine, numNeed: kit.DiffLineNumberWidth(ctx, monoFont, maxDiffLine),
					monoFont: monoFont, monoSz: c.host.ScaledCardMonoFont(kit.FontLabel),
					touchDiff: touchDiff, hasFileComments: hasFileComments, renderedComments: renderedComments,
					effDiffViewW: effDiffViewW, diffScrollX: gp.SplitDrag.DiffScroll.X, measured: &measured,
				}
				renderDiffRow := func(rowIdx int) {
					c.renderDiffViewportRow(ctx, &vr, rowIdx)
				}
				if (gp.SoftWrap || hasFileComments) && len(f.Rows) > 60 {
					kit.RenderVirtualChunks(ctx, kit.VirtualChunkOpts{
						CacheKey:  "changes-diff-vchunk-" + blockID,
						KeySig:    selFile.Path + "-" + strconv.FormatBool(gp.SoftWrap) + "-" + strconv.Itoa(len(f.Rows)) + "-" + strconv.Itoa(len(c.Review.Comments)),
						Total:     len(f.Rows),
						ChunkSize: 16,
						Scroll:    &gp.SplitDrag.DiffScroll,
						ViewH:     diffViewH,
						FillWidth: gp.SoftWrap,
						EstRowH:   func(int) float32 { return rowH },
						RenderRow: renderDiffRow,
					})
					return
				}
				firstRow, lastRow := 0, len(f.Rows)
				var topPadH, botPadH float32
				if !gp.SoftWrap && !hasFileComments && len(f.Rows) > 60 {
					var active bool
					firstRow, lastRow, topPadH, botPadH, active = kit.VirtualRowRange(gp.SplitDrag.DiffScroll.Y, diffViewH, 0, rowH, 0, len(f.Rows), max(300, diffViewH*0.6))
					if active && firstRow == lastRow {
						if topPadH > 0 {
							ui.Box(ctx.Key("changes-diff-vpad-all-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
						}
						return
					}
				}
				if topPadH > 0 {
					ui.Box(ctx.Key("changes-diff-vpad-top-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
				}
				for rowIdx := firstRow; rowIdx < lastRow; rowIdx++ {
					renderDiffRow(rowIdx)
				}
				if botPadH > 0 {
					ui.Box(ctx.Key("changes-diff-vpad-bot-" + blockID)).FillWidth().Height(botPadH).Shrink(0)
				}
			})
		})
		if touchDiff {
			c.host.RenderMobileTopScrollEdge(ctx, "changes-diff-top-edge-"+blockID, p.Canvas, 14)
		}
		kit.BackSwipeSideways(ctx, "changes-diff-back", &gp.SplitDrag.DiffScroll)
	})
}

func (c *Controller) renderDiffGutter(ctx *ui.Context, rc *renderCtx, ga diffGutterArgs) {
	p, tx, tones, blockID := rc.p, rc.tx, rc.tones, rc.blockID
	reviewScope, monoFont := ga.reviewScope, ga.monoFont
	r, rowIdx, lineNum, maxDiffLine, side := ga.row, ga.rowIdx, ga.lineNum, ga.maxDiffLine, ga.side
	touchDiff, inReviewRange := ga.touchDiff, ga.inReviewRange
	if !ga.hasHunks {
		return
	}
	numW := float32(32)
	if touchDiff {
		numW = 22
		if maxDiffLine >= 100 {
			numW = 28
		}
		if maxDiffLine >= 10000 {
			numW = 34
		}
	}
	numW = max(numW, ga.numNeed)
	if lineNum > 0 {
		gutterMinH := float32(20)
		gutterPadX := float32(2)
		gutterGap := float32(4)
		if touchDiff {
			gutterMinH = 28
			gutterPadX = 3
			gutterGap = 3
		}
		gutterBtn := ui.ButtonBase(ctx.Key(fmt.Sprintf("changes-gutter-%s-%d", blockID, rowIdx))).
			MinHeight(gutterMinH).Padding(0, gutterPadX).Radius(5).Gap(gutterGap).AlignItems(ui.Center).Shrink(0).
			Label(tx.GitReviewAnnotateLine(strconv.Itoa(lineNum)))
		if gutterBtn.Pressed() {
			gutterBtn.Background(p.Pressed)
		} else if kit.TouchHover(ctx, gutterBtn) {
			gutterBtn.Background(p.Hover)
		}
		gutterBtn.Children(func() {
			if touchDiff {
				iconCol := tones.Tertiary.Alpha(0.58)
				if inReviewRange {
					iconCol = p.Accent
				}
				kit.MobileAnnotateLineIcon.View(ctx, 11.5, iconCol)
			}
			for _, n := range []int{r.OldLine, r.NewLine} {
				s := ""
				if n > 0 {
					s = strconv.Itoa(n)
				}
				ui.Text(ctx, s).Width(numW).Font(monoFont).FontSize(kit.FontCaption).TextColor(tones.Tertiary).TextAlign(ui.End).NoWrap()
			}
		})
		gutterBtn.OnClick(func() {
			c.host.TouchHapticSelection(ctx)
			c.OpenReviewCommentEditor(ReviewCommentEditorArgs{
				BlockID:  blockID,
				ScopeKey: reviewScope,
				FilePath: ga.filePath,
				Line:     lineNum,
				MaxLine:  maxDiffLine,
				Side:     side,
				Snippet:  r.Raw,
			})
		})
	} else {
		for _, n := range []int{r.OldLine, r.NewLine} {
			s := ""
			if n > 0 {
				s = strconv.Itoa(n)
			}
			ui.Text(ctx, s).Width(max(35, ga.numNeed)).Font(monoFont).FontSize(kit.FontCaption).TextColor(tones.Tertiary).TextAlign(ui.End).NoWrap()
		}
	}
}

func (c *Controller) renderStackedSplit(ctx *ui.Context, rc *renderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blockID, gp, touchUI := rc.blockID, rc.gp, rc.touchUI
	canResizeList, stackedListH := rc.canResizeFileList, rc.stackedFileListH
	minListH, maxDragListH := rc.minFileListH, rc.maxDragFileListH
	sepH := float32(0)
	if touchUI && canResizeList {
		sepH = 14
	} else if surf.HeaderHairline.A > 0 {
		sepH = 0.5
	}
	ui.Column(ctx.Key("changes-stack-" + blockID)).Bind(&gp.SplitDrag.StackHandle).Grow(1).MinHeight(0).FillWidth().Children(func() {
		if canResizeList {
			gripH := float32(9)
			if touchUI {
				gripH = 24
			}
			// Mount grip BEFORE fileContainer/diffContainer so single-pass drag updates
			// stackedFileListH and WebView shield before child panes build.
			grip := ui.Box(ctx.Key("changes-file-resizer-" + blockID)).Bind(&gp.SplitDrag.resizerHandle).
				Absolute().Left(0).Right(0).Height(gripH).ZIndex(6).
				Cursor(ui.CursorResizeNS).Role(ui.RoleSplitter).Label(tx.GitChangesResizeFileList()).Focusable()
			btn, ok := grip.PressedButton()
			held := ok && btn == 0
			if grip.DoubleClicked() {
				gp.SplitDrag.fileListDragging = false
				gp.SplitDrag.fileListMoving = false
				c.setFileListH(blockID, gp, defaultFileListH)
				nextH := min(maxDragListH, max(minListH, defaultFileListH))
				stackedListH = nextH
				rc.stackedFileListH = nextH
				rc.expandedFileListH = nextH
				kit.ClearWorkspaceResizePhase(ctx)
				ctx.Invalidate()
			} else if held {
				grip.PressedPointer()
				_, ptrY, _ := ctx.Root().PointerPosition()
				now := ctx.Now()
				if !gp.SplitDrag.fileListDragging {
					gp.SplitDrag.fileListDragging = true
					gp.SplitDrag.fileListDragBase = stackedListH
					gp.SplitDrag.fileListStartY = ptrY
					gp.SplitDrag.fileListLastY = ptrY
					gp.SplitDrag.fileListLastMoveAt = now
					gp.SplitDrag.fileListMoving = false
				} else if math.Abs(float64(ptrY-gp.SplitDrag.fileListLastY)) >= 0.5 {
					gp.SplitDrag.fileListLastY = ptrY
					gp.SplitDrag.fileListLastMoveAt = now
					gp.SplitDrag.fileListMoving = true
					nextH := min(maxDragListH, max(minListH, gp.SplitDrag.fileListDragBase+(ptrY-gp.SplitDrag.fileListStartY)))
					c.setFileListH(blockID, gp, nextH)
					stackedListH = nextH
					rc.stackedFileListH = nextH
					rc.expandedFileListH = nextH
				} else if gp.SplitDrag.fileListMoving && now.Sub(gp.SplitDrag.fileListLastMoveAt) >= kit.ResizePauseSettleDelay {
					gp.SplitDrag.fileListMoving = false
				}
				kit.SetWorkspaceResizePhase(ctx, kit.ResizeAxisVertical, gp.SplitDrag.fileListMoving, gp.SplitDrag.fileListLastMoveAt)
			} else if gp.SplitDrag.fileListDragging {
				gp.SplitDrag.fileListDragging = false
				gp.SplitDrag.fileListMoving = false
				kit.ClearWorkspaceResizePhase(ctx)
			}
			dividerCenterY := stackedListH + sepH/2
			gripTop := max(float32(0), dividerCenterY-gripH/2)
			grip.Top(gripTop)
			nudge := func(delta float32) {
				nextH := min(maxDragListH, max(minListH, stackedListH+delta))
				c.setFileListH(blockID, gp, nextH)
				ctx.Invalidate()
			}
			grip.OnShortcut(0, ui.KeyUp, func() { nudge(-20) })
			grip.OnShortcut(0, ui.KeyDown, func() { nudge(20) })

			gripHovered := kit.TouchHover(ctx, grip)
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

		fileContainer := ui.Box(ctx.Key("changes-file-pane-" + blockID)).Bind(&gp.SplitDrag.FilePaneHandle)
		c.renderFileList(ctx, fileContainer, rc)
		if touchUI && canResizeList {
			ui.Box(ctx.Key("changes-file-sep-" + blockID)).FillWidth().Height(sepH).Shrink(0).Children(func() {
				if surf.HeaderHairline.A > 0 {
					ui.Box(ctx).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(surf.HeaderHairline)
				}
			})
		} else if surf.HeaderHairline.A > 0 {
			ui.Box(ctx.Key("changes-file-sep-" + blockID)).FillWidth().Height(sepH).Shrink(0).Background(surf.HeaderHairline)
		}
		diffContainer := ui.Column(ctx.Key("changes-diff-pane-" + blockID))
		c.renderDiffBody(ctx, diffContainer, rc)
	})
}
