package kit

import (
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/pathfmt"
	"kong/internal/ui/live"
	"kong/locales"
)

// ServerErrorRow keeps a failure inside the card whose control caused it, next
// to the action instead of after the whole page, with a dismiss control so an
// old error does not linger over later attempts.
func ServerErrorRow(key string, p Palette, tx locales.Messages, message string, onDismiss func()) {
	message = strings.TrimSpace(pathfmt.ShortenHomeInText(message))
	if message == "" {
		return
	}
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Padding(8, 0, 2, 0), s.Gap(8), s.Align(s.Start)).Children(func() {
		ui.Text(message).Style(s.FontSize(FontLabel), s.TextColor(p.Danger), s.Grow(1), s.MinWidth(0)).Selectable()
		if onDismiss != nil {
			dismiss := ui.ButtonBase().Key(key+"-dismiss").Style(s.Width(18), s.Height(18), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
			dismiss.Style(Hovered(s.Background(p.Hover)))
			ApplyHoverColorTransition(dismiss)
			dismiss.Children(func() {
				CloseIcon.StandardView(p.Danger)
			})
			dismiss.OnClick(onDismiss)
		}
	})
}

func ServerIdentityRow(p Palette, title, detail string, badgeBg s.Color, control func()) {
	ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		box := ui.Box().Style(s.Width(30), s.Height(30), s.Radius(8), s.Background(badgeBg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
		if !UsesTouchControls() {
			box.Style(s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.08)))
		}
		box.Children(func() { TailnetIcon.StandardView(p.Muted) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			SettingsRow(p, title, detail, control)
		})
	})
}

type SettingsHistoryBtnOpts struct {
	Key      string
	Label    string
	Icon     IconRef
	Disabled func() bool
	Action   func()
	Palette  Palette
}

func SettingsHistoryButton(opts SettingsHistoryBtnOpts) {
	p := opts.Palette
	b := ui.ButtonBase().Key(opts.Key).Label(opts.Label).Disabled(live.Of(opts.Disabled)).
		Style(s.Width(27), s.Height(26), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(6), s.TextColor(p.Text),
			Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)), s.Disabled(s.TextColor(p.Muted.Alpha(.45))))
	ApplyHoverColorTransition(b)
	if !UsesTouchControls() {
		PillPress(b, 0.94)
	}
	b.Children(func() { opts.Icon.StandardView(s.Color{}) })
	b.OnClick(opts.Action)
}

func SettingsCard(color s.Color, body func()) {
	t := Theme()
	border := s.Palette.Text.Alpha(.06)
	if t.Dark {
		border = s.Palette.Text.Alpha(.085)
	}
	if HighContrast() {
		border = s.Palette.Border
	}
	card := ui.Column().Style(s.Width(s.Fill), s.Radius(13), s.Background(color), s.BorderWidth(1), s.BorderColor(border), s.Padding(2, 16))
	if !t.Dark {
		card.Style(s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 4, Spread: 0, Color: s.RGBA(15, 18, 30, .04)}))
	}
	card.Children(body)
}

func SettingsBleedCard(color s.Color, body func()) {
	t := Theme()
	border := s.Palette.Text.Alpha(.06)
	if t.Dark {
		border = s.Palette.Text.Alpha(.085)
	}
	if HighContrast() {
		border = s.Palette.Border
	}
	card := ui.Column().Style(s.Width(s.Fill), s.Radius(13), s.Overflow(s.Clip), s.Background(color), s.BorderWidth(1), s.BorderColor(border), s.Padding(2, 0))
	if !t.Dark {
		card.Style(s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 4, Spread: 0, Color: s.RGBA(15, 18, 30, .04)}))
	}
	card.Children(body)
}

func SettingsCardGap() {
	ui.Box().Style(s.Height(13))
}

// words is text as a function, which follows the state it reads.
func words[V ui.StringValue](text V) func() string {
	switch t := any(text).(type) {
	case func() string:
		return live.Of(t)
	case *ui.Signal[string]:
		return t.Get
	case *ui.Memo[string]:
		return t.Get
	case *ui.Async[string]:
		return t.Get
	}
	fixed := reflect.ValueOf(text).String()
	return func() string { return fixed }
}

// SomeText shows text while there is any.
func SomeText[V ui.StringValue](text V, look ...s.Attr) {
	now := words(text)
	ui.Show(func() bool { return now() != "" }, func() { ui.Text(now).Style(look...) })
}

func SettingsRow[T, D ui.StringValue](p Palette, title T, detail D, control func()) {
	row := ui.Row().Style(s.MinHeight(Metrics(false).SettingsRowHeight), s.Padding(9, 0), s.Gap(16), s.Align(s.Center))
	labelMinW := float32(0)
	if IsPhoneWorkspace() {
		row.Style(s.Wrap(true), s.GapX(12), s.GapY(8))
		labelMinW = 176
	}
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(labelMinW), s.Gap(2)).Children(func() {
			ui.Text(words(title)).Style(s.FontSize(FontBody), s.TextColor(p.Text))
			SomeText(detail, s.FontSize(FontLabel), s.TextColor(p.Muted))
		})
		if control != nil {
			control()
		}
	})
}

