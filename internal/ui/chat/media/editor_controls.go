package media

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/imageeditor"
	"kong/internal/ui/kit"
	"kong/locales"
)

type toolbarBtnOpts struct {
	key     string
	label   string
	size    float32
	active  bool
	enabled bool
	accent  ui.Color
	action  func()
}

func (st *EditorState) applyCropAspect(aspect imageeditor.CropAspect) {
	st.cropAspect = aspect
	if aspect == imageeditor.CropFree || st.WorkingRGBA == nil {
		return
	}
	iw := float32(st.WorkingRGBA.Bounds().Dx())
	ih := float32(st.WorkingRGBA.Bounds().Dy())
	if iw <= 0 || ih <= 0 {
		return
	}
	var targetRatio float32
	switch aspect {
	case imageeditor.Crop1x1:
		targetRatio = 1
	case imageeditor.Crop4x3:
		targetRatio = 4.0 / 3.0
	case imageeditor.Crop16x9:
		targetRatio = 16.0 / 9.0
	default:
		return
	}
	st.pushUndo()
	curW := st.Crop.W * iw
	curH := st.Crop.H * ih
	cx := (st.Crop.X + st.Crop.W*0.5) * iw
	cy := (st.Crop.Y + st.Crop.H*0.5) * ih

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
	nw := imageeditor.Clamp01(newW / iw)
	nh := imageeditor.Clamp01(newH / ih)
	nx := imageeditor.Clamp01(cx/iw - nw*0.5)
	ny := imageeditor.Clamp01(cy/ih - nh*0.5)
	if nx+nw > 1 {
		nx = 1 - nw
	}
	if ny+nh > 1 {
		ny = 1 - nh
	}
	st.Crop = imageeditor.NormRect{X: max(0, nx), Y: max(0, ny), W: nw, H: nh}
}

func cropAspectRatio(aspect imageeditor.CropAspect) float32 {
	switch aspect {
	case imageeditor.Crop1x1:
		return 1
	case imageeditor.Crop4x3:
		return 4.0 / 3.0
	case imageeditor.Crop16x9:
		return 16.0 / 9.0
	default:
		return 0
	}
}

func hitTestCropHandle(x, y float32, cropRect ui.Rect, touch bool) imageeditor.CropHandle {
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
		return imageeditor.CropHandleTL
	case near(x1, y0):
		return imageeditor.CropHandleTR
	case near(x0, y1):
		return imageeditor.CropHandleBL
	case near(x1, y1):
		return imageeditor.CropHandleBR
	case near(xm, y0):
		return imageeditor.CropHandleT
	case near(xm, y1):
		return imageeditor.CropHandleB
	case near(x0, ym):
		return imageeditor.CropHandleL
	case near(x1, ym):
		return imageeditor.CropHandleR
	case x >= x0 && x <= x1 && y >= y0 && y <= y1:
		return imageeditor.CropHandleMove
	default:
		return imageeditor.CropHandleNone
	}
}

