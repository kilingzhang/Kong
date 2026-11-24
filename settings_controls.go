package main

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// settingsSegmented keeps native keyboard and accessibility semantics with a
// recessed control track and a raised spring-animated active pill.
func settingsSegmented(c *ui.Context, value *int, labels ...string) ui.Element {
	return settingsSegmentedAnim(c, ui.Animation{Spring: ui.SpringOptions{Duration: 250 * time.Millisecond}}, value, labels...)
}

func (a *app) segmented(c *ui.Context, value *int, labels ...string) ui.Element {
	return a.keyedSegmented(c, value, value, labels...)
}

// keyedSegmented renders a segmented control that keeps a stable element key
// separate from the selected index.
func (a *app) keyedSegmented(c *ui.Context, key any, value *int, labels ...string) ui.Element {
	return settingsSegmentedCustom(c, key, motionControlAnim(motionMode(a.motion)), 10, value, labels...)
}

// motionSegmented renders the 4-stop Animation style selector (Snappy, Natural,
// Overdrive, Off) while keeping persisted motionMode integers backward-compatible.
func (a *app) motionSegmented(c *ui.Context, key, label string, minW float32) ui.Element {
	tx := a.tx(c)
	if isPhoneWorkspace(c) {
		w, _ := c.Size()
		_, right, _, left := c.SafeArea()
		minW = min(minW, max(float32(180), w-left-right-88))
	}
	target := a.effectiveSettingsTarget()
	_, _, _, mMotion, mMotionSeg := a.targetSettingsMirrors(target)
	*mMotionSeg = motionToSegmentIndex(motionMode(*mMotion))
	anim := motionControlAnim(motionMode(a.motion))
	return settingsSegmentedCustom(c, key, anim, 5.5, mMotionSeg,
		tx.MotionSnappy(), tx.MotionNatural(), tx.MotionOverdrive(), tx.MotionOff()).
		Label(label).MinWidth(minW).OnChange(func() {
		*mMotion = int(segmentIndexToMotion(*mMotionSeg))
		a.commitSettingsPrefsForTarget(target)
	})
}

func settingsSegmentedAnim(c *ui.Context, anim ui.Animation, value *int, labels ...string) ui.Element {
	return settingsSegmentedCustom(c, value, anim, 10, value, labels...)
}

func settingsSegmentedCustom(c *ui.Context, key any, anim ui.Animation, padX float32, value *int, labels ...string) ui.Element {
	c.Key(key)
	parts := ui.SegmentedBase(c, value, len(labels))
	track := parts.Track
	t := c.Theme()
	touch := usesTouchControls(c)
	_, _, _, _, _, trackColor, segmentColor, _ := settingsSurfacesFor(t)
	trackH := float32(28)
	trackPad := float32(2)
	trackRadius := float32(8)
	segH := float32(24)
	segRadius := float32(6)
	fontSize := float32(12.5)
	if touch {
		trackH = 38
		trackPad = 3
		trackRadius = 10
		segH = 32
		segRadius = 8
		fontSize = 13
	}
	track.Height(trackH).Padding(trackPad).Gap(2).Radius(trackRadius).Background(trackColor).Border(1, t.Text.Alpha(.08))
	if track.Changed() {
		playTouchHapticSelection(c)
	}
	handles := ui.Local(track, "segments", func() []ui.Handle { return make([]ui.Handle, len(labels)) })
	if len(*handles) != len(labels) {
		*handles = make([]ui.Handle, len(labels))
	}
	var position float32
	if motionContextDisabled(c) {
		position = track.Jump("selection", float32(*value))
	} else {
		position = track.AnimateTo("selection", float32(*value), anim)
	}
	track.Children(func() {
		for i, label := range labels {
			c.Key(i)
			b := parts.Segment(i).Bind(&(*handles)[i]).Label(label).
				Height(segH).Padding(0, padX).Radius(segRadius).Center().Grow(1)
			if i != *value && touchHover(c, b) {
				b.Background(t.Text.Alpha(.045))
			} else if i != *value && b.Pressed() {
				b.Background(t.Text.Alpha(.07))
			}
			labelColor := t.Text.Mix(t.TextMuted, .38)
			weight := 400
			if i == *value {
				labelColor = t.Text
				weight = 500
			}
			b.Children(func() {
				txt := ui.Text(c, label).FontSize(fontSize).SingleLine().TextColor(labelColor)
				if weight != 400 {
					txt.FontWeight(weight)
				}
			})
		}
	})
	// Handles resolve committed geometry at paint time without retaining a
	// build-scoped element. Interpolating both edges supports unequal labels.
	track.Draw(func(p *ui.Painter, _ ui.Rect) {
		if len(*handles) == 0 {
			return
		}
		position := max(0, min(position, float32(len(*handles)-1)))
		left := int(math.Floor(float64(position)))
		right := min(left+1, len(*handles)-1)
		a, b := (*handles)[left].Bounds(c), (*handles)[right].Bounds(c)
		f := position - float32(left)
		r := ui.Rect{X: a.X + (b.X-a.X)*f, Y: a.Y, W: a.W + (b.W-a.W)*f, H: a.H}
		rim := t.Text.Alpha(.14)
		if t.Dark {
			rim = t.Text.Alpha(.18)
		}
		p.Shadow(r, segRadius, 0, 1, 2.5, 0, ui.RGBA(0, 0, 0, .14))
		p.Fill(r, segmentColor, segRadius)
		p.Stroke(r, rim, segRadius, .5)
	})
	return track
}

