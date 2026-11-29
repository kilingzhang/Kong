package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ---- Read File Card ----

type agentReadLine struct {
	lineNum int
	hasNum  bool
	code    string
}

func parseAgentReadLines(rawLines []string) ([]agentReadLine, bool) {
	out := make([]agentReadLine, len(rawLines))
	numberedCount := 0
	nonEmpty := 0
	prevNum := 0
	monotonic := 0
	for i, raw := range rawLines {
		trimmed := strings.TrimLeft(raw, " \t")
		out[i] = agentReadLine{code: raw}
		if trimmed == "" {
			continue
		}
		nonEmpty++
		sepIdx := -1
		sepLen := 1
		for j := 0; j < len(trimmed); j++ {
			b := trimmed[j]
			if b >= '0' && b <= '9' {
				continue
			}
			if b == ':' || b == '\t' {
				sepIdx = j
				sepLen = 1
			} else if strings.HasPrefix(trimmed[j:], "→") {
				sepIdx = j
				sepLen = len("→")
			}
			break
		}
		if sepIdx > 0 {
			if n, ok := kit.ParsePositiveInt(trimmed[:sepIdx]); ok {
				code := trimmed[sepIdx+sepLen:]
				if strings.HasPrefix(code, " ") && (trimmed[sepIdx] == ':' || strings.HasPrefix(trimmed[sepIdx:], "→")) {
					code = code[1:]
				}
				out[i] = agentReadLine{lineNum: n, hasNum: true, code: code}
				numberedCount++
				if n > prevNum {
					monotonic++
				}
				prevNum = n
			}
		}
	}
	useGutter := nonEmpty > 0 && numberedCount >= (nonEmpty+1)/2 && (monotonic >= 2 || (nonEmpty == 1 && numberedCount == 1))
	if !useGutter {
		for i := range out {
			out[i] = agentReadLine{code: rawLines[i]}
		}
	}
	return out, useGutter
}

func agentReadActionMeta(projectRoot string, item *agentRenderItem, act *agentproto.CommandActionMeta) (rawPath, rel, langName string, lang *editor.Language) {
	fallbackName := ""
	if act != nil {
		rawPath = strings.TrimSpace(act.Path)
		fallbackName = strings.TrimSpace(act.Name)
	}
	cmd := ""
	if item != nil {
		cmd = strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	}
	rel = kit.FirstNonEmptyString(kit.RelPath(projectRoot, rawPath), fallbackName, firstSingleLine(cmd))
	lang = editor.LanguageFor(filepath.Base(kit.FirstNonEmptyString(rawPath, rel)))
	if lang != nil {
		langName = lang.Name
	}
	return rawPath, rel, langName, lang
}

