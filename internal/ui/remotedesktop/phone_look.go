package remotedesktop

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/live"
)

// On an upright phone a computer's whole screen is too small to read, so it is
// drawn twice: whole and small on top, and below it the part around a point at
// reading size. The iPhone's video layer (ViewIOS.swift) draws both by the
// same rules; this file is for pictures drawn by Kong itself.

const (
	rdLookGap = float32(8)
	// rdLookMinPart is the least height the part at reading size needs.
	rdLookMinPart = float32(160)
	// rdLookReading is how many points of the phone one point of the computer
	// takes in it.
	rdLookReading = 1.22
	rdLookMinZoom = 1.6
	rdLookMaxZoom = 10.0
)

// rdLookLayout places both pictures in the space the computer's picture has.
type rdLookLayout struct {
	whole ui.Rect // empty while the keyboard takes its room
	part  ui.Rect
}

func rdLookLayoutFor(w, h float32, frameW, frameH int, typing bool) (rdLookLayout, bool) {
	if w <= 0 || h <= 0 || frameH <= 0 || frameW <= frameH {
		return rdLookLayout{}, false
	}
	if typing {
		return rdLookLayout{part: ui.Rect{W: w, H: h}}, true
	}
	wholeH := w * float32(frameH) / float32(frameW)
	if h-wholeH-rdLookGap < rdLookMinPart {
		return rdLookLayout{}, false
	}
	return rdLookLayout{
		whole: ui.Rect{W: w, H: wholeH},
		part:  ui.Rect{Y: wholeH + rdLookGap, W: w, H: h - wholeH - rdLookGap},
	}, true
}

// lookWanted reports whether the whole computer shows on an upright phone.
func (r *Controller) lookWanted(st *remoteDesktopState) bool {
	return st.phone.upright && st.target.Kind == "display" && !r.remoteDesktopIsAppMode(st) &&
		!st.appLib.miniMonitor.active && !r.host.IsDesktopPlatform()
}

func (r *Controller) lookLayout(st *remoteDesktopState, w, h float32) (rdLookLayout, bool) {
	if !r.lookWanted(st) {
		return rdLookLayout{}, false
	}
	return rdLookLayoutFor(w, h, st.decoder.frameW, st.decoder.frameH, st.softKB.keyboardOpen)
}

// rdLookZoom is how much larger than the whole picture the part is drawn.
func rdLookZoom(displayW int, viewW float32) float64 {
	if displayW <= 0 || viewW <= 0 {
		return 4
	}
	return min(max(rdLookReading*float64(displayW)/float64(viewW), rdLookMinZoom), rdLookMaxZoom)
}

// rdLookPan is the pan that brings a point of the picture to the middle of the
// part's view, as far as the picture's edges allow.
func rdLookPan(x, y, zoom float64, view ui.Rect, frameW, frameH int) (float64, float64) {
	_, _, fitW, fitH := remoteDesktopLetterbox(view.W, view.H, frameW, frameH)
	if fitW <= 0 || fitH <= 0 {
		return 0, 0
	}
	along := func(at float64, fit, size float32) float64 {
		span := float64(fit) * zoom / float64(size)
		most := max(0, (span-1)/2)
		return min(max((0.5-at)*span, -most), most)
	}
	return along(x, fitW, view.W), along(y, fitH, view.H)
}

// rdLookFrame is the part's place in the whole picture, in that picture's own
// points.
func rdLookFrame(lay rdLookLayout, zoom, panX, panY float64, frameW, frameH int) ui.Rect {
	_, _, fitW, fitH := remoteDesktopLetterbox(lay.part.W, lay.part.H, frameW, frameH)
	if fitW <= 0 || fitH <= 0 || zoom <= 0 {
		return ui.Rect{}
	}
	along := func(pan float64, fit, size, whole float32) (float32, float32) {
		span := float64(fit) * zoom / float64(size)
		share := min(1, 1/span)
		mid := 0.5 - pan/span
		return float32(mid-share/2) * whole, float32(share) * whole
	}
	x, w := along(panX, fitW, lay.part.W, lay.whole.W)
	y, h := along(panY, fitH, lay.part.H, lay.whole.H)
	return ui.Rect{X: x, Y: y, W: w, H: h}
}

