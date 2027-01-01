package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/chat/answerview"
	"kong/internal/ui/kit"
)

const (
	// agentVisualCardRadius rounds a card, as other conversation cards are
	// rounded (DESIGN.md, the 13pt step of the Fibonacci ladder).
	agentVisualCardRadius = 13
	// agentVisualCardBorder is the card frame's border thickness in content DIPs.
	agentVisualCardBorder = 0.5
	// agentVisualNoticeHeight is the height of a card that is loading or
	// could not load.
	agentVisualNoticeHeight = 64
)

// cardFrame is the look of a card in a conversation.
func (l look) cardFrame() s.Attr {
	return s.Of(s.Width(s.Fill), s.MinWidth(0), s.Radius(agentVisualCardRadius), s.BorderWidth(agentVisualCardBorder), s.BorderColor(l.Tones.CardBorder), s.Background(l.Tones.CardBg))
}

// cardHeader shows a card's title and subtitle, and the button that opens it
// full screen, sized for touch and the chat's text. Without a back it has the
// background of cards, and without full no button.
func (l look) cardHeader(key, title, subtitle string, back s.Color, full func()) {
	answerview.DrawCardHeader(answerview.CardHeader{
		P: l.P, Tones: l.Tones, Tx: l.Tx, Key: key, Title: title, Subtitle: subtitle, Bg: back,
		ButtonSize: kit.WorkspaceControlSize(26), Scale: l.agentCardTextScale(), OnFullscreen: full, Tapped: kit.PlayTouchHapticLight,
	})
}

// cardNotice shows a card's title with what the card is doing, before its
// content shows.
func (l look) cardNotice(title, note string) {
	l.cardSays(title, note, nil, func() { kit.RenderPixelOrbitSpinner(16, l.T.Dark, l.P, kit.MotionContextDisabled()) })
}

// cardProblem says what is wrong with a card that cannot show. retry, unless
// nil, tries again.
func (l look) cardProblem(title, note string, retry func()) {
	l.cardSays(title, note, retry, func() { kit.StatusErrorIcon.StandardView(l.Tones.Secondary) })
}

func (l look) cardSays(title, note string, retry, mark func()) {
	if title = strings.TrimSpace(title); title == "" {
		title = l.Tx.AgentVisualizeTitle()
	}
	ui.Row().Style(l.cardFrame(), s.MinHeight(agentVisualNoticeHeight), s.Padding(12, 12, 12, 14), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Width(20), s.Height(20), s.Justify(s.Center), s.NoShrink(true)).Children(mark)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(l.P.Text), s.SingleLine(true))
			ui.Text(note).Style(s.FontSize(kit.FontLabel), s.TextColor(l.Tones.Secondary), s.SingleLine(true))
		})
		if retry != nil {
			l.cardButton(l.Tx.AgentCardTryAgain(), l.P.Text, s.Transparent, l.P.Text.Alpha(0.06), l.P.Text.Alpha(0.10)).OnClick(retry)
		}
	})
}

func (l look) cardButton(label string, tone, rest, over, down s.Color) ui.Element {
	return ui.ButtonBase().Style(s.Height(kit.WorkspaceControlSize(26)), s.Padding(0, 12), s.Radius(7), s.NoShrink(true),
		s.BorderWidth(0.5), s.BorderColor(l.Tones.CardBorder), s.Background(rest), kit.Hovered(s.Background(over)), s.Pressed(s.Background(down))).
		Label(label).Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
	})
}

// cardAway keeps a card's place in the conversation while the card itself shows
// full screen.
func (l look) cardAway(height func() float32) {
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(func() float32 { return max(height(), 48) }), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Background(l.P.Text.Alpha(0.025))).Children(func() {
		kit.RDFullScreenIcon.StandardView(l.Tones.Tertiary)
		ui.Text(l.Tx.AgentCardShowingFullScreen()).Style(s.FontSize(kit.FontLabel), s.TextColor(l.Tones.Secondary), s.SingleLine(true))
	})
}
