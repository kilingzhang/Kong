package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
	"strings"
)

func (st *agentImageEditor) applyCropAspect(aspect imageEditorCropAspect) {
	st.cropAspect = aspect
	if aspect == imgCropFree || st.workingRGBA == nil {
		return
	}
	iw := float32(st.workingRGBA.Bounds().Dx())
	ih := float32(st.workingRGBA.Bounds().Dy())
	if iw <= 0 || ih <= 0 {
		return
	}
	var targetRatio float32
	switch aspect {
	case imgCrop1x1:
		targetRatio = 1
	case imgCrop4x3:
		targetRatio = 4.0 / 3.0
	case imgCrop16x9:
		targetRatio = 16.0 / 9.0
	default:
		return
	}
	st.pushUndo()
	curW := st.crop.W * iw
	curH := st.crop.H * ih
	cx := (st.crop.X + st.crop.W*0.5) * iw
	cy := (st.crop.Y + st.crop.H*0.5) * ih

	newW := curW
	newH := curW / targetRatio
	if newH > curH {
		newH = curH
		newW = curH * targetRatio
	}
	if newW > iw {
		newW = iw
		newH = newW / targetRatio
	}
	if newH > ih {
		newH = ih
		newW = newH * targetRatio
	}
	nw := imgEditorClamp01(newW / iw)
	nh := imgEditorClamp01(newH / ih)
	nx := imgEditorClamp01(cx/iw - nw*0.5)
	ny := imgEditorClamp01(cy/ih - nh*0.5)
	if nx+nw > 1 {
		nx = 1 - nw
	}
	if ny+nh > 1 {
		ny = 1 - nh
	}
	st.crop = imageEditorNormRect{X: max(0, nx), Y: max(0, ny), W: nw, H: nh}
}

func imageEditorCropAspectRatio(aspect imageEditorCropAspect) float32 {
	switch aspect {
	case imgCrop1x1:
		return 1
	case imgCrop4x3:
		return 4.0 / 3.0
	case imgCrop16x9:
		return 16.0 / 9.0
	default:
		return 0
	}
}

func hitTestCropHandle(x, y float32, cropRect ui.Rect, touch bool) imageEditorCropHandle {
	hr := float32(14)
	if touch {
		hr = 24
	}
	near := func(ax, ay float32) bool {
		return math.Abs(float64(x-ax)) <= float64(hr) && math.Abs(float64(y-ay)) <= float64(hr)
	}
	x0, y0 := cropRect.X, cropRect.Y
	x1, y1 := cropRect.X+cropRect.W, cropRect.Y+cropRect.H
	xm, ym := (x0+x1)*0.5, (y0+y1)*0.5

	switch {
	case near(x0, y0):
		return imgCropHandleTL
	case near(x1, y0):
		return imgCropHandleTR
	case near(x0, y1):
		return imgCropHandleBL
	case near(x1, y1):
		return imgCropHandleBR
	case near(xm, y0):
		return imgCropHandleT
	case near(xm, y1):
		return imgCropHandleB
	case near(x0, ym):
		return imgCropHandleL
	case near(x1, ym):
		return imgCropHandleR
	case x >= x0 && x <= x1 && y >= y0 && y <= y1:
		return imgCropHandleMove
	default:
		return imgCropHandleNone
	}
}