// syncLook brings the part at reading size to a sensible place when another
// screen comes up, and puts the picture back to its whole size when the two
// pictures give way to one.
func (r *Controller) syncLook(st *remoteDesktopState, w, h float32) {
	lay, on := r.lookLayout(st, w, h)
	if !on {
		if st.phone.lookKey != "" {
			st.phone.lookKey = ""
			r.syncRemoteDesktopNativeInteraction()
			r.remoteDesktopSetViewport(1, 0, 0)
		}
		return
	}
	key := fmt.Sprintf("%d/%.2f", st.target.DisplayID, float64(st.decoder.frameW)/float64(st.decoder.frameH))
	if st.phone.lookKey != key {
		st.phone.lookKey, st.phone.lookView = key, lay.part
		r.syncRemoteDesktopNativeInteraction()
		x, y := rdLookStart(st)
		r.remoteDesktopLookAt(st, x, y)
	} else if st.phone.lookView != lay.part {
		prev := st.phone.lookView
		st.phone.lookView = lay.part
		if st.surface == nil {
			// The same place stays in the middle in a view of another height.
			span := func(size float32, fit float32) float64 { return float64(fit) * st.zoom / float64(size) }
			_, _, pw, ph := remoteDesktopLetterbox(prev.W, prev.H, st.decoder.frameW, st.decoder.frameH)
			r.setLook(st, 0.5-st.softKB.panX/span(prev.W, pw), 0.5-st.softKB.panY/span(prev.H, ph), st.zoom)
			r.keepTypingInLook(st)
		}
	}
	r.lookAtAskingWindow(st)
}

// rdLookStart is the middle of the window in front, where the user most likely
// wants to look first.
func rdLookStart(st *remoteDesktopState) (float64, float64) {
	shown, ok := rdDisplayByID(st.displays, st.target.DisplayID)
	if !ok || shown.Width <= 0 || shown.Height <= 0 {
		return 0.5, 0.5
	}
	for _, w := range st.windows {
		if w.Width < 80 || w.Height < 60 || w.Minimized || !w.IsOnScreen || rdIsSystemDaemonWindow(w) || !rdWindowOn(w, shown) {
			continue
		}
		if w.Asking {
			st.phone.askingSeen = w.ID
		}
		return (w.X + float64(w.Width)/2 - shown.X) / float64(shown.Width),
			(w.Y + float64(w.Height)/2 - shown.Y) / float64(shown.Height)
	}
	return 0.5, 0.5
}

// remoteDesktopLookAt shows the part of the computer around a point at reading
// size.
func (r *Controller) remoteDesktopLookAt(st *remoteDesktopState, x, y float64) {
	w := st.phone.lookView.W
	displayW := st.decoder.frameW / 2
	if shown, ok := rdDisplayByID(st.displays, st.target.DisplayID); ok && shown.Width > 0 {
		displayW = shown.Width
	}
	r.setLook(st, x, y, rdLookZoom(displayW, w))
}

func (r *Controller) setLook(st *remoteDesktopState, x, y, zoom float64) {
	x, y = remoteDesktopClamp01(x), remoteDesktopClamp01(y)
	zoom = min(max(zoom, 1), rdLookMaxZoom)
	st.zoom = zoom
	st.softKB.panX, st.softKB.panY = rdLookPan(x, y, zoom, st.phone.lookView, st.decoder.frameW, st.decoder.frameH)
	if st.svc != nil && st.usesNativeVideoSurface() {
		_ = st.svc.LookAt(x, y, zoom)
	}
}

// keepTypingInLook moves the part at reading size to the place of the next
// letter once that place is out of sight or close to it. The iPhone's video
// layer does the same by itself.
func (r *Controller) keepTypingInLook(st *remoteDesktopState) {
	f, view := &st.phone.field, st.phone.lookView
	if st.surface != nil || st.phone.lookKey == "" || !st.softKB.keyboardOpen || !f.known {
		return
	}
	const margin = float32(28)
	view.X, view.Y = 0, 0
	x, y, ok := remoteDesktopPointToView(f.x, f.y, rdViewportTransform{
		view: view, frameW: st.decoder.frameW, frameH: st.decoder.frameH, zoom: max(1, st.zoom), panX: st.softKB.panX, panY: st.softKB.panY,
	})
	if ok && (x < margin || y < margin || x > view.W-margin || y > view.H-margin) {
		r.setLook(st, f.x, f.y, st.zoom)
	}
}

