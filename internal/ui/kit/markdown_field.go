package kit

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"kong/internal/ui/live"
)

// MarkdownField is a field that shows Markdown formatted while it is written:
// headings are large, lists have their dots, and the marks around bold words are
// gone. The marks of what the caret is at show, to be changed. The text itself
// stays as it was typed. The zero value is an empty field.
type MarkdownField struct {
	st   editor.State
	doc  *parser.Document
	lang *editor.Language
	// file says that the text is a file, which can begin with front matter.
	file bool

	// kept is the text that the field and its owner agree on, at version.
	kept    string
	version uint64
	plan    *fieldPlan
	planned uint64
	shape   fieldShape
	applied fieldApplied

	// text is the editor, body what it stands in with all that is drawn around
	// it, and front the layer over it that has the check boxes, by their lines.
	text, body, front ui.Element
	ticks             tickButtons

	// at is the selection whose marks show. It stands still while the pointer
	// is down, so that nothing moves under it.
	at   editor.Selection
	down *ui.Signal[bool]
	// follow is how many frames more the caret is brought into view, which it
	// was for when it was at followed. seen is how high the part of the field
	// was that showed last, which a phone's keyboard makes less.
	follow   int
	followed fieldCaret
	seen     float32
	// was is where the caret was before the key that is being handled.
	was      int
	key      ui.Key
	focusing bool
	// landing leads the caret to where the text was pressed.
	landing *fieldLanding
	keys    func(editor.InputEvent) bool
	value   *ui.Signal[string]
	changed func()
}

// MarkdownFieldOpts is how a field looks and what it does.
type MarkdownFieldOpts struct {
	// Theme is how the text looks where it is read.
	Theme *markdown.Theme
	// Label names the field. Hint shows while it is empty.
	Label, Hint string
	HintColor   style.Color
	// Wrong, if given, says in WrongColor and in place of the hint why the
	// field cannot stay empty, once it does not do.
	Wrong      func() string
	WrongColor style.Color
	Disabled   func() bool
	// MinLines and MaxLines are how many lines it is high. Past MaxLines it
	// scrolls; with none it grows with its text.
	MinLines, MaxLines int
	// MinHeight is how high it is at least, where lines do not say it.
	MinHeight float32
	// Fill takes the room its container has left, and scrolls in it.
	Fill bool
	// Scroll, if given, follows where a field that scrolls is.
	Scroll *ui.ScrollState
	// Key sees each key first, and reports whether it took it.
	Key func(editor.InputEvent) bool
	// OnChange runs once the user changed the text.
	OnChange func()
}

// MarkdownThemeOf is how Markdown looks where host writes it, in the type scale
// of surface and at size, or at that of the chats when size is 0. It is nil for a
// host that has no look of its own, as those of tests.
func MarkdownThemeOf(host any, surface MarkdownSurface, size float32) *markdown.Theme {
	if h, ok := host.(interface {
		MarkdownTheme(surface MarkdownSurface, size float32) *markdown.Theme
	}); ok {
		return h.MarkdownTheme(surface, size)
	}
	return nil
}

// SettingsMarkdownArea is a SettingsTextArea for Markdown. It grows with its
// text.
func SettingsMarkdownArea(key string, f *MarkdownField, value *ui.Signal[string], o MarkdownFieldOpts) ui.Element {
	box := settingsField(ui.Column().Key(key)).Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(8, 11))
	ApplyHoverColorTransition(box)
	box.Children(func() { f.Render(value, o) })
	// Only now is there a text whose focus it can follow.
	box.Style(style.When(f.Focused, style.BorderWidth(1.25), style.BorderColor(style.Palette.Accent.Alpha(.65))))
	return box.OnClick(func() {
		if !f.st.ReadOnly {
			f.Focus()
		}
	})
}

// fieldApplied is what the marks shown were worked out from.
type fieldApplied struct {
	made         bool // false before the first time
	version      uint64
	at           editor.Selection
	focused, off bool
}

// fieldCaret is where the caret was for one state of the field.
type fieldCaret struct {
	head    int
	version uint64
	seen    float32
}

// Focus gives the field the keyboard, or has it take it once it shows.
func (f *MarkdownField) Focus() {
	f.focusing = true
	f.takeFocus()
}

