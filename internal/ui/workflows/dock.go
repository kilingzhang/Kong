package workflows

import (
	"kong/internal/client/agentchat"
	"kong/locales"
)

// A run is started with a message (docs/specs/workflows.md 4.7). Whatever starts
// one here opens the message box of a new chat, with the Workflow on it.

// dockGap is the room around what stands in a corner of the canvas.
const dockGap = float32(14)

// clear is the part of the canvas that no panel stands on, from its left edge.
func (b *board) clear() (panel bool, w float32) {
	w = b.rect.W
	if b.rect.W >= panelW+120 && (b.node(b.sel) != nil || b.pastShows()) {
		return true, w - panelW - dockGap
	}
	return false, w
}

// starts reports whether a run can be started from the page as it is.
func (b *board) starts() bool { return b.run == nil && !b.looksBack() }

// startOf opens the message box for a Workflow, in its own project where it is
// one's.
func (ctl *Controller) startOf(at shown) {
	t, ok := ctl.flows().Template(at.server, at.template)
	if !ok {
		return
	}
	pick := agentchat.FlowPick{ServerID: t.ServerID, ID: t.ID}
	switch {
	case ctl.changedBoard(at) != nil:
		pick.Exact = true // with the change that is not kept yet
	case t.Base != "":
		pick.ID = t.Base // the project says which version runs
	}
	server, p := ctl.goesTo()
	if t.Project != nil {
		server, p.ID = t.ServerID, t.Project.ID
	}
	ctl.host.StartRun(server, p.ID, pick)
}

// Compose opens the message box for the Workflow that shows, or else the one
// the shown run was of or the next to begin with.
func (ctl *Controller) Compose(tx locales.Messages) {
	at := ctl.at
	if at.template == "" {
		if at = ctl.last(tx); at == (shown{}) {
			ctl.host.QueueToast("info", tx.FlowNewNoComputer(), "")
			return
		}
	}
	ctl.startOf(at)
}
