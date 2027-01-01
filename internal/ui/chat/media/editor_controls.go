package media

import (
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/imageeditor"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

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
	scrim := s.RGBA(0, 0, 0, scrimAlpha)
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
		p.Border(cr, s.RGBA(255, 255, 255, 0.50), 1, 0)
		return
	}

	gridCol := s.RGBA(255, 255, 255, 0.34)
	for i := 1; i <= 2; i++ {
		gx := cr.X + cr.W*float32(i)/3
		gy := cr.Y + cr.H*float32(i)/3
		p.Fill(ui.Rect{X: gx - 0.5, Y: cr.Y, W: 1, H: cr.H}, gridCol, 0)
		p.Fill(ui.Rect{X: cr.X, Y: gy - 0.5, W: cr.W, H: 1}, gridCol, 0)
	}

	white := s.RGBA(255, 255, 255, 0.96)
	p.Border(cr, white, 1.5, 0)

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

func (st *EditorState) hitTestCalloutBubble(x, y float32, imgRect ui.Rect, touch bool) int {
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
		tw, th := kit.Size(ui.ShapeText(ann.Text, s.Of(s.FontSize(fontSize), s.FontWeight(kit.WeightStrong)), maxW))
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

func (st *EditorState) hitTestTextAnnotation(x, y float32, imgRect ui.Rect, touch bool) int {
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
		tw, th := kit.Size(ui.ShapeText(ann.Text, s.Of(s.FontSize(fontSize), s.FontWeight(kit.WeightStrong)), maxW))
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

// The editor stands on a dark ground of its own, in whatever theme the window is.
var (
	editorWhite = s.RGBA(255, 255, 255, 0.94)
	editorMuted = s.RGBA(255, 255, 255, 0.58)
	editorDim   = s.RGBA(255, 255, 255, 0.30)
	editorPill  = s.RGBA(20, 21, 26, 0.88)
	editorLine  = s.RGBA(255, 255, 255, 0.14)
)

// editorView is what the parts of the editor share.
type editorView struct {
	*Controller
	p     kit.Palette
	tx    locales.Messages
	st    *EditorState
	room  func() editorRoom
	btn   float32
	touch bool
}

// fills is the look of a button of the editor. on tells whether it is chosen.
func (ed editorView) fills(on func() bool, hovered, pressed float32) s.Attr {
	return s.Of(kit.Hovered(s.Background(s.RGBA(255, 255, 255, hovered))), s.Pressed(s.Background(s.RGBA(255, 255, 255, pressed))),
		kit.Holds(on, s.Background(ed.p.Accent.Alpha(0.28)), s.BorderWidth(0.75), s.BorderColor(ed.p.Accent.Alpha(0.72))))
}

// toolButton is a square button of the editor's bars.
type toolButton struct {
	key, label string
	size       float32
	// on tells whether it is chosen, and off that it does nothing as things
	// stand. Either may be nil for never.
	on, off func() bool
	run     func()
}

func (ed editorView) button(b toolButton, face func()) ui.Element {
	live.Else(&b.on, false)
	live.Else(&b.off, false)
	btn := ui.ButtonBase().Key(b.key).Label(b.label).Tooltip(b.label).Disabled(live.Of(b.off)).
		Style(s.Width(b.size), s.Height(b.size), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), ed.fills(b.on, 0.11, 0.20)).
		OnClick(func() {
			kit.PlayTouchHapticSelection()
			b.run()
		})
	kit.ApplyTouchPressScale(btn, 0.92, false)
	return btn.Children(face)
}

// tint is yes while on holds, and no otherwise.
func tint(on func() bool, yes, no s.Color) func() s.Color {
	return live.Of(func() s.Color {
		if on() {
			return yes
		}
		return no
	})
}

func (ed editorView) editSelected(idx int) {
	st := ed.st
	if idx < 0 || idx >= len(st.Annotations) {
		return
	}
	ann, edit := st.Annotations[idx], &st.TextEdit
	switch ann.Kind {
	case imageeditor.ToolText:
		edit.textPos, st.TextFillBg = ann.Start, ann.TextFillBg
	case imageeditor.ToolCallout:
		edit.calloutTip, edit.textPos = ann.Start, ann.End
	default:
		return
	}
	edit.selectedTextIdx, edit.editingTextIdx = idx, idx
	edit.EditingText, edit.EditingTextKind, edit.textDraft = true, ann.Kind, ann.Text
	st.ColorIdx, st.SizeIdx = ann.ColorIdx, ann.SizeIdx
}

// history are the buttons that go back, forth, and to the picture as it was.
func (ed editorView) history(size float32) {
	st, tx := ed.st, ed.tx
	button := func(key, label string, icon kit.IconRef, can func() bool, run func()) {
		off := func() bool { return st.Saving || !can() }
		ed.button(toolButton{key: key, label: label, size: size, off: off, run: run}, func() { icon.StandardView(tint(off, editorDim, editorWhite)) })
	}
	button("img-editor-undo", tx.AgentImageEditorUndo(), kit.ImgEditUndoIcon, func() bool { return len(st.undoStack) > 0 }, func() {
		st.commitInlineText()
		st.undo()
	})
	button("img-editor-redo", tx.AgentImageEditorRedo(), kit.ImgEditRedoIcon, func() bool { return len(st.redoStack) > 0 }, func() {
		st.commitInlineText()
		st.redo()
	})
	button("img-editor-reset", tx.AgentImageEditorReset(), kit.ImgEditResetIcon, st.hasEdits, func() { st.resetAll() })
}

// separator parts the buttons of a bar.
func separator(height float32) {
	ui.Box().Style(s.Width(1), s.Height(height), s.Background(editorLine), s.NoShrink(true))
}

// styles choose the size and the color of what is drawn. While text is typed on a
// phone they stand over its field, which keeps the keyboard: typing.
func (ed editorView) styles(size float32, typing bool) {
	st, tx, p := ed.st, ed.tx, ed.p
	keep := func(btn ui.Element) {
		if typing {
			btn.KeepFocus()
		}
	}
	for i, label := range [...]string{tx.AgentImageEditorSizeSmall(), tx.AgentImageEditorSizeMedium(), tx.AgentImageEditorSizeLarge()} {
		on := func() bool { return st.SizeIdx == i }
		keep(ed.button(toolButton{key: "img-editor-size-" + strconv.Itoa(i), label: label, size: size, on: on, run: func() {
			st.SizeIdx = i
			st.restyle(func(ann *imageeditor.Annotation) { ann.SizeIdx = i })
		}}, func() {
			dot := [...]float32{5, 8, 11}[i]
			ui.Box().Style(s.Width(dot), s.Height(dot), s.Radius(dot/2), s.Background(tint(on, p.Accent, editorWhite)))
		}))
	}
	if !typing {
		live.Show(func() bool { return st.Tool == imageeditor.ToolStep }, func() {
			separator(14)
			ui.Row().Key("img-editor-step-next").Style(s.Height(size), s.Padding(0, 8), s.Radius(7), s.Align(s.Center), s.NoShrink(true), s.Background(s.RGBA(255, 255, 255, 0.08))).Children(func() {
				ui.Text(live.Of(func() string { return tx.AgentImageEditorStepNext(strconv.Itoa(st.nextStepNumber())) })).
					Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(editorMuted), s.FontFeatures("tnum"), s.SingleLine(true))
			})
		})
	}
	live.Show(func() bool {
		if typing {
			return st.TextEdit.EditingTextKind == imageeditor.ToolText
		}
		return st.Tool == imageeditor.ToolText
	}, func() {
		separator(14)
		on := func() bool { return st.TextFillBg }
		keep(ed.button(toolButton{key: "img-editor-text-bg", label: tx.AgentImageEditorTextBgToggle(), size: size, on: on, run: func() {
			st.TextFillBg = !st.TextFillBg
			if ann := st.selected(); ann != nil && ann.Kind == imageeditor.ToolText {
				st.restyle(func(ann *imageeditor.Annotation) { ann.TextFillBg = st.TextFillBg })
			}
		}}, func() { kit.ImgEditTextBgIcon.StandardView(tint(on, editorWhite, editorMuted)) }))
	})
	if !typing {
		ed.selectedButtons(size)
	}
	separator(14)
	ed.colors(size, keep)
}

