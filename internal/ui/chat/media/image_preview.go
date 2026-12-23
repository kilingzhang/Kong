package media

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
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
	Zoom             float32
	Scroll           ui.ScrollState
	GIFPlayer        *ui.VideoPlayer
	cancelGIF        context.CancelFunc
	cancelFullRes    context.CancelFunc
	ownsFullRes      bool
	EditTarget       *EditTarget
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
		Zoom:             1,
		EditTarget:       opts.EditTarget,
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

type imagePreviewGeometry struct {
	width, height         float32
	viewWidth, viewHeight float32
}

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

func imagePreviewControl(c *ui.Context, key, label string, width, height float32, enabled bool, action func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Size(width, height).Radius(8).Center().
		Label(label).Tooltip(label).Disabled(!enabled).OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		if action != nil {
			action()
		}
	})
	if btn.Pressed() {
		btn.Background(ui.RGBA(255, 255, 255, 0.20))
	} else if kit.TouchHover(c, btn) {
		btn.Background(ui.RGBA(255, 255, 255, 0.11))
	}
	if enabled {
		kit.ApplyTouchPressScale(c, btn, 0.92, c.Preferences().ReduceMotion)
	}
	return btn
}

type imagePreviewDragState struct {
	offset      ui.Point
	prevOpen    bool
	enterPrimed bool
}

type imagePreviewMotionInput struct {
	zoom          float32
	winH          float32
	disableMotion bool
}

type imagePreviewToolbarArgs struct {
	tx            locales.Messages
	panelW        float32
	btnSize       float32
	fitBtnW       float32
	fit           float32
	zoom          float32
	minZoom       float32
	maxZoom       float32
	step          float32
	white         ui.Color
	whiteMuted    ui.Color
	disableMotion bool
}

type imagePreviewBodyArgs struct {
	tx         locales.Messages
	g          imagePreviewGeometry
	panelW     float32
	zoom       float32
	maxZoom    float32
	white      ui.Color
	whiteMuted ui.Color
}

func (ctr *Controller) applyPreviewPanelMotion(c *ui.Context, backdrop, panel ui.Element, dragSt *imagePreviewDragState, in imagePreviewMotionInput) bool {
	st := &ctr.ImagePreview
	if !st.Open {
		dragSt.offset = ui.Point{}
		dragSt.prevOpen = false
		dragSt.enterPrimed = false
		if st.Src == nil && st.GIFPlayer == nil {
			backdrop.Background(ui.RGBA(0, 0, 0, 0))
			panel.Opacity(0)
			return true
		}
		if !in.disableMotion {
			backdrop.Transition(ui.ElementTransition{
				ExitDuration: 130 * time.Millisecond,
				ExitEase:     kit.MotionEaseOut,
				Exit:         &ui.Motion{Opacity: 0},
			})
			panel.Transition(ui.ElementTransition{
				ExitDuration: 130 * time.Millisecond,
				ExitEase:     kit.MotionEaseOut,
				Exit:         &ui.Motion{Scale: 0.94, Opacity: 0},
			})
		}
		return false
	}

	panelMounted := ui.Local(panel, "img-panel-mounted", func() bool { return false })
	if !*panelMounted {
		*panelMounted = true
		dragSt.prevOpen = false
		dragSt.enterPrimed = false
	}
	if !dragSt.prevOpen {
		dragSt.prevOpen = true
		dragSt.offset = ui.Point{}
		dragSt.enterPrimed = in.disableMotion
		if !in.disableMotion {
			panel.Jump("img-enter", 0)
			c.AnimationFrame()
		} else {
			panel.Jump("img-enter", 1)
		}
	}
	var enterProg float32 = 1
	if in.disableMotion {
		enterProg = panel.Jump("img-enter", 1)
		dragSt.enterPrimed = true
	} else if !dragSt.enterPrimed {
		enterProg = 0
		dragSt.enterPrimed = true
		c.AnimationFrame()
	} else {
		enterProg = panel.AnimateTo("img-enter", 1, ctr.host.GestureSheetAnim(c))
	}
	enterProg = max(0, min(1, enterProg))

	const dismissDist = float32(120)
	dismissTarget := max(float32(180), min(float32(340), in.winH*0.38))
	var dragFrac float32
	if in.zoom <= 1.02 {
		dragOpts := ui.DraggableOptions{
			Axis:   ui.Vertical,
			Bounds: &ui.Rect{Y: -dismissTarget * 1.2, H: dismissTarget * 2.4},
			Snap: func(pt ui.Point) ui.Point {
				if pt.Y <= -dismissDist*0.5 {
					return ui.Point{Y: -dismissTarget}
				}
				if pt.Y >= dismissDist*0.5 {
					return ui.Point{Y: dismissTarget}
				}
				return ui.Point{}
			},
			Animation: ctr.host.GestureSheetAnim(c),
		}
		panel.Draggable(&dragSt.offset, dragOpts)
		shownY := panel.DragOffset().Y
		absShownY := max(shownY, -shownY)
		absOffY := max(dragSt.offset.Y, -dragSt.offset.Y)
		if !panel.Dragging() && absOffY >= dismissTarget*0.5 &&
			(in.disableMotion || !panel.Transitioning() || absShownY >= dismissTarget*0.86) {
			dragSt.offset = ui.Point{}
			dragSt.prevOpen = false
			dragSt.enterPrimed = false
			backdrop.Background(ui.RGBA(0, 0, 0, 0)).Transition(ui.ElementTransition{Duration: -1})
			panel.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
			ctr.host.TouchHapticLight(c)
			ctr.CloseImagePreview()
			return true
		}
		dragFrac = max(float32(0), min(float32(1), absShownY/dismissTarget))
	} else {
		dragSt.offset = ui.Point{}
	}
	backdrop.Background(ui.RGBA(0, 0, 0, 0.80*enterProg*(1-dragFrac*0.85)))
	if !in.disableMotion {
		backdrop.Transition(ui.ElementTransition{
			ExitDuration: 130 * time.Millisecond,
			ExitEase:     kit.MotionEaseOut,
			Exit:         &ui.Motion{Opacity: 0},
		})
		panel.Transition(ui.ElementTransition{
			ExitDuration: 130 * time.Millisecond,
			ExitEase:     kit.MotionEaseOut,
			Exit:         &ui.Motion{Scale: 0.94, Opacity: 0},
		})
		enterScale := 0.92 + 0.08*enterProg
		dragScale := 1 - 0.14*dragFrac
		totalScale := enterScale * dragScale
		if totalScale < 0.999 {
			panel.Scale(totalScale, totalScale)
		}
		if enterProg < 0.999 {
			panel.Opacity(enterProg)
		}
	}
	return false
}

