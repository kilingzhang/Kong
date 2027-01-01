package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The emoji the user puts on messages: next to a bubble a pointer over it finds
// the button for it, on the phone a long press does.

const reactionPickerSide = float32(32)

// botReactions are the emoji on a message, and what putting one there needs.
type botReactions struct {
	look
	bot agentchat.BotEntry
	key string // "" for a message that takes none yet
	on  []string
}

func (cp chatPane) reactionsOn(it *AgentRenderItem, mine bool) botReactions {
	r := botReactions{look: cp.look}
	e, ok := cp.Host.Bots().FindByChat(cp.sid())
	if !ok || it.TurnID == "" || !it.Completed && !mine || strings.TrimSpace(it.Text) == "" {
		return r
	}
	r.bot, r.key = e, agentproto.ReactionKey(it.TurnID, mine, it.Text)
	r.on = agentproto.ReactionsOn(e.Reactions, r.key)
	return r
}

func (r botReactions) toggle(emoji string, on bool) {
	r.Host.Bots().ReactAsync(r.bot.ServerID, agentproto.BotReactInput{ID: r.bot.ID, Message: r.key, Emoji: emoji, Remove: on}, func(error) {})
}

func (r botReactions) label(emoji string, on bool) string {
	if on {
		return r.Tx.BotsReactionRemove(emoji)
	}
	return r.Tx.BotsReactionAdd(emoji)
}

// shown are the emoji on the bubble. theirs is the one the bot put there.
func (r botReactions) shown(theirs string, right bool) kit.Reactions {
	return kit.Reactions{
		Theirs: theirs, Mine: r.on, Right: right,
		Remove:      func(e string) { r.toggle(e, true) },
		RemoveLabel: r.Tx.BotsReactionRemove,
	}
}

func (r botReactions) picker(side float32, picked func()) kit.ReactionPicker {
	return kit.ReactionPicker{
		Emoji: agentproto.QuickReactions, On: r.on, Side: side, Label: r.label,
		Pick: func(e string, on bool) { r.toggle(e, on); picked() },
	}
}

// reactButton opens the picker, as long as which the row it is in stays in view.
func (m botMessage) reactButton(open *ui.Signal[bool]) {
	btn := m.asideButton(m.Tx.BotsReact(), open.Get, kit.ReactIcon)
	btn.OnClick(func() { open.Set(!open.Peek()) })
	width := reactionPickerSide*float32(len(agentproto.QuickReactions)) + 32
	kit.AnchoredPopover("bubble-react-pick-"+agentchat.ItemKey(m.Item), btn, open, width, m.surf(), func() {
		live.From(m.reactions, func(r botReactions) {
			r.picker(reactionPickerSide, func() { open.Set(false) }).Render(m.P, false)
		})
	})
}

// asideButton is a button next to a bubble, which is lit while on holds.
func (m botMessage) asideButton(label string, on func() bool, icon kit.IconRef) ui.Element {
	w, h := kit.TurnActionSize()
	btn := ui.ButtonBase().Style(s.Width(w), s.Height(h), s.Radius(min(w, h)/2)).Label(label).Tooltip(label)
	kit.StyleTurnAction(btn, m.P, nil)
	over, down := kit.Over(btn), kit.Down(btn)
	return btn.Children(func() {
		icon.StandardView(live.Of(func() s.Color {
			if over() || down() || on() {
				return m.P.Text
			}
			return m.Tones.Secondary
		}))
	})
}
