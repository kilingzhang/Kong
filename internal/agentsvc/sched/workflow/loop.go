//go:build !ios && !android

package workflow

import (
	"context"
	"reflect"
	"slices"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// lookAgain is how often a fact from outside that is not true yet is looked
// at again when nothing tells Kong that it changed.
const lookAgain = 5 * time.Minute

// wakeAgain is how long Kong waits before it tries again to start a turn
// that could not start.
const wakeAgain = time.Minute

// Look does what a run asks for now, until it asks for nothing more
// (docs/specs/workflows.md 6.1). Only one caller looks at a run at a time;
// the others leave word that it changed.
func (m *Module) Look(ctx context.Context, id string) {
	m.mu.Lock()
	r := m.runLocked(id)
	m.newsLocked(r)
	if r.looking {
		r.again = true
		m.mu.Unlock()
		return
	}
	r.looking = true
	m.mu.Unlock()
	for {
		m.lookOnce(ctx, id, r)
		m.mu.Lock()
		if !r.again {
			r.looking = false
			m.mu.Unlock()
			return
		}
		r.again = false
		m.mu.Unlock()
	}
}

func (m *Module) lookOnce(ctx context.Context, id string, r *run) {
	for {
		began := m.now()
		st, err := m.flows.State(id)
		if err != nil {
			return
		}
		if st.Phase() != agentproto.FlowRunning {
			m.disarm(r)
			return
		}
		acted := false
		for _, t := range st.Next() {
			if m.do(ctx, st, r, t) {
				acted = true
				break // the run changed: ask it again
			}
		}
		if acted || m.tend(ctx, st, r) {
			continue
		}
		m.arm(st, r, began)
		return
	}
}

// do does one thing a run asks for. It reports whether the run changed.
func (m *Module) do(ctx context.Context, st *flow.State, r *run, t flow.Todo) bool {
	switch t.Kind {
	case flow.TodoLost:
		return m.step(ctx, st, agentproto.FlowRecord{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{Why: agentproto.FlowWhyNodeGone.Text()}})
	case flow.TodoFirst:
		return m.step(ctx, st, waitRec(t.Visit, agentproto.FlowWaitFirst, m.firstText(t), 0))
	case flow.TodoAsk:
		return m.step(ctx, st, waitRec(t.Visit, agentproto.FlowWaitUser, orText(t.Node.Work, t.Node.Name), 0))
	case flow.TodoLeave:
		if m.turnRuns(r, st, t.Visit) {
			return false // its session still writes
		}
		if changed, held := m.comeIn(ctx, st, r, t); held {
			return changed
		}
		return m.leave(ctx, st, t)
	case flow.TodoNeeded, flow.TodoRule, flow.TodoFact:
		if m.turnRuns(r, st, t.Visit) {
			return false
		}
		if changed, held := m.comeIn(ctx, st, r, t); held {
			return changed
		}
		return m.judge(ctx, st, r, t)
	case flow.TodoWork:
		return m.work(ctx, st, r, t)
	}
	return false
}

// firstText is what the user is asked before a node begins.
func (m *Module) firstText(t flow.Todo) string {
	if cmd := t.Condition.Command; cmd != "" {
		return agentproto.FlowWhyCommand.Text(cmd)
	}
	if t.Condition.UsesUser() {
		return agentproto.FlowWhyLookAs.Text(t.Condition.Sense.WatchedName())
	}
	if t.Script {
		name := orText(t.Node.Name, "this node")
		sc, _, err := scriptOf(t.Node)
		switch {
		case err != nil:
			return agentproto.FlowWhyScript.Text(name, err.Error())
		case t.Node.Own != "":
			return agentproto.FlowWhyOwnKind.Text(name, sc.Grants.Words())
		}
		return agentproto.FlowWhyScript.Text(name, sc.Grants.Words())
	}
	return agentproto.FlowWhyReaches.Text(orText(t.Node.Name, "This node"))
}

func orText(text, or string) string {
	if text == "" {
		return or
	}
	return text
}

// turnRuns reports whether the session of a visit is still in the turn in
// which it said that it is finished. What it left is judged once it rests.
func (m *Module) turnRuns(r *run, st *flow.State, visit string) bool {
	v, ok := st.Visit(visit)
	if !ok || v.Session == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return r.inTurn[v.Session.SessionID]
}

// leave takes a visit along the way its outcome names, with the folder as
// it was left.
func (m *Module) leave(ctx context.Context, st *flow.State, t flow.Todo) bool {
	var snap []agentproto.FlowRecord
	if v, ok := st.Visit(t.Visit); ok && v.Before != "" && v.After == "" {
		if ref := m.snapshot(ctx, st, t.Visit+"-after"); ref != "" {
			snap = append(snap, agentproto.FlowRecord{Kind: agentproto.FlowRecordSnapshot, Snapshot: &agentproto.FlowSnapshot{Visit: t.Visit, Left: true, Ref: ref}})
		}
	}
	return m.stepWith(ctx, st, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		recs, err := cur.Leave(t)
		return append(snap, recs...), err
	})
}

