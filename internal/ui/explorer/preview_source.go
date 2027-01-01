package explorer

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// markedLines is how many of the lines that the file was opened at get a mark
// beside their number.
const markedLines = 50

// sourceText is the file as it is written.
func (d *preview) sourceText() {
	ex, fp, host, st := d.ex, d.fp, d.ex.host, &d.fp.edState
	st.Theme = kit.AppEditorTheme(d.t, d.p)
	st.Font, st.LineHeight = editor.Font{}, 0
	if delta := host.ContentFontDelta(); delta != 0 || strings.TrimSpace(host.MonoFontFamilyPref()) != "" {
		st.Font = editor.Font{Family: host.MonoFontFamily(), Size: max(10, 13+delta)}
	}
	if prose := host.ProseLineHeight(); kit.AbsF(prose-kit.DefaultProseLineHeight) >= 0.005 {
		st.LineHeight = max(1.2, prose-0.02)
	}
	st.NoScrollPastEnd, st.KeepScrollbars = true, true
	st.OnInput = func(ev editor.InputEvent) bool { return fp.saves(ex, ev) }
	st.RenderFindBar, st.RenderGoToLine = d.findBar, d.goToLineBar
	st.ContextMenu = nil
	if !d.touch {
		st.ContextMenu = d.sourceMenu
	}
	if fp.mdView.writing.Colors(st.Buffer) {
		st.Buffer.SetLanguage(editor.LanguageForText(kit.RemotePathBase(fp.path), st.Buffer.String()))
	}

	type options struct {
		text           *editor.Buffer
		wrap, readOnly bool
		from, to       int // the lines that the file was opened at
	}
	var set options
	live.Sync(func() {
		if st.Buffer == nil {
			return
		}
		now := options{st.Buffer, fp.softWrap, !fp.edit.editing, -1, -1}
		if fp.targetLine > 0 {
			last := max(1, st.Buffer.LineCount()) - 1
			now.from = min(fp.targetLine-1, last)
			now.to = max(now.from, min(fp.targetEndLine-1, last))
		}
		if now == set {
			return
		}
		set, st.SoftWrap, st.ReadOnly = now, now.wrap, now.readOnly
		st.LineBackgrounds, st.GutterMarks = nil, nil
		if now.from >= 0 {
			st.LineBackgrounds = []editor.LineBackground{{First: now.from, Last: now.to, Color: d.p.Accent.Alpha(pick[float32](d.t.Dark, 0.18, 0.12))}}
			for at := now.from; at <= min(now.to, now.from+markedLines); at++ {
				st.GutterMarks = append(st.GutterMarks, editor.GutterMark{Line: at, Color: d.p.Accent})
			}
		}
		st.Refresh()
	})

	ui.Box().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		wraps := func() bool { return fp.softWrap }
		kit.RenderResizeSmoothSurface("fp-code-wrap-"+d.id, wraps, kit.ResizeSmoothWebViewOpts{}, func() ui.Element {
			view := editor.View(st).Style(s.MinHeight(0), s.MinWidth(0))
			host.SyncPanelEditorSelection(d.host, d.source("file"), st, view)
			return view
		})
		live.Show(wraps, func() {}, func() { kit.BackSwipeStrip(nil) })
	})
}

func (d *preview) sourceMenu(menu *ui.Menu) {
	fp, tx, st := d.fp, d.tx, &d.fp.edState
	d.addToChatItems(menu)
	menu.Item(tx.FilePreviewGoToLine()).OnClick(func() { st.Run(editor.GoToLine) })
	if st.Buffer != nil && !fp.partly() {
		menu.Item(tx.FilePreviewCopyContent()).OnClick(func() { d.copied(st.Buffer.String(), tx.FilePreviewCopiedContent()) })
	}
	d.copyItems(menu)
	if fp.targetLine > 0 {
		at := kit.FilePreviewTarget{Path: fp.path, Line: fp.targetLine, EndLine: fp.targetEndLine, Col: fp.targetCol}
		menu.Item(tx.FilePreviewCopyPathWithLine()).OnClick(func() { d.copied(at.FormatPathWithLine(), tx.FilePreviewCopiedPath()) })
	}
	if d.ex.host.CanOpenInLocalHostShell(fp.serverID) {
		menu.Item(tx.FilePreviewRevealInFinder()).OnClick(d.reveal)
	}
}

