package workflows

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/live"
)

// What stands beside a canvas shows its board as it is, and is made anew once
// that is another. What only one part knows, such as which of its lists are
// unfolded, that part follows itself with live.Read.

// sight is what those parts show of a board.
type sight struct {
	rev int
	// world counts the changes of computers and projects, and devices are
	// the computers, which may be away.
	world   uint64
	devices []Device
	run     agentproto.FlowSummary
	tpl     agentchat.FlowTemplateEntry
	kinds   []agentproto.FlowKind
	news    *news
	ed      editSight
	said    saidSight
	// reach says that the home of the run can be asked, says that a sentence
	// changes the drawing, and writes that a model writes its code.
	reach, says, writes bool
}

// editSight is what they show of the changes on a canvas.
type editSight struct {
	can, had, sending, open, draft bool
	undo, redo                     int
	what                           string
	named                          *naming
}

// saidSight is what they show of a sentence about the drawing.
type saidSight struct {
	it           *saying
	busy, failed bool
	back         string
}

func (ctl *Controller) sight(b *board) sight {
	now := sight{rev: b.rev, world: ctl.host.Rev(), devices: ctl.host.Devices(), news: b.news, says: ctl.canSay(b), writes: ctl.writes(b), kinds: ctl.flows().Kinds(b.home())}
	if b.entry != nil {
		now.run, now.reach = b.entry.FlowSummary, ctl.flows().Reachable(b.entry)
	} else {
		now.tpl, _ = ctl.flows().Template(b.key.server, b.key.template)
		now.reach = ctl.flows().Connected(b.key.server)
	}
	ed := &b.ed
	now.ed = editSight{can: ed.can, had: ed.had, sending: ed.sending, open: ed.open, draft: ed.draft, undo: len(ed.undo), redo: len(ed.redo), what: ed.what, named: ed.named}
	if it := b.said; it != nil {
		now.said = saidSight{it: it, busy: it.busy, failed: it.failed, back: it.back}
	}
	return now
}

// board makes a part that shows b, and makes it anew once b is another.
func (d *pen) board(b *board, view func()) {
	live.From(func() sight { return d.ctl.sight(b) }, func(sight) { view() })
}
