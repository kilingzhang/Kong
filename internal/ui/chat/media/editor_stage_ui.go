package media

import (
	"math"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/imageeditor"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// head is the bar over the picture: what it is, and the buttons that leave.
func (ed editorView) head(phone bool) {
	st := ed.st
	pill := s.Of(s.Background(editorPill), s.BorderWidth(0.5), s.BorderColor(editorLine))
	if phone {
		ui.Row().Key("img-editor-head").Style(s.Width(s.Fill), s.Height(func() float32 { return ed.room().headH }), s.Padding(0, 10), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6), s.NoShrink(true)).Children(func() {
			ed.cancelButton(s.Of(s.Height(36), s.Radius(10), s.Pressed(s.Background(s.RGBA(255, 255, 255, 0.18)))), kit.FontBody)
			ui.Row().Key("img-editor-top-history").Style(pill, s.Padding(2, 4), s.Radius(11), s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				live.From(func() bool { return ed.room().winW < 360 }, func(tight bool) {
					if tight {
						ed.history(30)
					} else {
						ed.history(34)
					}
				})
			})
			ed.doneButton(s.Of(s.Height(36), s.Padding(0, 13), s.Radius(10), s.Gap(4)), kit.FontBody)
		})
		return
	}
	ui.Row().Key("img-editor-head").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
		ui.Row().Style(pill, s.Gap(8), s.Align(s.Center), s.MinWidth(0), s.Shrink(1), s.Padding(5, 10), s.Radius(10)).Children(func() {
			ui.Text(live.Of(func() string { return st.label })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(editorWhite), s.SingleLine(true), s.Ellipsis("…"),
				s.MaxWidth(func() float32 { return max(float32(90), ed.room().panelW-280) }))
			live.Show(func() bool { r := ed.room(); return r.ownW > 0 && r.ownH > 0 }, func() { ed.cropSize(s.Of()) })
		})
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ed.cancelButton(s.Of(s.Height(ed.btn), s.Radius(9), kit.Hovered(s.Background(s.RGBA(255, 255, 255, 0.10))), s.Pressed(s.Background(s.RGBA(255, 255, 255, 0.16)))), kit.FontLabel)
			ed.doneButton(s.Of(s.Height(ed.btn), s.Padding(0, 14), s.Radius(9), s.Gap(5)), kit.FontLabel)
		})
	})
}

func (ed editorView) cancelButton(look s.Attr, size float32) {
	label := ed.tx.AgentImageEditorCancel()
	btn := ui.ButtonBase().Key("img-editor-cancel").Label(label).Disabled(live.Of(ed.saving)).
		Style(s.Padding(0, 12), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(editorPill), s.BorderWidth(0.5), s.BorderColor(editorLine), look).
		OnClick(func() {
			kit.PlayTouchHapticSelection()
			ed.CloseEditor()
		})
	kit.ApplyTouchPressScale(btn, 0.94, false)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.TextColor(editorWhite), s.SingleLine(true))
	})
}

func (ed editorView) doneButton(look s.Attr, size float32) {
	st, white := ed.st, s.RGB(255, 255, 255)
	label := live.Of(func() string {
		if st.Saving {
			return ed.tx.AgentImageEditorSaving()
		}
		return ed.tx.AgentImageEditorDone()
	})
	btn := ui.ButtonBase().Key("img-editor-done").Label(label).Disabled(live.Of(ed.cannotTurn)).
		Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(ed.p.Accent), s.Pressed(s.Opacity(0.85)), s.Disabled(s.Opacity(0.25)), look).
		OnClick(func() {
			kit.PlayTouchHapticSelection()
			ed.saveEditor()
		})
	kit.ApplyTouchPressScale(btn, 0.94, false)
	btn.Children(func() {
		kit.CheckIcon.StandardView(white)
		ui.Text(label).Style(s.FontSize(size), s.FontWeight(kit.WeightStrong), s.TextColor(white), s.SingleLine(true))
	})
}

