package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentsvc"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
)

type agentStickySectionHeaderArgs struct {
	t            *ui.Theme
	p            uiPalette
	tones        agentTones
	ct           agentCardPalette
	tx           locales.Messages
	blockID      string
	sv           *agentSessionView
	projectRoot  string
	itemID       string
	secKeyPrefix string
	secIdx       int
	navEntries   []agentSectionNavEntry
	extraRight   func()
}

func (a *app) renderAgentStickySectionHeader(c *ui.Context, args agentStickySectionHeaderArgs) {
	t, p, tones, ct, tx := args.t, args.p, args.tones, args.ct, args.tx
	blockID, sv, projectRoot, itemID, secKeyPrefix := args.blockID, args.sv, args.projectRoot, args.itemID, args.secKeyPrefix
	secIdx, navEntries, extraRight := args.secIdx, args.navEntries, args.extraRight
	if secIdx < 0 || secIdx >= len(navEntries) {
		return
	}
	ent := navEntries[secIdx]
	services := c.Services()

	stickyCol := ui.Column(c.Key(secKeyPrefix + "-sticky-" + strconv.Itoa(secIdx))).FillWidth().MinWidth(0).Shrink(0).
		Background(ct.StickyBg).Sticky().Top(0).ZIndex(2)
	stickyCol.Children(func() {
		if secIdx > 0 {
			ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
		}
		ui.Row(c.Key(secKeyPrefix+"-hdrrow-"+strconv.Itoa(secIdx))).Height(26).Padding(0, 12, 0, 8).
			Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(func() {
			switch ent.kindTag {
			case "add":
				renderToolCardBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
			case "delete":
				renderToolCardBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
			case "move":
				renderToolCardBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
			}

			monoFont := a.monoFontFamily()
			badgeFont := a.scaledCardMonoFont(10)
			labelFont := a.scaledCardMonoFont(10.5)
			drawFile := func(hovered bool) {
				agentToolFileIcon(ent.rawPath).standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, ent.rel).Font(monoFont).FontSize(labelFont).FontWeight(500).TextColor(p.Text).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if ent.matches > 0 {
					ui.Text(c, strconv.Itoa(ent.matches)).Font(monoFont).FontSize(badgeFont).
						TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if ent.adds > 0 {
					ui.Text(c, "+"+strconv.Itoa(ent.adds)).Font(monoFont).FontSize(badgeFont).
						TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if ent.dels > 0 {
					ui.Text(c, "-"+strconv.Itoa(ent.dels)).Font(monoFont).FontSize(badgeFont).
						TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if hovered {
					externalOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
				}
			}

			if ent.canOpen {
				fBtn := ui.ButtonBase(c.Key(secKeyPrefix+"-fbtn-"+strconv.Itoa(secIdx))).Height(21).Padding(0, 6).Radius(5).
					Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
					Label(ent.rel).Tooltip(tx.FilePreviewOpenSplit())
				if fBtn.Pressed() {
					fBtn.Background(p.Pressed)
				} else if fBtn.Hovered() {
					fBtn.Background(p.Hover)
				} else {
					fBtn.Background(ct.BadgeBg)
				}
				fBtn.Children(func() { drawFile(fBtn.Hovered()) })
				fBtn.OnClick(func() {
					a.openFilePreviewFromBlock(blockID, projectRoot, ent.target)
					services.Invalidate()
				})
			} else {
				ui.Row(c.Key(secKeyPrefix+"-frow-"+strconv.Itoa(secIdx))).Height(21).Padding(0, 6).Radius(5).
					Gap(5).AlignItems(ui.Center).Background(ct.BadgeBg).MinWidth(0).Shrink(1).
					Children(func() { drawFile(false) })
			}

			ui.Box(c).Grow(1)

			if len(navEntries) > 1 {
				navKey := itemID + ":" + secKeyPrefix + ":" + strconv.Itoa(secIdx)
				openPtr := sv.toolNavOpenPtr(navKey)
				countLabel := strconv.Itoa(secIdx+1) + "/" + strconv.Itoa(len(navEntries))
				navBtn := ui.ButtonBase(c.Key(secKeyPrefix+"-nav-"+strconv.Itoa(secIdx))).Height(20).Padding(0, 6).Radius(5).
					Gap(3).AlignItems(ui.Center).Shrink(0).Border(0.5, ct.BadgeBorder).
					Label(tx.AgentToolJumpToFile() + " " + countLabel).Tooltip(tx.AgentToolJumpToFile())
				if navBtn.Pressed() {
					navBtn.Background(p.Pressed)
				} else if navBtn.Hovered() || *openPtr {
					navBtn.Background(p.Hover)
				} else {
					navBtn.Background(ct.BadgeBg)
				}
				navBtn.Children(func() {
					ui.Text(c, countLabel).Font(monoFont).FontSize(badgeFont).
						FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
					agentMoreChevDn.standardView(c, tones.Tertiary).Shrink(0)
				})
				navBtn.OnClick(func() {
					sv.toggleToolNav(navKey)
					services.Invalidate()
				})

				_, _, _, _, selectedColor, _, _, popupColor := settingsSurfacesFor(t)
				phonePopoverOrSheet(c, navKey+"-sheet", navBtn, openPtr, tx.AgentToolJumpToFile(), popupColor, t.Border, nil, func(panel ui.Element, sheet bool) {
					if !sheet {
						panel.Column().Width(272).MaxHeight(240).Margin(4, 0, 0, 0).Padding(5).Gap(2).Radius(9).
							Background(popupColor).Border(1, t.Border).
							Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.22)).
							AttachEdgeMargin(8).
							AttachTo(navBtn, ui.AnchorBottomEnd, ui.AnchorTopEnd).
							Label(tx.AgentToolJumpToFile())
					} else {
						ui.Row(c).FillWidth().Padding(2, 4, 4, 4).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Text(c, tx.AgentToolJumpToFile()).FontSize(14).FontWeight(600).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
					}
					sc := ui.Scroll(c.Key(navKey + "-pop-sc")).FillWidth()
					if sheet {
						sc.Grow(1).MinHeight(0)
					} else {
						sc.MaxHeight(228)
					}
					sc.Children(func() {
						rowGap := float32(2)
						if sheet {
							rowGap = 5
						}
						ui.Column(c).Gap(rowGap).FillWidth().MinWidth(0).Padding(0, 0, func() float32 {
							if sheet {
								return 8
							}
							return 0
						}(), 0).Children(func() {
							for j, opt := range navEntries {
								targetIdx := j
								isCur := j == secIdx
								optBtn := ui.ButtonBase(c.Key(navKey + "-opt-" + strconv.Itoa(j))).FillWidth().
									AlignItems(ui.Center).Justify(ui.Start).
									MinWidth(0).Label(opt.rel).AccessSelected(isCur)
								if sheet {
									optBtn.MinHeight(46).Radius(12).Padding(8, 12).Gap(10).
										Background(p.SurfaceSubtle).Border(0.5, p.Border)
									if isCur {
										optBtn.Background(selectedColor).Border(0.5, p.Accent.Alpha(0.35))
									}
									applyTouchPressScale(c, optBtn, 0.98, a.agentMotionDisabled(c))
								} else {
									optBtn.Height(26).Radius(6).Padding(0, 7).Gap(6)
								}
								if optBtn.Pressed() {
									optBtn.Background(p.Pressed)
								} else if !sheet && (optBtn.Hovered() || isCur) {
									optBtn.Background(selectedColor)
								}
								optBtn.Children(func() {
									agentToolFileIcon(opt.rawPath).standardView(c, tones.Secondary).Shrink(0)
									lblSize := labelFont
									if sheet {
										lblSize = max(float32(13), labelFont)
									}
									lbl := ui.Text(c, opt.rel).Font(monoFont).FontSize(lblSize).TextColor(p.Text).
										SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
									if isCur {
										lbl.FontWeight(600)
									}
									if opt.matches > 0 {
										ui.Text(c, strconv.Itoa(opt.matches)).Font(monoFont).FontSize(badgeFont).
											TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
									}
									if opt.adds > 0 {
										ui.Text(c, "+"+strconv.Itoa(opt.adds)).Font(monoFont).FontSize(badgeFont).
											TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
									}
									if opt.dels > 0 {
										ui.Text(c, "-"+strconv.Itoa(opt.dels)).Font(monoFont).FontSize(badgeFont).
											TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
									}
									if isCur {
										agentCheckIcon.standardView(c, p.Accent).Shrink(0)
									}
								})
								optBtn.OnClick(func() {
									if sheet {
										a.touchHapticSelection(c)
									}
									*openPtr = false
									targetY := sv.getToolSectionOffset(itemID, targetIdx)
									st := sv.toolScrollState(itemID)
									if st.MaxY > 0 && targetY > st.MaxY {
										targetY = st.MaxY
									}
									if a.agentMotionDisabled(c) {
										st.Y = targetY
									} else {
										st.ScrollTo(0, targetY, a.agentScrollGlideAnim())
									}
									services.Invalidate()
								})
							}
						})
					})
				})
			}

			if extraRight != nil {
				extraRight()
			}
		})
		ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
	})
}

