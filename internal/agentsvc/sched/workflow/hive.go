//go:build !ios && !android

package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// A node that a hive does (docs/specs/workflows.md 3.3, docs/specs/hive.md).
// The chat of the node leads the hive. Kong opens the hive when the node names
// members, and a session may open one itself when its work is too large for
// it; from then on the two are the same. The node is done when the hive has
// finished, and every round of it is a hive of its own with the same chats.

// maxHiveSays bounds the conclusion of a hive that a node passes on.
const maxHiveSays = 4000

// wantsHive reports whether a node is to be done by a hive.
func wantsHive(node agentproto.FlowNode) bool {
	return node.Kind == agentproto.FlowNodeAgent && node.Who != nil && len(node.Who.Hive) > 0
}

// hiveOf is the hive that does a visit now: the one its session leads.
func (m *Module) hiveOf(v agentproto.FlowVisit) (Hive, bool) {
	if m.hives == nil || v.Session == nil {
		return Hive{}, false
	}
	return m.hives.Led(v.Session.SessionID)
}

// liveHive is the hive of a visit that is not over, also when its lead is
// gone.
func (m *Module) liveHive(v agentproto.FlowVisit) (Hive, bool) {
	if h, ok := m.hiveOf(v); ok {
		return h, true
	}
	if m.hives == nil || v.Hive == "" {
		return Hive{}, false
	}
	h, ok := m.hives.Hive(v.Hive)
	return h, ok && !h.Over
}

// hiveNote tells the session of a visit what an earlier hive of its node left:
// of one that was ended before it finished, where the work is that never came
// into the run's folder; of one a judge had, its conclusion.
func (m *Module) hiveNote(st *flow.State, v agentproto.FlowVisit) string {
	id, own := lastHive(st, v)
	if m.hives == nil || id == "" {
		return ""
	}
	h, ok := m.hives.Hive(id)
	switch {
	case !ok || !h.Over:
		return ""
	case h.Finished:
		if node, _ := st.Graph().Node(v.Node); own && node.Kind == agentproto.FlowNodeReview {
			return "Your hive finished with:\n" + h.Conclusion
		}
		return ""
	case v.How == agentproto.FlowStartOver:
		return ""
	}
	note := ""
	if own {
		note = "The hive that did this node was ended before it finished. Go on without it."
	}
	if h.Left {
		note = strings.TrimSpace(note + fmt.Sprintf(" What the members of the last hive finished did not come into the run's folder. It is on the branch %s: take over what is still right.", h.Branch))
	}
	return note
}

// setOut has the session of a visit start on it: alone with a line that says
// why it is woken, or as the lead of the node's hive.
func (m *Module) setOut(ctx context.Context, st *flow.State, r *run, visit string, ref agentproto.SessionRef, node agentproto.FlowNode, body string) {
	if wantsHive(node) {
		_ = m.openHive(ctx, st.ID(), visit, ref, node)
		return
	}
	m.wake(ctx, st, r, visit, ref, node, body)
}

// openHive opens the hive of a visit around its session, which leads it. It
// reports whether the run changed.
func (m *Module) openHive(ctx context.Context, id, visit string, lead agentproto.SessionRef, node agentproto.FlowNode) bool {
	ctx = context.WithoutCancel(ctx)
	st, err := m.flows.State(id)
	if err != nil {
		return false
	}
	v, ok := st.Visit(visit)
	if !ok || v.LeftMs != 0 || v.Work != agentproto.FlowWorkStarted {
		return false
	}
	hive := ""
	if m.hives == nil {
		err = errors.New("this Kong opens no hives")
	} else {
		after, _ := lastHive(st, v)
		hive, err = m.hives.Open(ctx, NodeHive{
			Lead: lead, Title: st.Start().Name + " · " + node.Name, Goal: hiveGoal(st, v, m.notes(st, v)),
			With: hiveAgents(st, node), Names: node.Who.Team(node.ID), NamesFrom: node.ID, Shared: !st.Start().Worktree, After: after,
		})
	}
	_, wrote, werr := m.write(ctx, id, "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		if cv, ok := cur.Visit(visit); !ok || cv.LeftMs != 0 || cv.Work != agentproto.FlowWorkStarted || cur.Phase() == agentproto.FlowOver {
			return nil, nil
		}
		if err != nil {
			return []agentproto.FlowRecord{waitRec(visit, agentproto.FlowWaitStuck, agentproto.FlowWhyNoHive.Text(err.Error()), 0)}, nil
		}
		return []agentproto.FlowRecord{workRec(agentproto.FlowWork{Visit: visit, State: agentproto.FlowWorkStarted, Hive: hive, Head: v.Head})}, nil
	})
	if hive != "" && (werr != nil || !wrote) {
		_ = m.hives.End(ctx, hive) // the run went elsewhere while it was opened
	}
	return wrote
}

// hiveAgents are the agents that do a node beside the one that leads.
func hiveAgents(st *flow.State, node agentproto.FlowNode) []agentproto.FlowAgent {
	with := slices.Clone(node.Who.Hive)
	for i, a := range with {
		if a.Agent == agentproto.FlowRunAgent {
			if with[i] = st.Start().Who; a.Computer != "" {
				with[i].Computer = a.Computer
			}
		}
	}
	return with
}

// lastHive is the last hive that did the node of a visit, and whether it did
// this visit.
func lastHive(st *flow.State, v agentproto.FlowVisit) (id string, own bool) {
	visits := st.Visits()
	for i := len(visits) - 1; i >= 0; i-- {
		if u := visits[i]; u.Node == v.Node && u.Hive != "" {
			return u.Hive, u.ID == v.ID
		}
	}
	return "", false
}

