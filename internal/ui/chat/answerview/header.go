package answerview

import (
	"strings"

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
	Bg ui.Color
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
func DrawCardHeader(c *ui.Context, h CardHeader) {
	title := strings.TrimSpace(h.Title)
	if title == "" {
		title = h.Tx.AgentVisualizeTitle()
	}
	sub := strings.TrimSpace(h.Subtitle)
	bg := h.Tones.CardBg
	if h.Bg.A != 0 {
		bg = h.Bg
	}
	btnSize := h.ButtonSize
	if btnSize <= 0 {
		btnSize = 26
	}
	scale := h.Scale
	if scale <= 0 {
		scale = 1
	}
	hdr := ui.Row(c.Key(h.Key)).FillWidth().MinWidth(0).MinHeight(max(btnSize, 36)).
		Padding(4, 5, 4, 14).Gap(8).AlignItems(ui.Center).Background(bg)
	hdr.Children(func() {
		// A long title takes a second line on a phone rather than losing
		// its end.
		ui.Column(c.Key(h.Key+"-titles")).Grow(1).MinWidth(0).Gap(1).Padding(3, 0).Children(func() {
			ui.Text(c, title).FontSize(13 * scale).FontWeight(kit.WeightStrong).TextColor(h.P.Text).
				MaxLines(2).Ellipsis("…")
			if sub != "" {
				ui.Text(c, sub).FontSize(11.5 * scale).TextColor(h.Tones.Secondary).MaxLines(2).Ellipsis("…")
			}
		})
		if h.OnFullscreen == nil {
			return
		}
		label := h.Tx.AgentCardFullScreen()
		btn := ui.ButtonBase(c.Key(h.Key+"-fullscreen")).Size(btnSize, btnSize).
			Radius(min(btnSize/2, 8)).Center().Shrink(0).Label(label).Tooltip(label)
		fg := h.Tones.Secondary
		switch {
		case btn.Pressed():
			btn.Background(h.P.Text.Alpha(0.10))
			fg = h.P.Text
		case kit.TouchHover(c, btn):
			btn.Background(h.P.Text.Alpha(0.06))
			fg = h.P.Text
		}
		btn.Children(func() {
			kit.RDFullScreenIcon.StandardView(c, fg)
		})
		btn.OnClick(func() {
			if h.Tapped != nil {
				h.Tapped()
			}
			h.OnFullscreen()
		})
	})
}
