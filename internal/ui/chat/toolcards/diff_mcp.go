package toolcards

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fileChangeRenderCtx struct {
	t           *ui.Theme
	p           kit.Palette
	tones       kit.AgentTones
	ct          kit.CardPalette
	tx          locales.Messages
	edTheme     *editor.Theme
	blockID     string
	sv          SessionView
	projectRoot string
	item        *Item
	parsed      []parsedFileChange
	navEntries  []sectionNavEntry
	joinedDiff  string
	monoFont    string
	codeFont    float32
	smallFont   float32
	numFont     float32
}

type parsedFileChange struct {
	ch       agentproto.FileChangeMeta
	rawPath  string
	rel      string
	rows     []kit.DiffRow
	hasHunks bool
	target   kit.FilePreviewTarget
	canOpen  bool
	lang     *editor.Language
}

func buildFileChangeNav(parsed []parsedFileChange) []sectionNavEntry {
	navEntries := make([]sectionNavEntry, len(parsed))
	for idx, fc := range parsed {
		kindTag := ""
		if fc.ch.Kind == "add" || fc.ch.Kind == "delete" {
			kindTag = fc.ch.Kind
		} else if fc.ch.MovePath != "" {
			kindTag = "move"
		}
		navEntries[idx] = sectionNavEntry{
			rel:     fc.rel,
			rawPath: fc.rawPath,
			adds:    fc.ch.Additions,
			dels:    fc.ch.Deletions,
			kindTag: kindTag,
			target:  fc.target,
			canOpen: fc.canOpen,
		}
	}
	return navEntries
}

func (ctrl *Controller) renderFileChangeHeader(c *ui.Context, rc fileChangeRenderCtx, idx int, fc parsedFileChange) {
	p, tones, ct, tx := rc.p, rc.tones, rc.ct, rc.tx
	ui.Row(c.Key("fc-hdr-bar-"+rc.item.ID+"-"+strconv.Itoa(idx))).Padding(5, 8).Gap(6).AlignItems(ui.Center).
		Background(ct.HeaderBg).FillWidth().MinWidth(0).Children(func() {
		if fc.ch.Kind == "add" {
			kit.RenderToolCardBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
		} else if fc.ch.Kind == "delete" {
			kit.RenderToolCardBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
		} else if fc.ch.MovePath != "" {
			kit.RenderToolCardBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
		}

		drawPath := func() {
			kit.ToolFileIcon(fc.rawPath).StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, fc.rel).Font(rc.monoFont).FontSize(rc.codeFont).FontWeight(kit.WeightMedium).TextColor(p.Text).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			if fc.ch.Additions > 0 {
				ui.Text(c, "+"+strconv.Itoa(fc.ch.Additions)).Font(rc.monoFont).FontSize(rc.smallFont).
					TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
			}
			if fc.ch.Deletions > 0 {
				ui.Text(c, "-"+strconv.Itoa(fc.ch.Deletions)).Font(rc.monoFont).FontSize(rc.smallFont).
					TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		}
		if fc.canOpen {
			fcBtn := ui.ButtonBase(c.Key("fc-open-"+strconv.Itoa(idx))).Height(22).Padding(0, 5).Radius(5).
				Gap(6).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
				Label(fc.rel).Tooltip(tx.FilePreviewOpenSplit())
			if fcBtn.Pressed() {
				fcBtn.Background(p.Pressed)
			} else if fcBtn.Hovered() {
				fcBtn.Background(p.Hover)
			}
			fcBtn.Children(func() {
				drawPath()
				if fcBtn.Hovered() {
					kit.ExternalOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
				}
			})
			fcBtn.OnClick(func() {
				ctrl.host.OpenFilePreviewFromBlock(rc.blockID, rc.projectRoot, fc.target)
				c.Services().Invalidate()
			})
		} else {
			ui.Row(c.Key("fc-" + strconv.Itoa(idx))).Height(22).Gap(6).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(drawPath)
		}

		ui.Box(c).Grow(1)
		if idx == 0 && rc.joinedDiff != "" {
			renderToolCardCopyButton(c, p, tones, rc.sv, "diff-"+rc.item.ID, tx.AgentCopyDiff(), rc.joinedDiff)
		}
	})
}

