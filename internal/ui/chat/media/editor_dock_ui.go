package media

import (
	"math"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/imageeditor"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// editorRoom is where the parts of the editor stand in the window as it is.
type editorRoom struct {
	// phone has the editor fill a small window, and docked has the text being
	// typed stand in a bar over the keyboard, not on the picture.
	phone, docked bool
	around        ui.Insets
	winW, panelW  float32
	// headH is the height of the bar at the top, and margin the room around the
	// picture, which shows shownW by shownH.
	headH, margin, shownW, shownH float32
	// ownW and ownH are the picture's own size, zero while it loads.
	ownW, ownH int
}

func (ctr *Controller) editorRoom() editorRoom {
	st, vp := &ctr.Editor, ctr.host.Viewport()
	btn, foot := kit.WorkspaceControlSize(30), max(vp.SafeBottom, vp.HWBottom)
	r := editorRoom{winW: vp.WindowW, margin: 12}
	r.phone = vp.IsCompact() || r.winW < 620 || !ctr.host.IsDesktopPlatform() && r.winW < 760
	r.docked = st.TextEdit.EditingText && (r.phone || vp.KeyboardOpen)

	var mostW, mostH float32
	if r.phone {
		r.around = ui.Insets{Top: max(float32(6), vp.SafeTop+4), Right: vp.SafeRight, Bottom: foot, Left: vp.SafeLeft}
		if foot == 0 {
			r.around.Bottom = 4
		}
		r.headH = 44
		dock := float32(112)
		if r.docked {
			dock = 98
		}
		left := vp.WindowH - r.around.Top - r.around.Bottom - r.headH - dock
		if left < 220 {
			r.margin = 6
		}
		mostW = max(float32(160), r.winW-r.around.Left-r.around.Right-12-r.margin*2)
		mostH = max(float32(96), left-16-r.margin*2)
	} else {
		r.around = ui.Insets{Top: max(float32(12), vp.SafeTop+8), Right: max(float32(12), vp.SafeRight+8), Bottom: max(float32(12), foot+8), Left: max(float32(12), vp.SafeLeft+8)}
		r.headH = max(float32(38), btn+8)
		dock := btn*2 + 44
		if r.docked {
			dock = 104
		}
		mostW = max(float32(220), r.winW-r.around.Left-r.around.Right-24-r.margin*2)
		mostH = max(float32(160), vp.WindowH-r.around.Top-r.around.Bottom-r.headH-dock-36-r.margin*2)
	}

	if st.WorkingRGBA != nil {
		r.ownW, r.ownH = st.WorkingRGBA.Bounds().Dx(), st.WorkingRGBA.Bounds().Dy()
	}
	r.shownW, r.shownH = min(mostW, 420), min(mostH, 280)
	if w, h := float32(r.ownW), float32(r.ownH); w > 0 && h > 0 {
		fit := min(1, mostW/w, mostH/h)
		r.shownW = max(1, float32(math.Round(float64(w*fit))))
		r.shownH = max(1, float32(math.Round(float64(h*fit))))
	}
	r.panelW = min(max(r.shownW+r.margin*2, min(mostW+r.margin*2, 560)), max(280, r.winW-vp.SafeLeft-vp.SafeRight-24))
	return r
}

// leaveEditor is what Escape and a press beside the editor do: text being typed
// is done first, and what is being saved is waited for.
func (ctr *Controller) leaveEditor() {
	st := &ctr.Editor
	switch {
	case st.TextEdit.EditingText:
		st.commitInlineText()
	case !st.Saving:
		ctr.CloseEditor()
	}
}

// RenderEditorOverlayForWindow renders the active image editor dialog in the target host window.
func (ctr *Controller) RenderEditorOverlayForWindow(p kit.Palette, inSettingsWindow bool) {
	st := &ctr.Editor
	open := overlay(func() bool { return st.Open && ctr.shownHere(st.InSettingsWindow, inSettingsWindow) }, ctr.leaveEditor)
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		ed := editorView{Controller: ctr, p: p, tx: ctr.host.Tx(), st: st, room: ui.NewMemo(live.Of(ctr.editorRoom)).Get, btn: kit.WorkspaceControlSize(30), touch: kit.UsesTouchControls()}
		around := func() s.Attr {
			in := ed.room().around
			return s.Padding(in.Top, in.Right, in.Bottom, in.Left)
		}
		// Beside the picture, whose crop handles and pens start at its own edge.
		aside := kit.BackSwipe{Edge: editorSwipeEdge, Only: func(_, _ float32) bool { return ed.room().phone && st.untouched() }, Back: func() {
			kit.PlayTouchHapticLight()
			ctr.CloseEditor()
		}}.Follow(panel)
		backdrop.Style(live.Style(func() s.Attr {
			if ed.room().phone {
				return s.Background(s.RGBA(8, 9, 13, 1-aside.Gone()))
			}
			return s.Of(s.Background(s.RGBA(8, 9, 13, 0.88)), around())
		}))
		panel.Label(ed.tx.AgentImageEditorTitle()).Style(s.Align(s.Center), live.Style(func() s.Attr {
			r := ed.room()
			if r.phone {
				return s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Gap(6), s.Background(s.RGB(8, 9, 13)), around())
			}
			return s.Of(s.Width(r.panelW), s.MaxWidth(s.Percent(98)), s.Gap(10))
		}))
		if ed.touch {
			// The focus stays on it, not in a field, whose keyboard would come up.
			panel.TabStop(false).FocusRing(false)
			defer panel.Focus()
		}
		ed.shortcuts()
		live.From(func() bool { return ed.room().phone }, ed.parts)
	})
}

