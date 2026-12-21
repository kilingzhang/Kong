package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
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

// agentVisualHeaderArgs describe the header a card shows above its content.
type agentVisualHeaderArgs struct {
	T        *ui.Theme
	P        kit.Palette
	Tones    kit.AgentTones
	Tx       locales.Messages
	Key      string
	Title    string
	Subtitle string
	// Bg is the header's background; zero uses the card background.
	Bg ui.Color
	// OnFullscreen opens the card full screen; nil hides the button.
	OnFullscreen func()
}

// renderAgentVisualCardHeader shows a card's title and subtitle, and the
// button that opens it full screen. On touch the button is a full 44pt
// target and the header grows to hold it.
func (a *Controller) renderAgentVisualCardHeader(c *ui.Context, args agentVisualHeaderArgs) {
	title := strings.TrimSpace(args.Title)
	if title == "" {
		title = args.Tx.AgentVisualizeTitle()
	}
	sub := strings.TrimSpace(args.Subtitle)
	bg := args.Tones.CardBg
	if args.Bg.A != 0 {
		bg = args.Bg
	}
	btnSize := a.Host.TouchControlSize(c, 26)
	hdr := ui.Row(c.Key(args.Key)).FillWidth().MinWidth(0).MinHeight(max(btnSize, 36)).
		Padding(4, 5, 4, 14).Gap(8).AlignItems(ui.Center).Background(bg)
	scale := a.agentCardTextScale()
	hdr.Children(func() {
		// A long title takes a second line on a phone rather than losing
		// its end.
		ui.Column(c.Key(args.Key+"-titles")).Grow(1).MinWidth(0).Gap(1).Padding(3, 0).Children(func() {
			ui.Text(c, title).FontSize(13 * scale).FontWeight(600).TextColor(args.P.Text).
				MaxLines(2).Ellipsis("…")
			if sub != "" {
				ui.Text(c, sub).FontSize(11.5 * scale).TextColor(args.Tones.Secondary).MaxLines(2).Ellipsis("…")
			}
		})
		if args.OnFullscreen == nil {
			return
		}
		label := args.Tx.AgentCardFullScreen()
		btn := ui.ButtonBase(c.Key(args.Key+"-fullscreen")).Size(btnSize, btnSize).
			Radius(min(btnSize/2, 8)).Center().Shrink(0).Label(label).Tooltip(label)
		fg := args.Tones.Secondary
		switch {
		case btn.Pressed():
			btn.Background(args.P.Text.Alpha(0.10))
			fg = args.P.Text
		case kit.TouchHover(c, btn):
			btn.Background(args.P.Text.Alpha(0.06))
			fg = args.P.Text
		}
		btn.Children(func() {
			kit.RDFullScreenIcon.StandardView(c, fg)
		})
		btn.OnClick(func() {
			a.Host.TouchHapticLight(c)
			args.OnFullscreen()
		})
	})
}

// agentVisualNoticeArgs describe a card that is loading, or that could not
// load and may be tried again.
type agentVisualNoticeArgs struct {
	T     *ui.Theme
	P     kit.Palette
	Tones kit.AgentTones
	Tx    locales.Messages
	Key   string
	Title string
	Note  string
	// Failed shows the card could not load instead of the loading spinner.
	Failed bool
	// OnRetry loads the card again; nil hides the button.
	OnRetry func()
}

// renderAgentVisualNotice shows a card's title with what the card is doing,
// before its content shows or instead of it.
func (a *Controller) renderAgentVisualNotice(c *ui.Context, args agentVisualNoticeArgs) {
	title := strings.TrimSpace(args.Title)
	if title == "" {
		title = args.Tx.AgentVisualizeTitle()
	}
	row := ui.Row(c.Key(args.Key)).FillWidth().MinWidth(0).MinHeight(agentVisualNoticeHeight).
		Padding(12, 12, 12, 14).Gap(12).AlignItems(ui.Center).Background(args.Tones.CardBg).
		Border(agentVisualCardBorder, args.Tones.CardBorder).Radius(agentVisualCardRadius)
	row.Children(func() {
		ui.Box(c.Key(args.Key+"-mark")).Size(20, 20).Center().Shrink(0).Children(func() {
			if args.Failed {
				kit.StatusErrorIcon.StandardView(c, args.Tones.Secondary)
				return
			}
			dark := args.T != nil && args.T.Dark
			kit.RenderPixelOrbitSpinner(c, 16, dark, args.P, a.Host.AgentMotionDisabled(c))
		})
		ui.Column(c.Key(args.Key + "-text")).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(args.P.Text).
				SingleLine().Ellipsis("…")
			ui.Text(c, args.Note).FontSize(11.5).TextColor(args.Tones.Secondary).
				SingleLine().Ellipsis("…")
		})
		if args.OnRetry == nil {
			return
		}
		label := args.Tx.AgentCardTryAgain()
		btn := ui.ButtonBase(c.Key(args.Key+"-retry")).Height(a.Host.TouchControlSize(c, 26)).
			Padding(0, 12).Radius(7).Center().Shrink(0).Border(0.5, args.Tones.CardBorder).Label(label)
		switch {
		case btn.Pressed():
			btn.Background(args.P.Text.Alpha(0.10))
		case kit.TouchHover(c, btn):
			btn.Background(args.P.Text.Alpha(0.06))
		}
		btn.Children(func() {
			ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(args.P.Text).SingleLine()
		})
		btn.OnClick(args.OnRetry)
	})
}

// renderAgentVisualFullscreenPlaceholder keeps a card's place in the
// conversation while the card itself shows full screen.
func (a *Controller) renderAgentVisualFullscreenPlaceholder(c *ui.Context, key string, height float32, p kit.Palette, tones kit.AgentTones, tx locales.Messages) {
	ui.Column(c.Key(key)).FillWidth().MinWidth(0).Height(max(height, 48)).Center().Gap(6).
		Background(p.Text.Alpha(0.025)).Children(func() {
		kit.RDFullScreenIcon.StandardView(c, tones.Tertiary)
		ui.Text(c, tx.AgentCardShowingFullScreen()).FontSize(12).TextColor(tones.Secondary).SingleLine()
	})
}
