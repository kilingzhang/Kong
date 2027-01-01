package kit

import (
	"fmt"
	"math"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

func SettingsSegmentedCustom(key any, anim ui.Animation, padX float32, value *ui.Signal[int], labels ...string) ui.Element {
	return SegmentedControlBase(key, anim, padX, true, value, labels...)
}

func SegmentedControlBase(key any, anim ui.Animation, padX float32, growDesktop bool, value *ui.Signal[int], labels ...string) ui.Element {
	touch := UsesTouchControls() || IsPhoneWorkspace()
	sizing := segmentedSizing{
		track: func(track ui.Element) {
			if !growDesktop {
				track.Style(s.NoShrink(true))
			}
		},
		seg: func(_ int, b ui.Element) { b.Style(s.NoShrink(true)) },
	}
	if growDesktop || touch {
		m := segmentedMetricsFor(touch)
		need, wide := segmentedNeedFor(m, padX, labels), ui.Element{}
		c := ui.Current()
		room := live.Of(func() segmentedRoom {
			if w := wide.Size().Get().Width; w > 0 {
				return need.in(w)
			}
			in := c.SafeArea().Get()
			return need.in(c.Size().Get().Width - in.Left - in.Right - 64)
		})
		track := sizing.track
		sizing.track = func(el ui.Element) {
			wide = el
			track(el)
		}
		sizing.seg = func(i int, b ui.Element) {
			b.Style(s.Grow(1), live.Style(func() s.Attr {
				r := room()
				look := s.Of(s.Padding(0, r.padX), s.FontSize(m.fontSize*r.scale))
				if r.whole {
					look = s.Of(look, s.MinWidth(need.labels[i]*r.scale+2*r.padX))
				}
				return look
			}))
		}
	}
	return segmentedControl(key, anim, padX, value, labels, sizing)
}

// segmentedNeed is what the labels of a control with equal segments need, so
// that a long one is not cut while a short one has room to spare.
type segmentedNeed struct {
	labels            []float32
	sum, chrome, padX float32
}

func segmentedNeedFor(m segmentedMetrics, padX float32, labels []string) segmentedNeed {
	need := segmentedNeed{labels: make([]float32, len(labels)), padX: padX}
	need.chrome = 2*m.trackPad + 2*float32(max(0, len(labels)-1))
	for i, label := range labels {
		w := ui.ShapeText(label, s.Of(s.FontSize(m.fontSize), s.FontWeight(s.Weight(WeightMedium))), 0).Width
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
	// Avail is the width the control has; nil or 0 sizes it to its labels.
	Avail func() float32
	// Edge is the opaque color around the control, which the edge of a
	// control too wide for Avail fades into while labels hide past it.
	Edge s.Color
}

// SegmentedControlFit is a segmented control that shows every label whole:
// on a touch screen equal segments across the width while the longest
// label fits one, else segments as wide as their labels spread across it;
// with a pointer segments as wide as their labels. When even that is wider
// than the room it has, the control scrolls sideways.
func SegmentedControlFit(o SegmentedFitOpts, value *ui.Signal[int], labels ...string) {
	live.Else(&o.Avail, 0)
	touch := UsesTouchControls() || IsPhoneWorkspace()
	m := segmentedMetricsFor(touch)
	widths := make([]float32, len(labels))
	widest, sum := float32(0), float32(0)
	for i, label := range labels {
		w := ui.ShapeText(label, s.Of(s.FontSize(m.fontSize), s.FontWeight(s.Weight(WeightMedium))), 0).Width
		widths[i] = float32(math.Ceil(float64(w))) + 2*o.PadX + 1
		widest = max(widest, widths[i])
		sum += widths[i]
	}
	n := float32(len(labels))
	chrome := 2*m.trackPad + 2*max(0, n-1) + 2
	type sizing int
	const (
		equal sizing = iota
		spread
		natural
		scrolls
	)
	live.From(func() sizing {
		avail := o.Avail()
		switch {
		case touch && (avail <= 0 || widest*n+chrome <= avail):
			return equal
		case touch && sum+chrome <= avail:
			return spread
		case avail <= 0 || sum+chrome <= avail:
			return natural
		}
		return scrolls
	}, func(how sizing) {
		draw := func(track func(ui.Element), seg func(int, ui.Element)) {
			segmentedControl(o.Key, o.Anim, o.PadX, value, labels, segmentedSizing{track: track, seg: seg})
		}
		fill := func(track ui.Element) { track.Style(s.Width(s.Fill), s.MinWidth(0)) }
		// A track as wide as its segments, not stretched by its parent.
		own := func() {
			draw(func(track ui.Element) { track.Style(s.NoShrink(true), s.AlignSelf(s.Start)) },
				func(_ int, b ui.Element) { b.Style(s.NoShrink(true)) })
		}
		switch how {
		case equal:
			draw(fill, func(_ int, b ui.Element) { b.Style(s.Grow(1)) })
		case spread:
			draw(fill, func(i int, b ui.Element) { b.Style(s.Grow(1), s.Basis(widths[i])) })
		case natural:
			own()
		case scrolls:
			pos := ui.NewScrollState()
			scr := ui.ScrollView().TrackScroll(pos).Key(fmt.Sprintf("%v-scroll", o.Key)).
				Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Width(s.Fill), s.MinWidth(0)).
				Children(own)
			if o.Edge.A > 0 {
				FadeStripEdges(scr, pos, o.Edge)
			}
		}
	})
}

// FadeStripEdges fades what a sideways scrolling strip hides past its ends into
// edge, the color behind it, so it reads as one that scrolls.
func FadeStripEdges(strip ui.Element, pos *ui.ScrollState, edge s.Color) {
	repaintOn(strip, func() [2]float32 { return [2]float32{pos.X(), pos.MaxX()} })
	strip.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if hidden := pos.MaxX() - pos.X(); hidden > 1 {
			const w = 32
			p.FillGradient(ui.Rect{X: r.X + r.W - w, Y: r.Y, W: w, H: r.H}, ui.LinearGradient{
				From: edge.Alpha(0), To: edge.Alpha(min(1, hidden/w)), Angle: 90,
			}, 0)
		}
		if pos.X() > 1 {
			const w = 24
			p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, ui.LinearGradient{
				From: edge.Alpha(min(1, pos.X()/w)), To: edge.Alpha(0), Angle: 90,
			}, 0)
		}
	})
}