func splitShellCommandStages(cmd string) []string {
	var stages []string
	var cur strings.Builder
	var inSingle, inDouble, escaped bool
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			stages = append(stages, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if !inSingle && ch == '\\' {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == ';' || ch == '\n' {
				flush()
				continue
			}
			if (ch == '&' || ch == '|') && i+1 < len(cmd) && cmd[i+1] == ch {
				flush()
				i++
				continue
			}
		}
		cur.WriteByte(ch)
	}
	flush()
	return stages
}

func splitShellWordsFirstPipe(stage string) []string {
	var words []string
	var cur strings.Builder
	hasWord := false
	var inSingle, inDouble, escaped bool
	flushWord := func() {
		if hasWord || cur.Len() > 0 {
			words = append(words, cur.String())
		}
		cur.Reset()
		hasWord = false
	}
	for i := 0; i < len(stage); i++ {
		ch := stage[i]
		if escaped {
			cur.WriteByte(ch)
			hasWord = true
			escaped = false
			continue
		}
		if !inSingle && ch == '\\' {
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			hasWord = true
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			hasWord = true
			continue
		}
		if !inSingle && !inDouble {
			if ch == '|' {
				flushWord()
				return words
			}
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
				flushWord()
				continue
			}
		}
		cur.WriteByte(ch)
		hasWord = true
	}
	flushWord()
	return words
}