// snapshot keeps the run's own folder as it is now. A run in the project's
// folder keeps none: others change that folder too.
func (m *Module) snapshot(ctx context.Context, st *flow.State, name string) string {
	start := st.Start()
	if !start.Worktree || m.folders == nil || start.Folder == "" {
		return ""
	}
	if m.there(ctx, st) != nil {
		return ""
	}
	ref, err := m.folders.Snapshot(ctx, start.Folder, keptName(st, name))
	if err != nil {
		return ""
	}
	return ref
}

// keptName names a snapshot of a run: all of a run's, and of the runs inside
// its nodes, stand under one name.
func keptName(st *flow.State, name string) string {
	if keeps := st.Start().Keeps; keeps != "" {
		return keeps + "/" + st.ID() + "/" + name
	}
	return st.ID() + "/" + name
}

// there makes sure the run's own folder is there, and says why when it is
// gone and cannot be brought back.
func (m *Module) there(ctx context.Context, st *flow.State) error {
	start := st.Start()
	if !start.Worktree || m.folders == nil || start.Folder == "" {
		return nil
	}
	project := ""
	if start.Project != nil {
		project = start.Project.ID
	}
	return m.folders.Ready(ctx, project, Folder{Path: start.Folder, Branch: start.Branch, Base: start.Base})
}

// folderGone pauses a run whose folder cannot be brought back.
func (m *Module) folderGone(ctx context.Context, st *flow.State, err error) bool {
	return m.step(ctx, st, agentproto.FlowRecord{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{
		Why: agentproto.FlowWhyFolderGone.Text(err.Error()),
	}})
}

// step adds records Kong makes to the run as st shows it. It reports
// whether the run changed, by this or by somebody else meanwhile.
func (m *Module) step(ctx context.Context, st *flow.State, recs ...agentproto.FlowRecord) bool {
	return m.stepWith(ctx, st, func(*flow.State) ([]agentproto.FlowRecord, error) { return recs, nil })
}

func (m *Module) stepWith(ctx context.Context, st *flow.State, make func(cur *flow.State) ([]agentproto.FlowRecord, error)) bool {
	stale := false
	_, wrote, err := m.write(ctx, st.ID(), "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		if cur.LastSeq() != st.LastSeq() {
			stale = true
			return nil, nil
		}
		return make(cur)
	})
	if err != nil && !stale {
		return m.cannotGoOn(ctx, st.ID(), err)
	}
	return stale || wrote
}

// stepVisit adds records Kong makes to one visit, for what has to happen
// together with them: a session that is woken for them, a merge that was made.
// Ways beside it may go on meanwhile; only the visit itself has to stand as st
// shows it. It reports whether the records are in. When they are not, the run
// is to be looked at again.
func (m *Module) stepVisit(ctx context.Context, st *flow.State, visit string, recs ...agentproto.FlowRecord) bool {
	_, wrote, err := m.write(ctx, st.ID(), "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		if !stands(st, cur, visit) {
			return nil, nil
		}
		return recs, nil
	})
	if err != nil {
		m.cannotGoOn(ctx, st.ID(), err)
	}
	return wrote
}

// stands reports whether a visit and its node are in cur as they were in st.
func stands(st, cur *flow.State, visit string) bool {
	was, _ := st.Visit(visit)
	now, ok := cur.Visit(visit)
	before, _ := st.Graph().Node(was.Node)
	node, there := cur.Graph().Node(was.Node)
	// What it used and how long it takes is counted beside it.
	was.Use, was.WorkMs = now.Use, now.WorkMs
	return ok && there && st.Phase() == cur.Phase() && reflect.DeepEqual(was, now) && reflect.DeepEqual(before, node)
}

// cannotGoOn pauses a run whose rules refused what Kong was about to do, and
// says why: a run never stands still silently (docs/specs/workflows.md 12).
func (m *Module) cannotGoOn(ctx context.Context, id string, err error) bool {
	_, wrote, _ := m.write(ctx, id, "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		if cur.Phase() != agentproto.FlowRunning {
			return nil, nil
		}
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{Why: agentproto.FlowWhyCannotGoOn.Text(err.Error())}}}, nil
	})
	return wrote
}