// stage shows the picture as it is edited, and is what the tools work on.
func (ed editorView) stage() {
	st := ed.st
	stage := ui.Box().Key("img-editor-stage").Style(s.NoShrink(true), s.Dynamic(func() s.Attr {
		r := ed.room()
		return s.Of(s.Width(r.shownW+r.margin*2), s.Height(r.shownH+r.margin*2))
	}))
	stage.Children(func() {
		live.Show(func() bool { return st.Loading || st.workingBitmap == nil }, ed.noPicture, func() {
			ed.canvas()
			live.Show(func() bool { return st.TextEdit.EditingText && !ed.room().docked }, ed.textOnPicture)
		})
	})
}

// noPicture says that the picture is on its way, or why there is none.
func (ed editorView) noPicture() {
	failed := func() bool { return ed.st.errKind == "load" }
	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Radius(12), s.Background(s.RGBA(20, 21, 26, 0.72)), s.BorderWidth(0.5), s.BorderColor(editorLine)).Children(func() {
		ui.Text(live.Of(func() string {
			if failed() {
				return ed.tx.AgentImageEditorLoadFailed()
			}
			return ed.tx.AgentImageEditorLoading()
		})).Style(s.FontSize(kit.FontBody), s.TextColor(tint(failed, s.RGB(255, 110, 100), editorMuted)))
	})
}

func (ed editorView) canvas() {
	st := ed.st
	canvas := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), live.Style(func() s.Attr {
		switch st.Tool {
		case imageeditor.ToolText:
			return s.Cursor(s.CursorText)
		case imageeditor.ToolStep:
			return s.Cursor(s.CursorPointer)
		}
		return s.Cursor(s.CursorCrosshair)
	}))
	ui.WatchFunc(live.Of(func() imageeditor.ScenePaintSpec { return ed.scene(0, 0) }), func(_, _ imageeditor.ScenePaintSpec) { canvas.Repaint() }, func(_, _ imageeditor.ScenePaintSpec) bool { return false })
	canvas.Draw(func(pt *ui.Painter, box ui.Rect) {
		scene := ui.Untrack(func() imageeditor.ScenePaintSpec { return ed.scene(box.X, box.Y) })
		pt.Shadow(scene.ImgRect, 8, 0, 18, 48, 0, s.RGBA(0, 0, 0, 0.55))
		imageeditor.PaintScene(pt, scene)
		paintCropOverlay(pt, scene.ImgRect, st.Crop, st.Tool == imageeditor.ToolCrop, ed.touch)
		pt.Border(scene.ImgRect, s.RGBA(255, 255, 255, 0.14), 0.5, 0)
	})
	canvas.DragAxis().OnPointer(func(ev ui.PointerEvent) {
		if st.Saving {
			return
		}
		at := ed.penAt(ev)
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 0 {
				ed.press(at)
			}
		case ui.PointerMove:
			if st.dragging && !ed.drag(at) {
				// What is being drawn shows on the picture alone.
				canvas.Repaint()
				live.Quiet()
			}
		case ui.PointerRelease, ui.PointerCancel:
			if st.dragging {
				ed.release(at, ev.Kind == ui.PointerCancel)
			}
		}
	})
}

