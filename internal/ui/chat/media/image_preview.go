package media

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// ImagePreviewState holds the active workspace image lightbox state.
type ImagePreviewState struct {
	Open             bool
	InSettingsWindow bool
	Src              ui.ImageSource
	Label            string
	Width            int
	Height           int
	Size             int64
	GIFPlayer        *ui.VideoPlayer
	cancelGIF        context.CancelFunc
	cancelFullRes    context.CancelFunc
	ownsFullRes      bool
	EditTarget       *EditTarget
	// file is the picture as the user can save it.
	file kit.FileToSave
	// look is how the user looks at the picture, anew for each one.
	look *pictureLook

	// gallery is the pictures shown with this one, and pager the scrolling
	// through them. A step to a picture still loading waits in awaited.
	gallery   ImageGallery
	pager     galleryPager
	awaiting  bool
	awaited   int
	direction int
}

// pictureLook is how large a picture shows, and which part of it.
type pictureLook struct {
	zoom   *ui.Signal[float32]
	scroll ui.ScrollState
}

// Zoom is how much larger the picture shows than it was when it opened.
func (st *ImagePreviewState) Zoom() float32 {
	if st.look == nil {
		return 1
	}
	return st.look.zoom.Get()
}

// OpenImagePreview opens the workspace image lightbox overlay with the configured image and metadata.
func (ctr *Controller) OpenImagePreview(opts ImagePreviewOpenOpts) {
	if ctr == nil {
		return
	}
	ctr.ImagePreview.release()
	ctr.ImagePreview = ImagePreviewState{
		Open:             true,
		InSettingsWindow: opts.InSettingsWindow,
		Src:              opts.Src,
		Label:            opts.Label,
		Width:            opts.Width,
		Height:           opts.Height,
		Size:             opts.Size,
		EditTarget:       opts.EditTarget,
		file:             opts.File,
		look:             &pictureLook{zoom: ui.NewSignal[float32](1)},
	}
	if g := opts.Gallery; g != nil && g.Count > 1 && g.Open != nil {
		ctr.ImagePreview.gallery = *g
	}
	if len(opts.GIFData) != 0 {
		ctr.loadImagePreviewGIF(opts.GIFData)
	}
	if opts.LoadFullRes != nil && opts.Src != nil {
		ctr.loadImagePreviewFullResolution(opts.LoadFullRes)
	}
	ctr.invalidateAll()
}

func (ctr *Controller) loadImagePreviewFullResolution(load func(context.Context) (ui.ImageSource, int64, []byte)) {
	ctx, cancel := context.WithCancel(context.Background())
	ctr.ImagePreview.cancelFullRes = cancel
	work := func(runOnMain func(func())) {
		src, size, gifData := load(ctx)
		if ctx.Err() != nil {
			return
		}
		runOnMain(func() { ctr.applyImagePreviewFullResolution(ctx, src, size, gifData) })
	}
	if ctr.host != nil && ctr.host.IsRuntimeReady() {
		go work(mygo.RunOnMain)
	} else {
		work(func(fn func()) { fn() })
	}
}

func (ctr *Controller) applyImagePreviewFullResolution(ctx context.Context, src ui.ImageSource, size int64, gifData []byte) {
	st := &ctr.ImagePreview
	if ctx.Err() != nil || !st.Open {
		return
	}
	st.cancelFullRes()
	st.cancelFullRes = nil
	if src == nil {
		return
	}
	st.Src = src
	st.ownsFullRes = true
	if st.GIFPlayer == nil {
		w, h := ui.ImageSize(src)
		st.Width, st.Height = int(w+0.5), int(h+0.5)
	}
	if size > 0 {
		st.Size = size
	}
	if len(gifData) > 0 {
		ctr.loadImagePreviewGIF(gifData)
	}
	ctr.invalidateAll()
}

func newImagePreviewGIFPlayer(data []byte) *ui.VideoPlayer {
	decoder, err := ui.NewGIFDecoder(data)
	if err != nil {
		return nil
	}
	if _, err := decoder.Next(); err != nil {
		return nil
	}
	if _, err := decoder.Next(); err != nil {
		return nil
	}
	if err := decoder.Rewind(); err != nil {
		return nil
	}
	player, err := ui.NewVideoPlayer(decoder)
	if err != nil {
		return nil
	}
	return player
}