// repaintOn paints el, which draws what of tells, again as that changes.
func repaintOn[T comparable](el ui.Element, of func() T) {
	ui.Watch(of, func(_, _ T) { el.Repaint() })
}

// tapHaptic plays as a finger presses btn. It stands beside OnClick, of which
// an element has one: the caller's.
func tapHaptic(btn ui.Element, play func()) ui.Element {
	if PlatformDesktop || !HasTouchPointer() {
		return btn
	}
	return btn.OnPointer(func(ev ui.PointerEvent) {
		box := btn.Bounds()
		if ev.Kind == ui.PointerRelease && ev.Button == 0 && ev.X >= 0 && ev.Y >= 0 && ev.X <= box.W && ev.Y <= box.H {
			play()
		}
	})
}

// segmentedControl builds a segmented control sized as sizing says.
func segmentedControl(key any, anim ui.Animation, padX float32, value *ui.Signal[int], labels []string, sizing segmentedSizing) ui.Element {
	t := Theme()
	touch := UsesTouchControls() || IsPhoneWorkspace()
	_, _, _, _, _, trackColor, _, _ := SettingsSurfacesFor(t)
	m := segmentedMetricsFor(touch)
	parts := ui.SegmentedBase(value)
	track := parts.Group.Key(key).OnChange(PlayTouchHapticSelection).
		Style(s.Height(m.trackH), s.Padding(m.trackPad), s.Gap(2), s.Radius(m.trackRadius), s.Background(trackColor))
	if !touch {
		track.Style(s.BorderWidth(1), s.BorderColor(t.Text.Alpha(.08)))
	}
	sizing.track(track)
	segments := make([]ui.Element, len(labels))
	track.Children(func() {
		for i, label := range labels {
			b := parts.Segment().Label(label).Style(
				s.Height(m.segH), s.Padding(0, padX), s.Radius(m.segRadius), s.Align(s.Center), s.Justify(s.Center),
				s.FontSize(m.fontSize), s.TextColor(t.Text.Mix(t.TextMuted, .38)),
				Hovered(s.Background(t.Text.Alpha(.045))), s.Pressed(s.Background(t.Text.Alpha(.07))),
				s.Checked(s.Background(s.Transparent), s.TextColor(t.Text), s.FontWeight(s.Weight(WeightMedium))),
			)
			sizing.seg(i, b)
			ApplyHoverColorTransition(b)
			b.Children(func() { ui.Text(label).Style(s.SingleLine(true)) })
			segments[i] = b
		}
	})
	MarkSegment(track, segments, value, anim, m.segRadius)
	return track
}