func updateCropFromDrag(
	orig imageEditorNormRect,
	handle imageEditorCropHandle,
	start, cur [2]float32,
	imgW, imgH float32,
	aspect imageEditorCropAspect,
) imageEditorNormRect {
	dx := cur[0] - start[0]
	dy := cur[1] - start[1]
	minW := max(float32(0.05), min(float32(0.25), 24/max(1, imgW)))
	minH := max(float32(0.05), min(float32(0.25), 24/max(1, imgH)))

	if handle == imgCropHandleMove {
		nx := max(0, min(1-orig.W, orig.X+dx))
		ny := max(0, min(1-orig.H, orig.Y+dy))
		return imageEditorNormRect{X: nx, Y: ny, W: orig.W, H: orig.H}
	}

	left := orig.X
	top := orig.Y
	right := orig.X + orig.W
	bottom := orig.Y + orig.H

	switch handle {
	case imgCropHandleTL:
		left = imgEditorClamp01(min(right-minW, orig.X+dx))
		top = imgEditorClamp01(min(bottom-minH, orig.Y+dy))
	case imgCropHandleTR:
		right = imgEditorClamp01(max(left+minW, orig.X+orig.W+dx))
		top = imgEditorClamp01(min(bottom-minH, orig.Y+dy))
	case imgCropHandleBL:
		left = imgEditorClamp01(min(right-minW, orig.X+dx))
		bottom = imgEditorClamp01(max(top+minH, orig.Y+orig.H+dy))
	case imgCropHandleBR:
		right = imgEditorClamp01(max(left+minW, orig.X+orig.W+dx))
		bottom = imgEditorClamp01(max(top+minH, orig.Y+orig.H+dy))
	case imgCropHandleT:
		top = imgEditorClamp01(min(bottom-minH, orig.Y+dy))
	case imgCropHandleB:
		bottom = imgEditorClamp01(max(top+minH, orig.Y+orig.H+dy))
	case imgCropHandleL:
		left = imgEditorClamp01(min(right-minW, orig.X+dx))
	case imgCropHandleR:
		right = imgEditorClamp01(max(left+minW, orig.X+orig.W+dx))
	}

	r := imageEditorNormRect{X: left, Y: top, W: right - left, H: bottom - top}
	if ratio := imageEditorCropAspectRatio(aspect); ratio > 0 && imgW > 0 && imgH > 0 {
		// Keep requested aspect ratio in pixel coordinates.
		normRatio := ratio * (imgH / imgW) // want r.W / r.H == normRatio
		switch handle {
		case imgCropHandleT, imgCropHandleB:
			w := r.H * normRatio
			cx := orig.X + orig.W*0.5
			if w > 1 {
				w = 1
				r.H = w / normRatio
			}
			r.W = max(minW, w)
			r.X = max(0, min(1-r.W, cx-r.W*0.5))
			if handle == imgCropHandleT {
				r.Y = bottom - r.H
			}
		default:
			h := r.W / normRatio
			if handle == imgCropHandleTL || handle == imgCropHandleTR {
				if bottom-h < 0 {
					h = bottom
					r.W = h * normRatio
					if handle == imgCropHandleTL {
						r.X = right - r.W
					}
				}
				r.H = max(minH, h)
				r.Y = bottom - r.H
			} else {
				if top+h > 1 {
					h = 1 - top
					r.W = h * normRatio
					if handle == imgCropHandleBL {
						r.X = right - r.W
					}
				}
				r.H = max(minH, h)
			}
		}
	}
	r.X = imgEditorClamp01(r.X)
	r.Y = imgEditorClamp01(r.Y)
	r.W = max(minW, min(1-r.X, r.W))
	r.H = max(minH, min(1-r.Y, r.H))
	return r
}

