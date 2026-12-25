package toolcards

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// ReadLine is one parsed source line from a file-read command output.
type ReadLine struct {
	LineNum int
	HasNum  bool
	Code    string
}

// ParseReadLines parses numbered or plain file-read output lines and reports whether
// a line-number gutter should be drawn.
func ParseReadLines(rawLines []string) ([]ReadLine, bool) {
	out := make([]ReadLine, len(rawLines))
	numberedCount := 0
	nonEmpty := 0
	prevNum := 0
	monotonic := 0
	for i, raw := range rawLines {
		trimmed := strings.TrimLeft(raw, " \t")
		out[i] = ReadLine{Code: raw}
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
				out[i] = ReadLine{LineNum: n, HasNum: true, Code: code}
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
			out[i] = ReadLine{Code: rawLines[i]}
		}
	}
	return out, useGutter
}

// ReadActionMeta extracts the path, display relative path, and detected language for a read step.
func ReadActionMeta(projectRoot string, item *Item, act *agentproto.CommandActionMeta) (rawPath, rel, langName string, lang *editor.Language) {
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
	lang = editor.LanguageFor(kit.RemotePathBase(kit.FirstNonEmptyString(rawPath, rel)))
	if lang != nil {
		langName = lang.Name
	}
	return rawPath, rel, langName, lang
}

func (ctrl *Controller) prepareReadCard(c *ui.Context, args cardPrepArgs) CardPrep {
	t, p, tones, tx, blockID, sv, projectRoot, item, act :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.sv, args.projectRoot, args.item, args.primaryAct
	itemKey := cardItemKey(item)
	rawPath, rel, _, lang := ctrl.ReadActionMetaMemo(projectRoot, item, act)
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	edTheme := kit.AppEditorTheme(t, p)
	model := ctrl.prepareReadModelMemo(itemKey, item, cmd, lang, edTheme, p.Text)
	parsed, useGutter, copyPayload := model.parsed, model.useGutter, model.copyPayload

	win := ComputeLineWindow(len(parsed), 7, 0, 1)
	hasMore := win.HiddenCount > 0 || (len(parsed) == 0 && CommandClamped(cmd))

	tgt, canOpen := ctrl.resolveClickableFile(blockID, projectRoot, rawPath, 0)
	if canOpen && useGutter && len(parsed) > 0 && parsed[0].HasNum {
		tgt.Line = parsed[0].LineNum
	}

	var actions []CardAction
	if canOpen {
		actions = append(actions, CardAction{
			Kind:    "open",
			Key:     "read-" + item.ID,
			Label:   rel,
			Tooltip: tx.FilePreviewOpenSplit(),
			OnOpen: func() {
				ctrl.host.OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
				c.Services().Invalidate()
			},
		})
	}
	if copyAct, ok := ToolCopyAction("read-"+item.ID, tx.AgentCopyOutput(), copyPayload); ok {
		actions = append(actions, copyAct)
	}

	if len(parsed) == 0 && cmd == "" && !canOpen {
		return CardPrep{Actions: actions}
	}

	renderBody := func(fullView bool) {
		monoFont := ctrl.host.MonoFontFamily()
		codeFont := ctrl.host.ScaledCardMonoFont(kit.FontCaption)
		numFont := ctrl.host.ScaledCardMonoFont(kit.FontMicro)
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		if len(parsed) == 0 {
			if cmd != "" {
				ui.Box(c).Padding(7, rPad, 7, 9).FillWidth().MinWidth(0).Children(func() {
					rt := ui.RichText(c,
						ui.Span{Text: "$ ", Color: tones.Tertiary, Weight: kit.WeightStrong},
						ui.Span{Text: cmd, Color: p.Text.Alpha(0.88)},
					).Font(monoFont).FontSize(codeFont).MinWidth(0)
					if !fullView && CommandClamped(cmd) {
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
					kit.ToolFileIcon(kit.FirstNonEmptyString(rawPath, rel)).StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, rel).Font(monoFont).FontSize(codeFont).FontWeight(kit.WeightMedium).TextColor(p.Text).
						SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					kit.ExternalOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
				})
				fBtn.OnClick(func() {
					ctrl.host.OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				})
			})
			return
		}

		w := win
		if fullView {
			w = ComputeLineWindow(len(parsed), FullMaxHeadLines, FullMaxTailLines, 0)
		}

		renderReadRow := func(i int, spans []ui.Span) {
			row := parsed[i]
			ui.Row(c).Padding(1, rPad, 1, 8).Gap(8).AlignItems(ui.Start).FillWidth().MinWidth(0).Children(func() {
				if useGutter {
					numStr := ""
					if row.HasNum {
						numStr = strconv.Itoa(row.LineNum)
					}
					ui.Box(c).Width(32).Shrink(0).Children(func() {
						ui.Text(c, numStr).Font(monoFont).FontSize(numFont).TextColor(tones.Tertiary).
							FontFeatures("tnum").TextAlign(ui.End).SingleLine().Unselectable()
					})
				}
				if lang == nil {
					txt := ui.Text(c, row.Code).Font(monoFont).FontSize(codeFont).TextColor(p.Text).MinWidth(0).Grow(1)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
					return
				}
				rt := ui.RichText(c, spans...).Font(monoFont).FontSize(codeFont).MinWidth(0).Grow(1)
				if !fullView {
					rt.SingleLine().Ellipsis("…")
				}
			})
		}
		estRowH := func(i int) float32 {
			return max(float32(16), codeFont*1.45+2) * float32(1+len(parsed[i].Code)/52)
		}
		ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
			if fullView && w.HeadEnd > toolVirtualMinRowCount && sv != nil {
				renderVirtualToolRows(c, toolChunkOpts{
					sv: sv, scroll: itemKey, chunk: "rd-h-" + itemKey, viewH: ScrollMaxHeight, gap: 0, total: w.HeadEnd,
					estRowH: estRowH,
					render: func(i int) {
						var sp []ui.Span
						if i < len(model.headSpans) {
							sp = model.headSpans[i]
						}
						renderReadRow(i, sp)
					},
				})
			} else {
				for i := 0; i < w.HeadEnd; i++ {
					var sp []ui.Span
					if i < len(model.headSpans) {
						sp = model.headSpans[i]
					}
					renderReadRow(i, sp)
				}
			}
			if w.TailStart > w.HeadEnd {
				ctrl.renderToolCardEllipsisRow(c, tones)
				for i := w.TailStart; i < len(parsed); i++ {
					var sp []ui.Span
					if idx := i - model.tailStart; idx >= 0 && idx < len(model.tailSpans) {
						sp = model.tailSpans[idx]
					}
					renderReadRow(i, sp)
				}
			} else if w.HiddenCount > 0 {
				ctrl.renderToolCardEllipsisRow(c, tones)
			}
		})
	}

	return CardPrep{
		HasMore:     hasMore,
		HiddenLines: win.HiddenCount,
		Actions:     actions,
		RenderBody:  renderBody,
	}
}

