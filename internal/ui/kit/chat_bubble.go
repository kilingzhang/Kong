package kit

import (
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// The chat with a bot looks like a messenger: what the bot says on the left,
// what the user says on the right, and in the middle what nobody said: short
// lines for what happened, and the cards the user answers.

const (
	// BotChatColumn is the width of the chat with a bot.
	BotChatColumn = float32(680)
	// BotBubbleWidth is the most a bubble takes of it.
	BotBubbleWidth = float32(460)
	// BotCardWidth is the width of a card in the chat.
	BotCardWidth = float32(400)
	// BotBubbleGap separates bubbles said in one go, BotTurnGap two speakers.
	BotBubbleGap = float32(3)
	BotTurnGap   = float32(10)
	// SpeakerSide is the picture of who speaks, as high as a bubble of one
	// line, and SpeakerGap keeps it off the bubble.
	SpeakerSide = float32(36)
	SpeakerGap  = float32(8)
	// BubblePad is the space on either side of what a bubble says. A speaker's
	// name stands over the words, as far in.
	BubblePad = float32(14)

	bubbleRadius = float32(19)
	bubbleInner  = float32(7)
)

// BubbleColors are the colors of a bubble and of the text in it.
func BubbleColors(dark, mine bool) (bg, text ui.Color) {
	switch {
	case mine && dark:
		return ui.Hex("#414a70"), ui.Hex("#ffffff")
	case mine:
		return ui.Hex("#232639"), ui.Hex("#ffffff")
	case dark:
		return ui.Hex("#202539"), Colors(true).Text
	}
	return ui.Hex("#e6e9f3"), Colors(false).Text
}

// ChatBubble is one thing said in the chat.
type ChatBubble struct {
	Mine bool // the user said it
	// After and Before say that the same speaker has a bubble right above, or
	// right under, this one, which then share their inner corners.
	After, Before bool
	// Glass lets the window's material show through what the Bot says.
	Glass bool
}

// RenderChatBubble draws the bubble; the caller fills it.
func RenderChatBubble(c *ui.Context, key any, b ChatBubble) ui.Element {
	bg, _ := BubbleColors(c.Theme().Dark, b.Mine)
	if b.Glass && !b.Mine {
		bg = c.Theme().Text.Alpha(.08)
	}
	above, below := bubbleRadius, bubbleRadius
	if b.After {
		above = bubbleInner
	}
	if b.Before {
		below = bubbleInner
	}
	el := ui.Column(c.Key(key)).MinWidth(0).MaxWidth(BotBubbleWidth).Padding(8, BubblePad).Background(bg)
	if b.Mine {
		return el.AlignSelf(ui.End).Radius(bubbleRadius, above, below, bubbleRadius)
	}
	return el.AlignSelf(ui.Start).Radius(above, bubbleRadius, bubbleRadius, below)
}

// InUserBubble draws what stands in the user's bubble, which is dark in both
// appearances. p is the dark palette the app shows.
func InUserBubble(c *ui.Context, p Palette, draw func(t *ui.Theme, p Palette)) {
	t := *DarkThemeLike(c.Theme(), p)
	_, p.Text = BubbleColors(true, true)
	t.Text = p.Text
	ui.Themed(c, &t).MinWidth(0).Background(ui.Transparent).Children(func() { draw(&t, p) })
}

// RenderSpeaker puts body next to the place for the picture of who speaks: on
// the left for the bot, on the right for the user. The place stays empty when
// picture is nil, so that everything one speaker says lines up.
func RenderSpeaker(c *ui.Context, mine bool, picture, body func()) {
	ui.Row(c).FillWidth().MinWidth(0).Gap(SpeakerGap).AlignItems(ui.Start).Children(func() {
		place := func() {
			ui.Box(c.Key("speaker")).Size(SpeakerSide, SpeakerSide).Shrink(0).Children(func() {
				if picture != nil {
					picture()
				}
			})
		}
		if !mine {
			place()
		}
		ui.Column(c.Key("says")).Grow(1).Basis(0).MinWidth(0).Children(body)
		if mine {
			place()
		}
	})
}

// PaintUserBubble gives el, which stands alone, the look of what the user said.
func PaintUserBubble(c *ui.Context, el ui.Element) {
	bg, _ := BubbleColors(c.Theme().Dark, true)
	el.MaxWidth(BotBubbleWidth).Padding(8, BubblePad).Radius(bubbleRadius).Background(bg).Border(0, ui.Transparent)
}

// RenderBotCard is a raised card in the chat, for what needs more than words.
// It stands in the middle of the chat, as wide as the chat on the phone.
func RenderBotCard(c *ui.Context, key any) ui.Element {
	t := c.Theme()
	p := Colors(t.Dark)
	shadow := ui.RGBA(23, 25, 38, .05)
	if t.Dark {
		shadow = ui.RGBA(0, 0, 0, .22)
	}
	return ui.Column(c.Key(key)).FillWidth().MaxWidth(BotCardWidth).AlignSelf(ui.Center).MinWidth(0).Radius(17).
		Background(p.SurfaceRaised).Border(1, p.Border).Shadow(0, 3, 12, 0, shadow).Clip()
}

// ChatButton is a button in a card of the chat. One per card is primary.
func ChatButton(c *ui.Context, key any, label string, primary bool) ui.Element {
	t := c.Theme()
	p := Colors(t.Dark)
	h, font := float32(32), FontBody
	if UsesTouchControls(c) || IsPhoneWorkspace(c) {
		h, font = 38, FontHeading
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(h).Padding(0, 14).Radius(10).Center().Shrink(0)
	fill, tone := p.Text.Alpha(.07), p.Text
	if primary {
		fill, tone = p.Accent, p.AccentOnSolid
	}
	switch {
	case b.Pressed() && primary:
		fill = fill.Mix(ui.Hex("#000000"), .12)
	case b.Pressed():
		fill = p.Text.Alpha(.14)
	case TouchHover(c, b) && primary:
		fill = fill.Mix(ui.Hex("#ffffff"), .10)
	case TouchHover(c, b):
		fill = p.Text.Alpha(.11)
	}
	b.Background(fill)
	ApplyHoverColorTransition(c, b)
	ApplyTouchPressScale(c, b, .97, MotionContextDisabled(c))
	b.Children(func() { ui.Text(c, label).FontSize(font).FontWeight(WeightStrong).TextColor(tone).SingleLine() })
	return b
}

// FadeIn lets el appear softly the first time it is drawn.
func FadeIn(c *ui.Context, el ui.Element, still bool) { RiseIn(c, el, 0, 0, still) }

// RiseIn lets el appear softly the first time it is drawn, after wait, from as
// far below its place.
func RiseIn(c *ui.Context, el ui.Element, below float32, wait time.Duration, still bool) {
	if still || c.Instant() {
		return
	}
	if shown := ui.Local(el, "fade-in", func() bool { return false }); !*shown {
		*shown = true
		el.Jump("fade-in", 0)
	}
	anim := MotionControlAnim(MotionContextMode(c))
	anim.Delay = wait
	at := el.AnimateTo("fade-in", 1, anim)
	el.Opacity(max(0, min(at, 1)))
	if below != 0 && at != 1 {
		el.Translate(0, below*(1-at))
	}
}

// PopIn lets a message that has just come grow out of its lower left corner.
// Only the first drawing decides whether it is new.
func PopIn(c *ui.Context, el ui.Element, fresh, still bool) {
	pops := ui.Local(el, "pops", func() bool { return fresh && !still && !c.Instant() })
	if !*pops {
		return
	}
	if begun := ui.Local(el, "pop-begun", func() bool { return false }); !*begun {
		*begun = true
		el.Jump("pop", 0)
	}
	at := el.AnimateTo("pop", 1, ui.Animation{Duration: 250 * time.Millisecond, Ease: ui.CubicBezier(.23, 1, .32, 1)})
	el.Opacity(max(0, min(at, 1)))
	if at != 1 {
		el.TransformOrigin(0, 1).Scale(.85+.15*at, .85+.15*at)
	}
}

// ChatPill is something to say with one click, under a message.
func ChatPill(c *ui.Context, key any, label string) ui.Element {
	p := Colors(c.Theme().Dark)
	font := FontBody
	if UsesTouchControls(c) || IsPhoneWorkspace(c) {
		font = FontHeading
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).MinHeight(font*1.4+14).Padding(6, 13).Radius(17).Center().MinWidth(0).Background(p.SurfaceRaised)
	tone := p.Text
	if hot := TouchHover(c, b) || b.Pressed(); hot {
		b.Border(1, p.Accent)
		tone = p.AccentOnContainer
	} else {
		b.Border(1, p.BorderStrong)
	}
	ApplyHoverColorTransition(c, b)
	ApplyTouchPressScale(c, b, .97, MotionContextDisabled(c))
	b.Children(func() { ui.Text(c, label).FontSize(font).LineHeight(1.35).TextColor(tone) })
	return b
}

const (
	typingCycle = 1200 * time.Millisecond
	typingStep  = 150 * time.Millisecond
	typingFrame = 40 * time.Millisecond
)

// RenderTypingDots are the three dots of somebody who is about to say
// something.
func RenderTypingDots(c *ui.Context, tone ui.Color, still bool) ui.Element {
	still = still || c.Instant() || c.WindowHidden()
	box := ui.Box(c).Size(24, 16).Shrink(0).AccessHidden(true)
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		now := time.Duration(pt.Now().UnixNano())
		for i := range 3 {
			lift := float32(.5)
			if !still {
				// Each dot rises and falls in the first half of its turn, a
				// little after the one before it.
				at := float64((now-time.Duration(i)*typingStep)%typingCycle) / float64(typingCycle)
				lift = float32(max(0, math.Sin(at*2*math.Pi)))
			}
			up := lift * 3
			if still {
				up = 0
			}
			pt.Fill(ui.Rect{X: r.X + float32(i)*9, Y: r.Y + r.H/2 - 3 - up, W: 6, H: 6}, tone.Alpha(.4+.5*lift), 3)
		}
		if !still {
			pt.After(typingFrame)
		}
	})
	return box
}