func (f *MarkdownField) takeFocus() {
	if f.focusing && f.text.Valid() && !f.st.ReadOnly {
		f.focusing = false
		f.text.Focus(ui.FocusOptions{PreventScroll: true}) // showCaret scrolls to the caret
	}
}

// FocusEnd gives the field the keyboard, with the caret after its text.
func (f *MarkdownField) FocusEnd(value string) {
	f.load(value)
	f.selectAt(f.st.Buffer.Len())
	f.Focus()
}

// GoToLine puts the caret at the start of a line, counted from 0, and has it
// scrolled into view.
func (f *MarkdownField) GoToLine(line int) {
	if f.st.Buffer == nil {
		return
	}
	plan := f.read()
	f.selectAt(plan.line(max(0, min(line, len(plan.starts)-1))).from)
	f.Focus()
}

func (f *MarkdownField) selectAt(at int) { f.st.Select(at, at) }

// Focused reports whether the field has the keyboard. Only a field that was
// rendered can be followed.
func (f *MarkdownField) Focused() bool { return f.text.Focused() }

// Reset forgets the text with its history, as for another one.
func (f *MarkdownField) Reset() {
	if f.st.Buffer != nil {
		f.share(editor.NewBuffer(""))
	}
	f.at, f.landing, f.focusing = editor.Selection{}, nil, false
}

func (f *MarkdownField) load(value string) {
	if f.st.Buffer == nil {
		f.share(editor.NewBuffer(value))
	} else if value != f.kept {
		f.st.Buffer.Reset(value)
		f.kept, f.version = value, f.st.Buffer.Version()
	}
}

func (f *MarkdownField) share(buf *editor.Buffer) {
	if f.lang == nil {
		f.lang = f.language()
	}
	if f.st.Buffer != buf {
		ext := parser.Default
		if f.file {
			ext |= parser.ExtFrontmatter
		}
		f.st.Buffer, f.doc, f.plan = buf, parser.New(ext), nil
		f.kept, f.version = buf.String(), buf.Version()
	}
	if buf.Language() != f.lang {
		buf.SetLanguage(f.lang)
	}
}

// Colors reports whether the text of buf is colored for the field. Another
// editor that shows it as well sets the language it needs.
func (f *MarkdownField) Colors(buf *editor.Buffer) bool {
	return f.lang != nil && buf.Language() == f.lang
}

// RenderBuffer draws the field over the file in buf, which another editor may
// show as well, with one history for both.
func (f *MarkdownField) RenderBuffer(buf *editor.Buffer, o MarkdownFieldOpts) ui.Element {
	f.file, f.value = true, nil
	f.share(buf)
	return f.render(o)
}

// write gives the owner what was typed.
func (f *MarkdownField) write() {
	if f.st.Buffer == nil {
		return
	}
	version := f.st.Buffer.Version()
	if version == f.version {
		return
	}
	f.version = version
	text := f.st.Buffer.String()
	if text == f.kept {
		return
	}
	if f.kept = text; f.value != nil {
		f.value.Set(text)
	}
	if f.changed != nil {
		f.changed()
	}
	live.Changed()
}

func (f *MarkdownField) read() *fieldPlan {
	version := f.st.Buffer.Version()
	if f.plan == nil || f.planned != version {
		f.doc.Set(f.st.Buffer.String())
		f.plan, f.planned = planMarkdown(f.doc), version
	}
	return f.plan
}

// language is Markdown, colored by the plan. Return goes on with a list, as the
// editor's own Markdown does.
func (f *MarkdownField) language() *editor.Language {
	lang := *editor.LanguageNamed("Markdown")
	lang.Brackets, lang.AutoClose, lang.BlockComment = nil, nil, [2]string{}
	lang.Tokenizer = editor.HighlighterFunc(func(editor.Snapshot, func()) editor.Highlighter { return fieldColors{f} })
	return &lang
}

// Render draws the field over value.
func (f *MarkdownField) Render(value *ui.Signal[string], o MarkdownFieldOpts) ui.Element {
	f.value = value
	f.load(value.Peek())
	return f.render(o)
}

// fieldNow is what the look of the text follows.
type fieldNow struct {
	version       uint64
	at            editor.Selection
	down, focused bool
}