func renderFileChangeDiffRow(c *ui.Context, rc fileChangeRenderCtx, fc parsedFileChange, r kit.DiffRow, fullView bool) {
	p, tones, ct := rc.p, rc.tones, rc.ct
	if r.Kind == "hunk" {
		ui.Row(c).Padding(2.5, 8).FillWidth().Background(ct.HunkBg).MinWidth(0).Children(func() {
			ui.Text(c, r.Raw).Font(rc.monoFont).FontSize(rc.smallFont).TextColor(tones.Tertiary).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		})
		return
	}

	var rowBg, barCol, prefixCol, baseTextCol ui.Color
	switch r.Kind {
	case "add":
		rowBg, barCol, prefixCol, baseTextCol = ct.AddBg, ct.AddBar, p.Success, p.Text
	case "del":
		rowBg, barCol, prefixCol, baseTextCol = ct.DelBg, ct.DelBar, p.Danger, p.Text.Mix(p.Danger, 0.2)
	default:
		baseTextCol = tones.Secondary
	}

	rowEl := ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Stretch)
	if rowBg.A > 0 {
		rowEl.Background(rowBg)
	}
	rowEl.Children(func() {
		bar := ui.Box(c).Width(2).Shrink(0)
		if barCol.A > 0 {
			bar.Background(barCol)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		inner := ui.Row(c).Padding(1, rPad, 1, 6).Gap(6).AlignItems(ui.Start).Grow(1).MinWidth(0)
		inner.Children(func() {
			if fc.hasHunks {
				oldStr, newStr := "", ""
				if r.OldLine > 0 {
					oldStr = strconv.Itoa(r.OldLine)
				}
				if r.NewLine > 0 {
					newStr = strconv.Itoa(r.NewLine)
				}
				ui.Row(c).Width(42).Gap(3).Shrink(0).Children(func() {
					ui.Text(c, oldStr).Font(rc.monoFont).FontSize(rc.numFont).TextColor(tones.Tertiary).
						FontFeatures("tnum").TextAlign(ui.End).SingleLine().Grow(1).Unselectable()
					ui.Text(c, newStr).Font(rc.monoFont).FontSize(rc.numFont).TextColor(tones.Tertiary).
						FontFeatures("tnum").TextAlign(ui.End).SingleLine().Grow(1).Unselectable()
				})
			}

			if len(r.Raw) > 0 && (r.Kind == "add" || r.Kind == "del" || r.Raw[0] == ' ') {
				prefix := r.Raw[:1]
				code := r.Raw[1:]
				codeSpans, _ := kit.TokenizeLine(fc.lang, rc.edTheme, 0, code, baseTextCol)
				if len(codeSpans) == 1 && code == "" {
					codeSpans = nil
				}
				allSpans := append([]ui.Span{{Text: prefix, Color: prefixCol, Weight: kit.WeightStrong}}, codeSpans...)
				rt := ui.RichText(c, allSpans...).Font(rc.monoFont).FontSize(rc.codeFont).MinWidth(0).Grow(1)
				if !fullView {
					rt.SingleLine().Ellipsis("…")
				}
			} else {
				txt := ui.Text(c, r.Raw).Font(rc.monoFont).FontSize(rc.codeFont).TextColor(baseTextCol).MinWidth(0).Grow(1)
				if !fullView {
					txt.SingleLine().Ellipsis("…")
				}
			}
		})
	})
}