// loadImagePreviewGIF attaches at most one looping GIF player per preview.
func (ctr *Controller) loadImagePreviewGIF(data []byte) {
	st := &ctr.ImagePreview
	if st.cancelGIF != nil || st.GIFPlayer != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	st.cancelGIF = cancel
	publish := func(player *ui.VideoPlayer) {
		if ctx.Err() != nil {
			if player != nil {
				player.Close()
			}
			return
		}
		st := &ctr.ImagePreview
		st.cancelGIF = nil
		cancel()
		if player != nil {
			st.GIFPlayer = player.SetLoop(true)
			st.Width, st.Height = player.Size()
			ctr.invalidateAll()
		}
	}
	if ctr.host == nil || !ctr.host.IsRuntimeReady() {
		publish(newImagePreviewGIFPlayer(data))
		return
	}
	go func() {
		player := newImagePreviewGIFPlayer(data)
		mygo.RunOnMain(func() { publish(player) })
	}()
}

// CloseImagePreview dismisses the image lightbox and cancels any pending decode/upgrade tasks.
func (ctr *Controller) CloseImagePreview() {
	if ctr == nil {
		return
	}
	ctr.ImagePreview.release()
	ctr.ImagePreview = ImagePreviewState{}
	ctr.invalidateAll()
}

func (st *ImagePreviewState) release() {
	if st.cancelFullRes != nil {
		st.cancelFullRes()
	}
	if st.cancelGIF != nil {
		st.cancelGIF()
	}
	if st.GIFPlayer != nil {
		st.GIFPlayer.Close()
	}
	if st.ownsFullRes {
		// The renderer can still hold the last painted frame. Let it keep
		// its texture without also retaining the decoded original and mips.
		if bitmap, ok := st.Src.(*ui.Bitmap); ok && bitmap != nil {
			bitmap.ReleasePixels()
		}
	}
}

const (
	imageMinZoom, imageZoomStep = float32(0.25), float32(1.25)
	// imageFitted is up to where a picture counts as shown whole, which a drag
	// moves out of the way instead of panning.
	imageFitted = float32(1.02)
	// The buttons beside a picture of a gallery, and the room around them.
	arrowSize, arrowGap = float32(40), float32(12)
)

type imagePreviewGeometry struct {
	width, height         float32
	viewWidth, viewHeight float32
}

// larger tells whether the picture is larger than its view, along either side.
func (g imagePreviewGeometry) larger() bool { return g.width > g.viewWidth || g.height > g.viewHeight }

func sizeImagePreview(width, height, maxW, maxH, fit, zoom float32) imagePreviewGeometry {
	imgW := max(1, float32(math.Round(float64(width*fit*zoom))))
	imgH := max(1, float32(math.Round(float64(height*fit*zoom))))
	return imagePreviewGeometry{
		width:      imgW,
		height:     imgH,
		viewWidth:  min(maxW, max(imgW, float32(math.Round(float64(width*fit))))),
		viewHeight: min(maxH, max(imgH, float32(math.Round(float64(height*fit))))),
	}
}

// pictureRoom is where everything of the preview stands in the window as it is.
type pictureRoom struct {
	imagePreviewGeometry
	// The picture's own size, and the most its view takes.
	ownW, ownH, maxW, maxH float32
	fit, zoom, maxZoom     float32
	// panelW is the width of the toolbar, and stageH, in a gallery and on a
	// phone, the height every picture is centered in, so that the toolbar and
	// caption stay put.
	panelW, stageH float32
	winH           float32
	around         ui.Insets
	// barLow puts the buttons at the bottom of a phone, by the thumb, and
	// centered in the middle, where they stay from one picture to the next.
	barLow, centered bool
	// arrows says that buttons stand beside the picture, at previousX and nextX.
	arrows           bool
	previousX, nextX float32
}