func (ctrl *Controller) prepareListFilesCard(c *ui.Context, args cardPrepArgs) CardPrep {
	p, tones, tx, blockID, sv, projectRoot, item, act :=
		args.p, args.tones, args.tx, args.blockID, args.sv, args.projectRoot, args.item, args.primaryAct
	itemKey := cardItemKey(item)
	baseRaw := ""
	if act != nil {
		baseRaw = strings.TrimSpace(act.Path)
	}
	relDir := kit.FirstNonEmptyString(kit.RelPath(projectRoot, baseRaw), ".")
	entries := ctrl.collectListEntriesMemo(itemKey, item.Output)

	win := ComputeLineWindow(len(entries), 8, 0, 1)
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	hasMore := win.HiddenCount > 0 || (len(entries) == 0 && CommandClamped(cmd))

	var actions []CardAction
	if copyAct, ok := ToolCopyAction("ls-"+item.ID, tx.AgentCopyOutput(), kit.FirstNonEmptyString(strings.Join(entries, "\n"), cmd)); ok {
		actions = append(actions, copyAct)
	}

	if len(entries) == 0 && cmd == "" {
		return CardPrep{Actions: actions}
	}

	renderBody := func(fullView bool) {
		monoFont := ctrl.host.MonoFontFamily()
		codeFont := ctrl.host.ScaledCardMonoFont(kit.FontCaption)
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		if len(entries) == 0 {
			ui.Box(c).Padding(7, rPad, 7, 9).FillWidth().MinWidth(0).Children(func() {
				rt := ui.RichText(c,
					ui.Span{Text: "$ ", Color: tones.Tertiary, Weight: kit.WeightStrong},
					ui.Span{Text: cmd, Color: p.Text.Alpha(0.88)},
				).Font(monoFont).FontSize(codeFont).MinWidth(0)
				if !fullView && CommandClamped(cmd) {
					rt.MaxLines(2).Ellipsis("…")
				}
			})
			return
		}
		w := win
		if fullView {
			w = ComputeLineWindow(len(entries), FullMaxHeadLines, FullMaxTailLines, 0)
		}
		renderEntry := func(idx int, entry string) {
			isDir := strings.HasSuffix(entry, "/")
			candPath := entry
			if baseRaw != "" && !kit.IsAnyOSAbsPath(entry) && !strings.HasPrefix(entry, relDir+"/") {
				candPath = kit.JoinRemoteOrLocalPath(baseRaw, strings.TrimSuffix(entry, "/"))
			}
			tgt, canOpen := ctrl.resolveClickableFile(blockID, projectRoot, strings.TrimSuffix(candPath, "/"), 0)
			if isDir {
				canOpen = false
			}
			ic := kit.ToolFileIcon(entry)
			if isDir {
				ic = kit.AgentFolderIcon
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
					ctrl.host.OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				})
			} else {
				ui.Row(c).Height(22).Padding(0, rPad, 0, 8).Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(draw)
			}
		}

		ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
			first, last := 0, w.HeadEnd
			var topH, botH float32
			if fullView && w.HeadEnd > toolVirtualMinRowCount && sv != nil {
				scrollY := float32(0)
				if st := sv.PeekToolScrollState(itemKey); st != nil {
					scrollY = st.Y
				}
				var active bool
				first, last, topH, botH, active = kit.VirtualRowRange(scrollY, ScrollMaxHeight, 5, 22, 0, w.HeadEnd, 240)
				if active && topH > 0 {
					ui.Box(c.Key("ls-top-" + itemKey)).FillWidth().Height(topH).Shrink(0)
				}
			}
			for i := first; i < last; i++ {
				renderEntry(i, entries[i])
			}
			if botH > 0 {
				ui.Box(c.Key("ls-bot-" + itemKey)).FillWidth().Height(botH).Shrink(0)
			}
			if w.TailStart > w.HeadEnd {
				ctrl.renderToolCardEllipsisRow(c, tones)
				for i := w.TailStart; i < len(entries); i++ {
					renderEntry(i, entries[i])
				}
			} else if w.HiddenCount > 0 {
				ctrl.renderToolCardEllipsisRow(c, tones)
			}
		})
	}

	return CardPrep{
		HasMore:     hasMore,
		HiddenLines: win.HiddenCount,
		Actions:     actions,
		RenderBody:  renderBody,
	}
}

func isShellErrorLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(trimmed, "FAIL") ||
		strings.HasPrefix(lower, "error:") ||
		strings.HasPrefix(lower, "fatal:") ||
		strings.HasPrefix(lower, "panic:")
}

var cachedUserHomeDir = sync.OnceValue(func() string {
	h, _ := os.UserHomeDir()
	return h
})

// FormatShellPromptDir abbreviates a working directory for shell command card prompts.
func FormatShellPromptDir(projectRoot, itemCwd string) string {
	dir := strings.TrimSpace(itemCwd)
	if dir == "" {
		dir = strings.TrimSpace(projectRoot)
	}
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	if home := cachedUserHomeDir(); home != "" {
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

func (ctrl *Controller) prepareShellCard(c *ui.Context, args cardPrepArgs) CardPrep {
	p, tones, tx, sv, projectRoot, item, failed, cardHovered :=
		args.p, args.tones, args.tx, args.sv, args.projectRoot, args.item, args.failed, args.cardHovered
	itemKey := cardItemKey(item)
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	lines := ctrl.splitLinesMemo("sh", itemKey, item.Output)
	promptDir := FormatShellPromptDir(projectRoot, item.Cwd)

	copyKey := "sh-" + item.ID
	copyPayload := kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), cmd)
	copyTip := tx.AgentCopyOutput()
	if strings.TrimSpace(item.Output) == "" {
		copyTip = tx.AgentCopyCommand()
	}

	var fallbackActions []CardAction
	if cmd == "" {
		if copyAct, ok := ToolCopyAction(copyKey, copyTip, copyPayload); ok {
			fallbackActions = append(fallbackActions, copyAct)
		}
	}

	if len(lines) == 0 && cmd == "" {
		return CardPrep{Actions: fallbackActions}
	}

	monoFont := ctrl.host.MonoFontFamily()
	codeFont := ctrl.host.ScaledCardMonoFont(kit.FontLabel)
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
					copied := toolCopyActive(c, sv, copyKey)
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
			w := ComputeLineWindow(len(lines), FullMaxHeadLines, FullMaxTailLines, 0)
			renderShellLine := func(i int) {
				line := lines[i]
				col := p.Text.Alpha(0.84)
				if failed && isShellErrorLine(line) {
					col = p.Danger
				}
				ui.Text(c, line).Font(monoFont).FontSize(codeFont).TextColor(col).FillWidth().MinWidth(0)
			}
			estShellRowH := func(i int) float32 {
				return max(float32(15), codeFont*1.4) * float32(1+len(lines[i])/52)
			}
			ui.Column(c).Padding(10, 14, 10, 14).Gap(2.5).FillWidth().MinWidth(0).Children(func() {
				if w.HeadEnd > toolVirtualMinRowCount && sv != nil {
					renderVirtualToolRows(c, toolChunkOpts{
						sv: sv, scroll: itemKey, chunk: "sh-h-" + itemKey, viewH: 208, gap: 2.5, total: w.HeadEnd,
						estRowH: estShellRowH, render: renderShellLine,
					})
				} else {
					for i := 0; i < w.HeadEnd; i++ {
						renderShellLine(i)
					}
				}
				if w.TailStart > w.HeadEnd {
					ui.Text(c, "…").Font(monoFont).FontSize(codeFont).TextColor(tones.Tertiary).SingleLine()
					for i := w.TailStart; i < len(lines); i++ {
						renderShellLine(i)
					}
				}
			})
		}
	}

	return CardPrep{
		ScrollAlways: len(lines) > 0,
		Actions:      fallbackActions,
		RenderHeader: renderHeader,
		RenderBody:   renderBody,
	}
}
