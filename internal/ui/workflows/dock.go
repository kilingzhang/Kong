package workflows

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
)

// The message box under the canvas of a Workflow (docs/specs/workflows.md 4.6).
// It is the box of a new chat, which the app draws: writing into it opens a
// chat in a project, with a run of the Workflow the canvas shows.

// StartArgs describe that box.
type StartArgs struct {
	Args
	Pick agentchat.FlowPick
}

const (
	dockW = float32(720)
	// dockLeast is the least width of the box beside an open panel. A canvas
	// with less room has the panel alone.
	dockLeast = float32(380)
	dockGap   = float32(14)
)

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

// dock is the message box over the lower edge of the canvas.
func (d *pen) dock(c *ui.Context, b *board) {
	b.stands.docked = false
	if !b.starts() || b.rect.W <= 0 {
		if b.starts() {
			b.stands.docked = true
			c.Invalidate() // the canvas has no size yet
		}
		return
	}
	panel, room := b.clear()
	w := min(dockW, room-60)
	if w < dockLeast {
		if panel {
			return
		}
		w = room - 2*dockGap
	}
	b.stands.docked = true
	ui.Row(c.Key("dock-room")).Absolute().Left(0).Width(room).Bottom(dockGap).Justify(ui.Center).PassThrough().Children(func() {
		box := ui.Column(c.Key("dock"))
		b.stands.box = box.Bounds()
		box.Width(w).Children(func() { d.startBox(c, b, w) })
	})
}

// startBox draws the box itself.
func (d *pen) startBox(c *ui.Context, b *board, w float32) {
	d.ctl.host.RenderStart(c, StartArgs{Args: Args{Theme: d.th, Palette: d.p, Tx: d.tx, W: w}, Pick: agentchat.FlowPick{ServerID: b.key.server, ID: b.key.template, Exact: true}})
}

// under is the room at the lower edge that the message box takes.
func (b *board) under() float32 {
	if !b.stands.docked {
		return 0
	}
	if h := b.stands.box.H; h > 0 {
		return h + dockGap
	}
	return 154
}

// corner is how far the buttons for the zoom stand over the lower edge: over
// the message box where that has no room beside them.
func (b *board) corner() float32 {
	if left, h := b.stands.box.X-b.rect.X, b.under(); h > 0 && b.stands.box.W > 0 && left < b.stands.cornerW+2*dockGap {
		return h + 10
	}
	return dockGap
}
