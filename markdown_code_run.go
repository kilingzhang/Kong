package main

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/kit"
)

var codeBlockRunIconSVG = ui.MustParseSVG([]byte(
	`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
		`<path d="M4.75 3.15c0-.58.64-.93 1.13-.62l6.85 4.35a.73.73 0 0 1 0 1.24l-6.85 4.35c-.49.31-1.13-.04-1.13-.62V3.15Z"/>` +
		`</svg>`,
))

func isRunnableShellLanguage(lang string) bool {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "bash", "sh", "zsh", "shell", "console", "fish", "ksh", "dash":
		return true
	default:
		return false
	}
}

// extractShellCodeBlockCommand extracts a terminal-ready command from a shell
// code block without a trailing newline so staging it never auto-executes.
func extractShellCodeBlockCommand(lang, code string) (string, bool) {
	if !isRunnableShellLanguage(lang) {
		return "", false
	}
	normalized := strings.ReplaceAll(code, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

	if strings.EqualFold(strings.TrimSpace(lang), "console") {
		if cmd, usedPrompts := extractConsolePromptCommands(lines); usedPrompts {
			cmd = strings.TrimRight(cmd, "\r\n")
			return cmd, strings.TrimSpace(cmd) != ""
		}
	}

	var kept []string
	var topLevelIndices []int
	prevCont := false
	inSingle := false
	inDouble := false
	heredocDelim := ""
	heredocStripTabs := false

	for _, line := range lines {
		if heredocDelim != "" {
			kept = append(kept, line)
			candidate := line
			if heredocStripTabs {
				candidate = strings.TrimLeft(candidate, "\t")
			}
			if candidate == heredocDelim {
				heredocDelim = ""
				heredocStripTabs = false
			}
			continue
		}

		topLevel := !prevCont && !inSingle && !inDouble
		if topLevel {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			topLevelIndices = append(topLevelIndices, len(kept))
		}

		kept = append(kept, line)
		if topLevel {
			if delim, stripTabs := detectShellHeredoc(line); delim != "" {
				heredocDelim = delim
				heredocStripTabs = stripTabs
				prevCont = false
				continue
			}
		}
		inSingle, inDouble, prevCont = advanceShellLexState(line, inSingle, inDouble)
	}

	if len(kept) == 0 {
		return "", false
	}

	if len(topLevelIndices) > 0 {
		allDollarPrompt := true
		for _, idx := range topLevelIndices {
			trimmedLeft := strings.TrimLeft(kept[idx], " \t")
			if !strings.HasPrefix(trimmedLeft, "$ ") {
				allDollarPrompt = false
				break
			}
		}
		if allDollarPrompt {
			for _, idx := range topLevelIndices {
				trimmedLeft := strings.TrimLeft(kept[idx], " \t")
				kept[idx] = strings.TrimPrefix(trimmedLeft, "$ ")
			}
		}
	}

	out := strings.TrimRight(strings.Join(kept, "\n"), "\r\n")
	if strings.TrimSpace(out) == "" {
		return "", false
	}
	return out, true
}

func extractConsolePromptCommands(lines []string) (string, bool) {
	hasPrompt := false
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "$ ") || strings.HasPrefix(trimmed, "% ") {
			hasPrompt = true
			break
		}
	}
	if !hasPrompt {
		return "", false
	}
	var out []string
	continuing := false
	for _, line := range lines {
		if continuing {
			out = append(out, line)
			_, _, continuing = advanceShellLexState(line, false, false)
			continue
		}
		trimmed := strings.TrimLeft(line, " \t")
		var cmdLine string
		switch {
		case strings.HasPrefix(trimmed, "$ "):
			cmdLine = strings.TrimPrefix(trimmed, "$ ")
		case strings.HasPrefix(trimmed, "% "):
			cmdLine = strings.TrimPrefix(trimmed, "% ")
		default:
			continue
		}
		if strings.TrimSpace(cmdLine) == "" || strings.HasPrefix(strings.TrimSpace(cmdLine), "#") {
			continue
		}
		out = append(out, cmdLine)
		_, _, continuing = advanceShellLexState(cmdLine, false, false)
	}
	return strings.Join(out, "\n"), true
}

func advanceShellLexState(line string, inSingle, inDouble bool) (nextSingle, nextDouble, trailingBackslash bool) {
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			switch ch {
			case '\\':
				escaped = true
			case '"':
				inDouble = false
			}
			continue
		}
		switch ch {
		case '\\':
			escaped = true
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '#':
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
				return inSingle, inDouble, false
			}
		}
	}
	return inSingle, inDouble, escaped && !inSingle
}

func detectShellHeredoc(line string) (delim string, stripTabs bool) {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			switch ch {
			case '\\':
				escaped = true
			case '"':
				inDouble = false
			}
			continue
		}
		switch ch {
		case '\\':
			escaped = true
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '#':
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
				return "", false
			}
		case '<':
			if i+1 >= len(line) || line[i+1] != '<' {
				continue
			}
			if i+2 < len(line) && line[i+2] == '<' {
				// Here-string <<<, not a multi-line heredoc.
				i += 2
				continue
			}
			j := i + 2
			if j < len(line) && line[j] == '-' {
				stripTabs = true
				j++
			}
			for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
				j++
			}
			if j >= len(line) {
				return "", false
			}
			if line[j] == '\'' || line[j] == '"' {
				quote := line[j]
				end := strings.IndexByte(line[j+1:], quote)
				if end > 0 {
					return line[j+1 : j+1+end], stripTabs
				}
				return "", false
			}
			if line[j] == '\\' {
				j++
			}
			start := j
			for j < len(line) {
				b := line[j]
				if b == ' ' || b == '\t' || b == ';' || b == '&' || b == '|' || b == '>' || b == '<' || b == ')' {
					break
				}
				j++
			}
			if j > start {
				return line[start:j], stripTabs
			}
		}
	}
	return "", false
}

func (a *app) configureMarkdownCodeBlock(opts *markdown.Options, sourceBlockID string) {
	if opts == nil {
		return
	}
	opts.CodeBlock = func(mc *ui.Context, b *markdown.CodeBlockView) {
		a.renderMarkdownCodeBlock(mc, opts, sourceBlockID, b)
	}
}

func resolveMarkdownCodeBlockTheme(c *ui.Context, custom *markdown.Theme) (fontSize float32, text, muted, bg, border ui.Color, radius, pad float32) {
	if custom != nil &&
		custom.FontSize != 0 &&
		custom.Text != (ui.Color{}) &&
		custom.Muted != (ui.Color{}) &&
		custom.CodeBlockBackground != (ui.Color{}) &&
		custom.CodeBlockBorder != (ui.Color{}) &&
		custom.CodeBlockRadius != 0 &&
		custom.CodeBlockPadding != 0 {
		return custom.FontSize, custom.Text, custom.Muted, custom.CodeBlockBackground, custom.CodeBlockBorder, custom.CodeBlockRadius, custom.CodeBlockPadding
	}
	def := markdown.DefaultTheme(c.Theme())
	fontSize = def.FontSize
	text = def.Text
	muted = def.Muted
	bg = def.CodeBlockBackground
	border = def.CodeBlockBorder
	radius = def.CodeBlockRadius
	pad = def.CodeBlockPadding
	if custom == nil {
		return
	}
	if custom.FontSize != 0 {
		fontSize = custom.FontSize
	}
	if custom.Text != (ui.Color{}) {
		text = custom.Text
	}
	if custom.Muted != (ui.Color{}) {
		muted = custom.Muted
	}
	if custom.CodeBlockBackground != (ui.Color{}) {
		bg = custom.CodeBlockBackground
	}
	if custom.CodeBlockBorder != (ui.Color{}) {
		border = custom.CodeBlockBorder
	}
	if custom.CodeBlockRadius != 0 {
		radius = custom.CodeBlockRadius
	}
	if custom.CodeBlockPadding != 0 {
		pad = custom.CodeBlockPadding
	}
	return
}

func (a *app) renderMarkdownCodeBlock(c *ui.Context, opts *markdown.Options, sourceBlockID string, b *markdown.CodeBlockView) {
	if b == nil || !isRunnableShellLanguage(b.Language) {
		markdown.DefaultCodeBlock(c, b)
		return
	}
	cmd, ok := extractShellCodeBlockCommand(b.Language, b.Code())
	if !b.Open && !ok {
		markdown.DefaultCodeBlock(c, b)
		return
	}

	var customTheme *markdown.Theme
	if opts != nil {
		customTheme = opts.Theme
	}
	fontSize, text, muted, bg, border, radius, pad := resolveMarkdownCodeBlockTheme(c, customTheme)
	em := func(v float32) float32 { return v * fontSize }

	codeLabel := "Code"
	if b.Language != "" {
		codeLabel = "Code, " + b.Language
	}
	box := ui.Column(c).Direction(ui.LeftToRight).
		Background(bg).Border(1, border).Radius(radius).
		FillWidth().AlignSelf(ui.Stretch).Clip()
	box.Role(ui.RoleGroup).Label(codeLabel)
	box.Children(func() {
		head := ui.Row(c).AlignItems(ui.Center).Gap(em(0.18)).
			Padding(em(0.35), em(0.4), 0, em(pad))
		head.Children(func() {
			ui.Text(c, b.Language).FontSize(em(0.8)).TextColor(muted).Unselectable()
			ui.Spacer(c)
			a.renderCodeBlockRunButton(c, b, sourceBlockID, cmd, fontSize, text, muted)
			b.CopyButton(c)
		})
		b.Body(c)
	})
}

func (a *app) renderCodeBlockRunButton(
	c *ui.Context,
	b *markdown.CodeBlockView,
	sourceBlockID, cmd string,
	fontSize float32,
	text, muted ui.Color,
) ui.Element {
	tx := a.tx(c)
	services := c.Services()
	em := func(v float32) float32 { return v * fontSize }
	disabled := b.Open || strings.TrimSpace(cmd) == ""
	tip := tx.CodeBlockRunInTerminal()
	btn := ui.ButtonBase(c.Key("md-code-run-"+strconv.FormatInt(int64(b.Index), 10))).
		Padding(em(0.2), em(0.45)).
		Radius(5).
		Gap(em(0.3)).
		Label(tip).
		Tooltip(tip).
		Disabled(disabled)

	fg := muted
	if !disabled {
		if btn.Pressed() {
			btn.Background(text.Alpha(0.13))
			fg = text
		} else if btn.Hovered() {
			btn.Background(text.Alpha(0.08))
			fg = text.Alpha(0.88)
		}
	}
	btn.Children(func() {
		size := em(0.95)
		ui.Icon(c, codeBlockRunIconSVG).Size(size, size).TextColor(fg)
		ui.Text(c, tx.CodeBlockRun()).FontSize(em(0.8)).TextColor(fg).Unselectable()
	})
	btn.OnClick(func() {
		if cmd == "" {
			return
		}
		a.stageCommandInWorkspaceTerminal(sourceBlockID, cmd)
		services.Invalidate()
	})
	return btn
}

// stageCommandInWorkspaceTerminal reuses an open terminal split pane belonging
// to the active session/window (or opens a new terminal split pane if none is
// open), focuses the terminal, and fills rawCommand without pressing Enter.
func (a *app) stageCommandInWorkspaceTerminal(sourceBlockID, rawCommand string) string {
	cmd := strings.TrimRight(rawCommand, "\r\n")
	if strings.TrimSpace(cmd) == "" {
		return ""
	}

	wl := a.ensureLayout()
	win := wl.windowContainingBlock(sourceBlockID)
	if win == nil {
		win = wl.activeWindow()
	}
	if win == nil {
		return ""
	}
	wl.ActiveWindowID = win.ID

	sourceBlk := wl.Blocks[sourceBlockID]
	var chatBlk *UIBlock
	if sourceBlk != nil && sourceBlk.Kind == blockKindAgentChat {
		chatBlk = sourceBlk
	} else {
		chatBlk = a.primaryChatBlockInWindow(win)
	}

	var parentSessionID string
	if chatBlk != nil && chatBlk.SessionID != "" {
		if sess, ok := a.agentFindSession(chatBlk.SessionID); ok && sess.IsHiddenChild() {
			parentSessionID = a.agentRootCompanionParentID(sess.ID)
		}
	}

	singleChat := a.countPrimaryChatBlocksInWindow(win) <= 1
	canReuse := func(candidate *UIBlock) bool {
		if candidate == nil || candidate.Kind != blockKindTerminal {
			return false
		}
		if chatBlk != nil {
			if owned, _ := a.blockBelongsToChatSlot(win, candidate, chatBlk, chatBlk.SessionID, singleChat); owned {
				return true
			}
			if parentSessionID != "" && firstNonEmptyString(candidate.OwnerSessionID, candidate.AgentSessionID) == parentSessionID {
				return true
			}
			return false
		}
		if sourceBlk != nil {
			return a.blockWorkspaceServerID(candidate) == a.blockWorkspaceServerID(sourceBlk)
		}
		return true
	}

	var tiled *WindowLayer
	for _, l := range win.Layers {
		if l != nil && l.Kind == layerKindTiled {
			tiled = l
			break
		}
	}
	var tiledIDs []string
	if tiled != nil {
		collectLeafBlockIDs(tiled.Layout, &tiledIDs)
	}

	var termBlk *UIBlock
	if focused := wl.Blocks[win.FocusedBlockID]; canReuse(focused) {
		for _, l := range win.Layers {
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			if slices.Contains(ids, focused.ID) {
				l.Minimized = false
				termBlk = focused
				break
			}
		}
	}
	if termBlk == nil {
		for _, id := range tiledIDs {
			if cand := wl.Blocks[id]; canReuse(cand) {
				termBlk = cand
				break
			}
		}
	}
	if termBlk == nil {
		for _, l := range win.Layers {
			if l == nil || l.Kind != layerKindFloating {
				continue
			}
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			for _, id := range ids {
				if cand := wl.Blocks[id]; canReuse(cand) {
					l.Minimized = false
					termBlk = cand
					break
				}
			}
			if termBlk != nil {
				break
			}
		}
	}

	if termBlk == nil {
		anchorID := sourceBlockID
		if anchorID == "" || !slices.Contains(tiledIDs, anchorID) {
			if chatBlk != nil && slices.Contains(tiledIDs, chatBlk.ID) {
				anchorID = chatBlk.ID
			} else if slices.Contains(tiledIDs, win.FocusedBlockID) {
				anchorID = win.FocusedBlockID
			} else if len(tiledIDs) > 0 {
				anchorID = tiledIDs[len(tiledIDs)-1]
			}
		}
		if anchorID == "" {
			return ""
		}
		direction := "horizontal"
		if len(tiledIDs) >= 2 && tiled.Layout != nil && tiled.Layout.Direction == "horizontal" {
			direction = "vertical"
		}
		newID := wl.splitBlockWithPercent(anchorID, direction, blockKindTerminal, kit.GoldenSplitPct)
		if newID == "" {
			return ""
		}
		termBlk = wl.Blocks[newID]
		if termBlk == nil {
			return ""
		}
		anchorBlk := wl.Blocks[anchorID]
		if chatBlk != nil {
			anchorBlk = chatBlk
		}
		a.initTerminalBlockDefaults(termBlk, anchorBlk)
	}

	win.FocusedBlockID = termBlk.ID
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != termBlk.ID {
		win.ZoomedBlockID = ""
	}
	v := a.ensureTerminalViewStruct(termBlk.ID)
	v.unreadBell = false
	v.pendingFocus = true

	now := time.Now()
	if v.staging.lastStagedCmd == cmd && now.Sub(v.staging.lastStagedAt) < 350*time.Millisecond {
		a.recordWorkspaceNav()
		a.invalidateAllWindows()
		return termBlk.ID
	}
	v.staging.lastStagedCmd = cmd
	v.staging.lastStagedAt = now

	if v.hasInfo && v.info.Exited {
		if v.term != nil {
			v.staging.pendingStale = terminalCurrentText(v.term)
		}
		v.staging.pendingInput = cmd
		v.staging.pendingSubmit = false
		v.staging.surfaceSized = false
		a.recordWorkspaceNav()
		a.restartTerminalBlock(termBlk.ID)
		return termBlk.ID
	}

	if v.term != nil && v.staging.surfaceSized && v.staging.pendingInput == "" {
		v.term.Paste(cmd)
	} else {
		v.staging.pendingInput = cmd
		v.staging.pendingSubmit = false
	}
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
	return termBlk.ID
}
