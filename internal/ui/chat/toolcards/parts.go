package toolcards

import (
	"strconv"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func firstSingleLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(line)
}

// CommandClamped reports whether cmd exceeds a single compact summary line.
func CommandClamped(cmd string) bool {
	return strings.Contains(cmd, "\n") || utf8.RuneCountInString(cmd) > 90
}

// ComputeLineWindow shows the first headCap and the last tailCap of total lines, or
// all of them if that leaves out no more than minOverflow.
func ComputeLineWindow(total, headCap, tailCap, minOverflow int) LineWindow {
	caps := headCap + tailCap
	if caps <= 0 || total <= caps+minOverflow {
		return LineWindow{HeadEnd: total, TailStart: total}
	}
	return LineWindow{HeadEnd: headCap, TailStart: total - max(tailCap, 0), HiddenCount: total - headCap - max(tailCap, 0)}
}

// opened is the window of an opened card.
func opened(total int) LineWindow {
	return ComputeLineWindow(total, FullMaxHeadLines, FullMaxTailLines, 0)
}

// window is short, or the one of an opened card if it is full.
func window(short LineWindow, total int, full bool) LineWindow {
	if full {
		return opened(total)
	}
	return short
}

// cut stands in a window's rows where lines are left out.
const cut = -1

// rows lists the lines of total that w shows.
func (w LineWindow) rows(total int) []int {
	rows := make([]int, 0, w.HeadEnd+1+total-w.TailStart)
	for i := range w.HeadEnd {
		rows = append(rows, i)
	}
	if w.TailStart > w.HeadEnd {
		rows = append(rows, cut)
		for i := w.TailStart; i < total; i++ {
			rows = append(rows, i)
		}
	}
	return rows
}

// allRows is how many rows are made at once. Of more, those near what shows are.
const allRows = 40

// drawRows draws rows below each other in a column, gap apart, each about high high.
func drawRows(rows []int, high, gap float32, row func(i int)) {
	if len(rows) <= allRows {
		for _, i := range rows {
			row(i)
		}
		return
	}
	kit.NearRows(live.Just(rows), func(i int) int { return i }, high, gap, func(i int, _ func() int) { row(i) })
}

// inset is the room right of a body's text: more beside the scroll bar.
func inset(full bool) float32 {
	if full {
		return 12
	}
	return 10
}

// part is a part of a body with a margin around it.
func part(full bool, gap float32, look s.Attr, body func()) {
	ui.Column().Style(s.Padding(7, inset(full), 7, 9), s.Gap(gap), s.Width(s.Fill), s.MinWidth(0), look).Children(body)
}

// lines is a column of rows from edge to edge.
func lines(top, bottom float32, body func()) {
	ui.Column().Style(s.PaddingTop(top), s.PaddingBottom(bottom), s.Width(s.Fill), s.MinWidth(0)).Children(body)
}

func rule(tone s.Color) {
	ui.Box().Style(s.Height(.5), s.Width(s.Fill), s.NoShrink(true), s.Background(tone))
}

func (c card) rule() { rule(c.ct.Sep) }

func (c card) title(text string) {
	ui.Text(text).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(c.Tones.Tertiary), s.SingleLine(true))
}

// more stands for the lines that are left out.
func more(tones kit.AgentTones, look s.Attr) {
	ui.Text("…").Style(s.FontSize(kit.FontCaption), look, s.TextColor(tones.Tertiary), s.SingleLine(true))
}

func (c card) moreRow() {
	ui.Row().Style(s.Padding(2, 10), s.MinWidth(0)).Children(func() { more(c.Tones, c.code) })
}

// number is the number of a line in a column width wide, or an empty one for 0.
func (c card) number(width float32, n int) {
	text := ""
	if n > 0 {
		text = strconv.Itoa(n)
	}
	ui.Box().Style(s.Width(width), s.NoShrink(true)).Children(func() {
		ui.Text(text).Unselectable().Style(c.tiny, s.TextColor(c.Tones.Tertiary), s.FontFeatures("tnum"), s.TextAlign(s.End), s.SingleLine(true))
	})
}

// prompt is a command as it is typed.
func (c card) prompt(cmd string, tone s.Color) ui.Element {
	return ui.Spans([]ui.Span{
		{Text: "$ ", Style: s.Of(s.TextColor(c.Tones.Tertiary), s.FontWeight(kit.WeightStrong))},
		{Text: cmd, Style: s.TextColor(tone)},
	}).Style(c.code, s.MinWidth(0))
}

