package kit

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

func SettingsSegmentedCustom(c *ui.Context, key any, anim ui.Animation, padX float32, value *int, labels ...string) ui.Element {
	return SegmentedControlBase(c, key, anim, padX, true, value, labels...)
}

func SegmentedControlBase(c *ui.Context, key any, anim ui.Animation, padX float32, growDesktop bool, value *int, labels ...string) ui.Element {
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	var room segmentedRoom
	sizing := segmentedSizing{
		track: func(track ui.Element) {
			if !growDesktop {
				track.Shrink(0)
			}
		},
		seg: func(i int, b ui.Element) { b.Shrink(0) },
	}
	if growDesktop || touch {
		need := segmentedNeedFor(c, segmentedMetricsFor(touch), padX, labels)
		sizing.track = func(track ui.Element) {
			if !growDesktop {
				track.Shrink(0)
			}
			avail := track.LayoutBounds().W
			if last := ui.Local(track, "need", func() float32 { return 0 }); *last != need.sum {
				*last, avail = need.sum, 0 // it was as wide as other labels
			}
			if avail <= 0 {
				w, _ := c.Size()
				_, right, _, left := c.SafeArea()
				avail = w - left - right - 64
			}
			room = need.in(avail)
		}
		sizing.seg = func(i int, b ui.Element) {
			b.Grow(1)
			b.Padding(0, room.padX)
			if room.whole {
				b.MinWidth(need.labels[i]*room.scale + 2*room.padX)
			}
		}
		sizing.scale = func() float32 { return room.scale }
		sizing.drawn = func(w float32) {
			if need.in(w) != room {
				c.Invalidate()
			}
		}
	}
	return segmentedControl(c, key, anim, padX, value, labels, sizing)
}

// segmentedNeed is what the labels of a control with equal segments need, so
// that a long one is not cut while a short one has room to spare.
type segmentedNeed struct {
	labels            []float32
	sum, chrome, padX float32
}

func segmentedNeedFor(c *ui.Context, m segmentedMetrics, padX float32, labels []string) segmentedNeed {
	need := segmentedNeed{labels: make([]float32, len(labels)), padX: padX}
	need.chrome = 2*m.trackPad + 2*float32(max(0, len(labels)-1))
	for i, label := range labels {
		w, _ := c.MeasureText(0, ui.Span{Text: label, Size: m.fontSize, Weight: WeightMedium})
		need.labels[i] = float32(math.Ceil(float64(w)))
		need.sum += need.labels[i]
	}
	return need
}

// segmentedRoom is the room beside each label, and whether every label is whole
// with it.
type segmentedRoom struct {
	padX, scale float32 // scale is of the letters
	whole       bool
}

// in is the room that a control as wide as avail has, which gives up some of it
// before it cuts a label.
func (n segmentedNeed) in(avail float32) segmentedRoom {
	const tight, small = 4, FontCaption / FontBody
	pad := min(n.padX, tight)
	for _, room := range [...]segmentedRoom{{n.padX, 1, true}, {pad, 1, true}, {pad, small, true}} {
		if n.chrome+n.sum*room.scale+2*room.padX*float32(len(n.labels)) <= avail+.5 {
			return room
		}
	}
	return segmentedRoom{padX: pad, scale: small}
}

// segmentedSizing says how wide a segmented control's track and each of its
// segments are.
type segmentedSizing struct {
	track func(ui.Element)
	seg   func(int, ui.Element)
	drawn func(width float32) // hears how wide the track came out, if set
	scale func() float32      // of the letters, if set
}

// segmentedMetrics are a segmented control's sizes, larger for fingers.
type segmentedMetrics struct {
	trackH, trackPad, trackRadius float32
	segH, segRadius, fontSize     float32
}

func segmentedMetricsFor(touch bool) segmentedMetrics {
	if touch {
		return segmentedMetrics{trackH: 34, trackPad: 3, trackRadius: 9, segH: 28, segRadius: 7, fontSize: FontBody}
	}
	return segmentedMetrics{trackH: 28, trackPad: 2, trackRadius: 8, segH: 24, segRadius: 6, fontSize: FontBody}
}