// selectedButtons edit and delete the text, the number or the callout chosen.
func (ed editorView) selectedButtons(size float32) {
	st, tx := ed.st, ed.tx
	picked := func() bool {
		return st.selected() != nil && (st.Tool == imageeditor.ToolText || st.Tool == imageeditor.ToolStep || st.Tool == imageeditor.ToolCallout)
	}
	live.Show(func() bool { return picked() && st.selected().Kind != imageeditor.ToolStep }, func() {
		ed.button(toolButton{key: "img-editor-text-edit", label: tx.AgentImageEdit(), size: size, run: func() { ed.editSelected(st.TextEdit.selectedTextIdx) }},
			func() { kit.WSEditIcon.StandardView(editorWhite) })
	})
	live.Show(picked, func() {
		ed.button(toolButton{key: "img-editor-text-del", label: tx.AgentImageEditorTextDelete(), size: size, run: func() { st.deleteSelectedText() }},
			func() { kit.WSTrashIcon.StandardView(s.RGB(255, 110, 100)) })
	})
}

func (ed editorView) colors(size float32, keep func(btn ui.Element)) {
	st := ed.st
	dot := float32(15)
	if ed.touch {
		dot = 18
	}
	for i, color := range imageeditor.Palette {
		label := colorLabel(ed.tx, i)
		btn := ui.ButtonBase().Key("img-editor-color-"+strconv.Itoa(i)).Label(label).Tooltip(label).
			Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				kit.Hovered(s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, 0.45))),
				kit.Holds(func() bool { return st.ColorIdx == i }, s.BorderWidth(1.75), s.BorderColor(editorWhite))).
			OnClick(func() {
				kit.PlayTouchHapticSelection()
				st.ColorIdx = i
				st.restyle(func(ann *imageeditor.Annotation) { ann.ColorIdx = i })
			})
		keep(btn)
		btn.Children(func() {
			inner := ui.Box().Style(s.Width(dot), s.Height(dot), s.Radius(dot/2), s.Background(color))
			if i == 6 {
				inner.Style(s.BorderWidth(0.75), s.BorderColor(s.RGBA(255, 255, 255, 0.45)))
			}
		})
	}
}

// shortcuts work while no text is typed.
func (ed editorView) shortcuts() {
	st := ed.st
	live.Show(func() bool { return !st.TextEdit.EditingText }, func() {
		undo, redo := func() { st.undo() }, func() { st.redo() }
		ui.Shortcut(ui.Ctrl, ui.KeyY, redo)
		for _, mod := range [...]ui.Modifiers{ui.Super, ui.Ctrl} {
			ui.Shortcut(mod, ui.KeyZ, undo)
			ui.Shortcut(mod|ui.Shift, ui.KeyZ, redo)
			ui.Shortcut(mod, ui.KeyEnter, ed.saveEditor)
		}
	})
	live.Show(func() bool { return st.selected() != nil }, func() {
		remove := func() { st.deleteSelectedText() }
		ui.Shortcut(0, ui.KeyBackspace, remove)
		ui.Shortcut(0, ui.KeyDelete, remove)
	})
}