func (a *app) prepareAgentReadCard(c *ui.Context, args agentToolCardPrepArgs) agentToolCardPrep {
	t, p, tones, tx, blockID, projectRoot, item, act :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.projectRoot, args.item, args.primaryAct
	rawPath, rel, _, lang := agentReadActionMeta(projectRoot, item, act)
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	rawLines := kit.SplitLines(item.Output)
	parsed, useGutter := parseAgentReadLines(rawLines)

	win := computeAgentLineWindow(len(parsed), 7, 0, 1)
	hasMore := win.hiddenCount > 0 || (len(parsed) == 0 && agentCommandClamped(cmd))

	edTheme := kit.AppEditorTheme(t, p)

	var plainBuf strings.Builder
	for i, pl := range parsed {
		if i > 0 {
			plainBuf.WriteByte('\n')
		}
		plainBuf.WriteString(pl.code)
	}
	copyPayload := kit.FirstNonEmptyString(plainBuf.String(), cmd)
	tgt, canOpen := a.agentResolveClickableFile(blockID, projectRoot, rawPath, 0)
	if canOpen && useGutter && len(parsed) > 0 && parsed[0].hasNum {
		tgt.Line = parsed[0].lineNum
	}

	var actions []agentToolCardAction
	if canOpen {
		actions = append(actions, agentToolCardAction{
			kind:    "open",
			key:     "read-" + item.ID,
			label:   rel,
			tooltip: tx.FilePreviewOpenSplit(),
			onOpen: func() {
				a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
				c.Services().Invalidate()
			},
		})
	}
	if copyAct, ok := agentToolCopyAction("read-"+item.ID, tx.AgentCopyOutput(), copyPayload); ok {
		actions = append(actions, copyAct)
	}

	if len(parsed) == 0 && cmd == "" && !canOpen {
		return agentToolCardPrep{actions: actions}
	}

	renderBody := func(fullView bool) {
		monoFont := a.monoFontFamily()
		codeFont := a.scaledCardMonoFont(11)
		numFont := a.scaledCardMonoFont(10)
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		if len(parsed) == 0 {
			if cmd != "" {
				ui.Box(c).Padding(7, rPad, 7, 9).FillWidth().MinWidth(0).Children(func() {
					rt := ui.RichText(c,
						ui.Span{Text: "$ ", Color: tones.Tertiary, Weight: 600},
						ui.Span{Text: cmd, Color: p.Text.Alpha(0.88)},
					).Font(monoFont).FontSize(codeFont).MinWidth(0)
					if !fullView && agentCommandClamped(cmd) {
						rt.MaxLines(2).Ellipsis("…")
					}
				})
				return
			}
			ui.Box(c).Padding(6, rPad, 6, 8).FillWidth().MinWidth(0).Children(func() {
				fBtn := ui.ButtonBase(c.Key("read-open-fallback-"+item.ID)).Height(22).Padding(0, 6).Radius(5).
					Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
					Label(rel).Tooltip(tx.FilePreviewOpenSplit())
				if fBtn.Pressed() {
					fBtn.Background(p.Pressed)
				} else if fBtn.Hovered() {
					fBtn.Background(p.Hover)
				}
				fBtn.Children(func() {
					agentToolFileIcon(kit.FirstNonEmptyString(rawPath, rel)).StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, rel).Font(monoFont).FontSize(codeFont).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					kit.ExternalOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
				})
				fBtn.OnClick(func() {
					a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				})
			})
			return
		}

		w := win
		if fullView {
			w = computeAgentLineWindow(len(parsed), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}

		var state uint64
		renderRange := func(start, end int) {
			for i := start; i < end; i++ {
				row := parsed[i]
				var spans []ui.Span
				spans, state = kit.TokenizeLine(lang, edTheme, state, row.code, p.Text)
				ui.Row(c).Padding(1, rPad, 1, 8).Gap(8).AlignItems(ui.Start).FillWidth().MinWidth(0).Children(func() {
					if useGutter {
						numStr := ""
						if row.hasNum {
							numStr = strconv.Itoa(row.lineNum)
						}
						ui.Box(c).Width(32).Shrink(0).Children(func() {
							ui.Text(c, numStr).Font(monoFont).FontSize(numFont).TextColor(tones.Tertiary).
								FontFeatures("tnum").TextAlign(ui.End).SingleLine().Unselectable()
						})
					}
					rt := ui.RichText(c, spans...).Font(monoFont).FontSize(codeFont).MinWidth(0).Grow(1)
					if !fullView {
						rt.SingleLine().Ellipsis("…")
					}
				})
			}
		}

		ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
			renderRange(0, w.headEnd)
			if w.tailStart > w.headEnd {
				a.renderToolCardEllipsisRow(c, tones)
				state = 0
				renderRange(w.tailStart, len(parsed))
			} else if w.hiddenCount > 0 {
				a.renderToolCardEllipsisRow(c, tones)
			}
		})
	}

	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- List Files Card ----

