package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/imageeditor"
	"kong/internal/ui/kit"
	"math"
	"strconv"
	"strings"
)

func (a *app) renderImageEditorHeaderBar(c *ui.Context, ec *imageEditorFrameCtx) {
	tx, p, st := ec.tx, ec.p, ec.st
	doneLbl := tx.AgentImageEditorDone()
	if st.saving {
		doneLbl = tx.AgentImageEditorSaving()
	}
	doneEnabled := !st.loading && !st.saving && st.workingRGBA != nil

	if ec.isPhone {
		ui.Row(c.Key("img-editor-head")).FillWidth().Height(ec.topBarH).Padding(0, 10).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Shrink(0).Children(func() {
			cancelBtn := ui.ButtonBase(c.Key("img-editor-cancel")).
				Height(36).Padding(0, 12).Radius(10).Center().Shrink(0).
				Background(ec.pillBg).Border(0.5, ec.pillBorder).
				Label(tx.AgentImageEditorCancel()).Disabled(st.saving).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				a.closeImageEditor()
			})
			if cancelBtn.Pressed() {
				cancelBtn.Background(ui.RGBA(255, 255, 255, 0.18))
			}
			kit.ApplyTouchPressScale(c, cancelBtn, 0.94, c.Preferences().ReduceMotion)
			cancelBtn.Children(func() {
				ui.Text(c, tx.AgentImageEditorCancel()).FontSize(13).FontWeight(500).TextColor(ec.white).SingleLine()
			})

			histBtnSz := float32(34)
			if ec.winW < 360 {
				histBtnSz = 30
			}
			ui.Row(c.Key("img-editor-top-history")).Padding(2, 4).Radius(11).Gap(2).AlignItems(ui.Center).Shrink(0).
				Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
				a.renderImageEditorHistoryButtons(c, ec, histBtnSz)
			})

			doneBtn := ui.ButtonBase(c.Key("img-editor-done")).
				Height(36).Padding(0, 13).Radius(10).Gap(4).Center().Shrink(0).
				Background(p.Accent).Label(doneLbl).Disabled(!doneEnabled).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				a.saveImageEditor()
			})
			if !doneEnabled {
				doneBtn.Opacity(0.5)
			} else if doneBtn.Pressed() {
				doneBtn.Opacity(0.85)
			}
			kit.ApplyTouchPressScale(c, doneBtn, 0.94, c.Preferences().ReduceMotion)
			doneBtn.Children(func() {
				kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255))
				ui.Text(c, doneLbl).FontSize(13).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
			})
		})
		return
	}

	ui.Row(c.Key("img-editor-head")).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Shrink(1).Padding(5, 10).Radius(10).
			Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
			ui.Text(c, st.label).FontSize(12).FontWeight(500).TextColor(ec.white).
				MaxWidth(max(float32(90), ec.panelW-280)).SingleLine().Ellipsis("…")
			if ec.iw > 0 && ec.ih > 0 {
				cropPx := st.crop.PixelBounds(ec.iw, ec.ih)
				ui.Text(c, tx.AgentImagePreviewSize(strconv.Itoa(cropPx.Dx()), strconv.Itoa(cropPx.Dy()))).
					FontSize(11).TextColor(ec.whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			cancelBtn := ui.ButtonBase(c.Key("img-editor-cancel")).
				Height(ec.btnSize).Padding(0, 12).Radius(9).Center().Shrink(0).
				Background(ec.pillBg).Border(0.5, ec.pillBorder).
				Label(tx.AgentImageEditorCancel()).Disabled(st.saving).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				a.closeImageEditor()
			})
			if cancelBtn.Pressed() {
				cancelBtn.Background(ui.RGBA(255, 255, 255, 0.16))
			} else if kit.TouchHover(c, cancelBtn) {
				cancelBtn.Background(ui.RGBA(255, 255, 255, 0.10))
			}
			cancelBtn.Children(func() {
				ui.Text(c, tx.AgentImageEditorCancel()).FontSize(12).FontWeight(500).TextColor(ec.white).SingleLine()
			})

			doneBtn := ui.ButtonBase(c.Key("img-editor-done")).
				Height(ec.btnSize).Padding(0, 14).Radius(9).Gap(5).Center().Shrink(0).
				Background(p.Accent).Label(doneLbl).Disabled(!doneEnabled).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				a.saveImageEditor()
			})
			if !doneEnabled {
				doneBtn.Opacity(0.5)
			} else if doneBtn.Pressed() {
				doneBtn.Opacity(0.85)
			}
			kit.ApplyTouchPressScale(c, doneBtn, 0.95, c.Preferences().ReduceMotion)
			doneBtn.Children(func() {
				kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255))
				ui.Text(c, doneLbl).FontSize(12).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
			})
		})
	})
}