func (ctr *Controller) renderPreviewToolbar(c *ui.Context, args imagePreviewToolbarArgs, setZoom func(float32)) {
	st := &ctr.ImagePreview
	tx := args.tx
	ui.Row(c.Key("codex-image-preview-head")).Width(args.panelW).Justify(ui.End).Children(func() {
		ui.Row(c).Padding(3).Radius(10).Gap(2).AlignItems(ui.Center).
			Background(ui.RGBA(18, 18, 22, 0.72)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).Children(func() {
			if st.EditTarget != nil {
				tgt := *st.EditTarget
				lbl := st.Label
				editBtn := ui.ButtonBase(c.Key("codex-image-preview-edit")).
					Height(args.btnSize).Padding(0, 8).Radius(8).Gap(5).AlignItems(ui.Center).
					Label(tx.AgentImageEdit()).Tooltip(tx.AgentImageEdit()).OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					ctr.CloseImagePreview()
					if tgt.FeedbackAttID != "" {
						ctr.OpenEditorForFeedbackAttachment(tgt.FeedbackAttID)
					} else {
						ctr.OpenEditorForComposer(tgt.BlockID, tgt.MediaIdx, tgt.Media, lbl)
					}
				})
				if editBtn.Pressed() {
					editBtn.Background(ui.RGBA(255, 255, 255, 0.22))
				} else if kit.TouchHover(c, editBtn) {
					editBtn.Background(ui.RGBA(255, 255, 255, 0.12))
				}
				kit.ApplyTouchPressScale(c, editBtn, 0.94, args.disableMotion)
				editBtn.Children(func() {
					kit.WSEditIcon.StandardView(c, args.white)
					ui.Text(c, tx.AgentImageEditAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(args.white).SingleLine()
				})
				ui.Box(c).Size(1, max(12, args.btnSize-10)).Background(ui.RGBA(255, 255, 255, 0.14)).Shrink(0)
			}
			imagePreviewControl(c, "codex-image-preview-zoom-out", tx.AgentImagePreviewZoomOut(), args.btnSize, args.btnSize, args.zoom > args.minZoom,
				func() { setZoom(args.zoom / args.step) }).Children(func() { kit.MinimizeIcon.StandardView(c, args.white) })
			imagePreviewControl(c, "codex-image-preview-fit", tx.AgentImagePreviewFit(), args.fitBtnW, args.btnSize, args.zoom != 1,
				func() { setZoom(1) }).Children(func() {
				kit.ApplyNumericRollTransition(c, ui.Text(c, strconv.Itoa(max(1, int(math.Round(float64(args.fit*args.zoom*100)))))+"%").
					FontSize(kit.FontCaption).TextColor(args.white).FontFeatures("tnum").SingleLine(), false)
			})
			imagePreviewControl(c, "codex-image-preview-zoom-in", tx.AgentImagePreviewZoomIn(), args.btnSize, args.btnSize, args.zoom < args.maxZoom,
				func() { setZoom(args.zoom * args.step) }).Children(func() { kit.NewTabIcon.StandardView(c, args.white) })
			imagePreviewControl(c, "codex-image-preview-close", tx.AgentImagePreviewClose(), args.btnSize, args.btnSize, true,
				ctr.CloseImagePreview).Children(func() { kit.CloseIcon.StandardView(c, args.whiteMuted) })
		})
	})
}