// parts are the editor's bars and the picture between them.
func (ed editorView) parts(phone bool) {
	st, tx := ed.st, ed.tx
	ed.head(phone)
	if phone {
		ui.Column().Key("img-editor-stage-wrap").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
			live.Show(func() bool {
				r := ed.room()
				return !r.docked && r.ownW > 0 && r.ownH > 0 && (st.Tool == imageeditor.ToolCrop || st.Rotation != 0)
			}, func() {
				ui.Row().Key("img-editor-dim-pill").Style(s.Padding(2, 8), s.Radius(8), s.Background(editorPill), s.BorderWidth(0.5), s.BorderColor(editorLine)).
					Children(func() { ed.cropSize(s.FontWeight(kit.WeightMedium)) })
			})
			ed.stage()
		})
	} else {
		ed.stage()
	}
	live.Show(func() bool { return st.errKind == "save" }, func() {
		ui.Row().Key("img-editor-err").Style(s.Padding(4, 10), s.Radius(8), s.NoShrink(true), s.Background(s.RGBA(220, 50, 47, 0.22)), s.BorderWidth(0.5), s.BorderColor(s.RGBA(255, 100, 95, 0.50))).Children(func() {
			ui.Text(tx.AgentImageEditorSaveFailed()).Style(s.FontSize(kit.FontLabel), s.TextColor(s.RGB(255, 160, 155)), s.SingleLine(true))
		})
	})
	live.Show(func() bool { return ed.room().docked }, func() { ed.typingBar(phone) }, func() {
		if phone {
			ed.phoneTools()
		} else {
			ed.tools()
		}
	})
}

// cropSize is how large the picture is as it is cropped.
func (ed editorView) cropSize(look s.Attr) {
	ui.Text(live.Of(func() string {
		r := ed.room()
		px := ed.st.Crop.PixelBounds(r.ownW, r.ownH)
		return ed.tx.AgentImagePreviewSize(strconv.Itoa(px.Dx()), strconv.Itoa(px.Dy()))
	})).Style(s.FontSize(kit.FontCaption), s.TextColor(editorMuted), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true), look)
}

