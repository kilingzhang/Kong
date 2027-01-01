package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// NoticeDismissAction returns what hides a notice for the rest of what it is
// about now, as occurrence tells.
func NoticeDismissAction[T comparable](notice ui.Element, occurrence func() T) func() {
	gone := ui.NewSignal(false)
	ui.Watch(live.Of(occurrence), func(_, _ T) { gone.Set(false) })
	notice.Hidden(gone.Get)
	return func() { gone.Set(true) }
}

// NoticeCloseButton renders the trailing dismiss control inside a notice.
func NoticeCloseButton(p Palette, label string, color s.Color, dismiss func()) {
	size := float32(22)
	if UsesTouchControls() {
		size = 28
	}
	btn := ui.ButtonBase().Key("notice-close").Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
		KeepFocus().Label(label).Tooltip(label)
	btn.Style(s.Hover(s.Background(p.Hover)))
	btn.Style(s.Pressed(s.Background(p.Pressed)))
	ApplyTouchPressScale(btn, 0.92, MotionContextDisabled())
	btn.Children(func() {
		CloseIcon.StandardView(color)
	})
	btn.OnClick(func() {
		PlayTouchHapticLight()
		dismiss()
	})
}

// NoticeTone selects the surface tint and readable foreground color for an inline notice or banner.
type NoticeTone int

const (
	NoticeToneNeutral NoticeTone = iota
	NoticeToneWarning
	NoticeToneDanger
	NoticeToneAccent
	NoticeToneSuccess
)

// NoticeSurfaceOpts configures ApplyNoticeSurface.
type NoticeSurfaceOpts struct {
	Palette    Palette
	CardBorder s.Color
	BaseBg     s.Color
	Tone       NoticeTone
	Radius     float32
	Flat       bool
}

// NoticeSurfaceStyle returns the resolved background, border, and text colors applied to a notice.
type NoticeSurfaceStyle struct {
	Bg     s.Color
	Border s.Color
	Text   s.Color
}

// ApplyNoticeSurface applies Kong's raised card/capsule surface with optional subtle semantic tinting.
func ApplyNoticeSurface(el ui.Element, o NoticeSurfaceOpts) NoticeSurfaceStyle {
	dark := IsDark()
	touch := UsesTouchControls()
	p := o.Palette

	baseBg := o.BaseBg
	cardBorder := o.CardBorder
	if touch {
		cardBg, phoneBorder := PhoneCardSurface(dark, p)
		if baseBg.A == 0 {
			baseBg = cardBg
		}
		if cardBorder.A == 0 {
			cardBorder = phoneBorder
		}
	}
	if baseBg.A == 0 {
		baseBg = p.SurfaceRaised
	}
	if baseBg.A == 0 {
		baseBg = p.Canvas
	}
	baseBg.A = 255

	if cardBorder.A == 0 {
		cardBorder = p.Border
	}

	bg := baseBg
	border := cardBorder
	text := p.Text
	if touch {
		// Keep touch notices clean and neutral so inline banners match mobile cards;
		// leading dots/icons carry warning/accent/success state, while danger adds a
		// subtle tint for error emphasis.
		if o.Tone == NoticeToneDanger {
			bg = baseBg.Mix(p.Danger, MapBoolFloat(dark, 0.09, 0.035))
			bg.A = 255
			border = p.Danger.Alpha(MapBoolFloat(dark, 0.30, 0.22))
			text = p.DangerOnContainer
		}
		el.Style(s.Background(bg), s.BorderWidth(0.5), s.BorderColor(border), s.Radius(o.Radius), s.Shadow(s.BoxShadow{}))
		return NoticeSurfaceStyle{Bg: bg, Border: border, Text: text}
	}
	switch o.Tone {
	case NoticeToneWarning:
		bg = baseBg.Mix(p.Warning, MapBoolFloat(dark, 0.11, 0.06))
		bg.A = 255
		border = p.Warning.Alpha(MapBoolFloat(dark, 0.36, 0.30))
		text = p.WarningOnContainer
	case NoticeToneDanger:
		bg = baseBg.Mix(p.Danger, MapBoolFloat(dark, 0.11, 0.06))
		bg.A = 255
		border = p.Danger.Alpha(MapBoolFloat(dark, 0.36, 0.30))
		text = p.DangerOnContainer
	case NoticeToneAccent:
		bg = baseBg.Mix(p.Accent, MapBoolFloat(dark, 0.10, 0.05))
		bg.A = 255
		border = p.Accent.Alpha(MapBoolFloat(dark, 0.34, 0.28))
		text = p.AccentOnContainer
	case NoticeToneSuccess:
		bg = baseBg.Mix(p.Success, MapBoolFloat(dark, 0.11, 0.06))
		bg.A = 255
		border = p.Success.Alpha(MapBoolFloat(dark, 0.36, 0.30))
		text = p.SuccessOnContainer
	}

	el.Style(s.Background(bg), s.BorderWidth(0.75), s.BorderColor(border), s.Radius(o.Radius))
	if touch || o.Flat {
		el.Style(s.Shadow(s.BoxShadow{}))
	} else {
		el.Style(s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 10, Spread: 0, Color: s.RGBA(0, 0, 0, MapBoolFloat(dark, 0.22, 0.045))}))
	}
	return NoticeSurfaceStyle{Bg: bg, Border: border, Text: text}
}

