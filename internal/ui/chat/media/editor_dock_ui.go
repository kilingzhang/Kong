package media

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"

	"kong/internal/imageeditor"
	"kong/internal/ui/kit"
)

func (ctr *Controller) renderEditorDockedTextBar(c *ui.Context, ec *editorFrameCtx) {
	tx, p, st := ec.tx, ec.p, ec.st
	kbDock := ui.Column(c.Key("img-editor-kb-dock")).FillWidth().Gap(4).Padding(4, 0, 4, 0).Shrink(0).
		Background(ui.RGB(18, 19, 24)).BorderWidth(0.5, 0, 0, 0).BorderColor(ec.pillBorder)
	if !ec.isPhone {
		kbDock.Radius(12).Border(0.5, ec.pillBorder)
	}
	kbDock.Children(func() {
		styleScroll := ui.ScrollHorizontal(c.Key("img-editor-kb-style-scroll")).FillWidth().Height(38).Shrink(0).TrackScroll(&st.optBarScroll)
		kit.ApplyHorizontalScrollFadeMask(styleScroll, &st.optBarScroll)
		styleScroll.Children(func() {
			ui.Row(c.Key("img-editor-options")).Padding(3, 10).Gap(5).AlignItems(ui.Center).Children(func() {
				ctr.renderStyleControls(c, ec, 32, true, false)
			})
		})

		ui.Row(c.Key("img-editor-inline-text-wrap")).FillWidth().Height(46).Padding(4, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			cancelEditBtn := ui.ButtonBase(c.Key("img-editor-inline-text-cancel")).
				Size(36, 36).Radius(9).Center().Shrink(0).
				Background(ui.RGBA(255, 255, 255, 0.10)).Label(tx.AgentImageEditorCancel()).
				OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					st.cancelInlineText()
					ctr.invalidateAll()
				})
			cancelEditBtn.Children(func() { kit.CloseIcon.StandardView(c, ec.whiteMuted) })

			placeholder := tx.AgentImageEditorTextPlaceholder()
			if st.TextEdit.EditingTextKind == imageeditor.ToolCallout {
				placeholder = tx.AgentImageEditorCalloutPlaceholder()
			}
			ui.Row(c).Grow(1).MinWidth(0).Height(38).Padding(0, 10).Radius(10).AlignItems(ui.Center).
				Background(ui.RGBA(255, 255, 255, 0.10)).
				Border(1.25, imageeditor.ColorAt(st.ColorIdx).Alpha(0.85)).Children(func() {
				in := ui.TextInputBase(c.Key("img-editor-inline-text-in"), &st.TextEdit.textDraft).
					Bind(&st.TextEdit.textInputHandle).Grow(1).MinWidth(0).FontSize(kit.FontHeading).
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
			})

			confirmBtn := ui.ButtonBase(c.Key("img-editor-inline-text-ok")).
				Size(44, 36).Radius(9).Center().Shrink(0).
				Background(p.Accent).Label(tx.AgentImageEditorTextConfirm()).Tooltip(tx.AgentImageEditorTextConfirm()).
				OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					st.commitInlineText()
					ctr.invalidateAll()
				})
			kit.ApplyTouchPressScale(c, confirmBtn, 0.94, c.Preferences().ReduceMotion)
			confirmBtn.Children(func() { kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255)) })
		})
	})
}

