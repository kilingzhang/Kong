package kit

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// TextSelectionSource describes a non-chat selection origin (e.g., file preview,
// diff view, PR surface, wire inspector) so built-in actions can format citations.
type TextSelectionSource struct {
	Kind      string // "chat", "file", "diff", "pr", "wire", "hive"
	FilePath  string
	ServerID  string // machine holding FilePath; empty means the chat's machine
	IsDir     bool
	StartLine int
	EndLine   int
}

type PreviewTones struct {
	Secondary    ui.Color
	Tertiary     ui.Color
	Rail         ui.Color
	CardBg       ui.Color
	CardBorder   ui.Color
	UserBubbleBg ui.Color
}

type PreviewCardColors struct {
	HeaderBg    ui.Color
	FooterBg    ui.Color
	SubHeaderBg ui.Color
	StickyBg    ui.Color
	FloatBg     ui.Color
	Sep         ui.Color
	BadgeBg     ui.Color
	BadgeBorder ui.Color
	AddBg       ui.Color
	AddBar      ui.Color
	DelBg       ui.Color
	DelBar      ui.Color
	HunkBg      ui.Color
}

func LeafAction(c *ui.Context, p Palette, tone ui.Color, key string, icon IconRef, label string, action func()) {
	size := float32(24)
	radius := float32(6)
	if UsesTouchControls(c) {
		size = 40
		radius = 8
	}
	b := ui.ButtonBase(c.Key(key)).Size(size, size).Shrink(0).Radius(radius).Center().Label(label).Tooltip(label)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if TouchHover(c, b) {
		b.Background(p.Hover)
	}
	ApplyHoverColorTransition(c, b)
	ApplyTouchPressScale(c, b, 0.92, c.Preferences().ReduceMotion)
	b.Children(func() { icon.ActionView(c, tone) })
	BindTouchClick(c, b, func() {
		PlayTouchHapticSelection(c)
		if action != nil {
			action()
		}
	})
}

// RenderFilePreviewEmptyCard stands in place of a file. Without an icon it is a
// place that has nothing yet, under the planet.
func RenderFilePreviewEmptyCard(c *ui.Context, p Palette, icon IconRef, title, body string, actions func()) {
	ui.Column(c).Fill().Padding(24).Center().Children(func() {
		ui.Column(c).MaxWidth(420).MinWidth(0).Padding(20).Gap(10).Radius(12).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).AlignItems(ui.Center).Selectable().Children(func() {
			if icon == (IconRef{}) {
				RenderEmptyMark(c, p)
			} else {
				ui.Box(c).Size(32, 32).Radius(9).Center().Background(p.SurfaceRaised).Border(0.5, p.Border).
					DrawOver(func(pt *ui.Painter, r ui.Rect) {
						_, _, tertiary := PixelAccents(c.Theme().Dark, p)
						DrawPixelCornerBrackets(pt, ui.Rect{X: r.X - 3, Y: r.Y - 3, W: r.W + 6, H: r.H + 6}, 4, 1.5, tertiary.Alpha(0.55))
					}).Children(func() {
					icon.StandardView(c, p.Muted)
				})
			}
			ui.Text(c, title).FontSize(FontReading).FontWeight(WeightStrong).TextColor(p.Text).TextAlign(ui.Center)
			if body != "" {
				ui.Text(c, body).FontSize(FontLabel).TextColor(p.Muted).TextAlign(ui.Center)
			}
			if actions != nil {
				ui.Row(c).Padding(4, 0, 0, 0).Gap(8).Wrap().Justify(ui.Center).Children(actions)
			}
		})
	})
}

func RenderPreviewShellButton(c *ui.Context, p Palette, key string, icon IconRef, label string, onClick func()) {
	PreviewShellButton(c, p, key, icon, label).OnClick(onClick)
}

// PreviewShellButton is a button with an icon and a label under what a pane
// says in place of its content.
func PreviewShellButton(c *ui.Context, p Palette, key string, icon IconRef, label string) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Height(28).Padding(0, 11).Radius(6).Gap(6).Center().
		Background(p.SurfaceRaised).Border(0.5, p.BorderStrong).Label(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	}
	ApplyHoverColorTransition(c, btn)
	ApplyTouchPressScale(c, btn, 0.96, c.Preferences().ReduceMotion)
	btn.Children(func() {
		icon.StandardView(c, p.Text)
		ui.Text(c, label).FontSize(FontLabel).FontWeight(WeightMedium).TextColor(p.Text).SingleLine()
	})
	return btn
}

// paneDims is how long a pane takes to step back as the user turns to another.
const paneDims = 160 * time.Millisecond

type paneDimKey struct{}

// PaneDim is how far the pane with key has stepped back for the one in use, from
// 0 to 1, for what is drawn next: RenderInactivePaneFadeScrim and DimPane go by it.
func PaneDim(c *ui.Context, key string, inactive bool) float32 {
	name, dim := "pane-dim-"+key, BoolToFloat(inactive)
	if MotionContextDisabled(c) {
		c.Root().Jump(name, dim)
	} else {
		dim = c.Root().AnimateTo(name, dim, ui.Animation{Duration: paneDims, Ease: MotionEaseOut})
	}
	*ui.Local(c.Root(), paneDimKey{}, func() float32 { return 1 }) = dim
	return dim
}

// DimPane lets el, which stands for a pane that is not in use, show through as
// far as to.
func DimPane(c *ui.Context, el ui.Element, to float32) {
	el.Opacity(1 - (1-to)*shownPaneDim(c))
}