// SegmentedFitOpts place a SegmentedControlFit.
type SegmentedFitOpts struct {
	Key  any
	Anim ui.Animation
	// PadX is the room on each side of a label.
	PadX float32
	// Avail is the width the control has; 0 sizes it to its labels.
	Avail float32
	// Edge is the opaque color around the control, which the edge of a
	// control too wide for Avail fades into while labels hide past it.
	Edge ui.Color
}

// SegmentedControlFit is a segmented control that shows every label whole:
// on a touch screen equal segments across the width while the longest
// label fits one, else segments as wide as their labels spread across it;
// with a pointer segments as wide as their labels. When even that is wider
// than the room it has, the control scrolls sideways.
func SegmentedControlFit(c *ui.Context, o SegmentedFitOpts, value *int, labels ...string) ui.Element {
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	m := segmentedMetricsFor(touch)
	widths := make([]float32, len(labels))
	widest, sum := float32(0), float32(0)
	for i, label := range labels {
		w, _ := c.MeasureText(0, ui.Span{Text: label, Size: m.fontSize, Weight: WeightMedium})
		widths[i] = float32(math.Ceil(float64(w))) + 2*o.PadX + 1
		widest = max(widest, widths[i])
		sum += widths[i]
	}
	n := float32(len(labels))
	chrome := 2*m.trackPad + 2*max(0, n-1) + 2
	avail := o.Avail
	fill := func(track ui.Element) { track.FillWidth().MinWidth(0) }
	// A track as wide as its segments, not stretched by its parent.
	natural := segmentedSizing{
		track: func(track ui.Element) { track.Shrink(0).AlignSelf(ui.Start) },
		seg:   func(_ int, b ui.Element) { b.Shrink(0) },
	}
	switch {
	case touch && (avail <= 0 || widest*n+chrome <= avail):
		return segmentedControl(c, o.Key, o.Anim, o.PadX, value, labels, segmentedSizing{
			track: fill, seg: func(_ int, b ui.Element) { b.Grow(1) },
		})
	case touch && sum+chrome <= avail:
		return segmentedControl(c, o.Key, o.Anim, o.PadX, value, labels, segmentedSizing{
			track: fill, seg: func(i int, b ui.Element) { b.Basis(widths[i]).Grow(1) },
		})
	case avail <= 0 || sum+chrome <= avail:
		return segmentedControl(c, o.Key, o.Anim, o.PadX, value, labels, natural)
	}
	var track ui.Element
	scr := ui.ScrollHorizontal(c.Key(fmt.Sprintf("%v-scroll", o.Key))).FillWidth().MinWidth(0)
	pos := ui.Local(scr, "pos", func() ui.ScrollState { return ui.ScrollState{} })
	scr.TrackScroll(pos).Children(func() {
		track = segmentedControl(c, o.Key, o.Anim, o.PadX, value, labels, natural)
	})
	if o.Edge.A > 0 {
		FadeStripEdges(scr, pos, o.Edge)
	}
	return track
}

// FadeStripEdges fades what a sideways scrolling strip hides past its ends into
// edge, the color behind it, so it reads as one that scrolls.
func FadeStripEdges(strip ui.Element, pos *ui.ScrollState, edge ui.Color) {
	strip.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if hidden := pos.MaxX - pos.X; hidden > 1 {
			const w = 32
			p.FillGradient(ui.Rect{X: r.X + r.W - w, Y: r.Y, W: w, H: r.H}, ui.LinearGradient{
				From: edge.Alpha(0), To: edge.Alpha(min(1, hidden/w)), Angle: 90,
			}, 0)
		}
		if pos.X > 1 {
			const w = 24
			p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, ui.LinearGradient{
				From: edge.Alpha(min(1, pos.X/w)), To: edge.Alpha(0), Angle: 90,
			}, 0)
		}
	})
}

