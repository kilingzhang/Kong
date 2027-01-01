package media

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// PictureState says whether a picture of a gallery can be shown.
type PictureState uint8

const (
	PictureReady PictureState = iota
	// PictureLoading is a picture on its way: the preview asks again.
	PictureLoading
	// PictureUnavailable is a picture the preview passes over.
	PictureUnavailable
)

// ImageGallery is the pictures shown together, as those of one message, which
// the preview moves through by scrolling, the arrow keys and the buttons beside
// the picture, or by a finger's swipe on a touch screen.
type ImageGallery struct {
	Index, Count int
	// Open returns how to show picture i. It is called on the UI thread.
	Open func(i int) (ImagePreviewOpenOpts, PictureState)
}

const (
	// galleryScrollTravel is how far a touchpad swipe goes before it moves
	// to the next picture.
	galleryScrollTravel = float32(40)
	// galleryNotchInterval is how often a spinning mouse wheel moves on.
	galleryNotchInterval = 120 * time.Millisecond
	// galleryGestureGap ends a swipe of a touchpad that reports no phases.
	galleryGestureGap = 200 * time.Millisecond
)

// galleryPager turns scrolling into steps through a gallery.
type galleryPager struct {
	travel float32
	// moved is set once a swipe has moved a picture: one swipe moves one.
	moved bool
	last  time.Time
}

// step returns -1 or 1 when ev, at now, moves to the previous or next picture.
func (p *galleryPager) step(ev ui.ScrollEvent, now time.Time) int {
	if ev.Momentum {
		return 0
	}
	switch ev.Phase {
	case ui.ScrollEnded, ui.ScrollCanceled:
		p.travel, p.moved = 0, false
		return 0
	case ui.ScrollBegan:
		p.travel, p.moved = 0, false
	}
	// Up and down, or left and right: whichever way the scroll mostly goes.
	moved := ev.DY
	if sidewaysScroll(ev) {
		moved = ev.DX
	}
	if moved == 0 {
		return 0
	}
	direction := 1
	if moved < 0 {
		direction = -1
	}
	if ev.Phase == ui.ScrollNoPhase {
		if !ev.Precise {
			if !p.last.IsZero() && now.Sub(p.last) < galleryNotchInterval {
				return 0
			}
			p.last = now
			return direction
		}
		if now.Sub(p.last) > galleryGestureGap {
			p.travel, p.moved = 0, false
		}
		p.last = now
	}
	if p.moved {
		return 0
	}
	p.travel += moved
	if max(p.travel, -p.travel) < galleryScrollTravel {
		return 0
	}
	p.moved = true
	return direction
}

func sidewaysScroll(ev ui.ScrollEvent) bool {
	return max(ev.DX, -ev.DX) > max(ev.DY, -ev.DY)
}

// StepImagePreview moves the open preview by delta pictures through its
// gallery, passing over those that cannot be shown and stopping at its ends.
func (ctr *Controller) StepImagePreview(delta int) {
	st := &ctr.ImagePreview
	if !st.Open || st.gallery.Open == nil || delta == 0 {
		return
	}
	from := st.gallery.Index
	if st.awaiting {
		from = st.awaited
	}
	st.awaiting = false
	for i := from + delta; i >= 0 && i < st.gallery.Count; i += delta {
		if i == st.gallery.Index {
			break
		}
		opts, state := st.gallery.Open(i)
		switch state {
		case PictureReady:
			ctr.showGalleryPicture(i, delta, opts)
			return
		case PictureLoading:
			st.awaiting, st.awaited, st.direction = true, i, delta
			ctr.invalidateAll()
			return
		}
	}
	ctr.invalidateAll()
}

// resumeGalleryStep shows the picture a step waits for once it has loaded.
func (ctr *Controller) resumeGalleryStep() {
	st := &ctr.ImagePreview
	if !st.Open || !st.awaiting {
		return
	}
	switch opts, state := st.gallery.Open(st.awaited); state {
	case PictureReady:
		ctr.showGalleryPicture(st.awaited, st.direction, opts)
	case PictureUnavailable:
		ctr.StepImagePreview(st.direction)
	}
}