func paintCropOverlay(p *ui.Painter, imgRect ui.Rect, crop imageEditorNormRect, activeCropTool, touch bool) {
	cr := ui.Rect{
		X: imgRect.X + crop.X*imgRect.W,
		Y: imgRect.Y + crop.Y*imgRect.H,
		W: crop.W * imgRect.W,
		H: crop.H * imgRect.H,
	}
	scrimAlpha := float32(0.58)
	if !activeCropTool {
		if crop.IsFull() {
			return
		}
		scrimAlpha = 0.72
	}
	scrim := ui.RGBA(0, 0, 0, scrimAlpha)
	// Four dimming bands outside the crop rectangle.
	if cr.Y > imgRect.Y {
		p.Fill(ui.Rect{X: imgRect.X, Y: imgRect.Y, W: imgRect.W, H: cr.Y - imgRect.Y}, scrim, 0)
	}
	botY := cr.Y + cr.H
	imgBot := imgRect.Y + imgRect.H
	if botY < imgBot {
		p.Fill(ui.Rect{X: imgRect.X, Y: botY, W: imgRect.W, H: imgBot - botY}, scrim, 0)
	}
	if cr.X > imgRect.X {
		p.Fill(ui.Rect{X: imgRect.X, Y: cr.Y, W: cr.X - imgRect.X, H: cr.H}, scrim, 0)
	}
	rightX := cr.X + cr.W
	imgRight := imgRect.X + imgRect.W
	if rightX < imgRight {
		p.Fill(ui.Rect{X: rightX, Y: cr.Y, W: imgRight - rightX, H: cr.H}, scrim, 0)
	}

	if !activeCropTool {
		p.Stroke(cr, ui.RGBA(255, 255, 255, 0.50), 0, 1)
		return
	}

	// Rule-of-thirds grid lines inside the crop frame.
	gridCol := ui.RGBA(255, 255, 255, 0.34)
	for i := 1; i <= 2; i++ {
		gx := cr.X + cr.W*float32(i)/3
		gy := cr.Y + cr.H*float32(i)/3
		p.Fill(ui.Rect{X: gx - 0.5, Y: cr.Y, W: 1, H: cr.H}, gridCol, 0)
		p.Fill(ui.Rect{X: cr.X, Y: gy - 0.5, W: cr.W, H: 1}, gridCol, 0)
	}

	// Crisp white border.
	white := ui.RGBA(255, 255, 255, 0.96)
	p.Stroke(cr, white, 0, 1.5)

	// Corner L-brackets and edge midpoint bars (slightly bolder on touch screens).
	armCap := float32(18)
	thick := float32(3.2)
	if touch {
		armCap = 22
		thick = 3.8
	}
	arm := min(armCap, min(cr.W, cr.H)*0.28)
	x0, y0 := cr.X, cr.Y
	x1, y1 := cr.X+cr.W, cr.Y+cr.H
	// TL
	p.Fill(ui.Rect{X: x0 - 1, Y: y0 - 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x0 - 1, Y: y0 - 1, W: thick, H: arm}, white, 1)
	// TR
	p.Fill(ui.Rect{X: x1 - arm + 1, Y: y0 - 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x1 - thick + 1, Y: y0 - 1, W: thick, H: arm}, white, 1)
	// BL
	p.Fill(ui.Rect{X: x0 - 1, Y: y1 - thick + 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x0 - 1, Y: y1 - arm + 1, W: thick, H: arm}, white, 1)
	// BR
	p.Fill(ui.Rect{X: x1 - arm + 1, Y: y1 - thick + 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x1 - thick + 1, Y: y1 - arm + 1, W: thick, H: arm}, white, 1)
	// Edge midpoints
	midLen := min(float32(22), min(cr.W, cr.H)*0.22)
	if midLen >= 8 {
		xm, ym := (x0+x1)*0.5, (y0+y1)*0.5
		p.Fill(ui.Rect{X: xm - midLen*0.5, Y: y0 - 1, W: midLen, H: thick}, white, 1)
		p.Fill(ui.Rect{X: xm - midLen*0.5, Y: y1 - thick + 1, W: midLen, H: thick}, white, 1)
		p.Fill(ui.Rect{X: x0 - 1, Y: ym - midLen*0.5, W: thick, H: midLen}, white, 1)
		p.Fill(ui.Rect{X: x1 - thick + 1, Y: ym - midLen*0.5, W: thick, H: midLen}, white, 1)
	}
}

func (st *agentImageEditor) hitTestStepAnnotation(x, y float32, imgRect ui.Rect, touch bool) int {
	refDim := min(imgRect.W, imgRect.H)
	pad := float32(6)
	if touch {
		pad = 14
	}
	for i := len(st.annotations) - 1; i >= 0; i-- {
		ann := st.annotations[i]
		if ann.Kind != imgToolStep {
			continue
		}
		r := imageEditorStepRadius(ann.SizeIdx, refDim)
		cx := max(imgRect.X+r+2, min(imgRect.X+imgRect.W-r-2, imgRect.X+ann.Start[0]*imgRect.W))
		cy := max(imgRect.Y+r+2, min(imgRect.Y+imgRect.H-r-2, imgRect.Y+ann.Start[1]*imgRect.H))
		hitR := r + pad
		dx, dy := x-cx, y-cy
		if dx*dx+dy*dy <= hitR*hitR {
			return i
		}
	}
	return -1
}

