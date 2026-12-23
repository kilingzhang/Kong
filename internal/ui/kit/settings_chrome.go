package kit

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/pathfmt"
	"kong/locales"
)

// ServerErrorRow keeps a failure inside the card whose control caused it, next
// to the action instead of after the whole page, with a dismiss control so an
// old error does not linger over later attempts.
func ServerErrorRow(c *ui.Context, key string, p Palette, tx locales.Messages, message string, onDismiss func()) {
	message = strings.TrimSpace(pathfmt.ShortenHomeInText(message))
	if message == "" {
		return
	}
	ui.Row(c.Key(key)).FillWidth().Padding(8, 0, 2, 0).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Text(c, message).FontSize(FontLabel).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
		if onDismiss == nil {
			return
		}
		dismiss := ui.ButtonBase(c.Key(key+"-dismiss")).Size(18, 18).Radius(4).Center().Shrink(0).
			Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
		if dismiss.Hovered() {
			dismiss.Background(p.Hover)
		}
		ApplyHoverColorTransition(c, dismiss)
		dismiss.Children(func() {
			CloseIcon.StandardView(c, p.Danger)
		})
		dismiss.OnClick(onDismiss)
	})
}

func ServerIdentityRow(c *ui.Context, p Palette, title, detail string, badgeBg ui.Color, control func()) {
	t := c.Theme()
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		box := ui.Box(c).Size(30, 30).Radius(8).Background(badgeBg).Center().Shrink(0)
		if !UsesTouchControls(c) {
			box.Border(1, t.Text.Alpha(.08))
		}
		box.Children(func() { TailnetIcon.StandardView(c, p.Muted) })
		ui.Column(c).Grow(1).MinWidth(0).Children(func() { SettingsRow(c, p, title, detail, control) })
	})
}

type SettingsHistoryBtnOpts struct {
	Key           string
	Label         string
	Icon          IconRef
	Disabled      bool
	Action        func()
	Palette       Palette
	DisableMotion bool
}

func SettingsHistoryButton(c *ui.Context, opts SettingsHistoryBtnOpts) {
	key, label, icon, disabled, action, p, disableMotion :=
		opts.Key, opts.Label, opts.Icon, opts.Disabled, opts.Action, opts.Palette, opts.DisableMotion
	b := ui.ButtonBase(c.Key(key)).Size(27, 26).Shrink(0).Center().Radius(6).Label(label).Disabled(disabled)
	if b.Hovered() && !disabled {
		b.Background(p.Hover)
	}
	pressTarget := float32(1)
	if b.Pressed() && !disabled {
		b.Background(p.Pressed)
		pressTarget = 0.94
	}
	ApplyHoverColorTransition(c, b)
	var pressScale float32 = 1
	if disableMotion {
		pressScale = b.Jump("pill-press", pressTarget)
	} else {
		pressScale = b.AnimateTo("pill-press", pressTarget, PillPressAnim)
	}
	if pressScale != 1 && !UsesTouchControls(c) {
		b.Scale(pressScale, pressScale)
	}
	color := p.Text
	if disabled {
		color = p.Muted.Alpha(.45)
	}
	b.Children(func() { icon.StandardView(c, color) })
	b.OnClick(action)
}

func SettingsCard(c *ui.Context, color ui.Color, body func()) {
	t := c.Theme()
	border := t.Text.Alpha(.06)
	if t.Dark {
		border = t.Text.Alpha(.085)
	}
	if c.Preferences().HighContrast {
		border = t.Border
	}
	card := ui.Column(c).FillWidth().Radius(13).Background(color).Border(1, border).Padding(2, 16)
	if !t.Dark {
		card.Shadow(0, 1, 4, 0, ui.RGBA(15, 18, 30, .04))
	}
	card.Children(body)
}