func (f *MarkdownField) render(o MarkdownFieldOpts) ui.Element {
	c := ui.Current()
	if o.Disabled == nil {
		o.Disabled = func() bool { return false }
	}
	off := live.Of(o.Disabled)
	f.keys, f.changed = o.Key, o.OnChange
	f.shape = shapeField(o)

	st := &f.st
	st.Font = editor.Font{Family: f.shape.theme.Font, Size: f.shape.size}
	st.LineHeight = f.shape.line
	st.TabSize = 4
	st.SoftWrap, st.FitContent, st.NoScrollbars = true, true, true
	st.LineNumbers, st.NoIndentGuides, st.NoFolding, st.NoActiveLine, st.NoAutoClose = editor.LineNumbersOff, true, true, true, true
	st.Whitespace = editor.WhitespaceNone
	st.NoPointerHover, st.NoDefinitionLink = true, true
	st.Label, st.ReadOnly = o.Label, ui.Untrack(off)
	st.Theme = f.shape.colors
	st.Bindings = fieldBindings()
	st.OnInput = f.input
	st.OnDefinition = func(at int) {
		if dest := f.linkAt(at); dest != "" {
			c.OpenURL(dest)
		}
	}
	// One of its own for each time it is made: the one before may still go.
	f.applied, f.down = fieldApplied{}, ui.NewSignal(false)

	row := f.shape.rowHeight()
	least := max(float32(max(o.MinLines, 1))*row, o.MinHeight)
	page := func() ui.Element {
		f.body = ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.MinHeight(least))
		return f.body.Draw(f.under).DrawOver(f.over).Children(func() {
			f.text = editor.View(st).Style(style.Grow(1), style.NoShrink(true), style.AlignSelf(style.Stretch), style.Margin(0, -fieldEdgeRight, 0, -fieldEdge))
			f.front = tickLayer("front").Placer(fieldFront{f}).Children(func() { f.tickBoxes(off) })
			hint, color := live.Two(func() (string, style.Color) {
				if o.Wrong != nil {
					if wrong := o.Wrong(); wrong != "" {
						return wrong, o.WrongColor
					}
				}
				return o.Hint, o.HintColor
			})
			ui.Show(func() bool { st.Version(); return st.Buffer.Len() == 0 && hint() != "" }, func() {
				ui.Text(hint).Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(0), style.TextColor(color), style.FontSize(f.shape.size), style.LineHeight(f.shape.line)).PassThrough(true)
			})
		})
	}
	var out ui.Element
	if o.Fill || o.MaxLines > 0 {
		// The room beside the text is for what stands out of it: the panels of
		// code, and the scroll bar on the right.
		out = ui.ScrollView().Style(style.AlignSelf(style.Stretch), style.Margin(0, -fieldBar, 0, -fieldBleed))
		if o.Scroll != nil {
			out.TrackScroll(o.Scroll)
		}
		if o.Fill {
			out.Style(style.Grow(1), style.Basis(0), style.MinHeight(0), style.Padding(0, fieldBar, fieldFoot, fieldBleed))
		} else {
			out.Style(style.Padding(0, fieldBar, 0, fieldBleed), style.MaxHeight(float32(o.MaxLines)*row))
		}
		out.Children(func() { page().Style(style.Grow(1)) })
	} else {
		out = page()
	}
	out.Style(style.When(off, style.Opacity(.55)))

	if f.value != nil {
		value := f.value
		ui.Watch(value.Get, func(text, _ string) { f.load(text) })
	}
	ui.Watch(off, func(off, _ bool) {
		if st.ReadOnly != off {
			st.ReadOnly = off
			st.Refresh()
			f.update()
		}
	})
	ui.Watch(func() fieldNow {
		return fieldNow{version: st.Version(), at: st.Selection(), down: f.down.Get(), focused: f.Focused()}
	}, func(_, _ fieldNow) { f.update() })
	f.takeFocus()
	return out
}

// update has the field show the text as it is, and the marks at the caret.
func (f *MarkdownField) update() {
	f.write()
	f.settle()
	f.apply()
	f.body.Repaint()
	f.front.Relayout()
}

// fieldFront is the layer over the text, which places the check boxes on the
// lines, once those have their places. Then the caret can be shown, too.
type fieldFront struct{ f *MarkdownField }

func (fieldFront) ContentSize() (w, h float32) { return 0, 0 }

