package toolcards

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/ui/kit"
	"kong/locales"
)

type searchRenderCtx struct {
	t            *ui.Theme
	p            kit.Palette
	tones        kit.AgentTones
	ct           kit.CardPalette
	tx           locales.Messages
	edTheme      *editor.Theme
	blockID      string
	sv           SessionView
	projectRoot  string
	item         *Item
	parsed       []searchLine
	fullSections []searchSection
	navEntries   []sectionNavEntry
	cmd          string
	headerTitle  string
	copyPayload  string
	copyTip      string
	win          LineWindow
	monoFont     string
	codeFont     float32
	smallFont    float32
	numFont      float32
	cmdClamped   bool
}

func parseSearchOutputLines(rawLines, defaultFiles []string) []searchLine {
	parsed := make([]searchLine, len(rawLines))
	fileIdx := 0
	inUnprefixedRun := false
	sawAnyUnprefixed := false
	prevUnprefixedLine := 0
	for i, l := range rawLines {
		pl := parseSearchOutputLine(l, "")
		if pl.isMatch {
			if pl.hasExplicitFile {
				inUnprefixedRun = false
			} else {
				if sawAnyUnprefixed && (!inUnprefixedRun || pl.line <= prevUnprefixedLine) {
					if fileIdx+1 < len(defaultFiles) {
						fileIdx++
					}
				}
				if len(defaultFiles) > 0 {
					pl.file = defaultFiles[fileIdx]
				}
				inUnprefixedRun = true
				sawAnyUnprefixed = true
				prevUnprefixedLine = pl.line
			}
		} else if !pl.isSeparator {
			inUnprefixedRun = false
		}
		parsed[i] = pl
	}
	return parsed
}

func (ctrl *Controller) buildSearchSectionsAndNav(
	blockID, projectRoot string, parsed []searchLine,
) ([]searchSection, []sectionNavEntry) {
	fullWin := ComputeLineWindow(len(parsed), FullMaxHeadLines, FullMaxTailLines, 0)
	fullSections, namedCount := buildSearchRenderSections(parsed, fullWin)
	if namedCount <= 0 {
		return fullSections, nil
	}
	navEntries := make([]sectionNavEntry, 0, namedCount)
	for _, sec := range fullSections {
		if sec.file == "" {
			continue
		}
		rel := kit.FirstNonEmptyString(kit.RelPath(projectRoot, sec.file), sec.file)
		tgt, canOpen := ctrl.resolveClickableFile(blockID, projectRoot, sec.file, sec.firstLine)
		navEntries = append(navEntries, sectionNavEntry{
			rel:     rel,
			rawPath: sec.file,
			matches: sec.matches,
			target:  tgt,
			canOpen: canOpen,
		})
	}
	return fullSections, navEntries
}

func renderSearchCmdBar(c *ui.Context, rc searchRenderCtx, fullCmd bool, rPad float32) {
	cmdRow := ui.Box(c.Key("srch-cmd-"+rc.item.ID)).Padding(5, rPad, 5, 9).FillWidth().
		Background(rc.ct.SubHeaderBg).MinWidth(0)
	cmdRow.Children(func() {
		rt := ui.RichText(c,
			ui.Span{Text: "$ ", Color: rc.tones.Tertiary, Weight: kit.WeightStrong},
			ui.Span{Text: rc.cmd, Color: rc.tones.Secondary},
		).Font(rc.monoFont).FontSize(rc.smallFont).MinWidth(0)
		if !fullCmd && rc.cmdClamped {
			rt.MaxLines(1).Ellipsis("…")
		} else if fullCmd && rc.cmdClamped {
			rt.MaxLines(3).Ellipsis("…")
		}
	})
}

type searchRowDrawOpts struct {
	row       searchLine
	keyPrefix string
	idx       int
	rPad      float32
	fullView  bool
}

