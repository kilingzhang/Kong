package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"math"
	"strconv"
)

func (a *app) renderImageEditorDockedTextBar(c *ui.Context, ec *imageEditorFrameCtx) {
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
				a.renderImageEditorStyleControls(c, ec, 32, true, false)
			})
		})

		ui.Row(c.Key("img-editor-inline-text-wrap")).FillWidth().Height(46).Padding(4, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			cancelEditBtn := ui.ButtonBase(c.Key("img-editor-inline-text-cancel")).
				Size(36, 36).Radius(9).Center().Shrink(0).
				Background(ui.RGBA(255, 255, 255, 0.10)).Label(tx.AgentImageEditorCancel()).
				OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					st.cancelInlineText()
					a.invalidateAllWindows()
				})
			cancelEditBtn.Children(func() { kit.CloseIcon.StandardView(c, ec.whiteMuted) })

			placeholder := tx.AgentImageEditorTextPlaceholder()
			if st.textEdit.editingTextKind == imgToolCallout {
				placeholder = tx.AgentImageEditorCalloutPlaceholder()
			}
			ui.Row(c).Grow(1).MinWidth(0).Height(38).Padding(0, 10).Radius(10).AlignItems(ui.Center).
				Background(ui.RGBA(255, 255, 255, 0.10)).
				Border(1.25, imageEditorColorAt(st.colorIdx).Alpha(0.85)).Children(func() {
				in := ui.TextInputBase(c.Key("img-editor-inline-text-in"), &st.textEdit.textDraft).
					Bind(&st.textEdit.textInputHandle).Grow(1).MinWidth(0).FontSize(15).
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
			})

			confirmBtn := ui.ButtonBase(c.Key("img-editor-inline-text-ok")).
				Size(44, 36).Radius(9).Center().Shrink(0).
				Background(p.Accent).Label(tx.AgentImageEditorTextConfirm()).Tooltip(tx.AgentImageEditorTextConfirm()).
				OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					st.commitInlineText()
					a.invalidateAllWindows()
				})
			kit.ApplyTouchPressScale(c, confirmBtn, 0.94, c.Preferences().ReduceMotion)
			confirmBtn.Children(func() { kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255)) })
		})
	})
}

func (a *app) renderImageEditorOptionsContent(c *ui.Context, ec *imageEditorFrameCtx, optBtnH float32) {
	tx, p, st := ec.tx, ec.p, ec.st
	switch st.tool {
	case imgToolBrush, imgToolRect, imgToolArrow, imgToolStep, imgToolCallout, imgToolText:
		a.renderImageEditorStyleControls(c, ec, optBtnH, false, true)

	case imgToolMosaic:
		sizeLabels := [3]string{tx.AgentImageEditorSizeSmall(), tx.AgentImageEditorSizeMedium(), tx.AgentImageEditorSizeLarge()}
		dotSizes := [3]float32{6, 10, 14}
		for idx := range 3 {
			sIdx := idx
			active := st.sizeIdx == sIdx
			b := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
				key: "img-editor-mosaic-size-" + strconv.Itoa(sIdx), label: sizeLabels[sIdx], size: optBtnH, active: active, enabled: true, accent: p.Accent,
				action: func() { st.sizeIdx = sIdx; a.invalidateAllWindows() },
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

	case imgToolCrop:
		presets := []struct {
			aspect imageEditorCropAspect
			key    string
			label  string
		}{
			{imgCropFree, "free", tx.AgentImageEditorCropFree()},
			{imgCrop1x1, "1x1", "1:1"},
			{imgCrop4x3, "4x3", "4:3"},
			{imgCrop16x9, "16x9", "16:9"},
		}
		for _, pr := range presets {
			aspect, active := pr.aspect, st.cropAspect == pr.aspect
			pb := ui.ButtonBase(c.Key("img-editor-aspect-"+pr.key)).
				Height(optBtnH).Padding(0, 11).Radius(8).Center().Shrink(0).
				Label(pr.label).Tooltip(pr.label).OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				st.applyCropAspect(aspect)
				a.invalidateAllWindows()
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
				ui.Text(c, pr.label).FontSize(12).FontWeight(500).TextColor(col).SingleLine()
			})
		}
		ui.Box(c).Size(1, 14).Background(ec.sepCol).Shrink(0)
		canResetCrop := !st.crop.IsFull()
		rcBtn := ui.ButtonBase(c.Key("img-editor-crop-reset")).
			Height(optBtnH).Padding(0, 11).Radius(8).Center().Shrink(0).
			Label(tx.AgentImageEditorCropReset()).Tooltip(tx.AgentImageEditorCropReset()).
			Disabled(!canResetCrop).OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			st.pushUndo()
			st.crop, st.cropAspect = fullNormRect(), imgCropFree
			a.invalidateAllWindows()
		})
		if canResetCrop && kit.TouchHover(c, rcBtn) {
			rcBtn.Background(ui.RGBA(255, 255, 255, 0.10))
		}
		rcBtn.Children(func() {
			col := ec.whiteDim
			if canResetCrop {
				col = ec.white
			}
			ui.Text(c, tx.AgentImageEditorCropReset()).FontSize(12).FontWeight(500).TextColor(col).SingleLine()
		})
	}
}

