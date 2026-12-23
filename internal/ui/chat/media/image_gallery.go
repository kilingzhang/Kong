package media

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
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

// step returns -1 or 1 when ev moves to the previous or next picture.
func (p *galleryPager) step(ev ui.InputEvent) int {
	if ev.Momentum || ev.MomentumPhase != ui.ScrollPhaseNone {
		return 0
	}
	switch ev.Phase {
	case ui.ScrollPhaseMayBegin, ui.ScrollPhaseEnded, ui.ScrollPhaseCanceled:
		p.travel, p.moved = 0, false
		return 0
	case ui.ScrollPhaseBegan:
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
	if ev.Phase == ui.ScrollPhaseNone {
		if !ev.Precise {
			if !p.last.IsZero() && ev.Time.Sub(p.last) < galleryNotchInterval {
				return 0
			}
			p.last = ev.Time
			return direction
		}
		if ev.Time.Sub(p.last) > galleryGestureGap {
			p.travel, p.moved = 0, false
		}
		p.last = ev.Time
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

func sidewaysScroll(ev ui.InputEvent) bool {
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

// handleGalleryKeys moves through the gallery with the arrow and page keys.
func (ctr *Controller) handleGalleryKeys(backdrop ui.Element) {
	for _, key := range [...]ui.Key{ui.KeyDown, ui.KeyRight, ui.KeyPageDown} {
		if backdrop.OverlayShortcut(0, key) {
			ctr.StepImagePreview(1)
		}
	}
	for _, key := range [...]ui.Key{ui.KeyUp, ui.KeyLeft, ui.KeyPageUp} {
		if backdrop.OverlayShortcut(0, key) {
			ctr.StepImagePreview(-1)
		}
	}
}

// swipeGalleryPicture lets a finger drag the picture aside to the next or the
// previous one, as in a photo viewer.
func (ctr *Controller) swipeGalleryPicture(c *ui.Context, picture ui.Element) {
	const far = float32(60)
	st := &ctr.ImagePreview
	index, count := st.gallery.Index, st.gallery.Count
	picture.Draggable(&st.swipe, ui.DraggableOptions{
		Axis: ui.Horizontal,
		Snap: func(at ui.Point) ui.Point {
			switch {
			case at.X <= -far && index < count-1:
				return ui.Point{X: -far}
			case at.X >= far && index > 0:
				return ui.Point{X: far}
			}
			return ui.Point{}
		},
		Animation: ctr.host.GestureSheetAnim(c),
	})
	if at := st.swipe.X; !picture.Dragging() && max(at, -at) >= far {
		st.swipe = ui.Point{}
		delta := 1
		if at > 0 {
			delta = -1
		}
		ctr.StepImagePreview(delta)
	}
}

// renderGalleryArrows puts the previous and next buttons at previousX and nextX,
// either side of the picture, centered in the window's height.
func (ctr *Controller) renderGalleryArrows(c *ui.Context, tx locales.Messages, size, previousX, nextX, windowH float32) {
	st := &ctr.ImagePreview
	index, count := st.gallery.Index, st.gallery.Count
	top := (windowH - size) / 2
	arrow := func(key, label string, delta, turn int, enabled bool) ui.Element {
		btn := imagePreviewControl(c, key, label, size, size, enabled, func() { ctr.StepImagePreview(delta) }).
			Absolute().Top(top).Radius(size/2).Border(0.5, ui.RGBA(255, 255, 255, 0.14))
		// The control's own shade shows hovering and pressing.
		if !btn.Pressed() && !kit.TouchHover(c, btn) {
			btn.Background(ui.RGBA(18, 18, 22, 0.72))
		}
		if !enabled {
			btn.Opacity(0.35)
		}
		btn.Children(func() {
			kit.WSChevronRightIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.94)).Rotate(float32(turn))
		})
		return btn
	}
	arrow("codex-image-preview-previous", tx.AgentImagePreviewPrevious(), -1, 180, index > 0).Left(previousX)
	arrow("codex-image-preview-next", tx.AgentImagePreviewNext(), 1, 0, index < count-1).Left(nextX)
}