func SettingsBleedCard(c *ui.Context, color ui.Color, body func()) {
	t := c.Theme()
	border := t.Text.Alpha(.06)
	if t.Dark {
		border = t.Text.Alpha(.085)
	}
	if c.Preferences().HighContrast {
		border = t.Border
	}
	card := ui.Column(c).FillWidth().Radius(13).Clip().Background(color).Border(1, border).Padding(2, 0)
	if !t.Dark {
		card.Shadow(0, 1, 4, 0, ui.RGBA(15, 18, 30, .04))
	}
	card.Children(body)
}

func SettingsCardGap(c *ui.Context) {
	ui.Box(c).Height(13)
}

func SettingsRow(c *ui.Context, p Palette, title, detail string, control func()) {
	row := ui.Row(c).MinHeight(Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center)
	labelMinW := float32(0)
	if IsPhoneWorkspace(c) {
		row.Wrap().GapX(12).GapY(8)
		labelMinW = 176
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(labelMinW).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(FontBody).TextColor(p.Text)
			if detail != "" {
				ui.Text(c, detail).FontSize(FontLabel).TextColor(p.Muted)
			}
		})
		if control != nil {
			control()
		}
	})
}

func SettingsRule(c *ui.Context, p Palette) {
	color := p.Text.Alpha(.075)
	if c.Preferences().HighContrast {
		color = p.Border
	}
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(color)
}

func SettingsHeading(c *ui.Context, p Palette, title string, first ...bool) {
	m := Metrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Text(c, title).FontSize(FontBody).TextColor(p.Text).FontWeight(WeightStrong).Margin(top, 0, m.SettingsHeadingGap, 0)
}

func SettingsHeadingRow(c *ui.Context, p Palette, title string, trailing func(), first ...bool) {
	m := Metrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Row(c).FillWidth().Margin(top, 0, m.SettingsHeadingGap, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(FontBody).TextColor(p.Text).FontWeight(WeightStrong)
		if trailing != nil {
			trailing()
		}
	})
}

func SettingsFootnote(c *ui.Context, p Palette, text string) {
	ui.Text(c, text).FontSize(FontLabel).TextColor(p.Muted).Margin(8, 0, 0, 0)
}

func SettingsTagBadge(c *ui.Context, p Palette, label string, monoFont ...string) {
	t := c.Theme()
	ui.Row(c).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
		Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.10)).Children(func() {
		txt := ui.Text(c, label).FontSize(FontCaption).FontWeight(WeightMedium).TextColor(p.Muted).SingleLine()
		if len(monoFont) > 0 && monoFont[0] != "" {
			txt.Font(monoFont[0])
		}
	})
}

func SettingsDisclosureCustomRow(c *ui.Context, key string, p Palette, label string, onClick func(), body func()) {
	minH := Metrics(false).SettingsRowHeight
	if UsesTouchControls(c) {
		minH = max(minH, 48)
	}
	// Inset hover pill inside SettingsCard (Padding(2, 16), Radius(13)):
	// Margin(3, -10) without FillWidth lets Column stretch expand symmetrically
	// to 6px from the card edges, keeping 3px clearance from SettingsRule
	// hairlines, concentric 8px corners, and exact text/control alignment.
	row := ui.ButtonBase(c.Key(key)).Label(label).AlignSelf(ui.Stretch).MinHeight(minH-6).
		Margin(3, -10).Padding(6, 10).Radius(8).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if TouchHover(c, row) {
		row.Background(p.Hover)
	}
	ApplyHoverColorTransition(c, row)
	ApplyTouchPressScale(c, row, 0.985, c.Preferences().ReduceMotion)
	row.Children(func() {
		body()
		ForwardIcon.StandardView(c, p.Muted)
	})
	row.OnClick(func() {
		PlayTouchHapticSelection(c)
		if onClick != nil {
			onClick()
		}
	})
}