// scene is what the canvas shows, which stands at x and y.
func (ed editorView) scene(x, y float32) imageeditor.ScenePaintSpec {
	st, r := ed.st, ed.room()
	edit := &st.TextEdit
	scene := imageeditor.ScenePaintSpec{
		ImgRect: ui.Rect{X: x + r.margin, Y: y + r.margin, W: r.shownW, H: r.shownH},
		Bitmap:  st.workingBitmap, Mosaic: st.mosaicGrid, Annotations: st.Annotations, Active: st.activeAnn,
		SelectedTextIdx: edit.selectedTextIdx, ShowSelection: true,
	}
	if !edit.EditingText {
		return scene
	}
	scene.SelectedTextIdx = -1
	if st.activeAnn != nil {
		return scene
	}
	if i := edit.editingTextIdx; i >= 0 && i < len(st.Annotations) {
		scene.Annotations = slices.Delete(slices.Clone(st.Annotations), i, i+1)
	}
	switch {
	case edit.EditingTextKind == imageeditor.ToolCallout:
		scene.Active = &imageeditor.Annotation{Kind: imageeditor.ToolCallout, ColorIdx: st.ColorIdx, SizeIdx: st.SizeIdx, Start: edit.calloutTip, End: edit.textPos, Text: edit.textDraft}
	case r.docked && edit.EditingTextKind == imageeditor.ToolText:
		text := edit.textDraft
		if strings.TrimSpace(text) == "" {
			text = "…"
		}
		scene.Active = &imageeditor.Annotation{Kind: imageeditor.ToolText, ColorIdx: st.ColorIdx, SizeIdx: st.SizeIdx, Start: edit.textPos, Text: text, TextFillBg: st.TextFillBg}
	}
	return scene
}

// pen is where the pointer is, on the canvas and as a part of the picture.
type pen struct {
	x, y   float32
	part   [2]float32
	twice  bool
	img    ui.Rect
	shownW float32
	shownH float32
}

func (ed editorView) penAt(ev ui.PointerEvent) pen {
	r := ed.room()
	return pen{
		x: ev.X, y: ev.Y, twice: ev.Clicks >= 2,
		part: [2]float32{imageeditor.Clamp01((ev.X - r.margin) / max(1, r.shownW)), imageeditor.Clamp01((ev.Y - r.margin) / max(1, r.shownH))},
		img:  ui.Rect{X: r.margin, Y: r.margin, W: r.shownW, H: r.shownH}, shownW: r.shownW, shownH: r.shownH,
	}
}

// far is how far it is from from to to on screen.
func (at pen) far(from, to [2]float32) float64 {
	return math.Hypot(float64((to[0]-from[0])*at.shownW), float64((to[1]-from[1])*at.shownH))
}

// press starts what the tool in hand does.
func (ed editorView) press(at pen) {
	st := ed.st
	if st.TextEdit.EditingText {
		st.commitInlineText()
		return
	}
	draw := func(ann imageeditor.Annotation) {
		ann.Kind, ann.SizeIdx = st.Tool, st.SizeIdx
		st.TextEdit.selectedTextIdx = -1
		st.dragging, st.activeAnn = true, &ann
	}
	switch st.Tool {
	case imageeditor.ToolBrush:
		draw(imageeditor.Annotation{ColorIdx: st.ColorIdx, Points: [][2]float32{at.part}})
	case imageeditor.ToolMosaic:
		seen := make(map[imageeditor.Cell]struct{}, 16)
		var cells []imageeditor.Cell
		imageeditor.AddMosaicCellsForSegment(st.mosaicGrid, at.part, at.part, imageeditor.MosaicRadiusNorm(st.SizeIdx), seen, &cells)
		st.activeMosaicSet = seen
		draw(imageeditor.Annotation{Points: [][2]float32{at.part}, MosaicCells: cells})
	case imageeditor.ToolRect, imageeditor.ToolArrow:
		draw(imageeditor.Annotation{ColorIdx: st.ColorIdx, Start: at.part, End: at.part})
	case imageeditor.ToolStep:
		if hit := st.hitTestStepAnnotation(at.x, at.y, at.img, ed.touch); hit >= 0 {
			st.ColorIdx, st.SizeIdx = st.Annotations[hit].ColorIdx, st.Annotations[hit].SizeIdx
			st.grab(hit, 1, at.part, st.Annotations[hit].Start)
			return
		}
		st.pushUndo()
		st.Annotations = append(st.Annotations, imageeditor.Annotation{Kind: imageeditor.ToolStep, ColorIdx: st.ColorIdx, SizeIdx: st.SizeIdx, Start: at.part, StepNum: st.nextStepNumber()})
		st.grab(len(st.Annotations)-1, 1, at.part, at.part)
		st.TextEdit.textMoved = true
	case imageeditor.ToolCallout:
		if tip := st.hitTestCalloutTip(at.x, at.y, at.img, ed.touch); tip >= 0 {
			st.grab(tip, 2, at.part, st.Annotations[tip].Start)
			return
		}
		if hit := st.hitTestCalloutBubble(at.x, at.y, at.img, ed.touch); hit >= 0 {
			if at.twice {
				ed.editSelected(hit)
				return
			}
			st.ColorIdx, st.SizeIdx = st.Annotations[hit].ColorIdx, st.Annotations[hit].SizeIdx
			st.grab(hit, 1, at.part, st.Annotations[hit].End)
			return
		}
		draw(imageeditor.Annotation{ColorIdx: st.ColorIdx, Start: at.part, End: at.part})
	case imageeditor.ToolText:
		if hit := st.hitTestTextAnnotation(at.x, at.y, at.img, ed.touch); hit >= 0 {
			if at.twice {
				ed.editSelected(hit)
				return
			}
			st.grab(hit, 1, at.part, st.Annotations[hit].Start)
			return
		}
		st.typeAt(imageeditor.ToolText, at.part)
	case imageeditor.ToolCrop:
		st.TextEdit.selectedTextIdx = -1
		crop := ui.Rect{X: at.img.X + st.Crop.X*at.img.W, Y: at.img.Y + st.Crop.Y*at.img.H, W: st.Crop.W * at.img.W, H: st.Crop.H * at.img.H}
		if h := hitTestCropHandle(at.x, at.y, crop, ed.touch); h != imageeditor.CropHandleNone {
			st.dragging, st.cropHandle, st.cropDragStart, st.cropBeforeDrag = true, h, at.part, st.Crop
		}
	}
}