func (a *app) handleImageEditorSelectOrCropDown(c *ui.Context, ec *imageEditorFrameCtx, ev ui.InputEvent, imgLocalRect ui.Rect, pt [2]float32) bool {
	st := ec.st
	switch st.tool {
	case imgToolStep:
		if hit := st.hitTestStepAnnotation(ev.X, ev.Y, imgLocalRect, ec.isTouch); hit >= 0 {
			st.textEdit.selectedTextIdx = hit
			st.colorIdx = st.annotations[hit].ColorIdx
			st.sizeIdx = st.annotations[hit].SizeIdx
			st.dragging, st.textEdit.draggingText, st.textEdit.dragAnnPart = true, true, 1
			st.textEdit.textDragStart, st.textEdit.textOrigPos, st.textEdit.textMoved = pt, st.annotations[hit].Start, false
			a.invalidateAllWindows()
			return true
		}
		st.pushUndo()
		st.annotations = append(st.annotations, imageEditorAnnotation{
			Kind: imgToolStep, ColorIdx: st.colorIdx, SizeIdx: st.sizeIdx,
			Start: pt, StepNum: st.nextStepNumber(),
		})
		st.textEdit.selectedTextIdx = len(st.annotations) - 1
		st.dragging, st.textEdit.draggingText, st.textEdit.dragAnnPart = true, true, 1
		st.textEdit.textDragStart, st.textEdit.textOrigPos, st.textEdit.textMoved = pt, pt, true
		a.invalidateAllWindows()
		return true

	case imgToolCallout:
		if tipHit := st.hitTestCalloutTip(ev.X, ev.Y, imgLocalRect, ec.isTouch); tipHit >= 0 {
			st.textEdit.selectedTextIdx = tipHit
			st.dragging, st.textEdit.draggingText, st.textEdit.dragAnnPart = true, true, 2
			st.textEdit.textDragStart, st.textEdit.textOrigPos, st.textEdit.textMoved = pt, st.annotations[tipHit].Start, false
			a.invalidateAllWindows()
			return true
		}
		if hit := st.hitTestCalloutBubble(c, ev.X, ev.Y, imgLocalRect, ec.isTouch); hit >= 0 {
			if ev.Clicks >= 2 {
				a.beginEditSelectedImageAnnotation(ec, hit)
				return true
			}
			st.textEdit.selectedTextIdx = hit
			st.colorIdx, st.sizeIdx = st.annotations[hit].ColorIdx, st.annotations[hit].SizeIdx
			st.dragging, st.textEdit.draggingText, st.textEdit.dragAnnPart = true, true, 1
			st.textEdit.textDragStart, st.textEdit.textOrigPos, st.textEdit.textMoved = pt, st.annotations[hit].End, false
			a.invalidateAllWindows()
			return true
		}
		st.textEdit.selectedTextIdx = -1
		st.dragging = true
		st.activeAnn = &imageEditorAnnotation{Kind: imgToolCallout, ColorIdx: st.colorIdx, SizeIdx: st.sizeIdx, Start: pt, End: pt}
		a.invalidateAllWindows()
		return true

	case imgToolText:
		if hit := st.hitTestTextAnnotation(c, ev.X, ev.Y, imgLocalRect, ec.isTouch); hit >= 0 {
			if ev.Clicks >= 2 {
				a.beginEditSelectedImageAnnotation(ec, hit)
				return true
			}
			st.textEdit.selectedTextIdx = hit
			st.dragging, st.textEdit.draggingText, st.textEdit.dragAnnPart = true, true, 1
			st.textEdit.textDragStart, st.textEdit.textOrigPos, st.textEdit.textMoved = pt, st.annotations[hit].Start, false
			a.invalidateAllWindows()
			return true
		}
		st.textEdit.selectedTextIdx = -1
		st.textEdit.editingText, st.textEdit.editingTextIdx, st.textEdit.editingTextKind = true, -1, imgToolText
		st.textEdit.textPos, st.textEdit.textDraft, st.textEdit.textWantFocus = pt, "", true
		a.invalidateAllWindows()
		return true

	case imgToolCrop:
		st.textEdit.selectedTextIdx = -1
		cr := ui.Rect{
			X: imgLocalRect.X + st.crop.X*imgLocalRect.W,
			Y: imgLocalRect.Y + st.crop.Y*imgLocalRect.H,
			W: st.crop.W * imgLocalRect.W,
			H: st.crop.H * imgLocalRect.H,
		}
		h := hitTestCropHandle(ev.X, ev.Y, cr, ec.isTouch)
		if h == imgCropHandleNone {
			return false
		}
		st.dragging, st.cropHandle, st.cropDragStart, st.cropBeforeDrag = true, h, pt, st.crop
		a.invalidateAllWindows()
		return true
	}
	return false
}