// copied copies text, and says so.
func (d *preview) copied(text, says string) {
	ui.Current().WriteClipboard(text)
	d.ex.host.QueueToast("success", says, "")
}

func (d *preview) barLook(padX float32) s.Attr {
	return s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(6, padX), s.Radius(9), s.Background(d.p.SurfaceRaised), s.BorderWidth(1), s.BorderColor(d.p.BorderStrong),
		s.Shadow(s.BoxShadow{Y: 6, Blur: 18, Color: s.RGBA(0, 0, 0, 0.20)}))
}

func (d *preview) barField(width float32) s.Attr {
	return s.Of(s.Width(width), s.Height(24), s.Padding(0, 8), s.Radius(6), s.Background(d.p.SurfaceSubtle), s.BorderWidth(1), s.BorderColor(d.p.Border),
		s.FontSize(kit.FontLabel), s.TextColor(d.p.Text), s.PlaceholderColor(d.p.Muted))
}

func (d *preview) findBar(bar ui.Element, f *editor.FindBar) {
	p, tx := d.p, d.tx
	bar.Style(d.barLook(8), s.Gap(4)).Children(func() {
		f.QueryInput(ui.TextInputBase(f.Query()).Placeholder(tx.FilePreviewFind())).Label(tx.FilePreviewFind()).Style(d.barField(156))
		toggle := func(on *ui.Signal[bool], glyph, label string) {
			ui.ToggleBase(on).Label(label).Tooltip(label).KeepFocus().Style(s.Height(22), s.Padding(0, 5.5), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
				s.BorderWidth(0.5), s.BorderColor(s.Transparent), s.TextColor(p.Muted), kit.Hovered(s.Background(p.Hover)),
				s.Checked(s.Background(p.AccentContainer), s.BorderColor(p.Accent.Alpha(0.35)), s.TextColor(p.AccentOnContainer)),
			).Children(func() { line(glyph, kit.FontCaption, s.FontWeight(kit.WeightMedium)) })
		}
		toggle(f.CaseSensitive(), "Aa", tx.FilePreviewFindCase())
		toggle(f.WholeWord(), "ab", tx.FilePreviewFindWord())
		toggle(f.Regexp(), ".*", tx.FilePreviewFindRegex())
		ui.Show(func() bool { return f.Status().Get() != "" }, func() {
			line(f.Status(), kit.FontCaption, s.TextColor(p.Muted), s.FontFeatures("tnum"), s.MinWidth(44)).Role(ui.RoleStatus)
		})
		button := func(label string, do, draw func()) {
			ui.ButtonBase().Label(label).Tooltip(label).KeepFocus().Style(s.Width(24), s.Height(24), s.Radius(6), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
				OnClick(do).Children(draw)
		}
		arrow := func(glyph string) func() { return func() { line(glyph, kit.FontBody, s.TextColor(p.Text)) } }
		button(tx.FilePreviewFindPrev(), f.Previous, arrow("↑"))
		button(tx.FilePreviewFindNext(), f.Next, arrow("↓"))
		button(tx.LayoutClosePane(), f.Close, func() { kit.CloseIcon.StandardView(p.Muted) })
	})
}

func (d *preview) goToLineBar(bar ui.Element, g *editor.GoToLineBar) {
	st := &d.fp.edState
	bar.Style(d.barLook(10), s.Gap(8)).Children(func() {
		g.Input(ui.TextInputBase(g.Text()).Placeholder("1–" + strconv.Itoa(g.LineCount()))).Label(d.tx.FilePreviewGoToLine()).Style(d.barField(180))
		line(func() string {
			at := st.CursorPos()
			return d.tx.FilePreviewStatusCursor(strconv.Itoa(at.Line+1), strconv.Itoa(at.Col+1))
		}, kit.FontCaption, s.TextColor(d.p.Muted), s.FontFeatures("tnum"))
	})
}
