package kit

import "github.com/egoist/mygo/ui"

type noticeDismissal[T comparable] struct {
	occurrence T
	dismissed  bool
}

// NoticeDismissAction hides a keyed notice for the rest of its current occurrence.
// Call it before building children or starting any notice-specific timers.
func NoticeDismissAction[T comparable](notice ui.Element, occurrence T) func() {
	state := ui.Local(notice, "notice-dismissal", func() noticeDismissal[T] {
		return noticeDismissal[T]{occurrence: occurrence}
	})
	if state.occurrence != occurrence {
		*state = noticeDismissal[T]{occurrence: occurrence}
	}
	if state.dismissed {
		notice.Hidden(true)
		return nil
	}
	return func() { state.dismissed = true }
}

// NoticeCloseButton renders the trailing dismiss control inside a notice.
func NoticeCloseButton(c *ui.Context, p Palette, label string, color ui.Color, dismiss func()) {
	size := float32(22)
	if UsesTouchControls(c) {
		size = 28
	}
	btn := ui.ButtonBase(c.Key("notice-close")).Size(size, size).Radius(size / 2).Center().Shrink(0).
		KeepFocus().Label(label).Tooltip(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if TouchHover(c, btn) {
		btn.Background(p.Hover)
	}
	ApplyTouchPressScale(c, btn, 0.92, c.Preferences().ReduceMotion)
	btn.Children(func() {
		CloseIcon.StandardView(c, color)
	})
	btn.OnClick(func() {
		PlayTouchHapticLight(c)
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
	CardBorder ui.Color
	BaseBg     ui.Color
	Tone       NoticeTone
	Radius     float32
	Flat       bool
}

// NoticeSurfaceStyle returns the resolved background, border, and text colors applied to a notice.
type NoticeSurfaceStyle struct {
	Bg     ui.Color
	Border ui.Color
	Text   ui.Color
}

// ApplyNoticeSurface applies Kong's raised card/capsule surface with optional subtle semantic tinting.
func ApplyNoticeSurface(el ui.Element, c *ui.Context, o NoticeSurfaceOpts) NoticeSurfaceStyle {
	dark := c.Theme().Dark
	touch := UsesTouchControls(c)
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
		el.Background(bg).Border(0.5, border).Radius(o.Radius).NoShadow()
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

	el.Background(bg).Border(0.75, border).Radius(o.Radius)
	if touch || o.Flat {
		el.NoShadow()
	} else {
		el.Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, MapBoolFloat(dark, 0.22, 0.045)))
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
	Palette       Palette
	CardBorder    ui.Color
	Key           string
	Label         string
	Tooltip       string
	Variant       NoticeActionVariant
	LeadingIcon   *IconRef
	TrailingIcon  *IconRef
	Disabled      bool
	DisableMotion bool
	OnClick       func()
}

type noticeActionTheme struct {
	rest      ui.Color
	hover     ui.Color
	pressed   ui.Color
	border    ui.Color
	fg        ui.Color
	weight    int
	hasBorder bool
}

func resolveNoticeActionTheme(c *ui.Context, o NoticeActionButtonOpts) noticeActionTheme {
	p := o.Palette
	dark := c.Theme().Dark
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
func NoticeActionButton(c *ui.Context, o NoticeActionButtonOpts) ui.Element {
	btnH := float32(24)
	padX := float32(9)
	fontSize := FontLabel
	if UsesTouchControls(c) {
		btnH = 28
		padX = 11
		fontSize = FontLabel
	}
	btn := ui.ButtonBase(c.Key(o.Key)).Height(btnH).Padding(0, padX).Radius(btnH / 2).
		Center().Shrink(0).KeepFocus().Disabled(o.Disabled).Label(o.Label)
	if o.Tooltip != "" {
		btn.Tooltip(o.Tooltip)
	}
	if o.LeadingIcon != nil || o.TrailingIcon != nil {
		btn.Gap(4)
	}
	th := resolveNoticeActionTheme(c, o)
	bg := th.rest
	if !o.Disabled {
		if btn.Pressed() {
			bg = th.pressed
		} else if TouchHover(c, btn) {
			bg = th.hover
		}
		ApplyTouchPressScale(c, btn, 0.95, o.DisableMotion)
	}
	btn.Background(bg)
	if th.hasBorder {
		btn.Border(0.5, th.border)
	}
	btn.Children(func() {
		if o.LeadingIcon != nil {
			o.LeadingIcon.StandardView(c, th.fg).Shrink(0)
		}
		ui.Text(c, o.Label).FontSize(fontSize).FontWeight(th.weight).TextColor(th.fg).SingleLine()
		if o.TrailingIcon != nil {
			o.TrailingIcon.StandardView(c, th.fg).Shrink(0)
		}
	})
	btn.OnClick(func() {
		PlayTouchHapticLight(c)
		if o.OnClick != nil {
			o.OnClick()
		}
	})
	return btn
}

// NoticeSplitButton is a NoticeActionButton with an arrow at its end that opens
// a menu of other choices. It returns the capsule, for the menu to stand at.
func NoticeSplitButton(c *ui.Context, o NoticeActionButtonOpts, menuLabel string, open *bool) ui.Element {
	btnH, padX, arrowW := float32(24), float32(9), float32(22)
	if UsesTouchControls(c) {
		btnH, padX, arrowW = 28, 11, 34
	}
	th := resolveNoticeActionTheme(c, o)
	pill := ui.Row(c.Key(o.Key + "-split")).Height(btnH).Radius(btnH / 2).Clip().Shrink(0).AlignItems(ui.Stretch).Background(th.rest)
	if th.hasBorder {
		pill.Border(0.5, th.border)
	}
	half := func(btn ui.Element, on bool) ui.Element {
		btn.Center().Shrink(0).KeepFocus()
		if btn.Pressed() || on {
			btn.Background(th.pressed)
		} else if TouchHover(c, btn) {
			btn.Background(th.hover)
		}
		return btn
	}
	pill.Children(func() {
		act := half(ui.ButtonBase(c.Key(o.Key)).Padding(0, padX-3, 0, padX).Label(o.Label), false)
		act.Children(func() {
			ui.Text(c, o.Label).FontSize(FontLabel).FontWeight(th.weight).TextColor(th.fg).SingleLine()
		})
		act.OnClick(func() {
			PlayTouchHapticLight(c)
			o.OnClick()
		})
		ui.Box(c).Width(0.5).Shrink(0).Background(th.border)
		more := half(ui.ButtonBase(c.Key(o.Key+"-more")).Width(arrowW).Label(menuLabel).Tooltip(menuLabel), *open)
		more.Children(func() {
			WSChevronDownIcon.DrawView(c, 9, th.fg, 0, true)
		})
		more.OnClick(func() {
			PlayTouchHapticLight(c)
			*open = !*open
		})
	})
	return pill
}

// NoticeRowHeight returns the standard single-row compact banner height for desktop vs touch.
func NoticeRowHeight(c *ui.Context) float32 {
	if UsesTouchControls(c) {
		return 36
	}
	return 32
}

// NoticeCompactStack reports whether multi-action or dense banners should stack actions onto a second row.
func NoticeCompactStack(c *ui.Context, availW float32) bool {
	return UsesTouchControls(c) || IsPhoneWorkspace(c) || (availW > 0 && availW < 540)
}