// segmentedControl builds a segmented control sized as sizing says.
func segmentedControl(c *ui.Context, key any, anim ui.Animation, padX float32, value *int, labels []string, sizing segmentedSizing) ui.Element {
	c.Key(key)
	parts := ui.SegmentedBase(c, value, len(labels))
	track := parts.Track
	t := c.Theme()
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	_, _, _, _, _, trackColor, segmentColor, _ := SettingsSurfacesFor(t)
	m := segmentedMetricsFor(touch)
	segH, segRadius, fontSize := m.segH, m.segRadius, m.fontSize
	track.Height(m.trackH).Padding(m.trackPad).Gap(2).Radius(m.trackRadius).Background(trackColor)
	if !touch {
		track.Border(1, t.Text.Alpha(.08))
	}
	sizing.track(track)
	if sizing.scale != nil {
		fontSize *= sizing.scale()
	}
	if track.Changed() {
		PlayTouchHapticSelection(c)
	}
	handles := ui.Local(track, "segments", func() []ui.Handle { return make([]ui.Handle, len(labels)) })
	trackAt := ui.Local(track, "track", func() ui.Handle { return ui.Handle{} })
	track.Bind(trackAt)
	if len(*handles) != len(labels) {
		*handles = make([]ui.Handle, len(labels))
	}
	var position float32
	if MotionContextDisabled(c) {
		position = track.Jump("selection", float32(*value))
	} else {
		position = track.AnimateTo("selection", float32(*value), anim)
	}
	track.Children(func() {
		for i, label := range labels {
			c.Key(i)
			b := parts.Segment(i).Bind(&(*handles)[i]).Label(label).
				Height(segH).Padding(0, padX).Radius(segRadius).Center()
			sizing.seg(i, b)
			if i != *value && TouchHover(c, b) {
				b.Background(t.Text.Alpha(.045))
			} else if i != *value && b.Pressed() {
				b.Background(t.Text.Alpha(.07))
			}
			ApplyHoverColorTransition(c, b)
			labelColor := t.Text.Mix(t.TextMuted, .38)
			weight := WeightRegular
			if i == *value {
				labelColor = t.Text
				weight = WeightMedium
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
	track.Draw(func(p *ui.Painter, box ui.Rect) {
		if sizing.drawn != nil {
			sizing.drawn(box.W)
		}
		if len(*handles) == 0 {
			return
		}
		position := max(0, min(position, float32(len(*handles)-1)))
		left := int(math.Floor(float64(position)))
		right := min(left+1, len(*handles)-1)
		a, b := (*handles)[left].Bounds(c), (*handles)[right].Bounds(c)
		f := position - float32(left)
		// Bounds are places in the window, and box is where the track is
		// drawn: elsewhere while a page moves as one cached picture.
		in := trackAt.Bounds(c)
		r := ui.Rect{X: box.X + a.X - in.X + (b.X-a.X)*f, Y: box.Y + a.Y - in.Y, W: a.W + (b.W-a.W)*f, H: a.H}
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

func SettingsSwitch(c *ui.Context, value *bool) ui.Element {
	c.Key(value)
	return SettingsSwitchKeyed(c, value)
}

func SettingsSwitchKeyed(c *ui.Context, value *bool) ui.Element {
	t := c.Theme()
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	swW, swH, swR := float32(36), float32(18), float32(9)
	if touch {
		swW, swH, swR = 46, 26, 13
	}
	sw := ui.SwitchBase(c, value).Size(swW, swH).Radius(swR)
	if sw.Changed() {
		PlayTouchHapticSelection(c)
	}
	var pos, compressed float32
	if MotionContextDisabled(c) {
		pos = sw.Jump("thumb", BoolToFloat(*value))
		compressed = sw.Jump("thumbCompression", 0)
	} else {
		mode := MotionContextMode(c)
		thumbAnim := ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}
		if mode == MotionNatural {
			thumbAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 210 * time.Millisecond, Bounce: 0.08, Precision: 0.002}}
		} else if mode == MotionOverdrive {
			thumbAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 175 * time.Millisecond, Bounce: 0.22, Precision: 0.002}}
		}
		pos = sw.AnimateTo("thumb", BoolToFloat(*value), thumbAnim)
		// Hold a compact thumb during press, then restore its capsule with a damped
		// spring tail after release so interrupted presses reverse smoothly.
		shapeMotion := MotionPressReleaseAnim(mode)
		if sw.Pressed() {
			shapeMotion = MotionPressDownAnim(mode)
		}
		compressed = sw.AnimateTo("thumbCompression", BoolToFloat(sw.Pressed()), shapeMotion)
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

type SelectOption struct {
	Value string
	Label string
}

type phoneSelectSheetState struct {
	sheetOpen   bool
	lastSelOpen bool
}

// SettingsSelectOptions lets a caller show a placeholder for an empty selection
// and open or dismiss the same picker from another control.
type SettingsSelectOptions struct {
	Placeholder string
	Open        *bool
}

// SettingsSelect draws a cohesive pop-up button with an embedded chevron badge
// and checkmark-aligned menu options. On phone viewports it opens a native-feeling
// spring bottom sheet while preserving SelectBase's RolePopUpButton & OnChange contract.
func SettingsSelect(c *ui.Context, selected *string, options []SelectOption, opts ...SettingsSelectOptions) ui.Element {
	var cfg SettingsSelectOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := SettingsSurfacesFor(t)
	sel := ui.SelectBaseOpen(c, selected, cfg.Open)
	b := sel.Trigger
	if b.Changed() {
		PlayTouchHapticSelection(c)
	}
	shownLabel := *selected
	if shownLabel == "" {
		shownLabel = cfg.Placeholder
	}
	for _, opt := range options {
		if opt.Value == *selected {
			shownLabel = opt.Label
			break
		}
	}
	SettingsSelectLook(c, b, shownLabel)

	if IsPhoneWorkspace(c) {
		st := ui.Local(b, "phone-select-sheet", func() phoneSelectSheetState { return phoneSelectSheetState{} })
		if sel.Open() != st.lastSelOpen {
			st.sheetOpen = sel.Open()
		}
		sheetKey := fmt.Sprintf("settings-select-sheet-%d", b.ID())
		PhonePopoverOrSheet(c, b, PhonePopoverSheetOpts{Key: sheetKey, Open: &st.sheetOpen, Title: shownLabel, SheetBg: popupColor, BorderCol: t.Text.Alpha(.14)}, func(_ ui.Element, _ bool) {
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
							item.Background(t.Text.Alpha(.08))
						}
						ApplyTouchPressScale(c, item, 0.985, c.Preferences().ReduceMotion)
						item.Children(func() {
							ui.Box(c).Size(18, 18).Shrink(0).Center().Children(func() {
								if isCurrent {
									CheckIcon.StandardView(c, t.Accent)
								}
							})
							txt := ui.Text(c, opt.Label).FontSize(FontReading).SingleLine().Ellipsis("…").TextColor(t.Text).Grow(1).MinWidth(0)
							if isCurrent {
								txt.FontWeight(WeightStrong).TextColor(t.Accent)
							}
						})
					}
				})
			})
		})
		if !st.sheetOpen && sel.Open() {
			sel.SetOpen(false)
		}
		if !sel.Open() {
			st.sheetOpen = false
		}
		st.lastSelOpen = sel.Open()
		return b
	}

	sel.Popup(func(panel ui.Element) {
		winW, _ := c.Size()
		panel.Margin(4, 0, 0, 0).Padding(4).Radius(9).MaxHeight(320).
			Background(popupColor).Border(1, t.Text.Alpha(.12)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, .22))
		ApplyAttachedPopoverMotion(c, panel)
		if winW > 32 {
			panel.MaxWidth(max(float32(220), winW-16))
		}
		ui.Scroll(c.Key("settings-select-popup-scroll")).Shrink(1).MinHeight(0).Children(func() {
			for _, opt := range options {
				item := sel.Item(opt.Value).Height(WorkspaceControlSize(c, 26)).Padding(0, 12, 0, 8).Gap(6).Radius(6).Label(opt.Label)
				switch {
				case item.Highlighted(), opt.Value == *selected:
					item.Background(t.Text.Alpha(.08))
				}
				ApplyHoverColorTransition(c, item)
				isCurrent := opt.Value == *selected
				item.Children(func() {
					ui.Box(c).Size(12, 12).Shrink(0).Center().Children(func() {
						if isCurrent {
							CheckIcon.StandardView(c, t.Accent)
						}
					})
					ui.Text(c, opt.Label).FontSize(FontBody).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).TextColor(t.Text)
				})
			}
		})
	})
	return b
}