func (a *app) prepareAgentListFilesCard(c *ui.Context, args agentToolCardPrepArgs) agentToolCardPrep {
	p, tones, tx, blockID, projectRoot, item, act :=
		args.p, args.tones, args.tx, args.blockID, args.projectRoot, args.item, args.primaryAct
	baseRaw := ""
	if act != nil {
		baseRaw = strings.TrimSpace(act.Path)
	}
	relDir := kit.FirstNonEmptyString(kit.RelPath(projectRoot, baseRaw), ".")
	entries := collectAgentListEntries(item.Output)

	win := computeAgentLineWindow(len(entries), 8, 0, 1)
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	hasMore := win.hiddenCount > 0 || (len(entries) == 0 && agentCommandClamped(cmd))

	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("ls-"+item.ID, tx.AgentCopyOutput(), kit.FirstNonEmptyString(strings.Join(entries, "\n"), cmd)); ok {
		actions = append(actions, copyAct)
	}

	if len(entries) == 0 && cmd == "" {
		return agentToolCardPrep{actions: actions}
	}

	renderBody := func(fullView bool) {
		monoFont := a.monoFontFamily()
		codeFont := a.scaledCardMonoFont(11)
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		if len(entries) == 0 {
			ui.Box(c).Padding(7, rPad, 7, 9).FillWidth().MinWidth(0).Children(func() {
				rt := ui.RichText(c,
					ui.Span{Text: "$ ", Color: tones.Tertiary, Weight: 600},
					ui.Span{Text: cmd, Color: p.Text.Alpha(0.88)},
				).Font(monoFont).FontSize(codeFont).MinWidth(0)
				if !fullView && agentCommandClamped(cmd) {
					rt.MaxLines(2).Ellipsis("…")
				}
			})
			return
		}
		w := win
		if fullView {
			w = computeAgentLineWindow(len(entries), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		renderEntry := func(idx int, entry string) {
			isDir := strings.HasSuffix(entry, "/")
			candPath := entry
			if baseRaw != "" && !filepath.IsAbs(entry) && !strings.HasPrefix(entry, relDir+"/") {
				candPath = filepath.Join(baseRaw, strings.TrimSuffix(entry, "/"))
			}
			tgt, canOpen := a.agentResolveClickableFile(blockID, projectRoot, strings.TrimSuffix(candPath, "/"), 0)
			if isDir {
				canOpen = false
			}
			ic := agentToolFileIcon(entry)
			if isDir {
				ic = agentFolderIcon
			}
			draw := func() {
				ic.StandardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, entry).Font(monoFont).FontSize(codeFont).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			}
			if canOpen {
				btn := ui.ButtonBase(c.Key("ls-item-"+item.ID+"-"+strconv.Itoa(idx))).Height(22).Padding(0, rPad, 0, 8).FillWidth().
					Gap(6).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Label(entry).Tooltip(tx.FilePreviewOpenSplit())
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if btn.Hovered() {
					btn.Background(p.Hover)
				}
				btn.Children(draw)
				btn.OnClick(func() {
					a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				})
			} else {
				ui.Row(c).Height(22).Padding(0, rPad, 0, 8).Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(draw)
			}
		}

		ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
			for i := 0; i < w.headEnd; i++ {
				renderEntry(i, entries[i])
			}
			if w.tailStart > w.headEnd {
				a.renderToolCardEllipsisRow(c, tones)
				for i := w.tailStart; i < len(entries); i++ {
					renderEntry(i, entries[i])
				}
			} else if w.hiddenCount > 0 {
				a.renderToolCardEllipsisRow(c, tones)
			}
		})
	}

	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Shell Command Card ----

func isShellErrorLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(trimmed, "FAIL") ||
		strings.HasPrefix(lower, "error:") ||
		strings.HasPrefix(lower, "fatal:") ||
		strings.HasPrefix(lower, "panic:")
}

func formatAgentShellPromptDir(projectRoot, itemCwd string) string {
	dir := strings.TrimSpace(itemCwd)
	if dir == "" {
		dir = strings.TrimSpace(projectRoot)
	}
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		home = filepath.Clean(home)
		if dir == home {
			return "~"
		}
		if strings.HasPrefix(dir, home+string(filepath.Separator)) {
			dir = "~" + dir[len(home):]
		}
	}
	dir = filepath.ToSlash(dir)
	if utf8.RuneCountInString(dir) > 32 {
		parts := strings.Split(strings.TrimPrefix(dir, "~/"), "/")
		if len(parts) >= 2 {
			base := parts[len(parts)-1]
			if strings.HasPrefix(dir, "~/") {
				return "~/…/" + base
			}
			return "…/" + base
		}
	}
	return dir
}

