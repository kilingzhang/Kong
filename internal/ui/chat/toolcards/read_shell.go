package toolcards

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func ReadActionMeta(projectRoot string, item Item, act *agentproto.CommandActionMeta) (rawPath, rel, langName string, lang *editor.Language) {
	fallbackName := ""
	if act != nil {
		rawPath = strings.TrimSpace(act.Path)
		fallbackName = strings.TrimSpace(act.Name)
	}
	rel = kit.FirstNonEmptyString(kit.RelPath(projectRoot, rawPath), fallbackName, firstSingleLine(agentproto.UnwrapShellCommand(item.Command)))
	lang = editor.LanguageFor(kit.RemotePathBase(kit.FirstNonEmptyString(rawPath, rel)))
	if lang != nil {
		langName = lang.Name
	}
	return rawPath, rel, langName, lang
}

// read is the card of a file that was read.
func (c card) read(item Item, act *agentproto.CommandActionMeta) CardPrep {
	path, rel, _, lang := ReadActionMeta(c.ProjectRoot, item, act)
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	shown, numbered := ParseReadLines(kit.SplitLines(item.Output))
	file := c.file(path, 0)
	there := live.Read(file.there)
	if there && numbered && shown[0].HasNum {
		file.target.Line = shown[0].LineNum
	}
	code := make([]string, len(shown))
	for i, line := range shown {
		code[i] = line.Code
	}
	win := ComputeLineWindow(len(shown), 7, 0, 1)
	prep := CardPrep{HasMore: win.HiddenCount > 0 || len(shown) == 0 && CommandClamped(cmd), HiddenLines: win.HiddenCount}
	if there {
		prep.Actions = append(prep.Actions, c.opens(rel, file.target))
	}
	prep.Actions = copies(prep.Actions, c.Tx.AgentCopyOutput(), kit.FirstNonEmptyString(strings.Join(code, "\n"), cmd))
	switch {
	case len(shown) > 0:
		prep.RenderBody = func(full bool) {
			rows := window(win, len(shown), full).rows(len(shown))
			spans := c.colored(lang, rows, func(i int) string { return code[i] }, c.P.Text)
			lines(5, 5, func() {
				drawRows(rows, c.high, 0, func(i int) {
					if i == cut {
						c.moreRow()
						return
					}
					ui.Row().Style(s.Padding(1, inset(full), 1, 8), s.Gap(8), s.Align(s.Start), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
						if numbered {
							c.number(32, shown[i].LineNum)
						}
						ui.Spans(spans[i]).Style(c.code, s.MinWidth(0), s.Grow(1), s.SingleLine(!full))
					})
				})
			})
		}
	case cmd != "":
		prep.RenderBody = func(full bool) { c.promptBody(cmd, full) }
	case there:
		prep.RenderBody = func(full bool) {
			ui.Box().Style(s.Padding(6, inset(full), 6, 8), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
				c.chip(chip{fileRef: file, name: rel, icon: kit.ToolFileIcon(kit.FirstNonEmptyString(path, rel)), high: 22, side: 6, gap: 5, arrow: true})
			})
		}
	}
	return prep
}

// CollectListEntries trims non-empty lines from list_files command output.
func CollectListEntries(output string) []string {
	var entries []string
	for _, line := range kit.SplitLines(output) {
		if line = strings.TrimSpace(line); line != "" {
			entries = append(entries, line)
		}
	}
	return entries
}

// listing is the card of the files in a folder.
func (c card) listing(item Item, act *agentproto.CommandActionMeta) CardPrep {
	folder := ""
	if act != nil {
		folder = strings.TrimSpace(act.Path)
	}
	within := kit.FirstNonEmptyString(kit.RelPath(c.ProjectRoot, folder), ".") + "/"
	entries := CollectListEntries(item.Output)
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	win := ComputeLineWindow(len(entries), 8, 0, 1)
	prep := CardPrep{
		HasMore: win.HiddenCount > 0 || len(entries) == 0 && CommandClamped(cmd), HiddenLines: win.HiddenCount,
		Actions: copies(nil, c.Tx.AgentCopyOutput(), kit.FirstNonEmptyString(strings.Join(entries, "\n"), cmd)),
	}
	switch {
	case len(entries) > 0:
		prep.RenderBody = func(full bool) {
			lines(5, 5, func() {
				drawRows(window(win, len(entries), full).rows(len(entries)), 22, 0, func(i int) {
					if i == cut {
						c.moreRow()
						return
					}
					c.entry(entries[i], folder, within, full)
				})
			})
		}
	case cmd != "":
		prep.RenderBody = func(full bool) { c.promptBody(cmd, full) }
	}
	return prep
}

