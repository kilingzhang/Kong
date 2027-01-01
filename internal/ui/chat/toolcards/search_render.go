package toolcards

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// searchCard is what a search found, and with which command.
type searchCard struct {
	card
	parsed []searchLine
	win    LineWindow
	cmd    string
	// about names the search where a match does not say its file.
	about string
	theme *editor.Theme
}

func (c card) search(item Item, act *agentproto.CommandActionMeta) CardPrep {
	cmd := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	files := extractSearchDefaultFiles(cmd, item.Actions)
	if path := strings.TrimSpace(act.Path); len(files) == 0 && kit.RemotePathExt(path) != "" {
		files = []string{path}
	}
	d := searchCard{card: c, cmd: cmd, theme: c.editorTheme(), parsed: parseSearchOutputLines(kit.SplitLines(item.Output), files),
		about: kit.FirstNonEmptyString(act.Query, kit.RelPath(c.ProjectRoot, act.Path), firstSingleLine(cmd))}
	if len(d.parsed) == 0 && cmd == "" {
		return CardPrep{}
	}
	d.win = ComputeLineWindow(len(d.parsed), 5, 2, 1)
	text, tip := kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), cmd), c.Tx.AgentCopyOutput()
	if strings.TrimSpace(item.Output) == "" {
		tip = c.Tx.AgentCopyCommand()
	}
	parts, named := buildSearchRenderSections(d.parsed, opened(len(d.parsed)))
	return CardPrep{
		HasMore: d.win.HiddenCount > 0 || len(d.parsed) == 0 && CommandClamped(cmd), HiddenLines: d.win.HiddenCount,
		Sections: named > 0,
		Actions:  copies(nil, tip, text),
		RenderBody: func(full bool) {
			switch {
			case len(d.parsed) == 0:
				d.onlyCommand(full)
			case full && named > 0:
				d.files(parts, func() { c.copyButton(tip, func() string { return text }) })
			case full:
				lines(5, 5, func() {
					drawRows(opened(len(d.parsed)).rows(len(d.parsed)), c.high, 0, func(i int) { d.found(i, true) })
				})
			default:
				lines(5, 5, d.short)
			}
		},
	}
}

// onlyCommand is the command of a search that found nothing.
func (d searchCard) onlyCommand(full bool) {
	ui.Box().Style(s.Padding(5, inset(full), 5, 9), s.Width(s.Fill), s.MinWidth(0), s.Background(d.ct.SubHeaderBg)).Children(func() {
		line := d.prompt(d.cmd, d.Tones.Secondary)
		switch {
		case !CommandClamped(d.cmd):
		case full:
			line.Style(s.MaxLines(3))
		default:
			line.Style(s.MaxLines(1))
		}
	})
}

// files has the matches below the file they are in.
func (d searchCard) files(parts []searchSection, copyButton func()) {
	var all []section
	for _, part := range parts {
		if part.file != "" {
			all = append(all, section{fileRef: d.file(part.file, part.firstLine), path: part.file,
				rel: kit.FirstNonEmptyString(kit.RelPath(d.ProjectRoot, part.file), part.file), counts: counts{matches: part.matches}})
		}
	}
	under := newSections(d.card, d.key, all, copyButton)
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		for _, part := range parts {
			rows := make([]int, len(part.rows))
			for i, row := range part.rows {
				rows[i] = i
				if row.idx < 0 {
					rows[i] = cut
				}
			}
			draw := func() {
				drawRows(rows, d.high, 0, func(i int) {
					if i != cut {
						i = part.rows[i].idx
					}
					d.found(i, true)
				})
			}
			if part.file == "" {
				lines(2, 2, draw)
				continue
			}
			under.draw(part.navIdx, func() { lines(2, 4, draw) })
		}
	})
}

// short has the first and last matches, with the name of a file above its own.
func (d searchCard) short() {
	file := ""
	for _, i := range d.win.rows(len(d.parsed)) {
		if i == cut {
			file = ""
		} else if row := d.parsed[i]; row.isMatch && row.file != "" && row.file != file {
			file = row.file
			ui.Row().Style(s.Padding(4, inset(false), 2, 8), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
				d.chip(chip{fileRef: d.file(file, row.line), name: kit.FirstNonEmptyString(kit.RelPath(d.ProjectRoot, file), file),
					icon: kit.ToolFileIcon(file), high: 21, side: 6, gap: 5, ground: d.ct.BadgeBg})
			})
		}
		d.found(i, false)
	}
}

// found is line i of the output: a match, which opens its place in the file, or
// what was printed between them.
func (d searchCard) found(i int, full bool) {
	if i == cut || d.parsed[i].isSeparator {
		d.moreRow()
		return
	}
	row, look := d.parsed[i], s.Of(s.Padding(1.5, inset(full), 1.5, 8), s.Width(s.Fill), s.MinWidth(0))
	if !row.isMatch {
		ui.Box().Style(look).Children(func() {
			ui.Text(row.raw).Style(d.code, s.TextColor(d.Tones.Secondary), s.MinWidth(0), s.SingleLine(!full))
		})
		return
	}
	var lang *editor.Language
	if row.file != "" {
		lang = editor.LanguageFor(kit.RemotePathBase(row.file))
	}
	spans, _ := kit.TokenizeLine(lang, d.theme, 0, strings.TrimRight(row.code, "\r"), d.P.Text)
	d.link(link{fileRef: d.file(row.file, row.line), label: kit.FirstNonEmptyString(row.file, d.about) + ":" + strconv.Itoa(row.line),
		look: s.Of(look, s.Gap(8), s.Align(s.Start)),
		draw: func(func() bool) {
			d.number(36, row.line)
			ui.Spans(spans).Style(d.code, s.MinWidth(0), s.Grow(1), s.SingleLine(!full))
		}})
}
