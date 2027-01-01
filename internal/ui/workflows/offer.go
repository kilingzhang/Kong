package workflows

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// What the message box of a chat knows of the Workflows (docs/specs/workflows.md
// 4.7): which ones a message can start in a project, what each leads through,
// and what a start asks the project's computer for.

// offerList is what can be started at a place, as it was worked out for these
// revisions.
type offerList struct {
	rev, hostRev uint64
	tx           locales.Messages
	all          []offer
}

// offer is a Workflow to start. runs is the one that does: the version that
// stands in for it in the project, where there is one.
type offer struct {
	agentchat.FlowOffer
	runs agentchat.FlowTemplateEntry
}

// countsIn reports whether a Workflow counts in a project of a computer: in
// every one, or as that one's own.
func countsIn(t agentchat.FlowTemplateEntry, serverID, projectID string) bool {
	return t.Project == nil || t.ServerID == serverID && t.Project.ID == projectID
}

// runsAs is what a run in a project begins as when a Workflow is asked for: the
// version that stands in for it there, or for one of Kong's what the user made
// of it for every project, which another of their computers can keep.
func (ctl *Controller) runsAs(t agentchat.FlowTemplateEntry, serverID, projectID string) agentchat.FlowTemplateEntry {
	if t.ServerID == serverID {
		if v, ok := ctl.flows().Stands(serverID, t.ID, projectID); ok {
			return v
		}
	}
	if t.BuiltIn {
		if v, ok := ctl.forAll(t.ID); ok {
			return v
		}
	}
	return t
}

// offerOf describes a Workflow that runs would start as.
func (ctl *Controller) offerOf(tx locales.Messages, pick agentchat.FlowPick, runs agentchat.FlowTemplateEntry) offer {
	drawing := runs.Drawing
	if d := ctl.unkept(pick); d != nil {
		drawing = *d
	}
	o := offer{runs: runs, FlowOffer: agentchat.FlowOffer{FlowPick: pick, Name: say(tx, runs.Name), About: say(tx, runs.About)}}
	for _, n := range drawing.Graph().Steps() {
		o.Steps = append(o.Steps, agentchat.FlowStep{Name: say(tx, n.Name), Yours: n.Kind == agentproto.FlowNodeAsk})
	}
	if marks := drawing.Marks(); len(marks) == 1 {
		o.Broken = markWords(tx, marks[0])
	} else if len(marks) > 1 {
		o.Broken = tx.FlowMarksCount(len(marks))
	}
	return o
}

// offered are the Workflows a run on a computer can be started from: the
// user's own there, those of the user's other computers where others says so,
// and then those that come with Kong. A project's version of one is not among
// them: it runs where that one is started in its project.
func (ctl *Controller) offered(serverID string, others bool) []agentchat.FlowTemplateEntry {
	var own, away, builtIn []agentchat.FlowTemplateEntry
	for _, t := range ctl.flows().Templates() {
		switch {
		case t.Base != "":
		case t.ServerID != serverID:
			if others && !t.BuiltIn && ctl.flows().Connected(t.ServerID) {
				away = append(away, t)
			}
		case t.BuiltIn:
			builtIn = append(builtIn, t)
		default:
			own = append(own, t)
		}
	}
	return slices.Concat(own, away, builtIn)
}

func (ctl *Controller) offersAt(tx locales.Messages, at agentchat.FlowPlace) []offer {
	rev, hostRev := ctl.flows().Rev(), ctl.host.Rev()
	if l := ctl.offers[at]; l != nil && l.rev == rev && l.hostRev == hostRev && l.tx == tx {
		return l.all
	}
	l := &offerList{rev: rev, hostRev: hostRev, tx: tx}
	var own, rest []offer
	for _, t := range ctl.offered(at.ServerID, true) {
		if !countsIn(t, at.ServerID, at.ProjectID) {
			continue
		}
		o := ctl.offerOf(tx, agentchat.FlowPick{ServerID: t.ServerID, ID: t.ID}, ctl.runsAs(t, at.ServerID, at.ProjectID))
		if t.ServerID != at.ServerID {
			o.About = kit.JoinWords(o.About, ctl.host.ServerLabel(t.ServerID))
		}
		if t.Project != nil {
			own = append(own, o)
		} else {
			rest = append(rest, o)
		}
	}
	l.all = append(own, rest...)
	if len(ctl.offers) > 16 {
		clear(ctl.offers)
	}
	ctl.offers[at] = l
	return l.all
}

// FlowOffers are the Workflows a message can start in a project: Auto first,
// then the project's own. One that was picked and is not among them stands
// before them.
func (ctl *Controller) FlowOffers(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) []agentchat.FlowOffer {
	var out []agentchat.FlowOffer
	if o, ok := ctl.auto(tx, at); ok {
		out = append(out, o)
	}
	if o, ok := ctl.brought(tx, at, pick); ok {
		out = append(out, o.FlowOffer)
	}
	for _, o := range ctl.offersAt(tx, at) {
		out = append(out, o.FlowOffer)
	}
	return out
}

