package media

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/imageeditor"
	"kong/internal/ui/kit"
)

func (ctr *Controller) renderEditorHeaderBar(c *ui.Context, ec *editorFrameCtx) {
	tx, p, st := ec.tx, ec.p, ec.st
	doneLbl := tx.AgentImageEditorDone()
	if st.Saving {
		doneLbl = tx.AgentImageEditorSaving()
	}
	doneEnabled := !st.Loading && !st.Saving && st.WorkingRGBA != nil

	if ec.isPhone {
		ui.Row(c.Key("img-editor-head")).FillWidth().Height(ec.topBarH).Padding(0, 10).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Shrink(0).Children(func() {
			cancelBtn := ui.ButtonBase(c.Key("img-editor-cancel")).
				Height(36).Padding(0, 12).Radius(10).Center().Shrink(0).
				Background(ec.pillBg).Border(0.5, ec.pillBorder).
				Label(tx.AgentImageEditorCancel()).Disabled(st.Saving).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				ctr.CloseEditor()
			})
			if cancelBtn.Pressed() {
				cancelBtn.Background(ui.RGBA(255, 255, 255, 0.18))
			}
			kit.ApplyTouchPressScale(c, cancelBtn, 0.94, c.Preferences().ReduceMotion)
			cancelBtn.Children(func() {
				ui.Text(c, tx.AgentImageEditorCancel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(ec.white).SingleLine()
			})

			histBtnSz := float32(34)
			if ec.winW < 360 {
				histBtnSz = 30
			}
			ui.Row(c.Key("img-editor-top-history")).Padding(2, 4).Radius(11).Gap(2).AlignItems(ui.Center).Shrink(0).
				Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
				ctr.renderHistoryButtons(c, ec, histBtnSz)
			})

			doneBtn := ui.ButtonBase(c.Key("img-editor-done")).
				Height(36).Padding(0, 13).Radius(10).Gap(4).Center().Shrink(0).
				Background(p.Accent).Label(doneLbl).Disabled(!doneEnabled).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				ctr.saveEditor()
			})
			if !doneEnabled {
				doneBtn.Opacity(0.5)
			} else if doneBtn.Pressed() {
				doneBtn.Opacity(0.85)
			}
			kit.ApplyTouchPressScale(c, doneBtn, 0.94, c.Preferences().ReduceMotion)
			doneBtn.Children(func() {
				kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255))
				ui.Text(c, doneLbl).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(ui.RGB(255, 255, 255)).SingleLine()
			})
		})
		return
	}

	ui.Row(c.Key("img-editor-head")).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Shrink(1).Padding(5, 10).Radius(10).
			Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
			ui.Text(c, st.label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ec.white).
				MaxWidth(max(float32(90), ec.panelW-280)).SingleLine().Ellipsis("…")
			if ec.iw > 0 && ec.ih > 0 {
				cropPx := st.Crop.PixelBounds(ec.iw, ec.ih)
				ui.Text(c, tx.AgentImagePreviewSize(strconv.Itoa(cropPx.Dx()), strconv.Itoa(cropPx.Dy()))).
					FontSize(kit.FontCaption).TextColor(ec.whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			cancelBtn := ui.ButtonBase(c.Key("img-editor-cancel")).
				Height(ec.btnSize).Padding(0, 12).Radius(9).Center().Shrink(0).
				Background(ec.pillBg).Border(0.5, ec.pillBorder).
				Label(tx.AgentImageEditorCancel()).Disabled(st.Saving).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				ctr.CloseEditor()
			})
			if cancelBtn.Pressed() {
				cancelBtn.Background(ui.RGBA(255, 255, 255, 0.16))
			} else if kit.TouchHover(c, cancelBtn) {
				cancelBtn.Background(ui.RGBA(255, 255, 255, 0.10))
			}
			cancelBtn.Children(func() {
				ui.Text(c, tx.AgentImageEditorCancel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ec.white).SingleLine()
			})

			doneBtn := ui.ButtonBase(c.Key("img-editor-done")).
				Height(ec.btnSize).Padding(0, 14).Radius(9).Gap(5).Center().Shrink(0).
				Background(p.Accent).Label(doneLbl).Disabled(!doneEnabled).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				ctr.saveEditor()
			})
			if !doneEnabled {
				doneBtn.Opacity(0.5)
			} else if doneBtn.Pressed() {
				doneBtn.Opacity(0.85)
			}
			kit.ApplyTouchPressScale(c, doneBtn, 0.95, c.Preferences().ReduceMotion)
			doneBtn.Children(func() {
				kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255))
				ui.Text(c, doneLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ui.RGB(255, 255, 255)).SingleLine()
			})
		})
	})
}