func (ctr *Controller) pictureRoom() pictureRoom {
	st := &ctr.ImagePreview
	r := pictureRoom{ownW: float32(st.Width), ownH: float32(st.Height)}
	if (r.ownW <= 0 || r.ownH <= 0) && st.Src != nil {
		r.ownW, r.ownH = ui.ImageSize(st.Src)
	}
	if r.ownW <= 0 || r.ownH <= 0 {
		r.ownW, r.ownH = 320, 240
	}
	vp := ctr.host.Viewport()
	winW, winH := vp.WindowW, vp.WindowH
	gallery, touch, btn := st.gallery.Open != nil, kit.UsesTouchControls(), kit.WorkspaceControlSize(24)
	r.winH = winH
	r.maxW = max(float32(220), winW-vp.SafeLeft-vp.SafeRight-32)
	r.maxH = max(float32(200), winH-vp.SafeTop-vp.HWBottom-96)
	// A finger swipes the picture instead of pressing buttons beside it.
	r.arrows = gallery && !touch
	r.barLow = touch && kit.IsPhoneWorkspace()
	r.centered = gallery || r.barLow
	if r.centered {
		// A wide window keeps the side buttons clear of the picture; on a
		// narrow one they lie over its edges.
		if r.arrows && winW >= 600 {
			r.maxW = winW - vp.SafeLeft - vp.SafeRight - 2*(arrowSize+2*arrowGap)
		}
		// Leave room for the toolbar and caption around a picture as tall
		// as the stage.
		r.maxH = max(float32(200), winH-vp.SafeTop-vp.HWBottom-btn-92)
		r.stageH = r.maxH
	}
	r.fit = min(1, r.maxW/r.ownW, r.maxH/r.ownH)
	r.maxZoom = max(4, 2/r.fit)
	r.zoom = min(r.maxZoom, max(imageMinZoom, st.Zoom()))
	r.imagePreviewGeometry = r.at(r.zoom)
	// The toolbar's buttons fit in it, on a phone too.
	least := float32(240)
	if gallery || btn > 40 {
		least = 340
	}
	r.panelW = min(max(r.viewWidth, least), max(240, winW-vp.SafeLeft-vp.SafeRight-24))
	r.around = ui.Insets{Top: max(16, vp.SafeTop+8), Right: max(16, vp.SafeRight+8), Bottom: max(16, vp.HWBottom+8), Left: max(16, vp.SafeLeft+8)}
	// Beside the picture, and never off the window.
	center := r.around.Left + (winW-r.around.Left-r.around.Right)/2
	r.previousX = max(vp.SafeLeft+arrowGap, center-r.viewWidth/2-arrowGap-arrowSize)
	r.nextX = min(winW-vp.SafeRight-arrowGap-arrowSize, center+r.viewWidth/2+arrowGap)
	return r
}

// at is how the picture shows at a zoom.
func (r pictureRoom) at(zoom float32) imagePreviewGeometry {
	return sizeImagePreview(r.ownW, r.ownH, r.maxW, r.maxH, r.fit, zoom)
}

// zoomTo shows the picture at another zoom. What is at anchor, a place in its
// view, stays there, and what is in the middle without one.
func (ctr *Controller) zoomTo(zoom float32, anchor *ui.Point) {
	st, r := &ctr.ImagePreview, ctr.pictureRoom()
	zoom = min(r.maxZoom, max(imageMinZoom, zoom))
	if st.look == nil || zoom == r.zoom {
		return
	}
	was, now := r.imagePreviewGeometry, r.at(zoom)
	along := func(scrolled, at, size, view, nowSize, nowView float32) float32 {
		at = max(0, min(1, (scrolled+at-max(0, (view-size)/2))/size)) * nowSize
		return at + max(0, (nowView-nowSize)/2)
	}
	x, y, ok := st.look.scroll.Target()
	if !ok {
		x, y = st.look.scroll.X(), st.look.scroll.Y()
	}
	from, to := ui.Point{X: was.viewWidth / 2, Y: was.viewHeight / 2}, ui.Point{X: now.viewWidth / 2, Y: now.viewHeight / 2}
	if anchor != nil {
		from, to = *anchor, *anchor
	}
	x = along(x, from.X, was.width, was.viewWidth, now.width, now.viewWidth) - to.X
	y = along(y, from.Y, was.height, was.viewHeight, now.height, now.viewHeight) - to.Y
	st.look.zoom.Set(zoom)
	st.look.scroll.ScrollTo(min(max(0, now.width-now.viewWidth), max(0, x)), min(max(0, now.height-now.viewHeight), max(0, y)))
}