func (l fieldFront) Place(_, _ float32) {
	l.f.placeTicks()
	again := l.f.land()
	if again = l.f.showCaret() || again; again {
		ui.AfterFrame(func() { l.f.front.Relayout() })
	}
}

// caretRoom is what shows above and below the line that is written, so that it
// does not stick to an edge.
const caretRoom = 12

// showCaret has what the field stands in scroll to the caret after it moved, or
// after less of the field shows. The user can scroll away from it. It reports
// whether it takes another frame.
func (f *MarkdownField) showCaret() bool {
	sel := f.st.Selection()
	now := fieldCaret{head: sel.Head, version: f.st.Buffer.Version(), seen: f.seen}
	if !ui.Untrack(f.Focused) || f.landing != nil {
		f.followed, f.follow = now, 0
		return false
	}
	if now != f.followed {
		if now.head != f.followed.head || now.version != f.followed.version || now.seen < f.followed.seen {
			// What is on the way there gets its height as it comes into view.
			f.follow = 3
		}
		f.followed = now
	}
	if f.follow == 0 {
		return false
	}
	at, ok := f.st.Rect(sel.Head)
	if !ok {
		f.follow = 0
		return false
	}
	room := float32(caretRoom)
	if f.down.Peek() {
		if sel.Empty() {
			return false // a press moves nothing under the pointer
		}
		room = 0
	}
	f.follow--
	f.text.Reveal(ui.Rect{X: at.X, Y: at.Y - room, W: 1, H: at.H + 2*room})
	return f.follow > 0
}

// input sees what is done to the field before the editor does.
func (f *MarkdownField) input(ev editor.InputEvent) bool {
	if ev.Kind != editor.InputPointerUp {
		f.landing = nil
	}
	switch ev.Kind {
	case editor.InputPointerDown:
		f.key = 0
		f.down.Set(ev.Button == 0)
	case editor.InputPointerUp:
		f.down.Set(false)
	case editor.InputKeyDown:
		f.write()
		if f.keys != nil && f.keys(ev) {
			return true
		}
		f.was, f.key = f.st.Cursor(), ev.Key
		return f.press(ev)
	}
	return false
}

// press is what a key does that is not the editor's own.
func (f *MarkdownField) press(ev editor.InputEvent) bool {
	if f.st.ReadOnly || len(f.st.Selections()) != 1 {
		return false
	}
	switch {
	case ev.Key == ui.KeyLeft && ev.Mods&^ui.Alt == 0:
		// What stands before the text of a line is no place for the caret.
		sel := f.st.Selection()
		plan := f.read()
		line := plan.lineOf(sel.Head)
		if pre, ok := plan.prefixOf(line); ok && sel.Empty() && sel.Head == pre.to {
			if line > 0 {
				end := plan.line(line - 1).to
				f.st.Select(end, end)
			}
			return true
		}
	case ev.Key == ui.KeyTab && ev.Mods&^ui.Shift == 0:
		return f.indent(ev.Mods&ui.Shift != 0)
	}
	return false
}

// settle keeps the caret out of what stands before the text of a line, and takes
// it into a table that the arrows would pass.
func (f *MarkdownField) settle() {
	sel := f.st.Selection()
	if !f.down.Peek() {
		defer func() { f.at = f.st.Selection() }()
	}
	if !ui.Untrack(f.Focused) || !sel.Empty() || len(f.st.Selections()) != 1 {
		return
	}
	plan := f.read()
	line := plan.lineOf(sel.Head)
	if key := f.key; key == ui.KeyDown || key == ui.KeyUp {
		f.key = 0
		from := plan.lineOf(min(f.was, len(plan.src)))
		for _, t := range plan.tables {
			if key == ui.KeyDown && from < t.first && line > t.last {
				line = t.first
			} else if key == ui.KeyUp && from > t.last && line < t.first {
				line = t.last
			} else {
				continue
			}
			f.st.Select(plan.line(line).from, plan.line(line).from)
			return
		}
	}
	if pre, ok := plan.prefixOf(line); ok && sel.Head < pre.to {
		f.st.Select(pre.to, pre.to)
	}
}