// typingBar holds the text being typed, over the keyboard.
func (ed editorView) typingBar(phone bool) {
	st, tx := ed.st, ed.tx
	bar := ui.Column().Key("img-editor-kb-dock").Style(s.Width(s.Fill), s.Gap(4), s.Padding(4, 0, 4, 0), s.NoShrink(true), s.Background(s.RGB(18, 19, 24)), s.BorderColor(editorLine), s.BorderWidth(0.5, 0, 0, 0))
	if !phone {
		bar.Style(s.Radius(12), s.BorderWidth(0.5))
	}
	bar.Children(func() {
		sideways("img-editor-kb-style-scroll", 38, func() {
			ui.Row().Key("img-editor-options").Style(s.Padding(3, 10), s.Gap(5), s.Align(s.Center)).Children(func() { ed.styles(32, true) })
		})
		ui.Row().Key("img-editor-inline-text-wrap").Style(s.Width(s.Fill), s.Height(46), s.Padding(4, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.ButtonBase().Key("img-editor-inline-text-cancel").Label(tx.AgentImageEditorCancel()).
				Style(s.Width(36), s.Height(36), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(s.RGBA(255, 255, 255, 0.10))).
				OnClick(func() {
					kit.PlayTouchHapticSelection()
					st.cancelInlineText()
				}).
				Children(func() { kit.CloseIcon.StandardView(editorMuted) })
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(38), s.Padding(0, 10), s.Radius(10), s.Align(s.Center), s.Background(s.RGBA(255, 255, 255, 0.10)),
				s.BorderWidth(1.25), s.BorderColor(live.Of(func() s.Color { return imageeditor.ColorAt(st.ColorIdx).Alpha(0.85) }))).
				Children(func() { ed.typedText(kit.FontHeading) })
			ok := ui.ButtonBase().Key("img-editor-inline-text-ok").Label(tx.AgentImageEditorTextConfirm()).Tooltip(tx.AgentImageEditorTextConfirm()).
				Style(s.Width(44), s.Height(36), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(ed.p.Accent)).
				OnClick(func() {
					kit.PlayTouchHapticSelection()
					st.commitInlineText()
				})
			kit.ApplyTouchPressScale(ok, 0.94, false)
			ok.Children(func() { kit.CheckIcon.StandardView(s.RGB(255, 255, 255)) })
		})
	})
}

// typedText is the field of the text being typed.
func (ed editorView) typedText(size float32) {
	st := ed.st
	hint := live.Read(func() string {
		if st.TextEdit.EditingTextKind == imageeditor.ToolCallout {
			return ed.tx.AgentImageEditorCalloutPlaceholder()
		}
		return ed.tx.AgentImageEditorTextPlaceholder()
	})
	in := ui.TextInputBase(live.Field(func() *string { return &st.TextEdit.textDraft })).Placeholder(hint).OnSubmit(st.commitInlineText)
	in.OnTextKey(func(k ui.TextKey) bool {
		if k.Key != ui.KeyEscape {
			return false
		}
		st.cancelInlineText()
		return true
	})
	in.Key("img-editor-inline-text-in").Label(hint).AutoFocus().Style(s.Grow(1), s.MinWidth(0), s.FontSize(size), s.TextColor(editorWhite), s.PlaceholderColor(editorMuted),
		s.CaretColor(live.Of(func() s.Color { return imageeditor.ColorAt(st.ColorIdx) })))
}

// sideways is a bar of a phone that scrolls when it is wider than the screen.
func sideways(key string, height float32, bar func()) {
	ui.ScrollView().Key(key).Style(s.Overflow(s.ScrollX), s.Width(s.Fill), s.Height(height), s.NoShrink(true)).Children(bar)
}

// options are the settings of the tool in hand.
func (ed editorView) options(size float32) {
	st := ed.st
	live.From(func() imageeditor.Tool {
		if st.Tool == imageeditor.ToolMosaic || st.Tool == imageeditor.ToolCrop {
			return st.Tool
		}
		return imageeditor.ToolBrush
	}, func(tool imageeditor.Tool) {
		switch tool {
		case imageeditor.ToolMosaic:
			ed.mosaicOptions(size)
		case imageeditor.ToolCrop:
			ed.cropOptions(size)
		default:
			ed.styles(size, false)
		}
	})
}

