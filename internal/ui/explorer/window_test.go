package explorer

import (
	"bytes"
	"image"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// window is what a test looks at.
type window struct {
	*testpreview.Tester
	t testing.TB
	c *ui.Context
}

// open opens a window with what view draws in a pane of w by h. It is as wide
// as one of a computer, whatever the pane is.
func (f *fakeHost) open(t testing.TB, w, h float32, view func(theme *ui.Theme, p kit.Palette)) *window {
	return f.openIn(t, func() { kit.SetMotionContext(kit.MotionOff) }, max(w, 1300), w, h, view)
}

// openMoving is open with everything that moves.
func (f *fakeHost) openMoving(t testing.TB, w, h float32, view func(theme *ui.Theme, p kit.Palette)) *window {
	return f.openIn(t, func() { kit.SetMotionContext(kit.MotionSnappy) }, max(w, 1300), w, h, view)
}

func (f *fakeHost) openIn(t testing.TB, look func(), whole, w, h float32, view func(theme *ui.Theme, p kit.Palette)) *window {
	t.Helper()
	at := &window{t: t}
	at.Tester = testpreview.NewTester(t, func() {
		at.c = ui.Current()
		f.windows = append(f.windows, at.c)
		kit.InLook(look, func() {
			theme := kit.Theme()
			p := kit.Colors(theme.Dark)
			ui.Column().Style(s.Width(w), s.Height(s.Fill), s.Background(p.Pane)).Children(func() { view(theme, p) })
		})
	}, whole, h)
	t.Cleanup(at.Close)
	at.Frame()
	at.Frame()
	return at
}

// tab opens a window with the tab of a block, a Files tab or a file.
func (f *fakeHost) tab(t testing.TB, id string, w, h float32) *window {
	t.Helper()
	return f.tabIn(t, id, w, h, false)
}

// tabIn is tab with things that move or not.
func (f *fakeHost) tabIn(t testing.TB, id string, w, h float32, moves bool) *window {
	t.Helper()
	open := f.open
	if moves {
		open = f.openMoving
	}
	return open(t, w, h, func(theme *ui.Theme, p kit.Palette) {
		o := PaneOpts{Theme: theme, Palette: p, BlockID: id, PaneW: func() float32 { return w }}
		if f.blocks[id].Kind == "explorer" {
			f.ex.RenderExplorerBlock(o)
		} else {
			f.ex.RenderFilePreviewBlock(o)
		}
	})
}

// set changes something and draws what that makes of the window.
func (w *window) set(change func()) {
	w.c.Do(func() {
		change()
		live.Changed()
	})
	w.Frame()
	w.Frame()
}

func (w *window) again() { w.set(func() {}) }

// settle lets everything that moves come to rest.
func (w *window) settle() {
	w.Advance(400 * time.Millisecond)
	w.Frame()
}

func (w *window) click(label string) {
	w.t.Helper()
	if err := w.Click(label); err != nil {
		w.t.Fatal(err)
	}
	w.Frame()
}

func (w *window) wants(texts ...string) {
	w.t.Helper()
	for _, text := range texts {
		if !w.HasText(text) {
			w.t.Fatalf("%q is not on screen: %v", text, w.Texts())
		}
	}
}

func (w *window) lacks(texts ...string) {
	w.t.Helper()
	for _, text := range texts {
		if w.HasText(text) {
			w.t.Fatalf("%q is on screen: %v", text, strings.Join(w.Texts(), " | "))
		}
	}
}

// part opens a window with a part of what shows fp.
func (f *fakeHost) part(t testing.TB, fp *filePreviewPane, w, h float32, draw func(d *preview)) *window {
	t.Helper()
	return f.open(t, w, h, func(theme *ui.Theme, p kit.Palette) {
		f.drawPart(theme, p, fp, w, draw)
	})
}

func (f *fakeHost) drawPart(theme *ui.Theme, p kit.Palette, fp *filePreviewPane, w float32, draw func(d *preview)) {
	d := &preview{pen: f.ex.pen(PaneOpts{Theme: theme, Palette: p, PaneW: func() float32 { return w }}), fp: fp, id: "part", host: "part"}
	d.tones = f.ex.host.ChatTones(theme, p)
	draw(d)
}

// reads has the pane fp-1 show a file with text, however it came.
func (f *fakeHost) reads(path, text string) *filePreviewPane {
	f.blocks["fp-1"] = BlockRef{ID: "fp-1", Kind: kit.BlockKindFilePreview, ServerID: kit.LocalServerID}
	fp := f.ex.ensureFilePreviewPane("fp-1")
	fp.path = path
	fp.showResult(f.ex, classifyLoadedTextBytes(path, int64(len(text)), fp.modTime, []byte(text), false))
	return fp
}

// same reports whether two pictures of a window show the same.
func same(a, b *image.RGBA) bool { return bytes.Equal(a.Pix, b.Pix) }
