package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// The emoji the user puts on messages: next to a bubble a pointer over it finds
// the button for it, on the phone a long press does.

const reactionPickerSide = float32(32)

// botReactions are the emoji on a message, and what putting one there needs.
type botReactions struct {
	a   *Controller
	rc  *chatPaneRenderCtx
	bot agentchat.BotEntry
	key string // "" for a message that takes none yet
	on  []string
}

func (a *Controller) reactionsOn(rc *chatPaneRenderCtx, it *AgentRenderItem, mine bool) botReactions {
	r := botReactions{a: a, rc: rc}
	e, ok := a.Host.Bots().FindByChat(rc.Sess.ID)
	if !ok || it.TurnID == "" || !it.Completed && !mine || strings.TrimSpace(it.Text) == "" {
		return r
	}
	r.bot, r.key = e, agentproto.ReactionKey(it.TurnID, mine, it.Text)
	r.on = agentproto.ReactionsOn(e.Reactions, r.key)
	return r
}

func (r botReactions) toggle(emoji string, on bool) {
	r.a.Host.Bots().ReactAsync(r.bot.ServerID, agentproto.BotReactInput{ID: r.bot.ID, Message: r.key, Emoji: emoji, Remove: on}, func(error) {})
}

func (r botReactions) label(emoji string, on bool) string {
	if on {
		return r.rc.Tx.BotsReactionRemove(emoji)
	}
	return r.rc.Tx.BotsReactionAdd(emoji)
}

// shown are the emoji on the bubble. theirs is the one the bot put there.
func (r botReactions) shown(theirs string, right bool) kit.Reactions {
	return kit.Reactions{
		Theirs: theirs, Mine: r.on, Right: right,
		Remove:      func(e string) { r.toggle(e, true) },
		RemoveLabel: r.rc.Tx.BotsReactionRemove,
	}
}

func (r botReactions) picker(side float32, picked func()) kit.ReactionPicker {
	return kit.ReactionPicker{
		Emoji: agentproto.QuickReactions, On: r.on, Side: side, Label: r.label,
		Pick: func(e string, on bool) { r.toggle(e, on); picked() },
	}
}

// button opens the picker. The row it is in stays in view as long as that is
// open.
func (r botReactions) button(c *ui.Context, key string) {
	open := reactionPickerOpen(c, key)
	w, h := TurnFooterActionSize(c)
	label := r.rc.Tx.BotsReact()
	b := ui.ButtonBase(c.Key("bubble-react-"+key)).Size(w, h).Radius(min(w, h) / 2).Center().Label(label).Tooltip(label)
	StyleTurnGhostAction(c, b, r.rc.P, false, r.a.Host.AgentMotionDisabled(c))
	tone := r.rc.Tones.Secondary
	if kit.TouchHover(c, b) || b.Pressed() || *open {
		tone = r.rc.P.Text
	}
	b.Children(func() { kit.ReactIcon.StandardView(c, tone) })
	b.OnClick(func() { *open = !*open })
	width := reactionPickerSide*float32(len(agentproto.QuickReactions)) + 32
	kit.AnchoredPopover(c, "bubble-react-pick-"+key, b, open, width, r.a.Host.AgentSurfaces(c.Theme(), r.rc.P), func() {
		r.picker(reactionPickerSide, func() { *open = false }).Render(c, r.rc.P, r.a.Host.AgentMotionDisabled(c))
	})
}

type reactionPickerKey struct{ message string }

func reactionPickerOpen(c *ui.Context, key string) *bool {
	return ui.Local(c.Root(), reactionPickerKey{key}, func() bool { return false })
}