func shownPaneDim(c *ui.Context) float32 {
	return *ui.Local(c.Root(), paneDimKey{}, func() float32 { return 1 })
}

func RenderInactivePaneFadeScrim(c *ui.Context, dark bool, p Palette, inactive ui.Color) {
	base := inactive
	if base.A < 255 {
		if dark {
			base = p.Canvas
		} else {
			base = ShellGlassBackdrop(p).Mix(p.Text, 0.10)
		}
	}
	ui.Box(c).Absolute().Fill().IgnoreInput(true).AccessHidden(true).Background(base.Alpha(0.32 * shownPaneDim(c)))
}

func StyleMediaToggle(p Palette, btn ui.Element, active bool) {
	if active {
		btn.Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.28))
	} else if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	}
}

func TokenizeLine(lang *editor.Language, ct *editor.Theme, state uint64, line string, fallback ui.Color) ([]ui.Span, uint64) {
	if lang == nil || lang.Tokenizer == nil {
		if line == "" {
			return []ui.Span{{Text: " ", Color: fallback}}, state
		}
		return []ui.Span{{Text: line, Color: fallback}}, state
	}
	toks, nextState := lang.Tokenizer.Tokenize(line, state, nil)
	if len(toks) == 0 {
		if line == "" {
			return []ui.Span{{Text: " ", Color: fallback}}, nextState
		}
		return []ui.Span{{Text: line, Color: fallback}}, nextState
	}
	spans := make([]ui.Span, 0, len(toks)+1)
	start := 0
	for _, tok := range toks {
		end := min(tok.End, len(line))
		if end <= start {
			continue
		}
		col := fallback
		if c := ct.Tokens[tok.Kind].Color; c.A > 0 {
			col = c
		}
		sp := ui.Span{Text: line[start:end], Color: col}
		if st := ct.Tokens[tok.Kind]; st.Bold {
			sp.Weight = 600
		} else if st.Italic {
			sp.Italic = true
		}
		spans = append(spans, sp)
		start = end
	}
	if start < len(line) {
		spans = append(spans, ui.Span{Text: line[start:], Color: fallback})
	}
	if len(spans) == 0 {
		return []ui.Span{{Text: " ", Color: fallback}}, nextState
	}
	return spans, nextState
}

var (
	pillAppearDuration = 180 * time.Millisecond
	PillFluidEase      = ui.CubicBezier(0.2, 0.8, 0.2, 1)
	PillPressAnim      = ui.Animation{Duration: 150 * time.Millisecond, Ease: PillFluidEase}
)

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func StylePillControl(c *ui.Context, btn ui.Element, tone ui.Color, disabled, disableMotion, dynamicAppear bool) ui.Element {
	if disabled {
		btn.Background(tone.Alpha(0.12)).Opacity(0.4)
		btn.Jump("pill-press", 1)
		return btn
	}
	switch {
	case btn.Pressed():
		btn.Background(tone.Alpha(0.24))
	case btn.Hovered():
		btn.Background(tone.Alpha(0.18))
	default:
		btn.Background(tone.Alpha(0.12))
	}

	pressTarget := float32(1)
	if btn.Pressed() {
		pressTarget = 0.94
	}
	pressScale := float32(1)
	if disableMotion {
		pressScale = btn.Jump("pill-press", pressTarget)
	} else {
		pressScale = btn.AnimateTo("pill-press", pressTarget, PillPressAnim)
	}

	appearScale := float32(1)
	if dynamicAppear && !disableMotion {
		born := ui.Local(btn, "pill-appear-at", func() time.Time { return c.Now() })
		elapsed := c.Now().Sub(*born).Seconds() / pillAppearDuration.Seconds()
		if elapsed < 1 {
			u := PillFluidEase(clamp01(float32(elapsed)))
			appearScale = 0.86 + 0.14*u
			btn.Opacity(u)
			if !UsesTouchControls(c) {
				btn.Blur(2 * (1 - u))
			}
			c.AnimationFrame()
		}
	}

	if totalScale := pressScale * appearScale; totalScale != 1 && !(UsesTouchControls(c) && pressScale < 1) {
		btn.Scale(totalScale, totalScale)
	}
	return btn
}

func RenderToolCardBadge(c *ui.Context, bg, border, fg ui.Color, label string, tnum bool) {
	box := ui.Box(c).Padding(1, 5).Radius(4).Background(bg).Shrink(0)
	if border.A > 0 {
		box.Border(0.5, border)
	}
	box.Children(func() {
		txt := ui.Text(c, label).FontSize(FontMicro).FontWeight(WeightMedium).TextColor(fg).SingleLine()
		if tnum {
			txt.FontFeatures("tnum")
		}
	})
}

func AgentReqPillBadge(c *ui.Context, bg, border, fg ui.Color, label string, tnum bool) {
	box := ui.Box(c).Padding(2, 7).Radius(5).Background(bg).Shrink(0)
	if border.A > 0 {
		box.Border(0.5, border)
	}
	box.Children(func() {
		txt := ui.Text(c, label).FontSize(FontCaption).FontWeight(WeightMedium).TextColor(fg).SingleLine()
		if tnum {
			txt.FontFeatures("tnum")
		}
	})
}

func RenderDisclosureChevron(c *ui.Context, width, scale, degrees float32, color ui.Color) {
	box := ui.Box(c).Size(width, UIIconSize).Center().Shrink(0)
	if scale > 0 && scale != 1 {
		box.Scale(scale, scale)
	}
	if degrees != 0 {
		box.Rotate(degrees)
	}
	box.Children(func() {
		ChevronRightIcon.StandardView(c, color)
	})
}