func (ctr *Controller) renderPreviewViewportAndCaption(c *ui.Context, args imagePreviewBodyArgs, setZoomAt func(float32, float32, float32, bool)) {
	st := &ctr.ImagePreview
	g, tx := args.g, args.tx
	picture := func() {
		var img ui.Element
		if st.GIFPlayer != nil {
			img = ui.Video(c, st.GIFPlayer)
		} else {
			img = ui.Image(c, st.Src)
		}
		img.Size(g.width, g.height).Shrink(0).Fit(ui.Contain).Radius(10).Label(st.Label).
			Border(0.5, ui.RGBA(255, 255, 255, 0.10)).Shadow(0, 22, 60, 0, ui.RGBA(0, 0, 0, 0.50))
	}
	var viewWrap ui.Element
	if g.width > g.viewWidth || g.height > g.viewHeight {
		viewWrap = ui.ScrollBoth(c.Key("codex-image-preview-scroll")).Size(g.viewWidth, g.viewHeight).
			Radius(10).Clip().TrackScroll(&st.Scroll).Children(func() {
			ui.Box(c).Size(max(g.width, g.viewWidth), max(g.height, g.viewHeight)).Center().Children(picture)
		})
	} else {
		viewWrap = ui.Box(c.Key("codex-image-preview-frame")).Size(g.viewWidth, g.viewHeight).Center().Children(picture)
	}
	viewWrap.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputZoom:
			scale := ev.Scale
			if scale > 0 {
				setZoomAt(args.zoom*scale, ev.X, ev.Y, true)
			}
			return true
		case ui.InputPointerDown:
			if ev.Button == 0 && ev.Clicks == 2 {
				ctr.host.TouchHapticSelection(c)
				if args.zoom > 1.05 {
					setZoomAt(1, ev.X, ev.Y, true)
				} else {
					setZoomAt(min(args.maxZoom, 2.0), ev.X, ev.Y, true)
				}
				return true
			}
		}
		return false
	})
	if viewWrap.DoubleClicked() {
		px, py, ok := viewWrap.PointerPosition()
		ctr.host.TouchHapticSelection(c)
		if args.zoom > 1.05 {
			setZoomAt(1, px, py, ok)
		} else {
			setZoomAt(min(args.maxZoom, 2.0), px, py, ok)
		}
	}

	ui.Row(c.Key("codex-image-preview-caption")).Gap(7).AlignItems(ui.Center).
		MaxWidth(args.panelW).Padding(4, 10).Radius(8).
		Background(ui.RGBA(0, 0, 0, 0.46)).
		Border(0.5, ui.RGBA(255, 255, 255, 0.08)).Children(func() {
		ui.Text(c, st.Label).FontSize(11.5).FontWeight(500).TextColor(args.white).
			MaxWidth(max(float32(120), args.panelW-170)).SingleLine().Ellipsis("…")
		if st.Width > 0 && st.Height > 0 {
			ui.Text(c, tx.AgentImagePreviewSize(strconv.Itoa(st.Width), strconv.Itoa(st.Height))).
				FontSize(kit.FontCaption).TextColor(args.whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)
		}
		if st.Size > 0 {
			ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(args.whiteMuted).Shrink(0)
			ui.Text(c, kit.FormatByteSize(st.Size)).FontSize(kit.FontCaption).TextColor(args.whiteMuted).
				FontFeatures("tnum").SingleLine().Shrink(0)
		}
	})
}

