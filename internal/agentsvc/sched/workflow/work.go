//go:build !ios && !android

package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
)

// work starts the work of a visit: a session for a node an agent does or
// judges, runs of their own for a Workflow as a node and for an Each.
func (m *Module) work(ctx context.Context, st *flow.State, r *run, t flow.Todo) bool {
	v, ok := st.Visit(t.Visit)
	if !ok {
		return false
	}
	switch t.Node.Kind {
	case agentproto.FlowNodeAgent, agentproto.FlowNodeReview:
		return m.startChat(ctx, st, r, t.Node, v)
	case agentproto.FlowNodeFlow, agentproto.FlowNodeEach:
		return m.startInside(ctx, st, t.Node, v)
	case agentproto.FlowNodeScript:
		return m.startScript(ctx, st, t.Node, v)
	}
	return false
}

// startChat gives a visit its session and wakes it. Going back reaches the
// session that did the node before; a fresh one comes when the rules ask
// for another head, when the user starts over, and when that session is gone
// (docs/specs/workflows.md 5).
func (m *Module) startChat(ctx context.Context, st *flow.State, r *run, node agentproto.FlowNode, v agentproto.FlowVisit) bool {
	who := agentOf(st, node, v.Head)
	before := m.before(st, node, v)
	at := ""
	if before != nil {
		at = before.Device
	} else if on, err := m.computerOf(who); err == nil {
		at = on
	}
	if changed, away := m.tendAway(ctx, st, r, node, v, at, false); away {
		return changed
	}
	var recs []agentproto.FlowRecord
	own := m.ownCopy(st, node)
	if node.Kind == agentproto.FlowNodeAgent && v.Before == "" {
		if v.How == agentproto.FlowStartOver && !own {
			kept, err := m.startOver(ctx, st, node, v)
			if err != nil {
				return m.step(ctx, st, waitRec(v.ID, agentproto.FlowWaitStuck, agentproto.FlowWhyNoOver.Text(err.Error()), 0))
			}
			if kept != "" {
				recs = append(recs, agentproto.FlowRecord{Kind: agentproto.FlowRecordSnapshot, Snapshot: &agentproto.FlowSnapshot{Visit: v.ID, Ref: kept, Kept: true}})
			}
		}
		if ref := m.snapshot(ctx, st, v.ID+"-before"); ref != "" {
			recs = append(recs, agentproto.FlowRecord{Kind: agentproto.FlowRecordSnapshot, Snapshot: &agentproto.FlowSnapshot{Visit: v.ID, Ref: ref}})
		}
	}
	if own {
		c, err := m.copyFor(ctx, st, node, v)
		if err != nil {
			return m.step(ctx, st, append(recs, waitRec(v.ID, agentproto.FlowWaitStuck, agentproto.FlowWhyNoCopy.Text(err.Error()), 0))...)
		}
		v.Copy = &c
		recs = append(recs, copyRec(c))
	}
	if at := worksIn(st, v); before != nil && at.Path != "" {
		if err := m.chats.Place(ctx, before.SessionID, at.Path, at.Branch); err != nil {
			return m.step(ctx, st, append(recs, waitRec(v.ID, agentproto.FlowWaitStuck, agentproto.FlowWhyNoPlace.Text(err.Error()), 0))...)
		}
	}
	if before == nil {
		// Making a folder takes a while, and the user may have called the visit
		// off meanwhile: no session is started for nothing.
		if cur, err := m.flows.State(st.ID()); err != nil || !stands(st, cur, v.ID) {
			return err == nil
		}
		c, err := m.newChat(ctx, st, node, v, who)
		if err != nil {
			return m.step(ctx, st, append(recs, noChat(v.ID, agentproto.FlowWhyNoSession, err))...)
		}
		before = &c
	}
	recs = append(recs, before.starts(v.ID, v.Head))
	if !m.stepVisit(ctx, st, v.ID, recs...) {
		return true
	}
	m.setOut(ctx, st, r, v.ID, before.SessionRef, node, fmt.Sprintf("Your node of the Workflow run is ready: %s.", node.Name))
	return true
}

