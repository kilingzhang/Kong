package remotedesktop

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// What shows of a picture taken of an app's window: a small card for a few
// seconds, then the words that it was sent, and the view that cuts it.

const (
	rdShotEdge = float32(12)
	// rdCropTopH is the bar above the picture that is being cut, whose words
	// stand clear of the camera.
	rdCropTopH  = float32(54)
	rdCropTopIn = float32(14)
)

// rdShotCard is the ground of the card and of the words over the picture.
func rdShotCard() s.Attr {
	return s.Of(s.Radius(14), s.Background(s.RGBA(18, 20, 26, .88)), rdRim(rdWhite.Alpha(.16)), s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, .5)}))
}

func (r *Controller) renderRDShot(p kit.Palette, tx locales.Messages, st *remoteDesktopState) {
	shot := &st.appShot
	live.Show(func() bool { return shot.appShotCropping && shot.appShotBmp != nil }, func() { r.renderRDCrop(p, tx, st) }, func() {
		live.Show(func() bool { return shot.appShotBmp != nil }, func() { r.renderRDShotCard(p, tx, st) }, func() {
			live.Show(func() bool { return shot.appShotNotice != "" }, func() {
				ui.Row().Key("rd-snug-shot-notice").IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(16), s.Right(16), s.Bottom(rdShotEdge), s.Justify(s.Center)).Children(func() {
					ui.Row().Style(s.Padding(9, 14), s.Gap(8), rdShotCard()).Children(func() {
						kit.RenderStatusDot(8, live.Of(func() s.Color {
							if shot.appShotNoticeIsErr {
								return p.Danger
							}
							return p.Success
						}))
						ui.Text(live.Of(func() string { return shot.appShotNotice })).Style(rdWords(kit.FontBody, kit.WeightStrong, rdWhite))
					})
				})
			})
		})
	})
}

// rdShotSender is the button that hands the picture to the agent of the chat. cut
// says that only the chosen part goes.
type rdShotSender struct {
	key          string
	h, pad, text float32
	cut          bool
}

func (r *Controller) rdShotSend(p kit.Palette, tx locales.Messages, st *remoteDesktopState, b rdShotSender) {
	ui.ButtonBase().Key(b.key).Label(tx.MobileRDSnapshotSendToAgent()).Style(s.Height(b.h), s.Padding(0, b.pad), s.Radius(10), rdCenter(), s.NoShrink(true), s.Background(p.Accent), rdInk(b.text, kit.WeightStrong, p.AccentOnSolid)).
		OnClick(func() {
			kit.PlayTouchHapticSelection()
			r.dispatchAppSnapshotToAgent(st, tx, b.cut)
		}).Children(func() { rdLabel(tx.MobileRDSnapshotSendToAgent()) })
}

func (r *Controller) renderRDShotCard(p kit.Palette, tx locales.Messages, st *remoteDesktopState) {
	c, shot := ui.Current(), &st.appShot
	ui.Row().Key("rd-snug-shot-card").Style(s.Position(s.Absolute), s.Left(rdShotEdge), s.Bottom(rdShotEdge), s.Padding(6, 8, 6, 6), s.Gap(8), rdShotCard(),
		s.MaxWidth(func() float32 { return max(220, c.Size().Get().Width-2*rdShotEdge) })).Children(func() {
		ui.ButtonBase().Key("rd-snug-shot-thumb").Label(tx.RemoteDesktopAppSnapshotTapToCrop()).Style(s.Shrink(1), s.MinWidth(0), s.Padding(2, 4), s.Radius(10), s.Gap(10), s.Align(s.Center)).OnClick(func() {
			kit.PlayTouchHapticSelection()
			shot.appShotGen++ // it does not go while it is being cut
			shot.appShotCropping = true
			shot.appShotCropRect = rdCropRect{W: 1, H: 1}
		}).Children(func() {
			ui.Box().Style(rdSize(44, 44), s.Radius(8), s.Overflow(s.Clip), s.Background(s.Hex("#000000")), s.NoShrink(true)).Children(func() {
				ui.Image(live.Of(func() ui.ImageSource { return shot.appShotBmp })).Fit(ui.Cover).Style(rdFill())
			})
			ui.Column().Style(s.Shrink(1), s.MinWidth(0), s.Gap(2), s.Align(s.Start)).Children(func() {
				ui.Text(tx.RemoteDesktopAppSnapshotCopied()).Style(rdWords(kit.FontBody, kit.WeightStrong, rdWhite), s.MaxWidth(s.Fill), s.Ellipsis("…"))
				ui.Text(tx.RemoteDesktopAppSnapshotTapToCrop()).Style(rdWords(kit.FontLabel, kit.WeightMedium, rdWhite.Alpha(.72)), s.MaxWidth(s.Fill), s.Ellipsis("…"))
			})
		})
		r.rdShotSend(p, tx, st, rdShotSender{key: "rd-snug-shot-send-agent", h: 34, pad: 12, text: kit.FontBody})
	})
}