func extractSearchFileFromStage(stage string) string {
	words := splitShellWordsFirstPipe(stage)
	i := 0
	for i < len(words) {
		w := strings.TrimLeft(words[i], "(")
		if w == "" || w == "env" || w == "command" || (strings.Contains(w, "=") && !strings.HasPrefix(w, "-")) {
			i++
			continue
		}
		words[i] = w
		break
	}
	if i >= len(words) {
		return ""
	}
	bin := filepath.Base(words[i])
	if bin == "git" && i+1 < len(words) && words[i+1] == "grep" {
		bin = "grep"
		i += 2
	} else if bin == "rg" || bin == "grep" || bin == "egrep" || bin == "fgrep" || bin == "ag" {
		i++
	} else {
		return ""
	}

	sawExplicitPattern := false
	endOfFlags := false
	var pos []string
	for ; i < len(words); i++ {
		w := strings.TrimRight(words[i], ")")
		if !endOfFlags && w == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(w, "--") {
			if strings.HasPrefix(w, "--regexp=") || strings.HasPrefix(w, "--file=") {
				sawExplicitPattern = true
				continue
			}
			if w == "--regexp" || w == "--file" {
				sawExplicitPattern = true
				i++
				continue
			}
			switch w {
			case "--glob", "--iglob", "--type", "--type-not", "--max-count", "--after-context",
				"--before-context", "--context", "--color", "--encoding", "--threads",
				"--replace", "--sort", "--sortr", "--max-depth", "--path-separator":
				i++
			}
			continue
		}
		if !endOfFlags && strings.HasPrefix(w, "-") && len(w) > 1 {
			last := w[len(w)-1]
			if strings.ContainsAny(w[1:], "ef") {
				sawExplicitPattern = true
			}
			switch last {
			case 'e', 'f', 'g', 't', 'T', 'm', 'A', 'B', 'C', 'j', 'M':
				i++
			case 'E':
				if bin == "rg" {
					i++
				}
			}
			continue
		}
		if w != "" {
			pos = append(pos, w)
		}
	}

	paths := pos
	if !sawExplicitPattern {
		if len(pos) < 2 {
			return ""
		}
		paths = pos[1:]
	}
	if len(paths) != 1 {
		return ""
	}
	cand := paths[0]
	if filepath.Ext(cand) == "" || strings.ContainsAny(cand, "*?[]") {
		return ""
	}
	return cand
}