// indent puts the item of a list that the caret is on into the one above it, or
// takes it out of the one it is in.
func (f *MarkdownField) indent(out bool) bool {
	plan := f.read()
	line := plan.lineOf(f.st.Cursor())
	pre, ok := plan.prefixOf(line)
	if !ok || pre.marks == 0 || !plan.boxes[pre.boxes[len(pre.boxes)-1]].item {
		return false
	}
	item := pre.boxes[len(pre.boxes)-1]
	box := plan.boxes[item]
	text := plan.text(plan.line(line))
	lead := func(line int) (string, int) {
		s := plan.text(plan.line(line))
		n := 0
		for n < len(s) && strings.IndexByte(" \t>", s[n]) >= 0 {
			n++
		}
		return s[:n], n
	}
	quote, own := lead(line)
	quote = quote[:strings.LastIndexByte(quote, '>')+1]
	// The item above it that is as deep, or the one it is in.
	to, next := -1, 1
	for k := item - 1; k >= 0; k-- {
		up := plan.boxes[k]
		if !up.item || up.depth > box.depth || up.depth == box.depth && out {
			if up.item && !out && up.depth == box.depth+1 && next == 1 && up.ordered {
				next = up.number + 1
			}
			continue
		}
		if up.depth < box.depth && !out {
			return true // it is the first in its list
		}
		_, at := lead(up.first)
		if out {
			to, next = at, up.number+1
		} else {
			to = at + itemIndent(plan.text(plan.line(up.first))[at:])
		}
		break
	}
	if to < 0 {
		return true
	}
	var edits []editor.Edit
	for i := box.first; i <= box.last; i++ {
		at := plan.line(i)
		_, n := lead(i)
		if n >= at.to-at.from {
			continue
		}
		room := max(len(quote), n+to-own)
		if at.from+n > at.from+len(quote) || room > len(quote) {
			edits = append(edits, editor.Edit{Start: at.from + len(quote), End: at.from + n, Text: strings.Repeat(" ", room-len(quote))})
		}
	}
	if box.ordered {
		at := plan.line(line).from + own
		n := markLen(text[own:]) - 1
		edits = append(edits, editor.Edit{Start: at, End: at + n, Text: strconv.Itoa(next)})
	}
	slices.SortFunc(edits, func(a, b editor.Edit) int { return a.Start - b.Start })
	f.st.Buffer.Edit(edits...)
	return true
}

func (f *MarkdownField) linkAt(at int) string {
	for _, l := range f.read().links {
		if at >= l.from && at <= l.to && (strings.HasPrefix(l.dest, "https://") || strings.HasPrefix(l.dest, "http://") || strings.HasPrefix(l.dest, "mailto:")) {
			return l.dest
		}
	}
	return ""
}

// fieldBindings are the keys of a text field. What the code editor does beyond
// them stays with the window: it may have another use for the key.
func fieldBindings() []editor.Binding { return textFieldKeys }

var textFieldKeys = func() []editor.Binding {
	keep := map[editor.Command]bool{}
	for _, cmd := range []editor.Command{
		editor.MoveLeft, editor.MoveRight, editor.MoveUp, editor.MoveDown, editor.MoveWordLeft, editor.MoveWordRight,
		editor.MoveLineStart, editor.MoveLineEnd, editor.MoveDocStart, editor.MoveDocEnd, editor.MoveParagraphUp, editor.MoveParagraphDown,
		editor.MovePageUp, editor.MovePageDown,
		editor.SelectLeft, editor.SelectRight, editor.SelectUp, editor.SelectDown, editor.SelectWordLeft, editor.SelectWordRight,
		editor.SelectLineStart, editor.SelectLineEnd, editor.SelectDocStart, editor.SelectDocEnd, editor.SelectParagraphUp, editor.SelectParagraphDown,
		editor.SelectPageUp, editor.SelectPageDown, editor.SelectAll,
		editor.Undo, editor.Redo, editor.Cut, editor.Copy, editor.Paste,
		editor.Backspace, editor.Delete, editor.DeleteWordLeft, editor.DeleteWordRight, editor.DeleteToLineStart, editor.DeleteToLineEnd,
		editor.CutToLineEnd, editor.Newline, editor.Transpose,
	} {
		keep[cmd] = true
	}
	var out []editor.Binding
	for _, b := range editor.DefaultBindings() {
		if !keep[b.Command] || b.ThenKey != 0 {
			b = editor.Binding{Mods: b.Mods, Key: b.Key}
		}
		out = append(out, b)
	}
	return out
}()