// Everything the preview shows stands on a dark ground of its own, in whatever
// theme the window is.
var (
	imageWhite = s.RGBA(255, 255, 255, 0.94)
	imageMuted = s.RGBA(255, 255, 255, 0.62)
	imagePill  = s.RGBA(18, 18, 22, 0.72)
	imageLine  = s.RGBA(255, 255, 255, 0.14)
)

// control is a button on a dark ground, which action, unless nil, runs on a
// press. on tells whether it does anything as things stand.
func control(key string, label func() string, width, height float32, on func() bool, action func()) ui.Element {
	btn := ui.ButtonBase().Key(key).Label(label).Tooltip(label).Disabled(live.Of(func() bool { return !on() })).
		Style(s.Width(width), s.Height(height), s.Radius(8), s.Align(s.Center), s.Justify(s.Center),
			kit.Hovered(s.Background(s.RGBA(255, 255, 255, 0.11))), s.Pressed(s.Background(s.RGBA(255, 255, 255, 0.20))))
	if action != nil {
		btn.OnClick(func() {
			kit.PlayTouchHapticSelection()
			action()
		})
	}
	kit.ApplyTouchPressScale(btn, 0.92, false)
	return btn
}

// always is a button that always does something.
func always() bool { return true }

// lightbox is what the parts of the preview share.
type lightbox struct {
	*Controller
	p     kit.Palette
	tx    locales.Messages
	room  func() pictureRoom
	btn   float32
	still bool
}

// RenderImagePreviewOverlayForWindow renders the image lightbox overlay for the target host window.
func (ctr *Controller) RenderImagePreviewOverlayForWindow(p kit.Palette, inSettingsWindow bool) {
	st := &ctr.ImagePreview
	live.Sync(ctr.resumeGalleryStep)
	open := overlay(func() bool { return st.Open && st.Src != nil && ctr.shownHere(st.InSettingsWindow, inSettingsWindow) }, ctr.CloseImagePreview)
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		lb := lightbox{Controller: ctr, p: p, tx: ctr.host.Tx(), room: ui.NewMemo(live.Of(ctr.pictureRoom)).Get, btn: kit.WorkspaceControlSize(24), still: kit.MotionContextDisabled()}
		backdrop.Style(s.Dynamic(func() s.Attr {
			in := lb.room().around
			return s.Padding(in.Top, in.Right, in.Bottom, in.Left)
		}))
		panel.Label(lb.tx.AgentImagePreviewTitle()).
			Style(s.Gap(10), s.Align(s.Center), s.Width(func() float32 { return lb.room().panelW }), s.MaxWidth(s.Percent(96)))
		lb.motion(backdrop, panel)

		live.Show(func() bool { return !lb.room().barLow }, lb.toolbar)
		view := lb.stage()
		lb.zoomsTwice(panel, view)
		lb.caption()
		live.Show(func() bool { return lb.room().barLow }, lb.toolbar)

		lb.keys(backdrop)
		lb.scrolls(backdrop, view)
		backdrop.Children(func() { live.Show(func() bool { return lb.room().arrows }, lb.arrows) })
	})
}