func (a *app) handleImageEditorPointerDown(c *ui.Context, ec *imageEditorFrameCtx, ev ui.InputEvent, imgLocalRect ui.Rect, toNorm func(float32, float32) [2]float32) bool {
	st := ec.st
	if ev.Button != 0 {
		return false
	}
	if st.textEdit.editingText {
		st.commitInlineText()
		a.invalidateAllWindows()
		return true
	}
	pt := toNorm(ev.X, ev.Y)
	switch st.tool {
	case imgToolBrush:
		st.textEdit.selectedTextIdx = -1
		st.dragging = true
		st.activeAnn = &imageEditorAnnotation{Kind: imgToolBrush, ColorIdx: st.colorIdx, SizeIdx: st.sizeIdx, Points: [][2]float32{pt}}
		a.invalidateAllWindows()
		return true
	case imgToolMosaic:
		st.textEdit.selectedTextIdx = -1
		st.dragging = true
		seen := make(map[imageEditorCell]struct{}, 16)
		var cells []imageEditorCell
		addMosaicCellsForSegment(st.mosaicGrid, pt, pt, imageEditorMosaicRadiusNorm(st.sizeIdx), seen, &cells)
		st.activeMosaicSet = seen
		st.activeAnn = &imageEditorAnnotation{Kind: imgToolMosaic, SizeIdx: st.sizeIdx, Points: [][2]float32{pt}, MosaicCells: cells}
		a.invalidateAllWindows()
		return true
	case imgToolRect, imgToolArrow:
		st.textEdit.selectedTextIdx = -1
		st.dragging = true
		st.activeAnn = &imageEditorAnnotation{Kind: st.tool, ColorIdx: st.colorIdx, SizeIdx: st.sizeIdx, Start: pt, End: pt}
		a.invalidateAllWindows()
		return true
	default:
		return a.handleImageEditorSelectOrCropDown(c, ec, ev, imgLocalRect, pt)
	}
}