func SettingsExpandCustomRow(c *ui.Context, key string, p Palette, label string, open bool, onClick func(), body func()) {
	minH := Metrics(false).SettingsRowHeight
	if UsesTouchControls(c) {
		minH = max(minH, 48)
	}
	row := ui.ButtonBase(c.Key(key)).Label(label).AlignSelf(ui.Stretch).MinHeight(minH-6).
		Margin(3, -10).Padding(6, 10).Radius(8).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if TouchHover(c, row) {
		row.Background(p.Hover)
	}
	ApplyHoverColorTransition(c, row)
	ApplyTouchPressScale(c, row, 0.985, c.Preferences().ReduceMotion)
	row.Children(func() {
		body()
		targetDeg := float32(0)
		if open {
			targetDeg = 90
		}
		degrees := targetDeg
		if MotionContextDisabled(c) {
			degrees = row.Jump("expand-chev", targetDeg)
		} else {
			degrees = row.AnimateTo("expand-chev", targetDeg, MotionDisclosureAnimForMode(MotionContextMode(c)))
		}
		RenderDisclosureChevron(c, 12, 0.75, degrees, p.Muted)
	})
	row.OnClick(func() {
		PlayTouchHapticSelection(c)
		if onClick != nil {
			onClick()
		}
	})
}

func SettingsDrillRow(c *ui.Context, key string, p Palette, title, detail, summary string, onClick func()) {
	SettingsDisclosureCustomRow(c, key, p, title, onClick, func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(FontBody).TextColor(p.Text).SingleLine().Ellipsis("…")
			if detail != "" {
				ui.Text(c, detail).FontSize(FontLabel).TextColor(p.Muted)
			}
		})
		if summary != "" {
			ui.Text(c, summary).FontSize(FontLabel).TextColor(p.Muted).SingleLine().Shrink(0)
		}
	})
}

func SettingsUnavailable(c *ui.Context, label string) {
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := SettingsSurfacesFor(t)
	h := WorkspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := float32(12)
	if UsesTouchControls(c) {
		h = max(h, 38)
		padX = 14
		r = 9
		fontSize = FontReading
	}
	b := ui.ButtonBase(c).Label(label).Height(h).MinWidth(104).Padding(0, padX).Radius(r).Center().Shrink(0).
		Background(trackColor).Border(1, t.Text.Alpha(.09)).Disabled(true)
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).SingleLine().TextColor(t.Text.Alpha(.45))
	})
}

func SettingsSegmented(c *ui.Context, key any, motion MotionMode, value *int, labels ...string) ui.Element {
	return SettingsSegmentedCustom(c, key, MotionControlAnim(motion), 10, value, labels...)
}

type MotionSegmentedOpts struct {
	Key          string
	Label        string
	MinWidth     float32
	MotionPtr    *int
	MotionSegPtr *int
	OnChange     func()
}

func MotionSegmented(c *ui.Context, tx locales.Messages, opts MotionSegmentedOpts) ui.Element {
	minW := opts.MinWidth
	if IsPhoneWorkspace(c) {
		w, _ := c.Size()
		_, right, _, left := c.SafeArea()
		minW = min(minW, max(float32(180), w-left-right-88))
	}
	*opts.MotionSegPtr = MotionToSegmentIndex(MotionMode(*opts.MotionPtr))
	anim := MotionControlAnim(MotionMode(*opts.MotionPtr))
	return SettingsSegmentedCustom(c, opts.Key, anim, 5.5, opts.MotionSegPtr,
		tx.MotionSnappy(), tx.MotionNatural(), tx.MotionOverdrive(), tx.MotionOff()).
		Label(opts.Label).MinWidth(minW).OnChange(func() {
		*opts.MotionPtr = int(SegmentIndexToMotion(*opts.MotionSegPtr))
		if opts.OnChange != nil {
			opts.OnChange()
		}
	})
}