// SettingsSelectLook gives the button of a choice that opens a list its look:
// what is chosen, and the chevrons.
func SettingsSelectLook(c *ui.Context, b ui.Element, chosen string) {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := SettingsSurfacesFor(t)
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	var fill ui.Color
	if touch {
		fill = mobileSoftNeutralFill(t, TouchHover(c, b), b.Pressed())
	} else {
		fill = segmentColor
		if t.Dark {
			fill = t.Background.Mix(ui.Hex("#ffffff"), .08)
		}
		if b.Pressed() {
			fill = fill.Mix(t.Text, .07)
		} else if TouchHover(c, b) {
			fill = fill.Mix(t.Text, .035)
		}
	}
	ctrlH := WorkspaceControlSize(c, 26)
	radius := float32(7)
	fontSize := FontBody
	minW := float32(132)
	if touch {
		ctrlH = 34
		radius = 9
		fontSize = FontBody
		minW = 104
	}
	b.MinHeight(ctrlH).Padding(0, 9, 0, 11).Gap(6).Radius(radius).
		Background(fill).
		TextColor(t.Text).Justify(ui.SpaceBetween).MinWidth(minW)
	if !touch {
		b.Height(ctrlH).Border(1, t.Text.Alpha(.12))
	}
	ApplyHoverColorTransition(c, b)
	ApplyTouchPressScale(c, b, 0.97, c.Preferences().ReduceMotion)
	b.Children(func() {
		ApplyContentMorphTransition(c, ui.Text(c, chosen).FontSize(fontSize).FontWeight(WeightMedium).SingleLine().Ellipsis("…").TextColor(t.Text).Shrink(1))
		if touch {
			ChevronUpDown.StandardView(c, t.TextMuted).Shrink(0)
		} else {
			ui.Box(c).Size(18, 18).Radius(5).Shrink(0).Center().Background(t.Text.Alpha(.06)).Children(func() {
				ChevronUpDown.StandardView(c, t.TextMuted)
			})
		}
	})
}