func (a *app) handleImageEditorPointerMoveUp(ec *imageEditorFrameCtx, ev ui.InputEvent, toNorm func(float32, float32) [2]float32) bool {
	st, dispW, dispH := ec.st, ec.dispW, ec.dispH
	switch ev.Kind {
	case ui.InputPointerMove:
		if !st.dragging {
			return false
		}
		pt := toNorm(ev.X, ev.Y)
		if st.textEdit.draggingText {
			idx := st.textEdit.selectedTextIdx
			if idx >= 0 && idx < len(st.annotations) && isSelectableAnnotationKind(st.annotations[idx].Kind) {
				dx, dy := pt[0]-st.textEdit.textDragStart[0], pt[1]-st.textEdit.textDragStart[1]
				if math.Hypot(float64(dx*dispW), float64(dy*dispH)) >= 1.5 {
					if !st.textEdit.textMoved {
						st.pushUndo()
						st.textEdit.textMoved = true
					}
					nextPt := [2]float32{imgEditorClamp01(st.textEdit.textOrigPos[0] + dx), imgEditorClamp01(st.textEdit.textOrigPos[1] + dy)}
					if st.annotations[idx].Kind == imgToolCallout && st.textEdit.dragAnnPart == 1 {
						st.annotations[idx].End = nextPt
					} else {
						st.annotations[idx].Start = nextPt
					}
					a.invalidateAllWindows()
				}
			}
			return true
		}
		if st.tool == imgToolCrop && st.cropHandle != imgCropHandleNone {
			st.crop = updateCropFromDrag(st.cropBeforeDrag, st.cropHandle, st.cropDragStart, pt, float32(ec.iw), float32(ec.ih), st.cropAspect)
			a.invalidateAllWindows()
			return true
		}
		if st.activeAnn != nil {
			switch st.activeAnn.Kind {
			case imgToolBrush:
				last := st.activeAnn.Points[len(st.activeAnn.Points)-1]
				if math.Hypot(float64((pt[0]-last[0])*dispW), float64((pt[1]-last[1])*dispH)) >= 1.2 {
					st.activeAnn.Points = append(st.activeAnn.Points, pt)
					a.invalidateAllWindows()
				}
			case imgToolMosaic:
				last := st.activeAnn.Points[len(st.activeAnn.Points)-1]
				if math.Hypot(float64((pt[0]-last[0])*dispW), float64((pt[1]-last[1])*dispH)) >= 1.2 {
					st.activeAnn.Points = append(st.activeAnn.Points, pt)
					addMosaicCellsForSegment(st.mosaicGrid, last, pt, imageEditorMosaicRadiusNorm(st.activeAnn.SizeIdx), st.activeMosaicSet, &st.activeAnn.MosaicCells)
					a.invalidateAllWindows()
				}
			case imgToolRect, imgToolArrow, imgToolCallout:
				st.activeAnn.End = pt
				a.invalidateAllWindows()
			}
			return true
		}

	case ui.InputPointerUp:
		if !st.dragging {
			return false
		}
		st.dragging = false
		if st.textEdit.draggingText {
			st.textEdit.draggingText, st.textEdit.dragAnnPart, st.textEdit.textMoved = false, 0, false
			a.invalidateAllWindows()
			return true
		}
		if st.tool == imgToolCrop && st.cropHandle != imgCropHandleNone {
			before := st.cropBeforeDrag
			st.cropHandle = imgCropHandleNone
			if ev.Canceled {
				st.crop = before
			} else if st.crop != before {
				curCrop := st.crop
				st.crop = before
				st.pushUndo()
				st.crop = curCrop
			}
			a.invalidateAllWindows()
			return true
		}
		if st.activeAnn != nil {
			ann, seenMosaic := *st.activeAnn, st.activeMosaicSet
			st.activeAnn, st.activeMosaicSet = nil, nil
			if !ev.Canceled {
				endPt := toNorm(ev.X, ev.Y)
				if ann.Kind == imgToolCallout {
					ann.End = endPt
					if math.Hypot(float64((ann.End[0]-ann.Start[0])*dispW), float64((ann.End[1]-ann.Start[1])*dispH)) < 14 {
						ann.End = defaultCalloutBubblePos(ann.Start)
					}
					st.textEdit.editingText, st.textEdit.editingTextIdx, st.textEdit.editingTextKind = true, -1, imgToolCallout
					st.textEdit.calloutTip, st.textEdit.textPos, st.textEdit.textDraft, st.textEdit.textWantFocus = ann.Start, ann.End, "", true
					a.invalidateAllWindows()
					return true
				}
				switch ann.Kind {
				case imgToolBrush:
					if len(ann.Points) > 0 {
						last := ann.Points[len(ann.Points)-1]
						if math.Hypot(float64((endPt[0]-last[0])*dispW), float64((endPt[1]-last[1])*dispH)) >= 1.2 {
							ann.Points = append(ann.Points, endPt)
						}
					}
				case imgToolMosaic:
					if len(ann.Points) > 0 {
						last := ann.Points[len(ann.Points)-1]
						if math.Hypot(float64((endPt[0]-last[0])*dispW), float64((endPt[1]-last[1])*dispH)) >= 1.2 {
							ann.Points = append(ann.Points, endPt)
							if seenMosaic == nil {
								seenMosaic = make(map[imageEditorCell]struct{}, len(ann.MosaicCells)+8)
							}
							addMosaicCellsForSegment(st.mosaicGrid, last, endPt, imageEditorMosaicRadiusNorm(ann.SizeIdx), seenMosaic, &ann.MosaicCells)
						}
					}
				case imgToolRect, imgToolArrow:
					ann.End = endPt
				}
				commit := true
				if (ann.Kind == imgToolRect || ann.Kind == imgToolArrow) &&
					math.Hypot(float64((ann.End[0]-ann.Start[0])*dispW), float64((ann.End[1]-ann.Start[1])*dispH)) < 4 {
					commit = false
				}
				if commit {
					st.pushUndo()
					st.annotations = append(st.annotations, ann)
				}
			}
			a.invalidateAllWindows()
			return true
		}
	}
	return false
}