func extractSearchDefaultFiles(cmd string, actions []agentsvc.CommandActionMeta) []string {
	var cmdFiles []string
	for _, st := range splitShellCommandStages(cmd) {
		if f := extractSearchFileFromStage(st); f != "" {
			cmdFiles = append(cmdFiles, f)
		}
	}
	if len(cmdFiles) > 0 {
		return cmdFiles
	}
	var actFiles []string
	for _, act := range actions {
		if act.Kind == "search" {
			if p := strings.TrimSpace(act.Path); p != "" && filepath.Ext(p) != "" {
				actFiles = append(actFiles, p)
			}
		}
	}
	return actFiles
}

// ---- Search Card ----

type agentSearchLine struct {
	file            string
	line            int
	code            string
	raw             string
	isMatch         bool
	isSeparator     bool
	hasExplicitFile bool
}

func parseSearchOutputLine(raw, defaultFile string) agentSearchLine {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "..." || trimmed == "--" {
		return agentSearchLine{raw: raw, isSeparator: true}
	}
	if trimmed == "" {
		return agentSearchLine{raw: raw}
	}
	leftTrimmed := strings.TrimLeft(raw, " \t")
	if c1 := strings.IndexByte(leftTrimmed, ':'); c1 > 0 {
		if num, ok := parsePositiveInt(leftTrimmed[:c1]); ok {
			return agentSearchLine{
				file:    defaultFile,
				line:    num,
				code:    leftTrimmed[c1+1:],
				raw:     raw,
				isMatch: true,
			}
		}
	}
	if c1 := strings.IndexByte(leftTrimmed, ':'); c1 > 0 && c1 < len(leftTrimmed)-2 {
		candPath := leftTrimmed[:c1]
		if !strings.ContainsAny(candPath, " \t\"'`()[]{}") && (strings.Contains(candPath, ".") || strings.Contains(candPath, "/")) {
			rest := leftTrimmed[c1+1:]
			if c2 := strings.IndexByte(rest, ':'); c2 > 0 {
				if num, ok := parsePositiveInt(rest[:c2]); ok {
					return agentSearchLine{
						file:            candPath,
						line:            num,
						code:            rest[c2+1:],
						raw:             raw,
						isMatch:         true,
						hasExplicitFile: true,
					}
				}
			}
		}
	}
	return agentSearchLine{raw: raw}
}

type agentIndexedSearchRow struct {
	idx int
	row agentSearchLine
}

type agentSearchSection struct {
	file      string
	navIdx    int
	matches   int
	firstLine int
	rows      []agentIndexedSearchRow
}

