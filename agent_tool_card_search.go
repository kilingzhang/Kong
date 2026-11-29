package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
)

type agentStickySectionHeaderArgs struct {
	t            *ui.Theme
	p            kit.Palette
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
	p, tones, ct, tx := args.p, args.tones, args.ct, args.tx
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
				kit.RenderToolCardBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
			case "delete":
				kit.RenderToolCardBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
			case "move":
				kit.RenderToolCardBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
			}

			monoFont := a.monoFontFamily()
			badgeFont := a.scaledCardMonoFont(10)
			labelFont := a.scaledCardMonoFont(10.5)
			drawFile := func(hovered bool) {
				agentToolFileIcon(ent.rawPath).StandardView(c, tones.Secondary).Shrink(0)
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
					kit.ExternalOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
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
					a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, ent.target)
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
				a.renderAgentSectionNavControl(c, args, navKey, sv.toolNavOpenPtr(navKey))
			}

			if extraRight != nil {
				extraRight()
			}
		})
		ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
	})
}

func (a *app) renderAgentSectionNavControl(c *ui.Context, args agentStickySectionHeaderArgs, navKey string, openPtr *bool) {
	t, p, tones, ct, tx := args.t, args.p, args.tones, args.ct, args.tx
	sv, itemID, secIdx, navEntries := args.sv, args.itemID, args.secIdx, args.navEntries
	services := c.Services()
	monoFont := a.monoFontFamily()
	badgeFont := a.scaledCardMonoFont(10)
	labelFont := a.scaledCardMonoFont(10.5)

	countLabel := strconv.Itoa(secIdx+1) + "/" + strconv.Itoa(len(navEntries))
	navBtn := ui.ButtonBase(c.Key(args.secKeyPrefix+"-nav-"+strconv.Itoa(secIdx))).Height(20).Padding(0, 6).Radius(5).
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
		agentMoreChevDn.StandardView(c, tones.Tertiary).Shrink(0)
	})
	navBtn.OnClick(func() {
		sv.toggleToolNav(navKey)
		services.Invalidate()
	})

	_, _, _, _, selectedColor, _, _, popupColor := kit.SettingsSurfacesFor(t)
	kit.PhonePopoverOrSheet(c, navBtn, kit.PhonePopoverSheetOpts{Key: navKey + "-sheet", Open: openPtr, Title: tx.AgentToolJumpToFile(), SheetBg: popupColor, BorderCol: t.Border}, func(panel ui.Element, sheet bool) {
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
						kit.ApplyTouchPressScale(c, optBtn, 0.98, a.agentMotionDisabled(c))
					} else {
						optBtn.Height(26).Radius(6).Padding(0, 7).Gap(6)
					}
					if optBtn.Pressed() {
						optBtn.Background(p.Pressed)
					} else if !sheet && (optBtn.Hovered() || isCur) {
						optBtn.Background(selectedColor)
					}
					optBtn.Children(func() {
						agentToolFileIcon(opt.rawPath).StandardView(c, tones.Secondary).Shrink(0)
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
							agentCheckIcon.StandardView(c, p.Accent).Shrink(0)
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

func extractSearchDefaultFiles(cmd string, actions []agentproto.CommandActionMeta) []string {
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
		if num, ok := kit.ParsePositiveInt(leftTrimmed[:c1]); ok {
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
				if num, ok := kit.ParsePositiveInt(rest[:c2]); ok {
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

func (a *app) prepareAgentSearchCard(c *ui.Context, args agentToolCardPrepArgs) agentToolCardPrep {
	t, p, tones, ct, tx, blockID, sv, projectRoot, item, act, showFullBody :=
		args.t, args.p, args.tones, args.ct, args.tx, args.blockID, args.sv, args.projectRoot, args.item, args.primaryAct, args.showFullBody
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	rawLines := kit.SplitLines(item.Output)
	defaultFiles := extractSearchDefaultFiles(cmd, item.Actions)
	if len(defaultFiles) == 0 && act != nil && strings.TrimSpace(act.Path) != "" {
		if ext := filepath.Ext(strings.TrimSpace(act.Path)); ext != "" {
			defaultFiles = []string{strings.TrimSpace(act.Path)}
		}
	}

	parsed := parseAgentSearchOutputLines(rawLines, defaultFiles)
	win := computeAgentLineWindow(len(parsed), 5, 2, 1)
	cmdClamped := agentCommandClamped(cmd)
	hasMore := win.hiddenCount > 0 || (len(parsed) == 0 && cmdClamped)
	if len(parsed) == 0 && cmd == "" {
		return agentToolCardPrep{}
	}

	headerTitle := ""
	if act != nil {
		headerTitle = kit.FirstNonEmptyString(act.Query, kit.RelPath(projectRoot, act.Path))
	}
	if headerTitle == "" {
		headerTitle = firstSingleLine(cmd)
	}
	copyPayload := kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), cmd)
	copyTip := tx.AgentCopyOutput()
	if strings.TrimSpace(item.Output) == "" {
		copyTip = tx.AgentCopyCommand()
	}

	var fullSections []agentSearchSection
	var navEntries []agentSectionNavEntry
	stickyTop := false
	if showFullBody && len(parsed) > 0 {
		fullSections, navEntries = a.buildAgentSearchSectionsAndNav(blockID, projectRoot, parsed)
		stickyTop = len(navEntries) > 0
	}

	var actions []agentToolCardAction
	if !stickyTop {
		if copyAct, ok := agentToolCopyAction("srch-"+item.ID, copyTip, copyPayload); ok {
			actions = append(actions, copyAct)
		}
	}

	rc := agentSearchRenderCtx{
		t: t, p: p, tones: tones, ct: ct, tx: tx, edTheme: kit.AppEditorTheme(t, p),
		blockID: blockID, sv: sv, projectRoot: projectRoot, item: item,
		parsed: parsed, fullSections: fullSections, navEntries: navEntries,
		cmd: cmd, headerTitle: headerTitle, copyPayload: copyPayload, copyTip: copyTip, win: win,
		monoFont: a.monoFontFamily(), codeFont: a.scaledCardMonoFont(11),
		smallFont: a.scaledCardMonoFont(10.5), numFont: a.scaledCardMonoFont(10), cmdClamped: cmdClamped,
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		stickyTop:   stickyTop,
		actions:     actions,
		renderBody:  func(fullView bool) { a.renderAgentSearchBody(c, rc, fullView) },
	}
}