func settingsSwitch(c *ui.Context, value *bool) ui.Element {
	c.Key(value)
	return settingsSwitchKeyed(c, value)
}

func settingsSwitchKeyed(c *ui.Context, value *bool) ui.Element {
	t := c.Theme()
	touch := usesTouchControls(c)
	swW, swH, swR := float32(36), float32(18), float32(9)
	if touch {
		swW, swH, swR = 46, 26, 13
	}
	sw := ui.SwitchBase(c, value).Size(swW, swH).Radius(swR)
	if sw.Changed() {
		playTouchHapticSelection(c)
	}
	var pos, compressed float32
	if motionContextDisabled(c) {
		pos = sw.Jump("thumb", boolToFloat(*value))
		compressed = sw.Jump("thumbCompression", 0)
	} else {
		mode := motionContextMode(c)
		thumbAnim := ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}
		if mode == motionNatural {
			thumbAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 210 * time.Millisecond, Bounce: 0.08, Precision: 0.002}}
		} else if mode == motionOverdrive {
			thumbAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 175 * time.Millisecond, Bounce: 0.22, Precision: 0.002}}
		}
		pos = sw.AnimateTo("thumb", boolToFloat(*value), thumbAnim)
		// Hold a compact thumb during press, then restore its capsule with a damped
		// spring tail after release so interrupted presses reverse smoothly.
		shapeMotion := motionPressReleaseAnim(mode)
		if sw.Pressed() {
			shapeMotion = motionPressDownAnim(mode)
		}
		compressed = sw.AnimateTo("thumbCompression", boolToFloat(sw.Pressed()), shapeMotion)
	}
	offTrack := t.Text.Alpha(.15)
	offRim := t.Text.Alpha(.14)
	if t.Dark {
		offTrack = t.Text.Alpha(.22)
		offRim = t.Text.Alpha(.17)
	}
	sw.Background(offTrack.Mix(t.Accent, pos))
	sw.Draw(func(p *ui.Painter, r ui.Rect) {
		rim := offRim.Mix(t.Accent.Mix(ui.Hex("#ffffff"), .22).Alpha(.35), pos)
		p.Stroke(r, rim, swR, .75)
		var width, height, cx float32
		if touch {
			// iOS-proportioned pill thumb that widens slightly on press before springing back.
			height = 20
			width = 22 + 5*compressed
			travel := swW - 2*3 - width
			cx = r.X + 3 + width/2 + travel*pos
		} else {
			width, height = 19-7*compressed, 13-5*compressed
			cx = r.X + 12 + 12*pos
		}
		knob := ui.Rect{X: cx - width/2, Y: r.Y + swH/2 - height/2, W: width, H: height}
		p.Shadow(knob, height/2, 0, .5, 2.0, 0, ui.RGBA(0, 0, 0, .20))
		p.Fill(knob, ui.Hex("#ffffff"), height/2)
	})
	return sw
}

type selectOption struct {
	Value string
	Label string
}

type phoneSelectSheetState struct {
	sheetOpen   bool
	lastSelOpen bool
}