func (a *app) renderImageEditorInlineTextOverlay(c *ui.Context, ec *imageEditorFrameCtx, stage ui.Element, stageW, stageH float32) {
	tx, p, st := ec.tx, ec.p, ec.st
	stage.Children(func() {
		boxW := min(max(float32(180), ec.dispW*0.52), max(float32(180), stageW-16))
		boxH := float32(36)
		txX := max(4, min(stageW-boxW-4, ec.stagePad+st.textEdit.textPos[0]*ec.dispW-boxW*0.5))
		txY := max(4, min(stageH-boxH-4, ec.stagePad+st.textEdit.textPos[1]*ec.dispH-boxH*0.5))

		row := ui.Row(c.Key("img-editor-inline-text-wrap")).
			Absolute().Left(txX).Top(txY).Width(boxW).Height(boxH).
			Padding(0, 6, 0, 10).Radius(9).Gap(6).AlignItems(ui.Center).
			Background(ui.RGBA(18, 19, 24, 0.94)).
			Border(1.25, imageEditorColorAt(st.colorIdx)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.45))

		row.Children(func() {
			placeholder := tx.AgentImageEditorTextPlaceholder()
			if st.textEdit.editingTextKind == imgToolCallout {
				placeholder = tx.AgentImageEditorCalloutPlaceholder()
			}
			in := ui.TextInputBase(c.Key("img-editor-inline-text-in"), &st.textEdit.textDraft).
				Bind(&st.textEdit.textInputHandle).
				Grow(1).MinWidth(0).FontSize(13).
				TextColor(ec.white).CaretColor(imageEditorColorAt(st.colorIdx)).
				Placeholder(placeholder).PlaceholderColor(ec.whiteMuted).Label(placeholder)
			if st.textEdit.textWantFocus {
				st.textEdit.textWantFocus = false
				st.textEdit.textInputHandle.Focus(c)
			}
			in.OnSubmit(func() {
				st.commitInlineText()
				a.invalidateAllWindows()
			})
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape {
					st.cancelInlineText()
					a.invalidateAllWindows()
					return true
				}
				return false
			})
			confirmBtn := ui.ButtonBase(c.Key("img-editor-inline-text-ok")).
				Size(24, 24).Radius(6).Center().Shrink(0).
				Background(p.Accent).Label(tx.AgentImageEditorTextConfirm()).Tooltip(tx.AgentImageEditorTextConfirm()).
				OnClick(func() {
					st.commitInlineText()
					a.invalidateAllWindows()
				})
			confirmBtn.Children(func() { kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255)) })
		})
	})
}