func (ctr *Controller) showGalleryPicture(index, direction int, opts ImagePreviewOpenOpts) {
	st := &ctr.ImagePreview
	gallery, pager := st.gallery, st.pager
	gallery.Index = index
	opts.Gallery, opts.InSettingsWindow = &gallery, st.InSettingsWindow
	ctr.OpenImagePreview(opts)
	st.pager, st.direction = pager, direction
}

// scrolls has scrolling anywhere, the dimmed surroundings included, move to the
// next picture, except over one zoomed past its view that way, which it pans.
func (lb lightbox) scrolls(backdrop, view ui.Element) {
	c, st := ui.Current(), &lb.ImagePreview
	backdrop.OnScroll(func(ev ui.ScrollEvent) bool {
		if st.gallery.Open == nil || ev.Mods&ui.Ctrl != 0 {
			return false
		}
		r := lb.room()
		pans := r.height > r.viewHeight
		if sidewaysScroll(ev) {
			pans = r.width > r.viewWidth
		}
		if pans && view.LayoutBounds().Contains(ui.Point{X: ev.X, Y: ev.Y}) {
			return false
		}
		if delta := st.pager.step(ev, c.Now()); delta != 0 {
			lb.StepImagePreview(delta)
		}
		return true
	})
}

// keys moves through the gallery with the arrow and page keys.
func (lb lightbox) keys(backdrop ui.Element) {
	for _, key := range [...]ui.Key{ui.KeyDown, ui.KeyRight, ui.KeyPageDown} {
		backdrop.OverlayShortcut(0, key, func() { lb.StepImagePreview(1) })
	}
	for _, key := range [...]ui.Key{ui.KeyUp, ui.KeyLeft, ui.KeyPageUp} {
		backdrop.OverlayShortcut(0, key, func() { lb.StepImagePreview(-1) })
	}
}

// swipes lets a finger drag the picture aside to the next or the previous one,
// as in a photo viewer.
func (lb lightbox) swipes(picture ui.Element) {
	const far = float32(60)
	c, st := ui.Current(), &lb.ImagePreview
	offset, held := ui.NewSignal(ui.Point{}), ui.NewSignal(false)
	picture.Draggable(offset, ui.DraggableOptions{
		Axis: s.Horizontal, Dragging: held, Animation: kit.MobileSheetAnim(),
		Where: func(_, _ float32) bool { return st.Zoom() <= imageFitted },
		Snap: func(at ui.Point) ui.Point {
			switch {
			case at.X <= -far && st.gallery.Index < st.gallery.Count-1:
				return ui.Point{X: -far}
			case at.X >= far && st.gallery.Index > 0:
				return ui.Point{X: far}
			}
			return ui.Point{}
		},
	})
	ui.Watch(func() int {
		at := offset.Get().X
		switch {
		case held.Get():
		case at <= -far:
			return 1
		case at >= far:
			return -1
		}
		return 0
	}, func(step, _ int) {
		if step != 0 {
			lb.StepImagePreview(step)
			live.Changed()
			// A picture still on its way leaves this one in its place.
			c.Post(func() { offset.Set(ui.Point{}) })
		}
	})
}

// arrows puts the previous and next buttons either side of the picture, centered
// in the window's height.
func (lb lightbox) arrows() {
	st := &lb.ImagePreview
	arrow := func(key, label string, delta, turn int, x func() float32, on func() bool) {
		control(key, live.Just(label), arrowSize, arrowSize, on, func() { lb.StepImagePreview(delta) }).
			Style(s.Position(s.Absolute), s.Left(x), s.Top(func() float32 { return (lb.room().winH - arrowSize) / 2 }), s.Radius(arrowSize/2),
				s.BorderWidth(0.5), s.BorderColor(imageLine), s.Background(imagePill), s.Disabled(s.Opacity(0.175))).
			Children(func() {
				kit.WSChevronRightIcon.StandardView(imageWhite).Style(s.Rotate(float32(turn)))
			})
	}
	arrow("codex-image-preview-previous", lb.tx.AgentImagePreviewPrevious(), -1, 180, func() float32 { return lb.room().previousX }, func() bool { return st.gallery.Index > 0 })
	arrow("codex-image-preview-next", lb.tx.AgentImagePreviewNext(), 1, 0, func() float32 { return lb.room().nextX }, func() bool { return st.gallery.Index < st.gallery.Count-1 })
}
