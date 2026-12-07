package remotedesktop

import (
	"github.com/egoist/mygo"

	"kong/internal/ui/kit"
)

const (
	// WindowMinWidth and WindowMinHeight bound the full dedicated window. A
	// narrower one would clip the host's name out of the toolbar; a shorter one
	// would count as a phone viewport, and its menus as sheets.
	WindowMinWidth  = 760
	WindowMinHeight = kit.ShortViewportHeight

	rdMiniMinWidth  = 280
	rdMiniMinHeight = 150
	rdMiniMaxWidth  = 400
	rdMiniMaxHeight = 300
	rdMiniMargin    = 16

	// rdToolbarHeight is the full window's bar above the remote screen.
	rdToolbarHeight = 40
)

// rdWindow is the part of *mygo.Window that rdMiniWindow drives.
type rdWindow interface {
	IsDestroyed() bool
	IsFullScreen() bool
	SetFullScreen(bool)
	OnEnterFullScreen(func()) func()
	OnLeaveFullScreen(func()) func()
	OnShow(func()) func()
	Hide()
	Bounds() mygo.Rectangle
	SetBounds(mygo.Rectangle)
	SetMinimumSize(width, height int)
	SetAspectRatio(float64)
	IsAlwaysOnTop() bool
	SetAlwaysOnTop(bool)
	SetVisibleOnAllWorkspaces(bool)
	SetMaximizable(bool)
}

// rdMiniWindow turns the dedicated window into the mini monitor and back, and
// puts it away to the background.
//
// A full screen window is never resized or hidden: macOS would leave its Space
// black. It leaves full screen first, and returns to it when the mini monitor
// closes or the window shows again.
type rdMiniWindow struct {
	workArea func(mygo.Rectangle) mygo.Rectangle

	win              rdWindow
	unbind           []func()
	want, small      bool
	hiding           bool
	transitioning    bool
	backToFullScreen bool
	onTop            bool
	frameW, frameH   int
	normal           mygo.Rectangle
	// last is where the user left the mini monitor, kept across windows.
	last mygo.Rectangle
}

func (m *rdMiniWindow) enter(win rdWindow, frameW, frameH int) {
	m.bind(win)
	m.want, m.hiding, m.frameW, m.frameH = true, false, frameW, frameH
	m.apply()
}

func (m *rdMiniWindow) exit() {
	m.want = false
	m.apply()
}

// hide puts the window away, as the normal window it was.
func (m *rdMiniWindow) hide(win rdWindow) {
	m.bind(win)
	m.want, m.hiding = false, true
	m.apply()
}

// fit reshapes the mini monitor when the remote screen changes shape.
func (m *rdMiniWindow) fit(frameW, frameH int) {
	if frameW <= 0 || frameH <= 0 || rdSameShape(frameW, frameH, m.frameW, m.frameH) {
		return
	}
	m.frameW, m.frameH = frameW, frameH
	if m.small && m.want && !m.transitioning && !m.win.IsDestroyed() && !m.win.IsFullScreen() {
		m.last = m.win.Bounds()
		m.place()
	}
}

// beforeClose gives a window about to close its normal bounds back, so that
// those, not the mini monitor's, are what it opens with next time.
func (m *rdMiniWindow) beforeClose() {
	m.want, m.backToFullScreen = false, false
	if !m.small || m.win.IsDestroyed() || m.win.IsFullScreen() {
		return
	}
	m.win.Hide()
	m.expand()
}

func (m *rdMiniWindow) bind(win rdWindow) {
	if m.win == win {
		return
	}
	for _, off := range m.unbind {
		off()
	}
	*m = rdMiniWindow{workArea: m.workArea, last: m.last, win: win}
	settled := func() {
		m.transitioning = false
		m.apply()
	}
	shown := func() {
		m.hiding = false
		m.apply()
	}
	m.unbind = []func(){win.OnEnterFullScreen(settled), win.OnLeaveFullScreen(settled), win.OnShow(shown)}
}

func (m *rdMiniWindow) apply() {
	if m.win == nil || m.win.IsDestroyed() || m.transitioning {
		return
	}
	if (m.hiding || m.want != m.small) && m.win.IsFullScreen() {
		m.backToFullScreen = true
		m.setFullScreen(false)
		return
	}
	switch {
	case m.want && !m.small:
		m.shrink()
	case !m.want && m.small:
		m.expand()
	}
	if m.hiding {
		m.win.Hide()
		return
	}
	if !m.want && m.backToFullScreen {
		m.backToFullScreen = false
		if !m.win.IsFullScreen() {
			m.setFullScreen(true)
		}
	}
}

