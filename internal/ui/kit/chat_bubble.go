package kit

import "github.com/egoist/mygo/ui"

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
	el := ui.Column(c.Key(key)).MinWidth(0).MaxWidth(BotBubbleWidth).Padding(8, 14).Background(bg)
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
	el.MaxWidth(BotBubbleWidth).Padding(8, 14).Radius(bubbleRadius).Background(bg).Border(0, ui.Transparent)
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
	h, font := float32(32), float32(13)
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
func FadeIn(c *ui.Context, el ui.Element, still bool) {
	if still || c.Instant() {
		return
	}
	if shown := ui.Local(el, "fade-in", func() bool { return false }); !*shown {
		*shown = true
		el.Jump("fade-in", 0)
	}
	el.Opacity(el.AnimateTo("fade-in", 1, MotionControlAnim(MotionContextMode(c))))
}

// ChatPill is something to say with one click, under a message.
func ChatPill(c *ui.Context, key any, label string) ui.Element {
	p := Colors(c.Theme().Dark)
	font := float32(13)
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
