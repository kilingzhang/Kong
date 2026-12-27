package kit

import (
	"slices"

	"github.com/egoist/mygo/ui"
)

// The app has five sides: Sessions, Bots, Tasks, Workflow, and the scheduled
// tasks. All but Sessions have one window each, with this Kind. Such a window never holds a session of the
// session list, and no shortcut opens, splits, or closes it. Every other
// window belongs to Sessions, whose side is "".
const (
	WindowKindBots      = "bots"
	WindowKindTasks     = "tasks"
	WindowKindSchedules = "schedules"
	WindowKindWorkflows = "workflows"
)

// SideColumnTileSize is the standard square a button of the column on the
// window's left edge stands in.
const SideColumnTileSize = float32(32)

// sideColumnRoomy is the lowest window in which the column has all its buttons
// at the standard size: the title bar and the room under it (44), five sides
// with 4 between them, seven buttons with 2 between them, and 8 at the bottom
// make 464. The rest is for a higher title bar.
const sideColumnRoomy = float32(472)

// SideColumnTile is the square a button of the column stands in: the sides at
// its top and the buttons at its bottom. A window too low for all of them at
// the standard size has smaller squares, so that none is cut off.
func SideColumnTile(c *ui.Context, vp ViewportProfile) float32 {
	if !UsesTouchControls(c) && vp.UsableH > 0 && vp.UsableH < sideColumnRoomy {
		return 28
	}
	return WorkspaceControlSize(c, SideColumnTileSize)
}

// Side returns the side of the app w belongs to.
func (w *WorkspaceWindow) Side() string {
	if w != nil && (w.Kind == WindowKindBots || w.IsPage()) {
		return w.Kind
	}
	return ""
}

// IsBots reports whether w is the window for bots.
func (w *WorkspaceWindow) IsBots() bool { return w.Side() == WindowKindBots }

// IsPage reports whether w is a side that is one page over the whole width,
// with no list beside it.
func (w *WorkspaceWindow) IsPage() bool {
	return w != nil && (w.Kind == WindowKindTasks || w.Kind == WindowKindSchedules || w.Kind == WindowKindWorkflows)
}

// HasSessions reports whether w is a window of the Sessions side.
func (w *WorkspaceWindow) HasSessions() bool { return w != nil && w.Side() == "" }

// Side returns the side of the app the user is on.
func (wl *WorkspaceLayout) Side() string {
	if wl == nil {
		return ""
	}
	return wl.ActiveWindow().Side()
}

// InBots reports whether the user is on the Bots side of the app.
func (wl *WorkspaceLayout) InBots() bool { return wl.Side() == WindowKindBots }

// InTasks reports whether the user is on the Tasks side of the app.
func (wl *WorkspaceLayout) InTasks() bool { return wl.Side() == WindowKindTasks }

// InSchedules reports whether the user is on the scheduled tasks.
func (wl *WorkspaceLayout) InSchedules() bool { return wl.Side() == WindowKindSchedules }

// InWorkflows reports whether the user is on the Workflow side of the app.
func (wl *WorkspaceLayout) InWorkflows() bool { return wl.Side() == WindowKindWorkflows }

// InPage reports whether the side the user is on is one page without a list.
func (wl *WorkspaceLayout) InPage() bool { return wl != nil && wl.ActiveWindow().IsPage() }

// SessionWindows returns the windows that hold sessions.
func (wl *WorkspaceLayout) SessionWindows() []*WorkspaceWindow {
	return slices.DeleteFunc(slices.Clone(wl.Windows), func(w *WorkspaceWindow) bool { return !w.HasSessions() })
}

// SideWindow returns the window of a side other than Sessions, or nil until the
// user was there.
func (wl *WorkspaceLayout) SideWindow(side string) *WorkspaceWindow {
	if i := slices.IndexFunc(wl.Windows, func(w *WorkspaceWindow) bool { return side != "" && w.Side() == side }); i >= 0 {
		return wl.Windows[i]
	}
	return nil
}

// sideBlock returns the block of kind in the window of side, or nil.
func (wl *WorkspaceLayout) sideBlock(side, kind string) *UIBlock {
	for _, id := range LeafBlockIDsInWindow(wl.SideWindow(side)) {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == kind && !blk.Companion {
			return blk
		}
	}
	return nil
}

// BotChatBlock returns the block that shows a bot's chat, or nil.
func (wl *WorkspaceLayout) BotChatBlock() *UIBlock {
	return wl.sideBlock(WindowKindBots, BlockKindAgentChat)
}

// TasksBlock returns the block that shows the tasks, or nil.
func (wl *WorkspaceLayout) TasksBlock() *UIBlock {
	return wl.sideBlock(WindowKindTasks, BlockKindTasks)
}

// PageBlock returns the block of the page that w is, or nil.
func (wl *WorkspaceLayout) PageBlock(w *WorkspaceWindow) *UIBlock {
	switch w.Side() {
	case WindowKindTasks:
		return wl.TasksBlock()
	case WindowKindSchedules:
		return wl.sideBlock(WindowKindSchedules, BlockKindSchedules)
	case WindowKindWorkflows:
		return wl.sideBlock(WindowKindWorkflows, BlockKindWorkflows)
	}
	return nil
}

// ShowBots turns to the Bots side of the app and returns the block for the
// chat. The other windows keep everything as it is.
func (wl *WorkspaceLayout) ShowBots() *UIBlock {
	wl.showSide(WindowKindBots, BlockKindAgentChat)
	return wl.BotChatBlock()
}

// ShowTasks turns to the Tasks side of the app and returns its block.
func (wl *WorkspaceLayout) ShowTasks() *UIBlock {
	wl.showSide(WindowKindTasks, BlockKindTasks)
	return wl.TasksBlock()
}

// ShowSchedules turns to the scheduled tasks.
func (wl *WorkspaceLayout) ShowSchedules() { wl.showSide(WindowKindSchedules, BlockKindSchedules) }

// ShowWorkflows turns to the Workflow side of the app.
func (wl *WorkspaceLayout) ShowWorkflows() { wl.showSide(WindowKindWorkflows, BlockKindWorkflows) }

func (wl *WorkspaceLayout) showSide(side, block string) {
	if wl.ActiveWindow().HasSessions() {
		wl.SessionWindowID = wl.ActiveWindowID
	}
	win := wl.SideWindow(side)
	if win == nil {
		win = wl.AddWindow(block)
		win.Kind, win.Index = side, 0
	}
	wl.ActiveWindowID = win.ID
}

// ShowSessions turns to the session window the user was in last, and returns it.
func (wl *WorkspaceLayout) ShowSessions() *WorkspaceWindow {
	if win := wl.ActiveWindow(); win.HasSessions() {
		return win
	}
	wins := wl.SessionWindows()
	if len(wins) == 0 {
		return wl.AddWindow(BlockKindAgentChat)
	}
	i := max(0, slices.IndexFunc(wins, func(w *WorkspaceWindow) bool { return w.ID == wl.SessionWindowID }))
	wl.ActiveWindowID = wins[i].ID
	return wins[i]
}
