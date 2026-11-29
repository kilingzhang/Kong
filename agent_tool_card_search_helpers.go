package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
)

func (a *app) prepareAgentToolCardStep(
	c *ui.Context, prepArgs agentToolCardPrepArgs, pv *agentPaneView, traceMdOpts *markdown.Options,
) agentToolCardPrep {
	t, p, tones, ct, tx := prepArgs.t, prepArgs.p, prepArgs.tones, prepArgs.ct, prepArgs.tx
	blockID, projectRoot, item := prepArgs.blockID, prepArgs.projectRoot, prepArgs.item
	var cardMdOpts *markdown.Options
	switch item.Kind {
	case "mcp_tool", "web_search", "plan", "collab":
		cardMdOpts = a.agentCardMarkdownOptions(c, agentMarkdownOptsArgs{t: t, p: p, tones: tones, ct: ct, pv: pv, blockID: blockID, projectRoot: projectRoot, tx: tx})
	case "command", "file_change", "image_view":
	default:
		cardMdOpts = a.agentCardMarkdownOptions(c, agentMarkdownOptsArgs{t: t, p: p, tones: tones, ct: ct, pv: pv, blockID: blockID, projectRoot: projectRoot, tx: tx})
	}
	_ = traceMdOpts
	prepArgs.cardMdOpts = cardMdOpts
	switch item.Kind {
	case "command":
		cmdKind, primaryAct := classifyAgentCommandCard(item)
		prepArgs.primaryAct = primaryAct
		switch cmdKind {
		case "search":
			return a.prepareAgentSearchCard(c, prepArgs)
		case "read":
			return a.prepareAgentReadCard(c, prepArgs)
		case "list_files":
			return a.prepareAgentListFilesCard(c, prepArgs)
		default:
			return a.prepareAgentShellCard(c, prepArgs)
		}
	case "file_change":
		return a.prepareAgentFileChangeCard(c, prepArgs)
	case "mcp_tool":
		return a.prepareAgentMcpCard(c, prepArgs)
	case "web_search":
		return a.prepareAgentWebSearchCard(c, p, tones, ct, tx, cardMdOpts, item)
	case "image_view":
		return a.prepareAgentImageViewCard(c, prepArgs)
	case "plan":
		return a.prepareAgentPlanCard(c, p, tones, tx, cardMdOpts, item)
	case "collab":
		return a.prepareAgentCollabCard(c, p, tones, ct, tx, cardMdOpts, item)
	default:
		rc := agentTraceCardRenderCtx{palette: p, tones: tones, cardPalette: ct, tx: tx, cardMdOpts: cardMdOpts}
		if bPrep, ok := a.prepareAgentTraceStepCard(c, rc, blockID, projectRoot, item); ok {
			return bPrep
		}
		return a.prepareAgentGenericCard(c, tones, cardMdOpts, item)
	}
}