func (ctr *Controller) handleSelectOrCropDown(c *ui.Context, ec *editorFrameCtx, ev ui.InputEvent, imgLocalRect ui.Rect, pt [2]float32) bool {
	st := ec.st
	switch st.Tool {
	case imageeditor.ToolStep:
		if hit := st.hitTestStepAnnotation(ev.X, ev.Y, imgLocalRect, ec.isTouch); hit >= 0 {
			st.TextEdit.selectedTextIdx = hit
			st.ColorIdx = st.Annotations[hit].ColorIdx
			st.SizeIdx = st.Annotations[hit].SizeIdx
			st.dragging, st.TextEdit.draggingText, st.TextEdit.dragAnnPart = true, true, 1
			st.TextEdit.textDragStart, st.TextEdit.textOrigPos, st.TextEdit.textMoved = pt, st.Annotations[hit].Start, false
			ctr.invalidateAll()
			return true
		}
		st.pushUndo()
		st.Annotations = append(st.Annotations, imageeditor.Annotation{
			Kind: imageeditor.ToolStep, ColorIdx: st.ColorIdx, SizeIdx: st.SizeIdx,
			Start: pt, StepNum: st.nextStepNumber(),
		})
		st.TextEdit.selectedTextIdx = len(st.Annotations) - 1
		st.dragging, st.TextEdit.draggingText, st.TextEdit.dragAnnPart = true, true, 1
		st.TextEdit.textDragStart, st.TextEdit.textOrigPos, st.TextEdit.textMoved = pt, pt, true
		ctr.invalidateAll()
		return true

	case imageeditor.ToolCallout:
		if tipHit := st.hitTestCalloutTip(ev.X, ev.Y, imgLocalRect, ec.isTouch); tipHit >= 0 {
			st.TextEdit.selectedTextIdx = tipHit
			st.dragging, st.TextEdit.draggingText, st.TextEdit.dragAnnPart = true, true, 2
			st.TextEdit.textDragStart, st.TextEdit.textOrigPos, st.TextEdit.textMoved = pt, st.Annotations[tipHit].Start, false
			ctr.invalidateAll()
			return true
		}
		if hit := st.hitTestCalloutBubble(c, ev.X, ev.Y, imgLocalRect, ec.isTouch); hit >= 0 {
			if ev.Clicks >= 2 {
				ctr.beginEditSelectedAnnotation(ec, hit)
				return true
			}
			st.TextEdit.selectedTextIdx = hit
			st.ColorIdx, st.SizeIdx = st.Annotations[hit].ColorIdx, st.Annotations[hit].SizeIdx
			st.dragging, st.TextEdit.draggingText, st.TextEdit.dragAnnPart = true, true, 1
			st.TextEdit.textDragStart, st.TextEdit.textOrigPos, st.TextEdit.textMoved = pt, st.Annotations[hit].End, false
			ctr.invalidateAll()
			return true
		}
		st.TextEdit.selectedTextIdx = -1
		st.dragging = true
		st.activeAnn = &imageeditor.Annotation{Kind: imageeditor.ToolCallout, ColorIdx: st.ColorIdx, SizeIdx: st.SizeIdx, Start: pt, End: pt}
		ctr.invalidateAll()
		return true

	case imageeditor.ToolText:
		if hit := st.hitTestTextAnnotation(c, ev.X, ev.Y, imgLocalRect, ec.isTouch); hit >= 0 {
			if ev.Clicks >= 2 {
				ctr.beginEditSelectedAnnotation(ec, hit)
				return true
			}
			st.TextEdit.selectedTextIdx = hit
			st.dragging, st.TextEdit.draggingText, st.TextEdit.dragAnnPart = true, true, 1
			st.TextEdit.textDragStart, st.TextEdit.textOrigPos, st.TextEdit.textMoved = pt, st.Annotations[hit].Start, false
			ctr.invalidateAll()
			return true
		}
		st.TextEdit.selectedTextIdx = -1
		st.TextEdit.EditingText, st.TextEdit.editingTextIdx, st.TextEdit.EditingTextKind = true, -1, imageeditor.ToolText
		st.TextEdit.textPos, st.TextEdit.textDraft, st.TextEdit.textWantFocus = pt, "", true
		ctr.invalidateAll()
		return true

	case imageeditor.ToolCrop:
		st.TextEdit.selectedTextIdx = -1
		cr := ui.Rect{
			X: imgLocalRect.X + st.Crop.X*imgLocalRect.W,
			Y: imgLocalRect.Y + st.Crop.Y*imgLocalRect.H,
			W: st.Crop.W * imgLocalRect.W,
			H: st.Crop.H * imgLocalRect.H,
		}
		h := hitTestCropHandle(ev.X, ev.Y, cr, ec.isTouch)
		if h == imageeditor.CropHandleNone {
			return false
		}
		st.dragging, st.cropHandle, st.cropDragStart, st.cropBeforeDrag = true, h, pt, st.Crop
		ctr.invalidateAll()
		return true
	}
	return false
}