// ReactionDrop is how far a reaction hangs below its bubble.
const ReactionDrop = float32(12)

// RenderBubbleQuote is the message a bubble answers, one line above its text.
func RenderBubbleQuote(c *ui.Context, text string, tone ui.Color) {
	if text == "" {
		return
	}
	ui.Row(c.Key("bubble-quote")).MinWidth(0).Gap(7).Margin(0, 0, 5, 0).AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(2.5).Radius(2).Shrink(0).Background(tone.Alpha(.45))
		ui.Text(c, text).FontSize(FontLabel).LineHeight(1.4).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
	})
}

// Reactions are the emoji on a bubble: the one the other side put there, which
// nobody here can change, and the user's own, which a click takes back.
type Reactions struct {
	Theirs string
	Mine   []string
	// Right hangs them on the right corner, for a bubble on the left.
	Right  bool
	Remove func(emoji string)
	// RemoveLabel says what a click on one of the user's own does.
	RemoveLabel func(emoji string) string
}

func (r Reactions) Empty() bool { return r.Theirs == "" && len(r.Mine) == 0 }

// RenderReactions puts the emoji on the corner of the bubble it is drawn in.
func RenderReactions(c *ui.Context, p Palette, r Reactions) {
	if r.Empty() {
		return
	}
	_, _, _, _, _, _, _, raised := SettingsSurfacesFor(c.Theme())
	row := ui.Row(c.Key("reaction")).Absolute().Bottom(-ReactionDrop).Height(24).Padding(0, 5).Radius(12).AlignItems(ui.Center).
		Background(raised).Border(1, p.Border)
	if r.Right {
		row.Right(-8)
	} else {
		row.Left(-8)
	}
	row.Children(func() {
		if r.Theirs != "" {
			ui.Row(c.Key("theirs")).Height(20).Padding(0, 2).Center().Children(func() { ui.Text(c, r.Theirs).FontSize(FontCaption).SingleLine() })
		}
		for _, e := range r.Mine {
			b := ui.ButtonBase(c.Key("mine-"+e)).Height(20).Padding(0, 2).Radius(10).Center().Label(r.RemoveLabel(e)).Tooltip(r.RemoveLabel(e))
			if TouchHover(c, b) || b.Pressed() {
				b.Background(p.Hover)
			}
			b.Children(func() { ui.Text(c, e).FontSize(FontCaption).SingleLine() })
			BindTouchClick(c, b, func() { r.Remove(e) })
		}
	})
}