// shotPlace is where the whole picture stands in the view that cuts it.
func (st *remoteDesktopState) shotPlace(view ui.Size) rdCropRect {
	const margin = float32(22)
	top := rdCropTopH + 8
	return rdCropFittedRect(float64(st.appShot.appShotW), float64(st.appShot.appShotH), rdCropRect{
		X: float64(margin), Y: float64(top), W: float64(max(40, view.Width-2*margin)), H: float64(max(40, view.Height-top-margin)),
	})
}

func rdCropBox(r rdCropRect) ui.Rect {
	return ui.Rect{X: float32(r.X), Y: float32(r.Y), W: float32(r.W), H: float32(r.H)}
}

// renderRDCrop shows the picture with a frame over it that the user draws in
// from its corners and sides.
func (r *Controller) renderRDCrop(p kit.Palette, tx locales.Messages, st *remoteDesktopState) {
	c, shot := ui.Current(), &st.appShot
	page := ui.Box().Key("rd-snug-crop-root").Style(rdCover(), s.Background(s.Hex("#000000")))
	place := live.Memo(func() rdCropRect {
		view := page.Size().Get()
		if view.Width <= 0 || view.Height <= 0 {
			view = c.Size().Get()
		}
		return st.shotPlace(view)
	})
	frame := func() rdCropRect { return rdCropViewRect(shot.appShotCropRect, place()) }
	at := func(of func(ui.Rect) float32) func() float32 {
		return func() float32 { return of(rdCropBox(place())) }
	}
	page.Children(func() {
		ui.Image(live.Of(func() ui.ImageSource { return shot.appShotBmp })).Fit(ui.FillBox).Key("rd-crop-img").Style(s.Position(s.Absolute),
			s.Left(at(func(r ui.Rect) float32 { return r.X })), s.Top(at(func(r ui.Rect) float32 { return r.Y })),
			s.Width(at(func(r ui.Rect) float32 { return r.W })), s.Height(at(func(r ui.Rect) float32 { return r.H })))

		hands := ui.Box().Key("rd-crop-gesture").Style(rdCover())
		hands.Draw(func(pt *ui.Painter, all ui.Rect) { drawRDCropFrame(pt, all, rdCropBox(ui.Untrack(frame))) })
		ui.Watch(live.Of(frame), func(_, _ rdCropRect) { hands.Repaint() })
		var held struct {
			by    rdCropHandle
			frame rdCropRect
			at    ui.Point
		}
		hands.DragAxis().OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				held.frame, held.at = frame(), ui.Point{X: ev.X, Y: ev.Y}
				held.by = rdCropHitHandle(float64(ev.X), float64(ev.Y), held.frame, 34)
			case ui.PointerMove:
				if held.by != rdCropHandleNone {
					moved := rdCropResize(held.frame, held.by, float64(ev.X-held.at.X), float64(ev.Y-held.at.Y), place(), 44)
					shot.appShotCropRect = rdCropUnitRect(moved, place())
				}
			default:
				held.by = rdCropHandleNone
			}
		})

		ui.Row().Key("rd-crop-topbar").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Height(rdCropTopH), s.Padding(rdCropTopIn, 16, 4, 16), s.Gap(8), s.Background(s.RGBA(0, 0, 0, .65))).Children(func() {
			button := func(key, label string, look s.Attr, press func()) {
				ui.ButtonBase().Key(key).Label(label).Style(s.Height(36), s.Padding(0, 12), s.Radius(10), rdCenter(), s.NoShrink(true), look).OnClick(press).Children(func() { rdLabel(label) })
			}
			button("rd-crop-cancel", tx.RemoteDesktopAppConfirmCancel(), rdInk(kit.FontHeading, kit.WeightMedium, rdWhite), func() {
				kit.PlayTouchHapticLight()
				shot.appShotCropping = false
				shot.appShotGen++
				r.remoteDesktopScheduleShotExpire(st.gen, shot.appShotGen, 5*time.Second)
			})
			ui.Box().Style(s.Grow(1))
			button("rd-crop-done", tx.RemoteDesktopAppSnapshotCropDone(), s.Of(s.Background(rdWhite.Alpha(.18)), rdRim(rdWhite.Alpha(.24)), rdInk(kit.FontReading, kit.WeightStrong, rdWhite)), func() {
				kit.PlayTouchHapticSelection()
				r.remoteDesktopFinishAppCrop()
			})
			r.rdShotSend(p, tx, st, rdShotSender{key: "rd-crop-send-agent", h: 36, pad: 14, text: kit.FontReading, cut: true})
		})
	})
}

