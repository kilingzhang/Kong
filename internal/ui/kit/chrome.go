package kit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/ui/live"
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
	Secondary    s.Color
	Tertiary     s.Color
	Rail         s.Color
	CardBg       s.Color
	CardBorder   s.Color
	UserBubbleBg s.Color
}

type PreviewCardColors struct {
	HeaderBg    s.Color
	FooterBg    s.Color
	SubHeaderBg s.Color
	StickyBg    s.Color
	FloatBg     s.Color
	Sep         s.Color
	BadgeBg     s.Color
	BadgeBorder s.Color
	AddBg       s.Color
	AddBar      s.Color
	DelBg       s.Color
	DelBar      s.Color
	HunkBg      s.Color
}

// CreationHeader says which of Creation's controls have room in the header of
// its pane.
type CreationHeader struct {
	ShowStatusPill      bool
	ShowStatusText      bool
	ShowInlineActions   bool
	ShowInlineSecondary bool
	ShowInlineTimeline  bool
}

// LeafAction is a small button with an icon in a pane's bar.
func LeafAction(p Palette, tone s.Color, key string, icon IconRef, label string, action func()) {
	leafButton(p, key, label, action).Children(func() { icon.ActionView(tone) })
}

// LeafCopy is a LeafAction that puts text on the clipboard, and says done for a
// moment then.
func LeafCopy(p Palette, key string, icon IconRef, label, done string, text func() string) {
	copied, copy := CopySays()
	name := func() string {
		if copied() {
			return done
		}
		return label
	}
	leafButton(p, key, name, func() { copy(text()) }).Children(func() {
		SwappingIcon(copied, func() { icon.ActionView(p.Muted) }, func() { CopiedIcon.ActionView(p.Success) })
	})
}

func leafButton[V ui.StringValue](p Palette, key string, label V, action func()) ui.Element {
	size, radius := float32(24), float32(6)
	if UsesTouchControls() {
		size, radius = 40, 8
	}
	b := ui.ButtonBase().Key(key).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(radius), s.Align(s.Center), s.Justify(s.Center),
		Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).Label(label).Tooltip(label)
	ApplyHoverColorTransition(b)
	ApplyTouchPressScale(b, 0.92, MotionContextDisabled())
	BindTouchClick(b, func() {
		PlayTouchHapticSelection()
		if action != nil {
			action()
		}
	})
	return b
}

// RenderFilePreviewEmptyCard stands in place of a file. Without an icon it is a
// place that has nothing yet, under the planet.
func RenderFilePreviewEmptyCard(p Palette, icon IconRef, title, body string, actions func()) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Column().Style(s.MaxWidth(420), s.MinWidth(0), s.Padding(20), s.Gap(10), s.Radius(12), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border), s.Align(s.Center)).Selectable().Children(func() {
			if icon == (IconRef{}) {
				RenderEmptyMark(p)
			} else {
				ui.Box().Style(s.Width(32), s.Height(32), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.Border)).
					DrawOver(func(pt *ui.Painter, r ui.Rect) {
						_, _, tertiary := PixelAccents(IsDark(), p)
						DrawPixelCornerBrackets(pt, ui.Rect{X: r.X - 3, Y: r.Y - 3, W: r.W + 6, H: r.H + 6}, 4, 1.5, tertiary.Alpha(0.55))
					}).Children(func() {
					icon.StandardView(p.Muted)
				})
			}
			ui.Text(title).Style(s.FontSize(FontReading), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(p.Text), s.TextAlign(s.Center))
			if body != "" {
				ui.Text(body).Style(s.FontSize(FontLabel), s.TextColor(p.Muted), s.TextAlign(s.Center))
			}
			if actions != nil {
				ui.Row().Style(s.Padding(4, 0, 0, 0), s.Gap(8), s.Wrap(true), s.Justify(s.Center)).Children(actions)
			}
		})
	})
}

func RenderPreviewShellButton(p Palette, key string, icon IconRef, label string, onClick func()) {
	PreviewShellButton(p, key, icon, label).OnClick(onClick)
}

// PreviewShellButton is a button with an icon and a label under what a pane
// says in place of its content.
func PreviewShellButton(p Palette, key string, icon IconRef, label string) ui.Element {
	btn := ui.ButtonBase().Key(key).Style(s.Height(28), s.Padding(0, 11), s.Radius(6), s.Gap(6), s.Align(s.Center), s.Justify(s.Center), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.BorderStrong)).Label(label)
	btn.Style(Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
	ApplyHoverColorTransition(btn)
	ApplyTouchPressScale(btn, 0.96, MotionContextDisabled())
	btn.Children(func() {
		icon.StandardView(p.Text)
		ui.Text(label).Style(s.FontSize(FontLabel), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(p.Text), s.SingleLine(true))
	})
	return btn
}

// paneDims is how long a pane takes to step back as the user turns to another.
const paneDims = 160 * time.Millisecond

var paneDim = ui.NewShared[*ui.Animated](nil)

// PaneStepsBack makes a pane with content that steps back, softly, while
// another one is in use, as far as DimPane and RenderInactivePaneFadeScrim say
// in it.
func PaneStepsBack(inactive func() bool, content func()) {
	inactive = live.Of(inactive)
	anim := ui.Animation{Duration: paneDims, Ease: MotionEaseOut}
	if MotionContextDisabled() {
		anim = MotionInstantDrag
	}
	dim := ui.NewAnimated(BoolToFloat(inactive()), anim)
	ui.Watch(inactive, func(back, _ bool) { dim.Animate(BoolToFloat(back), anim) })
	paneDim.With(dim, content)
}