func (ctrl *Controller) renderFileChangeBody(c *ui.Context, rc fileChangeRenderCtx, hasMore, fullView bool) {
	const compactDiffBudget = 8
	budget := FullDiffBudget
	if !fullView && hasMore {
		budget = compactDiffBudget
	}
	singleFile := len(rc.parsed) == 1
	used := 0
	if fullView && !singleFile && len(rc.navEntries) > 0 {
		bodyRoot := ui.Column(c.Key("fc-full-root-" + rc.item.ID)).FillWidth().Gap(0).MinWidth(0)
		secCols := make([]ui.Element, len(rc.parsed))
		bodyRoot.Children(func() {
			for idx, fc := range rc.parsed {
				take := len(fc.rows)
				if used+take > budget {
					take = max(0, budget-used)
				}
				truncatedFile := take < len(fc.rows)
				used += take

				var copyRight func()
				if idx == 0 && rc.joinedDiff != "" {
					copyRight = func() {
						renderToolCardCopyButton(c, rc.p, rc.tones, rc.sv, "diff-"+rc.item.ID, rc.tx.AgentCopyDiff(), rc.joinedDiff)
					}
				}
				secCol := ui.Column(c.Key("fc-sec-" + rc.item.ID + "-" + strconv.Itoa(idx))).FillWidth().MinWidth(0).Shrink(0)
				secCol.Children(func() {
					ctrl.renderStickySectionHeader(c, stickySectionHeaderArgs{
						t: rc.t, p: rc.p, tones: rc.tones, ct: rc.ct, tx: rc.tx,
						blockID: rc.blockID, sv: rc.sv, projectRoot: rc.projectRoot,
						itemID: rc.item.ID, secKeyPrefix: "fc-" + rc.item.ID,
						secIdx: idx, navEntries: rc.navEntries, extraRight: copyRight,
					})
					if take > 0 || truncatedFile {
						ui.Column(c.Key("fc-sec-rows-"+rc.item.ID+"-"+strconv.Itoa(idx))).Padding(3, 0, 5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
							if fullView && take > toolVirtualMinRowCount && rc.sv != nil {
								renderVirtualToolRows(c, toolChunkOpts{
									sv: rc.sv, scroll: cardItemKey(rc.item), chunk: "fc-sec-" + rc.item.ID + "-" + strconv.Itoa(idx),
									viewH: ScrollMaxHeight, gap: 0, total: take,
									estRowH: func(i int) float32 {
										return max(float32(16), rc.codeFont*1.45+2) * float32(1+len(fc.rows[i].Raw)/48)
									},
									render: func(i int) { renderFileChangeDiffRow(c, rc, fc, fc.rows[i], fullView) },
								})
							} else {
								for i := 0; i < take; i++ {
									renderFileChangeDiffRow(c, rc, fc, fc.rows[i], fullView)
								}
							}
							if truncatedFile {
								ctrl.renderToolCardEllipsisRow(c, rc.tones)
							}
						})
					}
				})
				secCols[idx] = secCol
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
		return
	}

	ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
		for idx, fc := range rc.parsed {
			if !singleFile {
				if idx > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(rc.ct.Sep)
				}
				ctrl.renderFileChangeHeader(c, rc, idx, fc)
				if len(fc.rows) == 0 {
					continue
				}
				ui.Box(c).Height(0.5).FillWidth().Background(rc.ct.Sep)
			}
			take := len(fc.rows)
			if used+take > budget {
				take = max(0, budget-used)
			}
			truncatedFile := take < len(fc.rows)
			used += take
			ui.Column(c).Padding(4, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
				if fullView && take > toolVirtualMinRowCount && rc.sv != nil {
					renderVirtualToolRows(c, toolChunkOpts{
						sv: rc.sv, scroll: cardItemKey(rc.item), chunk: "fc-flat-" + rc.item.ID + "-" + strconv.Itoa(idx),
						viewH: ScrollMaxHeight, gap: 0, total: take,
						estRowH: func(i int) float32 {
							return max(float32(16), rc.codeFont*1.45+2) * float32(1+len(fc.rows[i].Raw)/48)
						},
						render: func(i int) { renderFileChangeDiffRow(c, rc, fc, fc.rows[i], fullView) },
					})
				} else {
					for i := 0; i < take; i++ {
						renderFileChangeDiffRow(c, rc, fc, fc.rows[i], fullView)
					}
				}
				if truncatedFile {
					ctrl.renderToolCardEllipsisRow(c, rc.tones)
				}
			})
		}
	})
}