// settingsSelect draws a cohesive pop-up button with an embedded chevron badge
// and checkmark-aligned menu options. On phone viewports it opens a native-feeling
// spring bottom sheet while preserving SelectBase's RolePopUpButton & OnChange contract.
func settingsSelect(c *ui.Context, selected *string, options []selectOption) ui.Element {
	t := c.Theme()
	_, _, _, _, selectedColor, _, segmentColor, popupColor := settingsSurfacesFor(t)
	sel := ui.SelectBase(c, selected)
	b := sel.Trigger
	if b.Changed() {
		playTouchHapticSelection(c)
	}
	fill := segmentColor
	if t.Dark {
		fill = t.Background.Mix(ui.Hex("#ffffff"), .08)
	}
	if b.Pressed() {
		fill = fill.Mix(t.Text, .07)
	} else if touchHover(c, b) {
		fill = fill.Mix(t.Text, .035)
	}
	ctrlH := workspaceControlSize(c, 26)
	radius := float32(7)
	fontSize := float32(12.5)
	if usesTouchControls(c) {
		ctrlH = max(ctrlH, 40)
		radius = 9
		fontSize = 13.5
	}
	b.Height(ctrlH).Padding(0, 8, 0, 11).Gap(8).Radius(radius).
		Background(fill).Border(1, t.Text.Alpha(.12)).
		TextColor(t.Text).Justify(ui.SpaceBetween).MinWidth(132)
	applyTouchPressScale(c, b, 0.97, c.Preferences().ReduceMotion)
	shownLabel := *selected
	for _, opt := range options {
		if opt.Value == *selected {
			shownLabel = opt.Label
			break
		}
	}
	b.Children(func() {
		ui.Text(c, shownLabel).FontSize(fontSize).SingleLine().Ellipsis("…").TextColor(t.Text).Shrink(1)
		ui.Box(c).Size(18, 18).Radius(5).Shrink(0).Center().Background(t.Text.Alpha(.06)).Children(func() {
			chevronUpDown.standardView(c, t.TextMuted)
		})
	})

	if isPhoneWorkspace(c) {
		st := ui.Local(b, "phone-select-sheet", func() phoneSelectSheetState { return phoneSelectSheetState{} })
		if sel.Open() != st.lastSelOpen {
			st.sheetOpen = sel.Open()
		}
		sheetKey := fmt.Sprintf("settings-select-sheet-%d", b.ID())
		phonePopoverOrSheet(c, sheetKey, b, &st.sheetOpen, shownLabel, popupColor, t.Text.Alpha(.14), nil, func(_ ui.Element, _ bool) {
			ui.Scroll(c.Key("settings-select-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Role(ui.RoleListBox).Children(func() {
					for _, opt := range options {
						item := sel.Item(opt.Value).FillWidth().MinHeight(46).Padding(8, 12).Gap(10).Radius(10).
							AlignItems(ui.Center).Label(opt.Label)
						isCurrent := opt.Value == *selected
						switch {
						case item.Pressed():
							item.Background(t.Text.Alpha(.10))
						case isCurrent:
							item.Background(selectedColor).Border(0.5, t.Accent.Alpha(.35))
						}
						applyTouchPressScale(c, item, 0.985, c.Preferences().ReduceMotion)
						item.Children(func() {
							ui.Box(c).Size(18, 18).Shrink(0).Center().Children(func() {
								if isCurrent {
									checkIcon.standardView(c, t.Accent)
								}
							})
							txt := ui.Text(c, opt.Label).FontSize(14).SingleLine().Ellipsis("…").TextColor(t.Text).Grow(1).MinWidth(0)
							if isCurrent {
								txt.FontWeight(600).TextColor(t.Accent)
							}
						})
					}
				})
			})
		})
		if !st.sheetOpen && sel.Open() {
			sel.SetOpen(false)
		}
		st.lastSelOpen = sel.Open()
		return b
	}

	sel.Popup(func(panel ui.Element) {
		winW, _ := c.Size()
		panel.Margin(4, 0, 0, 0).Padding(4).Radius(9).MaxHeight(320).
			Background(popupColor).Border(1, t.Text.Alpha(.12)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, .22))
		applyAttachedPopoverMotion(c, panel)
		if winW > 32 {
			panel.MaxWidth(max(float32(220), winW-16))
		}
		ui.Scroll(c.Key("settings-select-popup-scroll")).Shrink(1).MinHeight(0).Children(func() {
			for _, opt := range options {
				item := sel.Item(opt.Value).Height(workspaceControlSize(c, 26)).Padding(0, 12, 0, 8).Gap(6).Radius(6).Label(opt.Label)
				switch {
				case item.Highlighted(), opt.Value == *selected:
					item.Background(selectedColor)
				}
				isCurrent := opt.Value == *selected
				item.Children(func() {
					ui.Box(c).Size(12, 12).Shrink(0).Center().Children(func() {
						if isCurrent {
							checkIcon.standardView(c, t.Accent)
						}
					})
					ui.Text(c, opt.Label).FontSize(12.5).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).TextColor(t.Text)
				})
			}
		})
	})
	return b
}