// MarkSegment has track draw the mark under the chosen one of its segments. It
// glides between unequal ones by both of their edges.
func MarkSegment(track ui.Element, segments []ui.Element, value *ui.Signal[int], anim ui.Animation, radius float32) {
	if len(segments) == 0 {
		return
	}
	t := Theme()
	_, _, _, _, _, _, ground, _ := SettingsSurfacesFor(t)
	rim := t.Text.Alpha(.14)
	if t.Dark {
		rim = t.Text.Alpha(.18)
	}
	position := Moving(func() float32 { return float32(value.Get()) }, anim, MotionContextDisabled())
	repaintOn(track, position.Get)
	track.Draw(func(p *ui.Painter, box ui.Rect) {
		at := max(0, min(position.Peek(), float32(len(segments)-1)))
		left := int(math.Floor(float64(at)))
		a, b, f := segments[left].LayoutBounds(), segments[min(left+1, len(segments)-1)].LayoutBounds(), at-float32(left)
		in := track.LayoutBounds()
		r := ui.Rect{X: box.X + a.X - in.X + (b.X-a.X)*f, Y: box.Y + a.Y - in.Y, W: a.W + (b.W-a.W)*f, H: a.H}
		p.Shadow(r, radius, 0, 1, 2.5, 0, s.RGBA(0, 0, 0, .14))
		p.Fill(r, ground, radius)
		p.Border(r, rim, .5, radius)
	})
}

// SettingsSwitch is a switch: on tells whether it is on.
func SettingsSwitch(on *ui.Signal[bool]) ui.Element {
	t := Theme()
	touch := UsesTouchControls() || IsPhoneWorkspace()
	swW, swH, swR := float32(36), float32(18), float32(9)
	if touch {
		swW, swH, swR = 46, 26, 13
	}
	sw := ui.SwitchBase(on).Style(s.Width(swW), s.Height(swH), s.Radius(swR)).OnChange(PlayTouchHapticSelection)
	mode, still := MotionContextMode(), MotionContextDisabled()
	slide := ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}
	switch mode {
	case MotionNatural:
		slide = ui.Animation{Spring: ui.SpringOptions{Duration: 210 * time.Millisecond, Bounce: 0.08, Precision: 0.002}}
	case MotionOverdrive:
		slide = ui.Animation{Spring: ui.SpringOptions{Duration: 175 * time.Millisecond, Bounce: 0.22, Precision: 0.002}}
	}
	at := Moving(func() float32 { return BoolToFloat(on.Get()) }, slide, still)
	// The knob is compact during a press, and gets its shape back with a damped
	// spring after it, so that interrupted presses reverse smoothly.
	pressed := ui.NewAnimated(0, MotionPressReleaseAnim(mode))
	if !still {
		sw.OnPress(func(down bool) {
			if down {
				pressed.Animate(1, MotionPressDownAnim(mode))
			} else {
				pressed.Set(0)
			}
		})
	}
	repaintOn(sw, func() [2]float32 { return [2]float32{at.Get(), pressed.Get()} })
	offTrack, offRim := t.Text.Alpha(.15), t.Text.Alpha(.14)
	if t.Dark {
		offTrack, offRim = t.Text.Alpha(.22), t.Text.Alpha(.17)
	}
	onRim := t.Accent.Mix(s.Hex("#ffffff"), .22).Alpha(.35)
	return sw.Draw(func(p *ui.Painter, r ui.Rect) {
		pos, compressed := at.Peek(), pressed.Peek()
		p.Fill(r, offTrack.Mix(t.Accent, pos), swR)
		p.Border(r, offRim.Mix(onRim, pos), .75, swR)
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
		p.Shadow(knob, height/2, 0, .5, 2.0, 0, s.RGBA(0, 0, 0, .20))
		p.Fill(knob, s.Hex("#ffffff"), height/2)
	})
}

type SelectOption struct {
	Value string
	Label string
}