func (ed editorView) mosaicOptions(size float32) {
	st, tx := ed.st, ed.tx
	for i, label := range [...]string{tx.AgentImageEditorSizeSmall(), tx.AgentImageEditorSizeMedium(), tx.AgentImageEditorSizeLarge()} {
		on := func() bool { return st.SizeIdx == i }
		ed.button(toolButton{key: "img-editor-mosaic-size-" + strconv.Itoa(i), label: label, size: size, on: on, run: func() { st.SizeIdx = i }}, func() {
			dot := [...]float32{6, 10, 14}[i]
			ui.Box().Style(s.Width(dot), s.Height(dot), s.Radius(2.5), s.Background(tint(on, ed.p.Accent, editorWhite)))
		})
	}
}

func (ed editorView) cropOptions(size float32) {
	st, tx := ed.st, ed.tx
	word := func(key, label string, on, off func() bool, pressed float32, color func() s.Color, run func()) {
		ui.ButtonBase().Key(key).Label(label).Tooltip(label).Disabled(live.Of(off)).
			Style(s.Height(size), s.Padding(0, 11), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), ed.fills(on, 0.10, pressed)).
			OnClick(func() {
				kit.PlayTouchHapticSelection()
				run()
			}).
			Children(func() {
				ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(color), s.SingleLine(true))
			})
	}
	for _, shape := range []struct {
		aspect     imageeditor.CropAspect
		key, label string
	}{
		{imageeditor.CropFree, "free", tx.AgentImageEditorCropFree()},
		{imageeditor.Crop1x1, "1x1", "1:1"},
		{imageeditor.Crop4x3, "4x3", "4:3"},
		{imageeditor.Crop16x9, "16x9", "16:9"},
	} {
		on := func() bool { return st.cropAspect == shape.aspect }
		word("img-editor-aspect-"+shape.key, shape.label, on, live.Just(false), 0.18, tint(on, editorWhite, editorMuted), func() { st.applyCropAspect(shape.aspect) })
	}
	separator(14)
	whole := func() bool { return st.Crop.IsFull() }
	word("img-editor-crop-reset", tx.AgentImageEditorCropReset(), live.Just(false), whole, 0.10, tint(whole, editorDim, editorWhite), func() {
		st.pushUndo()
		st.Crop, st.cropAspect = imageeditor.FullNormRect(), imageeditor.CropFree
	})
}

// editorTool is one of the tools, with a shorter name for the phone.
type editorTool struct {
	tool              imageeditor.Tool
	key, label, short string
	icon              kit.IconRef
}

func (ed editorView) allTools() []editorTool {
	tx := ed.tx
	return []editorTool{
		{imageeditor.ToolBrush, "brush", tx.AgentImageEditorToolBrush(), tx.AgentImageEditorToolBrush(), kit.ImgEditBrushIcon},
		{imageeditor.ToolRect, "rect", tx.AgentImageEditorToolRect(), tx.AgentImageEditorToolRectShort(), kit.ImgEditRectIcon},
		{imageeditor.ToolArrow, "arrow", tx.AgentImageEditorToolArrow(), tx.AgentImageEditorToolArrow(), kit.ImgEditArrowIcon},
		{imageeditor.ToolStep, "step", tx.AgentImageEditorToolStep(), tx.AgentImageEditorToolStepShort(), kit.ImgEditStepIcon},
		{imageeditor.ToolCallout, "callout", tx.AgentImageEditorToolCallout(), tx.AgentImageEditorToolCalloutShort(), kit.ImgEditCalloutIcon},
		{imageeditor.ToolText, "text", tx.AgentImageEditorToolText(), tx.AgentImageEditorToolText(), kit.ImgEditTextIcon},
		{imageeditor.ToolMosaic, "mosaic", tx.AgentImageEditorToolMosaic(), tx.AgentImageEditorToolMosaic(), kit.ImgEditMosaicIcon},
		{imageeditor.ToolCrop, "crop", tx.AgentImageEditorToolCrop(), tx.AgentImageEditorToolCrop(), kit.ImgEditCropIcon},
	}
}

func (ed editorView) take(tool imageeditor.Tool) {
	st := ed.st
	st.commitInlineText()
	st.Tool = tool
	if !imageeditor.IsSelectableAnnotationKind(tool) {
		st.TextEdit.selectedTextIdx = -1
	}
}