// ReactionPicker is a row of emoji to put on a message. On marks those that are
// there already.
type ReactionPicker struct {
	Emoji []string
	On    []string
	Side  float32
	Label func(emoji string, on bool) string
	Pick  func(emoji string, on bool)
}

func (r ReactionPicker) Render(c *ui.Context, p Palette, still bool) {
	ui.Row(c.Key("reaction-picker")).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		for _, e := range r.Emoji {
			on := slices.Contains(r.On, e)
			b := ui.ButtonBase(c.Key("pick-"+e)).Size(r.Side, r.Side).Radius(r.Side / 2).Center().Label(r.Label(e, on)).AccessSelected(on)
			hovered := TouchHover(c, b)
			if hovered || on {
				b.Background(p.Hover)
			}
			scale := float32(1)
			switch {
			case b.Pressed():
				scale = .95
			case hovered:
				scale = 1.2
			}
			b.Children(func() {
				face := ui.Box(c).Center()
				if !still {
					scale = face.AnimateTo("scale", scale, MotionMicroAnim(MotionContextMode(c)))
				}
				if scale != 1 {
					face.TransformOrigin(.5, .5).Scale(scale, scale)
				}
				face.Children(func() { ui.Text(c, e).FontSize(FontHeading).SingleLine() })
			})
			BindTouchClick(c, b, func() { r.Pick(e, on) })
		}
	})
}