func buildSearchRenderSections(parsed []agentSearchLine, w agentLineWindow) ([]agentSearchSection, int) {
	items := make([]agentIndexedSearchRow, 0, w.headEnd+max(0, len(parsed)-w.tailStart)+1)
	for i := 0; i < w.headEnd && i < len(parsed); i++ {
		items = append(items, agentIndexedSearchRow{idx: i, row: parsed[i]})
	}
	if w.tailStart > w.headEnd || w.hiddenCount > 0 {
		items = append(items, agentIndexedSearchRow{idx: -1, row: agentSearchLine{isSeparator: true}})
	}
	if w.tailStart > w.headEnd {
		for i := w.tailStart; i < len(parsed); i++ {
			items = append(items, agentIndexedSearchRow{idx: i, row: parsed[i]})
		}
	}

	var sections []agentSearchSection
	curNamed := -1
	namedCount := 0

	appendPlain := func(it agentIndexedSearchRow) {
		curNamed = -1
		if len(sections) > 0 && sections[len(sections)-1].file == "" {
			sections[len(sections)-1].rows = append(sections[len(sections)-1].rows, it)
			return
		}
		sections = append(sections, agentSearchSection{
			navIdx: -1,
			rows:   []agentIndexedSearchRow{it},
		})
	}

	for _, it := range items {
		r := it.row
		if it.idx < 0 {
			appendPlain(it)
			continue
		}
		if r.isSeparator {
			if curNamed >= 0 {
				sections[curNamed].rows = append(sections[curNamed].rows, it)
			} else {
				appendPlain(it)
			}
			continue
		}
		if r.isMatch && r.file != "" {
			if curNamed >= 0 && sections[curNamed].file == r.file {
				s := &sections[curNamed]
				s.rows = append(s.rows, it)
				s.matches++
				if s.firstLine == 0 && r.line > 0 {
					s.firstLine = r.line
				}
			} else {
				sections = append(sections, agentSearchSection{
					file:      r.file,
					navIdx:    namedCount,
					matches:   1,
					firstLine: r.line,
					rows:      []agentIndexedSearchRow{it},
				})
				curNamed = len(sections) - 1
				namedCount++
			}
			continue
		}
		appendPlain(it)
	}
	return sections, namedCount
}

