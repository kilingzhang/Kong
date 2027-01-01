package chat

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// look is what a part of the chat is drawn with. It is the same for as long as
// the part stands: a window that comes to look otherwise is made anew.
type look struct {
	*Controller
	T     *ui.Theme
	P     kit.Palette
	Tones kit.AgentTones
	Tx    locales.Messages
}

// lookHere is the look of what is being made: that of the window, or within a
// dark bubble that of the bubble.
func (a *Controller) lookHere() look {
	t := kit.Theme()
	p := a.Host.ThemePalette(t.Dark, kit.Colors(t.Dark))
	return look{a, t, p, a.Host.AgentChatTones(t, p), a.Host.Tx()}
}

// surf is what menus, panels and their rows are made of.
func (l look) surf() kit.AgentSurfaceSpec { return l.Host.AgentSurfaces(l.T, l.P) }

// cards are the colors of the cards in a chat.
func (l look) cards() kit.CardPalette { return l.Host.AgentCardColors(l.T, l.P, l.Tones) }

// chatPane is a pane that shows a chat: on its own, beside a Bot, or as a card
// of the overview. Another chat in the pane has another chatPane.
type chatPane struct {
	look
	Blk *kit.UIBlock
	Pv  *PaneView
	Sv  *SessionView
	// Sess is the session as it is now. What kind of chat it is, its computers
	// and its folder are the same for as long as the pane shows it.
	Sess func() agentproto.Session
	// Root is the folder of the chat's project.
	Root string
	// Bot is set for the chat with a Bot.
	Bot bool
	// PaneW is how wide the pane is.
	PaneW func() float32
	// Written is for what was read before, or written while nobody looked: its
	// words stand there at once.
	Written bool
}

func (cp chatPane) place() textPlace { return textPlace{Pv: cp.Pv, Block: cp.Blk.ID, Root: cp.Root} }

// sid is the ID of the session, empty until the computer has made one.
func (cp chatPane) sid() string { return cp.Blk.SessionID }

// engine is the one the chat goes on with.
func (cp chatPane) engine() string { return cp.effectivePaneEngine(cp.Blk, cp.Pv) }

// group is how a part of the steps is folded that stands under key.
func (cp chatPane) group(key string) *AgentTimelineGroupState { return cp.Sv.TimelineGroupState(key) }

// boxScroll is where a part of the messages that scrolls on its own stands in
// this pane.
func (cp chatPane) boxScroll(key string) *ui.ScrollState {
	box := cp.group(cp.Pv.boxScrollKey(key))
	if box.Scroll == nil {
		box.Scroll = &ui.ScrollState{}
	}
	return box.Scroll
}