// before is the session a visit goes on in: the one that did the node before,
// or the one of the node it names, unless a fresh one is wanted, it is gone, or
// the node was given to another computer meanwhile.
func (m *Module) before(st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) *chat {
	if v.Fresh {
		return nil
	}
	same, own := node.ID, true
	if node.Who != nil && node.Who.Same != "" {
		same, own = node.Who.Same, false
	}
	ref := st.Session(same)
	if ref == nil || !m.chatThere(*ref) {
		return nil
	}
	if own && node.Who != nil && !m.stillGiven(st, node, *ref) {
		return nil
	}
	return &chat{SessionRef: *ref, agent: m.agentOfChat(st, *ref)}
}

// stillGiven reports whether a node is given to the agent and the computer that
// a session was started for, or to another one it names: Kong may have changed
// to that by itself.
func (m *Module) stillGiven(st *flow.State, node agentproto.FlowNode, ref agentproto.SessionRef) bool {
	was := ""
	for _, v := range st.Visits() {
		if sameChat(v.Session, ref.SessionID) {
			was = v.Agent // as it began; the user may have changed it in the chat since
			break
		}
	}
	for head := 0; head <= len(node.Who.Others); head++ {
		pick := node.Who.FlowAgent
		if head > 0 {
			pick = node.Who.Others[head-1]
		}
		if pick.Agent != "" && was != "" && pick.Agent != was {
			continue
		}
		if at, err := m.computerOf(agentOf(st, node, head)); err == nil && at == ref.Device {
			return true
		}
	}
	return false
}

// starts records that a session does a visit.
func (c chat) starts(visit string, head int) agentproto.FlowRecord {
	ref := c.SessionRef
	return workRec(agentproto.FlowWork{Visit: visit, State: agentproto.FlowWorkStarted, Session: &ref, Agent: c.agent, Head: head})
}

// startOver puts the run's folder back to how it was when a node first
// began, and keeps what that drops as a snapshot. Nothing is deleted.
func (m *Module) startOver(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) (kept string, err error) {
	first, ok := st.First(node.ID)
	start := st.Start()
	if !ok || first.Before == "" || m.folders == nil || !start.Worktree {
		return "", nil // nothing was kept of how it began: it goes on from what is there
	}
	if err = m.there(ctx, st); err != nil {
		return "", err
	}
	if kept, err = m.folders.Snapshot(ctx, start.Folder, keptName(st, v.ID+"-kept")); err != nil {
		return "", err
	}
	return kept, m.folders.Restore(ctx, start.Folder, first.Before)
}

// engineOf is the agent a session runs on.
func engineOf(sess agentproto.Session) string {
	return agentproto.EngineForProfile(sess.EffectiveUserSelection())
}

// agentOfChat is the agent a session of a run runs on, "" when Kong does not
// know. Of one on another computer that is what the run was told of it.
func (m *Module) agentOfChat(st *flow.State, ref agentproto.SessionRef) string {
	if ref.Device != "" {
		visits := st.Visits()
		for i := len(visits) - 1; i >= 0; i-- {
			if sameChat(visits[i].Session, ref.SessionID) {
				return visits[i].Agent
			}
		}
		return ""
	}
	if m.host == nil {
		return ""
	}
	sess, _, ok := m.host.FindSession(ref.SessionID)
	if !ok {
		return ""
	}
	return engineOf(sess)
}

// agentOf is the agent a node runs on: the node's own, else the run's, else
// the project's last choice. head picks among the others the node allows,
// 0 for its first.
func agentOf(st *flow.State, node agentproto.FlowNode, head int) agentproto.FlowAgent {
	who := st.Start().Who
	if node.Who == nil {
		return who
	}
	pick := node.Who.FlowAgent
	if head > 0 && head <= len(node.Who.Others) {
		pick = node.Who.Others[head-1]
	}
	if pick.Agent != "" {
		who.Agent, who.Model, who.Effort, who.ServiceTier = pick.Agent, pick.Model, pick.Effort, pick.ServiceTier
	} else {
		if pick.Model != "" {
			who.Model = pick.Model
		}
		if pick.Effort != "" {
			who.Effort = pick.Effort
		}
		if pick.ServiceTier != "" {
			who.ServiceTier = pick.ServiceTier
		}
	}
	if pick.Computer != "" {
		who.Computer = pick.Computer
	}
	return who
}