func (m *rdMiniWindow) setFullScreen(v bool) {
	m.transitioning = true
	m.win.SetFullScreen(v)
}

func (m *rdMiniWindow) shrink() {
	m.normal = m.win.Bounds()
	m.onTop = m.win.IsAlwaysOnTop()
	m.small = true
	m.win.SetMinimumSize(rdMiniMinWidth, rdMiniMinHeight)
	m.win.SetMaximizable(false)
	m.win.SetAlwaysOnTop(true)
	m.win.SetVisibleOnAllWorkspaces(true)
	m.place()
}

func (m *rdMiniWindow) place() {
	around := m.normal
	if m.last.Width > 0 {
		around = m.last
	}
	frame := rdMiniFrame(m.frameW, m.frameH, m.workArea(around), m.last)
	m.win.SetAspectRatio(0)
	m.win.SetBounds(frame)
	m.win.SetAspectRatio(float64(frame.Width) / float64(frame.Height))
}

func (m *rdMiniWindow) expand() {
	m.last = m.win.Bounds()
	m.small = false
	m.win.SetAspectRatio(0)
	m.win.SetVisibleOnAllWorkspaces(false)
	m.win.SetAlwaysOnTop(m.onTop)
	m.win.SetMaximizable(true)
	m.win.SetMinimumSize(WindowMinWidth, WindowMinHeight)
	m.win.SetBounds(m.normal)
}

// rdMiniFrame places the mini monitor in work: shaped like the remote screen, so
// no black bars show, where and as wide as the user last left it, or else in the
// top right corner.
func rdMiniFrame(frameW, frameH int, work, last mygo.Rectangle) mygo.Rectangle {
	if frameW <= 0 || frameH <= 0 {
		frameW, frameH = 16, 10
	}
	w := rdMiniMaxWidth
	if last.Width > 0 {
		w = last.Width
	}
	h := (w*frameH + frameW/2) / frameW
	if last.Width <= 0 && h > rdMiniMaxHeight {
		h = rdMiniMaxHeight
		w = (h*frameW + frameH/2) / frameH
	}
	w = max(rdMiniMinWidth, min(w, work.Width-2*rdMiniMargin))
	h = max(rdMiniMinHeight, min(h, work.Height-2*rdMiniMargin))
	x, y := work.X+work.Width-w-rdMiniMargin, work.Y+rdMiniMargin
	if last.Width > 0 {
		x, y = last.X, last.Y
	}
	return rdKeepInside(mygo.Rectangle{X: x, Y: y, Width: w, Height: h}, work)
}

// rdSameShape reports whether two frame sizes have one aspect ratio, within 2%:
// a stream scaled down rounds its sides a little differently.
func rdSameShape(w1, h1, w2, h2 int) bool {
	d := w1*h2 - w2*h1
	return w2 > 0 && h2 > 0 && max(d, -d)*50 <= w2*h1
}

// AspectWindowFrame reshapes the full window to the remote screen below its
// toolbar, so that no black bars show: as wide as it is now, around the same
// center, and within work. It reports false for a shape not worth following.
func AspectWindowFrame(cur, work mygo.Rectangle, frameW, frameH int) (mygo.Rectangle, bool) {
	if frameW <= 0 || frameH <= 0 || frameW > 4*frameH || frameH > 2*frameW {
		return cur, false
	}
	w := min(cur.Width, work.Width)
	if w < 760 {
		w = min(1180, work.Width)
	}
	h := (w*frameH + frameW/2) / frameW
	if maxH := work.Height - rdToolbarHeight; h > maxH {
		h = maxH
		w = (h*frameW + frameH/2) / frameH
	}
	w = max(w, WindowMinWidth)
	h = max(h, WindowMinHeight-rdToolbarHeight) + rdToolbarHeight
	next := mygo.Rectangle{X: cur.X + (cur.Width-w)/2, Y: cur.Y + (cur.Height-h)/2, Width: w, Height: h}
	return rdKeepInside(next, work), true
}

// rdKeepInside moves r, without resizing it, as far into area as it fits.
func rdKeepInside(r, area mygo.Rectangle) mygo.Rectangle {
	r.X = max(area.X, min(r.X, area.X+area.Width-r.Width))
	r.Y = max(area.Y, min(r.Y, area.Y+area.Height-r.Height))
	return r
}