func settingsButtonFill(t *ui.Theme, segmentColor ui.Color, hovered, pressed bool) ui.Color {
	fill := segmentColor
	if t.Dark {
		fill = t.Background.Mix(ui.Hex("#ffffff"), .08)
	}
	if pressed {
		return fill.Mix(t.Text, .08)
	}
	if hovered {
		return fill.Mix(t.Text, .04)
	}
	return fill
}

func settingsButton(c *ui.Context, key string, p uiPalette, label string) ui.Element {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	h := workspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := float32(12.5)
	if usesTouchControls(c) {
		h = max(h, 38)
		padX = 14
		r = 9
		fontSize = 13.5
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(h).Padding(0, padX).Radius(r).Center().Shrink(0)
	b.Background(settingsButtonFill(t, segmentColor, touchHover(c, b), b.Pressed())).Border(1, t.Text.Alpha(.13))
	applyTouchPressScale(c, b, 0.96, c.Preferences().ReduceMotion)
	if b.Clicked() {
		playTouchHapticSelection(c)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).SingleLine().TextColor(p.Text)
	})
	return b
}

// settingsHeaderActionButton renders a compact action button (such as Done or
// Cancel) inside a navigation bar or modal header. On touch viewports it keeps
// a full 44pt accessible hit target while drawing a refined 32pt visual capsule
// inside, preventing boxed buttons from colliding with the header hairline.
func settingsHeaderActionButton(c *ui.Context, key string, p uiPalette, label string) ui.Element {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	if !usesTouchControls(c) {
		return settingsButton(c, key, p, label)
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).
		MinHeight(minTouchTarget).MinWidth(minTouchTarget).Center().Shrink(0)
	fill := settingsButtonFill(t, segmentColor, touchHover(c, b), b.Pressed())
	applyTouchPressScale(c, b, 0.94, c.Preferences().ReduceMotion)
	if b.Clicked() {
		playTouchHapticLight(c)
	}
	b.Children(func() {
		ui.Row(c).Height(32).MinWidth(minTouchTarget).Padding(0, 14).Radius(16).Center().
			Background(fill).Border(0.75, t.Text.Alpha(.13)).Children(func() {
			ui.Text(c, label).FontSize(14).FontWeight(500).SingleLine().TextColor(p.Text)
		})
	})
	return b
}

func settingsPrimaryButton(c *ui.Context, key string, p uiPalette, label string) ui.Element {
	white := ui.Hex("#ffffff")
	h := workspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := float32(12.5)
	if usesTouchControls(c) {
		h = max(h, 40)
		padX = 16
		r = 9
		fontSize = 13.5
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(h).Padding(0, padX).Radius(r).Center().Shrink(0)
	fill := p.Accent
	if b.Pressed() {
		fill = fill.Mix(ui.Hex("#000000"), .12)
	} else if touchHover(c, b) {
		fill = fill.Mix(white, .10)
	}
	b.Background(fill).Border(1, p.Accent.Mix(white, .18))
	applyTouchPressScale(c, b, 0.96, c.Preferences().ReduceMotion)
	if b.Clicked() {
		playTouchHapticMedium(c)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).FontWeight(500).SingleLine().TextColor(p.AccentOnSolid)
	})
	return b
}

func settingsDangerButton(c *ui.Context, key string, p uiPalette, label string) ui.Element {
	t := c.Theme()
	h := workspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := float32(12.5)
	if usesTouchControls(c) {
		h = max(h, 40)
		padX = 16
		r = 9
		fontSize = 13.5
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(h).Padding(0, padX).Radius(r).Center().Shrink(0)
	fill := p.Danger.Alpha(.12)
	border := p.Danger.Alpha(.34)
	fg := p.Danger
	if t.Dark {
		fill = p.Danger.Alpha(.16)
		border = p.Danger.Alpha(.44)
		fg = p.Danger.Mix(ui.Hex("#ffffff"), .18)
	}
	if b.Pressed() {
		fill = p.Danger.Alpha(.26)
	} else if touchHover(c, b) {
		fill = p.Danger.Alpha(.21)
	}
	b.Background(fill).Border(1, border)
	applyTouchPressScale(c, b, 0.96, c.Preferences().ReduceMotion)
	if b.Clicked() {
		playTouchHapticWarning(c)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).FontWeight(500).SingleLine().TextColor(fg)
	})
	return b
}