// newChat starts the session of a node, on the computer of its agent. A judge
// works in the run's permission mode like any other, so that it does not stop
// for approvals, and is told to change nothing (docs/specs/workflows.md 10).
func (m *Module) newChat(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit, who agentproto.FlowAgent) (chat, error) {
	if m.chats == nil {
		return chat{}, fmt.Errorf("this Kong starts no sessions for nodes")
	}
	at, err := m.computerOf(who)
	if err != nil {
		return chat{}, err
	}
	if _, away := m.away(at); away {
		return chat{}, awayError{m.link.Name(at)}
	}
	start := st.Start()
	c := NodeChat{
		FlowID: st.ID(), Node: node, Title: start.Name + " · " + node.Name, Mode: start.Mode, Who: who, At: at,
	}
	if start.Project != nil {
		c.ProjectID = start.Project.ID
	}
	folder := worksIn(st, v)
	c.Folder, c.Branch = folder.Path, folder.Branch
	owner := m.ownerOf(start.Owner)
	if ref, ok := owner.ForTask(); ok {
		c.Issue = &ref
	}
	switch owner.Kind {
	case agentproto.FlowOwnerChat:
		c.Under = agentproto.SessionRef{Device: owner.Device, SessionID: owner.ID}
	case agentproto.FlowOwnerBot:
		c.Bot, c.BotHost = owner.ID, owner.Device
	case agentproto.FlowOwnerSchedule:
		c.Schedule = owner.ID
	}
	sess, err := m.chats.Start(ctx, c)
	return chat{SessionRef: agentproto.SessionRef{Device: at, SessionID: sess.ID}, agent: engineOf(sess)}, err
}

// ownerOf is what a run belongs to in the end: the owner of the run around it,
// for a run inside a node.
func (m *Module) ownerOf(o agentproto.FlowOwner) agentproto.FlowOwner {
	for o.Kind == agentproto.FlowOwnerNode {
		outer, err := m.flows.State(o.ID)
		if err != nil {
			break
		}
		o = outer.Start().Owner
	}
	return o
}

// wake starts a turn of a node's session. The turn gets the node's brief
// when it starts (BeforeTurnStart); body says in a line why it is woken.
func (m *Module) wake(ctx context.Context, st *flow.State, r *run, visit string, ref agentproto.SessionRef, node agentproto.FlowNode, body string) {
	if m.host == nil {
		return
	}
	m.mu.Lock()
	if r.woken[ref.SessionID] {
		m.mu.Unlock()
		return
	}
	r.woken[ref.SessionID] = true
	m.seats[ref.SessionID] = seat{st.ID(), ref.Device}
	m.mu.Unlock()
	prompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceFlowWake,
		Status: agentproto.SubagentStatusCompleted,
		Title:  st.Start().Name,
		Detail: node.Name,
		Ref:    st.ID(),
		Body:   strings.ReplaceAll(body, "</kong_system_event>", ""),
	})
	err := m.wakeChat(ctx, ref, st.ID(), node.ID, prompt)
	if err == nil {
		return
	}
	m.mu.Lock()
	r.woken[ref.SessionID] = false
	m.mu.Unlock()
	m.noTurn(ctx, st.ID(), visit, err.Error())
}

// noTurn has a visit wait a moment because its session could not start a turn.
func (m *Module) noTurn(ctx context.Context, id, visit, why string) {
	text := agentproto.FlowWhyNoTurn.Text(why)
	_, _, _ = m.write(ctx, id, "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		cv, ok := cur.Visit(visit)
		if !ok || cv.LeftMs != 0 || cv.Work != agentproto.FlowWorkStarted {
			return nil, nil
		}
		now := m.now()
		if w := cv.Wait; w != nil && w.For == agentproto.FlowWaitAway && w.Text == text && w.UntilMs > now.UnixMilli() {
			return nil, nil // it is known already
		}
		return []agentproto.FlowRecord{waitRec(visit, agentproto.FlowWaitAway, text, now.Add(wakeAgain).UnixMilli())}, nil
	})
}