// tendHive looks after a visit that a hive does. mine says one does, and
// changed that the run changed.
func (m *Module) tendHive(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) (changed, mine bool) {
	h, leads := m.hiveOf(v)
	if !leads {
		if v.Hive == "" || m.hives == nil || node.Kind != agentproto.FlowNodeAgent {
			return false, false
		}
		// One that finished and was ended before Kong took its work: by the
		// user, or because Kong stopped in between.
		ended, ok := m.hives.Hive(v.Hive)
		if !ok || !ended.Over || !ended.Finished {
			return false, false
		}
		return m.takeHive(ctx, st, node, v, ended), true
	}
	started := agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkStarted, Session: v.Session, Hive: h.ID, Head: v.Head}
	switch {
	case v.Hive != h.ID:
		return m.step(ctx, st, workRec(started)), true // its session opened it
	case h.Finished:
		if h.Busy {
			return false, true // somebody still ends their turn
		}
		return m.takeHive(ctx, st, node, v, h), true
	case h.Waits != "":
		return m.waitHive(ctx, st, v, h.Waits), true
	case v.Wait != nil:
		return m.step(ctx, st, workRec(started)), true // it goes on
	}
	return false, true
}

// takeHive takes what a finished hive made into the run's folder, ends the
// hive, and has its node done.
func (m *Module) takeHive(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit, h Hive) bool {
	if h.Branch != "" {
		if err := m.there(ctx, st); err != nil {
			return m.folderGone(ctx, st, err)
		}
		var conflicts []string
		unlock, err := m.inUse.merge(st.Start().Folder)
		if err == nil {
			conflicts, err = m.hives.BringIn(ctx, h.ID)
			unlock()
		}
		switch {
		case errors.Is(err, ErrFolderBusy):
			return m.waitFolder(ctx, st, v, agentproto.FlowWhyHiveBusy.Text())
		case err != nil:
			return m.waitHive(ctx, st, v, agentproto.FlowWhyHiveNotIn.Text(err.Error()))
		case len(conflicts) > 0 && h.Over:
			return m.waitHive(ctx, st, v, agentproto.FlowWhyHiveEnded.Text(h.Branch, strings.Join(conflicts, ", ")))
		case len(conflicts) > 0:
			// The run's folder changed meanwhile: that is work for the hive.
			if err := m.hives.Add(ctx, h.ID, "Bring in the run's work", fmt.Sprintf(
				"The Workflow run's folder changed while the hive worked, and the two do not merge: %s. Run `git merge %s` in your copy, resolve so that both hold, and run the checks.",
				strings.Join(conflicts, ", "), worksIn(st, v).Branch)); err != nil {
				return m.waitHive(ctx, st, v, agentproto.FlowWhyHiveConflict.Text(strings.Join(conflicts, ", ")))
			}
			return false
		}
	}
	if !h.Over {
		if err := m.hives.End(ctx, h.ID); err != nil {
			return false // ended meanwhile: it is looked at again
		}
	}
	if node.Kind != agentproto.FlowNodeAgent {
		return true // a judge had it opened: the verdict is the judge's own
	}
	return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkDone, Text: cut(h.Conclusion, maxHiveSays)}))
}

// waitHive says why the hive of a visit waits for the user, once for the same
// reason.
func (m *Module) waitHive(ctx context.Context, st *flow.State, v agentproto.FlowVisit, text string) bool {
	if w := v.Wait; w != nil && w.For == agentproto.FlowWaitHive && w.Text == text {
		return false
	}
	return m.step(ctx, st, waitRec(v.ID, agentproto.FlowWaitHive, text, 0))
}

// dropHives does to the hives of visits what happened to the visits: they are
// ended with a visit that was left or called off, and stand while the run is
// paused.
func (m *Module) dropHives(ctx context.Context, visits []agentproto.FlowVisit, paused bool) {
	for _, v := range visits {
		h, ok := m.liveHive(v)
		switch {
		case !ok:
		case paused:
			_ = m.hives.Pause(ctx, h.ID)
		default:
			_ = m.hives.End(ctx, h.ID)
		}
	}
}

// resumeHives lets the hives of a run that goes on go on too.
func (m *Module) resumeHives(ctx context.Context, st *flow.State) {
	for _, v := range st.Active() {
		if h, ok := m.hiveOf(v); ok && h.Waits != "" {
			_ = m.hives.Resume(ctx, h.ID)
		}
	}
}

// HiveRested hears how a turn of a member of a hive ended: what it used counts
// at the node the hive does, and the node may go on.
func (m *Module) HiveRested(hive, sessionID string, end agentproto.RoomTurnEnd) {
	m.mu.Lock()
	id, ctx := m.led[hive], m.ctx
	m.mu.Unlock()
	if id == "" {
		return
	}
	if st, err := m.flows.State(id); err == nil {
		if visit, ok := st.HiveSpender(hive); ok {
			m.count(ctx, spender{flow: id, visit: visit}, sessionID, end.TurnID, end.Use, end.WorkMs)
		}
	}
	m.HiveMoved(hive)
}

// HiveMoved hears that something happened in a hive. It never blocks and calls
// nothing back, so it may be called under the lock of the hives.
func (m *Module) HiveMoved(hive string) {
	m.mu.Lock()
	id, ctx := m.led[hive], m.ctx
	m.mu.Unlock()
	if id != "" {
		go m.Look(ctx, id)
	}
}