func (st *agentImageEditor) hitTestCalloutTip(x, y float32, imgRect ui.Rect, touch bool) int {
	rad := float64(14)
	if touch {
		rad = 22
	}
	// Prefer currently selected callout's tip handle first.
	if idx := st.textEdit.selectedTextIdx; idx >= 0 && idx < len(st.annotations) && st.annotations[idx].Kind == imgToolCallout {
		tx := imgRect.X + st.annotations[idx].Start[0]*imgRect.W
		ty := imgRect.Y + st.annotations[idx].Start[1]*imgRect.H
		if math.Hypot(float64(x-tx), float64(y-ty)) <= rad {
			return idx
		}
	}
	return -1
}

func (st *agentImageEditor) hitTestCalloutBubble(c *ui.Context, x, y float32, imgRect ui.Rect, touch bool) int {
	refDim := min(imgRect.W, imgRect.H)
	maxW := max(64, imgRect.W*0.58)
	pad := float32(6)
	if touch {
		pad = 12
	}
	for i := len(st.annotations) - 1; i >= 0; i-- {
		ann := st.annotations[i]
		if ann.Kind != imgToolCallout || strings.TrimSpace(ann.Text) == "" {
			continue
		}
		fontSize := imageEditorTextFontSize(ann.SizeIdx, refDim)
		tw, th := c.MeasureText(maxW, ui.Span{Text: ann.Text, Size: fontSize, Weight: 600})
		padX := max(float32(8), fontSize*0.46)
		padY := max(float32(5), fontSize*0.26)
		boxW := max(fontSize*1.8, tw+padX*2)
		boxH := th + padY*2
		bx := imgRect.X + ann.End[0]*imgRect.W - boxW*0.5
		by := imgRect.Y + ann.End[1]*imgRect.H - boxH*0.5
		bx = max(imgRect.X+4, min(imgRect.X+imgRect.W-boxW-4, bx))
		by = max(imgRect.Y+4, min(imgRect.Y+imgRect.H-boxH-4, by))
		if x >= bx-pad && x <= bx+boxW+pad && y >= by-pad && y <= by+boxH+pad {
			return i
		}
	}
	return -1
}

func defaultCalloutBubblePos(tip [2]float32) [2]float32 {
	// Place bubble neatly offset above-right of the clicked target, flipping inside bounds near edges.
	dx := float32(0.16)
	dy := float32(-0.18)
	if tip[0] > 0.72 {
		dx = -0.18
	}
	if tip[1] < 0.26 {
		dy = 0.18
	}
	return [2]float32{
		imgEditorClamp01(tip[0] + dx),
		imgEditorClamp01(tip[1] + dy),
	}
}

func (st *agentImageEditor) hitTestTextAnnotation(c *ui.Context, x, y float32, imgRect ui.Rect, touch bool) int {
	refDim := min(imgRect.W, imgRect.H)
	maxW := max(48, imgRect.W*0.86)
	pad := float32(6)
	if touch {
		pad = 12
	}
	for i := len(st.annotations) - 1; i >= 0; i-- {
		ann := st.annotations[i]
		if ann.Kind != imgToolText || strings.TrimSpace(ann.Text) == "" {
			continue
		}
		fontSize := imageEditorTextFontSize(ann.SizeIdx, refDim)
		tw, th := c.MeasureText(maxW, ui.Span{Text: ann.Text, Size: fontSize, Weight: 600})
		padX := max(float32(6), fontSize*0.36)
		padY := max(float32(3), fontSize*0.18)
		boxW := tw + padX*2
		boxH := th + padY*2
		bx := imgRect.X + ann.Start[0]*imgRect.W - boxW*0.5
		by := imgRect.Y + ann.Start[1]*imgRect.H - boxH*0.5
		bx = max(imgRect.X+2, min(imgRect.X+imgRect.W-boxW-2, bx))
		by = max(imgRect.Y+2, min(imgRect.Y+imgRect.H-boxH-2, by))
		if x >= bx-pad && x <= bx+boxW+pad && y >= by-pad && y <= by+boxH+pad {
			return i
		}
	}
	return -1
}