// NoticeActionVariant selects the visual style of an inline banner action capsule.
type NoticeActionVariant int

const (
	NoticeActionNeutral NoticeActionVariant = iota
	NoticeActionAccentSolid
	NoticeActionAccentTint
	NoticeActionWarningTint
	NoticeActionDangerTint
)

// NoticeActionButtonOpts configures NoticeActionButton.
type NoticeActionButtonOpts struct {
	Palette      Palette
	CardBorder   s.Color
	Key          string
	Label        string
	Tooltip      string
	Variant      NoticeActionVariant
	LeadingIcon  *IconRef
	TrailingIcon *IconRef
	Disabled     bool
	OnClick      func()
}

type noticeActionTheme struct {
	rest      s.Color
	hover     s.Color
	pressed   s.Color
	border    s.Color
	fg        s.Color
	weight    int
	hasBorder bool
}

func resolveNoticeActionTheme(o NoticeActionButtonOpts) noticeActionTheme {
	p := o.Palette
	dark := IsDark()
	borderCol := o.CardBorder
	if borderCol.A == 0 {
		borderCol = p.Border
	}
	if o.Disabled {
		return noticeActionTheme{
			rest:      p.Text.Alpha(0.07),
			hover:     p.Text.Alpha(0.07),
			pressed:   p.Text.Alpha(0.07),
			border:    borderCol.Alpha(0.6),
			fg:        p.Tertiary,
			weight:    WeightMedium,
			hasBorder: true,
		}
	}
	switch o.Variant {
	case NoticeActionAccentSolid:
		return noticeActionTheme{
			rest:    p.Accent,
			hover:   p.Accent.Alpha(0.92),
			pressed: p.Accent.Alpha(0.84),
			fg:      p.AccentOnSolid,
			weight:  WeightStrong,
		}
	case NoticeActionAccentTint:
		return noticeActionTheme{
			rest:      p.Accent.Alpha(MapBoolFloat(dark, 0.18, 0.11)),
			hover:     p.Accent.Alpha(MapBoolFloat(dark, 0.25, 0.17)),
			pressed:   p.Accent.Alpha(MapBoolFloat(dark, 0.33, 0.24)),
			border:    p.Accent.Alpha(MapBoolFloat(dark, 0.36, 0.28)),
			fg:        p.AccentOnContainer,
			weight:    WeightStrong,
			hasBorder: true,
		}
	case NoticeActionWarningTint:
		return noticeActionTheme{
			rest:      p.Warning.Alpha(MapBoolFloat(dark, 0.20, 0.13)),
			hover:     p.Warning.Alpha(MapBoolFloat(dark, 0.28, 0.20)),
			pressed:   p.Warning.Alpha(MapBoolFloat(dark, 0.36, 0.27)),
			border:    p.Warning.Alpha(MapBoolFloat(dark, 0.42, 0.34)),
			fg:        p.WarningOnContainer,
			weight:    WeightStrong,
			hasBorder: true,
		}
	case NoticeActionDangerTint:
		return noticeActionTheme{
			rest:      p.Danger.Alpha(MapBoolFloat(dark, 0.19, 0.12)),
			hover:     p.Danger.Alpha(MapBoolFloat(dark, 0.26, 0.19)),
			pressed:   p.Danger.Alpha(MapBoolFloat(dark, 0.34, 0.26)),
			border:    p.Danger.Alpha(MapBoolFloat(dark, 0.40, 0.32)),
			fg:        p.DangerOnContainer,
			weight:    WeightStrong,
			hasBorder: true,
		}
	default:
		return noticeActionTheme{
			rest:      p.Text.Alpha(MapBoolFloat(dark, 0.08, 0.05)),
			hover:     p.Hover,
			pressed:   p.Pressed,
			border:    borderCol,
			fg:        p.Text,
			weight:    WeightMedium,
			hasBorder: true,
		}
	}
}