// rested looks at how the turn of a node's session ended. A session that
// ends its turn without saying that its node is finished is not trusted to
// have finished: it is asked to go on. After two such turns in a row that
// changed nothing, Kong changes to a fresh session once, and then asks the
// user (docs/specs/workflows.md 9, 6.2).
// st is the run as it stood when the turn ended.
func (m *Module) rested(ctx context.Context, st *flow.State, sessionID string, outcome agentsvc.TurnOutcome) {
	id := st.ID()
	if st.Phase() != agentproto.FlowRunning {
		return
	}
	v, ok := seatVisit(st, sessionID)
	if !ok {
		m.restedStep(ctx, st, sessionID, outcome)
		return
	}
	if v.Work != agentproto.FlowWorkStarted || v.Wait != nil && v.Wait.For == agentproto.FlowWaitStuck {
		return // it said so, or the user has the node now
	}
	node, _ := st.Graph().Node(v.Node)
	if _, leads := m.hiveOf(v); leads || wantsHive(node) && v.Hive == "" {
		return // how its hive stands counts, not how one turn ended
	}
	r := m.runOf(id)
	status := strings.ToLower(strings.TrimSpace(outcome.Status))
	switch {
	case notStarted(outcome):
		m.noTurn(ctx, id, v.ID, orText(strings.TrimSpace(outcome.ErrorText), "the turn did not start"))
		return
	case outcome.ProjectAway():
		m.stepVisit(ctx, st, v.ID, waitRec(v.ID, agentproto.FlowWaitAway, agentproto.FlowWhyAway.Text(), m.now().Add(wakeAgain).UnixMilli()))
		return
	case outcome.IsRateLimited:
		m.stepVisit(ctx, st, v.ID, waitRec(v.ID, agentproto.FlowWaitLimit, orText(outcome.ErrorText, agentproto.FlowWhyLimit.Text()), 0))
		return
	case status == "interrupted":
		m.stepVisit(ctx, st, v.ID, waitRec(v.ID, agentproto.FlowWaitStuck, agentproto.FlowWhyStopped.Text(), 0))
		return
	}
	nudges := v.Nudges + 1
	if len(outcome.TouchedFiles) > 0 {
		nudges = 0 // it got somewhere
	}
	if nudges < 2 {
		why := "You ended your turn without saying that this node is finished."
		if status == "failed" && outcome.ErrorText != "" {
			why = "Your turn ended with an error: " + cut(outcome.ErrorText, 300)
		}
		if m.stepVisit(ctx, st, v.ID, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkStarted, Session: v.Session, Nudges: nudges, Head: v.Head})) {
			m.wake(ctx, st, r, v.ID, *v.Session, node, why+" "+sayHow(node))
		}
		return
	}
	if v.Head == 0 {
		head, ok := m.nextHead(st, node, 0)
		if node.Who == nil || len(node.Who.Others) == 0 {
			head, ok = 1, true // the same agent, with a fresh mind
		}
		if ok {
			m.changeHead(ctx, st, r, node, v, head, "The session before ended two turns without finishing it and without changing anything.")
			return
		}
	}
	m.stepVisit(ctx, st, v.ID, waitRec(v.ID, agentproto.FlowWaitStuck, agentproto.FlowWhyUnfinished.Text(orText(cut(orText(outcome.AssistantItemText, outcome.AssistantText), 400), "nothing")), 0))
}

// changeHead has a fresh session take a visit over, on another agent when
// the node allows one (docs/specs/workflows.md 6.2, 8.4). head is its place
// among those the node names.
func (m *Module) changeHead(ctx context.Context, st *flow.State, r *run, node agentproto.FlowNode, v agentproto.FlowVisit, head int, why string) {
	c, err := m.newChat(ctx, st, node, v, agentOf(st, node, head))
	if err != nil {
		m.stepVisit(ctx, st, v.ID, noChat(v.ID, agentproto.FlowWhyNoOther, err))
		return
	}
	if !m.stepVisit(ctx, st, v.ID, c.starts(v.ID, head)) {
		return
	}
	if old := v.Session; old != nil && old.Device != "" && m.mayRun(r, *old) {
		// Its computer may come back in the middle of the turn.
		m.stopChat(ctx, *old, st.ID())
	}
	m.setOut(ctx, st, r, v.ID, c.SessionRef, node, fmt.Sprintf("Your node of the Workflow run is ready: %s. %s", node.Name, why))
}

// whichTool tells a session that has not found the flow tool where it is:
// agents have looked for it among the methods of kong_api, which end no node.
const whichTool = ` That is the tool named flow, a tool of its own: no method of kong_api does it.`