type SettingsModelEffortPillOpts struct {
	Key         string
	Engine      string
	ModelName   string
	EffortLabel string
	IsFast      bool
	Is1M        bool
	IsUltra     bool
	IsOpen      bool
	Disabled    bool
	FillWidth   bool
	MinWidth    float32
	MaxWidth    float32
}

func RenderSettingsModelEffortPill(
	c *ui.Context, t *ui.Theme, p Palette, tertiary, secondary ui.Color, tx locales.Messages,
	opts SettingsModelEffortPillOpts,
) ui.Element {
	combinedLabel := opts.ModelName
	if opts.EffortLabel != "" {
		combinedLabel = opts.ModelName + " · " + opts.EffortLabel
	}
	if opts.Is1M {
		combinedLabel += " · 1M"
	}
	if opts.IsUltra {
		combinedLabel += " · " + tx.ClaudeOptionUltracode()
	}

	_, _, _, _, _, _, segmentColor, _ := SettingsSurfacesFor(t)
	// A finger gets the same box as the other selects on a phone.
	touch := UsesTouchControls(c) || IsPhoneWorkspace(c)
	height, radius := float32(28), float32(8)
	if touch {
		height, radius = 34, 9
	}
	pill := ui.ButtonBase(c.Key(opts.Key)).
		Height(height).Padding(0, 8, 0, 10).Radius(radius).Gap(6).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Label(combinedLabel).AccessSelected(opts.IsOpen).Disabled(opts.Disabled)
	if opts.FillWidth {
		pill.FillWidth()
	} else {
		pill.Shrink(0)
	}
	if opts.minWidth() > 0 {
		pill.MinWidth(opts.MinWidth)
	}
	if opts.MaxWidth > 0 {
		pill.MaxWidth(opts.MaxWidth)
	}
	if opts.Disabled {
		pill.Opacity(0.55)
	} else {
		ApplyInteractivePressScale(c, pill, 0.975, 0.95, false)
	}

	fill := SettingsButtonFill(t, segmentColor, !opts.Disabled && pill.Hovered(), !opts.Disabled && pill.Pressed())
	if touch {
		fill = mobileSoftNeutralFill(t, TouchHover(c, pill), pill.Pressed())
	}
	if opts.IsOpen && !opts.Disabled {
		fill = p.Accent.Alpha(0.10)
		pill.Border(1, p.Accent.Alpha(0.40))
	} else if !touch {
		pill.Border(1, t.Text.Alpha(0.12))
	}
	pill.Background(fill).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Grow(1).Children(func() {
			EngineBrandIcon(opts.Engine).StandardView(c, p.Text).Shrink(0)
			ui.Text(c, opts.ModelName).FontSize(FontBody).FontWeight(WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if opts.EffortLabel != "" {
				ui.Text(c, "·").FontSize(FontLabel).TextColor(tertiary).Shrink(0)
				ui.Text(c, opts.EffortLabel).FontSize(FontLabel).TextColor(secondary).SingleLine().Shrink(0)
			}
			if opts.Is1M {
				ui.Text(c, "1M").FontSize(FontCaption).FontWeight(WeightStrong).TextColor(p.Accent).SingleLine().Shrink(0)
			}
			if opts.IsUltra {
				ui.Text(c, tx.ClaudeOptionUltracode()).FontSize(FontCaption).FontWeight(WeightStrong).TextColor(p.Accent).SingleLine().Shrink(0)
			}
			if opts.IsFast {
				AgentBoltIcon.StandardView(c, p.Accent).Shrink(0)
			}
		})
		if touch {
			ChevronUpDown.StandardView(c, t.TextMuted).Shrink(0)
			return
		}
		ui.Box(c).Size(16, 16).Radius(4).Shrink(0).Center().Background(t.Text.Alpha(0.06)).Children(func() {
			ChevronUpDown.StandardView(c, t.TextMuted)
		})
	})
	return pill
}

func (o SettingsModelEffortPillOpts) minWidth() float32 {
	return o.MinWidth
}