// cannotTurn tells that there is no picture to turn, or not any more.
func (ed editorView) cannotTurn() bool {
	return ed.st.Loading || ed.st.Saving || ed.st.WorkingRGBA == nil
}

func (ed editorView) saving() bool { return ed.st.Saving }

func (ed editorView) phoneTools() {
	st, tx := ed.st, ed.tx
	button := func(key, label, short string, icon kit.IconRef, on, off func() bool, color func() s.Color, run func()) {
		btn := ui.ButtonBase().Key(key).Label(label).Disabled(live.Of(off)).
			Style(s.Direction(s.Vertical), s.MinWidth(48), s.Height(50), s.Padding(4, 6), s.Radius(11), s.Align(s.Center), s.Justify(s.Center), s.Gap(3), s.NoShrink(true),
				s.Pressed(s.Background(s.RGBA(255, 255, 255, 0.16))), kit.Holds(on, s.Background(ed.p.Accent.Alpha(0.28)), s.BorderWidth(0.75), s.BorderColor(ed.p.Accent.Alpha(0.72)))).
			OnClick(func() {
				kit.PlayTouchHapticSelection()
				run()
			})
		kit.ApplyTouchPressScale(btn, 0.93, false)
		btn.Children(func() {
			icon.StandardView(color)
			ui.Text(short).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(color), s.SingleLine(true))
		})
	}
	ui.Column().Key("img-editor-mobile-dock").Style(s.Width(s.Fill), s.Gap(4), s.Padding(4, 0, 2, 0), s.NoShrink(true), s.Background(s.RGB(14, 15, 20)), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(editorLine)).Children(func() {
		sideways("img-editor-opt-scroll", 42, func() {
			ui.Row().Key("img-editor-options").Style(s.Padding(4, 10), s.Gap(5), s.Align(s.Center)).Children(func() { ed.options(34) })
		})
		sideways("img-editor-tool-scroll", 58, func() {
			ui.Row().Key("img-editor-toolbar").Style(s.Padding(4, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
				for _, t := range ed.allTools() {
					on := func() bool { return st.Tool == t.tool }
					button("img-editor-tool-"+t.key, t.label, t.short, t.icon, on, ed.saving, tint(on, editorWhite, editorMuted), func() { ed.take(t.tool) })
				}
				separator(24)
				button("img-editor-rotate", tx.AgentImageEditorRotate(), tx.AgentImageEditorRotateShort(), kit.ImgEditRotateIcon, live.Just(false), ed.cannotTurn, tint(ed.cannotTurn, editorDim, editorWhite), st.rotate90CW)
			})
		})
	})
}

func (ed editorView) tools() {
	st := ed.st
	pill := s.Of(s.Align(s.Center), s.Wrap(true), s.Background(editorPill), s.BorderWidth(0.5), s.BorderColor(editorLine))
	ui.Row().Key("img-editor-options").Style(pill, s.Padding(4, 8), s.Radius(11), s.Gap(6)).Children(func() { ed.options(kit.WorkspaceControlSize(26)) })
	ui.Row().Key("img-editor-toolbar").Style(pill, s.Padding(4, 6), s.Radius(12), s.Gap(4)).Children(func() {
		for _, t := range ed.allTools() {
			on := func() bool { return st.Tool == t.tool }
			ed.button(toolButton{key: "img-editor-tool-" + t.key, label: t.label, size: ed.btn, on: on, off: ed.saving, run: func() { ed.take(t.tool) }},
				func() { t.icon.StandardView(tint(on, editorWhite, editorMuted)) })
		}
		separator(18)
		ed.button(toolButton{key: "img-editor-rotate", label: ed.tx.AgentImageEditorRotate(), size: ed.btn, off: ed.cannotTurn, run: st.rotate90CW},
			func() { kit.ImgEditRotateIcon.StandardView(tint(ed.cannotTurn, editorDim, editorWhite)) })
		ed.history(ed.btn)
	})
}
