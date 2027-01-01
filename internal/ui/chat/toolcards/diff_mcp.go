package toolcards

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// shortDiff is how many lines of a change a card shows before it is opened.
const shortDiff = 8

// changedFile is a file that was changed, with the lines that were.
type changedFile struct {
	section
	rows []kit.DiffRow
	// numbered says that the lines are known by their numbers.
	numbered bool
	lang     *editor.Language
}

// changedFiles reads the changes of a step, and tells them as one text.
func changedFiles(changes []agentproto.FileChangeMeta, projectRoot string) (files []changedFile, diff string) {
	var parts []string
	for _, ch := range changes {
		path := kit.FirstNonEmptyString(ch.Path, ch.MovePath)
		rows, hunks, adds, dels := kit.ParseFileChangeDiffRows(ch)
		if ch.Additions == 0 && ch.Deletions == 0 {
			ch.Additions, ch.Deletions = adds, dels
		}
		if len(rows) > 0 {
			raw := make([]string, len(rows))
			for i, row := range rows {
				raw[i] = row.Raw
			}
			parts = append(parts, strings.Join(raw, "\n"))
		} else if text := strings.TrimSpace(ch.Diff); text != "" {
			parts = append(parts, text)
		}
		change := ""
		switch {
		case ch.Kind == "add" || ch.Kind == "delete":
			change = ch.Kind
		case ch.MovePath != "":
			change = "move"
		}
		target, ok := kit.MakeFileChangePreviewTarget(ch, projectRoot)
		files = append(files, changedFile{
			section: section{fileRef: fileRef{target, live.Just(ok)}, path: path, rel: kit.FirstNonEmptyString(kit.RelPath(projectRoot, path), path),
				counts: counts{adds: ch.Additions, dels: ch.Deletions}, change: change},
			rows: rows, numbered: hunks, lang: editor.LanguageFor(kit.RemotePathBase(path)),
		})
	}
	return files, strings.Join(parts, "\n")
}

// changesCard is the lines that were changed in one file or several.
type changesCard struct {
	card
	files []changedFile
	diff  string
	theme *editor.Theme
}

func (c card) changes(item Item) CardPrep {
	d := changesCard{card: c, theme: c.editorTheme()}
	d.files, d.diff = changedFiles(item.Changes, c.ProjectRoot)
	total := 0
	for _, file := range d.files {
		total += len(file.rows)
	}
	prep := CardPrep{HasMore: total > shortDiff+2, Sections: len(d.files) > 1}
	if prep.HasMore {
		prep.HiddenLines = total - shortDiff
	}
	if len(d.files) == 1 {
		file := d.files[0]
		if file.there() {
			prep.Actions = append(prep.Actions, c.opens(file.rel, file.target))
		}
		prep.Actions = copies(prep.Actions, c.Tx.AgentCopyDiff(), d.diff)
		if total == 0 {
			return CardPrep{Actions: prep.Actions}
		}
	}
	prep.RenderBody = func(full bool) {
		budget := FullDiffBudget
		if prep.HasMore && !full {
			budget = shortDiff
		}
		if full && prep.Sections {
			d.sections(budget)
		} else {
			d.list(budget, full)
		}
	}
	return prep
}

func (d changesCard) copyDiff() {
	if d.diff != "" {
		d.copyButton(d.Tx.AgentCopyDiff(), live.Just(d.diff))
	}
}

// list has the files below each other, or the lines alone of a single one.
func (d changesCard) list(budget int, full bool) {
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		for i, file := range d.files {
			if len(d.files) > 1 {
				if i > 0 {
					d.rule()
				}
				d.fileHeader(i)
				if len(file.rows) == 0 {
					continue
				}
				d.rule()
			}
			take := min(len(file.rows), budget)
			budget -= take
			d.lines(file, take, 4, 4, full)
		}
	})
}

func (d changesCard) sections(budget int) {
	all := make([]section, len(d.files))
	for i, file := range d.files {
		all[i] = file.section
	}
	under := newSections(d.card, d.key, all, d.copyDiff)
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		for i, file := range d.files {
			take := min(len(file.rows), budget)
			budget -= take
			under.draw(i, func() {
				if len(file.rows) > 0 {
					d.lines(file, take, 3, 5, true)
				}
			})
		}
	})
}

func (d changesCard) fileHeader(i int) {
	file := d.files[i]
	ui.Row().Style(s.Padding(5, 8), s.Gap(6), s.Background(d.ct.HeaderBg), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		d.changeBadge(file.change)
		d.chip(chip{fileRef: file.fileRef, name: file.rel, icon: kit.ToolFileIcon(file.path), high: 22, side: 5, gap: 6, plain: s.PaddingX(0),
			marks: func() { d.counts(file.counts, d.code) }})
		ui.Box().Style(s.Grow(1))
		if i == 0 {
			d.copyDiff()
		}
	})
}

// lines has the first take lines of a file.
func (d changesCard) lines(file changedFile, take int, top, bottom float32, full bool) {
	rows := LineWindow{HeadEnd: take, TailStart: take}.rows(take)
	lines(top, bottom, func() {
		drawRows(rows, d.high, 0, func(i int) { d.line(file, file.rows[i], full) })
		if take < len(file.rows) {
			d.moreRow()
		}
	})
}