func imageEditorToolbarButton(c *ui.Context, opts imageEditorToolbarBtnOpts) ui.Element {
	key, label, size, active, enabled, accent, action :=
		opts.key, opts.label, opts.size, opts.active, opts.enabled, opts.accent, opts.action
	btn := ui.ButtonBase(c.Key(key)).Size(size, size).Radius(8).Center().Shrink(0).
		Label(label).Tooltip(label).Disabled(!enabled).OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		if action != nil {
			action()
		}
	})
	if active {
		btn.Background(accent.Alpha(0.28)).Border(0.75, accent.Alpha(0.72))
	} else if btn.Pressed() && enabled {
		btn.Background(ui.RGBA(255, 255, 255, 0.20))
	} else if kit.TouchHover(c, btn) && enabled {
		btn.Background(ui.RGBA(255, 255, 255, 0.11))
	}
	if enabled {
		kit.ApplyTouchPressScale(c, btn, 0.92, c.Preferences().ReduceMotion)
	}
	return btn
}

type imageEditorFrameCtx struct {
	tx              locales.Messages
	p               kit.Palette
	st              *agentImageEditor
	dispW           float32
	dispH           float32
	stagePad        float32
	panelW          float32
	topBarH         float32
	btnSize         float32
	iw              int
	ih              int
	winW            float32
	isTouch         bool
	isPhone         bool
	dockedTextInput bool
	white           ui.Color
	whiteMuted      ui.Color
	whiteDim        ui.Color
	pillBg          ui.Color
	pillBorder      ui.Color
	sepCol          ui.Color
}

func (a *app) beginEditSelectedImageAnnotation(ec *imageEditorFrameCtx, idx int) {
	st := ec.st
	if idx < 0 || idx >= len(st.annotations) {
		return
	}
	ann := st.annotations[idx]
	switch ann.Kind {
	case imgToolText:
		st.textEdit.selectedTextIdx = idx
		st.textEdit.editingText = true
		st.textEdit.editingTextIdx = idx
		st.textEdit.editingTextKind = imgToolText
		st.textEdit.textPos = ann.Start
		st.textEdit.textDraft = ann.Text
		st.colorIdx = ann.ColorIdx
		st.sizeIdx = ann.SizeIdx
		st.textFillBg = ann.TextFillBg
		st.textEdit.textWantFocus = true
		a.invalidateAllWindows()
	case imgToolCallout:
		st.textEdit.selectedTextIdx = idx
		st.textEdit.editingText = true
		st.textEdit.editingTextIdx = idx
		st.textEdit.editingTextKind = imgToolCallout
		st.textEdit.calloutTip = ann.Start
		st.textEdit.textPos = ann.End
		st.textEdit.textDraft = ann.Text
		st.colorIdx = ann.ColorIdx
		st.sizeIdx = ann.SizeIdx
		st.textEdit.textWantFocus = true
		a.invalidateAllWindows()
	}
}

func (a *app) renderImageEditorHistoryButtons(c *ui.Context, ec *imageEditorFrameCtx, sz float32) {
	tx, p, st := ec.tx, ec.p, ec.st
	canUndo := len(st.undoStack) > 0 && !st.saving
	undoBtn := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
		key: "img-editor-undo", label: tx.AgentImageEditorUndo(), size: sz, enabled: canUndo, accent: p.Accent,
		action: func() {
			st.commitInlineText()
			if st.undo() {
				a.invalidateAllWindows()
			}
		},
	})
	undoBtn.Children(func() {
		col := ec.whiteDim
		if canUndo {
			col = ec.white
		}
		kit.ImgEditUndoIcon.StandardView(c, col)
	})

	canRedo := len(st.redoStack) > 0 && !st.saving
	redoBtn := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
		key: "img-editor-redo", label: tx.AgentImageEditorRedo(), size: sz, enabled: canRedo, accent: p.Accent,
		action: func() {
			st.commitInlineText()
			if st.redo() {
				a.invalidateAllWindows()
			}
		},
	})
	redoBtn.Children(func() {
		col := ec.whiteDim
		if canRedo {
			col = ec.white
		}
		kit.ImgEditRedoIcon.StandardView(c, col)
	})

	canReset := st.hasEdits() && !st.saving
	resetBtn := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
		key: "img-editor-reset", label: tx.AgentImageEditorReset(), size: sz, enabled: canReset, accent: p.Accent,
		action: func() {
			if st.resetAll() {
				a.invalidateAllWindows()
			}
		},
	})
	resetBtn.Children(func() {
		col := ec.whiteDim
		if canReset {
			col = ec.white
		}
		kit.ImgEditResetIcon.StandardView(c, col)
	})
}

