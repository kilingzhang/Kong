package answerview

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// CardHeader describes the header a card shows above its content: the
// header of a kong-ui Card, an HTML card and an MCP App alike.
type CardHeader struct {
	P     kit.Palette
	Tones kit.AgentTones
	Tx    locales.Messages
	Key   string
	Title string
	// Subtitle shows under the title when set.
	Subtitle string
	// Bg is the header's background; zero uses the card background.
	Bg s.Color
	// ButtonSize is the full screen button's size: 26, or the touch size.
	ButtonSize float32
	// Scale follows the chat's text size.
	Scale float32
	// OnFullscreen opens the card full screen; nil hides the button.
	OnFullscreen func()
	// Tapped, when set, runs as the button is tapped, before OnFullscreen.
	Tapped func()
}

// DrawCardHeader shows a card's title and subtitle, and the button that
// opens it full screen. On touch the button is a full 44pt target and the
// header grows to hold it.
func DrawCardHeader(h CardHeader) {
	title := strings.TrimSpace(h.Title)
	if title == "" {
		title = h.Tx.AgentVisualizeTitle()
	}
	sub := strings.TrimSpace(h.Subtitle)
	bg := h.Tones.CardBg
	if h.Bg.A != 0 {
		bg = h.Bg
	}
	size := h.ButtonSize
	if size <= 0 {
		size = 26
	}
	scale := h.Scale
	if scale <= 0 {
		scale = 1
	}
	ui.Row().Key(h.Key).Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(max(size, 36)), s.Padding(4, 5, 4, 14), s.Gap(8),
		s.Align(s.Center), s.Background(bg)).Children(func() {
		// A long title takes a second line on a phone rather than losing
		// its end.
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1), s.Padding(3, 0)).Children(func() {
			ui.Text(title).Style(s.FontSize(13*scale), s.FontWeight(kit.WeightStrong), s.TextColor(h.P.Text), s.MaxLines(2))
			if sub != "" {
				ui.Text(sub).Style(s.FontSize(11.5*scale), s.TextColor(h.Tones.Secondary), s.MaxLines(2))
			}
		})
		if h.OnFullscreen == nil {
			return
		}
		label := h.Tx.AgentCardFullScreen()
		btn := ui.ButtonBase().Key(h.Key + "-fullscreen").Label(label).Tooltip(label).OnClick(func() {
			if h.Tapped != nil {
				h.Tapped()
			}
			h.OnFullscreen()
		})
		btn.Style(s.Width(size), s.Height(size), s.Radius(min(size/2, 8)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.TextColor(h.Tones.Secondary), kit.Hovered(s.Background(h.P.Text.Alpha(0.06)), s.TextColor(h.P.Text)),
			s.Pressed(s.Background(h.P.Text.Alpha(0.10)), s.TextColor(h.P.Text)))
		// The icon takes the button's color.
		btn.Children(func() { kit.RDFullScreenIcon.StandardView(s.Color{}) })
	})
}
