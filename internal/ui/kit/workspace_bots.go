package kit

import "slices"

// WindowKindBots is the Kind of the window that shows the chats with bots. It
// is the Bots side of the app: there is one at most, it never holds a session,
// and no shortcut opens, splits, or closes it.
const WindowKindBots = "bots"

// IsBots reports whether w is the window for bots.
func (w *WorkspaceWindow) IsBots() bool { return w != nil && w.Kind == WindowKindBots }

// InBots reports whether the user is on the Bots side of the app.
func (wl *WorkspaceLayout) InBots() bool { return wl != nil && wl.ActiveWindow().IsBots() }

// SessionWindows returns the windows that hold sessions.
func (wl *WorkspaceLayout) SessionWindows() []*WorkspaceWindow {
	return slices.DeleteFunc(slices.Clone(wl.Windows), (*WorkspaceWindow).IsBots)
}

// BotsWindow returns the window for bots, or nil until ShowBots made it.
func (wl *WorkspaceLayout) BotsWindow() *WorkspaceWindow {
	if i := slices.IndexFunc(wl.Windows, (*WorkspaceWindow).IsBots); i >= 0 {
		return wl.Windows[i]
	}
	return nil
}

// BotChatBlock returns the block that shows a bot's chat, or nil.
func (wl *WorkspaceLayout) BotChatBlock() *UIBlock {
	for _, id := range LeafBlockIDsInWindow(wl.BotsWindow()) {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == BlockKindAgentChat && !blk.Companion {
			return blk
		}
	}
	return nil
}

// ShowBots turns to the Bots side of the app and returns the block for the
// chat. The session windows keep everything as it is.
func (wl *WorkspaceLayout) ShowBots() *UIBlock {
	if !wl.InBots() {
		wl.SessionWindowID = wl.ActiveWindowID
	}
	win := wl.BotsWindow()
	if win == nil {
		win = wl.AddWindow(BlockKindAgentChat)
		win.Kind, win.Index = WindowKindBots, 0
	}
	wl.ActiveWindowID = win.ID
	return wl.BotChatBlock()
}

// ShowSessions turns to the session window the user was in last, and returns it.
func (wl *WorkspaceLayout) ShowSessions() *WorkspaceWindow {
	if !wl.InBots() {
		return wl.ActiveWindow()
	}
	wins := wl.SessionWindows()
	if len(wins) == 0 {
		return wl.AddWindow(BlockKindAgentChat)
	}
	i := max(0, slices.IndexFunc(wins, func(w *WorkspaceWindow) bool { return w.ID == wl.SessionWindowID }))
	wl.ActiveWindowID = wins[i].ID
	return wins[i]
}