func (a *app) renderImageEditorStyleControls(c *ui.Context, ec *imageEditorFrameCtx, ctrlSize float32, keepFocus, includeContextual bool) {
	tx, p, st := ec.tx, ec.p, ec.st
	sizeLabels := [3]string{
		tx.AgentImageEditorSizeSmall(),
		tx.AgentImageEditorSizeMedium(),
		tx.AgentImageEditorSizeLarge(),
	}
	dotSizes := [3]float32{5, 8, 11}
	for idx := range 3 {
		sIdx := idx
		active := st.sizeIdx == sIdx
		b := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
			key: "img-editor-size-" + strconv.Itoa(sIdx), label: sizeLabels[sIdx], size: ctrlSize, active: active, enabled: true, accent: p.Accent,
			action: func() {
				st.sizeIdx = sIdx
				if st.textEdit.selectedTextIdx >= 0 && st.textEdit.selectedTextIdx < len(st.annotations) && isSelectableAnnotationKind(st.annotations[st.textEdit.selectedTextIdx].Kind) && !st.textEdit.editingText {
					st.pushUndo()
					st.annotations[st.textEdit.selectedTextIdx].SizeIdx = sIdx
				}
				a.invalidateAllWindows()
			},
		})
		if keepFocus {
			b.KeepFocus()
		}
		b.Children(func() {
			ds := dotSizes[sIdx]
			dotCol := ec.white
			if active {
				dotCol = p.Accent
			}
			ui.Box(c).Size(ds, ds).Radius(ds * 0.5).Background(dotCol)
		})
	}

	if includeContextual && st.tool == imgToolStep {
		ui.Box(c).Size(1, 14).Background(ec.sepCol).Shrink(0)
		nextNum := strconv.Itoa(st.nextStepNumber())
		ui.Row(c.Key("img-editor-step-next")).Height(ctrlSize).Padding(0, 8).Radius(7).AlignItems(ui.Center).Shrink(0).
			Background(ui.RGBA(255, 255, 255, 0.08)).Children(func() {
			ui.Text(c, tx.AgentImageEditorStepNext(nextNum)).FontSize(11).FontWeight(600).
				TextColor(ec.whiteMuted).FontFeatures("tnum").SingleLine()
		})
	}

	showTextBg := (includeContextual && st.tool == imgToolText) || (!includeContextual && st.textEdit.editingTextKind == imgToolText)
	if showTextBg {
		ui.Box(c).Size(1, 14).Background(ec.sepCol).Shrink(0)
		bgBtn := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
			key: "img-editor-text-bg", label: tx.AgentImageEditorTextBgToggle(), size: ctrlSize, active: st.textFillBg, enabled: true, accent: p.Accent,
			action: func() {
				st.textFillBg = !st.textFillBg
				if st.textEdit.selectedTextIdx >= 0 && st.textEdit.selectedTextIdx < len(st.annotations) && st.annotations[st.textEdit.selectedTextIdx].Kind == imgToolText && !st.textEdit.editingText {
					st.pushUndo()
					st.annotations[st.textEdit.selectedTextIdx].TextFillBg = st.textFillBg
				}
				a.invalidateAllWindows()
			},
		})
		if keepFocus {
			bgBtn.KeepFocus()
		}
		bgBtn.Children(func() {
			col := ec.whiteMuted
			if st.textFillBg {
				col = ec.white
			}
			kit.ImgEditTextBgIcon.StandardView(c, col)
		})
	}

	if includeContextual && (st.tool == imgToolText || st.tool == imgToolStep || st.tool == imgToolCallout) && st.textEdit.selectedTextIdx >= 0 && st.textEdit.selectedTextIdx < len(st.annotations) && !st.textEdit.editingText {
		selKind := st.annotations[st.textEdit.selectedTextIdx].Kind
		if selKind == imgToolText || selKind == imgToolCallout {
			editBtn := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
				key: "img-editor-text-edit", label: tx.AgentImageEdit(), size: ctrlSize, enabled: true, accent: p.Accent,
				action: func() { a.beginEditSelectedImageAnnotation(ec, st.textEdit.selectedTextIdx) },
			})
			editBtn.Children(func() { kit.WSEditIcon.StandardView(c, ec.white) })
		}
		delBtn := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
			key: "img-editor-text-del", label: tx.AgentImageEditorTextDelete(), size: ctrlSize, enabled: true, accent: p.Accent,
			action: func() {
				if st.deleteSelectedText() {
					a.invalidateAllWindows()
				}
			},
		})
		delBtn.Children(func() { kit.WSTrashIcon.StandardView(c, ui.RGB(255, 110, 100)) })
	}

	ui.Box(c).Size(1, 14).Background(ec.sepCol).Shrink(0)
	dotInner := float32(15)
	if ec.isTouch {
		dotInner = 18
	}
	for idx, col := range imageEditorPalette {
		cIdx, swCol := idx, col
		selected := st.colorIdx == cIdx
		sw := ui.ButtonBase(c.Key("img-editor-color-"+strconv.Itoa(cIdx))).
			Size(ctrlSize, ctrlSize).Radius(ctrlSize * 0.5).Center().Shrink(0).
			Label(imageEditorColorLabel(tx, cIdx)).Tooltip(imageEditorColorLabel(tx, cIdx)).
			OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				st.colorIdx = cIdx
				if st.textEdit.selectedTextIdx >= 0 && st.textEdit.selectedTextIdx < len(st.annotations) && isSelectableAnnotationKind(st.annotations[st.textEdit.selectedTextIdx].Kind) && !st.textEdit.editingText {
					st.pushUndo()
					st.annotations[st.textEdit.selectedTextIdx].ColorIdx = cIdx
				}
				a.invalidateAllWindows()
			})
		if keepFocus {
			sw.KeepFocus()
		}
		if selected {
			sw.Border(1.75, ec.white)
		} else if kit.TouchHover(c, sw) {
			sw.Border(1, ui.RGBA(255, 255, 255, 0.45))
		}
		sw.Children(func() {
			inner := ui.Box(c).Size(dotInner, dotInner).Radius(dotInner * 0.5).Background(swCol)
			if cIdx == 6 {
				inner.Border(0.75, ui.RGBA(255, 255, 255, 0.45))
			}
		})
	}
}