func (ctr *Controller) handlePointerDown(c *ui.Context, ec *editorFrameCtx, ev ui.InputEvent, imgLocalRect ui.Rect, toNorm func(float32, float32) [2]float32) bool {
	st := ec.st
	if ev.Button != 0 {
		return false
	}
	if st.TextEdit.EditingText {
		st.commitInlineText()
		ctr.invalidateAll()
		return true
	}
	pt := toNorm(ev.X, ev.Y)
	switch st.Tool {
	case imageeditor.ToolBrush:
		st.TextEdit.selectedTextIdx = -1
		st.dragging = true
		st.activeAnn = &imageeditor.Annotation{Kind: imageeditor.ToolBrush, ColorIdx: st.ColorIdx, SizeIdx: st.SizeIdx, Points: [][2]float32{pt}}
		ctr.invalidateAll()
		return true
	case imageeditor.ToolMosaic:
		st.TextEdit.selectedTextIdx = -1
		st.dragging = true
		seen := make(map[imageeditor.Cell]struct{}, 16)
		var cells []imageeditor.Cell
		imageeditor.AddMosaicCellsForSegment(st.mosaicGrid, pt, pt, imageeditor.MosaicRadiusNorm(st.SizeIdx), seen, &cells)
		st.activeMosaicSet = seen
		st.activeAnn = &imageeditor.Annotation{Kind: imageeditor.ToolMosaic, SizeIdx: st.SizeIdx, Points: [][2]float32{pt}, MosaicCells: cells}
		ctr.invalidateAll()
		return true
	case imageeditor.ToolRect, imageeditor.ToolArrow:
		st.TextEdit.selectedTextIdx = -1
		st.dragging = true
		st.activeAnn = &imageeditor.Annotation{Kind: st.Tool, ColorIdx: st.ColorIdx, SizeIdx: st.SizeIdx, Start: pt, End: pt}
		ctr.invalidateAll()
		return true
	default:
		return ctr.handleSelectOrCropDown(c, ec, ev, imgLocalRect, pt)
	}
}