// write changes a run and does what the change calls for outside its
// records: it stops the turns and commands of visits that are called off,
// and lets the runs inside its nodes follow.
func (m *Module) write(ctx context.Context, id, change string, by agentproto.IssueAuthor, make func(*flow.State) ([]agentproto.FlowRecord, error)) (agentproto.Flow, bool, error) {
	var before *flow.State
	out, recs, err := m.flows.Do(id, change, by, func(st *flow.State) ([]agentproto.FlowRecord, error) {
		before = st
		return make(st)
	})
	if err != nil || len(recs) == 0 {
		return out, false, err
	}
	m.after(ctx, before, recs)
	return out, true, nil
}

// after does what records that were just stored call for.
func (m *Module) after(ctx context.Context, before *flow.State, recs []agentproto.FlowRecord) {
	id := before.ID()
	now, err := m.flows.State(id)
	if err != nil {
		return
	}
	r := m.runOf(id)
	defer m.tell(r)
	running := now.Phase() == agentproto.FlowRunning
	still := map[string]bool{}
	for _, v := range now.Active() {
		still[v.ID] = true
	}
	var stop []agentproto.SessionRef
	var hives []agentproto.FlowVisit
	for _, v := range before.Active() {
		if running && still[v.ID] {
			continue
		}
		_, hive := m.liveHive(v)
		if hive {
			hives = append(hives, v)
		}
		// The visit is called off, or the run stands: nothing of it runs on.
		m.mu.Lock()
		for key, j := range r.jobs {
			if jobVisit(key) == v.ID {
				j.cancel()
				delete(r.jobs, key)
			}
		}
		runs := func(s *agentproto.SessionRef) bool {
			return s != nil && (r.inTurn[s.SessionID] || r.woken[s.SessionID] || r.unsure[s.SessionID])
		}
		if !hive && v.Work == agentproto.FlowWorkStarted && runs(v.Session) {
			stop = append(stop, *v.Session)
		}
		// So are the sessions its script started and still waits for.
		for _, step := range v.Steps {
			if s := step.Session; step.Done == 0 && runs(s) && !slices.Contains(stop, *s) {
				stop = append(stop, *s)
			}
		}
		m.mu.Unlock()
		if v.Work == agentproto.FlowWorkStarted && !still[v.ID] {
			m.stopInside(ctx, v, "The node it ran for was left.")
		}
	}
	m.dropHives(ctx, hives, now.Phase() == agentproto.FlowPaused)
	for _, rec := range recs {
		switch rec.Kind {
		case agentproto.FlowRecordWork:
			if rec.Work.Hive != "" {
				m.mu.Lock()
				m.led[rec.Work.Hive] = id
				m.mu.Unlock()
			}
			if s := rec.Work.Session; s != nil && rec.Work.State == agentproto.FlowWorkStarted {
				m.seat(id, now, rec.Work.Visit, *s)
				if v, ok := before.Visit(rec.Work.Visit); ok && v.Session != nil && v.Session.SessionID != s.SessionID {
					m.release(id, *v.Session)
				}
			}
		case agentproto.FlowRecordPause:
			m.inside(ctx, now, agentproto.FlowRecord{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{Why: agentproto.FlowWhyOuterPaused.Text()}})
		case agentproto.FlowRecordResume:
			m.resumeHives(ctx, now)
			m.inside(ctx, now, agentproto.FlowRecord{Kind: agentproto.FlowRecordResume, Resume: &agentproto.FlowResume{}})
		case agentproto.FlowRecordEnd:
			m.inside(ctx, now, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped, Why: agentproto.FlowWhyOuterEnded.Text()}})
		}
	}
	for _, s := range stop {
		m.stopChat(ctx, s, id)
	}
	if now.Phase() == agentproto.FlowOver && before.Phase() != agentproto.FlowOver {
		for _, s := range m.seated(id) {
			m.release(id, s)
		}
	}
	// A run that is a node of another tells that one when it stands.
	if owner := now.Start().Owner; owner.Kind == agentproto.FlowOwnerNode && owner.ID != "" && !running {
		m.Look(context.WithoutCancel(ctx), owner.ID)
	}
}