func SettingsRule(p Palette) {
	color := p.Text.Alpha(.075)
	if HighContrast() {
		color = p.Border
	}
	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.NoShrink(true), s.Background(color))
}

func SettingsHeading(p Palette, title string, first ...bool) {
	m := Metrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Text(title).Style(s.FontSize(FontBody), s.TextColor(p.Text), s.FontWeight(s.Weight(WeightStrong)), s.Margin(top, 0, m.SettingsHeadingGap, 0))
}

func SettingsHeadingRow(p Palette, title string, trailing func(), first ...bool) {
	m := Metrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Row().Style(s.Width(s.Fill), s.Margin(top, 0, m.SettingsHeadingGap, 0), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(FontBody), s.TextColor(p.Text), s.FontWeight(s.Weight(WeightStrong)))
		if trailing != nil {
			trailing()
		}
	})
}

func SettingsFootnote[V ui.StringValue](p Palette, text V) {
	SomeText(text, s.FontSize(FontLabel), s.TextColor(p.Muted), s.Margin(8, 0, 0, 0))
}

func SettingsTagBadge(p Palette, label string, monoFont ...string) {
	ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.NoShrink(true), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(s.Palette.
		Text.Alpha(.10))).Children(func() {
		txt := ui.Text(label).Style(s.FontSize(FontCaption), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(p.Muted), s.SingleLine(true))
		if len(monoFont) > 0 && monoFont[0] != "" {
			txt.Style(s.Font(monoFont[0]))
		}
	})
}

func SettingsDisclosureCustomRow(key string, p Palette, label string, onClick func(), body func()) {
	minH := Metrics(false).SettingsRowHeight
	if UsesTouchControls() {
		minH = max(minH, 48)
	}
	// Inset hover pill inside SettingsCard (Padding(2, 16), Radius(13)):
	// Margin(3, -10) without FillWidth lets Column stretch expand symmetrically
	// to 6px from the card edges, keeping 3px clearance from SettingsRule
	// hairlines, concentric 8px corners, and exact text/control alignment.
	row := ui.ButtonBase().Key(key).Label(label).Style(s.AlignSelf(s.Stretch), s.MinHeight(minH-6), s.Margin(3, -10), s.Padding(6, 10), s.Radius(8), s.Gap(10), s.Align(s.Center), s.Justify(s.Start), Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
	ApplyHoverColorTransition(row)
	ApplyTouchPressScale(row, 0.985, false)
	row.Children(func() {
		body()
		ForwardIcon.StandardView(p.Muted)
	})
	row.OnClick(func() {
		PlayTouchHapticSelection()
		if onClick != nil {
			onClick()
		}
	})
}

func SettingsExpandCustomRow(key string, p Palette, label string, open func() bool, onClick func(), body func()) {
	minH := Metrics(false).SettingsRowHeight
	if UsesTouchControls() {
		minH = max(minH, 48)
	}
	row := ui.ButtonBase().Key(key).Label(label).Expanded(open).Style(s.AlignSelf(s.Stretch), s.MinHeight(minH-6), s.Margin(3, -10), s.Padding(6, 10), s.Radius(8), s.Gap(10), s.Align(s.Center), s.Justify(s.Start), Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
	ApplyHoverColorTransition(row)
	ApplyTouchPressScale(row, 0.985, false)
	row.Children(func() {
		body()
		RenderFoldChevron(12, 0.75, open, p.Muted)
	})
	row.OnClick(func() {
		PlayTouchHapticSelection()
		if onClick != nil {
			onClick()
		}
	})
}

// SettingsDrillRow opens a page further in. summary says at its end how things
// stand there.
func SettingsDrillRow[D, S ui.StringValue](key string, p Palette, title string, detail D, summary S, onClick func()) {
	SettingsDisclosureCustomRow(key, p, title, onClick, func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
			SomeText(detail, s.FontSize(FontLabel), s.TextColor(p.Muted))
		})
		SomeText(summary, s.FontSize(FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
	})
}

func SettingsUnavailable(label string) {
	t := Theme()
	_, _, _, _, _, trackColor, _, _ := SettingsSurfacesFor(t)
	h := WorkspaceControlSize(26)
	padX := float32(12)
	r := float32(7)
	fontSize := FontLabel
	if UsesTouchControls() {
		h = max(h, 38)
		padX = 14
		r = 9
		fontSize = FontReading
	}
	b := ui.ButtonBase().Label(label).Style(s.Height(h), s.MinWidth(104), s.Padding(0, padX), s.Radius(r), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(trackColor), s.BorderWidth(1), s.BorderColor(s.Palette.
		Text.Alpha(.09))).Disabled(true)
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(fontSize), s.SingleLine(true), s.TextColor(s.Palette.Text.Alpha(.45)))
	})
}

func SettingsSegmented(key any, value *ui.Signal[int], labels ...string) ui.Element {
	return SettingsSegmentedCustom(key, MotionControlAnim(MotionContextMode()), 10, value, labels...)
}