func (ctrl *Controller) prepareFileChangeCard(c *ui.Context, args cardPrepArgs) CardPrep {
	t, p, tones, ct, tx, blockID, sv, projectRoot, item, showFullBody :=
		args.t, args.p, args.tones, args.ct, args.tx, args.blockID, args.sv, args.projectRoot, args.item, args.showFullBody
	fcModel := ctrl.parseFileChangesMemo(item, projectRoot)
	parsed, totalRows, joinedDiff := fcModel.parsed, fcModel.totalRows, fcModel.joinedDiff

	const compactDiffBudget = 8
	hasMore := totalRows > 10
	hiddenLines := 0
	if hasMore {
		hiddenLines = totalRows - compactDiffBudget
	}
	singleFile := len(parsed) == 1
	var actions []CardAction
	if singleFile {
		fc := parsed[0]
		if fc.canOpen {
			actions = append(actions, CardAction{
				Kind:    "open",
				Key:     "fc-" + item.ID,
				Label:   fc.rel,
				Tooltip: tx.FilePreviewOpenSplit(),
				OnOpen: func() {
					ctrl.host.OpenFilePreviewFromBlock(blockID, projectRoot, fc.target)
					c.Services().Invalidate()
				},
			})
		}
		if copyAct, ok := ToolCopyAction("diff-"+item.ID, tx.AgentCopyDiff(), joinedDiff); ok {
			actions = append(actions, copyAct)
		}
		if len(fc.rows) == 0 {
			return CardPrep{Actions: actions}
		}
	}

	stickyTop := showFullBody && !singleFile && len(parsed) > 1
	var navEntries []sectionNavEntry
	if stickyTop {
		navEntries = buildFileChangeNav(parsed)
	}
	rc := fileChangeRenderCtx{
		t: t, p: p, tones: tones, ct: ct, tx: tx, edTheme: kit.AppEditorTheme(t, p),
		blockID: blockID, sv: sv, projectRoot: projectRoot, item: item,
		parsed: parsed, navEntries: navEntries, joinedDiff: joinedDiff,
		monoFont: ctrl.host.MonoFontFamily(), codeFont: ctrl.host.ScaledCardMonoFont(kit.FontCaption),
		smallFont: ctrl.host.ScaledCardMonoFont(kit.FontCaption), numFont: ctrl.host.ScaledCardMonoFont(kit.FontMicro),
	}
	return CardPrep{
		HasMore:     hasMore,
		HiddenLines: hiddenLines,
		StickyTop:   stickyTop,
		Actions:     actions,
		RenderBody:  func(fullView bool) { ctrl.renderFileChangeBody(c, rc, hasMore, fullView) },
	}
}