func SettingsButtonFill(t *ui.Theme, segmentColor ui.Color, hovered, pressed bool) ui.Color {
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

func mobileSoftNeutralFill(t *ui.Theme, hovered, pressed bool) ui.Color {
	if t.Dark {
		if pressed {
			return t.Text.Alpha(.18)
		}
		if hovered {
			return t.Text.Alpha(.13)
		}
		return t.Text.Alpha(.09)
	}
	if pressed {
		return t.Text.Alpha(.12)
	}
	if hovered {
		return t.Text.Alpha(.085)
	}
	return t.Text.Alpha(.058)
}

func SettingsButton(c *ui.Context, key string, p Palette, label string) ui.Element {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := SettingsSurfacesFor(t)
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	h := WorkspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := FontBody
	weight := WeightRegular
	if touch {
		h = 34
		padX = 12
		r = 9
		fontSize = FontBody
		weight = WeightMedium
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).MinHeight(h).Padding(0, padX).Radius(r).Center().Shrink(0)
	if touch {
		b.Background(mobileSoftNeutralFill(t, TouchHover(c, b), b.Pressed()))
	} else {
		b.Height(h).Background(SettingsButtonFill(t, segmentColor, TouchHover(c, b), b.Pressed())).Border(1, t.Text.Alpha(.13))
	}
	ApplyHoverColorTransition(c, b)
	ApplyTouchPressScale(c, b, 0.96, c.Preferences().ReduceMotion)
	if b.Clicked() {
		PlayTouchHapticSelection(c)
	}
	b.Children(func() {
		txt := ui.Text(c, label).FontSize(fontSize).SingleLine().TextColor(p.Text)
		if weight != 400 {
			txt.FontWeight(weight)
		}
	})
	return b
}

// settingsHeaderActionButton renders a compact action button (such as Done or
// Cancel) inside a navigation bar or modal header. On touch viewports it keeps
// a full 44pt accessible hit target while drawing a refined 32pt visual capsule
// inside, preventing boxed buttons from colliding with the header hairline.
func SettingsHeaderActionButton(c *ui.Context, key string, p Palette, label string) ui.Element {
	t := c.Theme()
	if !UsesTouchControls(c) && !IsPhoneWorkspace(c) {
		return SettingsButton(c, key, p, label)
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).
		MinHeight(MinTouchTarget).MinWidth(MinTouchTarget).Center().Shrink(0)
	_, _, _ = b.PressedPointer()
	fill := mobileSoftNeutralFill(t, TouchHover(c, b), b.Pressed())
	if b.Clicked() {
		PlayTouchHapticLight(c)
	}
	b.Children(func() {
		pill := ui.Row(c).Height(32).MinWidth(MinTouchTarget).Padding(0, 14).Radius(16).Center().
			Background(fill)
		ApplyInteractivePressScaleTarget(c, b, pill, DesktopPressScaleFromTouch(0.94), 0.94, c.Preferences().ReduceMotion)
		pill.Children(func() {
			ui.Text(c, label).FontSize(FontReading).FontWeight(WeightMedium).SingleLine().TextColor(p.Text)
		})
	})
	return b
}

func SettingsPrimaryButton(c *ui.Context, key string, p Palette, label string) ui.Element {
	white := ui.Hex("#ffffff")
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	h := WorkspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := FontBody
	weight := WeightMedium
	if touch {
		h = 34
		padX = 14
		r = 9
		fontSize = FontBody
		weight = WeightStrong
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).MinHeight(h).Padding(0, padX).Radius(r).Center().Shrink(0)
	fill := p.Accent
	if b.Pressed() {
		fill = fill.Mix(ui.Hex("#000000"), .12)
	} else if TouchHover(c, b) {
		fill = fill.Mix(white, .10)
	}
	b.Background(fill)
	if !touch {
		b.Height(h).Border(1, p.Accent.Mix(white, .18))
	}
	ApplyHoverColorTransition(c, b)
	ApplyTouchPressScale(c, b, 0.96, c.Preferences().ReduceMotion)
	if b.Clicked() {
		PlayTouchHapticMedium(c)
	}
	fg := p.AccentOnSolid
	if fg.A == 0 {
		fg = white
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).FontWeight(weight).SingleLine().TextColor(fg)
	})
	return b
}

