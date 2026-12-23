package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// botCard is a card in a bot's chat: what it is about, what the user can do,
// and how it ended. A card stays small: a title, a line, two buttons.
type botCard struct {
	key string
	// lead is the picture before the title, such as the app's.
	lead func()
	// over is a quiet line above the title, and beside is what stands at the
	// end of the title's line.
	over   string
	title  string
	beside func()
	text   string
	whole  bool // the text is what the user says yes to, so none of it is cut
	// body has the fields of a card the user fills in.
	body    func()
	problem string
	// buttons are the answers. An answered card has ended instead.
	buttons func()
	ended   string
	good    bool // it ended the way the bot hoped
	// note is a quiet last line.
	note     string
	noteIcon kit.IconRef
}

// cardText is the size of a card's lines.
func (a *Controller) cardText(c *ui.Context) float32 {
	if kit.IsPhoneWorkspace(c) {
		return a.Host.ScaledDocFont(kit.FontReading)
	}
	return a.Host.ScaledDocFont(kit.FontBody)
}

func (a *Controller) renderBotCard(c *ui.Context, args botTimelineRowArgs, card botCard) {
	p, tones, size := args.P, args.Tones, a.cardText(c)
	el := kit.RenderBotCard(c, card.key).Padding(13, 15, 14, 15).Gap(11)
	kit.FadeIn(c, el, a.Host.AgentMotionDisabled(c) || args.Item.SchedulerEvent == nil || !a.botCardIsNew(c, args.Item.SchedulerEvent.CreatedAtMs))
	el.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(11).AlignItems(ui.Center).Hidden(card.title == "").Children(func() {
			if card.lead != nil {
				lead := ui.Box(c).Shrink(0)
				if card.text != "" {
					lead.AlignSelf(ui.Start) // beside the title, however long the text is
				}
				lead.Children(card.lead)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				if card.over != "" {
					ui.Text(c, card.over).FontSize(kit.Smaller(size)).FontWeight(kit.WeightMedium).TextColor(tones.Tertiary)
				}
				ui.Text(c, card.title).FontSize(kit.Larger(size)).FontWeight(kit.WeightStrong).LineHeight(1.35).TextColor(p.Text).MaxLines(3).Ellipsis("…").Selectable()
				if card.text != "" {
					lines := 8
					if card.whole {
						lines = 0 // no limit
					}
					ui.Text(c, card.text).FontSize(size).LineHeight(1.45).TextColor(tones.Secondary).MaxLines(lines).Ellipsis("…").Selectable()
				}
			})
			if card.beside != nil {
				card.beside()
			}
		})
		if card.body != nil {
			card.body()
		}
		if card.problem != "" {
			ui.Text(c, card.problem).FontSize(size).LineHeight(1.4).TextColor(p.Danger).Selectable()
		}
		switch {
		case card.ended != "":
			icon, tone := kit.CloseIcon, tones.Tertiary
			if card.good {
				icon, tone = kit.CheckIcon, p.Success
			}
			botCardLine(c, icon, card.ended, size, tone)
		case card.buttons != nil:
			ui.Row(c.Key("buttons")).FillWidth().MinWidth(0).Gap(8).Wrap().AlignItems(ui.Center).Children(card.buttons)
		}
		if card.note != "" {
			botCardLine(c, card.noteIcon, card.note, size-1, tones.Tertiary)
		}
	})
}

func botCardLine(c *ui.Context, icon kit.IconRef, text string, size float32, tone ui.Color) {
	ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
		if icon != (kit.IconRef{}) {
			icon.DrawView(c, size-1, tone, 0, true).Shrink(0)
		}
		ui.Text(c, text).FontSize(size).LineHeight(1.35).TextColor(tone).MinWidth(0).Shrink(1)
	})
}

// botCardIsNew reports a card the bot has just made, which appears softly. The
// cards of a chat that opens stand there at once.
func (a *Controller) botCardIsNew(c *ui.Context, createdAtMs int64) bool {
	return createdAtMs > 0 && c.Now().UnixMilli()-createdAtMs < 10_000
}
