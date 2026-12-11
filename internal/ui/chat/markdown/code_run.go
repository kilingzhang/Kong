package markdown

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	md "github.com/egoist/mygo/ui/markdown"
)

var codeBlockRunIconSVG = ui.MustParseSVG([]byte(
	`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
		`<path d="M4.75 3.15c0-.58.64-.93 1.13-.62l6.85 4.35a.73.73 0 0 1 0 1.24l-6.85 4.35c-.49.31-1.13-.04-1.13-.62V3.15Z"/>` +
		`</svg>`,
))

// IsRunnableShellLanguage reports whether lang names a shell dialect whose
// code blocks can be staged in the workspace terminal.
func IsRunnableShellLanguage(lang string) bool {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "bash", "sh", "zsh", "shell", "console", "fish", "ksh", "dash":
		return true
	default:
		return false
	}
}

// ExtractShellCodeBlockCommand extracts a terminal-ready command from a shell
// code block without a trailing newline so staging it never auto-executes.
func ExtractShellCodeBlockCommand(lang, code string) (string, bool) {
	if !IsRunnableShellLanguage(lang) {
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

// ConfigureCodeBlock installs a custom renderer that adds a terminal Run button
// on shell code blocks inside opts.
func (ctl *Controller) ConfigureCodeBlock(opts *md.Options, sourceBlockID string) {
	if opts == nil {
		return
	}
	opts.CodeBlock = func(mc *ui.Context, b *md.CodeBlockView) {
		ctl.renderCodeBlock(mc, opts, sourceBlockID, b)
	}
}

// ConfigureStaticCodeBlock installs a width-bounded renderer for code blocks
// that must not offer terminal actions, such as the code in a user's message.
func (ctl *Controller) ConfigureStaticCodeBlock(opts *md.Options) {
	if opts == nil {
		return
	}
	opts.CodeBlock = func(mc *ui.Context, b *md.CodeBlockView) {
		ctl.renderStaticCodeBlock(mc, opts, b)
	}
}

func resolveMarkdownCodeBlockTheme(c *ui.Context, custom *md.Theme) (fontSize float32, text, muted, bg, border ui.Color, radius, pad float32) {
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
	def := md.DefaultTheme(c.Theme())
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

func (ctl *Controller) cachedShellCodeBlockCommand(lang, code string) (string, bool) {
	if ctl == nil {
		return ExtractShellCodeBlockCommand(lang, code)
	}
	const prime64 = uint64(1099511628211)
	h := uint64(14695981039346656037)
	for i := 0; i < len(code); i++ {
		h ^= uint64(code[i])
		h *= prime64
	}
	k := shellCmdCacheKey{lang: lang, len: len(code), hash: h}
	if ctl.shellCmdMemo != nil {
		if entry, ok := ctl.shellCmdMemo[k]; ok && entry.code == code {
			return entry.cmd, entry.ok
		}
	} else {
		ctl.shellCmdMemo = make(map[shellCmdCacheKey]shellCmdCacheVal, 32)
	}
	cmd, ok := ExtractShellCodeBlockCommand(lang, code)
	if len(ctl.shellCmdMemo) >= 256 {
		clear(ctl.shellCmdMemo)
	}
	ctl.shellCmdMemo[k] = shellCmdCacheVal{code: code, cmd: cmd, ok: ok}
	return cmd, ok
}

func (ctl *Controller) renderCodeBlock(c *ui.Context, opts *md.Options, sourceBlockID string, b *md.CodeBlockView) {
	if b == nil {
		return
	}
	if !IsRunnableShellLanguage(b.Language) {
		ctl.renderStaticCodeBlock(c, opts, b)
		return
	}
	cmd, ok := ctl.cachedShellCodeBlockCommand(b.Language, b.Code())
	if !b.Open && !ok {
		ctl.renderStaticCodeBlock(c, opts, b)
		return
	}

	fontSize, text, muted, bg, border, radius, pad := resolveMarkdownCodeBlockTheme(c, codeBlockTheme(opts))
	em := func(v float32) float32 { return v * fontSize }
	box := codeBlockBox(c, b, bg, border, radius)
	box.Children(func() {
		head := codeBlockHeader(c, fontSize, pad)
		head.Children(func() {
			ui.Text(c, b.Language).FontSize(em(0.8)).TextColor(muted).Unselectable()
			ui.Spacer(c)
			ctl.renderCodeBlockRunButton(c, b, sourceBlockID, cmd, fontSize, text, muted)
			b.CopyButton(c)
		})
		codeBlockBody(c, b)
	})
}

func (ctl *Controller) renderStaticCodeBlock(c *ui.Context, opts *md.Options, b *md.CodeBlockView) {
	if b == nil {
		return
	}
	fontSize, _, muted, bg, border, radius, pad := resolveMarkdownCodeBlockTheme(c, codeBlockTheme(opts))
	em := func(v float32) float32 { return v * fontSize }
	box := codeBlockBox(c, b, bg, border, radius)
	box.Children(func() {
		head := codeBlockHeader(c, fontSize, pad)
		head.Children(func() {
			ui.Text(c, b.Language).FontSize(em(0.8)).TextColor(muted).Unselectable()
			ui.Spacer(c)
			b.CopyButton(c)
		})
		codeBlockBody(c, b)
	})
}

func codeBlockTheme(opts *md.Options) *md.Theme {
	if opts == nil {
		return nil
	}
	return opts.Theme
}

// codeBlockBox keeps a horizontally scrolling code block inside the transcript
// column. Without an explicit zero minimum, the scroller's content width
// becomes the box's minimum width on desktop and paints past the window.
func codeBlockBox(c *ui.Context, b *md.CodeBlockView, bg, border ui.Color, radius float32) ui.Element {
	box := ui.Column(c).Direction(ui.LeftToRight).
		Background(bg).Border(1, border).Radius(radius).
		FillWidth().MinWidth(0).Shrink(1).AlignSelf(ui.Stretch).Clip()
	label := "Code"
	if b != nil && b.Language != "" {
		label = "Code, " + b.Language
	}
	box.Role(ui.RoleGroup).Label(label)
	return box
}

func codeBlockHeader(c *ui.Context, fontSize, pad float32) ui.Element {
	em := func(v float32) float32 { return v * fontSize }
	return ui.Row(c).MinWidth(0).Shrink(1).AlignItems(ui.Center).Gap(em(0.18)).
		Padding(em(0.35), em(0.4), 0, em(pad))
}

func codeBlockBody(c *ui.Context, b *md.CodeBlockView) ui.Element {
	return b.Body(c).MinWidth(0).Shrink(1)
}

func (ctl *Controller) renderCodeBlockRunButton(
	c *ui.Context,
	b *md.CodeBlockView,
	sourceBlockID, cmd string,
	fontSize float32,
	text, muted ui.Color,
) ui.Element {
	tx := ctl.host.Messages(c)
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
		ctl.host.StageCommandInWorkspaceTerminal(sourceBlockID, cmd)
		services.Invalidate()
	})
	return btn
}