// seat notes that a session does a node of a run, on the session too, so
// the app can show it under its run. One on another computer hears it with
// what it is told.
func (m *Module) seat(id string, st *flow.State, visit string, ref agentproto.SessionRef) {
	m.mu.Lock()
	m.seats[ref.SessionID] = seat{id, ref.Device}
	m.mu.Unlock()
	v, ok := st.Visit(visit)
	if !ok || m.host == nil || ref.Device != "" {
		return
	}
	at := agentproto.FlowSeat{Flow: id, Node: v.Node}
	if owner := m.ownerOf(st.Start().Owner); owner.Kind == agentproto.FlowOwnerSchedule {
		at.Schedule = owner.ID
	}
	if sess, _, found := m.host.FindSession(ref.SessionID); found && sess.Schedulers.Flow != nil && *sess.Schedulers.Flow == at {
		return
	}
	_, _ = m.host.UpdateSession(ref.SessionID, func(s *agentproto.Session) { s.Schedulers.Flow = &at })
}

// seated are the sessions that did something for a run.
func (m *Module) seated(id string) []agentproto.SessionRef {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agentproto.SessionRef
	for session, at := range m.seats {
		if at.flow == id {
			out = append(out, agentproto.SessionRef{Device: at.device, SessionID: session})
		}
	}
	return out
}

// release tells a session on another computer that its run needs it no more, so
// that it can be put away there.
func (m *Module) release(id string, ref agentproto.SessionRef) {
	if ref.Device != "" && m.link != nil {
		m.link.News(ref.Device, agentproto.FlowNews{SessionID: ref.SessionID, Flow: id, Over: true})
	}
}

// inside passes a pause, a resume, or an end on to the runs that are nodes
// of a run.
func (m *Module) inside(ctx context.Context, st *flow.State, rec agentproto.FlowRecord) {
	for _, v := range st.Visits() {
		if len(v.Flows) == 0 || v.Work != agentproto.FlowWorkStarted {
			continue
		}
		for _, child := range v.Flows {
			m.follow(ctx, child, rec)
		}
	}
}

// stopInside ends the runs a visit started.
func (m *Module) stopInside(ctx context.Context, v agentproto.FlowVisit, why string) {
	for _, child := range v.Flows {
		m.follow(ctx, child, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped, Why: why}})
	}
}

// follow has a run inside a node do what the run around it did, where that
// still fits.
func (m *Module) follow(ctx context.Context, id string, rec agentproto.FlowRecord) {
	_, wrote, _ := m.write(ctx, id, "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		switch {
		case cur.Phase() == agentproto.FlowOver,
			rec.Kind == agentproto.FlowRecordPause && cur.Phase() != agentproto.FlowRunning,
			rec.Kind == agentproto.FlowRecordResume && cur.Phase() != agentproto.FlowPaused:
			return nil, nil
		}
		return []agentproto.FlowRecord{rec}, nil
	})
	if wrote && rec.Kind == agentproto.FlowRecordResume {
		m.Look(context.WithoutCancel(ctx), id)
	}
}

// arm sets the run's timer to the next time something of it is due, after a look
// that began at began.
func (m *Module) arm(st *flow.State, r *run, began time.Time) {
	now := m.now()
	var due time.Time
	sooner := func(t time.Time) {
		if due.IsZero() || t.Before(due) {
			due = t
		}
	}
	// What was due when the look began and is still there waits for something
	// else by now, such as a wake on its way, and that has the run looked at.
	at := func(t time.Time) {
		if !t.After(began) {
			t = now.Add(lookAgain)
		}
		sooner(t)
	}
	for _, v := range st.Active() {
		if w := v.Wait; w != nil && w.UntilMs > 0 {
			at(time.UnixMilli(w.UntilMs))
		}
		if wait, on := m.watches(st, r, v); on {
			sooner(now.Add(wait))
		}
		node, _ := st.Graph().Node(v.Node)
		for _, f := range v.Facts {
			if !f.Pending {
				continue
			}
			c, ok := flow.ConditionAt(node, f.Cond)
			if !ok {
				continue
			}
			switch c.Kind {
			case agentproto.FlowFactTime:
				at(dueAt(c, v))
			case agentproto.FlowFactCommand:
			default:
				sooner(now.Add(lookAgain))
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.due = due
	if due.IsZero() {
		return
	}
	id, base := st.ID(), m.ctx
	r.timer = time.AfterFunc(max(due.Sub(now), 0), func() { m.Look(base, id) })
}

func (m *Module) disarm(r *run) {
	m.mu.Lock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.due = time.Time{}
	m.mu.Unlock()
}

// dueAt is when a condition on time comes true for a visit.
func dueAt(c agentproto.FlowCondition, v agentproto.FlowVisit) time.Time {
	if c.AtMs > 0 {
		return time.UnixMilli(c.AtMs)
	}
	return time.UnixMilli(v.EnteredMs + c.AfterMs)
}