func (a *app) prepareAgentSearchCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	blockID string, sv *agentSessionView, projectRoot string, item *agentRenderItem,
	act *agentsvc.CommandActionMeta, showFullBody bool,
) agentToolCardPrep {
	cmd := strings.TrimSpace(agentsvc.UnwrapShellCommand(item.Command))
	rawLines := agentSplitLines(item.Output)
	defaultFiles := extractSearchDefaultFiles(cmd, item.Actions)
	if len(defaultFiles) == 0 && act != nil && strings.TrimSpace(act.Path) != "" {
		if ext := filepath.Ext(strings.TrimSpace(act.Path)); ext != "" {
			defaultFiles = []string{strings.TrimSpace(act.Path)}
		}
	}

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

	win := computeAgentLineWindow(len(parsed), 5, 2, 1)
	cmdClamped := agentCommandClamped(cmd)
	hasMore := win.hiddenCount > 0 || (len(parsed) == 0 && cmdClamped)

	headerTitle := ""
	if act != nil {
		headerTitle = firstNonEmpty(act.Query, agentRelPath(projectRoot, act.Path))
	}
	if headerTitle == "" {
		headerTitle = firstSingleLine(cmd)
	}
	copyPayload := firstNonEmpty(strings.TrimRight(item.Output, "\r\n"), cmd)
	copyTip := tx.AgentCopyOutput()
	if strings.TrimSpace(item.Output) == "" {
		copyTip = tx.AgentCopyCommand()
	}

	edTheme := appEditorTheme(t, p)
	monoFont := a.monoFontFamily()
	codeFont := a.scaledCardMonoFont(11)
	smallFont := a.scaledCardMonoFont(10.5)
	numFont := a.scaledCardMonoFont(10)

	renderCmdBar := func(fullCmd bool, rPad float32) {
		cmdRow := ui.Box(c.Key("srch-cmd-"+item.ID)).Padding(5, rPad, 5, 9).FillWidth().
			Background(ct.SubHeaderBg).MinWidth(0)
		cmdRow.Children(func() {
			rt := ui.RichText(c,
				ui.Span{Text: "$ ", Color: tones.Tertiary, Weight: 600},
				ui.Span{Text: cmd, Color: tones.Secondary},
			).Font(monoFont).FontSize(smallFont).MinWidth(0)
			if !fullCmd && cmdClamped {
				rt.MaxLines(1).Ellipsis("…")
			} else if fullCmd && cmdClamped {
				rt.MaxLines(3).Ellipsis("…")
			}
		})
	}

	if len(parsed) == 0 && cmd == "" {
		return agentToolCardPrep{}
	}

	var fullSections []agentSearchSection
	var navEntries []agentSectionNavEntry
	stickyTop := false
	if showFullBody && len(parsed) > 0 {
		fullWin := computeAgentLineWindow(len(parsed), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		var namedCount int
		fullSections, namedCount = buildSearchRenderSections(parsed, fullWin)
		if namedCount > 0 {
			stickyTop = true
			navEntries = make([]agentSectionNavEntry, 0, namedCount)
			for _, sec := range fullSections {
				if sec.file == "" {
					continue
				}
				rel := firstNonEmpty(agentRelPath(projectRoot, sec.file), sec.file)
				tgt, canOpen := a.agentResolveClickableFile(blockID, projectRoot, sec.file, sec.firstLine)
				navEntries = append(navEntries, agentSectionNavEntry{
					rel:     rel,
					rawPath: sec.file,
					matches: sec.matches,
					target:  tgt,
					canOpen: canOpen,
				})
			}
		}
	}

	var actions []agentToolCardAction
	if !stickyTop {
		if act, ok := agentToolCopyAction("srch-"+item.ID, copyTip, copyPayload); ok {
			actions = append(actions, act)
		}
	}

	renderBody := func(fullView bool) {
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		if len(parsed) == 0 {
			if cmd != "" {
				renderCmdBar(fullView, rPad)
			}
			return
		}

		drawSearchRow := func(row agentSearchLine, keyPrefix string, idx int) {
			if row.isSeparator {
				a.renderToolCardEllipsisRow(c, tones)
				return
			}
			if !row.isMatch {
				ui.Box(c).Padding(1.5, rPad, 1.5, 8).FillWidth().MinWidth(0).Children(func() {
					txt := ui.Text(c, row.raw).Font(monoFont).FontSize(smallFont).TextColor(tones.Secondary).MinWidth(0)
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
			spans, _ := agentTokenizeLine(lang, edTheme, 0, strings.TrimRight(row.code, "\r"), p.Text)
			tgt, canJump := a.agentResolveClickableFile(blockID, projectRoot, row.file, row.line)
			drawMatchContent := func() {
				ui.Box(c).Width(36).Shrink(0).Children(func() {
					ui.Text(c, strconv.Itoa(row.line)).Font(monoFont).FontSize(numFont).
						TextColor(tones.Tertiary).FontFeatures("tnum").TextAlign(ui.End).SingleLine().Unselectable()
				})
				rt := ui.RichText(c, spans...).Font(monoFont).FontSize(codeFont).MinWidth(0).Grow(1)
				if !fullView {
					rt.SingleLine().Ellipsis("…")
				}
			}
			if canJump {
				mBtn := ui.ButtonBase(c.Key(keyPrefix+"-m-"+strconv.Itoa(idx))).Padding(1.5, rPad, 1.5, 8).FillWidth().
					Gap(8).AlignItems(ui.Start).Justify(ui.Start).MinWidth(0).
					Label(firstNonEmpty(row.file, headerTitle) + ":" + strconv.Itoa(row.line)).Tooltip(tx.FilePreviewOpenSplit())
				if mBtn.Pressed() {
					mBtn.Background(p.Pressed)
				} else if mBtn.Hovered() {
					mBtn.Background(p.Hover)
				}
				mBtn.Children(drawMatchContent)
				mBtn.OnClick(func() {
					a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				})
			} else {
				ui.Row(c.Key(keyPrefix+"-mr-"+strconv.Itoa(idx))).Padding(1.5, rPad, 1.5, 8).FillWidth().
					Gap(8).AlignItems(ui.Start).MinWidth(0).Children(drawMatchContent)
			}
		}

		if fullView && len(navEntries) > 0 {
			bodyRoot := ui.Column(c.Key("srch-full-root-" + item.ID)).FillWidth().Gap(0).MinWidth(0)
			secCols := make([]ui.Element, len(navEntries))
			bodyRoot.Children(func() {
				for si, sec := range fullSections {
					if sec.file == "" {
						ui.Column(c.Key("srch-plain-"+item.ID+"-"+strconv.Itoa(si))).Padding(2, 0).FillWidth().MinWidth(0).Children(func() {
							for ri, it := range sec.rows {
								keyIdx := it.idx
								if keyIdx < 0 {
									keyIdx = 100000 + si*100 + ri
								}
								drawSearchRow(it.row, "f", keyIdx)
							}
						})
						continue
					}
					var copyRight func()
					if sec.navIdx == 0 && copyPayload != "" {
						copyRight = func() {
							renderToolCardCopyButton(c, p, tones, sv, "srch-"+item.ID, copyTip, copyPayload)
						}
					}
					secCol := ui.Column(c.Key("srch-sec-" + item.ID + "-" + strconv.Itoa(sec.navIdx))).FillWidth().MinWidth(0).Shrink(0)
					secCol.Children(func() {
						a.renderAgentStickySectionHeader(c, agentStickySectionHeaderArgs{t: t, p: p, tones: tones, ct: ct, tx: tx, blockID: blockID, sv: sv, projectRoot: projectRoot, itemID: item.ID, secKeyPrefix: "srch-" + item.ID, secIdx: sec.navIdx, navEntries: navEntries, extraRight: copyRight})
						ui.Column(c.Key("srch-sec-rows-"+item.ID+"-"+strconv.Itoa(sec.navIdx))).Padding(2, 0, 4, 0).FillWidth().MinWidth(0).Children(func() {
							for ri, it := range sec.rows {
								keyIdx := it.idx
								if keyIdx < 0 {
									keyIdx = 200000 + sec.navIdx*1000 + ri
								}
								drawSearchRow(it.row, "f", keyIdx)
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
			sv.setToolSectionOffsets(item.ID, offsets)
			return
		}

		w := win
		if fullView {
			w = computeAgentLineWindow(len(parsed), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		renderSlice := func(start, end int, keyPrefix string) {
			lastGroupFile := ""
			for i := start; i < end; i++ {
				row := parsed[i]
				if row.isMatch && row.file != "" && row.file != lastGroupFile {
					lastGroupFile = row.file
					rel := firstNonEmpty(agentRelPath(projectRoot, row.file), row.file)
					tgt, canOpen := a.agentResolveClickableFile(blockID, projectRoot, row.file, row.line)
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
								agentToolFileIcon(row.file).standardView(c, tones.Secondary).Shrink(0)
								ui.Text(c, rel).Font(monoFont).FontSize(smallFont).FontWeight(500).TextColor(p.Text).
									SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
								if fBtn.Hovered() {
									externalOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
								}
							})
							fBtn.OnClick(func() {
								a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
								c.Services().Invalidate()
							})
						} else {
							ui.Row(c).Height(21).Padding(0, 6).Radius(5).Gap(5).AlignItems(ui.Center).Background(ct.BadgeBg).MinWidth(0).Children(func() {
								agentToolFileIcon(row.file).standardView(c, tones.Secondary).Shrink(0)
								ui.Text(c, rel).Font(monoFont).FontSize(smallFont).FontWeight(500).TextColor(p.Text).
									SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
							})
						}
					})
				}
				drawSearchRow(row, keyPrefix, i)
			}
		}

		ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
			renderSlice(0, w.headEnd, "h")
			if w.tailStart > w.headEnd {
				a.renderToolCardEllipsisRow(c, tones)
				renderSlice(w.tailStart, len(parsed), "t")
			} else if w.hiddenCount > 0 {
				a.renderToolCardEllipsisRow(c, tones)
			}
		})
	}

	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		stickyTop:   stickyTop,
		actions:     actions,
		renderBody:  renderBody,
	}
}
