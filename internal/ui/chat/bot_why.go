package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// botWhy is the reason under a message a bot sent of its own accord: whether it
// is open, and how the user called the message here.
type botWhy struct {
	Open  bool
	Taken string
}

func (pv *PaneView) botWhy(key string) *botWhy {
	if pv.botWhys == nil {
		pv.botWhys = map[string]*botWhy{}
	}
	if pv.botWhys[key] == nil {
		pv.botWhys[key] = &botWhy{}
	}
	return pv.botWhys[key]
}

// asksWhy reports whether the reason of a message is behind a button beside
// it. What a bot looked into of its own accord has a line of its own for it.
func asksWhy(it *AgentRenderItem) bool { return it.Unasked != nil && it.Unasked.For == "" }

// whyButton sits beside a message the bot sent of its own accord and opens the
// reason it gave.
func (m botMessage) whyButton() {
	open := live.Of(func() bool { return m.why.Open })
	m.asideButton(m.Tx.BotsWhyNow(), open, kit.InfoIcon).Expanded(open).OnClick(func() {
		m.Pv.holdPlace()
		m.why.Open = !m.why.Open
	})
}

// reason is, under a message the bot sent of its own accord, why it said so now,
// and lets the user call it useful or not needed. Kong learns from that what
// they want to hear.
func (m botMessage) reason() {
	live.Show(func() bool { return m.Item.Unasked != nil && m.Item.Unasked.For != "" }, m.because)
	kit.Reveal("bot-why-"+agentchat.ItemKey(m.Item), false, func() bool { return m.Item.Unasked != nil && m.why.Open }, m.reasonLines)
}

// because is the line under what a bot found or made of its own accord: what the
// user cares about that made it look into this. It opens the reason, where they
// call it useful or not needed.
func (m botMessage) because() {
	font, height := kit.FontLabel, float32(26)
	if kit.UsesTouchControls() || kit.IsPhoneWorkspace() {
		font, height = kit.FontBody, 44
	}
	open := live.Of(func() bool { return m.why.Open })
	label := live.Of(func() string {
		if m.Item.Unasked == nil {
			return ""
		}
		return m.Tx.BotsBecauseCare(m.Item.Unasked.For)
	})
	line := ui.ButtonBase().Style(s.Height(height), s.MinWidth(0), s.MaxWidth(kit.BotChatColumn), s.Padding(0, 12), s.Gap(6), s.AlignSelf(s.Start), s.Justify(s.Start)).
		Label(label).Expanded(open)
	over, down := kit.Over(line), kit.Down(line)
	tone := live.Of(func() s.Color {
		if over() || down() || open() {
			return m.P.Text
		}
		return m.Tones.Secondary
	})
	line.Children(func() {
		kit.AgentGoalIcon.StandardView(m.Tones.Tertiary).Style(s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(font), s.TextColor(tone), s.SingleLine(true), s.Shrink(1))
		kit.RenderFoldChevron(10, .7, open, m.Tones.Tertiary)
	})
	kit.BindTouchClick(line, func() {
		kit.PlayTouchHapticSelection()
		m.Pv.holdPlace()
		m.why.Open = !m.why.Open
	})
}

func (m botMessage) reasonLines() {
	font := kit.FontLabel
	if kit.IsPhoneWorkspace() {
		font = kit.FontBody
	}
	line := func(text string, tone s.Color) ui.Element {
		return ui.Text(text).Style(s.FontSize(font), s.LineHeight(1.4), s.TextColor(tone))
	}
	ui.Column().Style(s.MinWidth(0), s.MaxWidth(kit.BotChatColumn), s.Padding(4, 12, 2, 12), s.Gap(6)).Children(func() {
		live.From(func() string {
			if m.Item.Unasked == nil {
				return ""
			}
			return m.Item.Unasked.Why
		}, func(why string) {
			if why != "" {
				line(m.Tx.BotsKnowWhy(why), m.Tones.Secondary).Selectable()
			}
		})
		live.Show(func() bool { return m.why.Taken != "" }, func() { line(m.Tx.BotsWhyNoted(), m.Tones.Tertiary) }, func() {
			live.Show(func() bool { _, ok := m.Host.Bots().FindByChat(m.sid()); return ok }, func() {
				ui.Row().Style(s.Gap(6)).Children(func() {
					m.judge("bot-why-useful-", m.Tx.BotsKnowUseful(), agentproto.BotTakenUseful)
					m.judge("bot-why-unneeded-", m.Tx.BotsKnowNotNeeded(), agentproto.BotTakenUnneeded)
				})
			})
		})
	})
}

func (m botMessage) judge(id, label, how string) {
	kit.SettingsButton(id+agentchat.ItemKey(m.Item), m.P, label).OnClick(func() {
		e, ok := m.Host.Bots().FindByChat(m.sid())
		if !ok || m.Item.Unasked == nil {
			return
		}
		m.why.Taken = how
		m.Host.Bots().ReactToSayingAsync(e.ServerID, agentproto.BotSayingReactInput{BotID: e.ID, ID: m.Item.Unasked.SayingID, Taken: how}, func(err error) {
			if err != nil {
				m.why.Taken = ""
			}
		})
	})
}