type MotionSegmentedOpts struct {
	Key      string
	Label    string
	MinWidth func() float32
	// Mode is where the animation style is kept, as a MotionMode.
	Mode     func() *int
	OnChange func()
}

func MotionSegmented(tx locales.Messages, opts MotionSegmentedOpts) ui.Element {
	c := ui.Current()
	at := live.Copy(func() int { return MotionToSegmentIndex(MotionMode(*opts.Mode())) })
	phone := IsPhoneWorkspace()
	return SettingsSegmentedCustom(opts.Key, MotionControlAnim(MotionContextMode()), 5.5, at,
		tx.MotionSnappy(), tx.MotionNatural(), tx.MotionOverdrive(), tx.MotionOff()).
		Label(opts.Label).Style(s.Dynamic(func() s.Attr {
		width := opts.MinWidth()
		if phone {
			in := c.SafeArea().Get()
			width = min(width, max(float32(180), c.Size().Get().Width-in.Left-in.Right-88))
		}
		return s.MinWidth(width)
	})).OnChange(func() {
		*opts.Mode() = int(SegmentIndexToMotion(at.Peek()))
		if opts.OnChange != nil {
			opts.OnChange()
		}
	})
}

// ModelEffort is a model with how it runs, as the button that chooses it says.
type ModelEffort struct {
	Engine      string
	ModelName   string
	EffortLabel string
	IsFast      bool
	Is1M        bool
	IsUltra     bool
}

// says is all of it in words.
func (m ModelEffort) says(tx locales.Messages) string {
	words := m.ModelName
	if m.EffortLabel != "" {
		words += " · " + m.EffortLabel
	}
	if m.Is1M {
		words += " · 1M"
	}
	if m.IsUltra {
		words += " · " + tx.ClaudeOptionUltracode()
	}
	return words
}

type SettingsModelEffortPillOpts struct {
	Key string
	// Now is the model that is chosen, which the button follows. IsOpen tells
	// while its menu is open, and Disabled, when given, while it cannot be
	// pressed.
	Now              func() ModelEffort
	IsOpen, Disabled func() bool
	FillWidth        bool
	MinWidth         float32
	MaxWidth         float32
}

func RenderSettingsModelEffortPill(p Palette, tertiary, secondary s.Color, tx locales.Messages, opts SettingsModelEffortPillOpts) ui.Element {
	t := Theme()
	now, open := live.Of(opts.Now), live.Of(opts.IsOpen)
	// A finger gets the same box as the other selects on a phone.
	touch := UsesTouchControls() || IsPhoneWorkspace()
	height, radius := float32(28), float32(8)
	if touch {
		height, radius = 34, 9
	}
	pill := ui.ButtonBase().Key(opts.Key).
		Style(s.Height(height), s.Padding(0, 8, 0, 10), s.Radius(radius), s.Gap(6), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Disabled(s.Opacity(0.275))).
		Label(func() string { return now().says(tx) }).AccessSelected(open)
	if opts.Disabled != nil {
		pill.Disabled(live.Of(opts.Disabled))
	}
	if opts.FillWidth {
		pill.Style(s.Width(s.Fill))
	} else {
		pill.Style(s.NoShrink(true))
	}
	if opts.MinWidth > 0 {
		pill.Style(s.MinWidth(opts.MinWidth))
	}
	if opts.MaxWidth > 0 {
		pill.Style(s.MaxWidth(opts.MaxWidth))
	}
	ApplyInteractivePressScale(pill, 0.975, 0.95, false)
	if touch {
		SoftFill(pill, t)
	} else {
		SettingsControlFill(pill).Style(s.BorderWidth(1), s.BorderColor(t.Text.Alpha(0.12)))
	}
	pill.Style(Holds(open, s.Background(p.Accent.Alpha(0.10)), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(0.40)))).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0), s.Grow(1)).Children(func() {
			ui.DynamicOn(now, func(m ModelEffort) {
				EngineBrandIcon(m.Engine).StandardView(p.Text).Style(s.NoShrink(true))
				ui.Text(m.ModelName).Style(s.FontSize(FontBody), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
				if m.EffortLabel != "" {
					ui.Text("·").Style(s.FontSize(FontLabel), s.TextColor(tertiary), s.NoShrink(true))
					ui.Text(m.EffortLabel).Style(s.FontSize(FontLabel), s.TextColor(secondary), s.SingleLine(true), s.NoShrink(true))
				}
				if m.Is1M {
					ui.Text("1M").Style(s.FontSize(FontCaption), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(p.Accent), s.SingleLine(true), s.NoShrink(true))
				}
				if m.IsUltra {
					ui.Text(tx.ClaudeOptionUltracode()).Style(s.FontSize(FontCaption), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(p.Accent), s.SingleLine(true), s.NoShrink(true))
				}
				if m.IsFast {
					AgentBoltIcon.StandardView(p.Accent).Style(s.NoShrink(true))
				}
			})
		})
		if touch {
			ChevronUpDown.StandardView(t.TextMuted).Style(s.NoShrink(true))
			return
		}
		ui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(t.Text.Alpha(0.06))).Children(func() {
			ChevronUpDown.StandardView(t.TextMuted)
		})
	})
	return pill
}