// NoticeActionButton renders a compact capsule action pill inside an inline banner or notice.
func NoticeActionButton(o NoticeActionButtonOpts) ui.Element {
	btnH := float32(24)
	padX := float32(9)
	fontSize := FontLabel
	if UsesTouchControls() {
		btnH = 28
		padX = 11
		fontSize = FontLabel
	}
	btn := ui.ButtonBase().Key(o.Key).Style(s.Height(btnH), s.Padding(0, padX), s.Radius(btnH/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).KeepFocus().Disabled(o.Disabled).Label(o.Label)
	if o.Tooltip != "" {
		btn.Tooltip(o.Tooltip)
	}
	if o.LeadingIcon != nil || o.TrailingIcon != nil {
		btn.Style(s.Gap(4))
	}
	th := resolveNoticeActionTheme(o)
	if o.Disabled {
		btn.Style(s.Background(th.rest))
	} else {
		fills(btn, th.rest, th.hover, th.pressed)
		ApplyTouchPressScale(btn, 0.95, false)
	}
	if th.hasBorder {
		btn.Style(s.BorderWidth(0.5), s.BorderColor(th.border))
	}
	btn.Children(func() {
		if o.LeadingIcon != nil {
			o.LeadingIcon.StandardView(th.fg).Style(s.NoShrink(true))
		}
		ui.Text(o.Label).Style(s.FontSize(fontSize), s.FontWeight(s.Weight(th.weight)), s.TextColor(th.fg), s.SingleLine(true))
		if o.TrailingIcon != nil {
			o.TrailingIcon.StandardView(th.fg).Style(s.NoShrink(true))
		}
	})
	btn.OnClick(func() {
		PlayTouchHapticLight()
		if o.OnClick != nil {
			o.OnClick()
		}
	})
	return btn
}

// NoticeSplitButton is a NoticeActionButton with an arrow at its end that opens
// a menu of other choices. It returns the capsule, for the menu to stand at.
func NoticeSplitButton(o NoticeActionButtonOpts, menuLabel string, open *ui.Signal[bool]) ui.Element {
	btnH, padX, arrowW := float32(24), float32(9), float32(22)
	if UsesTouchControls() {
		btnH, padX, arrowW = 28, 11, 34
	}
	th := resolveNoticeActionTheme(o)
	pill := ui.Row().Key(o.Key+"-split").Style(s.Height(btnH), s.Radius(btnH/2), s.Overflow(s.Clip), s.NoShrink(true), s.Align(s.Stretch), s.Background(th.rest))
	if th.hasBorder {
		pill.Style(s.BorderWidth(0.5), s.BorderColor(th.border))
	}
	half := func(btn ui.Element) ui.Element {
		btn.Style(s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).KeepFocus()
		return btn.Style(Hovered(s.Background(th.hover)), s.Pressed(s.Background(th.pressed)))
	}
	pill.Children(func() {
		act := half(ui.ButtonBase().Key(o.Key).Style(s.Padding(0, padX-3, 0, padX)).Label(o.Label))
		act.Children(func() {
			ui.Text(o.Label).Style(s.FontSize(FontLabel), s.FontWeight(s.Weight(th.weight)), s.TextColor(th.fg), s.SingleLine(true))
		})
		act.OnClick(func() {
			PlayTouchHapticLight()
			o.OnClick()
		})
		ui.Box().Style(s.Width(0.5), s.NoShrink(true), s.Background(th.border))
		more := half(ui.ButtonBase().Key(o.Key + "-more").Style(s.Width(arrowW)).Label(menuLabel).Tooltip(menuLabel).Expanded(open)).Style(Holds(open.Get, s.Background(th.pressed)))
		more.Children(func() {
			WSChevronDownIcon.DrawView(9, th.fg, 0, true)
		})
		more.OnClick(func() {
			PlayTouchHapticLight()
			open.Set(!open.Peek())
		})
	})
	return pill
}

// NoticeRowHeight returns the standard single-row compact banner height for desktop vs touch.
func NoticeRowHeight() float32 {
	if UsesTouchControls() {
		return 36
	}
	return 32
}

// NoticeCompactStack reports whether multi-action or dense banners should stack actions onto a second row.
func NoticeCompactStack(availW float32) bool {
	return UsesTouchControls() || IsPhoneWorkspace() || (availW > 0 && availW < 540)
}