// grab chooses an annotation, for the pointer to move: part 1 is its body, and 2
// the tip of a callout.
func (st *EditorState) grab(idx, part int, from, was [2]float32) {
	edit := &st.TextEdit
	edit.selectedTextIdx = idx
	st.dragging, edit.draggingText, edit.dragAnnPart = true, true, part
	edit.textDragStart, edit.textOrigPos, edit.textMoved = from, was, false
}

// typeAt starts a text, or that of a callout, at a place of the picture.
func (st *EditorState) typeAt(kind imageeditor.Tool, at [2]float32) {
	edit := &st.TextEdit
	edit.selectedTextIdx, edit.editingTextIdx = -1, -1
	edit.EditingText, edit.EditingTextKind, edit.textPos, edit.textDraft = true, kind, at, ""
}

// drag goes on with it, and reports whether more than the picture shows it.
func (ed editorView) drag(at pen) bool {
	st, edit := ed.st, &ed.st.TextEdit
	switch {
	case edit.draggingText:
		i := edit.selectedTextIdx
		if i < 0 || i >= len(st.Annotations) || !imageeditor.IsSelectableAnnotationKind(st.Annotations[i].Kind) || at.far(edit.textDragStart, at.part) < 1.5 {
			return false
		}
		first := !edit.textMoved
		if first {
			st.pushUndo()
			edit.textMoved = true
		}
		to := [2]float32{
			imageeditor.Clamp01(edit.textOrigPos[0] + at.part[0] - edit.textDragStart[0]),
			imageeditor.Clamp01(edit.textOrigPos[1] + at.part[1] - edit.textDragStart[1]),
		}
		if st.Annotations[i].Kind == imageeditor.ToolCallout && edit.dragAnnPart == 1 {
			st.Annotations[i].End = to
		} else {
			st.Annotations[i].Start = to
		}
		return first
	case st.Tool == imageeditor.ToolCrop && st.cropHandle != imageeditor.CropHandleNone:
		r := ed.room()
		st.Crop = updateCropFromDrag(st.cropBeforeDrag, st.cropHandle, st.cropDragStart, at.part, float32(r.ownW), float32(r.ownH), st.cropAspect)
		return true
	case st.activeAnn != nil:
		st.draw(at)
	}
	return false
}