// drawRDCropFrame darkens what is cut away, and draws the frame with its
// corners and the marks in the middle of its sides.
func drawRDCropFrame(pt *ui.Painter, all, frame ui.Rect) {
	x, y, w, h := all.X+frame.X, all.Y+frame.Y, frame.W, frame.H
	dim := s.RGBA(0, 0, 0, .56)
	for _, r := range []ui.Rect{
		{X: all.X, Y: all.Y, W: all.W, H: y - all.Y},
		{X: all.X, Y: y + h, W: all.W, H: all.Y + all.H - y - h},
		{X: all.X, Y: y, W: x - all.X, H: h},
		{X: x + w, Y: y, W: all.X + all.W - x - w, H: h},
	} {
		if r.W > 0 && r.H > 0 {
			pt.Fill(r, dim, 0)
		}
	}
	box := ui.Rect{X: x, Y: y, W: w, H: h}
	pt.Shadow(box, 0, 0, 0, 2, 0, s.RGBA(0, 0, 0, .45))
	pt.Border(box, rdWhite.Alpha(.92), 1.5, 0)

	const thick = float32(3.5)
	arm := min(20, w/3, h/3)
	across, down := min(20, w/4), min(20, h/4)
	left, right, top, low := x-1, x+w+1, y-1, y+h+1
	for _, r := range []ui.Rect{
		{X: left, Y: top, W: arm, H: thick}, {X: left, Y: top, W: thick, H: arm},
		{X: right - arm, Y: top, W: arm, H: thick}, {X: right - thick, Y: top, W: thick, H: arm},
		{X: left, Y: low - thick, W: arm, H: thick}, {X: left, Y: low - arm, W: thick, H: arm},
		{X: right - arm, Y: low - thick, W: arm, H: thick}, {X: right - thick, Y: low - arm, W: thick, H: arm},
		{X: x + (w-across)/2, Y: top, W: across, H: thick}, {X: x + (w-across)/2, Y: low - thick, W: across, H: thick},
		{X: left, Y: y + (h-down)/2, W: thick, H: down}, {X: right - thick, Y: y + (h-down)/2, W: thick, H: down},
	} {
		pt.Shadow(r, 1.5, 0, 0, 2, 0, s.RGBA(0, 0, 0, .55))
		pt.Fill(r, rdWhite, 1.5)
	}
}