func (a *app) prepareAgentShellCard(c *ui.Context, args agentToolCardPrepArgs) agentToolCardPrep {
	p, tones, tx, sv, projectRoot, item, failed, cardHovered :=
		args.p, args.tones, args.tx, args.sv, args.projectRoot, args.item, args.failed, args.cardHovered
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	lines := kit.SplitLines(item.Output)
	promptDir := formatAgentShellPromptDir(projectRoot, item.Cwd)

	copyKey := "sh-" + item.ID
	copyPayload := kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), cmd)
	copyTip := tx.AgentCopyOutput()
	if strings.TrimSpace(item.Output) == "" {
		copyTip = tx.AgentCopyCommand()
	}

	var fallbackActions []agentToolCardAction
	if cmd == "" {
		if copyAct, ok := agentToolCopyAction(copyKey, copyTip, copyPayload); ok {
			fallbackActions = append(fallbackActions, copyAct)
		}
	}

	if len(lines) == 0 && cmd == "" {
		return agentToolCardPrep{actions: fallbackActions}
	}

	monoFont := a.monoFontFamily()
	codeFont := a.scaledCardMonoFont(12)
	shellSep := p.Text.Alpha(0.085)

	var renderHeader func()
	if cmd != "" {
		renderHeader = func() {
			prefix := "$ "
			if promptDir != "" {
				prefix = promptDir + " $ "
			}
			hdr := ui.Row(c.Key("sh-cmd-"+item.ID)).Padding(8, 10, 8, 14).FillWidth().
				MinWidth(0).Gap(8).AlignItems(ui.Center)
			hdr.Children(func() {
				ui.RichText(c,
					ui.Span{Text: prefix, Color: p.Text.Alpha(0.46)},
					ui.Span{Text: cmd, Color: p.Text.Alpha(0.86)},
				).Font(monoFont).FontSize(codeFont).Grow(1).Shrink(1).MinWidth(0)

				if strings.TrimSpace(copyPayload) != "" {
					copied := agentToolCopyActive(c, sv, copyKey)
					copyWrap := ui.Box(c.Key("sh-copy-wrap-" + item.ID)).Shrink(0)
					if kit.UsesTouchControls(c) || cardHovered || hdr.Hovered() || copyWrap.Hovered() || copied {
						copyWrap.Opacity(1)
					} else {
						copyWrap.Opacity(0)
					}
					copyWrap.Children(func() {
						renderToolCardCopyButton(c, p, tones, sv, copyKey, copyTip, copyPayload)
					})
				}
			})
			if len(lines) > 0 {
				ui.Box(c).Height(0.75).FillWidth().Background(shellSep)
			}
		}
	}

	var renderBody func(bool)
	if len(lines) > 0 {
		renderBody = func(_ bool) {
			w := computeAgentLineWindow(len(lines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			renderSlice := func(start, end int) {
				for i := start; i < end; i++ {
					line := lines[i]
					col := p.Text.Alpha(0.84)
					if failed && isShellErrorLine(line) {
						col = p.Danger
					}
					ui.Text(c, line).Font(monoFont).FontSize(codeFont).TextColor(col).FillWidth().MinWidth(0)
				}
			}
			ui.Column(c).Padding(10, 14, 10, 14).Gap(2.5).FillWidth().MinWidth(0).Children(func() {
				renderSlice(0, w.headEnd)
				if w.tailStart > w.headEnd {
					ui.Text(c, "…").Font(monoFont).FontSize(codeFont).TextColor(tones.Tertiary).SingleLine()
					renderSlice(w.tailStart, len(lines))
				}
			})
		}
	}

	return agentToolCardPrep{
		scrollAlways: len(lines) > 0,
		actions:      fallbackActions,
		renderHeader: renderHeader,
		renderBody:   renderBody,
	}
}

// ---- File Change / Diff Card ----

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
