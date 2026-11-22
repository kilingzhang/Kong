package main

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// settingsSegmented keeps native keyboard and accessibility semantics with a
// recessed control track and a raised spring-animated active pill.
func settingsSegmented(c *ui.Context, value *int, labels ...string) ui.Element {
	return settingsSegmentedAnim(c, ui.Animation{
		Spring: ui.SpringOptions{Duration: 250 * time.Millisecond},
	}, value, labels...)
}

func (a *app) segmented(c *ui.Context, value *int, labels ...string) ui.Element {
	return a.keyedSegmented(c, value, value, labels...)
}

// keyedSegmented renders a segmented control that keeps a stable element key
// separate from the selected index.
func (a *app) keyedSegmented(c *ui.Context, key any, value *int, labels ...string) ui.Element {
	anim := ui.Animation{Duration: 180 * time.Millisecond, Ease: pixelEaseOut}
	switch motionMode(a.motion) {
	case motionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 250 * time.Millisecond}}
	case motionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.22}}
	}
	return settingsSegmentedCustom(c, key, anim, 10, value, labels...)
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
	a.motionSeg = motionToSegmentIndex(motionMode(a.motion))
	anim := ui.Animation{Duration: 180 * time.Millisecond, Ease: pixelEaseOut}
	switch motionMode(a.motion) {
	case motionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 250 * time.Millisecond}}
	case motionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.22}}
	}
	return settingsSegmentedCustom(c, key, anim, 5.5, &a.motionSeg,
		tx.MotionSnappy(), tx.MotionNatural(), tx.MotionOverdrive(), tx.MotionOff()).
		Label(label).MinWidth(minW).OnChange(func() {
		a.motion = int(segmentIndexToMotion(a.motionSeg))
		a.preferencesChanged()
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
	_, _, _, _, _, trackColor, segmentColor, _ := settingsSurfacesFor(t)
	track.Height(28).Padding(2).Gap(2).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.08))
	handles := ui.Local(track, "segments", func() []ui.Handle { return make([]ui.Handle, len(labels)) })
	if len(*handles) != len(labels) {
		*handles = make([]ui.Handle, len(labels))
	}
	position := track.AnimateTo("selection", float32(*value), anim)
	track.Children(func() {
		for i, label := range labels {
			c.Key(i)
			b := parts.Segment(i).Bind(&(*handles)[i]).Label(label).
				Height(24).Padding(0, padX).Radius(6).Center().Grow(1)
			if i != *value && b.Hovered() {
				b.Background(t.Text.Alpha(.045))
			}
			labelColor := t.Text.Mix(t.TextMuted, .38)
			weight := 400
			if i == *value {
				labelColor = t.Text
				weight = 500
			}
			b.Children(func() {
				txt := ui.Text(c, label).FontSize(12.5).SingleLine().TextColor(labelColor)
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
		p.Shadow(r, 6, 0, 1, 2.5, 0, ui.RGBA(0, 0, 0, .14))
		p.Fill(r, segmentColor, 6)
		p.Stroke(r, rim, 6, .5)
	})
	return track
}

func settingsSwitch(c *ui.Context, value *bool) ui.Element {
	c.Key(value)
	return settingsSwitchKeyed(c, value)
}

func settingsSwitchKeyed(c *ui.Context, value *bool) ui.Element {
	t := c.Theme()
	sw := ui.SwitchBase(c, value).Size(36, 18).Radius(9)
	pos := sw.AnimateWith("thumb", boolToFloat(*value), 140*time.Millisecond, ui.EaseOut)
	// Hold a compact thumb during press, then restore its capsule with a damped
	// spring tail after release so interrupted presses reverse smoothly.
	shapeMotion := ui.Animation{Spring: ui.SpringOptions{Duration: 250 * time.Millisecond}}
	if sw.Pressed() {
		shapeMotion = ui.Animation{Duration: 60 * time.Millisecond, Ease: pixelEaseOut}
	}
	compressed := sw.AnimateTo("thumbCompression", boolToFloat(sw.Pressed()), shapeMotion)
	offTrack := t.Text.Alpha(.15)
	offRim := t.Text.Alpha(.14)
	if t.Dark {
		offTrack = t.Text.Alpha(.22)
		offRim = t.Text.Alpha(.17)
	}
	sw.Background(offTrack.Mix(t.Accent, pos))
	sw.Draw(func(p *ui.Painter, r ui.Rect) {
		rim := offRim.Mix(t.Accent.Mix(ui.Hex("#ffffff"), .22).Alpha(.35), pos)
		p.Stroke(r, rim, 9, .75)
		width, height := 19-7*compressed, 13-5*compressed
		knob := ui.Rect{X: r.X + 12 + 12*pos - width/2, Y: r.Y + 9 - height/2, W: width, H: height}
		p.Shadow(knob, height/2, 0, .5, 1.5, 0, ui.RGBA(0, 0, 0, .18))
		p.Fill(knob, ui.Hex("#ffffff"), height/2)
	})
	return sw
}

type selectOption struct {
	Value string
	Label string
}

// settingsSelect draws a cohesive pop-up button with an embedded chevron badge
// and checkmark-aligned menu options.
func settingsSelect(c *ui.Context, selected *string, options []selectOption) ui.Element {
	t := c.Theme()
	_, _, _, _, selectedColor, _, segmentColor, popupColor := settingsSurfacesFor(t)
	sel := ui.SelectBase(c, selected)
	b := sel.Trigger
	fill := segmentColor
	if t.Dark {
		fill = t.Background.Mix(ui.Hex("#ffffff"), .08)
	}
	if b.Pressed() {
		fill = fill.Mix(t.Text, .07)
	} else if b.Hovered() {
		fill = fill.Mix(t.Text, .035)
	}
	b.Height(workspaceControlSize(c, 26)).Padding(0, 7, 0, 10).Gap(8).Radius(7).
		Background(fill).Border(1, t.Text.Alpha(.12)).
		TextColor(t.Text).Justify(ui.SpaceBetween).MinWidth(132)
	shownLabel := *selected
	for _, opt := range options {
		if opt.Value == *selected {
			shownLabel = opt.Label
			break
		}
	}
	b.Children(func() {
		ui.Text(c, shownLabel).FontSize(12.5).SingleLine().TextColor(t.Text).Shrink(1)
		ui.Box(c).Size(16, 16).Radius(4).Shrink(0).Center().Background(t.Text.Alpha(.06)).Children(func() {
			chevronUpDown.standardView(c, t.TextMuted)
		})
	})
	sel.Popup(func(panel ui.Element) {
		panel.Margin(4, 0, 0, 0).Padding(4).Radius(9).
			Background(popupColor).Border(1, t.Text.Alpha(.12)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, .22))
		for _, opt := range options {
			item := sel.Item(opt.Value).Height(workspaceControlSize(c, 26)).Padding(0, 8).Gap(6).Radius(6).Label(opt.Label)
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
				ui.Text(c, opt.Label).FontSize(12.5).SingleLine().TextColor(t.Text)
			})
		}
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
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(26).Padding(0, 12).Radius(7).Center().Shrink(0)
	b.Background(settingsButtonFill(t, segmentColor, b.Hovered(), b.Pressed())).Border(1, t.Text.Alpha(.13))
	b.Children(func() {
		ui.Text(c, label).FontSize(12.5).SingleLine().TextColor(p.Text)
	})
	return b
}

func settingsPrimaryButton(c *ui.Context, key string, p uiPalette, label string) ui.Element {
	white := ui.Hex("#ffffff")
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(26).Padding(0, 12).Radius(7).Center().Shrink(0)
	fill := p.Accent
	if b.Pressed() {
		fill = fill.Mix(ui.Hex("#000000"), .12)
	} else if b.Hovered() {
		fill = fill.Mix(white, .10)
	}
	b.Background(fill).Border(1, p.Accent.Mix(white, .18))
	b.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(500).SingleLine().TextColor(p.AccentOnSolid)
	})
	return b
}

func settingsDangerButton(c *ui.Context, key string, p uiPalette, label string) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(26).Padding(0, 12).Radius(7).Center().Shrink(0)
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
	} else if b.Hovered() {
		fill = p.Danger.Alpha(.21)
	}
	b.Background(fill).Border(1, border)
	b.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(500).SingleLine().TextColor(fg)
	})
	return b
}

func settingsIconButton(c *ui.Context, key string, p uiPalette, label string, icon iconRef) ui.Element {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	b := ui.ButtonBase(c.Key(key)).Label(label).Size(26, 26).Radius(7).Center().Shrink(0)
	b.Background(settingsButtonFill(t, segmentColor, b.Hovered(), b.Pressed())).Border(1, t.Text.Alpha(.12))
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
	in := ui.TextInput(c.Key(key), value).Label(label).Placeholder(placeholder).
		Height(28).Padding(0, 10).Radius(7).FontSize(12.5).
		Background(fieldBg).Border(1, borderCol).Shrink(1)
	if width > 0 {
		in.Width(width).MinWidth(min(width, 160))
	}
	return in
}