func (a *app) renderImageEditorStage(c *ui.Context, ec *imageEditorFrameCtx) {
	tx, st := ec.tx, ec.st
	stageW, stageH := ec.dispW+ec.stagePad*2, ec.dispH+ec.stagePad*2
	stage := ui.Box(c.Key("img-editor-stage")).Size(stageW, stageH).Shrink(0)
	if st.loading || st.workingBitmap == nil {
		stage.Center().Radius(12).Background(ui.RGBA(20, 21, 26, 0.72)).Border(0.5, ec.pillBorder).Children(func() {
			msg, col := tx.AgentImageEditorLoading(), ec.whiteMuted
			if st.errKind == "load" {
				msg, col = tx.AgentImageEditorLoadFailed(), ui.RGB(255, 110, 100)
			}
			ui.Text(c, msg).FontSize(13).TextColor(col)
		})
		return
	}

	imgLocalRect := ui.Rect{X: ec.stagePad, Y: ec.stagePad, W: ec.dispW, H: ec.dispH}
	switch st.tool {
	case imgToolText:
		stage.Cursor(ui.CursorText)
	case imgToolStep:
		stage.Cursor(ui.CursorPointer)
	default:
		stage.Cursor(ui.CursorCrosshair)
	}

	bmp, mosaic, anns, activeAnn := st.workingBitmap, st.mosaicGrid, st.annotations, st.activeAnn
	if activeAnn == nil && st.textEdit.editingText {
		if st.textEdit.editingTextIdx >= 0 && st.textEdit.editingTextIdx < len(anns) {
			filtered := make([]imageEditorAnnotation, 0, len(anns)-1)
			filtered = append(filtered, anns[:st.textEdit.editingTextIdx]...)
			filtered = append(filtered, anns[st.textEdit.editingTextIdx+1:]...)
			anns = filtered
		}
		if st.textEdit.editingTextKind == imgToolCallout {
			ghost := imageEditorAnnotation{Kind: imgToolCallout, ColorIdx: st.colorIdx, SizeIdx: st.sizeIdx, Start: st.textEdit.calloutTip, End: st.textEdit.textPos, Text: st.textEdit.textDraft}
			activeAnn = &ghost
		} else if ec.dockedTextInput && st.textEdit.editingTextKind == imgToolText {
			liveText := st.textEdit.textDraft
			if strings.TrimSpace(liveText) == "" {
				liveText = "…"
			}
			ghost := imageEditorAnnotation{Kind: imgToolText, ColorIdx: st.colorIdx, SizeIdx: st.sizeIdx, Start: st.textEdit.textPos, Text: liveText, TextFillBg: st.textFillBg}
			activeAnn = &ghost
		}
	}
	selTextIdx := st.textEdit.selectedTextIdx
	if st.textEdit.editingText {
		selTextIdx = -1
	}
	crop, isCropTool, touchPaint := st.crop, st.tool == imgToolCrop, ec.isTouch
	stagePad, dispW, dispH := ec.stagePad, ec.dispW, ec.dispH

	stage.Draw(func(pt *ui.Painter, r ui.Rect) {
		imgRect := ui.Rect{X: r.X + stagePad, Y: r.Y + stagePad, W: dispW, H: dispH}
		pt.Shadow(imgRect, 8, 0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.55))
		paintImageEditorScene(pt, imageeditor.ScenePaintSpec{
			ImgRect: imgRect, Bitmap: bmp, Mosaic: mosaic, Annotations: anns, Active: activeAnn, SelectedTextIdx: selTextIdx, ShowSelection: true,
		})
		paintCropOverlay(pt, imgRect, crop, isCropTool, touchPaint)
		pt.Stroke(imgRect, ui.RGBA(255, 255, 255, 0.14), 0, 0.5)
	})
	_, _, _ = stage.Dragged()

	stage.HandleInput(func(ev ui.InputEvent) bool {
		if st.saving {
			return false
		}
		toNorm := func(px, py float32) [2]float32 {
			return [2]float32{
				imgEditorClamp01((px - stagePad) / max(1, dispW)),
				imgEditorClamp01((py - stagePad) / max(1, dispH)),
			}
		}
		if ev.Kind == ui.InputPointerDown {
			return a.handleImageEditorPointerDown(c, ec, ev, imgLocalRect, toNorm)
		}
		return a.handleImageEditorPointerMoveUp(ec, ev, toNorm)
	})

	if st.textEdit.editingText && !ec.dockedTextInput {
		a.renderImageEditorInlineTextOverlay(c, ec, stage, stageW, stageH)
	}
}