// sayHow tells a session how it says that its node is over.
func sayHow(node agentproto.FlowNode) string {
	if node.Kind == agentproto.FlowNodeReview {
		return `When you have judged it, call the flow tool with action "verdict".` + whichTool + ` If you wait for the user, they write to you here.`
	}
	return `When it is finished, call the flow tool with action "done" and a few lines for the next node. When it cannot be done this way, call it with action "stuck" and the reason.` + whichTool + ` If you wait for the user, they write to you here.`
}

// tend looks after work that is under way: it wakes a session that should
// be working and is not (after a restart, after a pause, after its computer
// came back), gives a visit whose session is gone a new one, and goes on
// with the runs inside a node. It reports whether the run changed.
func (m *Module) tend(ctx context.Context, st *flow.State, r *run) bool {
	now := m.now().UnixMilli()
	for _, v := range st.Active() {
		if v.Work != agentproto.FlowWorkStarted {
			continue
		}
		node, _ := st.Graph().Node(v.Node)
		if node.Kind == agentproto.FlowNodeFlow || node.Kind == agentproto.FlowNodeEach {
			if m.tendInside(ctx, st, node, v) {
				return true
			}
			continue
		}
		if node.Kind == agentproto.FlowNodeScript {
			// Its script runs beside the engine: after a restart, a pause, or
			// a change to the run it is taken up where it stood.
			if m.runScript(ctx, st, r, node, v) {
				return true
			}
			continue
		}
		if v.Session == nil || m.host == nil {
			continue
		}
		ref := *v.Session
		if !m.chatThere(ref) {
			// Its session was deleted or put away: another one takes over.
			m.dropHives(ctx, []agentproto.FlowVisit{v}, false)
			c, err := m.newChat(ctx, st, node, v, agentOf(st, node, v.Head))
			if err != nil {
				if v.Wait != nil {
					continue
				}
				return m.step(ctx, st, noChat(v.ID, agentproto.FlowWhyGone, err))
			}
			if m.stepVisit(ctx, st, v.ID, c.starts(v.ID, v.Head)) {
				m.setOut(ctx, st, r, v.ID, c.SessionRef, node, fmt.Sprintf("Your node of the Workflow run is ready: %s. The session that did it before is gone.", node.Name))
			}
			return true
		}
		if changed, mine := m.tendHive(ctx, st, node, v); mine {
			if changed {
				return true
			}
			continue
		}
		if changed, away := m.tendAway(ctx, st, r, node, v, ref.Device, true); away {
			if changed {
				return true
			}
			continue
		}
		m.mu.Lock()
		busy := r.inTurn[ref.SessionID] || r.woken[ref.SessionID]
		m.mu.Unlock()
		if busy || m.working(r, ref) {
			if w := v.Wait; ref.Device != "" && w != nil && w.For == agentproto.FlowWaitAway && w.UntilMs == 0 {
				// Its computer is back, and it worked on.
				return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkStarted, Nudges: v.Nudges, Head: v.Head}))
			}
			continue
		}
		if w := v.Wait; w != nil {
			if w.For == agentproto.FlowWaitLimit {
				// Another agent takes over when the node allows one, as soon as
				// its computer can be reached. That is no round.
				if head, ok := m.nextHead(st, node, v.Head); ok {
					m.changeHead(ctx, st, r, node, v, head, "The agent before reached its usage limit.")
					return true
				}
			}
			back := w.For == agentproto.FlowWaitAway // or it would have been left above
			if (w.For != agentproto.FlowWaitAway && w.For != agentproto.FlowWaitLimit) || w.UntilMs > now || w.UntilMs == 0 && !back {
				continue
			}
		}
		if v.Hive == "" && wantsHive(node) {
			// Kong stopped before its hive was open, or the user wrote to a
			// session whose hive could not be opened.
			if m.openHive(ctx, st.ID(), v.ID, ref, node) {
				return true
			}
			continue
		}
		m.wake(ctx, st, r, v.ID, ref, node, "Go on with your node of the Workflow run. "+sayHow(node))
	}
	return false
}

