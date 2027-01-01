package markdown

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	md "github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/kit"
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
	opts.CodeBlock = func(b *md.CodeBlockView) {
		if !IsRunnableShellLanguage(b.Language) {
			renderCodeBlock(opts.Theme, b, nil)
			return
		}
		renderCodeBlock(opts.Theme, b, func(look codeBlockLook) { ctl.renderRunButton(b, sourceBlockID, look) })
	}
}

// ConfigureStaticCodeBlock installs a width-bounded renderer for code blocks
// that must not offer terminal actions, such as the code in a user's message.
func (ctl *Controller) ConfigureStaticCodeBlock(opts *md.Options) {
	if opts == nil {
		return
	}
	opts.CodeBlock = func(b *md.CodeBlockView) { renderCodeBlock(opts.Theme, b, nil) }
}

// codeBlockLook is what a code block takes from the theme of its text.
type codeBlockLook struct {
	fontSize, radius, pad   float32
	text, muted, bg, border s.Color
}

func (l codeBlockLook) em(v float32) float32 { return v * l.fontSize }

// codeBlockLookOf reads the look from custom, and what it leaves open from the
// window's theme.
func codeBlockLookOf(custom *md.Theme) codeBlockLook {
	def := md.DefaultTheme(kit.Theme())
	if custom == nil {
		custom = def
	}
	num := func(own, other float32) float32 {
		if own != 0 {
			return own
		}
		return other
	}
	col := func(own, other s.Color) s.Color {
		if own != (s.Color{}) {
			return own
		}
		return other
	}
	return codeBlockLook{
		fontSize: num(custom.FontSize, def.FontSize),
		radius:   num(custom.CodeBlockRadius, def.CodeBlockRadius),
		pad:      num(custom.CodeBlockPadding, def.CodeBlockPadding),
		text:     col(custom.Text, def.Text),
		muted:    col(custom.Muted, def.Muted),
		bg:       col(custom.CodeBlockBackground, def.CodeBlockBackground),
		border:   col(custom.CodeBlockBorder, def.CodeBlockBorder),
	}
}

// renderCodeBlock makes b with its language, run if there is one, and a copy
// button above its code.
func renderCodeBlock(theme *md.Theme, b *md.CodeBlockView, run func(codeBlockLook)) {
	look := codeBlockLookOf(theme)
	label := "Code"
	if b.Language != "" {
		label = "Code, " + b.Language
	}
	// A code block scrolls sideways within the transcript's column. Without an
	// explicit zero minimum the width of its code becomes the box's least width
	// on desktop, and it paints past the window.
	ui.Column().Direction(ui.LeftToRight).Role(ui.RoleGroup).Label(label).
		Style(s.Background(look.bg), s.BorderWidth(1), s.BorderColor(look.border), s.Radius(look.radius), s.Width(s.Fill), s.MinWidth(0), s.Shrink(1), s.AlignSelf(s.Stretch), s.Overflow(s.Clip)).
		Children(func() {
			ui.Row().Style(s.MinWidth(0), s.Shrink(1), s.Align(s.Center), s.Gap(look.em(0.18)), s.Padding(look.em(0.35), look.em(0.4), 0, look.em(look.pad))).Children(func() {
				ui.Text(b.Language).Style(s.FontSize(look.em(0.8)), s.TextColor(look.muted)).Unselectable()
				ui.Spacer()
				if run != nil {
					run(look)
				}
				b.CopyButton()
			})
			b.Body().Style(s.MinWidth(0), s.Shrink(1))
		})
}

// renderRunButton makes the button that puts the command of b in a terminal: it
// waits for a block being written to close, and shows only where b says one.
func (ctl *Controller) renderRunButton(b *md.CodeBlockView, sourceBlockID string, look codeBlockLook) {
	command := ui.NewMemo(func() string {
		if b.Open() {
			return ""
		}
		cmd, _ := ExtractShellCodeBlockCommand(b.Language, b.Code())
		return cmd
	})
	tx := ctl.host.Tx()
	ui.Show(func() bool { return b.Open() || command.Get() != "" }, func() {
		ui.ButtonBase().Label(tx.CodeBlockRunInTerminal()).Tooltip(tx.CodeBlockRunInTerminal()).
			Disabled(func() bool { return command.Get() == "" }).
			Style(s.Padding(look.em(0.2), look.em(0.45)), s.Radius(5), s.Gap(look.em(0.3)), s.TextColor(look.muted),
				s.Hover(s.Background(look.text.Alpha(0.08)), s.TextColor(look.text.Alpha(0.88))),
				s.Pressed(s.Background(look.text.Alpha(0.13)), s.TextColor(look.text)),
				s.Disabled(s.Background(s.Transparent), s.TextColor(look.muted))).
			OnClick(func() { ctl.host.StageCommandInWorkspaceTerminal(sourceBlockID, command.Peek()) }).
			Children(func() {
				ui.Icon(codeBlockRunIconSVG).Style(s.Width(look.em(0.95)), s.Height(look.em(0.95)))
				ui.Text(tx.CodeBlockRun()).Style(s.FontSize(look.em(0.8))).Unselectable()
			})
	})
}