func (ctrl *Controller) prepareMcpCard(c *ui.Context, args cardPrepArgs) CardPrep {
	t, p, tones, ct, tx, cardMdOpts, blockID, sv, projectRoot, item, failed :=
		args.t, args.p, args.tones, args.ct, args.tx, args.cardMdOpts, args.blockID, args.sv, args.projectRoot, args.item, args.failed
	itemKey := cardItemKey(item)
	argLines := ctrl.splitLinesMemo("mcp-arg", itemKey, item.Query)
	outRaw := kit.FirstNonEmptyString(item.Output, item.Text)
	outLines := ctrl.splitLinesMemo("mcp-out", itemKey, outRaw)
	hasMedia := len(item.Media) > 0

	argWin := ComputeLineWindow(len(argLines), 4, 0, 1)
	outWin := ComputeLineWindow(len(outLines), 6, 0, 1)
	hidden := argWin.HiddenCount + outWin.HiddenCount
	hasMore := hidden > 0

	edTheme := kit.AppEditorTheme(t, p)
	jsonLang := editor.LanguageNamed("json")

	copyPayload := kit.FirstNonEmptyString(strings.TrimRight(outRaw, "\r\n"), strings.TrimRight(item.Query, "\r\n"))
	var actions []CardAction
	if copyAct, ok := ToolCopyAction("mcp-"+itemKey, tx.AgentCopyOutput(), copyPayload); ok {
		actions = append(actions, copyAct)
	}

	if len(argLines) == 0 && len(outLines) == 0 && !hasMedia {
		return CardPrep{Actions: actions}
	}

	renderBody := func(fullView bool) {
		aw, ow := argWin, outWin
		if fullView {
			aw = ComputeLineWindow(len(argLines), FullMaxHeadLines, FullMaxTailLines, 0)
			ow = ComputeLineWindow(len(outLines), FullMaxHeadLines, FullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		trimmedOut := strings.TrimSpace(outRaw)
		outJSON := !failed && (strings.HasPrefix(trimmedOut, "{") || strings.HasPrefix(trimmedOut, "["))
		outMarkdown := !failed && !outJSON && LooksLikeMarkdown(outRaw)

		renderJSONOrTextBlock := func(title string, allLines []string, w LineWindow, useJSON, isErr bool) {
			monoFont := ctrl.host.MonoFontFamily()
			codeFont := ctrl.host.ScaledCardMonoFont(kit.FontCaption)
			ui.Column(c).Padding(7, rPad, 7, 9).Gap(3).FillWidth().MinWidth(0).Children(func() {
				renderToolCardSectionTitle(c, tones, title)
				baseCol := tones.Secondary
				if isErr {
					baseCol = p.Danger
				} else if title == tx.AgentToolSectionResult() {
					baseCol = p.Text
				}
				if fullView && (!useJSON || jsonLang == nil) && w.HeadEnd > toolVirtualMinRowCount && sv != nil {
					renderVirtualToolRows(c, toolChunkOpts{
						sv: sv, scroll: itemKey, chunk: "mcp-" + title + "-" + itemKey, viewH: ScrollMaxHeight, gap: 3, total: w.HeadEnd,
						estRowH: func(i int) float32 {
							return max(float32(15), codeFont*1.4) * float32(1+len(allLines[i])/52)
						},
						render: func(i int) {
							ui.Text(c, allLines[i]).Font(monoFont).FontSize(codeFont).TextColor(baseCol).FillWidth().MinWidth(0)
						},
					})
				} else {
					var state uint64
					for i := 0; i < w.HeadEnd; i++ {
						line := allLines[i]
						if useJSON && jsonLang != nil {
							var spans []ui.Span
							spans, state = kit.TokenizeLine(jsonLang, edTheme, state, line, baseCol)
							rt := ui.RichText(c, spans...).Font(monoFont).FontSize(codeFont).FillWidth().MinWidth(0)
							if !fullView {
								rt.SingleLine().Ellipsis("…")
							}
						} else {
							txt := ui.Text(c, line).Font(monoFont).FontSize(codeFont).TextColor(baseCol).FillWidth().MinWidth(0)
							if !fullView {
								txt.SingleLine().Ellipsis("…")
							}
						}
					}
				}
				if w.HiddenCount > 0 {
					ui.Text(c, "…").Font(monoFont).FontSize(codeFont).TextColor(tones.Tertiary).SingleLine()
				}
			})
		}

		ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
			if len(argLines) > 0 {
				renderJSONOrTextBlock(tx.AgentToolSectionParams(), argLines, aw, jsonLang != nil, false)
			}
			if len(argLines) > 0 && (len(outLines) > 0 || hasMedia) {
				ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
			}
			if len(outLines) > 0 {
				if outMarkdown {
					ui.Column(c.Key("mcp-md-"+itemKey)).Padding(7, rPad, 7, 9).Gap(3).FillWidth().MinWidth(0).Children(func() {
						renderToolCardSectionTitle(c, tones, tx.AgentToolSectionResult())
						RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
							Source: MarkdownPreviewSlice(outLines, ow.HeadEnd),
							Opts:   cardMdOpts,
						})
						if ow.HiddenCount > 0 {
							ui.Text(c, "…").Font(ctrl.host.MonoFontFamily()).FontSize(ctrl.host.ScaledCardMonoFont(kit.FontCaption)).TextColor(tones.Tertiary).SingleLine()
						}
					})
				} else {
					renderJSONOrTextBlock(tx.AgentToolSectionResult(), outLines, ow, outJSON, failed)
				}
			}
			if hasMedia {
				if len(outLines) > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
				ctrl.renderMcpMediaRow(c, mcpMediaRowOpts{
					p: p, tones: tones, ct: ct, tx: tx,
					blockID: blockID, projectRoot: projectRoot,
					itemKey: itemKey, rPad: rPad, mediaItems: item.Media,
				})
			}
		})
	}

	return CardPrep{
		HasMore:     hasMore,
		HiddenLines: hidden,
		Actions:     actions,
		RenderBody:  renderBody,
	}
}

