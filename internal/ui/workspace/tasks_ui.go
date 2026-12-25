package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// The Tasks side of the app has its own window in the layout: a page over the
// whole width, and beside it the chat or the files the user opens from a task.

// TasksHost draws the Tasks side inside the frame.
type TasksHost interface {
	// RenderTasksPane draws the page: the list, the board, or one task.
	RenderTasksPane(c *ui.Context, t *ui.Theme, p kit.Palette, args TasksPaneArgs)
	// RenderTaskTab draws a task beside a chat, and RenderLinkTasks what Kong
	// found of the tasks that chat works on.
	RenderTaskTab(c *ui.Context, t *ui.Theme, p kit.Palette, args TaskTabArgs)
	RenderLinkTasks(c *ui.Context, t *ui.Theme, p kit.Palette, args TaskTabArgs)
	// RenderTaskChip draws the task of a chat next to its title, where the pane
	// is wide enough for it.
	RenderTaskChip(c *ui.Context, t *ui.Theme, p kit.Palette, blk *kit.UIBlock, paneW, height float32)
	// TaskName is a task's name, "" when it is not known here.
	TaskName(issueID string) string
	// MobileRenderTasks draws the phone's Tasks tab, MobileNewTask writes a new
	// one down, and RenderTaskPhoneBar draws the bar of a task's own screen next
	// to the back arrow.
	MobileRenderTasks(c *ui.Context, t *ui.Theme, p kit.Palette, args PhoneTasksArgs)
	MobileNewTask()
	RenderTaskPhoneBar(c *ui.Context, t *ui.Theme, p kit.Palette)
}

// TaskTabArgs describe a Right Panel tab about tasks.
type TaskTabArgs struct {
	// Place tells the tabs that show the same task apart.
	Place   string
	IssueID string
	// ChatSessionID is the chat the panel belongs to, "" for none.
	ChatSessionID string
	Width, Height float32
	Back          ui.Color
}

// TasksPaneArgs describe the pane of the Tasks page.
type TasksPaneArgs struct {
	Width, Height float32
	// HeaderH is the height of the strip at the top. The window's buttons take
	// Left and Right of it. Lead draws the button that opens the drawer of a
	// narrow window, and Tail the one that brings back the Right Panel, each if
	// the pane has it.
	HeaderH, Left, Right float32
	Lead, Tail           func()
	// Back is the color under the page.
	Back ui.Color
}

func (w *Controller) renderTasksLeaf(c *ui.Context, spec leafPaneRenderSpec, blk *kit.UIBlock, leafW float32, back ui.Color) {
	args := TasksPaneArgs{
		Width: leafW, Height: blk.LeafHandle.Bounds(c).H, HeaderH: max(spec.h, spec.m.PaneHeaderHeight), Back: back,
	}
	if spec.availW > 0 {
		args.Width = spec.availW
	}
	if args.Height <= 0 {
		args.Height = w.host.Viewport().UsableH
	}
	args.Left, args.Right, args.Lead = w.paneHeaderRoom(c, spec, blk)
	args.Tail = w.pagePanelButton(c, spec, blk)
	w.host.RenderTasksPane(c, spec.t, spec.p, args)
}

// pagePanelButton draws the button that brings back the Right Panel of a page,
// nil while there is nothing to bring back.
func (w *Controller) pagePanelButton(c *ui.Context, spec leafPaneRenderSpec, blk *kit.UIBlock) func() {
	if !w.HasPanelBesidePage(spec.win) || w.panelShowsBesidePage(spec.win) {
		return nil
	}
	return func() { w.renderPanelButton(c, spec.p, blk.ID) }
}

// panelShowsBesidePage reports whether the Right Panel stands next to the page,
// or over it in a narrow window.
func (w *Controller) panelShowsBesidePage(win *kit.WorkspaceWindow) bool {
	return w.FindOwnedRightPanelBlock(win, nil) != nil && (!w.host.Viewport().SlideOverInspector || w.IsSlideOverInspectorOpen(win))
}

func (w *Controller) renderPanelButton(c *ui.Context, p kit.Palette, blockID string) {
	size := w.TouchControlSize(c, 28)
	label := w.host.Tx(c).WorkspaceToggleChangesTooltip()
	btn := ui.ButtonBase(c.Key("tasks-panel")).Size(size, size).Shrink(0).Radius(8).Center().Label(label).Tooltip(label)
	color := p.Muted
	if btn.Pressed() {
		btn.Background(p.Pressed)
		color = p.Text
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
		color = p.Text
	}
	kit.ApplyTouchPressScale(c, btn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
	btn.Children(func() { kit.WSChangesPanelIcon.StandardView(c, color) })
	btn.OnClick(func() {
		w.TouchHapticSelection(c)
		w.ToggleWorkspaceRightPanel(blockID)
	})
}

// renderTaskTab draws a tab about tasks in the Right Panel.
func (w *Controller) renderTaskTab(c *ui.Context, rc *rightPanelRenderCtx, s *RightPanelSurface, body ui.Element) {
	_, back, _, _ := w.host.MainSurfaces(rc.t, rc.p)
	args := TaskTabArgs{Place: rc.blk.ID + "/" + s.ID, IssueID: s.IssueID, Width: rc.contentPaneW, Height: body.LayoutBounds().H, Back: back}
	if rc.ownerChat != nil {
		args.ChatSessionID = rc.ownerChat.SessionID
	}
	if args.Height <= 0 {
		args.Height = w.host.Viewport().UsableH
	}
	if s.Kind == RPKindTask {
		w.host.RenderTaskTab(c, rc.t, rc.p, args)
	} else {
		w.host.RenderLinkTasks(c, rc.t, rc.p, args)
	}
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
func (w *Controller) chatTabEngine(rc *rightPanelRenderCtx, s *RightPanelSurface) string {
	if sub := rc.wl.Blocks[s.SubBlockID]; s.Kind == RPKindChat && sub != nil {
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