func (ctr *Controller) handlePointerMoveUp(ec *editorFrameCtx, ev ui.InputEvent, toNorm func(float32, float32) [2]float32) bool {
	st, dispW, dispH := ec.st, ec.dispW, ec.dispH
	switch ev.Kind {
	case ui.InputPointerMove:
		if !st.dragging {
			return false
		}
		pt := toNorm(ev.X, ev.Y)
		if st.TextEdit.draggingText {
			idx := st.TextEdit.selectedTextIdx
			if idx >= 0 && idx < len(st.Annotations) && imageeditor.IsSelectableAnnotationKind(st.Annotations[idx].Kind) {
				dx, dy := pt[0]-st.TextEdit.textDragStart[0], pt[1]-st.TextEdit.textDragStart[1]
				if math.Hypot(float64(dx*dispW), float64(dy*dispH)) >= 1.5 {
					if !st.TextEdit.textMoved {
						st.pushUndo()
						st.TextEdit.textMoved = true
					}
					nextPt := [2]float32{imageeditor.Clamp01(st.TextEdit.textOrigPos[0] + dx), imageeditor.Clamp01(st.TextEdit.textOrigPos[1] + dy)}
					if st.Annotations[idx].Kind == imageeditor.ToolCallout && st.TextEdit.dragAnnPart == 1 {
						st.Annotations[idx].End = nextPt
					} else {
						st.Annotations[idx].Start = nextPt
					}
					ctr.invalidateAll()
				}
			}
			return true
		}
		if st.Tool == imageeditor.ToolCrop && st.cropHandle != imageeditor.CropHandleNone {
			st.Crop = updateCropFromDrag(st.cropBeforeDrag, st.cropHandle, st.cropDragStart, pt, float32(ec.iw), float32(ec.ih), st.cropAspect)
			ctr.invalidateAll()
			return true
		}
		if st.activeAnn != nil {
			switch st.activeAnn.Kind {
			case imageeditor.ToolBrush:
				last := st.activeAnn.Points[len(st.activeAnn.Points)-1]
				if math.Hypot(float64((pt[0]-last[0])*dispW), float64((pt[1]-last[1])*dispH)) >= 1.2 {
					st.activeAnn.Points = append(st.activeAnn.Points, pt)
					ctr.invalidateAll()
				}
			case imageeditor.ToolMosaic:
				last := st.activeAnn.Points[len(st.activeAnn.Points)-1]
				if math.Hypot(float64((pt[0]-last[0])*dispW), float64((pt[1]-last[1])*dispH)) >= 1.2 {
					st.activeAnn.Points = append(st.activeAnn.Points, pt)
					imageeditor.AddMosaicCellsForSegment(st.mosaicGrid, last, pt, imageeditor.MosaicRadiusNorm(st.activeAnn.SizeIdx), st.activeMosaicSet, &st.activeAnn.MosaicCells)
					ctr.invalidateAll()
				}
			case imageeditor.ToolRect, imageeditor.ToolArrow, imageeditor.ToolCallout:
				st.activeAnn.End = pt
				ctr.invalidateAll()
			}
			return true
		}

	case ui.InputPointerUp:
		if !st.dragging {
			return false
		}
		st.dragging = false
		if st.TextEdit.draggingText {
			st.TextEdit.draggingText, st.TextEdit.dragAnnPart, st.TextEdit.textMoved = false, 0, false
			ctr.invalidateAll()
			return true
		}
		if st.Tool == imageeditor.ToolCrop && st.cropHandle != imageeditor.CropHandleNone {
			before := st.cropBeforeDrag
			st.cropHandle = imageeditor.CropHandleNone
			if ev.Canceled {
				st.Crop = before
			} else if st.Crop != before {
				curCrop := st.Crop
				st.Crop = before
				st.pushUndo()
				st.Crop = curCrop
			}
			ctr.invalidateAll()
			return true
		}
		if st.activeAnn != nil {
			ann, seenMosaic := *st.activeAnn, st.activeMosaicSet
			st.activeAnn, st.activeMosaicSet = nil, nil
			if !ev.Canceled {
				endPt := toNorm(ev.X, ev.Y)
				if ann.Kind == imageeditor.ToolCallout {
					ann.End = endPt
					if math.Hypot(float64((ann.End[0]-ann.Start[0])*dispW), float64((ann.End[1]-ann.Start[1])*dispH)) < 14 {
						ann.End = defaultCalloutBubblePos(ann.Start)
					}
					st.TextEdit.EditingText, st.TextEdit.editingTextIdx, st.TextEdit.EditingTextKind = true, -1, imageeditor.ToolCallout
					st.TextEdit.calloutTip, st.TextEdit.textPos, st.TextEdit.textDraft, st.TextEdit.textWantFocus = ann.Start, ann.End, "", true
					ctr.invalidateAll()
					return true
				}
				switch ann.Kind {
				case imageeditor.ToolBrush:
					if len(ann.Points) > 0 {
						last := ann.Points[len(ann.Points)-1]
						if math.Hypot(float64((endPt[0]-last[0])*dispW), float64((endPt[1]-last[1])*dispH)) >= 1.2 {
							ann.Points = append(ann.Points, endPt)
						}
					}
				case imageeditor.ToolMosaic:
					if len(ann.Points) > 0 {
						last := ann.Points[len(ann.Points)-1]
						if math.Hypot(float64((endPt[0]-last[0])*dispW), float64((endPt[1]-last[1])*dispH)) >= 1.2 {
							ann.Points = append(ann.Points, endPt)
							if seenMosaic == nil {
								seenMosaic = make(map[imageeditor.Cell]struct{}, len(ann.MosaicCells)+8)
							}
							imageeditor.AddMosaicCellsForSegment(st.mosaicGrid, last, endPt, imageeditor.MosaicRadiusNorm(ann.SizeIdx), seenMosaic, &ann.MosaicCells)
						}
					}
				case imageeditor.ToolRect, imageeditor.ToolArrow:
					ann.End = endPt
				}
				commit := true
				if (ann.Kind == imageeditor.ToolRect || ann.Kind == imageeditor.ToolArrow) &&
					math.Hypot(float64((ann.End[0]-ann.Start[0])*dispW), float64((ann.End[1]-ann.Start[1])*dispH)) < 4 {
					commit = false
				}
				if commit {
					st.pushUndo()
					st.Annotations = append(st.Annotations, ann)
				}
			}
			ctr.invalidateAll()
			return true
		}
	}
	return false
}