// motion has the preview come and go, and a drag up or down take it away while
// the picture shows whole.
func (lb lightbox) motion(backdrop, panel ui.Element) {
	const far = float32(120)
	away := func() float32 { return max(float32(180), min(float32(340), lb.room().winH*0.38)) }
	// thrown says that a drag took it away: it is out of sight already.
	offset, shown, held, thrown := ui.NewSignal(ui.Point{}), ui.NewSignal(ui.Point{}), ui.NewSignal(false), ui.NewSignal(false)
	room := &ui.Rect{}
	ui.Watch(away, func(y, _ float32) { *room = ui.Rect{Y: -y * 1.2, H: y * 2.4} })
	panel.Draggable(offset, ui.DraggableOptions{
		Axis: s.Vertical, Bounds: room, Animation: kit.MobileSheetAnim(), Dragging: held, Shown: shown,
		Where: func(_, _ float32) bool { return lb.ImagePreview.Zoom() <= imageFitted },
		Snap: func(at ui.Point) ui.Point {
			switch {
			case at.Y <= -far*0.5:
				return ui.Point{Y: -away()}
			case at.Y >= far*0.5:
				return ui.Point{Y: away()}
			}
			return ui.Point{}
		},
	})
	ui.Watch(func() bool {
		to, at := kit.AbsF(offset.Get().Y), kit.AbsF(shown.Get().Y)
		return !held.Get() && to >= away()*0.5 && (lb.still || at >= away()*0.86)
	}, func(gone, _ bool) {
		if gone {
			thrown.Set(true)
			kit.PlayTouchHapticLight()
			lb.CloseImagePreview()
			live.Changed()
		}
	})
	gone := func() float32 { return min(1, kit.AbsF(shown.Get().Y)/away()) }
	backdrop.Style(s.Background(func() s.Color {
		if thrown.Get() {
			return s.Transparent
		}
		return s.RGBA(0, 0, 0, 0.80*(1-gone()*0.85))
	}))
	panel.Style(kit.ComesAndGoes(kit.Sharing(kit.MobileSheetAnim()), 130*time.Millisecond), s.Enter(s.Scale(0.92), s.Opacity(0)), s.Exit(s.Scale(0.94), s.Opacity(0)),
		s.When(thrown.Get, s.Opacity(0)))
	if !lb.still {
		panel.Style(s.Scale(func() float32 { return 1 - 0.14*gone() }))
	}
}

func (lb lightbox) toolbar() {
	st, tx := &lb.ImagePreview, lb.tx
	ui.Row().Key("codex-image-preview-head").Style(s.Width(func() float32 { return lb.room().panelW }), s.Justify(s.End),
		s.When(func() bool { return lb.room().centered }, s.Justify(s.Center))).Children(func() {
		ui.Row().Style(s.Padding(3), s.Radius(10), s.Gap(2), s.Align(s.Center), s.Background(imagePill), s.BorderWidth(0.5), s.BorderColor(imageLine)).Children(func() {
			live.Show(func() bool { return st.EditTarget != nil }, func() {
				lb.editButton()
				ui.Box().Style(s.Width(1), s.Height(max(12, lb.btn-10)), s.Background(imageLine), s.NoShrink(true))
			})
			control("codex-image-preview-zoom-out", live.Just(tx.AgentImagePreviewZoomOut()), lb.btn, lb.btn, func() bool { return lb.room().zoom > imageMinZoom },
				func() { lb.zoomTo(lb.room().zoom/imageZoomStep, nil) }).Children(func() { kit.MinimizeIcon.StandardView(imageWhite) })
			control("codex-image-preview-fit", live.Just(tx.AgentImagePreviewFit()), max(float32(48), lb.btn), lb.btn, func() bool { return lb.room().zoom != 1 },
				func() { lb.zoomTo(1, nil) }).Children(func() {
				kit.ApplyNumericRollTransition(ui.Text(func() string {
					r := lb.room()
					return strconv.Itoa(max(1, int(math.Round(float64(r.fit*r.zoom*100))))) + "%"
				}).Style(s.FontSize(kit.FontCaption), s.TextColor(imageWhite), s.FontFeatures("tnum"), s.SingleLine(true)))
			})
			control("codex-image-preview-zoom-in", live.Just(tx.AgentImagePreviewZoomIn()), lb.btn, lb.btn, func() bool { r := lb.room(); return r.zoom < r.maxZoom },
				func() { lb.zoomTo(lb.room().zoom*imageZoomStep, nil) }).Children(func() { kit.NewTabIcon.StandardView(imageWhite) })
			lb.saveButton()
			control("codex-image-preview-close", live.Just(tx.AgentImagePreviewClose()), lb.btn, lb.btn, always, lb.CloseImagePreview).
				Children(func() { kit.CloseIcon.StandardView(imageMuted) })
		})
	})
}

