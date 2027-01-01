package kit

import (
	"math"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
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
func BubbleColors(dark, mine bool) (bg, text s.Color) {
	switch {
	case mine && dark:
		return s.Hex("#414a70"), s.Hex("#ffffff")
	case mine:
		return s.Hex("#232639"), s.Hex("#ffffff")
	case dark:
		return s.Hex("#202539"), Colors(true).Text
	}
	return s.Hex("#e6e9f3"), Colors(false).Text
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
func RenderChatBubble(key any, b ChatBubble) ui.Element {
	bg, _ := BubbleColors(IsDark(), b.Mine)
	if b.Glass && !b.Mine {
		bg = s.Palette.Text.Alpha(.08)
	}
	side := s.Start
	if b.Mine {
		side = s.End
	}
	return ui.Column().Key(key).Style(s.MinWidth(0), s.MaxWidth(BotBubbleWidth), s.Padding(8, BubblePad), s.Background(bg),
		s.AlignSelf(side), BubbleCorners(b.Mine, b.After, b.Before))
}

// BubbleCorners round a bubble, for one that gets another after it while it
// stands.
func BubbleCorners(mine, after, before bool) s.Attr {
	above, below := bubbleRadius, bubbleRadius
	if after {
		above = bubbleInner
	}
	if before {
		below = bubbleInner
	}
	if mine {
		return s.Radius(bubbleRadius, above, below, bubbleRadius)
	}
	return s.Radius(above, bubbleRadius, bubbleRadius, below)
}

// InUserBubble draws what stands in the user's bubble, which is dark in both
// appearances. p is the dark palette the app shows.
func InUserBubble(p Palette, draw func(t *ui.Theme, p Palette)) {
	t := *DarkThemeLike(Theme(), p)
	_, p.Text = BubbleColors(true, true)
	t.Text = p.Text
	ui.Themed(&t).Style(s.MinWidth(0), s.Background(s.Transparent)).Children(func() { draw(&t, p) })
}

// RenderSpeaker puts body next to the place for the picture of who speaks: on
// the left for the bot, on the right for the user. The place stays empty when
// picture is nil, so that everything one speaker says lines up.
func RenderSpeaker(mine bool, picture, body func()) {
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(SpeakerGap), s.Align(s.Start)).Children(func() {
		place := func() {
			ui.Box().Key("speaker").Style(s.Width(SpeakerSide), s.Height(SpeakerSide), s.NoShrink(true)).Children(func() {
				if picture != nil {
					picture()
				}
			})
		}
		if !mine {
			place()
		}
		ui.Column().Key("says").Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(body)
		if mine {
			place()
		}
	})
}

// PaintUserBubble gives el, which stands alone, the look of what the user said.
func PaintUserBubble(el ui.Element) {
	bg, _ := BubbleColors(IsDark(), true)
	el.Style(s.MaxWidth(BotBubbleWidth), s.Padding(8, BubblePad), s.Radius(bubbleRadius), s.Background(bg), s.BorderWidth(0), s.BorderColor(s.Transparent))
}

// RenderBotCard is a raised card in the chat, for what needs more than words.
// It stands in the middle of the chat, as wide as the chat on the phone.
func RenderBotCard(key any) ui.Element {
	t := Theme()
	p := Colors(t.Dark)
	shadow := s.RGBA(23, 25, 38, .05)
	if t.Dark {
		shadow = s.RGBA(0, 0, 0, .22)
	}
	return ui.Column().Key(key).Style(s.Width(s.Fill), s.MaxWidth(BotCardWidth), s.AlignSelf(s.Center), s.MinWidth(0), s.Radius(17), s.Background(p.SurfaceRaised), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 3, Blur: 12, Spread: 0, Color: shadow}), s.Overflow(s.Clip))
}

// ChatButton is a button in a card of the chat. One per card is primary.
func ChatButton(key any, label string, primary bool) ui.Element {
	t := Theme()
	p := Colors(t.Dark)
	h, font := float32(32), FontBody
	if UsesTouchControls() || IsPhoneWorkspace() {
		h, font = 38, FontHeading
	}
	fill, over, down, tone := p.Text.Alpha(.07), p.Text.Alpha(.11), p.Text.Alpha(.14), p.Text
	if primary {
		fill, tone = p.Accent, p.AccentOnSolid
		over, down = fill.Mix(s.Hex("#ffffff"), .10), fill.Mix(s.Hex("#000000"), .12)
	}
	b := fills(ui.ButtonBase().Key(key).Label(label), fill, over, down).Style(s.Height(h), s.Padding(0, 14), s.Radius(10), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	ApplyHoverColorTransition(b)
	ApplyTouchPressScale(b, .97, false)
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(font), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(tone), s.SingleLine(true))
	})
	return b
}

// FadeIn lets el appear softly when it is made.
func FadeIn(el ui.Element, still bool) { RiseIn(el, 0, 0, still) }

// RiseIn lets el appear softly when it is made, after wait, from as far below
// its place.
func RiseIn(el ui.Element, below float32, wait time.Duration, still bool) {
	if still || MotionContextDisabled() {
		return
	}
	anim := MotionControlAnim(MotionContextMode())
	anim.Delay = wait
	el.Style(ui.LiveOpacity(comes(0, 1, anim)))
	if below != 0 {
		el.Style(ui.LivePose(ui.AnimatedPose{Y: comes(below, 0, anim)}))
	}
}

// comes is a value that goes from one to another as soon as it is made.
func comes(from, to float32, anim ui.Animation) *ui.Animated {
	x := ui.NewAnimated(from, anim)
	x.Set(to)
	return x
}