func (ctr *Controller) renderEditorOptionsContent(c *ui.Context, ec *editorFrameCtx, optBtnH float32) {
	tx, p, st := ec.tx, ec.p, ec.st
	switch st.Tool {
	case imageeditor.ToolBrush, imageeditor.ToolRect, imageeditor.ToolArrow, imageeditor.ToolStep, imageeditor.ToolCallout, imageeditor.ToolText:
		ctr.renderStyleControls(c, ec, optBtnH, false, true)

	case imageeditor.ToolMosaic:
		sizeLabels := [3]string{tx.AgentImageEditorSizeSmall(), tx.AgentImageEditorSizeMedium(), tx.AgentImageEditorSizeLarge()}
		dotSizes := [3]float32{6, 10, 14}
		for idx := range 3 {
			sIdx := idx
			active := st.SizeIdx == sIdx
			b := toolbarButton(c, toolbarBtnOpts{
				key: "img-editor-mosaic-size-" + strconv.Itoa(sIdx), label: sizeLabels[sIdx], size: optBtnH, active: active, enabled: true, accent: p.Accent,
				action: func() { st.SizeIdx = sIdx; ctr.invalidateAll() },
			})
			b.Children(func() {
				ds := dotSizes[sIdx]
				dotCol := ec.white
				if active {
					dotCol = p.Accent
				}
				ui.Box(c).Size(ds, ds).Radius(2.5).Background(dotCol)
			})
		}

	case imageeditor.ToolCrop:
		presets := []struct {
			aspect imageeditor.CropAspect
			key    string
			label  string
		}{
			{imageeditor.CropFree, "free", tx.AgentImageEditorCropFree()},
			{imageeditor.Crop1x1, "1x1", "1:1"},
			{imageeditor.Crop4x3, "4x3", "4:3"},
			{imageeditor.Crop16x9, "16x9", "16:9"},
		}
		for _, pr := range presets {
			aspect, active := pr.aspect, st.cropAspect == pr.aspect
			pb := ui.ButtonBase(c.Key("img-editor-aspect-"+pr.key)).
				Height(optBtnH).Padding(0, 11).Radius(8).Center().Shrink(0).
				Label(pr.label).Tooltip(pr.label).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				st.applyCropAspect(aspect)
				ctr.invalidateAll()
			})
			if active {
				pb.Background(p.Accent.Alpha(0.28)).Border(0.75, p.Accent.Alpha(0.72))
			} else if pb.Pressed() {
				pb.Background(ui.RGBA(255, 255, 255, 0.18))
			} else if kit.TouchHover(c, pb) {
				pb.Background(ui.RGBA(255, 255, 255, 0.10))
			}
			pb.Children(func() {
				col := ec.whiteMuted
				if active {
					col = ec.white
				}
				ui.Text(c, pr.label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
			})
		}
		ui.Box(c).Size(1, 14).Background(ec.sepCol).Shrink(0)
		canResetCrop := !st.Crop.IsFull()
		rcBtn := ui.ButtonBase(c.Key("img-editor-crop-reset")).
			Height(optBtnH).Padding(0, 11).Radius(8).Center().Shrink(0).
			Label(tx.AgentImageEditorCropReset()).Tooltip(tx.AgentImageEditorCropReset()).
			Disabled(!canResetCrop).OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			st.pushUndo()
			st.Crop, st.cropAspect = imageeditor.FullNormRect(), imageeditor.CropFree
			ctr.invalidateAll()
		})
		if canResetCrop && kit.TouchHover(c, rcBtn) {
			rcBtn.Background(ui.RGBA(255, 255, 255, 0.10))
		}
		rcBtn.Children(func() {
			col := ec.whiteDim
			if canResetCrop {
				col = ec.white
			}
			ui.Text(c, tx.AgentImageEditorCropReset()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
		})
	}
}

