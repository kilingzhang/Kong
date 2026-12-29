package main

import (
	"cmp"

	chatui "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

// phonePlace is what a phone shows over its list, and how to come back to it.
// There is none on the list, and in a window that is wider.
func (a *app) phonePlace() (workspace.PhoneScreen, chatui.WorkspaceNavEntry, bool) {
	ws := a.wsCtrl()
	if !ws.UsesPhoneSessionRoot() || ws.NavA.PhoneOnSessionList {
		return workspace.PhoneScreen{}, chatui.WorkspaceNavEntry{}, false
	}
	e, ok := a.chatCtrl().CurrentWorkspaceNavEntry()
	return workspace.PhoneScreen{Side: ws.EnsureLayout().Side(), Name: cmp.Or(e.IssueID, e.Flow, e.SessionID, e.ProjectID)}, e, ok
}

// leads shows something that what is in front leads to. On a phone, going back
// from there leads to where the user was.
func (a *app) leads(show func()) {
	shell := &a.wsCtrl().PhoneShell
	from, place, over := a.phonePlace()
	if !over || shell.Leading {
		show()
		return
	}
	shell.Leading = true
	show()
	shell.Leading = false
	if to, _, shows := a.phonePlace(); shows && from != to {
		a.wsCtrl().LedTo(from, to, func() bool { return a.chatCtrl().GoBackTo(place) })
	}
}

func (h *workspaceHost) PhoneScreen() workspace.PhoneScreen {
	at, _, _ := h.a.phonePlace()
	return at
}

func (h *workspaceHost) KeepsPhoneScreen(s workspace.PhoneScreen) bool {
	switch s.Side {
	case kit.WindowKindTasks:
		return s.Name != "" && h.a.issuesUI().Shown() == s.Name
	case kit.WindowKindWorkflows:
		return h.a.workflowsUI().Opened() && h.a.workflowsUI().Place() == s.Name
	}
	return false
}