func (d changesCard) line(file changedFile, row kit.DiffRow, full bool) {
	if row.Kind == "hunk" {
		ui.Row().Style(s.Padding(2.5, 8), s.Width(s.Fill), s.Background(d.ct.HunkBg), s.MinWidth(0)).Children(func() {
			ui.Text(row.Raw).Style(d.code, s.TextColor(d.Tones.Tertiary), s.SingleLine(true), s.MinWidth(0))
		})
		return
	}
	var ground, bar, sign s.Color
	tone := d.Tones.Secondary
	switch row.Kind {
	case "add":
		ground, bar, sign, tone = d.ct.AddBg, d.ct.AddBar, d.P.Success, d.P.Text
	case "del":
		ground, bar, sign, tone = d.ct.DelBg, d.ct.DelBar, d.P.Danger, d.P.Text.Mix(d.P.Danger, .2)
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Stretch), s.Background(ground)).Children(func() {
		ui.Box().Style(s.Width(2), s.NoShrink(true), s.Background(bar))
		ui.Row().Style(s.Padding(1, inset(full), 1, 6), s.Gap(6), s.Align(s.Start), s.Grow(1), s.MinWidth(0)).Children(func() {
			if file.numbered {
				d.numbers(row)
			}
			spans := []ui.Span{{Text: row.Raw, Style: s.TextColor(tone)}}
			if row.Raw != "" && (row.Kind == "add" || row.Kind == "del" || row.Raw[0] == ' ') {
				spans = []ui.Span{{Text: row.Raw[:1], Style: s.Of(s.TextColor(sign), s.FontWeight(kit.WeightStrong))}}
				if code := row.Raw[1:]; code != "" {
					colored, _ := kit.TokenizeLine(file.lang, d.theme, 0, code, tone)
					spans = append(spans, colored...)
				}
			}
			ui.Spans(spans).Style(d.code, s.MinWidth(0), s.Grow(1), s.SingleLine(!full))
		})
	})
}

// numbers are those of a line before and after the change.
func (d changesCard) numbers(row kit.DiffRow) {
	ui.Row().Style(s.Width(42), s.Gap(3), s.NoShrink(true), s.Align(s.Start)).Children(func() {
		for _, n := range [2]int{row.OldLine, row.NewLine} {
			text := ""
			if n > 0 {
				text = strconv.Itoa(n)
			}
			ui.Text(text).Unselectable().Style(d.tiny, s.TextColor(d.Tones.Tertiary), s.FontFeatures("tnum"), s.TextAlign(s.End), s.SingleLine(true), s.Grow(1))
		}
	})
}

// mcp is the card of a tool of an MCP server: what it was given, and what it gave
// back.
func (c card) mcp(item Item) CardPrep {
	given := kit.SplitLines(item.Query)
	result := kit.FirstNonEmptyString(item.Output, item.Text)
	got := kit.SplitLines(result)
	givenWin, gotWin := ComputeLineWindow(len(given), 4, 0, 1), ComputeLineWindow(len(got), 6, 0, 1)
	hidden := givenWin.HiddenCount + gotWin.HiddenCount
	prep := CardPrep{HasMore: hidden > 0, HiddenLines: hidden,
		Actions: copies(nil, c.Tx.AgentCopyOutput(), kit.FirstNonEmptyString(strings.TrimRight(result, "\r\n"), strings.TrimRight(item.Query, "\r\n")))}
	if len(given) == 0 && len(got) == 0 && len(item.Media) == 0 {
		return prep
	}
	failed, trimmed := item.failed(), strings.TrimSpace(result)
	isJSON := !failed && (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "["))
	json := editor.LanguageNamed("json")
	prep.RenderBody = func(full bool) {
		given := codeBlock{c.Tx.AgentToolSectionParams(), given, window(givenWin, len(given), full), json, c.Tones.Secondary}
		got := codeBlock{c.Tx.AgentToolSectionResult(), got, window(gotWin, len(got), full), nil, c.P.Text}
		if isJSON {
			got.lang = json
		}
		if failed {
			got.tone = c.P.Danger
		}
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			if len(given.lines) > 0 {
				c.codeBlock(given, full)
			}
			if len(given.lines) > 0 && (len(got.lines) > 0 || len(item.Media) > 0) {
				c.rule()
			}
			switch {
			case len(got.lines) == 0:
			case !failed && !isJSON && LooksLikeMarkdown(result):
				part(full, 3, s.Of(), func() {
					c.title(got.title)
					RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(MarkdownPreviewSlice(got.lines, got.win.HeadEnd)), Opts: c.markdown()})
					if got.win.HiddenCount > 0 {
						more(c.Tones, c.code)
					}
				})
			default:
				c.codeBlock(got, full)
			}
			if len(item.Media) > 0 {
				if len(got.lines) > 0 {
					c.rule()
				}
				c.mediaRow(item, full)
			}
		})
	}
	return prep
}

// codeBlock is what a tool was given or gave back.
type codeBlock struct {
	title string
	lines []string
	win   LineWindow
	lang  *editor.Language
	tone  s.Color
}

func (c card) codeBlock(b codeBlock, full bool) {
	part(full, 3, s.Of(), func() {
		c.title(b.title)
		rows := LineWindow{HeadEnd: b.win.HeadEnd, TailStart: b.win.HeadEnd}.rows(b.win.HeadEnd)
		spans := c.colored(b.lang, rows, func(i int) string { return b.lines[i] }, b.tone)
		drawRows(rows, c.high-2, 3, func(i int) {
			ui.Spans(spans[i]).Style(c.code, s.Width(s.Fill), s.MinWidth(0), s.SingleLine(!full))
		})
		if b.win.HiddenCount > 0 {
			more(c.Tones, c.code)
		}
	})
}