// entry is a file or folder that was listed in folder. Its name may already begin
// with within, the way there.
func (c card) entry(entry, folder, within string, full bool) {
	file, icon := fileRef{there: live.Just(false)}, kit.AgentFolderIcon
	if !strings.HasSuffix(entry, "/") {
		path := entry
		if folder != "" && !kit.IsAnyOSAbsPath(entry) && !strings.HasPrefix(entry, within) {
			path = kit.JoinRemoteOrLocalPath(folder, entry)
		}
		file, icon = c.file(path, 0), kit.ToolFileIcon(entry)
	}
	c.link(link{fileRef: file, label: entry,
		look: s.Of(s.Height(22), s.Padding(0, inset(full), 0, 8), s.Width(s.Fill), s.Gap(6), s.MinWidth(0)),
		draw: func(func() bool) {
			icon.StandardView(c.Tones.Secondary)
			ui.Text(entry).Style(c.code, s.TextColor(c.P.Text), s.SingleLine(true), s.MinWidth(0))
		}})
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

// command is the card of a command: how it was typed, and below what it prints,
// which goes on while it runs.
func (c card) command(item Item) CardPrep {
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	printed := item.Output != "" && len(kit.SplitLines(item.Output)) > 0
	text := func() string { return kit.FirstNonEmptyString(strings.TrimRight(c.Item().Output, "\r\n"), cmd) }
	tip := c.Tx.AgentCopyOutput()
	if strings.TrimSpace(item.Output) == "" {
		tip = c.Tx.AgentCopyCommand()
	}
	var prep CardPrep
	if cmd != "" {
		prep.RenderHeader = func() {
			c.typed(cmd, FormatShellPromptDir(c.ProjectRoot, item.Cwd), func() { c.copyButton(tip, text) })
			if printed {
				ui.Box().Style(s.Height(.75), s.Width(s.Fill), s.NoShrink(true), s.Background(c.P.Text.Alpha(.085)))
			}
		}
	} else if printed {
		prep.Actions = []CardAction{{Tooltip: tip, Copy: text}}
	}
	if printed {
		prep.ScrollAlways = true
		prep.RenderBody = func(bool) { c.printed(item.failed()) }
	}
	return prep
}

// typed is a command at the prompt of its folder, with a button that shows while
// the pointer is on the card.
func (c card) typed(cmd, folder string, button func()) {
	if folder != "" {
		folder += " "
	}
	touch := kit.UsesTouchControls()
	ui.Row().Style(s.Padding(8, 10, 8, 14), s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
		ui.Spans([]ui.Span{
			{Text: folder + "$ ", Style: s.TextColor(c.P.Text.Alpha(.46))},
			{Text: cmd, Style: s.TextColor(c.P.Text.Alpha(.86))},
		}).Style(c.ctrl.mono(kit.FontLabel), s.Grow(1), s.MinWidth(0))
		ui.Box().Style(s.NoShrink(true), s.Opacity(func() float32 {
			return kit.BoolToFloat(touch || c.over() || c.st.copied.Get())
		})).Children(button)
	})
}

// printedLine is a line of output, or the cut between the first and last ones.
type printedLine struct {
	at   int
	text string
}

func (c card) printed(failed bool) {
	output := ui.NewMemo(live.Of(func() string { return c.Item().Output }))
	shown := func() []printedLine {
		all := kit.SplitLines(output.Get())
		rows := opened(len(all)).rows(len(all))
		out := make([]printedLine, len(rows))
		for i, at := range rows {
			out[i] = printedLine{at: at, text: "…"}
			if at != cut {
				out[i].text = all[at]
			}
		}
		return out
	}
	look, size := c.ctrl.mono(kit.FontLabel), c.ctrl.host.ScaledCardMonoFont(kit.FontLabel)
	ui.Column().Style(s.Padding(10, 14), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		kit.NearRows(shown, func(line printedLine) int { return line.at }, max(15, size*1.4), 2.5, func(at int, line func() printedLine) {
			ui.Text(func() string { return line().text }).Style(look, s.Width(s.Fill), s.MinWidth(0), s.TextColor(func() s.Color {
				switch {
				case at == cut:
					return c.Tones.Tertiary
				case failed && isShellErrorLine(line().text):
					return c.P.Danger
				default:
					return c.P.Text.Alpha(.84)
				}
			}))
		})
	})
}