func updateCropFromDrag(
	orig imageeditor.NormRect,
	handle imageeditor.CropHandle,
	start, cur [2]float32,
	imgW, imgH float32,
	aspect imageeditor.CropAspect,
) imageeditor.NormRect {
	dx := cur[0] - start[0]
	dy := cur[1] - start[1]
	minW := max(float32(0.05), min(float32(0.25), 24/max(1, imgW)))
	minH := max(float32(0.05), min(float32(0.25), 24/max(1, imgH)))

	if handle == imageeditor.CropHandleMove {
		nx := max(0, min(1-orig.W, orig.X+dx))
		ny := max(0, min(1-orig.H, orig.Y+dy))
		return imageeditor.NormRect{X: nx, Y: ny, W: orig.W, H: orig.H}
	}

	left := orig.X
	top := orig.Y
	right := orig.X + orig.W
	bottom := orig.Y + orig.H

	switch handle {
	case imageeditor.CropHandleTL:
		left = imageeditor.Clamp01(min(right-minW, orig.X+dx))
		top = imageeditor.Clamp01(min(bottom-minH, orig.Y+dy))
	case imageeditor.CropHandleTR:
		right = imageeditor.Clamp01(max(left+minW, orig.X+orig.W+dx))
		top = imageeditor.Clamp01(min(bottom-minH, orig.Y+dy))
	case imageeditor.CropHandleBL:
		left = imageeditor.Clamp01(min(right-minW, orig.X+dx))
		bottom = imageeditor.Clamp01(max(top+minH, orig.Y+orig.H+dy))
	case imageeditor.CropHandleBR:
		right = imageeditor.Clamp01(max(left+minW, orig.X+orig.W+dx))
		bottom = imageeditor.Clamp01(max(top+minH, orig.Y+orig.H+dy))
	case imageeditor.CropHandleT:
		top = imageeditor.Clamp01(min(bottom-minH, orig.Y+dy))
	case imageeditor.CropHandleB:
		bottom = imageeditor.Clamp01(max(top+minH, orig.Y+orig.H+dy))
	case imageeditor.CropHandleL:
		left = imageeditor.Clamp01(min(right-minW, orig.X+dx))
	case imageeditor.CropHandleR:
		right = imageeditor.Clamp01(max(left+minW, orig.X+orig.W+dx))
	}

	r := imageeditor.NormRect{X: left, Y: top, W: right - left, H: bottom - top}
	if ratio := cropAspectRatio(aspect); ratio > 0 && imgW > 0 && imgH > 0 {
		normRatio := ratio * (imgH / imgW)
		switch handle {
		case imageeditor.CropHandleT, imageeditor.CropHandleB:
			w := r.H * normRatio
			cx := orig.X + orig.W*0.5
			if w > 1 {
				w = 1
				r.H = w / normRatio
			}
			r.W = max(minW, w)
			r.X = max(0, min(1-r.W, cx-r.W*0.5))
			if handle == imageeditor.CropHandleT {
				r.Y = bottom - r.H
			}
		default:
			h := r.W / normRatio
			if handle == imageeditor.CropHandleTL || handle == imageeditor.CropHandleTR {
				if bottom-h < 0 {
					h = bottom
					r.W = h * normRatio
					if handle == imageeditor.CropHandleTL {
						r.X = right - r.W
					}
				}
				r.H = max(minH, h)
				r.Y = bottom - r.H
			} else {
				if top+h > 1 {
					h = 1 - top
					r.W = h * normRatio
					if handle == imageeditor.CropHandleBL {
						r.X = right - r.W
					}
				}
				r.H = max(minH, h)
			}
		}
	}
	r.X = imageeditor.Clamp01(r.X)
	r.Y = imageeditor.Clamp01(r.Y)
	r.W = max(minW, min(1-r.X, r.W))
	r.H = max(minH, min(1-r.Y, r.H))
	return r
}

func paintCropOverlay(p *ui.Painter, imgRect ui.Rect, crop imageeditor.NormRect, activeCropTool, touch bool) {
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

	gridCol := ui.RGBA(255, 255, 255, 0.34)
	for i := 1; i <= 2; i++ {
		gx := cr.X + cr.W*float32(i)/3
		gy := cr.Y + cr.H*float32(i)/3
		p.Fill(ui.Rect{X: gx - 0.5, Y: cr.Y, W: 1, H: cr.H}, gridCol, 0)
		p.Fill(ui.Rect{X: cr.X, Y: gy - 0.5, W: cr.W, H: 1}, gridCol, 0)
	}

	white := ui.RGBA(255, 255, 255, 0.96)
	p.Stroke(cr, white, 0, 1.5)

	armCap := float32(18)
	thick := float32(3.2)
	if touch {
		armCap = 22
		thick = 3.8
	}
	arm := min(armCap, min(cr.W, cr.H)*0.28)
	x0, y0 := cr.X, cr.Y
	x1, y1 := cr.X+cr.W, cr.Y+cr.H
	p.Fill(ui.Rect{X: x0 - 1, Y: y0 - 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x0 - 1, Y: y0 - 1, W: thick, H: arm}, white, 1)
	p.Fill(ui.Rect{X: x1 - arm + 1, Y: y0 - 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x1 - thick + 1, Y: y0 - 1, W: thick, H: arm}, white, 1)
	p.Fill(ui.Rect{X: x0 - 1, Y: y1 - thick + 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x0 - 1, Y: y1 - arm + 1, W: thick, H: arm}, white, 1)
	p.Fill(ui.Rect{X: x1 - arm + 1, Y: y1 - thick + 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x1 - thick + 1, Y: y1 - arm + 1, W: thick, H: arm}, white, 1)

	midLen := min(float32(22), min(cr.W, cr.H)*0.22)
	if midLen >= 8 {
		xm, ym := (x0+x1)*0.5, (y0+y1)*0.5
		p.Fill(ui.Rect{X: xm - midLen*0.5, Y: y0 - 1, W: midLen, H: thick}, white, 1)
		p.Fill(ui.Rect{X: xm - midLen*0.5, Y: y1 - thick + 1, W: midLen, H: thick}, white, 1)
		p.Fill(ui.Rect{X: x0 - 1, Y: ym - midLen*0.5, W: thick, H: midLen}, white, 1)
		p.Fill(ui.Rect{X: x1 - thick + 1, Y: ym - midLen*0.5, W: thick, H: midLen}, white, 1)
	}
}