// panPicture moves the picture under the finger, as far as its edges allow.
func (r *Controller) panPicture(st *remoteDesktopState, view ui.Rect, dx, dy float32) {
	if view.W <= 0 || view.H <= 0 {
		return
	}
	panX, panY := st.softKB.panX+float64(dx/view.W), st.softKB.panY+float64(dy/view.H)
	if st.phone.lookKey == "" {
		r.remoteDesktopSetViewport(st.zoom, panX, panY)
		return
	}
	_, _, fitW, fitH := remoteDesktopLetterbox(view.W, view.H, st.decoder.frameW, st.decoder.frameH)
	mostX := max(0, (float64(fitW)*st.zoom/float64(view.W)-1)/2)
	mostY := max(0, (float64(fitH)*st.zoom/float64(view.H)-1)/2)
	st.softKB.panX, st.softKB.panY = min(max(panX, -mostX), mostX), min(max(panY, -mostY), mostY)
}

// renderLook draws both pictures from one bitmap.
func (r *Controller) renderLook(st *remoteDesktopState, layout func() rdLookLayout, bmp *ui.Bitmap) {
	at := live.Memo(layout)
	live.Show(func() bool { return at().whole.H > 0 }, func() {
		frame := live.Memo(func() ui.Rect {
			return rdLookFrame(at(), max(1, st.zoom), st.softKB.panX, st.softKB.panY, st.decoder.frameW, st.decoder.frameH)
		})
		ui.Box().Key("rd-look-whole").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Overflow(s.Clip), live.Style(func() s.Attr { return rdSize(at().whole.W, at().whole.H) })).Children(func() {
			ui.Image(bmp).Fit(ui.FillBox).Style(rdFill())
			ui.Box().Key("rd-look-frame").IgnoreInput(true).Style(s.Position(s.Absolute), live.Style(func() s.Attr {
				f := frame()
				return s.Of(s.Left(f.X), s.Top(f.Y), rdSize(f.W, f.H))
			}), s.Radius(5), s.BorderWidth(2.5), s.BorderColor(rdWhite), s.Shadow(s.BoxShadow{Blur: 9, Color: s.RGBA(0, 0, 0, 0.7)}))
		})
	})
	ui.Box().Key("rd-look-part").Style(s.Position(s.Absolute), s.Overflow(s.Clip), live.Style(func() s.Attr {
		part := at().part
		return s.Of(s.Left(part.X), s.Top(part.Y), rdSize(part.W, part.H))
	})).Children(func() {
		ui.Image(bmp).Fit(ui.FillBox).Style(s.Position(s.Absolute), live.Style(func() s.Attr {
			part := at().part
			x, y, w, h := remoteDesktopLetterbox(part.W, part.H, st.decoder.frameW, st.decoder.frameH)
			zoom, midX, midY := float32(max(1, st.zoom)), part.W/2, part.H/2
			return s.Of(s.Left((x-midX)*zoom+midX+float32(st.softKB.panX)*part.W), s.Top((y-midY)*zoom+midY+float32(st.softKB.panY)*part.H), rdSize(w*zoom, h*zoom))
		}))
	})
}

// lookPart returns the view in which the picture under a point of the canvas is
// drawn, and how far down in it the point lies. There is none over the whole
// picture, which only a finger that picks a part acts on.
func (r *Controller) lookPart(st *remoteDesktopState, y float32, view ui.Rect) (ui.Rect, float32, bool) {
	lay, on := r.lookLayout(st, view.W, view.H)
	switch {
	case !on:
		return view, y, true
	case y < lay.whole.H:
		return view, y, false
	}
	return ui.Rect{W: lay.part.W, H: lay.part.H}, y - lay.part.Y, true
}

// lookPress takes a press on the whole picture, which picks the part to look
// at. For any other it returns the press as it is in the part's view.
func (r *Controller) lookPress(st *remoteDesktopState, ev rdPointer, view ui.Rect) (rdPointer, ui.Rect, bool) {
	lay, on := r.lookLayout(st, view.W, view.H)
	if !on {
		return ev, view, false
	}
	if ev.Kind == ui.PointerPress {
		st.phone.lookPicking = ev.Y < lay.whole.H
	}
	if st.phone.lookPicking {
		if ev.Button != rdNoButton && lay.whole.H > 0 {
			r.setLook(st, float64(ev.X/lay.whole.W), float64(ev.Y/lay.whole.H), st.zoom)
		}
		if ev.Kind != ui.PointerPress && ev.Kind != ui.PointerMove {
			st.phone.lookPicking = false
		}
		return ev, view, true
	}
	ev.Y -= lay.part.Y
	return ev, ui.Rect{W: lay.part.W, H: lay.part.H}, false
}

// rdDisplayTitle names one of a computer's screens.
func rdDisplayTitle(d kongproto.RemoteHostDisplay, fallback string) string {
	if d.Name != "" {
		return d.Name
	}
	return fallback
}
