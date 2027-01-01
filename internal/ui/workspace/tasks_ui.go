package workspace

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// The Tasks side of the app has its own window in the layout: a page over the
// whole width, and beside it the chat or the files the user opens from a task.

// TasksHost draws the Tasks side inside the frame.
type TasksHost interface {
	// RenderTasksPane draws the page: the list, the board, or one task.
	RenderTasksPane(args PageArgs)
	// RenderTaskTab draws a task beside a chat, and RenderLinkTasks what Kong
	// found of the tasks that chat works on.
	RenderTaskTab(t *ui.Theme, p kit.Palette, args TaskTabArgs)
	RenderLinkTasks(t *ui.Theme, p kit.Palette, args TaskTabArgs)
	// RenderTaskChip draws the task of a chat next to its title, where the pane
	// is wide enough for it.
	RenderTaskChip(t *ui.Theme, p kit.Palette, blk *kit.UIBlock, paneW func() float32, height float32)
	// TaskName is a task's name, "" when it is not known here.
	TaskName(issueID string) string
	// MobileRenderTasks draws the phone's Tasks tab, MobileNewTask writes a new
	// one down, and RenderTaskPhoneBar draws the bar of a task's own screen next
	// to the back arrow.
	MobileRenderTasks(t *ui.Theme, p kit.Palette, args PhoneTasksArgs)
	MobileNewTask()
	RenderTaskPhoneBar(t *ui.Theme, p kit.Palette)
}

// TaskTabArgs describe a Right Panel tab about tasks.
type TaskTabArgs struct {
	// Place tells the tabs that show the same task apart.
	Place   string
	IssueID string
	// ChatSessionID is the chat the panel belongs to, "" for none.
	ChatSessionID func() string
	W, H          func() float32
	// Back is the color under the page.
	Back func() s.Color
}

// panelShowsBesidePage reports whether the Right Panel stands next to the page,
// or over it in a narrow window.
func (w *Controller) panelShowsBesidePage(win *kit.WorkspaceWindow) bool {
	return w.FindOwnedRightPanelBlock(win, nil) != nil && (!w.host.Viewport().SlideOverInspector || w.IsSlideOverInspectorOpen(win))
}

// barButton is a button of the window's frame, square, with an icon that lights
// up with it.
func (d *pen) barButton(key, label string, icon kit.IconRef, size float32, tone s.Color) ui.Element {
	btn := ui.ButtonBase().Key(key).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(8), s.TextColor(tone),
		kit.Hovered(s.Background(d.p.Hover), s.TextColor(d.p.Text)), s.Pressed(s.Background(d.p.Pressed), s.TextColor(d.p.Text))).
		Label(label).Tooltip(label)
	kit.ApplyTouchPressScale(btn, 0.92, d.still)
	return btn.Children(func() { icon.StandardView(s.Color{}) })
}

// renderPanelButton draws the button that brings back the Right Panel of a page.
func (d *pen) renderPanelButton(blockID string) {
	d.barButton("tasks-panel", d.tx.WorkspaceToggleChangesTooltip(), kit.WSChangesPanelIcon, kit.WorkspaceControlSize(28), d.p.Muted).OnClick(func() {
		kit.PlayTouchHapticSelection()
		d.ToggleWorkspaceRightPanel(blockID)
	})
}

// CloseLinkTasks closes the tab of Link automatically beside a chat.
func (w *Controller) CloseLinkTasks(chatBlockID string) {
	wl := w.EnsureLayout()
	panel := w.FindOwnedRightPanelBlock(wl.WindowContainingBlock(chatBlockID), wl.Blocks[chatBlockID])
	if panel == nil {
		return
	}
	rp := w.RightPanels[panel.ID]
	if rp == nil {
		return
	}
	for _, s := range rp.Surfaces {
		if s.Kind == RPKindLinkTasks {
			w.CloseRightPanelSurfaceInternal(panel.ID, rp, s.ID, false)
			return
		}
	}
}

// chatTabEngine is the agent of the chat a tab shows beside the Tasks page.
func (w *Controller) chatTabEngine(s *RightPanelSurface) string {
	if sub := w.EnsureLayout().Blocks[s.SubBlockID]; s.Kind == RPKindChat && sub != nil {
		if sess, ok := w.host.FindSession(sub.SessionID); ok {
			return sess.EffectiveEngine()
		}
	}
	return ""
}

// ChatBesideTasks is the chat that shows beside the Tasks page, "" for none.
func (w *Controller) ChatBesideTasks() string {
	if sub := w.chatBesideTasks(); sub != nil && w.panelShowsBesidePage(w.EnsureLayout().SideWindow(kit.WindowKindTasks)) {
		return sub.SessionID
	}
	return ""
}

// DraftBesideTasks is the block of a new chat that shows beside the Tasks page.
func (w *Controller) DraftBesideTasks() string {
	if sub := w.chatBesideTasks(); sub != nil && sub.SessionID == "" {
		return sub.ID
	}
	return ""
}

// HasPanelBesidePage reports whether the page that win is has a Right Panel,
// shown or folded away.
func (w *Controller) HasPanelBesidePage(win *kit.WorkspaceWindow) bool {
	page := w.EnsureLayout().PageBlock(win)
	if page == nil {
		return false
	}
	hidden := w.HiddenRightPanels[w.rightPanelHiddenOwnerKey(win, nil, page)]
	return hidden != nil || w.FindOwnedRightPanelBlock(win, nil) != nil
}

func (w *Controller) chatBesideTasks() *kit.UIBlock {
	win := w.EnsureLayout().SideWindow(kit.WindowKindTasks)
	if win == nil {
		return nil
	}
	if rp := w.FindOwnedRightPanelBlock(win, nil); rp != nil {
		return w.ActiveRightPanelSideChatBlock(rp)
	}
	return nil
}