func (a *app) renderAgentToolBodyArea(
	c *ui.Context, prepArgs agentToolCardPrepArgs, prep agentToolCardPrep, isShellCard bool, moreProg float32,
) {
	tones, sv, item, showFullBody := prepArgs.tones, prepArgs.sv, prepArgs.item, prepArgs.showFullBody
	itemKey := agentItemKey(item)
	bodyClip := ui.Column(c.Key("tool-body-clip-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
	if !prep.hasMore && prep.renderHeader == nil && strings.TrimSpace(item.ApprovalOutcome) == "" {
		bodyClip.MinHeight(30).Justify(ui.Center)
	}
	var bodyInner ui.Element
	useScrollViewport := showFullBody || prep.scrollAlways
	if !useScrollViewport {
		if st := sv.disclosures.toolScrolls[itemKey]; st != nil {
			st.X, st.Y = 0, 0
		}
		sv.closeToolNavsForItem(itemKey)
		bodyClip.Children(func() {
			bodyInner = ui.Column(c.Key("tool-body-inner-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
			bodyInner.Children(func() {
				prep.renderBody(false)
			})
		})
		sv.disclosures.toolCompactHeights[itemKey] = bodyInner.LayoutBounds().H
		return
	}
	st := sv.toolScrollState(itemKey)
	var sc ui.Element
	bodyClip.Children(func() {
		maxH := agentToolScrollMaxHeight
		if isShellCard {
			maxH = 208
		}
		sc = ui.Scroll(c.Key("tool-body-scroll-"+itemKey)).FillWidth().Shrink(0).
			MaxHeight(maxH).TrackScroll(st).
			ScrollbarAxes(false, true).KeepScrollbars(true).
			ScrollbarInsets(4, 1, 4, 0).
			ScrollbarStyle(ui.ScrollbarStyle{
				TrackWidth: 9,
				ThumbWidth: 4,
				Radius:     2,
				MinLength:  24,
				Thumb:      tones.Tertiary.Alpha(0.46),
				Hover:      tones.Secondary.Alpha(0.72),
				Active:     tones.Secondary.Alpha(0.92),
			})
		// Avoid sc.MaskLinearGradient on scrollable tool cards: gradient clip
		// masks disable GPU analytic clipping and trigger CPU ClipMask
		// rasterization for every inner rounded element on every frame.
		sc.Children(func() {
			bodyInner = ui.Column(c.Key("tool-body-inner-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
			bodyInner.Children(func() {
				prep.renderBody(true)
			})
		})
	})
	if !prep.scrollAlways && moreProg < 0.999 {
		startH := sv.disclosures.toolCompactHeights[itemKey]
		targetH := sc.LayoutBounds().H
		if startH > 0 {
			if targetH > startH {
				bodyClip.ClipY().Height(startH + (targetH-startH)*moreProg)
			} else if targetH <= 0 {
				bodyClip.ClipY().Height(startH)
			}
		}
	}
}

type agentToolCardPrepArgs struct {
	t            *ui.Theme
	p            kit.Palette
	tones        agentTones
	ct           agentCardPalette
	tx           locales.Messages
	cardMdOpts   *markdown.Options
	blockID      string
	sv           *agentSessionView
	projectRoot  string
	item         *agentRenderItem
	primaryAct   *agentproto.CommandActionMeta
	image        *agentImageView
	failed       bool
	cardHovered  bool
	showFullBody bool
}

type agentSearchRenderCtx struct {
	t            *ui.Theme
	p            kit.Palette
	tones        agentTones
	ct           agentCardPalette
	tx           locales.Messages
	edTheme      *editor.Theme
	blockID      string
	sv           *agentSessionView
	projectRoot  string
	item         *agentRenderItem
	parsed       []agentSearchLine
	fullSections []agentSearchSection
	navEntries   []agentSectionNavEntry
	cmd          string
	headerTitle  string
	copyPayload  string
	copyTip      string
	win          agentLineWindow
	monoFont     string
	codeFont     float32
	smallFont    float32
	numFont      float32
	cmdClamped   bool
}

func parseAgentSearchOutputLines(rawLines, defaultFiles []string) []agentSearchLine {
	parsed := make([]agentSearchLine, len(rawLines))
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

func (a *app) buildAgentSearchSectionsAndNav(
	blockID, projectRoot string, parsed []agentSearchLine,
) ([]agentSearchSection, []agentSectionNavEntry) {
	fullWin := computeAgentLineWindow(len(parsed), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
	fullSections, namedCount := buildSearchRenderSections(parsed, fullWin)
	if namedCount <= 0 {
		return fullSections, nil
	}
	navEntries := make([]agentSectionNavEntry, 0, namedCount)
	for _, sec := range fullSections {
		if sec.file == "" {
			continue
		}
		rel := kit.FirstNonEmptyString(kit.RelPath(projectRoot, sec.file), sec.file)
		tgt, canOpen := a.agentResolveClickableFile(blockID, projectRoot, sec.file, sec.firstLine)
		navEntries = append(navEntries, agentSectionNavEntry{
			rel:     rel,
			rawPath: sec.file,
			matches: sec.matches,
			target:  tgt,
			canOpen: canOpen,
		})
	}
	return fullSections, navEntries
}

func renderAgentSearchCmdBar(c *ui.Context, rc agentSearchRenderCtx, fullCmd bool, rPad float32) {
	cmdRow := ui.Box(c.Key("srch-cmd-"+rc.item.ID)).Padding(5, rPad, 5, 9).FillWidth().
		Background(rc.ct.SubHeaderBg).MinWidth(0)
	cmdRow.Children(func() {
		rt := ui.RichText(c,
			ui.Span{Text: "$ ", Color: rc.tones.Tertiary, Weight: 600},
			ui.Span{Text: rc.cmd, Color: rc.tones.Secondary},
		).Font(rc.monoFont).FontSize(rc.smallFont).MinWidth(0)
		if !fullCmd && rc.cmdClamped {
			rt.MaxLines(1).Ellipsis("…")
		} else if fullCmd && rc.cmdClamped {
			rt.MaxLines(3).Ellipsis("…")
		}
	})
}

func (a *app) drawAgentSearchRow(c *ui.Context, rc agentSearchRenderCtx, row agentSearchLine, keyPrefix string, idx int, rPad float32, fullView bool) {
	p, tones, tx := rc.p, rc.tones, rc.tx
	if row.isSeparator {
		a.renderToolCardEllipsisRow(c, tones)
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
		lang = editor.LanguageFor(filepath.Base(row.file))
	}
	spans, _ := kit.TokenizeLine(lang, rc.edTheme, 0, strings.TrimRight(row.code, "\r"), p.Text)
	tgt, canJump := a.agentResolveClickableFile(rc.blockID, rc.projectRoot, row.file, row.line)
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
			a.explorer().OpenFilePreviewFromBlock(rc.blockID, rc.projectRoot, tgt)
			c.Services().Invalidate()
		})
		return
	}
	ui.Row(c.Key(keyPrefix+"-mr-"+strconv.Itoa(idx))).Padding(1.5, rPad, 1.5, 8).FillWidth().
		Gap(8).AlignItems(ui.Start).MinWidth(0).Children(drawMatchContent)
}

func (a *app) renderAgentSearchFullSections(c *ui.Context, rc agentSearchRenderCtx, rPad float32) {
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
						a.drawAgentSearchRow(c, rc, it.row, "f", keyIdx, rPad, true)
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
				a.renderAgentStickySectionHeader(c, agentStickySectionHeaderArgs{t: rc.t, p: rc.p, tones: rc.tones, ct: rc.ct, tx: rc.tx, blockID: rc.blockID, sv: rc.sv, projectRoot: rc.projectRoot, itemID: rc.item.ID, secKeyPrefix: "srch-" + rc.item.ID, secIdx: sec.navIdx, navEntries: rc.navEntries, extraRight: copyRight})
				ui.Column(c.Key("srch-sec-rows-"+rc.item.ID+"-"+strconv.Itoa(sec.navIdx))).Padding(2, 0, 4, 0).FillWidth().MinWidth(0).Children(func() {
					for ri, it := range sec.rows {
						keyIdx := it.idx
						if keyIdx < 0 {
							keyIdx = 200000 + sec.navIdx*1000 + ri
						}
						a.drawAgentSearchRow(c, rc, it.row, "f", keyIdx, rPad, true)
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
	rc.sv.setToolSectionOffsets(rc.item.ID, offsets)
}

func (a *app) renderAgentSearchSlice(c *ui.Context, rc agentSearchRenderCtx, start, end int, keyPrefix string, rPad float32, fullView bool) {
	p, tones, ct, tx := rc.p, rc.tones, rc.ct, rc.tx
	lastGroupFile := ""
	for i := start; i < end; i++ {
		row := rc.parsed[i]
		if row.isMatch && row.file != "" && row.file != lastGroupFile {
			lastGroupFile = row.file
			rel := kit.FirstNonEmptyString(kit.RelPath(rc.projectRoot, row.file), row.file)
			tgt, canOpen := a.agentResolveClickableFile(rc.blockID, rc.projectRoot, row.file, row.line)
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
						agentToolFileIcon(row.file).StandardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, rel).Font(rc.monoFont).FontSize(rc.smallFont).FontWeight(500).TextColor(p.Text).
							SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
						if fBtn.Hovered() {
							kit.ExternalOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
						}
					})
					fBtn.OnClick(func() {
						a.explorer().OpenFilePreviewFromBlock(rc.blockID, rc.projectRoot, tgt)
						c.Services().Invalidate()
					})
				} else {
					ui.Row(c).Height(21).Padding(0, 6).Radius(5).Gap(5).AlignItems(ui.Center).Background(ct.BadgeBg).MinWidth(0).Children(func() {
						agentToolFileIcon(row.file).StandardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, rel).Font(rc.monoFont).FontSize(rc.smallFont).FontWeight(500).TextColor(p.Text).
							SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					})
				}
			})
		}
		a.drawAgentSearchRow(c, rc, row, keyPrefix, i, rPad, fullView)
	}
}

func (a *app) renderAgentSearchBody(c *ui.Context, rc agentSearchRenderCtx, fullView bool) {
	rPad := float32(10)
	if fullView {
		rPad = 12
	}
	if len(rc.parsed) == 0 {
		if rc.cmd != "" {
			renderAgentSearchCmdBar(c, rc, fullView, rPad)
		}
		return
	}
	if fullView && len(rc.navEntries) > 0 {
		a.renderAgentSearchFullSections(c, rc, rPad)
		return
	}
	w := rc.win
	if fullView {
		w = computeAgentLineWindow(len(rc.parsed), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
	}
	ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
		a.renderAgentSearchSlice(c, rc, 0, w.headEnd, "h", rPad, fullView)
		if w.tailStart > w.headEnd {
			a.renderToolCardEllipsisRow(c, rc.tones)
			a.renderAgentSearchSlice(c, rc, w.tailStart, len(rc.parsed), "t", rPad, fullView)
		} else if w.hiddenCount > 0 {
			a.renderToolCardEllipsisRow(c, rc.tones)
		}
	})
}
