package workspace

import (
	"slices"

	"kong/internal/ui/kit"
)

// The chat beside the Workflow page (docs/specs/workflows.md 4.8): one tab of
// its Right Panel that turns to another chat with what the canvas shows.

func followsPage(s *RightPanelSurface) bool { return s.Follows }

// workflowTalkTab returns that tab with its panel, or nil.
func (w *Controller) workflowTalkTab() (*kit.UIBlock, *RightPanelPane, *RightPanelSurface) {
	panel := w.FindOwnedRightPanelBlock(w.EnsureLayout().SideWindow(kit.WindowKindWorkflows), nil)
	if panel == nil {
		return nil, nil, nil
	}
	rp := w.RightPanels[panel.ID]
	if rp == nil {
		return nil, nil, nil
	}
	if i := slices.IndexFunc(rp.Surfaces, followsPage); i >= 0 {
		return panel, rp, rp.Surfaces[i]
	}
	return panel, rp, nil
}

// WorkflowTalk is the block of the chat beside the canvas, nil while there is
// none, and whether it is in sight.
func (w *Controller) WorkflowTalk() (blk *kit.UIBlock, shows bool) {
	_, rp, tab := w.workflowTalkTab()
	if tab == nil {
		return nil, false
	}
	wl := w.EnsureLayout()
	return wl.Blocks[tab.SubBlockID], rp.ActiveSurfaceID == tab.ID && w.panelShowsBesidePage(wl.SideWindow(kit.WindowKindWorkflows))
}

// talkIsPartOf reports whether win is the Workflow page with its chat beside
// it: the two are one, and neither steps back while the user is in the other.
func (w *Controller) talkIsPartOf(win *kit.WorkspaceWindow) bool {
	if win.Side() != kit.WindowKindWorkflows {
		return false
	}
	_, shows := w.WorkflowTalk()
	return shows
}

// OpenWorkflowTalk returns the block of the chat beside the canvas, and puts the
// tab there while there is none. With front it is brought before other tabs;
// without, the user goes on with what they were at.
func (w *Controller) OpenWorkflowTalk(front bool) *kit.UIBlock {
	wl := w.EnsureLayout()
	win := wl.SideWindow(kit.WindowKindWorkflows)
	page := wl.PageBlock(win)
	if page == nil {
		return nil
	}
	if _, _, tab := w.workflowTalkTab(); tab != nil && !front {
		return wl.Blocks[tab.SubBlockID]
	}
	focused := win.FocusedBlockID
	panelID := w.EnsureWorkspaceRightPanelOpen(page.ID)
	rp := w.RightPanels[panelID]
	if rp == nil {
		return nil
	}
	i := slices.IndexFunc(rp.Surfaces, followsPage)
	if i < 0 {
		id := w.OpenRightPanelSurfaceInPane(panelID, page.ID, RPKindChat, "", nil)
		if i = slices.IndexFunc(rp.Surfaces, func(s *RightPanelSurface) bool { return s.ID == id }); i < 0 {
			return nil
		}
		rp.Surfaces[i].Follows = true
	}
	tab := rp.Surfaces[i]
	if front {
		if w.host.Viewport().SlideOverInspector {
			w.SetSlideOverInspectorOpen(win, true)
		}
		w.ActivateRightPanelSurface(panelID, rp, tab.ID)
	} else {
		win.FocusedBlockID = focused
	}
	return wl.Blocks[tab.SubBlockID]
}

// TurnWorkflowTalk has the chat beside the canvas be another one. A chat that is
// open there in a tab of its own goes along with the page from here.
func (w *Controller) TurnWorkflowTalk(sessionID string) {
	panel, rp, tab := w.workflowTalkTab()
	if tab == nil {
		return
	}
	wl := w.EnsureLayout()
	blk := wl.Blocks[tab.SubBlockID]
	if blk == nil || blk.SessionID == sessionID {
		return
	}
	for _, s := range rp.Surfaces {
		if sub := wl.Blocks[s.SubBlockID]; s != tab && s.Kind == RPKindChat && sub != nil && sub.SessionID == sessionID {
			front := rp.ActiveSurfaceID == tab.ID
			s.Follows = true
			w.CloseRightPanelSurfaceInternal(panel.ID, rp, tab.ID, false)
			if front {
				w.ActivateRightPanelSurface(panel.ID, rp, s.ID)
			}
			return
		}
	}
	w.host.SwitchBlockSession(blk, sessionID)
	w.host.SyncAgentAttachments()
	w.host.MarkVisibleActiveSessionRead()
	w.host.InvalidateAllWindows()
}

// shutWorkflowTalk says so when the user puts the chat beside the canvas away.
func (w *Controller) shutWorkflowTalk(gone ...*RightPanelSurface) {
	if slices.ContainsFunc(gone, followsPage) {
		w.host.WorkflowTalkShut()
	}
}