func settingsIconButton(c *ui.Context, key string, p uiPalette, label string, icon iconRef) ui.Element {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	sz := workspaceControlSize(c, 26)
	r := float32(7)
	if usesTouchControls(c) {
		sz = max(sz, 38)
		r = 9
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).Size(sz, sz).Radius(r).Center().Shrink(0)
	b.Background(settingsButtonFill(t, segmentColor, touchHover(c, b), b.Pressed())).Border(1, t.Text.Alpha(.12))
	applyTouchPressScale(c, b, 0.93, c.Preferences().ReduceMotion)
	if b.Clicked() {
		playTouchHapticSelection(c)
	}
	b.Children(func() {
		icon.standardView(c, p.Text)
	})
	return b
}

func settingsTextField(c *ui.Context, key string, value *string, label, placeholder string, width float32) ui.Element {
	t := c.Theme()
	_, _, cardColor, searchBg, _, _, _, _ := settingsSurfacesFor(t)
	fieldBg := searchBg
	borderCol := t.Text.Alpha(.18)
	if !t.Dark {
		fieldBg = cardColor.Mix(t.Text, .028)
		borderCol = t.Text.Alpha(.20)
	}
	h := workspaceControlSize(c, 28)
	r := float32(7)
	fontSize := float32(12.5)
	if usesTouchControls(c) {
		h = max(h, 40)
		r = 9
		fontSize = 13.5
	}
	in := ui.TextInput(c.Key(key), value).Label(label).Placeholder(placeholder).
		Height(h).Padding(0, 11).Radius(r).FontSize(fontSize).
		Background(fieldBg).Border(1, borderCol).Shrink(1)
	if in.Focused() {
		in.Border(1.25, t.Accent.Alpha(.65))
	}
	if width > 0 {
		in.Width(width).MinWidth(min(width, 160))
	}
	return in
}

type settingsModelEffortPillOpts struct {
	key         string
	engine      string
	modelName   string
	effortLabel string
	isFast      bool
	is1M        bool
	isUltra     bool
	isOpen      bool
	disabled    bool
	fillWidth   bool
	minWidth    float32
	maxWidth    float32
}

// renderSettingsModelEffortPill renders a Settings-styled trigger capsule for the
// shared Model·Effort·Agent popover so Settings surfaces reuse one cohesive control.
func (a *app) renderSettingsModelEffortPill(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	opts settingsModelEffortPillOpts,
) ui.Element {
	combinedLabel := opts.modelName
	if opts.effortLabel != "" {
		combinedLabel = opts.modelName + " · " + opts.effortLabel
	}
	if opts.is1M {
		combinedLabel += " · 1M"
	}
	if opts.isUltra {
		combinedLabel += " · " + tx.ClaudeOptionUltracode()
	}

	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	pill := ui.ButtonBase(c.Key(opts.key)).
		Height(28).Padding(0, 8, 0, 10).Radius(8).Gap(6).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Label(combinedLabel).AccessSelected(opts.isOpen).Disabled(opts.disabled)
	if opts.fillWidth {
		pill.FillWidth()
	} else {
		pill.Shrink(0)
	}
	if opts.minWidth > 0 {
		pill.MinWidth(opts.minWidth)
	}
	if opts.maxWidth > 0 {
		pill.MaxWidth(opts.maxWidth)
	}
	if opts.disabled {
		pill.Opacity(0.55)
	} else {
		applyInteractivePressScale(c, pill, 0.975, 0.95, false)
	}

	fill := settingsButtonFill(t, segmentColor, !opts.disabled && pill.Hovered(), !opts.disabled && pill.Pressed())
	if opts.isOpen && !opts.disabled {
		fill = p.Accent.Alpha(0.10)
		pill.Border(1, p.Accent.Alpha(0.40))
	} else {
		pill.Border(1, t.Text.Alpha(0.12))
	}
	pill.Background(fill).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Grow(1).Children(func() {
			engineBrandIcon(opts.engine).standardView(c, p.Text).Shrink(0)
			ui.Text(c, opts.modelName).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if opts.effortLabel != "" {
				ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).Shrink(0)
				ui.Text(c, opts.effortLabel).FontSize(12).TextColor(tones.Secondary).SingleLine().Shrink(0)
			}
			if opts.is1M {
				ui.Text(c, "1M").FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine().Shrink(0)
			}
			if opts.isUltra {
				ui.Text(c, tx.ClaudeOptionUltracode()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine().Shrink(0)
			}
			if opts.isFast {
				agentBoltIcon.standardView(c, p.Accent).Shrink(0)
			}
		})
		ui.Box(c).Size(16, 16).Radius(4).Shrink(0).Center().Background(t.Text.Alpha(0.06)).Children(func() {
			chevronUpDown.standardView(c, t.TextMuted)
		})
	})
	return pill
}