func (a *app) renderImageEditorBottomToolbars(c *ui.Context, ec *imageEditorFrameCtx, optBtnH float32) {
	tx, p, st := ec.tx, ec.p, ec.st
	tools := []struct {
		tool       imageEditorTool
		key        string
		label      string
		shortLabel string
		icon       kit.IconRef
	}{
		{imgToolBrush, "brush", tx.AgentImageEditorToolBrush(), tx.AgentImageEditorToolBrush(), kit.ImgEditBrushIcon},
		{imgToolRect, "rect", tx.AgentImageEditorToolRect(), tx.AgentImageEditorToolRectShort(), kit.ImgEditRectIcon},
		{imgToolArrow, "arrow", tx.AgentImageEditorToolArrow(), tx.AgentImageEditorToolArrow(), kit.ImgEditArrowIcon},
		{imgToolStep, "step", tx.AgentImageEditorToolStep(), tx.AgentImageEditorToolStepShort(), kit.ImgEditStepIcon},
		{imgToolCallout, "callout", tx.AgentImageEditorToolCallout(), tx.AgentImageEditorToolCalloutShort(), kit.ImgEditCalloutIcon},
		{imgToolText, "text", tx.AgentImageEditorToolText(), tx.AgentImageEditorToolText(), kit.ImgEditTextIcon},
		{imgToolMosaic, "mosaic", tx.AgentImageEditorToolMosaic(), tx.AgentImageEditorToolMosaic(), kit.ImgEditMosaicIcon},
		{imgToolCrop, "crop", tx.AgentImageEditorToolCrop(), tx.AgentImageEditorToolCrop(), kit.ImgEditCropIcon},
	}

	if ec.isPhone {
		ui.Column(c.Key("img-editor-mobile-dock")).FillWidth().Gap(4).Padding(4, 0, 2, 0).Shrink(0).
			Background(ui.RGB(14, 15, 20)).BorderWidth(0.5, 0, 0, 0).BorderColor(ec.pillBorder).Children(func() {
			optScroll := ui.ScrollHorizontal(c.Key("img-editor-opt-scroll")).FillWidth().Height(42).Shrink(0).TrackScroll(&st.optBarScroll)
			kit.ApplyHorizontalScrollFadeMask(optScroll, &st.optBarScroll)
			optScroll.Children(func() {
				ui.Row(c.Key("img-editor-options")).Padding(4, 10).Gap(5).AlignItems(ui.Center).Children(func() {
					a.renderImageEditorOptionsContent(c, ec, optBtnH)
				})
			})

			toolScroll := ui.ScrollHorizontal(c.Key("img-editor-tool-scroll")).FillWidth().Height(58).Shrink(0).TrackScroll(&st.toolBarScroll)
			kit.ApplyHorizontalScrollFadeMask(toolScroll, &st.toolBarScroll)
			toolScroll.Children(func() {
				ui.Row(c.Key("img-editor-toolbar")).Padding(4, 10).Gap(6).AlignItems(ui.Center).Children(func() {
					for _, td := range tools {
						tl, ic, shortLbl, active := td.tool, td.icon, td.shortLabel, st.tool == td.tool
						b := ui.ButtonBase(c.Key("img-editor-tool-"+td.key)).
							MinWidth(48).Height(50).Padding(4, 6).Radius(11).
							Column().Center().Gap(3).Shrink(0).
							Label(td.label).Disabled(st.saving).OnClick(func() {
							kit.PlayTouchHapticSelection(c)
							st.commitInlineText()
							st.tool = tl
							if !isSelectableAnnotationKind(tl) {
								st.textEdit.selectedTextIdx = -1
							}
							a.invalidateAllWindows()
						})
						if active {
							b.Background(p.Accent.Alpha(0.28)).Border(0.75, p.Accent.Alpha(0.72))
						} else if b.Pressed() && !st.saving {
							b.Background(ui.RGBA(255, 255, 255, 0.16))
						}
						kit.ApplyTouchPressScale(c, b, 0.93, c.Preferences().ReduceMotion)
						b.Children(func() {
							col := ec.whiteMuted
							if active {
								col = ec.white
							}
							ic.StandardView(c, col)
							ui.Text(c, shortLbl).FontSize(10).FontWeight(500).TextColor(col).SingleLine()
						})
					}
					ui.Box(c).Size(1, 24).Background(ec.sepCol).Shrink(0)
					rotEnabled := !st.loading && !st.saving && st.workingRGBA != nil
					rotBtn := ui.ButtonBase(c.Key("img-editor-rotate")).
						MinWidth(48).Height(50).Padding(4, 6).Radius(11).
						Column().Center().Gap(3).Shrink(0).
						Label(tx.AgentImageEditorRotate()).Disabled(!rotEnabled).OnClick(func() {
						kit.PlayTouchHapticSelection(c)
						st.rotate90CW()
						a.invalidateAllWindows()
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
						ui.Text(c, tx.AgentImageEditorRotateShort()).FontSize(10).FontWeight(500).TextColor(col).SingleLine()
					})
				})
			})
		})
		return
	}

	ui.Row(c.Key("img-editor-options")).Padding(4, 8).Radius(11).Gap(6).AlignItems(ui.Center).Wrap().
		Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
		a.renderImageEditorOptionsContent(c, ec, optBtnH)
	})
	toolBtnSize := ec.btnSize
	ui.Row(c.Key("img-editor-toolbar")).Padding(4, 6).Radius(12).Gap(4).AlignItems(ui.Center).Wrap().
		Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
		for _, td := range tools {
			tl, ic, active := td.tool, td.icon, st.tool == td.tool
			b := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
				key: "img-editor-tool-" + td.key, label: td.label, size: toolBtnSize, active: active, enabled: !st.saving, accent: p.Accent,
				action: func() {
					st.commitInlineText()
					st.tool = tl
					if !isSelectableAnnotationKind(tl) {
						st.textEdit.selectedTextIdx = -1
					}
					a.invalidateAllWindows()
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
		rotEnabled := !st.loading && !st.saving && st.workingRGBA != nil
		rotBtn := imageEditorToolbarButton(c, imageEditorToolbarBtnOpts{
			key: "img-editor-rotate", label: tx.AgentImageEditorRotate(), size: toolBtnSize, enabled: rotEnabled, accent: p.Accent,
			action: func() { st.rotate90CW(); a.invalidateAllWindows() },
		})
		rotBtn.Children(func() {
			col := ec.whiteDim
			if rotEnabled {
				col = ec.white
			}
			kit.ImgEditRotateIcon.StandardView(c, col)
		})
		a.renderImageEditorHistoryButtons(c, ec, toolBtnSize)
	})
}