// editButton goes on to the editor with the picture.
func (lb lightbox) editButton() {
	st, tx := &lb.ImagePreview, lb.tx
	btn := ui.ButtonBase().Key("codex-image-preview-edit").Label(tx.AgentImageEdit()).Tooltip(tx.AgentImageEdit()).
		Style(s.Height(lb.btn), s.Padding(0, 8), s.Radius(8), s.Gap(5), s.Align(s.Center), s.Direction(s.Horizontal),
			kit.Hovered(s.Background(s.RGBA(255, 255, 255, 0.12))), s.Pressed(s.Background(s.RGBA(255, 255, 255, 0.22)))).
		OnClick(func() {
			kit.PlayTouchHapticSelection()
			if st.EditTarget == nil {
				return
			}
			target, label := *st.EditTarget, st.Label
			lb.CloseImagePreview()
			if target.FeedbackAttID != "" {
				lb.OpenEditorForFeedbackAttachment(target.FeedbackAttID)
			} else {
				lb.OpenEditorForComposer(target.BlockID, target.MediaIdx, target.Media, label)
			}
		})
	kit.ApplyTouchPressScale(btn, 0.94, false)
	btn.Children(func() {
		kit.WSEditIcon.StandardView(imageWhite)
		ui.Text(tx.AgentImageEditAction()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(imageWhite), s.SingleLine(true))
	})
}

// saveButton saves the picture to the device, at once where there is one way to.
func (lb lightbox) saveButton() {
	st := &lb.ImagePreview
	ways := func() []kit.ActionSheetItem { return lb.host.FileSaveItems(st.file) }
	live.From(func() int { return min(2, len(ways())) }, func(n int) {
		if n == 0 {
			return
		}
		var run func()
		if n == 1 {
			run = func() {
				if all := ways(); len(all) > 0 {
					all[0].Run()
				}
			}
		}
		save := control("codex-image-preview-save", live.Just(lb.tx.SaveFileDownload()), lb.btn, lb.btn, always, run)
		save.Children(func() { kit.SaveIcon.StandardView(imageWhite) })
		if n > 1 {
			lb.host.AttachMenuButton(lb.p, save, "image-preview-save", ui.Untrack(func() string { return st.Label }), ways)
		}
	})
}

// stage shows the picture in the middle of the room there is for it, and returns
// the view it shows in.
func (lb lightbox) stage() ui.Element {
	st := &lb.ImagePreview
	var view ui.Element
	stage := ui.Box().Key("codex-image-preview-stage").Style(s.Align(s.Center), s.NoShrink(true), s.Dynamic(func() s.Attr {
		r := lb.room()
		return s.Of(s.Width(r.viewWidth), s.Height(max(r.stageH, r.viewHeight)))
	}))
	// Above and below a short picture is outside it.
	outside := func() { ui.Box().Style(s.Width(s.Fill), s.Grow(1)).OnClick(lb.CloseImagePreview) }
	stage.Children(func() {
		outside()
		view = ui.Box().Key("codex-image-preview-frame").Style(s.NoShrink(true), s.Dynamic(func() s.Attr {
			r := lb.room()
			return s.Of(s.Width(r.viewWidth), s.Height(r.viewHeight))
		}))
		view.OnPinch(func(ev ui.Pinch) {
			if ev.Scale > 0 {
				lb.zoomTo(st.Zoom()*ev.Scale, &ui.Point{X: ev.X, Y: ev.Y})
			}
			live.Quiet()
		})
		view.Children(func() {
			live.From(func() *pictureLook { return st.look }, func(look *pictureLook) {
				if look != nil {
					lb.scroller(look, view)
				}
			})
		})
		outside()
	})
	return view
}

// zoomsTwice has a double click on the picture show it larger, and another whole
// again. The clicks are heard by el, which a drag moves: a press anywhere inside
// it would be kept from the drag.
func (lb lightbox) zoomsTwice(el, view ui.Element) {
	el.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerPress || ev.Button != 0 || ev.Clicks != 2 {
			return
		}
		box := view.LayoutBounds()
		at := ui.Point{X: ev.Window.X - box.X, Y: ev.Window.Y - box.Y}
		if at.X < 0 || at.Y < 0 || at.X > box.W || at.Y > box.H {
			return
		}
		kit.PlayTouchHapticSelection()
		next := float32(2)
		if lb.ImagePreview.Zoom() > 1.05 {
			next = 1
		}
		lb.zoomTo(next, &at)
	})
}