func (ctr *Controller) renderEditorBottomToolbars(c *ui.Context, ec *editorFrameCtx, optBtnH float32) {
	tx, p, st := ec.tx, ec.p, ec.st
	tools := []struct {
		tool       imageeditor.Tool
		key        string
		label      string
		shortLabel string
		icon       kit.IconRef
	}{
		{imageeditor.ToolBrush, "brush", tx.AgentImageEditorToolBrush(), tx.AgentImageEditorToolBrush(), kit.ImgEditBrushIcon},
		{imageeditor.ToolRect, "rect", tx.AgentImageEditorToolRect(), tx.AgentImageEditorToolRectShort(), kit.ImgEditRectIcon},
		{imageeditor.ToolArrow, "arrow", tx.AgentImageEditorToolArrow(), tx.AgentImageEditorToolArrow(), kit.ImgEditArrowIcon},
		{imageeditor.ToolStep, "step", tx.AgentImageEditorToolStep(), tx.AgentImageEditorToolStepShort(), kit.ImgEditStepIcon},
		{imageeditor.ToolCallout, "callout", tx.AgentImageEditorToolCallout(), tx.AgentImageEditorToolCalloutShort(), kit.ImgEditCalloutIcon},
		{imageeditor.ToolText, "text", tx.AgentImageEditorToolText(), tx.AgentImageEditorToolText(), kit.ImgEditTextIcon},
		{imageeditor.ToolMosaic, "mosaic", tx.AgentImageEditorToolMosaic(), tx.AgentImageEditorToolMosaic(), kit.ImgEditMosaicIcon},
		{imageeditor.ToolCrop, "crop", tx.AgentImageEditorToolCrop(), tx.AgentImageEditorToolCrop(), kit.ImgEditCropIcon},
	}

	if ec.isPhone {
		ui.Column(c.Key("img-editor-mobile-dock")).FillWidth().Gap(4).Padding(4, 0, 2, 0).Shrink(0).
			Background(ui.RGB(14, 15, 20)).BorderWidth(0.5, 0, 0, 0).BorderColor(ec.pillBorder).Children(func() {
			optScroll := ui.ScrollHorizontal(c.Key("img-editor-opt-scroll")).FillWidth().Height(42).Shrink(0).TrackScroll(&st.optBarScroll)
			kit.ApplyHorizontalScrollFadeMask(optScroll, &st.optBarScroll)
			optScroll.Children(func() {
				ui.Row(c.Key("img-editor-options")).Padding(4, 10).Gap(5).AlignItems(ui.Center).Children(func() {
					ctr.renderEditorOptionsContent(c, ec, optBtnH)
				})
			})

			toolScroll := ui.ScrollHorizontal(c.Key("img-editor-tool-scroll")).FillWidth().Height(58).Shrink(0).TrackScroll(&st.toolBarScroll)
			kit.ApplyHorizontalScrollFadeMask(toolScroll, &st.toolBarScroll)
			toolScroll.Children(func() {
				ui.Row(c.Key("img-editor-toolbar")).Padding(4, 10).Gap(6).AlignItems(ui.Center).Children(func() {
					for _, td := range tools {
						tl, ic, shortLbl, active := td.tool, td.icon, td.shortLabel, st.Tool == td.tool
						b := ui.ButtonBase(c.Key("img-editor-tool-"+td.key)).
							MinWidth(48).Height(50).Padding(4, 6).Radius(11).
							Column().Center().Gap(3).Shrink(0).
							Label(td.label).Disabled(st.Saving).OnClick(func() {
							kit.PlayTouchHapticSelection(c)
							st.commitInlineText()
							st.Tool = tl
							if !imageeditor.IsSelectableAnnotationKind(tl) {
								st.TextEdit.selectedTextIdx = -1
							}
							ctr.invalidateAll()
						})
						if active {
							b.Background(p.Accent.Alpha(0.28)).Border(0.75, p.Accent.Alpha(0.72))
						} else if b.Pressed() && !st.Saving {
							b.Background(ui.RGBA(255, 255, 255, 0.16))
						}
						kit.ApplyTouchPressScale(c, b, 0.93, c.Preferences().ReduceMotion)
						b.Children(func() {
							col := ec.whiteMuted
							if active {
								col = ec.white
							}
							ic.StandardView(c, col)
							ui.Text(c, shortLbl).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
						})
					}
					ui.Box(c).Size(1, 24).Background(ec.sepCol).Shrink(0)
					rotEnabled := !st.Loading && !st.Saving && st.WorkingRGBA != nil
					rotBtn := ui.ButtonBase(c.Key("img-editor-rotate")).
						MinWidth(48).Height(50).Padding(4, 6).Radius(11).
						Column().Center().Gap(3).Shrink(0).
						Label(tx.AgentImageEditorRotate()).Disabled(!rotEnabled).OnClick(func() {
						kit.PlayTouchHapticSelection(c)
						st.rotate90CW()
						ctr.invalidateAll()
					})
					if rotBtn.Pressed() && rotEnabled {
						rotBtn.Background(ui.RGBA(255, 255, 255, 0.16))
					}
					if rotEnabled {
						kit.ApplyTouchPressScale(c, rotBtn, 0.93, c.Preferences().ReduceMotion)
					}
					rotBtn.Children(func() {
						col := ec.whiteDim
						if rotEnabled {
							col = ec.white
						}
						kit.ImgEditRotateIcon.StandardView(c, col)
						ui.Text(c, tx.AgentImageEditorRotateShort()).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
					})
				})
			})
		})
		return
	}

	ui.Row(c.Key("img-editor-options")).Padding(4, 8).Radius(11).Gap(6).AlignItems(ui.Center).Wrap().
		Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
		ctr.renderEditorOptionsContent(c, ec, optBtnH)
	})
	toolBtnSize := ec.btnSize
	ui.Row(c.Key("img-editor-toolbar")).Padding(4, 6).Radius(12).Gap(4).AlignItems(ui.Center).Wrap().
		Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
		for _, td := range tools {
			tl, ic, active := td.tool, td.icon, st.Tool == td.tool
			b := toolbarButton(c, toolbarBtnOpts{
				key: "img-editor-tool-" + td.key, label: td.label, size: toolBtnSize, active: active, enabled: !st.Saving, accent: p.Accent,
				action: func() {
					st.commitInlineText()
					st.Tool = tl
					if !imageeditor.IsSelectableAnnotationKind(tl) {
						st.TextEdit.selectedTextIdx = -1
					}
					ctr.invalidateAll()
				},
			})
			b.Children(func() {
				col := ec.whiteMuted
				if active {
					col = ec.white
				}
				ic.StandardView(c, col)
			})
		}
		ui.Box(c).Size(1, 18).Background(ec.sepCol).Shrink(0)
		rotEnabled := !st.Loading && !st.Saving && st.WorkingRGBA != nil
		rotBtn := toolbarButton(c, toolbarBtnOpts{
			key: "img-editor-rotate", label: tx.AgentImageEditorRotate(), size: toolBtnSize, enabled: rotEnabled, accent: p.Accent,
			action: func() { st.rotate90CW(); ctr.invalidateAll() },
		})
		rotBtn.Children(func() {
			col := ec.whiteDim
			if rotEnabled {
				col = ec.white
			}
			kit.ImgEditRotateIcon.StandardView(c, col)
		})
		ctr.renderHistoryButtons(c, ec, toolBtnSize)
	})
}