func (ctr *Controller) renderInlineTextOverlay(c *ui.Context, ec *editorFrameCtx, stage ui.Element, stageW, stageH float32) {
	tx, p, st := ec.tx, ec.p, ec.st
	stage.Children(func() {
		boxW := min(max(float32(180), ec.dispW*0.52), max(float32(180), stageW-16))
		boxH := float32(36)
		txX := max(4, min(stageW-boxW-4, ec.stagePad+st.TextEdit.textPos[0]*ec.dispW-boxW*0.5))
		txY := max(4, min(stageH-boxH-4, ec.stagePad+st.TextEdit.textPos[1]*ec.dispH-boxH*0.5))

		row := ui.Row(c.Key("img-editor-inline-text-wrap")).
			Absolute().Left(txX).Top(txY).Width(boxW).Height(boxH).
			Padding(0, 6, 0, 10).Radius(9).Gap(6).AlignItems(ui.Center).
			Background(ui.RGBA(18, 19, 24, 0.94)).
			Border(1.25, imageeditor.ColorAt(st.ColorIdx)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.45))

		row.Children(func() {
			placeholder := tx.AgentImageEditorTextPlaceholder()
			if st.TextEdit.EditingTextKind == imageeditor.ToolCallout {
				placeholder = tx.AgentImageEditorCalloutPlaceholder()
			}
			in := ui.TextInputBase(c.Key("img-editor-inline-text-in"), &st.TextEdit.textDraft).
				Bind(&st.TextEdit.textInputHandle).
				Grow(1).MinWidth(0).FontSize(kit.FontBody).
				TextColor(ec.white).CaretColor(imageeditor.ColorAt(st.ColorIdx)).
				Placeholder(placeholder).PlaceholderColor(ec.whiteMuted).Label(placeholder)
			if st.TextEdit.textWantFocus {
				st.TextEdit.textWantFocus = false
				st.TextEdit.textInputHandle.Focus(c)
			}
			in.OnSubmit(func() {
				st.commitInlineText()
				ctr.invalidateAll()
			})
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape {
					st.cancelInlineText()
					ctr.invalidateAll()
					return true
				}
				return false
			})
			confirmBtn := ui.ButtonBase(c.Key("img-editor-inline-text-ok")).
				Size(24, 24).Radius(6).Center().Shrink(0).
				Background(p.Accent).Label(tx.AgentImageEditorTextConfirm()).Tooltip(tx.AgentImageEditorTextConfirm()).
				OnClick(func() {
					st.commitInlineText()
					ctr.invalidateAll()
				})
			confirmBtn.Children(func() { kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255)) })
		})
	})
}