// promptBody is the body of a card with nothing but its command.
func (c card) promptBody(cmd string, full bool) {
	part(full, 0, s.Of(), func() {
		line := c.prompt(cmd, c.P.Text.Alpha(.88))
		if !full && CommandClamped(cmd) {
			line.Style(s.MaxLines(2))
		}
	})
}

// colored is the code of rows in the colors of lang, whose reading starts anew
// after a cut.
func (c card) colored(lang *editor.Language, rows []int, line func(i int) string, tone s.Color) map[int][]ui.Span {
	theme, spans, state := c.editorTheme(), make(map[int][]ui.Span, len(rows)), uint64(0)
	for _, i := range rows {
		if i == cut {
			state = 0
			continue
		}
		spans[i], state = kit.TokenizeLine(lang, theme, state, line(i), tone)
	}
	return spans
}

func (c card) editorTheme() *editor.Theme { return kit.AppEditorTheme(kit.Theme(), c.P) }

// fileRef is a file a card names. there says that it is on its computer, which
// may only be known later.
type fileRef struct {
	target kit.FilePreviewTarget
	there  func() bool
}

func (c card) file(path string, line int) fileRef {
	target, ok := kit.ParseFilePreviewTarget(path, c.ProjectRoot)
	if !ok {
		return fileRef{there: live.Just(false)}
	}
	if target.Line == 0 && line > 0 {
		target.Line = line
	}
	host := c.ctrl.host
	return fileRef{target, func() bool {
		exists, _ := host.CachedFileExistsForServer(host.FileServerID(c.BlockID, target.Path), target.Path)
		return exists
	}}
}

func (c card) open(target kit.FilePreviewTarget) {
	c.ctrl.host.OpenFilePreviewFromBlock(c.BlockID, c.ProjectRoot, target)
}

// opens is the button in the corner that opens a file.
func (c card) opens(label string, target kit.FilePreviewTarget) CardAction {
	return CardAction{Label: label, Tooltip: c.Tx.FilePreviewOpenSplit(), Open: func() { c.open(target) }}
}

// link is a row that opens a file, once that is known to be there.
type link struct {
	fileRef
	label string
	look  s.Attr
	// plain is the look while there is nothing to open.
	plain s.Attr
	draw  func(over func() bool)
}

func (c card) link(l link) {
	live.From(l.there, func(there bool) {
		if !there {
			ui.Row().Style(l.look, l.plain).Children(func() { l.draw(live.Just(false)) })
			return
		}
		btn := ui.ButtonBase().Key("open").Label(l.label).Tooltip(c.Tx.FilePreviewOpenSplit()).OnClick(func() { c.open(l.target) }).
			Style(s.Align(s.Center), s.Justify(s.Start), l.look, kit.Hovered(s.Background(c.P.Hover)), s.Pressed(s.Background(c.P.Pressed)))
		btn.Children(func() { l.draw(kit.Over(btn)) })
	})
}

// chip is the name of a file with its picture. The arrow of what opens shows under
// the pointer, or always.
type chip struct {
	fileRef
	name            string
	icon            kit.IconRef
	high, side, gap float32
	plain           s.Attr
	ground          s.Color
	marks           func()
	arrow           bool
}

func (c card) chip(f chip) {
	c.link(link{
		fileRef: f.fileRef, label: f.name, plain: f.plain,
		look: s.Of(s.Height(f.high), s.PaddingX(f.side), s.Radius(5), s.Gap(f.gap), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Background(f.ground)),
		draw: func(over func() bool) {
			f.icon.StandardView(c.Tones.Secondary)
			ui.Text(f.name).Style(c.code, s.FontWeight(kit.WeightMedium), s.TextColor(c.P.Text), s.SingleLine(true), s.MinWidth(0))
			if f.marks != nil {
				f.marks()
			}
			arrow := func() { kit.ExternalOpenIcon.StandardView(c.Tones.Tertiary) }
			if f.arrow {
				arrow()
			} else {
				ui.Show(over, arrow)
			}
		},
	})
}

// counts are how often a file matched and the lines that changed in it.
type counts struct{ matches, adds, dels int }

func (c card) counts(n counts, look s.Attr) {
	mark := func(sign string, n int, tone s.Color) {
		if n > 0 {
			ui.Text(sign+strconv.Itoa(n)).Style(look, s.TextColor(tone), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		}
	}
	mark("", n.matches, c.Tones.Tertiary)
	mark("+", n.adds, c.P.Success)
	mark("-", n.dels, c.P.Danger)
}