// RenderImagePreviewOverlayForWindow renders the image lightbox overlay for the target host window.
func (ctr *Controller) RenderImagePreviewOverlayForWindow(c *ui.Context, _ *ui.Theme, _ kit.Palette, inSettingsWindow bool) {
	if ctr == nil || ctr.host == nil {
		return
	}
	st := &ctr.ImagePreview
	if !st.Open || st.Src == nil {
		return
	}
	bothOpen := ctr.host.IsMainWindowLive() && ctr.host.IsSettingsWindowLive()
	if bothOpen && st.InSettingsWindow != inSettingsWindow {
		return
	}
	if !bothOpen && inSettingsWindow && !st.InSettingsWindow {
		return
	}
	tx := ctr.host.Tx(c)

	iw, ih := float32(st.Width), float32(st.Height)
	if iw <= 0 || ih <= 0 {
		iw, ih = ui.ImageSize(st.Src)
	}
	if iw <= 0 || ih <= 0 {
		iw, ih = 320, 240
	}
	vp := ctr.host.Viewport(c)
	winW, winH := vp.WindowW, vp.WindowH
	safeTop, safeRight, hwBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	maxW := max(float32(220), winW-safeLeft-safeRight-32)
	maxH := max(float32(200), winH-safeTop-hwBottom-96)
	fit := min(1, maxW/iw, maxH/ih)
	const minZoom, step = 0.25, 1.25
	maxZoom := max(4, 2/fit)
	zoom := min(maxZoom, max(minZoom, st.Zoom))
	g := sizeImagePreview(iw, ih, maxW, maxH, fit, zoom)
	panelW := min(max(g.viewWidth, 240), max(240, winW-safeLeft-safeRight-24))
	setZoomAt := func(next, anchorX, anchorY float32, hasAnchor bool) {
		next = min(maxZoom, max(minZoom, next))
		if next == zoom {
			return
		}
		target := sizeImagePreview(iw, ih, maxW, maxH, fit, next)
		x, y := float32(0.5), float32(0.5)
		if hasAnchor && g.width > 0 && g.height > 0 {
			offX := max(float32(0), (g.viewWidth-g.width)/2)
			offY := max(float32(0), (g.viewHeight-g.height)/2)
			x = max(0, min(1, (st.Scroll.X+anchorX-offX)/g.width))
			y = max(0, min(1, (st.Scroll.Y+anchorY-offY)/g.height))
			offNewX := max(float32(0), (target.viewWidth-target.width)/2)
			offNewY := max(float32(0), (target.viewHeight-target.height)/2)
			st.Scroll.X = min(max(0, target.width-target.viewWidth), max(0, x*target.width-(anchorX-offNewX)))
			st.Scroll.Y = min(max(0, target.height-target.viewHeight), max(0, y*target.height-(anchorY-offNewY)))
		} else {
			x = (st.Scroll.X + min(g.viewWidth, g.width)/2) / g.width
			y = (st.Scroll.Y + min(g.viewHeight, g.height)/2) / g.height
			st.Scroll.X = min(max(0, target.width-target.viewWidth), max(0, x*target.width-target.viewWidth/2))
			st.Scroll.Y = min(max(0, target.height-target.viewHeight), max(0, y*target.height-target.viewHeight/2))
		}
		st.Zoom = next
		ctr.invalidateAll()
	}
	setZoom := func(next float32) {
		setZoomAt(next, 0, 0, false)
	}

	white := ui.RGBA(255, 255, 255, 0.94)
	whiteMuted := ui.RGBA(255, 255, 255, 0.62)
	btnSize := ctr.host.TouchControlSize(c, 24)
	fitBtnW := max(float32(48), btnSize)
	dragSt := ui.Local(c.Root(), "codex-img-drag", func() imagePreviewDragState { return imagePreviewDragState{} })
	disableMotion := ctr.host.MotionDisabled(c) || c.Instant()

	dialog := ui.DialogBase(c.Key("codex-image-preview"), &st.Open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.80)).Center().
			Padding(max(16, safeTop+8), max(16, safeRight+8), max(16, hwBottom+8), max(16, safeLeft+8))
		panel.Column().Width(panelW).MaxWidthPercent(96).Gap(10).AlignItems(ui.Center).
			Label(tx.AgentImagePreviewTitle())
		if ctr.applyPreviewPanelMotion(c, backdrop, panel, dragSt, imagePreviewMotionInput{zoom: zoom, winH: winH, disableMotion: disableMotion}) {
			return
		}
		panel.Children(func() {
			ctr.renderPreviewToolbar(c, imagePreviewToolbarArgs{
				tx: tx, panelW: panelW, btnSize: btnSize, fitBtnW: fitBtnW,
				fit: fit, zoom: zoom, minZoom: minZoom, maxZoom: maxZoom, step: step,
				white: white, whiteMuted: whiteMuted, disableMotion: disableMotion,
			}, setZoom)
			ctr.renderPreviewViewportAndCaption(c, imagePreviewBodyArgs{
				tx: tx, g: g, panelW: panelW, zoom: zoom, maxZoom: maxZoom,
				white: white, whiteMuted: whiteMuted,
			}, setZoomAt)
		})
	})
	if dialog.Dismissed() {
		ctr.CloseImagePreview()
	}
}