func (ctrl *Controller) drawSearchRow(c *ui.Context, rc searchRenderCtx, o searchRowDrawOpts) {
	p, tones, tx := rc.p, rc.tones, rc.tx
	row, keyPrefix, idx, rPad, fullView := o.row, o.keyPrefix, o.idx, o.rPad, o.fullView
	if row.isSeparator {
		ctrl.renderToolCardEllipsisRow(c, tones)
		return
	}
	if !row.isMatch {
		ui.Box(c).Padding(1.5, rPad, 1.5, 8).FillWidth().MinWidth(0).Children(func() {
			txt := ui.Text(c, row.raw).Font(rc.monoFont).FontSize(rc.smallFont).TextColor(tones.Secondary).MinWidth(0)
			if !fullView {
				txt.SingleLine().Ellipsis("…")
			}
		})
		return
	}
	var lang *editor.Language
	if row.file != "" {
		lang = editor.LanguageFor(kit.RemotePathBase(row.file))
	}
	spans, _ := kit.TokenizeLine(lang, rc.edTheme, 0, strings.TrimRight(row.code, "\r"), p.Text)
	tgt, canJump := ctrl.resolveClickableFile(rc.blockID, rc.projectRoot, row.file, row.line)
	drawMatchContent := func() {
		ui.Box(c).Width(36).Shrink(0).Children(func() {
			ui.Text(c, strconv.Itoa(row.line)).Font(rc.monoFont).FontSize(rc.numFont).
				TextColor(tones.Tertiary).FontFeatures("tnum").TextAlign(ui.End).SingleLine().Unselectable()
		})
		rt := ui.RichText(c, spans...).Font(rc.monoFont).FontSize(rc.codeFont).MinWidth(0).Grow(1)
		if !fullView {
			rt.SingleLine().Ellipsis("…")
		}
	}
	if canJump {
		mBtn := ui.ButtonBase(c.Key(keyPrefix+"-m-"+strconv.Itoa(idx))).Padding(1.5, rPad, 1.5, 8).FillWidth().
			Gap(8).AlignItems(ui.Start).Justify(ui.Start).MinWidth(0).
			Label(kit.FirstNonEmptyString(row.file, rc.headerTitle) + ":" + strconv.Itoa(row.line)).Tooltip(tx.FilePreviewOpenSplit())
		if mBtn.Pressed() {
			mBtn.Background(p.Pressed)
		} else if mBtn.Hovered() {
			mBtn.Background(p.Hover)
		}
		mBtn.Children(drawMatchContent)
		mBtn.OnClick(func() {
			ctrl.host.OpenFilePreviewFromBlock(rc.blockID, rc.projectRoot, tgt)
			c.Services().Invalidate()
		})
		return
	}
	ui.Row(c.Key(keyPrefix+"-mr-"+strconv.Itoa(idx))).Padding(1.5, rPad, 1.5, 8).FillWidth().
		Gap(8).AlignItems(ui.Start).MinWidth(0).Children(drawMatchContent)
}

func (ctrl *Controller) renderSearchFullSections(c *ui.Context, rc searchRenderCtx, rPad float32) {
	bodyRoot := ui.Column(c.Key("srch-full-root-" + rc.item.ID)).FillWidth().Gap(0).MinWidth(0)
	secCols := make([]ui.Element, len(rc.navEntries))
	bodyRoot.Children(func() {
		for si, sec := range rc.fullSections {
			if sec.file == "" {
				ui.Column(c.Key("srch-plain-"+rc.item.ID+"-"+strconv.Itoa(si))).Padding(2, 0).FillWidth().MinWidth(0).Children(func() {
					for ri, it := range sec.rows {
						keyIdx := it.idx
						if keyIdx < 0 {
							keyIdx = 100000 + si*100 + ri
						}
						ctrl.drawSearchRow(c, rc, searchRowDrawOpts{row: it.row, keyPrefix: "f", idx: keyIdx, rPad: rPad, fullView: true})
					}
				})
				continue
			}
			var copyRight func()
			if sec.navIdx == 0 && rc.copyPayload != "" {
				copyRight = func() {
					renderToolCardCopyButton(c, rc.p, rc.tones, rc.sv, "srch-"+rc.item.ID, rc.copyTip, rc.copyPayload)
				}
			}
			secCol := ui.Column(c.Key("srch-sec-" + rc.item.ID + "-" + strconv.Itoa(sec.navIdx))).FillWidth().MinWidth(0).Shrink(0)
			secCol.Children(func() {
				ctrl.renderStickySectionHeader(c, stickySectionHeaderArgs{
					t: rc.t, p: rc.p, tones: rc.tones, ct: rc.ct, tx: rc.tx,
					blockID: rc.blockID, sv: rc.sv, projectRoot: rc.projectRoot,
					itemID: rc.item.ID, secKeyPrefix: "srch-" + rc.item.ID,
					secIdx: sec.navIdx, navEntries: rc.navEntries, extraRight: copyRight,
				})
				ui.Column(c.Key("srch-sec-rows-"+rc.item.ID+"-"+strconv.Itoa(sec.navIdx))).Padding(2, 0, 4, 0).FillWidth().MinWidth(0).Children(func() {
					if len(sec.rows) > toolVirtualMinRowCount && rc.sv != nil {
						renderVirtualToolRows(c, toolChunkOpts{
							sv: rc.sv, scroll: cardItemKey(rc.item), chunk: "srch-sec-" + rc.item.ID + "-" + strconv.Itoa(sec.navIdx),
							viewH: ScrollMaxHeight, gap: 0, total: len(sec.rows),
							estRowH: func(ri int) float32 {
								return max(float32(16), rc.codeFont*1.45+2) * float32(1+len(sec.rows[ri].row.raw)/50)
							},
							render: func(ri int) {
								it := sec.rows[ri]
								keyIdx := it.idx
								if keyIdx < 0 {
									keyIdx = 200000 + sec.navIdx*1000 + ri
								}
								ctrl.drawSearchRow(c, rc, searchRowDrawOpts{row: it.row, keyPrefix: "f", idx: keyIdx, rPad: rPad, fullView: true})
							},
						})
					} else {
						for ri, it := range sec.rows {
							keyIdx := it.idx
							if keyIdx < 0 {
								keyIdx = 200000 + sec.navIdx*1000 + ri
							}
							ctrl.drawSearchRow(c, rc, searchRowDrawOpts{row: it.row, keyPrefix: "f", idx: keyIdx, rPad: rPad, fullView: true})
						}
					}
				})
			})
			secCols[sec.navIdx] = secCol
		}
	})
	baseY := bodyRoot.LayoutBounds().Y
	offsets := make([]float32, len(secCols))
	for i, scEl := range secCols {
		if off := scEl.LayoutBounds().Y - baseY; off > 0 {
			offsets[i] = off
		}
	}
	rc.sv.SetToolSectionOffsets(rc.item.ID, offsets)
}