// startInside starts the runs of a node that is a Workflow itself, or the
// first runs of an Each.
func (m *Module) startInside(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) bool {
	items, err := insideItems(node, v)
	if err != nil {
		return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkFailed, Text: err.Error()}))
	}
	if len(items) == 0 {
		return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkDone, Text: agentproto.FlowWhyListEmpty.Text()}))
	}
	n := 1
	if node.Kind == agentproto.FlowNodeEach && node.Abreast {
		n = len(items)
	}
	var ids []string
	for i := 0; i < n; i++ {
		id, err := m.beginInside(ctx, st, node, v, items[i], i)
		if err != nil {
			return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkFailed, Text: err.Error()}))
		}
		ids = append(ids, id)
	}
	return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkStarted, Flows: ids}))
}

// insideItems are what a node runs for: one empty entry for a Workflow as a
// node, and the entries of its list for an Each.
func insideItems(node agentproto.FlowNode, v agentproto.FlowVisit) ([]string, error) {
	if node.Kind == agentproto.FlowNodeFlow {
		return []string{""}, nil
	}
	for _, f := range v.Facts {
		if f.Cond != agentproto.FlowCondRule {
			continue
		}
		var items []string
		if err := json.Unmarshal([]byte(f.Value), &items); err != nil {
			return nil, fmt.Errorf("the rule of %s gave no list: %s", orText(node.Name, "the node"), cut(f.Value, 120))
		}
		return items, nil
	}
	return nil, fmt.Errorf("%s has no rule that gives its list", orText(node.Name, "the node"))
}

// beginInside starts one run inside a node: in the same folder, with the
// same permission mode and agent, owned by the visit. Started again for the
// same entry, it is the same run.
func (m *Module) beginInside(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit, item string, n int) (string, error) {
	start := st.Start()
	in := agentproto.FlowBegin{
		Change: fmt.Sprintf("%s/%s/%d", st.ID(), v.ID, n),
		Owner:  agentproto.FlowOwner{Kind: agentproto.FlowOwnerNode, ID: st.ID(), Title: start.Name, Visit: v.ID, Item: item},
		Wanted: start.Wanted, Mode: start.Mode, Who: start.Who,
	}
	if item != "" {
		in.Wanted = strings.TrimSpace(start.Wanted + "\n\nThis run is for: " + item)
	}
	if node.Kind == agentproto.FlowNodeFlow {
		in.Template, in.Name = node.Template, node.Name
		if node.Body != nil {
			// It came along from the computer that keeps it.
			body := node.Body.Clone()
			in.Drawing, in.TemplateHome = &body, start.TemplateHome
		}
	} else {
		if node.Body == nil {
			return "", fmt.Errorf("%s has no nodes inside", orText(node.Name, "the node"))
		}
		body := node.Body.Clone()
		in.Drawing, in.Name = &body, strings.TrimSpace(node.Name+" · "+item)
	}
	f, err := m.begin(ctx, kong, nil, in, st)
	return f.ID, err
}

// tendInside goes on with the runs of a node: when they are all over the
// node is done, or did not hold when one of them did not reach an end; an
// Each that does its entries one after another starts the next.
func (m *Module) tendInside(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) bool {
	var failed []string
	for _, id := range v.Flows {
		child, err := m.flows.Flow(id)
		if err != nil {
			failed = append(failed, "A run inside it is gone.")
			continue
		}
		if child.State != agentproto.FlowOver {
			return false // one still runs, waits, or is paused
		}
		if child.EndedHow != agentproto.FlowEnded {
			failed = append(failed, fmt.Sprintf("%s did not reach its end.", child.Name))
		}
	}
	if len(failed) > 0 {
		return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkFailed, Text: strings.Join(failed, " ")}))
	}
	items, err := insideItems(node, v)
	if err == nil && len(v.Flows) < len(items) {
		id, err := m.beginInside(ctx, st, node, v, items[len(v.Flows)], len(v.Flows))
		if err != nil {
			return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkFailed, Text: err.Error()}))
		}
		return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkStarted, Flows: append(slices.Clone(v.Flows), id)}))
	}
	return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkDone, Text: agentproto.FlowWhyAllDone.Text(strconv.Itoa(len(v.Flows)), strconv.Itoa(len(v.Flows)))}))
}

// cut shortens a text to at most n bytes at a rune's edge.
func cut(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}