// SettingsSelectOptions lets a caller show a placeholder for an empty selection
// and open or dismiss the same picker from another control.
type SettingsSelectOptions struct {
	Placeholder string
	Open        *ui.Signal[bool]
}

// SettingsSelect draws a cohesive pop-up button with an embedded chevron badge
// and checkmark-aligned menu options. On phone viewports it opens a
// native-feeling spring bottom sheet. options is asked again as state changes.
func SettingsSelect(selected *ui.Signal[string], options func() []SelectOption, opts ...SettingsSelectOptions) ui.Element {
	c := ui.Current()
	var cfg SettingsSelectOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.Open == nil {
		cfg.Open = ui.NewSignal(false)
	}
	_, _, _, _, _, _, _, popupColor := SettingsSurfacesFor(Theme())
	sel := ui.SelectBaseOpen(selected, cfg.Open)
	shown := live.Of(func() string {
		chosen := selected.Get()
		for _, opt := range options() {
			if opt.Value == chosen {
				return opt.Label
			}
		}
		if chosen == "" {
			return cfg.Placeholder
		}
		return chosen
	})
	b := sel.Trigger.OnChange(PlayTouchHapticSelection)
	SettingsSelectLook(b, shown)

	each := func(tick, fontSize float32, look s.Attr) {
		ui.For(live.Of(options), func(o SelectOption) SelectOption { return o }, func(o SelectOption) {
			sel.Item(o.Value).Label(o.Label).Style(s.Width(s.Fill), s.Align(s.Center), look).Children(func() {
				ui.Box().Style(s.Width(tick), s.Height(tick), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Show(func() bool { return selected.Get() == o.Value }, func() { CheckIcon.StandardView(s.Palette.Accent) })
				})
				ui.Text(o.Label).Style(s.FontSize(fontSize), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1), s.Grow(1))
			})
		})
	}

	if IsPhoneWorkspace() {
		PhonePopoverOrSheet(b, PhonePopoverSheetOpts{Key: fmt.Sprintf("settings-select-sheet-%d", b.ID()), Open: cfg.Open, SheetBg: popupColor, BorderCol: s.Palette.Text.Alpha(.14)}, func(panel ui.Element, _ bool) {
			panel.Label(shown)
			ui.ScrollView().Key("settings-select-sheet-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(4, 0, 10, 0), s.Gap(4)).Role(ui.RoleListBox).Children(func() {
					each(18, FontReading, s.Of(s.MinHeight(46), s.Padding(8, 12), s.Gap(10), s.Radius(10), s.TextColor(s.Palette.Text),
						s.Pressed(s.Background(s.Palette.Text.Alpha(.10))),
						s.Checked(s.Background(s.Palette.Text.Alpha(.08)), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(s.Palette.Accent))))
				})
			})
		})
		return b
	}

	sel.Popup(func(panel ui.Element) {
		winW := func() float32 { return c.Size().Get().Width }
		panel.Style(s.Padding(4), s.Radius(9), s.MaxHeight(320), s.Background(popupColor), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.12)),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, .22)}), s.MaxWidth(func() float32 { return max(float32(220), winW()-16) }))
		ApplyAttachedPopoverMotion(panel)
		lit := s.Background(s.Palette.Text.Alpha(.08))
		ui.ScrollView().Key("settings-select-popup-scroll").Style(s.Shrink(1), s.MinHeight(0)).Children(func() {
			each(12, FontBody, s.Of(s.Height(WorkspaceControlSize(26)), s.Padding(0, 12, 0, 8), s.Gap(6), s.Radius(6), s.TextColor(s.Palette.Text), s.Focused(lit), s.Checked(lit)))
		})
	})
	return b
}