// brought is a Workflow that was picked and is none of a project's: it counts in
// another project, from where the user turned the message box to this one, or its
// computer went away meanwhile. It stays the one that is picked.
func (ctl *Controller) brought(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) (offer, bool) {
	t, ok := ctl.flows().Template(pick.ServerID, pick.ID)
	if !ok || pick.Exact || t.BuiltIn || t.Base != "" ||
		slices.ContainsFunc(ctl.offersAt(tx, at), func(o offer) bool { return o.FlowPick == pick }) {
		return offer{}, false
	}
	o := ctl.offerOf(tx, pick, t)
	if t.Project != nil {
		o.About = kit.JoinWords(o.About, t.Project.Name)
	}
	if t.ServerID != at.ServerID {
		o.About = kit.JoinWords(o.About, ctl.host.ServerLabel(t.ServerID))
	}
	return o, true
}

func (ctl *Controller) pickOffer(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) (offer, bool) {
	if pick.Exact {
		t, ok := ctl.flows().Template(pick.ServerID, pick.ID)
		if !ok {
			return offer{}, false
		}
		return ctl.offerOf(tx, pick, t), true
	}
	if o, ok := ctl.brought(tx, at, pick); ok {
		return o, true
	}
	all := ctl.offersAt(tx, at)
	if len(all) == 0 {
		return offer{}, false
	}
	find := func(is func(o offer) bool) (offer, bool) {
		if i := slices.IndexFunc(all, is); i >= 0 {
			return all[i], true
		}
		return offer{}, false
	}
	if pick.ID != "" {
		// Kong's own are on every computer.
		if o, ok := find(func(o offer) bool {
			return o.ID == pick.ID && (o.ServerID == pick.ServerID || o.ServerID == at.ServerID)
		}); ok {
			return o, true
		}
	}
	// The one the project's last run was, the one that was started last, or
	// the first of Kong's.
	for _, e := range ctl.flows().Runs() {
		if e.Template == "" || e.ServerID != at.ServerID || e.Project == nil || e.Project.ID != at.ProjectID || e.Owner.Kind == agentproto.FlowOwnerNode {
			continue
		}
		if o, ok := find(func(o offer) bool { return o.ID == e.Template || o.runs.ID == e.Template }); ok {
			return o, true
		}
		break
	}
	if o, ok := find(func(o offer) bool { return o.ID == ctl.handed }); ok {
		return o, true
	}
	if o, ok := find(func(o offer) bool { return o.runs.BuiltIn || o.runs.Base != "" }); ok {
		return o, true
	}
	return all[0], true
}

// FlowOffer is the Workflow that was picked. Without a pick it is Auto, or the
// one to begin with where no model can choose.
func (ctl *Controller) FlowOffer(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) (agentchat.FlowOffer, bool) {
	if pick.ID == "" {
		if o, ok := ctl.auto(tx, at); ok {
			return o, true
		}
	}
	o, ok := ctl.pickOffer(tx, at, pick)
	return o.FlowOffer, ok
}

// FlowBegin names the Workflow in a start, and reports whether it can start
// now: one that another computer keeps is read first.
func (ctl *Controller) FlowBegin(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) (in agentproto.FlowBegin, ready bool) {
	o, ok := ctl.pickOffer(tx, at, pick)
	if !ok || o.Broken != "" || !ctl.flows().Connected(at.ServerID) {
		return in, false
	}
	in.Template = o.ID
	if pick.Exact {
		in.Version = o.runs.Version
		if d := ctl.unkept(pick); d != nil {
			in.Drawing = d
			return in, true
		}
	}
	if k := ctl.carry(o.runs, at.ServerID); k != nil {
		if k.tpl == nil {
			return in, false
		}
		k.into(&in, ctl.deviceID(k.from.server))
	}
	return in, true
}

// RenderFlowCarry says what comes along with a Workflow of another computer: the
// one now tells, for a run where it tells.
func (ctl *Controller) RenderFlowCarry(t *ui.Theme, p kit.Palette, tx locales.Messages, now func() (at agentchat.FlowPlace, pick agentchat.FlowPick)) {
	live.Sync(func() {
		at, pick := now()
		if o, ok := ctl.pickOffer(tx, at, pick); ok {
			ctl.carry(o.runs, at.ServerID)
		}
	})
	live.From(func() coming {
		at, pick := now()
		if o, ok := ctl.pickOffer(tx, at, pick); ok {
			return ctl.coming(o.runs, at.ServerID)
		}
		return coming{}
	}, ctl.pen(t, p, tx).carryField)
}

// FlowBegan takes in a run that a message started.
func (ctl *Controller) FlowBegan(at agentchat.FlowPlace, pick agentchat.FlowPick, run agentproto.Flow) {
	ctl.flows().Began(at.ServerID, run)
	ctl.handed = pick.ID
}

// HasFlows reports whether a chat has started runs.
func (ctl *Controller) HasFlows(chatID string) bool {
	return len(ctl.flows().Of(agentproto.FlowOwnerChat, chatID)) > 0
}

// unkept is the drawing of the picked Workflow as the user changed it on the
// page and has not said yet where the change counts: a run started there runs
// it. nil without one.
func (ctl *Controller) unkept(pick agentchat.FlowPick) *agentproto.FlowDrawing {
	if !pick.Exact {
		return nil
	}
	b := ctl.changedBoard(shown{server: pick.ServerID, template: pick.ID})
	if b == nil {
		return nil
	}
	d := b.drawing.Clone()
	return &d
}