func (ctr *Controller) renderEditorStage(c *ui.Context, ec *editorFrameCtx) {
	tx, st := ec.tx, ec.st
	stageW, stageH := ec.dispW+ec.stagePad*2, ec.dispH+ec.stagePad*2
	stage := ui.Box(c.Key("img-editor-stage")).Size(stageW, stageH).Shrink(0)
	if st.Loading || st.workingBitmap == nil {
		stage.Center().Radius(12).Background(ui.RGBA(20, 21, 26, 0.72)).Border(0.5, ec.pillBorder).Children(func() {
			msg, col := tx.AgentImageEditorLoading(), ec.whiteMuted
			if st.errKind == "load" {
				msg, col = tx.AgentImageEditorLoadFailed(), ui.RGB(255, 110, 100)
			}
			ui.Text(c, msg).FontSize(kit.FontBody).TextColor(col)
		})
		return
	}

	imgLocalRect := ui.Rect{X: ec.stagePad, Y: ec.stagePad, W: ec.dispW, H: ec.dispH}
	switch st.Tool {
	case imageeditor.ToolText:
		stage.Cursor(ui.CursorText)
	case imageeditor.ToolStep:
		stage.Cursor(ui.CursorPointer)
	default:
		stage.Cursor(ui.CursorCrosshair)
	}

	bmp, mosaic, anns, activeAnn := st.workingBitmap, st.mosaicGrid, st.Annotations, st.activeAnn
	if activeAnn == nil && st.TextEdit.EditingText {
		if st.TextEdit.editingTextIdx >= 0 && st.TextEdit.editingTextIdx < len(anns) {
			filtered := make([]imageeditor.Annotation, 0, len(anns)-1)
			filtered = append(filtered, anns[:st.TextEdit.editingTextIdx]...)
			filtered = append(filtered, anns[st.TextEdit.editingTextIdx+1:]...)
			anns = filtered
		}
		if st.TextEdit.EditingTextKind == imageeditor.ToolCallout {
			ghost := imageeditor.Annotation{Kind: imageeditor.ToolCallout, ColorIdx: st.ColorIdx, SizeIdx: st.SizeIdx, Start: st.TextEdit.calloutTip, End: st.TextEdit.textPos, Text: st.TextEdit.textDraft}
			activeAnn = &ghost
		} else if ec.dockedTextInput && st.TextEdit.EditingTextKind == imageeditor.ToolText {
			liveText := st.TextEdit.textDraft
			if strings.TrimSpace(liveText) == "" {
				liveText = "…"
			}
			ghost := imageeditor.Annotation{Kind: imageeditor.ToolText, ColorIdx: st.ColorIdx, SizeIdx: st.SizeIdx, Start: st.TextEdit.textPos, Text: liveText, TextFillBg: st.TextFillBg}
			activeAnn = &ghost
		}
	}
	selTextIdx := st.TextEdit.selectedTextIdx
	if st.TextEdit.EditingText {
		selTextIdx = -1
	}
	crop, isCropTool, touchPaint := st.Crop, st.Tool == imageeditor.ToolCrop, ec.isTouch
	stagePad, dispW, dispH := ec.stagePad, ec.dispW, ec.dispH

	stage.Draw(func(pt *ui.Painter, r ui.Rect) {
		imgRect := ui.Rect{X: r.X + stagePad, Y: r.Y + stagePad, W: dispW, H: dispH}
		pt.Shadow(imgRect, 8, 0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.55))
		imageeditor.PaintScene(pt, imageeditor.ScenePaintSpec{
			ImgRect: imgRect, Bitmap: bmp, Mosaic: mosaic, Annotations: anns, Active: activeAnn, SelectedTextIdx: selTextIdx, ShowSelection: true,
		})
		paintCropOverlay(pt, imgRect, crop, isCropTool, touchPaint)
		pt.Stroke(imgRect, ui.RGBA(255, 255, 255, 0.14), 0, 0.5)
	})
	_, _, _ = stage.PressedPointer()

	stage.HandleInput(func(ev ui.InputEvent) bool {
		if st.Saving {
			return false
		}
		toNorm := func(px, py float32) [2]float32 {
			return [2]float32{
				imageeditor.Clamp01((px - stagePad) / max(1, dispW)),
				imageeditor.Clamp01((py - stagePad) / max(1, dispH)),
			}
		}
		if ev.Kind == ui.InputPointerDown {
			return ctr.handlePointerDown(c, ec, ev, imgLocalRect, toNorm)
		}
		return ctr.handlePointerMoveUp(ec, ev, toNorm)
	})

	if st.TextEdit.EditingText && !ec.dockedTextInput {
		ctr.renderInlineTextOverlay(c, ec, stage, stageW, stageH)
	}
}