// scroller is the picture in its view, which scrolls once it is larger.
func (lb lightbox) scroller(look *pictureLook, view ui.Element) {
	larger := func() bool { return lb.room().larger() }
	ui.ScrollView().Key("codex-image-preview-scroll").TrackScroll(&look.scroll).
		Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(func() s.OverflowMode {
			if larger() {
				return s.ScrollBoth
			}
			return s.Visible
		}), s.When(larger, s.Radius(10))).Children(func() {
		ui.Box().Style(s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Dynamic(func() s.Attr {
			r := lb.room()
			return s.Of(s.Width(max(r.width, r.viewWidth)), s.Height(max(r.height, r.viewHeight)))
		})).Children(func() { lb.picture(view) })
	})
}

func (lb lightbox) picture(view ui.Element) {
	st := &lb.ImagePreview
	label, file, stepped, gallery := st.Label, st.file, st.direction != 0, st.gallery.Open != nil
	live.From(func() *ui.VideoPlayer { return st.GIFPlayer }, func(moving *ui.VideoPlayer) {
		var img *ui.ImageElement
		if moving != nil {
			img = ui.Video(moving)
		} else {
			img = ui.Image(live.Of(func() ui.ImageSource { return st.Src }))
		}
		img.Fit(ui.Contain).Key("codex-image-preview-picture").Label(label).
			Style(s.NoShrink(true), s.Radius(10), s.BorderWidth(0.5), s.BorderColor(s.RGBA(255, 255, 255, 0.10)), s.Shadow(s.BoxShadow{Y: 22, Blur: 60, Color: s.RGBA(0, 0, 0, 0.50)}),
				s.Dynamic(func() s.Attr {
					r := lb.room()
					return s.Of(s.Width(r.width), s.Height(r.height))
				}))
		if stepped {
			img.Style(kit.ComesAndGoes(ui.Animation{Duration: 160 * time.Millisecond, Ease: kit.MotionEaseOut}, 0), s.Enter(s.Opacity(0.2), s.Scale(0.98)))
		}
		if gallery && kit.UsesTouchControls() {
			lb.swipes(img.Element)
			lb.zoomsTwice(img.Element, view)
		} else if file.Known() { // its menu takes the press
			lb.zoomsTwice(img.Element, view)
		}
		if file.Known() {
			lb.host.AttachContextMenu(lb.p, img.Element, "image-preview-menu", label, func() []kit.ActionSheetItem { return lb.host.FileSaveItems(file) })
		}
	})
}

// caption says what the picture is.
func (lb lightbox) caption() {
	st, tx := &lb.ImagePreview, lb.tx
	inGallery := func() bool { return st.gallery.Open != nil }
	small := s.Of(s.FontSize(kit.FontCaption), s.TextColor(imageMuted), s.NoShrink(true))
	number := s.Of(small, s.FontFeatures("tnum"), s.SingleLine(true))
	ui.Row().Key("codex-image-preview-caption").Style(s.Gap(7), s.Align(s.Center), s.MaxWidth(func() float32 { return lb.room().panelW }), s.Padding(4, 10), s.Radius(8),
		s.Background(s.RGBA(0, 0, 0, 0.46)), s.BorderWidth(0.5), s.BorderColor(s.RGBA(255, 255, 255, 0.08))).Children(func() {
		live.Show(inGallery, func() {
			ui.Text(live.Of(func() string { return strconv.Itoa(st.gallery.Index+1) + " / " + strconv.Itoa(st.gallery.Count) })).Style(number)
			ui.Text("·").Style(small)
		})
		ui.Text(live.Of(func() string { return st.Label })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(imageWhite), s.SingleLine(true), s.Ellipsis("…"),
			s.MaxWidth(live.Of(func() float32 {
				room := lb.room().panelW - 170
				if inGallery() {
					room -= 50
				}
				return max(float32(120), room)
			})))
		live.Show(func() bool { return st.Width > 0 && st.Height > 0 }, func() {
			ui.Text(live.Of(func() string { return tx.AgentImagePreviewSize(strconv.Itoa(st.Width), strconv.Itoa(st.Height)) })).Style(number)
		})
		live.Show(func() bool { return st.Size > 0 }, func() {
			ui.Text("·").Style(small)
			ui.Text(live.Of(func() string { return kit.FormatByteSize(st.Size) })).Style(number)
		})
	})
}
