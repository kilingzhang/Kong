package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	markdownui "kong/internal/ui/chat/markdown"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
)

type agentFileChangeRenderCtx struct {
	t           *ui.Theme
	p           kit.Palette
	tones       agentTones
	ct          agentCardPalette
	tx          locales.Messages
	edTheme     *editor.Theme
	blockID     string
	sv          *agentSessionView
	projectRoot string
	item        *agentRenderItem
	parsed      []parsedFileChange
	navEntries  []agentSectionNavEntry
	joinedDiff  string
	monoFont    string
	codeFont    float32
	smallFont   float32
	numFont     float32
}

func parseAgentFileChanges(item *agentRenderItem, projectRoot string) ([]parsedFileChange, int) {
	parsed := make([]parsedFileChange, len(item.Changes))
	totalRows := 0
	for i, ch := range item.Changes {
		rawPath := kit.FirstNonEmptyString(ch.Path, ch.MovePath)
		rel := kit.FirstNonEmptyString(kit.RelPath(projectRoot, rawPath), rawPath)
		rows, hasHunks, adds, dels := kit.ParseFileChangeDiffRows(ch)
		if ch.Additions == 0 && ch.Deletions == 0 {
			ch.Additions = adds
			ch.Deletions = dels
		}
		tgt, canOpen := kit.MakeFileChangePreviewTarget(ch, projectRoot)
		parsed[i] = parsedFileChange{
			ch:       ch,
			rawPath:  rawPath,
			rel:      rel,
			rows:     rows,
			hasHunks: hasHunks,
			target:   tgt,
			canOpen:  canOpen,
			lang:     editor.LanguageFor(filepath.Base(rawPath)),
		}
		totalRows += len(rows)
	}
	return parsed, totalRows
}