// draw takes what is being drawn on to where the pointer is.
func (st *EditorState) draw(at pen) {
	ann := st.activeAnn
	switch ann.Kind {
	case imageeditor.ToolBrush, imageeditor.ToolMosaic:
		if len(ann.Points) == 0 || at.far(ann.Points[len(ann.Points)-1], at.part) < 1.2 {
			return
		}
		last := ann.Points[len(ann.Points)-1]
		ann.Points = append(ann.Points, at.part)
		if ann.Kind == imageeditor.ToolMosaic {
			imageeditor.AddMosaicCellsForSegment(st.mosaicGrid, last, at.part, imageeditor.MosaicRadiusNorm(ann.SizeIdx), st.activeMosaicSet, &ann.MosaicCells)
		}
	default:
		ann.End = at.part
	}
}

// release ends it. canceled says that the system took the pointer away.
func (ed editorView) release(at pen, canceled bool) {
	st, edit := ed.st, &ed.st.TextEdit
	st.dragging = false
	switch {
	case edit.draggingText:
		edit.draggingText, edit.dragAnnPart, edit.textMoved = false, 0, false
	case st.Tool == imageeditor.ToolCrop && st.cropHandle != imageeditor.CropHandleNone:
		st.cropHandle = imageeditor.CropHandleNone
		cropped := st.Crop
		st.Crop = st.cropBeforeDrag
		if !canceled && cropped != st.Crop {
			st.pushUndo()
			st.Crop = cropped
		}
	case st.activeAnn != nil:
		if !canceled {
			st.draw(at)
		}
		ann := *st.activeAnn
		st.activeAnn, st.activeMosaicSet = nil, nil
		if canceled {
			return
		}
		switch ann.Kind {
		case imageeditor.ToolCallout:
			if at.far(ann.Start, ann.End) < 14 {
				ann.End = defaultCalloutBubblePos(ann.Start)
			}
			st.typeAt(imageeditor.ToolCallout, ann.End)
			edit.calloutTip = ann.Start
			return
		case imageeditor.ToolRect, imageeditor.ToolArrow:
			if at.far(ann.Start, ann.End) < 4 {
				return
			}
		}
		st.pushUndo()
		st.Annotations = append(st.Annotations, ann)
	}
}

// textOnPicture is the field of the text being typed, where the text will stand.
func (ed editorView) textOnPicture() {
	st, tx := ed.st, ed.tx
	const height = float32(36)
	ui.Row().Key("img-editor-inline-text-wrap").Style(s.Position(s.Absolute), s.Height(height), s.Padding(0, 6, 0, 10), s.Radius(9), s.Gap(6), s.Align(s.Center),
		s.Background(s.RGBA(18, 19, 24, 0.94)), s.BorderWidth(1.25), s.BorderColor(live.Of(func() s.Color { return imageeditor.ColorAt(st.ColorIdx) })),
		s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.45)}), live.Style(func() s.Attr {
			r := ed.room()
			stageW, stageH := r.shownW+r.margin*2, r.shownH+r.margin*2
			width := min(max(float32(180), r.shownW*0.52), max(float32(180), stageW-16))
			return s.Of(s.Width(width),
				s.Left(max(4, min(stageW-width-4, r.margin+st.TextEdit.textPos[0]*r.shownW-width*0.5))),
				s.Top(max(4, min(stageH-height-4, r.margin+st.TextEdit.textPos[1]*r.shownH-height*0.5))))
		})).Children(func() {
		ed.typedText(kit.FontBody)
		ui.ButtonBase().Key("img-editor-inline-text-ok").Label(tx.AgentImageEditorTextConfirm()).Tooltip(tx.AgentImageEditorTextConfirm()).
			Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(ed.p.Accent)).
			OnClick(st.commitInlineText).
			Children(func() { kit.CheckIcon.StandardView(s.RGB(255, 255, 255)) })
	})
}