func (a *app) agentImageEditorOverlayForWindow(c *ui.Context, _ *ui.Theme, p kit.Palette, inSettingsWindow bool) {
	st := &a.agent.mediaModals.imageEditor
	if !st.open {
		return
	}
	bothOpen := a.win != nil && !a.win.IsDestroyed() && a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed()
	if bothOpen && st.inSettingsWindow != inSettingsWindow {
		return
	}
	if !bothOpen && inSettingsWindow && !st.inSettingsWindow {
		return
	}
	tx := a.tx(c)

	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	winW, winH := vp.WindowW, vp.WindowH
	safeTop, safeRight, hwBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	bottomInset := max(vp.SafeBottom, hwBottom)
	isTouch := a.useTouchUI(c)
	isPhone := vp.IsCompact() || winW < 620 || (!a.isDesktopPlatform() && winW < 760)
	dockedTextInput := st.textEdit.editingText && (isPhone || vp.KeyboardOpen)

	btnSize := a.touchControlSize(c, 30)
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
	if st.workingRGBA != nil {
		iw, ih = st.workingRGBA.Bounds().Dx(), st.workingRGBA.Bounds().Dy()
	}
	dispW, dispH := min(availW, 420), min(availH, 280)
	if iw > 0 && ih > 0 {
		fit := min(1, availW/float32(iw), availH/float32(ih))
		dispW = max(1, float32(math.Round(float64(float32(iw)*fit))))
		dispH = max(1, float32(math.Round(float64(float32(ih)*fit))))
	}
	panelW := min(max(dispW+stagePad*2, min(availW+stagePad*2, 560)), max(280, winW-safeLeft-safeRight-24))

	ec := &imageEditorFrameCtx{
		tx: tx, p: p, st: st,
		dispW: dispW, dispH: dispH, stagePad: stagePad, panelW: panelW,
		topBarH: topBarH, btnSize: btnSize, iw: iw, ih: ih, winW: winW,
		isTouch: isTouch, isPhone: isPhone, dockedTextInput: dockedTextInput,
		white: ui.RGBA(255, 255, 255, 0.94), whiteMuted: ui.RGBA(255, 255, 255, 0.58),
		whiteDim: ui.RGBA(255, 255, 255, 0.30), pillBg: ui.RGBA(20, 21, 26, 0.88),
		pillBorder: ui.RGBA(255, 255, 255, 0.14), sepCol: ui.RGBA(255, 255, 255, 0.14),
	}

	dialog := ui.DialogBase(c.Key("kong-image-editor"), &st.open, func(backdrop, panel ui.Element) {
		if isPhone {
			backdrop.Background(ui.RGB(8, 9, 13)).Padding(topPad, sidePadR, botPad, sidePadL)
			panel.Column().FillWidth().FillHeight().Gap(6).AlignItems(ui.Center).Label(tx.AgentImageEditorTitle())
		} else {
			backdrop.Background(ui.RGBA(8, 9, 13, 0.88)).Center().Padding(topPad, sidePadR, botPad, sidePadL)
			panel.Column().Width(panelW).MaxWidthPercent(98).Gap(10).AlignItems(ui.Center).Label(tx.AgentImageEditorTitle())
		}
		if !st.open {
			return
		}
		panel.Children(func() {
			a.registerImageEditorShortcuts(c, ec)
			a.renderImageEditorHeaderBar(c, ec)
			if isPhone {
				ui.Column(c.Key("img-editor-stage-wrap")).FillWidth().Grow(1).MinHeight(0).Center().Gap(4).Children(func() {
					if !dockedTextInput && iw > 0 && ih > 0 && (st.tool == imgToolCrop || st.rotation != 0) {
						cropPx := st.crop.PixelBounds(iw, ih)
						ui.Row(c.Key("img-editor-dim-pill")).Padding(2, 8).Radius(8).
							Background(ec.pillBg).Border(0.5, ec.pillBorder).Children(func() {
							ui.Text(c, tx.AgentImagePreviewSize(strconv.Itoa(cropPx.Dx()), strconv.Itoa(cropPx.Dy()))).
								FontSize(10.5).FontWeight(500).TextColor(ec.whiteMuted).FontFeatures("tnum").SingleLine()
						})
					}
					a.renderImageEditorStage(c, ec)
				})
			} else {
				a.renderImageEditorStage(c, ec)
			}
			if st.errKind == "save" {
				ui.Row(c.Key("img-editor-err")).Padding(4, 10).Radius(8).Shrink(0).
					Background(ui.RGBA(220, 50, 47, 0.22)).Border(0.5, ui.RGBA(255, 100, 95, 0.50)).Children(func() {
					ui.Text(c, tx.AgentImageEditorSaveFailed()).FontSize(11.5).TextColor(ui.RGB(255, 160, 155)).SingleLine()
				})
			}
			if dockedTextInput {
				a.renderImageEditorDockedTextBar(c, ec)
				return
			}
			optBtnH := a.touchControlSize(c, 26)
			if isPhone {
				optBtnH = 34
			}
			a.renderImageEditorBottomToolbars(c, ec, optBtnH)
		})
	})

	if dialog.Dismissed() {
		if st.textEdit.editingText {
			st.open = true
			st.commitInlineText()
			a.invalidateAllWindows()
		} else if !st.saving {
			a.closeImageEditor()
		} else {
			st.open = true
		}
	}
}