func (st *EditorState) hitTestStepAnnotation(x, y float32, imgRect ui.Rect, touch bool) int {
	refDim := min(imgRect.W, imgRect.H)
	pad := float32(6)
	if touch {
		pad = 14
	}
	for i := len(st.Annotations) - 1; i >= 0; i-- {
		ann := st.Annotations[i]
		if ann.Kind != imageeditor.ToolStep {
			continue
		}
		r := imageeditor.StepRadius(ann.SizeIdx, refDim)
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

func (st *EditorState) hitTestCalloutTip(x, y float32, imgRect ui.Rect, touch bool) int {
	rad := float64(14)
	if touch {
		rad = 22
	}
	if idx := st.TextEdit.selectedTextIdx; idx >= 0 && idx < len(st.Annotations) && st.Annotations[idx].Kind == imageeditor.ToolCallout {
		tx := imgRect.X + st.Annotations[idx].Start[0]*imgRect.W
		ty := imgRect.Y + st.Annotations[idx].Start[1]*imgRect.H
		if math.Hypot(float64(x-tx), float64(y-ty)) <= rad {
			return idx
		}
	}
	return -1
}

func (st *EditorState) hitTestCalloutBubble(c *ui.Context, x, y float32, imgRect ui.Rect, touch bool) int {
	refDim := min(imgRect.W, imgRect.H)
	maxW := max(64, imgRect.W*0.58)
	pad := float32(6)
	if touch {
		pad = 12
	}
	for i := len(st.Annotations) - 1; i >= 0; i-- {
		ann := st.Annotations[i]
		if ann.Kind != imageeditor.ToolCallout || strings.TrimSpace(ann.Text) == "" {
			continue
		}
		fontSize := imageeditor.TextFontSize(ann.SizeIdx, refDim)
		tw, th := c.MeasureText(maxW, ui.Span{Text: ann.Text, Size: fontSize, Weight: kit.WeightStrong})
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
	dx := float32(0.16)
	dy := float32(-0.18)
	if tip[0] > 0.72 {
		dx = -0.18
	}
	if tip[1] < 0.26 {
		dy = 0.18
	}
	return [2]float32{
		imageeditor.Clamp01(tip[0] + dx),
		imageeditor.Clamp01(tip[1] + dy),
	}
}

func (st *EditorState) hitTestTextAnnotation(c *ui.Context, x, y float32, imgRect ui.Rect, touch bool) int {
	refDim := min(imgRect.W, imgRect.H)
	maxW := max(48, imgRect.W*0.86)
	pad := float32(6)
	if touch {
		pad = 12
	}
	for i := len(st.Annotations) - 1; i >= 0; i-- {
		ann := st.Annotations[i]
		if ann.Kind != imageeditor.ToolText || strings.TrimSpace(ann.Text) == "" {
			continue
		}
		fontSize := imageeditor.TextFontSize(ann.SizeIdx, refDim)
		tw, th := c.MeasureText(maxW, ui.Span{Text: ann.Text, Size: fontSize, Weight: kit.WeightStrong})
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

func toolbarButton(c *ui.Context, opts toolbarBtnOpts) ui.Element {
	btn := ui.ButtonBase(c.Key(opts.key)).Size(opts.size, opts.size).Radius(8).Center().Shrink(0).
		Label(opts.label).Tooltip(opts.label).Disabled(!opts.enabled).OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		if opts.action != nil {
			opts.action()
		}
	})
	if opts.active {
		btn.Background(opts.accent.Alpha(0.28)).Border(0.75, opts.accent.Alpha(0.72))
	} else if btn.Pressed() && opts.enabled {
		btn.Background(ui.RGBA(255, 255, 255, 0.20))
	} else if kit.TouchHover(c, btn) && opts.enabled {
		btn.Background(ui.RGBA(255, 255, 255, 0.11))
	}
	if opts.enabled {
		kit.ApplyTouchPressScale(c, btn, 0.92, c.Preferences().ReduceMotion)
	}
	return btn
}

type editorFrameCtx struct {
	tx              locales.Messages
	p               kit.Palette
	st              *EditorState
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

func (ctr *Controller) beginEditSelectedAnnotation(ec *editorFrameCtx, idx int) {
	st := ec.st
	if idx < 0 || idx >= len(st.Annotations) {
		return
	}
	ann := st.Annotations[idx]
	switch ann.Kind {
	case imageeditor.ToolText:
		st.TextEdit.selectedTextIdx = idx
		st.TextEdit.EditingText = true
		st.TextEdit.editingTextIdx = idx
		st.TextEdit.EditingTextKind = imageeditor.ToolText
		st.TextEdit.textPos = ann.Start
		st.TextEdit.textDraft = ann.Text
		st.ColorIdx = ann.ColorIdx
		st.SizeIdx = ann.SizeIdx
		st.TextFillBg = ann.TextFillBg
		st.TextEdit.textWantFocus = true
		ctr.invalidateAll()
	case imageeditor.ToolCallout:
		st.TextEdit.selectedTextIdx = idx
		st.TextEdit.EditingText = true
		st.TextEdit.editingTextIdx = idx
		st.TextEdit.EditingTextKind = imageeditor.ToolCallout
		st.TextEdit.calloutTip = ann.Start
		st.TextEdit.textPos = ann.End
		st.TextEdit.textDraft = ann.Text
		st.ColorIdx = ann.ColorIdx
		st.SizeIdx = ann.SizeIdx
		st.TextEdit.textWantFocus = true
		ctr.invalidateAll()
	}
}

func (ctr *Controller) renderHistoryButtons(c *ui.Context, ec *editorFrameCtx, sz float32) {
	tx, p, st := ec.tx, ec.p, ec.st
	canUndo := len(st.undoStack) > 0 && !st.Saving
	undoBtn := toolbarButton(c, toolbarBtnOpts{
		key: "img-editor-undo", label: tx.AgentImageEditorUndo(), size: sz, enabled: canUndo, accent: p.Accent,
		action: func() {
			st.commitInlineText()
			if st.undo() {
				ctr.invalidateAll()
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

	canRedo := len(st.redoStack) > 0 && !st.Saving
	redoBtn := toolbarButton(c, toolbarBtnOpts{
		key: "img-editor-redo", label: tx.AgentImageEditorRedo(), size: sz, enabled: canRedo, accent: p.Accent,
		action: func() {
			st.commitInlineText()
			if st.redo() {
				ctr.invalidateAll()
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

	canReset := st.hasEdits() && !st.Saving
	resetBtn := toolbarButton(c, toolbarBtnOpts{
		key: "img-editor-reset", label: tx.AgentImageEditorReset(), size: sz, enabled: canReset, accent: p.Accent,
		action: func() {
			if st.resetAll() {
				ctr.invalidateAll()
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

func (ctr *Controller) renderStyleControls(c *ui.Context, ec *editorFrameCtx, ctrlSize float32, keepFocus, includeContextual bool) {
	tx, p, st := ec.tx, ec.p, ec.st
	sizeLabels := [3]string{
		tx.AgentImageEditorSizeSmall(),
		tx.AgentImageEditorSizeMedium(),
		tx.AgentImageEditorSizeLarge(),
	}
	dotSizes := [3]float32{5, 8, 11}
	for idx := range 3 {
		sIdx := idx
		active := st.SizeIdx == sIdx
		b := toolbarButton(c, toolbarBtnOpts{
			key: "img-editor-size-" + strconv.Itoa(sIdx), label: sizeLabels[sIdx], size: ctrlSize, active: active, enabled: true, accent: p.Accent,
			action: func() {
				st.SizeIdx = sIdx
				if st.TextEdit.selectedTextIdx >= 0 && st.TextEdit.selectedTextIdx < len(st.Annotations) && imageeditor.IsSelectableAnnotationKind(st.Annotations[st.TextEdit.selectedTextIdx].Kind) && !st.TextEdit.EditingText {
					st.pushUndo()
					st.Annotations[st.TextEdit.selectedTextIdx].SizeIdx = sIdx
				}
				ctr.invalidateAll()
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

	if includeContextual && st.Tool == imageeditor.ToolStep {
		ui.Box(c).Size(1, 14).Background(ec.sepCol).Shrink(0)
		nextNum := strconv.Itoa(st.nextStepNumber())
		ui.Row(c.Key("img-editor-step-next")).Height(ctrlSize).Padding(0, 8).Radius(7).AlignItems(ui.Center).Shrink(0).
			Background(ui.RGBA(255, 255, 255, 0.08)).Children(func() {
			ui.Text(c, tx.AgentImageEditorStepNext(nextNum)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
				TextColor(ec.whiteMuted).FontFeatures("tnum").SingleLine()
		})
	}

	showTextBg := (includeContextual && st.Tool == imageeditor.ToolText) || (!includeContextual && st.TextEdit.EditingTextKind == imageeditor.ToolText)
	if showTextBg {
		ui.Box(c).Size(1, 14).Background(ec.sepCol).Shrink(0)
		bgBtn := toolbarButton(c, toolbarBtnOpts{
			key: "img-editor-text-bg", label: tx.AgentImageEditorTextBgToggle(), size: ctrlSize, active: st.TextFillBg, enabled: true, accent: p.Accent,
			action: func() {
				st.TextFillBg = !st.TextFillBg
				if st.TextEdit.selectedTextIdx >= 0 && st.TextEdit.selectedTextIdx < len(st.Annotations) && st.Annotations[st.TextEdit.selectedTextIdx].Kind == imageeditor.ToolText && !st.TextEdit.EditingText {
					st.pushUndo()
					st.Annotations[st.TextEdit.selectedTextIdx].TextFillBg = st.TextFillBg
				}
				ctr.invalidateAll()
			},
		})
		if keepFocus {
			bgBtn.KeepFocus()
		}
		bgBtn.Children(func() {
			col := ec.whiteMuted
			if st.TextFillBg {
				col = ec.white
			}
			kit.ImgEditTextBgIcon.StandardView(c, col)
		})
	}

	if includeContextual && (st.Tool == imageeditor.ToolText || st.Tool == imageeditor.ToolStep || st.Tool == imageeditor.ToolCallout) && st.TextEdit.selectedTextIdx >= 0 && st.TextEdit.selectedTextIdx < len(st.Annotations) && !st.TextEdit.EditingText {
		selKind := st.Annotations[st.TextEdit.selectedTextIdx].Kind
		if selKind == imageeditor.ToolText || selKind == imageeditor.ToolCallout {
			editBtn := toolbarButton(c, toolbarBtnOpts{
				key: "img-editor-text-edit", label: tx.AgentImageEdit(), size: ctrlSize, enabled: true, accent: p.Accent,
				action: func() { ctr.beginEditSelectedAnnotation(ec, st.TextEdit.selectedTextIdx) },
			})
			editBtn.Children(func() { kit.WSEditIcon.StandardView(c, ec.white) })
		}
		delBtn := toolbarButton(c, toolbarBtnOpts{
			key: "img-editor-text-del", label: tx.AgentImageEditorTextDelete(), size: ctrlSize, enabled: true, accent: p.Accent,
			action: func() {
				if st.deleteSelectedText() {
					ctr.invalidateAll()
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
	for idx, col := range imageeditor.Palette {
		cIdx, swCol := idx, col
		selected := st.ColorIdx == cIdx
		sw := ui.ButtonBase(c.Key("img-editor-color-"+strconv.Itoa(cIdx))).
			Size(ctrlSize, ctrlSize).Radius(ctrlSize * 0.5).Center().Shrink(0).
			Label(colorLabel(tx, cIdx)).Tooltip(colorLabel(tx, cIdx)).
			OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				st.ColorIdx = cIdx
				if st.TextEdit.selectedTextIdx >= 0 && st.TextEdit.selectedTextIdx < len(st.Annotations) && imageeditor.IsSelectableAnnotationKind(st.Annotations[st.TextEdit.selectedTextIdx].Kind) && !st.TextEdit.EditingText {
					st.pushUndo()
					st.Annotations[st.TextEdit.selectedTextIdx].ColorIdx = cIdx
				}
				ctr.invalidateAll()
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

func (ctr *Controller) registerEditorShortcuts(c *ui.Context, ec *editorFrameCtx) {
	st := ec.st
	if st.TextEdit.EditingText {
		return
	}
	undoAct := func() {
		if st.undo() {
			ctr.invalidateAll()
		}
	}
	redoAct := func() {
		if st.redo() {
			ctr.invalidateAll()
		}
	}
	c.OnWindowShortcut(ui.Super, ui.KeyZ, undoAct)
	c.OnWindowShortcut(ui.Ctrl, ui.KeyZ, undoAct)
	c.OnWindowShortcut(ui.Super|ui.Shift, ui.KeyZ, redoAct)
	c.OnWindowShortcut(ui.Ctrl|ui.Shift, ui.KeyZ, redoAct)
	c.OnWindowShortcut(ui.Ctrl, ui.KeyY, redoAct)
	c.OnWindowShortcut(ui.Super, ui.KeyEnter, func() { ctr.saveEditor() })
	c.OnWindowShortcut(ui.Ctrl, ui.KeyEnter, func() { ctr.saveEditor() })
	if st.TextEdit.selectedTextIdx >= 0 {
		delAct := func() {
			if st.deleteSelectedText() {
				ctr.invalidateAll()
			}
		}
		c.OnWindowShortcut(0, ui.KeyBackspace, delAct)
		c.OnWindowShortcut(0, ui.KeyDelete, delAct)
	}
}