// PopIn lets a message that has just come grow out of its lower left corner.
func PopIn(el ui.Element, fresh, still bool) {
	if !fresh || still || MotionContextDisabled() {
		return
	}
	anim := ui.Animation{Duration: 250 * time.Millisecond, Ease: ui.CubicBezier(.23, 1, .32, 1)}
	el.Style(s.Origin(0, 1), ui.LiveOpacity(comes(0, 1, anim)), ui.LivePose(ui.AnimatedPose{Scale: comes(.85, 1, anim)}))
}

// ChatPill is something to say with one click, under a message.
func ChatPill(key any, label string) ui.Element {
	p := Colors(IsDark())
	font := FontBody
	if UsesTouchControls() || IsPhoneWorkspace() {
		font = FontHeading
	}
	hot := s.Of(s.BorderColor(p.Accent), s.TextColor(p.AccentOnContainer))
	b := ui.ButtonBase().Key(key).Label(label).Style(s.MinHeight(font*1.4+14), s.Padding(6, 13), s.Radius(17), s.Align(s.Center), s.Justify(s.Center), s.MinWidth(0), s.Background(p.SurfaceRaised),
		s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.TextColor(p.Text), Hovered(hot), s.Pressed(hot))
	ApplyHoverColorTransition(b)
	ApplyTouchPressScale(b, .97, false)
	b.Children(func() { ui.Text(label).Style(s.FontSize(font), s.LineHeight(1.35)) })
	return b
}

const (
	typingCycle = 1200 * time.Millisecond
	typingStep  = 150 * time.Millisecond
	typingFrame = 40 * time.Millisecond
)

// RenderTypingDots are the three dots of somebody who is about to say
// something.
func RenderTypingDots(tone s.Color, still bool) ui.Element {
	still = still || MotionContextDisabled()
	hidden := ui.Current().WindowHidden()
	box := ui.Box().Style(s.Width(24), s.Height(16), s.NoShrink(true)).AccessHidden(true)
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
		if !still && !hidden.Peek() {
			pt.RepaintAfter(typingFrame)
		}
	})
	repaintOn(box, hidden.Get)
	return box
}

// ReactionDrop is how far a reaction hangs below its bubble.
const ReactionDrop = float32(12)

// RenderBubbleQuote is the message a bubble answers, one line above its text.
func RenderBubbleQuote(text string, tone s.Color) {
	if text == "" {
		return
	}
	ui.Row().Key("bubble-quote").Style(s.MinWidth(0), s.Gap(7), s.Margin(0, 0, 5, 0), s.Align(s.Stretch)).Children(func() {
		ui.Box().Style(s.Width(2.5), s.Radius(2), s.NoShrink(true), s.Background(tone.Alpha(.45)))
		ui.Text(text).Style(s.FontSize(FontLabel), s.LineHeight(1.4), s.TextColor(tone), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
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
func RenderReactions(p Palette, r Reactions) {
	if r.Empty() {
		return
	}
	_, _, _, _, _, _, _, raised := SettingsSurfacesFor(Theme())
	row := ui.Row().Key("reaction").Style(s.Position(s.Absolute), s.Bottom(-ReactionDrop), s.Height(24), s.Padding(0, 5), s.Radius(12), s.Align(s.Center), s.Background(raised), s.BorderWidth(1), s.BorderColor(p.Border))
	if r.Right {
		row.Style(s.Right(-8))
	} else {
		row.Style(s.Left(-8))
	}
	row.Children(func() {
		if r.Theirs != "" {
			ui.Row().Key("theirs").Style(s.Height(20), s.Padding(0, 2), s.Align(s.Center), s.Justify(s.Center)).Children(func() { ui.Text(r.Theirs).Style(s.FontSize(FontCaption), s.SingleLine(true)) })
		}
		for _, e := range r.Mine {
			b := ui.ButtonBase().Key("mine-"+e).Style(s.Height(20), s.Padding(0, 2), s.Radius(10), s.Align(s.Center), s.Justify(s.Center)).Label(r.RemoveLabel(e)).Tooltip(r.RemoveLabel(e))
			b.Style(Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Hover)))
			b.Children(func() { ui.Text(e).Style(s.FontSize(FontCaption), s.SingleLine(true)) })
			BindTouchClick(b, func() { r.Remove(e) })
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

func (r ReactionPicker) Render(p Palette, still bool) {
	mode := MotionContextMode()
	still = still || MotionContextDisabled()
	ui.Row().Key("reaction-picker").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		for _, e := range r.Emoji {
			on := slices.Contains(r.On, e)
			b := ui.ButtonBase().Key("pick-"+e).Style(s.Width(r.Side), s.Height(r.Side), s.Radius(r.Side/2), s.Align(s.Center), s.Justify(s.Center), Hovered(s.Background(p.Hover))).Label(r.Label(e, on)).AccessSelected(on).Group()
			if on {
				b.Style(s.Background(p.Hover))
			}
			b.Children(func() {
				face := ui.Text(e).Style(s.FontSize(FontHeading), s.SingleLine(true), s.GroupPressed(s.Scale(.95)))
				if !HasTouchPointer() {
					face.Style(s.GroupHover(s.Scale(1.2)))
				}
				if !still {
					face.Style(ui.Animate(&ui.Transition{Animation: MotionMicroAnim(mode), Pose: true}))
				}
			})
			BindTouchClick(b, func() { r.Pick(e, on) })
		}
	})
}