func (ctrl *Controller) renderSearchSlice(c *ui.Context, rc searchRenderCtx, start, end int, keyPrefix string, rPad float32, fullView bool) {
	p, tones, ct, tx := rc.p, rc.tones, rc.ct, rc.tx
	lastGroupFile := ""
	for i := start; i < end; i++ {
		row := rc.parsed[i]
		if row.isMatch && row.file != "" && row.file != lastGroupFile {
			lastGroupFile = row.file
			rel := kit.FirstNonEmptyString(kit.RelPath(rc.projectRoot, row.file), row.file)
			tgt, canOpen := ctrl.resolveClickableFile(rc.blockID, rc.projectRoot, row.file, row.line)
			ui.Row(c.Key(keyPrefix+"-grp-"+strconv.Itoa(i))).Padding(4, rPad, 2, 8).FillWidth().MinWidth(0).Children(func() {
				if canOpen {
					fBtn := ui.ButtonBase(c.Key(keyPrefix+"-fbtn-"+strconv.Itoa(i))).Height(21).Padding(0, 6).Radius(5).
						Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
						Label(rel).Tooltip(tx.FilePreviewOpenSplit())
					if fBtn.Pressed() {
						fBtn.Background(p.Pressed)
					} else if fBtn.Hovered() {
						fBtn.Background(p.Hover)
					} else {
						fBtn.Background(ct.BadgeBg)
					}
					fBtn.Children(func() {
						kit.ToolFileIcon(row.file).StandardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, rel).Font(rc.monoFont).FontSize(rc.smallFont).FontWeight(kit.WeightMedium).TextColor(p.Text).
							SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
						if fBtn.Hovered() {
							kit.ExternalOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
						}
					})
					fBtn.OnClick(func() {
						ctrl.host.OpenFilePreviewFromBlock(rc.blockID, rc.projectRoot, tgt)
						c.Services().Invalidate()
					})
				} else {
					ui.Row(c).Height(21).Padding(0, 6).Radius(5).Gap(5).AlignItems(ui.Center).Background(ct.BadgeBg).MinWidth(0).Children(func() {
						kit.ToolFileIcon(row.file).StandardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, rel).Font(rc.monoFont).FontSize(rc.smallFont).FontWeight(kit.WeightMedium).TextColor(p.Text).
							SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					})
				}
			})
		}
		ctrl.drawSearchRow(c, rc, searchRowDrawOpts{row: row, keyPrefix: keyPrefix, idx: i, rPad: rPad, fullView: fullView})
	}
}

func (ctrl *Controller) renderSearchBody(c *ui.Context, rc searchRenderCtx, fullView bool) {
	rPad := float32(10)
	if fullView {
		rPad = 12
	}
	if len(rc.parsed) == 0 {
		if rc.cmd != "" {
			renderSearchCmdBar(c, rc, fullView, rPad)
		}
		return
	}
	if fullView && len(rc.navEntries) > 0 {
		ctrl.renderSearchFullSections(c, rc, rPad)
		return
	}
	w := rc.win
	if fullView {
		w = ComputeLineWindow(len(rc.parsed), FullMaxHeadLines, FullMaxTailLines, 0)
	}
	ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
		if fullView && w.HeadEnd > toolVirtualMinRowCount && rc.sv != nil {
			itemKey := cardItemKey(rc.item)
			renderVirtualToolRows(c, toolChunkOpts{
				sv: rc.sv, scroll: itemKey, chunk: "srch-h-" + itemKey, viewH: ScrollMaxHeight, gap: 0, total: w.HeadEnd,
				estRowH: func(i int) float32 {
					return max(float32(16), rc.codeFont*1.45+2) * float32(1+len(rc.parsed[i].raw)/50)
				},
				render: func(i int) {
					ctrl.drawSearchRow(c, rc, searchRowDrawOpts{row: rc.parsed[i], keyPrefix: "h", idx: i, rPad: rPad, fullView: true})
				},
			})
		} else {
			ctrl.renderSearchSlice(c, rc, 0, w.HeadEnd, "h", rPad, fullView)
		}
		if w.TailStart > w.HeadEnd {
			ctrl.renderToolCardEllipsisRow(c, rc.tones)
			ctrl.renderSearchSlice(c, rc, w.TailStart, len(rc.parsed), "t", rPad, fullView)
		} else if w.HiddenCount > 0 {
			ctrl.renderToolCardEllipsisRow(c, rc.tones)
		}
	})
}