type mcpMediaRowOpts struct {
	p           kit.Palette
	tones       kit.AgentTones
	ct          kit.CardPalette
	tx          locales.Messages
	blockID     string
	projectRoot string
	itemKey     string
	rPad        float32
	mediaItems  []agentproto.MediaInput
}

func (ctrl *Controller) renderMcpMediaRow(c *ui.Context, o mcpMediaRowOpts) {
	p, tones, ct, tx := o.p, o.tones, o.ct, o.tx
	blockID, projectRoot, itemKey, rPad, mediaItems := o.blockID, o.projectRoot, o.itemKey, o.rPad, o.mediaItems
	remote := ctrl.host.UsesGatewayFS(ctrl.host.FilesServerID(blockID))
	ui.Row(c.Key("mcp-media-"+itemKey)).Padding(7, rPad, 7, 9).Wrap().Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(func() {
		openRowImage := func(at int) {
			var images []PreviewImage
			index := 0
			for idx, m := range mediaItems {
				label := ctrl.host.MediaDisplayName(tx, m)
				var image PreviewImage
				switch media := ctrl.resolveToolFileMedia(m.Path, projectRoot, remote); {
				case media.kind == mediaImage:
					image = ctrl.fileImage(ctrl.host.FileServerID(blockID, media.path), projectRoot, media, label)
				case media.kind == mediaNone && mediaIsImage(m):
					src := kit.FirstNonEmptyString(strings.TrimSpace(m.Path), strings.TrimSpace(m.URL))
					image = PreviewImage{Label: label, Load: func() *ThumbEntry {
						return ctrl.LoadImageThumbForBlock(blockID, src)
					}}
				default:
					continue
				}
				if idx == at {
					index = len(images)
				}
				images = append(images, image)
			}
			ctrl.host.OpenImagePreviewSet(images, index)
		}
		for idx, mItem := range mediaItems {
			m := mItem
			src := kit.FirstNonEmptyString(strings.TrimSpace(m.Path), strings.TrimSpace(m.URL))
			label := ctrl.host.MediaDisplayName(tx, m)
			tileKey := "mcp-media-tile-" + itemKey + "-" + strconv.Itoa(idx)
			if media := ctrl.resolveToolFileMedia(m.Path, projectRoot, remote); media.kind != mediaNone {
				ctrl.renderToolFileMedia(c, toolMediaArgs{
					p: p, tones: tones, tx: tx,
					serverID: ctrl.host.FileServerID(blockID, media.path), blockID: blockID, baseDir: projectRoot,
					key: tileKey, label: label, media: media,
					openImage: func() { openRowImage(idx) },
				})
				continue
			}
			var thumb *ThumbEntry
			if mediaIsImage(m) {
				thumb = ctrl.LoadImageThumbForBlock(blockID, src)
			}
			hasThumb := thumb != nil && thumb.OK && thumb.Src != nil
			canOpen := m.Path != "" || mediaIsHTTPURL(m.URL) || hasThumb
			tile := ui.ButtonBase(c.Key(tileKey)).
				Size(120, 84).Radius(6).Clip().Center().
				Background(tones.CardBg).Border(0.5, ct.Sep).Label(label)
			tile.OnClick(func() {
				if hasThumb && mediaIsImage(m) {
					openRowImage(idx)
				} else if canOpen {
					ctrl.host.PreviewMedia(blockID, projectRoot, m, label)
				} else {
					ctrl.host.ActionBlockedToast(label, tx.AgentMediaPreviewBlocked())
				}
			})
			tile.Children(func() {
				if hasThumb {
					ui.Image(c, thumb.Src).Fill().Fit(ui.Cover)
				} else {
					ui.Column(c).Fill().Center().Padding(6).Gap(3).Children(func() {
						kit.AgentVisionIcon.StandardView(c, tones.Secondary)
						ui.Text(c, label).FontSize(kit.FontMicro).TextColor(tones.Secondary).MaxWidth(104).SingleLine().Ellipsis("…")
					})
				}
			})
		}
	})
}

func mediaIsImage(m agentproto.MediaInput) bool {
	return m.Kind == agentproto.MediaKindLocalImage || m.Kind == agentproto.MediaKindImage
}

func mediaIsHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}