// RenderEditorOverlayForWindow renders the active image editor dialog in the target host window.
func (ctr *Controller) RenderEditorOverlayForWindow(c *ui.Context, _ *ui.Theme, p kit.Palette, inSettingsWindow bool) {
	if ctr == nil || ctr.host == nil {
		return
	}
	st := &ctr.Editor
	if !st.Open {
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

	vp := ctr.host.Viewport(c)
	winW, winH := vp.WindowW, vp.WindowH
	safeTop, safeRight, hwBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	bottomInset := max(vp.SafeBottom, hwBottom)
	isTouch := ctr.host.UseTouchUI(c)
	isPhone := vp.IsCompact() || winW < 620 || (!ctr.host.IsDesktopPlatform() && winW < 760)
	dockedTextInput := st.TextEdit.EditingText && (isPhone || vp.KeyboardOpen)

	btnSize := ctr.host.TouchControlSize(c, 30)
	topPad, botPad := max(float32(12), safeTop+8), max(float32(12), bottomInset+8)
	sidePadL, sidePadR := max(float32(12), safeLeft+8), max(float32(12), safeRight+8)
	stagePad := float32(12)
	topBarH := max(float32(38), btnSize+8)
	bottomDockH := btnSize*2 + 44
	var availW, availH float32
	if isPhone {
		topPad = max(float32(6), safeTop+4)
		botPad = bottomInset
		if botPad == 0 {
			botPad = 4
		}
		sidePadL, sidePadR = safeLeft, safeRight
		topBarH = 44
		if dockedTextInput {
			bottomDockH = 98
		} else {
			bottomDockH = 112
		}
		if winH-topPad-botPad-topBarH-bottomDockH < 220 {
			stagePad = 6
		}
		availW = max(float32(160), winW-sidePadL-sidePadR-12-stagePad*2)
		availH = max(float32(96), winH-topPad-botPad-topBarH-bottomDockH-16-stagePad*2)
	} else {
		if dockedTextInput {
			bottomDockH = 104
		}
		availW = max(float32(220), winW-sidePadL-sidePadR-24-stagePad*2)
		availH = max(float32(160), winH-topPad-botPad-topBarH-bottomDockH-36-stagePad*2)
	}

	var iw, ih int
	if st.WorkingRGBA != nil {
		iw, ih = st.WorkingRGBA.Bounds().Dx(), st.WorkingRGBA.Bounds().Dy()
	}
	dispW, dispH := min(availW, 420), min(availH, 280)
	if iw > 0 && ih > 0 {
		fit := min(1, availW/float32(iw), availH/float32(ih))
		dispW = max(1, float32(math.Round(float64(float32(iw)*fit))))
		dispH = max(1, float32(math.Round(float64(float32(ih)*fit))))
	}
	panelW := min(max(dispW+stagePad*2, min(availW+stagePad*2, 560)), max(280, winW-safeLeft-safeRight-24))

	ec := &editorFrameCtx{
		tx: tx, p: p, st: st,
		dispW: dispW, dispH: dispH, stagePad: stagePad, panelW: panelW,
		topBarH: topBarH, btnSize: btnSize, iw: iw, ih: ih, winW: winW,
		isTouch: isTouch, isPhone: isPhone, dockedTextInput: dockedTextInput,
		white: ui.RGBA(255, 255, 255, 0.94), whiteMuted: ui.RGBA(255, 255, 255, 0.58),
		whiteDim: ui.RGBA(255, 255, 255, 0.30), pillBg: ui.RGBA(20, 21, 26, 0.88),
		pillBorder: ui.RGBA(255, 255, 255, 0.14), sepCol: ui.RGBA(255, 255, 255, 0.14),
	}

	left := false
	dialog := ui.DialogBase(c.Key("kong-image-editor"), &st.Open, func(backdrop, panel ui.Element) {
		if isPhone {
			backdrop.Background(ui.RGB(8, 9, 13))
			panel.Column().Fill().Padding(topPad, sidePadR, botPad, sidePadL).Background(ui.RGB(8, 9, 13)).
				Gap(6).AlignItems(ui.Center).Label(tx.AgentImageEditorTitle())
			if st.untouched() {
				// Beside the picture, whose crop handles and pens start at
				// its own edge.
				left = kit.BackSwipe{Offset: &st.swipe, Edge: editorSwipeEdge}.FollowOver(c, backdrop, panel, 1)
			}
		} else {
			backdrop.Background(ui.RGBA(8, 9, 13, 0.88)).Center().Padding(topPad, sidePadR, botPad, sidePadL)
			panel.Column().Width(panelW).MaxWidthPercent(98).Gap(10).AlignItems(ui.Center).Label(tx.AgentImageEditorTitle())
		}
		if isTouch {
			panel.TabStop(false).FocusRing(false)
		}
		if !st.Open {
			return
		}
		panel.Children(func() {
			ctr.registerEditorShortcuts(c, ec)
			ctr.renderEditorHeaderBar(c, ec)
			if isPhone {
				ui.Column(c.Key("img-editor-stage-wrap")).FillWidth().Grow(1).MinHeight(0).Center().Gap(4).Children(func() {
					if !dockedTextInput && iw > 0 && ih > 0 && (st.Tool == imageeditor.ToolCrop || st.Rotation != 0) {
						cropPx := st.Crop.PixelBounds(iw, ih)
						ui.Row(c.Key("img-editor-dim-pill")).Padding(2, 8).Radius(8).
							Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
							ui.Text(c, tx.AgentImagePreviewSize(strconv.Itoa(cropPx.Dx()), strconv.Itoa(cropPx.Dy()))).
								FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(ec.whiteMuted).FontFeatures("tnum").SingleLine()
						})
					}
					ctr.renderEditorStage(c, ec)
				})
			} else {
				ctr.renderEditorStage(c, ec)
			}
			if st.errKind == "save" {
				ui.Row(c.Key("img-editor-err")).Padding(4, 10).Radius(8).Shrink(0).
					Background(ui.RGBA(220, 50, 47, 0.22)).Border(0.5, ui.RGBA(255, 100, 95, 0.50)).Children(func() {
					ui.Text(c, tx.AgentImageEditorSaveFailed()).FontSize(kit.FontLabel).TextColor(ui.RGB(255, 160, 155)).SingleLine()
				})
			}
			if dockedTextInput {
				ctr.renderEditorDockedTextBar(c, ec)
				return
			}
			optBtnH := ctr.host.TouchControlSize(c, 26)
			if isPhone {
				optBtnH = 34
			}
			ctr.renderEditorBottomToolbars(c, ec, optBtnH)
		})
	})

	if left {
		kit.PlayTouchHapticLight(c)
		ctr.CloseEditor()
		return
	}
	if dialog.Dismissed() {
		if st.TextEdit.EditingText {
			st.Open = true
			st.commitInlineText()
			ctr.invalidateAll()
		} else if !st.Saving {
			ctr.CloseEditor()
		} else {
			st.Open = true
		}
	}
}