// PaneDim is how far the pane being made has stepped back, from 0 to 1.
func PaneDim() func() float32 {
	if dim := paneDim.Value(); dim != nil {
		return dim.Get
	}
	return live.Just(float32(0))
}

// DimPane has el, a part of a pane, show through as far as to while another
// pane is in use.
func DimPane(el ui.Element, to float32) {
	if dim := paneDim.Value(); dim != nil {
		el.Style(ui.LiveOpacity(func() float32 { return 1 - (1-to)*dim.Get() }))
	}
}

// RenderInactivePaneFadeScrim washes a pane in the color of what is inactive
// while another one is in use.
func RenderInactivePaneFadeScrim(dark bool, p Palette, inactive s.Color) {
	dim := paneDim.Value()
	if dim == nil {
		return
	}
	base := inactive
	if base.A < 255 {
		if dark {
			base = p.Canvas
		} else {
			base = ShellGlassBackdrop(p).Mix(p.Text, 0.10)
		}
	}
	ui.Box().Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.Background(base.Alpha(0.32)), ui.LiveOpacity(dim)).
		IgnoreInput(true).AccessHidden(true)
}

// StyleMediaToggle shows on btn whether what it switches is on.
func StyleMediaToggle(p Palette, btn ui.Element, active func() bool) {
	btn.Style(Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)),
		Holds(active, s.Background(p.AccentContainer), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.28))))
}

func TokenizeLine(lang *editor.Language, ct *editor.Theme, state uint64, line string, fallback s.Color) ([]ui.Span, uint64) {
	if lang == nil || lang.Tokenizer == nil {
		if line == "" {
			return []ui.Span{{Text: " ", Style: s.TextColor(fallback)}}, state
		}
		return []ui.Span{{Text: line, Style: s.TextColor(fallback)}}, state
	}
	toks, nextState := lang.Tokenizer.Tokenize(line, state, nil)
	if len(toks) == 0 {
		if line == "" {
			return []ui.Span{{Text: " ", Style: s.TextColor(fallback)}}, nextState
		}
		return []ui.Span{{Text: line, Style: s.TextColor(fallback)}}, nextState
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
		look := s.TextColor(col)
		if st := ct.Tokens[tok.Kind]; st.Bold {
			look = s.Of(look, s.FontWeight(WeightStrong))
		} else if st.Italic {
			look = s.Of(look, s.Italic(true))
		}
		spans = append(spans, ui.Span{Text: line[start:end], Style: look})
		start = end
	}
	if start < len(line) {
		spans = append(spans, ui.Span{Text: line[start:], Style: s.TextColor(fallback)})
	}
	if len(spans) == 0 {
		return []ui.Span{{Text: " ", Style: s.TextColor(fallback)}}, nextState
	}
	return spans, nextState
}

func RenderToolCardBadge(bg, border, fg s.Color, label string, tnum bool) {
	box := ui.Box().Style(s.Padding(1, 5), s.Radius(4), s.Background(bg), s.NoShrink(true))
	if border.A > 0 {
		box.Style(s.BorderWidth(0.5), s.BorderColor(border))
	}
	box.Children(func() {
		txt := ui.Text(label).Style(s.FontSize(FontMicro), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(fg), s.SingleLine(true))
		if tnum {
			txt.Style(s.FontFeatures("tnum"))
		}
	})
}

func AgentReqPillBadge(bg, border, fg s.Color, label string, tnum bool) {
	box := ui.Box().Style(s.Padding(2, 7), s.Radius(5), s.Background(bg), s.NoShrink(true))
	if border.A > 0 {
		box.Style(s.BorderWidth(0.5), s.BorderColor(border))
	}
	box.Children(func() {
		txt := ui.Text(label).Style(s.FontSize(FontCaption), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(fg), s.SingleLine(true))
		if tnum {
			txt.Style(s.FontFeatures("tnum"))
		}
	})
}

// chevron is a chevron in a box as wide as width and as high as height.
func chevron[V s.ColorValue](icon IconRef, width, height, scale float32, color V) ui.Element {
	return ui.Box().Style(s.Width(width), s.Height(height), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Scale(scale)).
		Children(func() { icon.StandardView(color) })
}

// turns has box, which points right, point down while open holds.
func turns(box ui.Element, open func() bool) ui.Element {
	box.Style(s.When(live.Of(open), s.Rotate(90)))
	return motion(box, func(mode MotionMode) *ui.Transition {
		return &ui.Transition{Animation: MotionDisclosureAnimForMode(mode), Pose: true}
	})
}

// turning is turns, but for an open of nil, with which box never does.
func turning(box ui.Element, open func() bool) ui.Element {
	if open == nil {
		return box
	}
	return turns(box, open)
}

// RenderDisclosureChevron draws a chevron that points right, turned by degrees.
func RenderDisclosureChevron[V s.ColorValue](width, scale, degrees float32, color V) ui.Element {
	return chevron(ChevronRightIcon, width, UIIconSize, scale, color).Style(s.Rotate(degrees))
}

// RenderFoldChevron draws the chevron of what unfolds: it points right, and
// turns down while open holds.
func RenderFoldChevron[V s.ColorValue](width, scale float32, open func() bool, color V) ui.Element {
	return turns(chevron(ChevronRightIcon, width, UIIconSize, scale, color), open)
}