func (a *app) registerImageEditorShortcuts(c *ui.Context, ec *imageEditorFrameCtx) {
	st := ec.st
	if st.textEdit.editingText {
		return
	}
	undoAct := func() {
		if st.undo() {
			a.invalidateAllWindows()
		}
	}
	redoAct := func() {
		if st.redo() {
			a.invalidateAllWindows()
		}
	}
	c.OnWindowShortcut(ui.Super, ui.KeyZ, undoAct)
	c.OnWindowShortcut(ui.Ctrl, ui.KeyZ, undoAct)
	c.OnWindowShortcut(ui.Super|ui.Shift, ui.KeyZ, redoAct)
	c.OnWindowShortcut(ui.Ctrl|ui.Shift, ui.KeyZ, redoAct)
	c.OnWindowShortcut(ui.Ctrl, ui.KeyY, redoAct)
	c.OnWindowShortcut(ui.Super, ui.KeyEnter, func() { a.saveImageEditor() })
	c.OnWindowShortcut(ui.Ctrl, ui.KeyEnter, func() { a.saveImageEditor() })
	if st.textEdit.selectedTextIdx >= 0 {
		delAct := func() {
			if st.deleteSelectedText() {
				a.invalidateAllWindows()
			}
		}
		c.OnWindowShortcut(0, ui.KeyBackspace, delAct)
		c.OnWindowShortcut(0, ui.KeyDelete, delAct)
	}
}