func SettingsDangerButton(c *ui.Context, key string, p Palette, label string) ui.Element {
	t := c.Theme()
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	h := WorkspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := FontBody
	if touch {
		h = 34
		padX = 14
		r = 9
		fontSize = FontBody
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).MinHeight(h).Padding(0, padX).Radius(r).Center().Shrink(0)
	fill := p.Danger.Alpha(.11)
	border := p.Danger.Alpha(.34)
	fg := p.Danger
	if t.Dark {
		fill = p.Danger.Alpha(.16)
		border = p.Danger.Alpha(.44)
		fg = p.Danger.Mix(ui.Hex("#ffffff"), .18)
	}
	if b.Pressed() {
		fill = p.Danger.Alpha(.24)
	} else if TouchHover(c, b) {
		fill = p.Danger.Alpha(.18)
	}
	b.Background(fill)
	if !touch {
		b.Height(h).Border(1, border)
	}
	ApplyHoverColorTransition(c, b)
	ApplyTouchPressScale(c, b, 0.96, c.Preferences().ReduceMotion)
	if b.Clicked() {
		PlayTouchHapticWarning(c)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).FontWeight(WeightMedium).SingleLine().TextColor(fg)
	})
	return b
}

func SettingsIconButton(c *ui.Context, key string, p Palette, label string, icon IconRef) ui.Element {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := SettingsSurfacesFor(t)
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	sz := WorkspaceControlSize(c, 26)
	r := float32(7)
	if touch {
		sz = 34
		r = 9
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).Size(sz, sz).Radius(r).Center().Shrink(0)
	iconCol := p.Text
	if touch {
		b.Background(mobileSoftNeutralFill(t, TouchHover(c, b), b.Pressed()))
		if !b.Pressed() && !TouchHover(c, b) {
			iconCol = p.Muted
		}
	} else {
		b.Background(SettingsButtonFill(t, segmentColor, TouchHover(c, b), b.Pressed())).Border(1, t.Text.Alpha(.12))
	}
	ApplyHoverColorTransition(c, b)
	ApplyTouchPressScale(c, b, 0.93, c.Preferences().ReduceMotion)
	if b.Clicked() {
		PlayTouchHapticSelection(c)
	}
	b.Children(func() {
		icon.StandardView(c, iconCol)
	})
	return b
}