func buildAgentFileChangeNav(parsed []parsedFileChange) []agentSectionNavEntry {
	navEntries := make([]agentSectionNavEntry, len(parsed))
	for idx, fc := range parsed {
		kindTag := ""
		if fc.ch.Kind == "add" || fc.ch.Kind == "delete" {
			kindTag = fc.ch.Kind
		} else if fc.ch.MovePath != "" {
			kindTag = "move"
		}
		navEntries[idx] = agentSectionNavEntry{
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

func (a *app) renderAgentFileChangeHeader(c *ui.Context, rc agentFileChangeRenderCtx, idx int, fc parsedFileChange) {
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
			agentToolFileIcon(fc.rawPath).StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, fc.rel).Font(rc.monoFont).FontSize(rc.codeFont).FontWeight(500).TextColor(p.Text).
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
				a.explorer().OpenFilePreviewFromBlock(rc.blockID, rc.projectRoot, fc.target)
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

func renderAgentFileChangeDiffRow(c *ui.Context, rc agentFileChangeRenderCtx, fc parsedFileChange, r kit.DiffRow, fullView bool) {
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
				allSpans := append([]ui.Span{{Text: prefix, Color: prefixCol, Weight: 600}}, codeSpans...)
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

func (a *app) renderAgentFileChangeBody(c *ui.Context, rc agentFileChangeRenderCtx, hasMore, fullView bool) {
	const compactDiffBudget = 8
	budget := agentToolFullDiffBudget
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
					a.renderAgentStickySectionHeader(c, agentStickySectionHeaderArgs{t: rc.t, p: rc.p, tones: rc.tones, ct: rc.ct, tx: rc.tx, blockID: rc.blockID, sv: rc.sv, projectRoot: rc.projectRoot, itemID: rc.item.ID, secKeyPrefix: "fc-" + rc.item.ID, secIdx: idx, navEntries: rc.navEntries, extraRight: copyRight})
					if take > 0 || truncatedFile {
						ui.Column(c.Key("fc-sec-rows-"+rc.item.ID+"-"+strconv.Itoa(idx))).Padding(3, 0, 5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
							for i := 0; i < take; i++ {
								renderAgentFileChangeDiffRow(c, rc, fc, fc.rows[i], fullView)
							}
							if truncatedFile {
								a.renderToolCardEllipsisRow(c, rc.tones)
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
		rc.sv.setToolSectionOffsets(rc.item.ID, offsets)
		return
	}

	ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
		for idx, fc := range rc.parsed {
			if !singleFile {
				if idx > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(rc.ct.Sep)
				}
				a.renderAgentFileChangeHeader(c, rc, idx, fc)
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
				for i := 0; i < take; i++ {
					renderAgentFileChangeDiffRow(c, rc, fc, fc.rows[i], fullView)
				}
				if truncatedFile {
					a.renderToolCardEllipsisRow(c, rc.tones)
				}
			})
		}
	})
}

func (a *app) prepareAgentFileChangeCard(c *ui.Context, args agentToolCardPrepArgs) agentToolCardPrep {
	t, p, tones, ct, tx, blockID, sv, projectRoot, item, showFullBody :=
		args.t, args.p, args.tones, args.ct, args.tx, args.blockID, args.sv, args.projectRoot, args.item, args.showFullBody
	parsed, totalRows := parseAgentFileChanges(item, projectRoot)

	const compactDiffBudget = 8
	hasMore := totalRows > 10
	hiddenLines := 0
	if hasMore {
		hiddenLines = totalRows - compactDiffBudget
	}
	joinedDiff := agentJoinedStepDiff(item)
	singleFile := len(parsed) == 1
	var actions []agentToolCardAction
	if singleFile {
		fc := parsed[0]
		if fc.canOpen {
			actions = append(actions, agentToolCardAction{
				kind:    "open",
				key:     "fc-" + item.ID,
				label:   fc.rel,
				tooltip: tx.FilePreviewOpenSplit(),
				onOpen: func() {
					a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, fc.target)
					c.Services().Invalidate()
				},
			})
		}
		if copyAct, ok := agentToolCopyAction("diff-"+item.ID, tx.AgentCopyDiff(), joinedDiff); ok {
			actions = append(actions, copyAct)
		}
		if len(fc.rows) == 0 {
			return agentToolCardPrep{actions: actions}
		}
	}

	stickyTop := showFullBody && !singleFile && len(parsed) > 1
	var navEntries []agentSectionNavEntry
	if stickyTop {
		navEntries = buildAgentFileChangeNav(parsed)
	}
	rc := agentFileChangeRenderCtx{
		t: t, p: p, tones: tones, ct: ct, tx: tx, edTheme: kit.AppEditorTheme(t, p),
		blockID: blockID, sv: sv, projectRoot: projectRoot, item: item,
		parsed: parsed, navEntries: navEntries, joinedDiff: joinedDiff,
		monoFont: a.monoFontFamily(), codeFont: a.scaledCardMonoFont(11),
		smallFont: a.scaledCardMonoFont(10.5), numFont: a.scaledCardMonoFont(10),
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: hiddenLines,
		stickyTop:   stickyTop,
		actions:     actions,
		renderBody:  func(fullView bool) { a.renderAgentFileChangeBody(c, rc, hasMore, fullView) },
	}
}

// ---- MCP Tool Card ----

func (a *app) prepareAgentMcpCard(c *ui.Context, args agentToolCardPrepArgs) agentToolCardPrep {
	t, p, tones, ct, tx, cardMdOpts, blockID, projectRoot, item, failed :=
		args.t, args.p, args.tones, args.ct, args.tx, args.cardMdOpts, args.blockID, args.projectRoot, args.item, args.failed
	itemKey := agentItemKey(item)
	argLines := kit.SplitLines(item.Query)
	outRaw := kit.FirstNonEmptyString(item.Output, item.Text)
	outLines := kit.SplitLines(outRaw)
	hasMedia := len(item.Media) > 0

	argWin := computeAgentLineWindow(len(argLines), 4, 0, 1)
	outWin := computeAgentLineWindow(len(outLines), 6, 0, 1)
	hidden := argWin.hiddenCount + outWin.hiddenCount
	hasMore := hidden > 0

	edTheme := kit.AppEditorTheme(t, p)
	jsonLang := editor.LanguageNamed("json")

	copyPayload := kit.FirstNonEmptyString(strings.TrimRight(outRaw, "\r\n"), strings.TrimRight(item.Query, "\r\n"))
	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("mcp-"+itemKey, tx.AgentCopyOutput(), copyPayload); ok {
		actions = append(actions, copyAct)
	}

	if len(argLines) == 0 && len(outLines) == 0 && !hasMedia {
		return agentToolCardPrep{actions: actions}
	}

	renderBody := func(fullView bool) {
		aw := argWin
		ow := outWin
		if fullView {
			aw = computeAgentLineWindow(len(argLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			ow = computeAgentLineWindow(len(outLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		trimmedOut := strings.TrimSpace(outRaw)
		outJSON := !failed && (strings.HasPrefix(trimmedOut, "{") || strings.HasPrefix(trimmedOut, "["))
		outMarkdown := !failed && !outJSON && agentLooksLikeMarkdown(outRaw)

		renderJSONOrTextBlock := func(title string, allLines []string, w agentLineWindow, useJSON, isErr bool) {
			monoFont := a.monoFontFamily()
			codeFont := a.scaledCardMonoFont(11)
			ui.Column(c).Padding(7, rPad, 7, 9).Gap(3).FillWidth().MinWidth(0).Children(func() {
				renderToolCardSectionTitle(c, tones, title)
				var state uint64
				for i := 0; i < w.headEnd; i++ {
					line := allLines[i]
					baseCol := tones.Secondary
					if isErr {
						baseCol = p.Danger
					} else if title == tx.AgentToolSectionResult() {
						baseCol = p.Text
					}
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
				if w.hiddenCount > 0 {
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
						workbench.RenderMarkdown(c, agentMarkdownPreviewSlice(outLines, ow.headEnd), cardMdOpts, false)
						if ow.hiddenCount > 0 {
							ui.Text(c, "…").Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(tones.Tertiary).SingleLine()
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
				serverID := a.blockWorkspaceServerIDByID(blockID)
				remote := a.usesGatewayFS(serverID)
				ui.Row(c.Key("mcp-media-"+itemKey)).Padding(7, rPad, 7, 9).Wrap().Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(func() {
					for idx, mItem := range item.Media {
						m := mItem
						src := agentMediaItemSource(m)
						label := agentMediaDisplayName(tx, m)
						tileKey := "mcp-media-tile-" + itemKey + "-" + strconv.Itoa(idx)
						if media := resolveAgentToolFileMedia(m.Path, projectRoot, remote); media.kind != markdownui.MediaNone {
							a.renderAgentToolFileMedia(c, agentToolMediaArgs{
								p: p, tones: tones, tx: tx,
								serverID: serverID, blockID: blockID, baseDir: projectRoot,
								key: tileKey, label: label, media: media,
							})
							continue
						}
						thumb := a.agentLoadImageThumbForBlock(blockID, src)
						hasThumb := thumb != nil && thumb.ok && thumb.src != nil
						canOpen := m.Path != "" || agentMediaIsHTTPURL(m.URL) || hasThumb
						tile := ui.ButtonBase(c.Key(tileKey)).
							Size(120, 84).Radius(6).Clip().Center().
							Background(tones.CardBg).Border(0.5, ct.Sep).Label(label)
						tile.OnClick(func() {
							if canOpen {
								a.agentPreviewMedia(blockID, projectRoot, m, label)
							} else {
								a.shell().ActionBlockedToast(label, tx.AgentMediaPreviewBlocked())
							}
						})
						tile.Children(func() {
							if hasThumb {
								ui.Image(c, thumb.src).Fill().Fit(ui.Cover)
							} else {
								ui.Column(c).Fill().Center().Padding(6).Gap(3).Children(func() {
									agentVisionIcon.StandardView(c, tones.Secondary)
									ui.Text(c, label).FontSize(10).TextColor(tones.Secondary).MaxWidth(104).SingleLine().Ellipsis("…")
								})
							}
						})
					}
				})
			}
		})
	}

	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: hidden,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Web Search Card ----

const webSearchPreviewMaxUnits = 160

func escapeWebSearchTitleMarkdown(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	for _, r := range s {
		switch r {
		case '\\', '*', '_', '[', ']', '`', '<':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func splitWebSearchOrderedPrefix(s string) (prefix, rest string, ok bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(s) {
		return "", "", false
	}
	if (s[i] == '.' || s[i] == ')') && s[i+1] == ' ' {
		return s[:i+2], s[i+2:], true
	}
	return "", "", false
}

func webSearchURLPrefixEnd(s string) (end int, ok bool) {
	if !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "http://") {
		return 0, false
	}
	end = strings.IndexAny(s, " \t\r\n")
	if end < 0 {
		end = len(s)
	}
	return end, end > len("http://")
}

func formatWebSearchHeaderMarkdown(trimmedLine string) (md string, isHeader bool, isOrdered bool) {
	if ordPrefix, rest, ok := splitWebSearchOrderedPrefix(trimmedLine); ok {
		if urlEnd, okURL := webSearchURLPrefixEnd(rest); okURL {
			return ordPrefix + "<" + rest[:urlEnd] + ">" + rest[urlEnd:], true, true
		}
	}
	if urlEnd, okURL := webSearchURLPrefixEnd(trimmedLine); okURL {
		return "<" + trimmedLine[:urlEnd] + ">" + trimmedLine[urlEnd:], true, false
	}
	sepIdx := strings.LastIndex(trimmedLine, " — https://")
	if httpIdx := strings.LastIndex(trimmedLine, " — http://"); httpIdx > sepIdx {
		sepIdx = httpIdx
	}
	if sepIdx > 0 {
		rawTitle := strings.TrimSpace(trimmedLine[:sepIdx])
		rawURLRest := trimmedLine[sepIdx+len(" — "):]
		if urlEnd, okURL := webSearchURLPrefixEnd(rawURLRest); okURL && rawTitle != "" {
			return "**" + escapeWebSearchTitleMarkdown(rawTitle) + "** — <" + rawURLRest[:urlEnd] + ">" + rawURLRest[urlEnd:], true, false
		}
	}
	return "", false, false
}

func runeDisplayUnits(r rune) int {
	if r >= 0x1100 {
		return 2
	}
	return 1
}

type byteSpan struct {
	start, end int
}
