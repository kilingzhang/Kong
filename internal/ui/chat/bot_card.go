package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// botCard is a card in a bot's chat: what it is about, what the user can do,
// and how it ended. A card stays small: a title, a line, two buttons.
type botCard struct {
	key string
	// fresh is for a card the bot has just made, which appears softly.
	fresh bool
	// lead is the picture before the title, such as the app's, and beside is
	// what stands at the end of the title's line.
	lead, beside func()
	says         func() botCardSays
	// body has the fields of a card the user fills in, and buttons are the
	// answers, or foot where those need more than buttons. A card that has ended
	// has none of it.
	body, foot func()
	buttons    func() []cardButton
	noteIcon   kit.IconRef
}

// cardButton is an answer on a card. Off says while it cannot be pressed.
type cardButton struct {
	Key, Label string
	Primary    bool
	Off        func() bool
	Run        func()
}

// botCardSays are the words on a card as it is now.
type botCardSays struct {
	over    string // a quiet line above the title
	title   string
	text    string
	whole   bool // the text is what the user says yes to, so none of it is cut
	problem string
	ended   string
	good    bool   // it ended the way the bot hoped
	note    string // a quiet last line
}

// cardText is the size of a card's lines.
func (a *Controller) cardText() float32 {
	if kit.IsPhoneWorkspace() {
		return a.Host.ScaledDocFont(kit.FontReading)
	}
	return a.Host.ScaledDocFont(kit.FontBody)
}

func (l look) botCard(card botCard) {
	p, tones, size := l.P, l.Tones, l.cardText()
	says := live.Memo(card.says)
	part := func(of func(botCardSays) string, draw func(text string)) {
		live.From(func() string { return of(says()) }, func(text string) {
			if text != "" {
				draw(text)
			}
		})
	}
	open := func() bool { return says().ended == "" }
	el := kit.RenderBotCard(card.key).Style(s.Padding(13, 15, 14, 15), s.Gap(11))
	kit.FadeIn(el, !card.fresh)
	el.Children(func() {
		live.Show(func() bool { return says().title != "" }, func() { l.botCardHead(card, says) })
		if card.body != nil {
			live.Show(open, card.body)
		}
		part(func(s botCardSays) string { return s.problem }, func(text string) {
			ui.Text(text).Selectable().Style(s.FontSize(size), s.LineHeight(1.4), s.TextColor(p.Danger))
		})
		live.Show(open, func() {
			row := func(fill func()) { ui.Row().Style(s.MinWidth(0), s.Gap(8), s.Wrap(true)).Children(fill) }
			if card.foot != nil {
				row(card.foot)
			}
			if card.buttons == nil {
				return
			}
			live.From(card.buttons, func(all []cardButton) {
				if len(all) > 0 {
					row(func() {
						for _, b := range all {
							b.render()
						}
					})
				}
			})
		}, func() {
			now := live.Read(says)
			icon, tone := kit.CloseIcon, tones.Tertiary
			if now.good {
				icon, tone = kit.CheckIcon, p.Success
			}
			botCardLine(icon, now.ended, size, tone)
		})
		part(func(s botCardSays) string { return s.note }, func(text string) { botCardLine(card.noteIcon, text, size-1, tones.Tertiary) })
	})
}

func (l look) botCardHead(card botCard, says func() botCardSays) {
	size := l.cardText()
	ui.Row().Style(s.MinWidth(0), s.Gap(11)).Children(func() {
		if card.lead != nil {
			ui.Box().Style(s.NoShrink(true), s.AlignSelf(live.Of(func() s.Alignment {
				if says().text != "" {
					return s.Start // beside the title, however long the text is
				}
				return s.Center
			}))).Children(card.lead)
		}
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
			live.From(says, func(now botCardSays) {
				if now.over != "" {
					ui.Text(now.over).Style(s.FontSize(kit.Smaller(size)), s.FontWeight(kit.WeightMedium), s.TextColor(l.Tones.Tertiary))
				}
				ui.Text(now.title).Selectable().Style(s.FontSize(kit.Larger(size)), s.FontWeight(kit.WeightStrong), s.LineHeight(1.35), s.TextColor(l.P.Text), s.MaxLines(3))
				if now.text == "" {
					return
				}
				text := ui.Text(now.text).Selectable().Style(s.FontSize(size), s.LineHeight(1.45), s.TextColor(l.Tones.Secondary))
				if !now.whole {
					text.Style(s.MaxLines(8))
				}
			})
		})
		if card.beside != nil {
			card.beside()
		}
	})
}

func botCardLine(icon kit.IconRef, text string, size float32, tone s.Color) {
	ui.Row().Style(s.MinWidth(0), s.Gap(6)).Children(func() {
		if icon != (kit.IconRef{}) {
			icon.DrawView(size-1, tone, 0, true).Style(s.NoShrink(true))
		}
		ui.Text(text).Style(s.FontSize(size), s.LineHeight(1.35), s.TextColor(tone), s.MinWidth(0), s.Shrink(1))
	})
}

// botRow is a card the projection of a bot's chat made, for something the bot
// wants from the user.
type botRow struct {
	chatPane
	Item *AgentRenderItem
}

// render draws the card.
func (r botRow) render() {
	switch r.Item.Source {
	case botOfferSource:
		r.offer()
	case botConnectSource:
		r.connect()
	case botDraftSource:
		r.draft()
	case botSecretSource:
		r.secret()
	case botDeviceSource:
		r.device()
	case botHandoverSource:
		r.handover()
	}
}

// about is what the event behind the card says now.
func (r botRow) about() agentproto.BotEventDetail { return *r.Item.SchedulerEvent.Bot }

// fresh reports a card the bot has just made. The cards of a chat that opens
// stand there at once.
func (r botRow) fresh() bool {
	made := r.Item.SchedulerEvent.CreatedAtMs
	return made > 0 && ui.Current().Now().UnixMilli()-made < 10_000
}

func (b cardButton) render() {
	kit.ChatButton(b.Key, b.Label, b.Primary).Disabled(live.Of(b.Off)).OnClick(func() {
		kit.PlayTouchHapticSelection()
		b.Run()
	})
}