// SettingsFieldColors are the fill and the border of a text field.
func SettingsFieldColors(c *ui.Context) (fill, border ui.Color, width float32) {
	t := c.Theme()
	if UsesTouchControls(c) || IsPhoneWorkspace(c) {
		if t.Dark {
			return t.Text.Alpha(.065), t.Text.Alpha(.14), .5
		}
		return t.Text.Alpha(.042), t.Text.Alpha(.11), .5
	}
	_, _, card, search, _, _, _, _ := SettingsSurfacesFor(t)
	if t.Dark {
		return search, t.Text.Alpha(.18), 1
	}
	return card.Mix(t.Text, .028), t.Text.Alpha(.20), 1
}

// settingsField gives a text field its look, the same for one line and for
// several.
func settingsField(c *ui.Context, field ui.Element) ui.Element {
	fill, border, width := SettingsFieldColors(c)
	radius, size := float32(7), FontBody
	if UsesTouchControls(c) || IsPhoneWorkspace(c) {
		radius, size = 9, FontReading
	}
	return field.Background(fill).Border(width, border).Radius(radius).FontSize(size)
}

func SettingsTextField(c *ui.Context, key string, value *string, label, placeholder string, width float32) ui.Element {
	t := c.Theme()
	h := WorkspaceControlSize(c, 28)
	if UsesTouchControls(c) || IsPhoneWorkspace(c) {
		h = 36
	}
	in := settingsField(c, ui.TextInput(c.Key(key), value)).Label(label).Placeholder(placeholder).
		Height(h).Padding(0, 11).Shrink(1)
	if in.Focused() {
		in.Border(1.25, t.Accent.Alpha(.65))
	}
	ApplyHoverColorTransition(c, in)
	if width > 0 {
		if IsPhoneWorkspace(c) && width >= 140 {
			in.Grow(1).MinWidth(min(width, 110))
		} else {
			in.Width(width).MinWidth(min(width, 160))
		}
	}
	return in
}

// SettingsCheckbox is a small check box without text.
func SettingsCheckbox(c *ui.Context, key string, checked *bool, label string, p Palette) ui.Element {
	t := c.Theme()
	box := ui.CheckboxBase(c.Key(key), checked).Label(label).Size(18, 18).Center().Shrink(0)
	box.Children(func() {
		fill := t.Text.Alpha(.045)
		border := t.Text.Alpha(.22)
		if *checked {
			fill = p.Accent
			border = p.Accent
		} else if box.Hovered() {
			fill = t.Text.Alpha(.075)
			border = t.Text.Alpha(.42)
		}
		ui.Box(c).Size(16, 16).Radius(4).Center().Background(fill).Border(1, border).
			Children(func() {
				if *checked {
					CheckIcon.StandardView(c, p.AccentOnSolid)
				}
			})
	})
	return box
}

// SettingsTextArea is a field of several lines that grows with its text up to maxH.
func SettingsTextArea(c *ui.Context, key string, value *string, label string, minH, maxH float32) ui.Element {
	t := c.Theme()
	in := settingsField(c, ui.TextArea(c.Key(key), value)).Label(label).FillWidth().MinHeight(minH).MaxHeight(maxH).Padding(8, 11).LineHeight(1.5)
	if in.Focused() {
		in.Border(1.25, t.Accent.Alpha(.65))
	}
	ApplyHoverColorTransition(c, in)
	return in
}

func BoolToFloat(v bool) float32 {
	if v {
		return 1
	}
	return 0
}