// SettingsSelectLook gives the button of a choice that opens a list its look:
// what is chosen, and the chevrons.
func SettingsSelectLook(b ui.Element, chosen func() string) {
	t := Theme()
	_, _, _, _, _, _, segmentColor, _ := SettingsSurfacesFor(t)
	if UsesTouchControls() || IsPhoneWorkspace() {
		b.Style(s.MinHeight(34), s.Radius(9), s.MinWidth(104))
		SoftFill(b, t)
	} else {
		fill := segmentColor
		if t.Dark {
			fill = t.Background.Mix(s.Hex("#ffffff"), .08)
		}
		h := WorkspaceControlSize(26)
		b.Style(s.MinHeight(h), s.Height(h), s.Radius(7), s.MinWidth(132), s.BorderWidth(1), s.BorderColor(t.Text.Alpha(.12)))
		fills(b, fill, fill.Mix(t.Text, .035), fill.Mix(t.Text, .07))
	}
	b.Style(s.Padding(0, 9, 0, 11), s.Gap(6), s.TextColor(t.Text), s.Justify(s.SpaceBetween), s.Align(s.Center))
	ApplyHoverColorTransition(b)
	ApplyTouchPressScale(b, 0.97, false)
	b.Children(func() {
		ApplyContentMorphTransition(ui.Text(chosen).Style(s.FontSize(FontBody), s.FontWeight(s.Weight(WeightMedium)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1)))
		if UsesTouchControls() || IsPhoneWorkspace() {
			ChevronUpDown.StandardView(t.TextMuted).Style(s.NoShrink(true))
			return
		}
		ui.Box().Style(s.Width(18), s.Height(18), s.Radius(5), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(t.Text.Alpha(.06))).
			Children(func() { ChevronUpDown.StandardView(t.TextMuted) })
	})
}

// fills gives el its background at rest, under a mouse and while pressed.
func fills(el ui.Element, rest, hovered, pressed s.Color) ui.Element {
	return el.Style(s.Background(rest), Hovered(s.Background(hovered)), s.Pressed(s.Background(pressed)))
}

// Holds is what an element shows while cond does, also under a pointer.
func Holds(cond func() bool, attrs ...s.Attr) s.Attr {
	return s.When(live.Of(cond), append(slices.Clone(attrs), s.Hover(attrs...), s.Pressed(attrs...))...)
}

// SoftFill is the quiet fill of a control made for fingers.
func SoftFill(el ui.Element, t *ui.Theme) ui.Element {
	if t.Dark {
		return fills(el, t.Text.Alpha(.09), t.Text.Alpha(.13), t.Text.Alpha(.18))
	}
	return fills(el, t.Text.Alpha(.058), t.Text.Alpha(.085), t.Text.Alpha(.12))
}

// SettingsControlFill gives el the fill of a raised button or menu.
func SettingsControlFill(el ui.Element) ui.Element {
	t := Theme()
	_, _, _, _, _, _, fill, _ := SettingsSurfacesFor(t)
	if t.Dark {
		fill = t.Background.Mix(s.Hex("#ffffff"), .08)
	}
	return fills(el, fill, fill.Mix(t.Text, .04), fill.Mix(t.Text, .08))
}

// settingsTextButton is a button with a label, which look dresses.
func settingsTextButton(key string, label func() string, touchPadX float32, weight int, look func(b ui.Element, touch bool)) ui.Element {
	return settingsButtonOf(key, label, touchPadX, weight, look, func() { ui.Text(label).Style(s.SingleLine(true)) })
}

func settingsButtonOf(key string, label func() string, touchPadX float32, weight int, look func(b ui.Element, touch bool), content func()) ui.Element {
	touch := UsesTouchControls() || IsPhoneWorkspace()
	h, padX, r := WorkspaceControlSize(26), float32(12), float32(7)
	if touch {
		h, padX, r = 34, touchPadX, 9
	}
	b := ui.ButtonBase().Key(key).Label(label).Style(s.MinHeight(h), s.Padding(0, padX), s.Radius(r), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.FontSize(FontBody), s.FontWeight(s.Weight(weight)))
	if !touch {
		b.Style(s.Height(h), s.BorderWidth(1))
	}
	look(b, touch)
	ApplyHoverColorTransition(b)
	ApplyTouchPressScale(b, 0.96, false)
	return b.Children(content)
}

// SettingsButton is a plain button, like SettingsPrimaryButton for what a page
// is there for and SettingsDangerButton for what takes something away.
func SettingsButton[V ui.StringValue](key string, p Palette, label V) ui.Element {
	says := words(label)
	return settingsPlainButton(key, p, says, func() { ui.Text(says).Style(s.SingleLine(true)) })
}

