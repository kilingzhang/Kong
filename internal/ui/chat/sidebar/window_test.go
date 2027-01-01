package sidebar

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// inside runs fn as a handler of the window made last does.
func inside(fn func()) { lastWindow.Do(fn) }

var lastWindow *ui.Context

// inWindow shows draw as the app's window does, without motion and with what
// look sets.
func inWindow(draw func(p kit.Palette), look ...func()) func() {
	return func() {
		lastWindow = ui.Current()
		kit.InLook(func() {
			kit.SetMotionContext(kit.MotionOff)
			for _, set := range look {
				set()
			}
		}, func() { draw(kit.Colors(kit.IsDark())) })
	}
}

// onSidebar draws the list on the ground of the sidebar, as wide as width says.
func onSidebar(ctrl *Controller, p kit.Palette, width s.Attr) {
	ui.Box().Style(width, s.Height(s.Fill), s.Background(p.SurfaceSubtle)).Children(func() {
		ctrl.RenderBody(p, live.Just(float32(10)))
	})
}

// listed has the list fill the window.
func listed(ctrl *Controller, look ...func()) func() {
	return inWindow(func(p kit.Palette) { onSidebar(ctrl, p, wide) }, look...)
}

// besideChat has the list beside the pane of a chat, with over above both.
func besideChat(ctrl *Controller, over ...func(p kit.Palette)) func() {
	return inWindow(func(p kit.Palette) {
		ui.Row().Style(wide, s.Height(s.Fill), s.Align(s.Stretch), s.Background(p.Canvas)).Children(func() {
			onSidebar(ctrl, p, s.Width(288))
			ui.Box().Style(s.Width(.5), s.Background(p.Border.Alpha(.75)))
			ui.Box().Style(takes)
		})
		for _, draw := range over {
			draw(p)
		}
	})
}

// window is a window of the app at the time it is now.
func window(view func(), w, h float32) *ui.Tester {
	return ui.NewTesterWith(view, w, h, ui.TesterOptions{Now: time.Now()})
}

func middleOf(r ui.Rect) ui.Point { return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2} }

// saveSidebarSnapshot keeps a picture of the window where the tests are asked to.
func saveSidebarSnapshot(t *testing.T, name string, tt *ui.Tester) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("create snapshot %s: %v", name, err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode snapshot %s: %v", name, err)
	}
}