// SettingsSymbolButton is a SettingsButton with a symbol before its name. label
// is what it does, for those who only hear it.
func SettingsSymbolButton(key string, p Palette, icon IconRef, name, label string) ui.Element {
	return settingsPlainButton(key, p, func() string { return label }, func() {
		icon.StandardView(s.Color{})
		ui.Text(name).Style(s.SingleLine(true))
	}).Style(s.Gap(6))
}

func settingsPlainButton(key string, p Palette, label func() string, content func()) ui.Element {
	t := Theme()
	weight := WeightRegular
	if UsesTouchControls() || IsPhoneWorkspace() {
		weight = WeightMedium
	}
	return tapHaptic(settingsButtonOf(key, label, 12, weight, func(b ui.Element, touch bool) {
		b.Style(s.TextColor(p.Text))
		if touch {
			SoftFill(b, t)
			return
		}
		SettingsControlFill(b).Style(s.BorderColor(t.Text.Alpha(.13)))
	}, content), PlayTouchHapticSelection)
}

// SettingsHeaderActionButton is a compact action, such as Done or Cancel, in a
// navigation bar or the header of a dialog. For fingers it is 44 points large
// and draws a capsule of 32 inside, which stays clear of the header's hairline.
func SettingsHeaderActionButton(key string, p Palette, label string) ui.Element {
	if !UsesTouchControls() && !IsPhoneWorkspace() {
		return SettingsButton(key, p, label)
	}
	t := Theme()
	b := ui.ButtonBase().Key(key).Label(label).Group().
		Style(s.MinHeight(MinTouchTarget), s.MinWidth(MinTouchTarget), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	b.Children(func() {
		rest, pressed := t.Text.Alpha(.058), t.Text.Alpha(.12)
		if t.Dark {
			rest, pressed = t.Text.Alpha(.09), t.Text.Alpha(.18)
		}
		pill := ui.Row().Style(s.Height(32), s.MinWidth(MinTouchTarget), s.Padding(0, 14), s.Radius(16), s.Align(s.Center), s.Justify(s.Center),
			s.Background(rest), s.GroupPressed(s.Background(pressed)))
		ApplyTouchPressScaleTarget(b, pill, 0.94, false)
		pill.Children(func() {
			ui.Text(label).Style(s.FontSize(FontReading), s.FontWeight(s.Weight(WeightMedium)), s.SingleLine(true), s.TextColor(p.Text))
		})
	})
	return tapHaptic(b, PlayTouchHapticLight)
}

func SettingsPrimaryButton[V ui.StringValue](key string, p Palette, label V) ui.Element {
	white := s.Hex("#ffffff")
	weight := WeightMedium
	if UsesTouchControls() || IsPhoneWorkspace() {
		weight = WeightStrong
	}
	return tapHaptic(settingsTextButton(key, words(label), 14, weight, func(b ui.Element, _ bool) {
		fg := p.AccentOnSolid
		if fg.A == 0 {
			fg = white
		}
		fills(b, p.Accent, p.Accent.Mix(white, .10), p.Accent.Mix(s.Hex("#000000"), .12)).
			Style(s.TextColor(fg), s.BorderColor(p.Accent.Mix(white, .18)))
	}), PlayTouchHapticMedium)
}

func SettingsDangerButton[V ui.StringValue](key string, p Palette, label V) ui.Element {
	t := Theme()
	return tapHaptic(settingsTextButton(key, words(label), 14, WeightMedium, func(b ui.Element, _ bool) {
		fill, border, fg := p.Danger.Alpha(.11), p.Danger.Alpha(.34), p.Danger
		if t.Dark {
			fill, border, fg = p.Danger.Alpha(.16), p.Danger.Alpha(.44), p.Danger.Mix(s.Hex("#ffffff"), .18)
		}
		fills(b, fill, p.Danger.Alpha(.18), p.Danger.Alpha(.24)).Style(s.TextColor(fg), s.BorderColor(border))
	}), PlayTouchHapticWarning)
}

func SettingsIconButton(key string, p Palette, label string, icon IconRef) ui.Element {
	t := Theme()
	sz, r := WorkspaceControlSize(26), float32(7)
	touch := UsesTouchControls() || IsPhoneWorkspace()
	if touch {
		sz, r = 34, 9
	}
	b := ui.ButtonBase().Key(key).Label(label).Style(s.Width(sz), s.Height(sz), s.Radius(r), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	if touch {
		lit := s.TextColor(p.Text)
		SoftFill(b, t).Style(s.TextColor(p.Muted), Hovered(lit), s.Pressed(lit))
	} else {
		SettingsControlFill(b).Style(s.TextColor(p.Text), s.BorderWidth(1), s.BorderColor(t.Text.Alpha(.12)))
	}
	ApplyHoverColorTransition(b)
	ApplyTouchPressScale(b, 0.93, false)
	b.Children(func() { icon.StandardView(s.Color{}) })
	return tapHaptic(b, PlayTouchHapticSelection)
}

// SettingsFieldColors are the fill and the border of a text field.
func SettingsFieldColors() (fill, border s.Color, width float32) {
	t := Theme()
	if UsesTouchControls() || IsPhoneWorkspace() {
		if t.Dark {
			return s.Palette.Text.Alpha(.065), s.Palette.Text.Alpha(.14), .5
		}
		return s.Palette.Text.Alpha(.042), s.Palette.Text.Alpha(.11), .5
	}
	_, _, card, search, _, _, _, _ := SettingsSurfacesFor(t)
	if t.Dark {
		return search, s.Palette.Text.Alpha(.18), 1
	}
	return card.Mix(t.Text, .028), s.Palette.Text.Alpha(.20), 1
}

// settingsField gives a text field its look, the same for one line and for
// several.
func settingsField(field ui.Element) ui.Element {
	fill, border, width := SettingsFieldColors()
	radius, size := float32(7), FontBody
	if UsesTouchControls() || IsPhoneWorkspace() {
		radius, size = 9, FontReading
	}
	return field.Style(s.Background(fill), s.BorderWidth(width), s.BorderColor(border), s.Radius(radius), s.FontSize(size))
}

// fieldFocus lights a field's border while it is typed in.
var fieldFocus = s.Focused(s.BorderWidth(1.25), s.BorderColor(s.Palette.Accent))

// SettingsTextField is a field of one line, which most often holds an address, a
// path, a name or a key: see Sentences for one that holds words.
func SettingsTextField(key string, value *ui.Signal[string], label, placeholder string, width float32) *ui.TextInputElement {
	h := WorkspaceControlSize(28)
	if UsesTouchControls() || IsPhoneWorkspace() {
		h = 36
	}
	in := AsTyped(ui.TextInput(value).Placeholder(placeholder))
	settingsField(in.Key(key)).Label(label).Style(s.Height(h), s.Padding(0, 11), s.Shrink(1), fieldFocus)
	ApplyHoverColorTransition(in.Element)
	switch {
	case width <= 0:
	case IsPhoneWorkspace() && width >= 140:
		// Beside its label it takes the room that is left; with a button next to
		// it, it is wide enough to go on a line of its own.
		in.Style(s.Grow(1), s.MinWidth(min(width, 110)), s.Basis(22), s.Width(223))
	default:
		in.Style(s.Width(width), s.MinWidth(min(width, 160)))
	}
	return in
}

// SettingsCheckbox is a small check box without text.
func SettingsCheckbox(key string, checked *ui.Signal[bool], label string, p Palette) ui.Element {
	t := Theme()
	return ui.CheckboxBase(checked).Key(key).Label(label).Group().
		Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
		Children(func() {
			ui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1),
				s.Background(t.Text.Alpha(.045)), s.BorderColor(t.Text.Alpha(.22)),
				s.GroupHover(s.Background(t.Text.Alpha(.075)), s.BorderColor(t.Text.Alpha(.42))),
			).Checked(checked).Style(s.Checked(s.Background(p.Accent), s.BorderColor(p.Accent))).AccessHidden(true).
				Children(func() { ui.Show(checked, func() { CheckIcon.StandardView(p.AccentOnSolid) }) })
		})
}

// SettingsTextArea is a field of several lines that grows with its text up to maxH.
func SettingsTextArea(key string, value *ui.Signal[string], label string, minH, maxH float32) *ui.TextAreaElement {
	in := ui.TextArea(value)
	settingsField(in.Key(key)).Label(label).Style(s.Width(s.Fill), s.MinHeight(minH), s.MaxHeight(maxH), s.Padding(8, 11), s.LineHeight(1.5), fieldFocus)
	ApplyHoverColorTransition(in.Element)
	return in
}

func BoolToFloat(v bool) float32 {
	if v {
		return 1
	}
	return 0
}
