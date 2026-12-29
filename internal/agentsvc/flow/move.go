//go:build !ios && !android

package flow

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// Leave gives the records of a leave todo: the move, and the visits it
// enters. The caller numbers them and stores them as one change.
func (s *State) Leave(t Todo) ([]agentproto.FlowRecord, error) {
	v := s.byID[t.Visit]
	if t.Kind != TodoLeave || v == nil || !v.active() {
		return nil, refuse("the visit %q is not under way", t.Visit)
	}
	node, _ := s.graph.Node(v.node)
	if node.Kind == agentproto.FlowNodeEnd {
		return []agentproto.FlowRecord{
			moveRec(agentproto.FlowMove{Visit: v.id}),
			{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowEnded, Node: node.ID, Name: node.Name}},
		}, nil
	}
	if agentproto.FlowExitFails(t.Exit) {
		return s.goBack(v, node, t), nil
	}
	move := agentproto.FlowMove{Visit: v.id, Exit: t.Exit, Findings: t.Findings, Skipped: t.Skipped, Why: t.Why, With: t.With}
	return s.forward(v, node, move, t.Exit, s.along(v, node, t.Findings)), nil
}

// handed is what a node gives the next one beside its own words: what the user
// said at a node that asks, and what still stands open.
type handed struct {
	say  string
	open []agentproto.FlowFinding
}

// along is what a visit hands on when it is left on the way forward. A node
// that does no work of its own hands on what it was given that way.
func (s *State) along(v *visit, node agentproto.FlowNode, open []agentproto.FlowFinding) handed {
	came := !v.back && !v.hand
	switch {
	case node.Kind == agentproto.FlowNodeAsk && v.answer != nil:
		out := handed{say: v.answer.Text, open: open}
		if out.say == "" && came {
			out.say = v.say
		}
		return out
	case hasWork(node) || node.Kind == agentproto.FlowNodeJoin || !came:
		return handed{}
	}
	return handed{say: v.say, open: blocking(v.given)}
}

// forward takes every wire of an exit, side by side, and hands on what goes
// along.
func (s *State) forward(v *visit, node agentproto.FlowNode, move agentproto.FlowMove, exit string, with handed) []agentproto.FlowRecord {
	ways := s.graph.Out(node.ID, exit)
	gone := append(append([]string{move.Visit}, move.With...), move.Off...)
	var enters []agentproto.FlowRecord
	for _, w := range ways {
		e := agentproto.FlowEnter{Visit: s.nextVisit(len(enters)), Node: w.To, Round: s.roundAt(w.To, move.Off...), From: v.id, Wire: w.ID}
		if to, _ := s.graph.Node(w.To); to.Kind != agentproto.FlowNodeJoin {
			// Where ways meet, a finding says that one of them does not hold.
			e.Say, e.Findings = with.say, slices.Clone(with.open)
		}
		if s.graph.Back(w.ID) {
			// A way that leads round by itself, such as "not yet" of a
			// Branch: what ran behind the node is called off, as on any
			// way back, and the node is told which way led here.
			e.Back = true
			round := agentproto.FlowFinding{Key: "way:" + w.ID, Node: node.ID, Text: wayText(node, w)}
			e.Findings = append(e.Findings, round)
			if !move.Back {
				move.Findings = append(slices.Clone(move.Findings), round)
				move.Back, move.Target = true, w.To
				move.Off = append(move.Off, s.behindOf(w.To, gone)...)
				gone = append(gone, move.Off...)
				move.Past = s.past(w.To)
			}
			e.Round = s.roundAt(w.To, move.Off...)
		}
		enters = append(enters, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnter, Enter: &e})
	}
	out := append([]agentproto.FlowRecord{moveRec(move)}, enters...)
	if len(ways) == 0 && !s.othersActive(gone) {
		// "Holds" without a wire ends the flow there.
		out = append(out, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowEnded, Node: node.ID}})
	}
	return out
}

// roundAt is the round a new visit of a node is. A way that comes into a
// Join where another waits shares its round: they leave together.
// off are the visits the same change calls off: they count no more.
func (s *State) roundAt(node string, off ...string) int {
	if n, _ := s.graph.Node(node); n.Kind == agentproto.FlowNodeJoin {
		for _, u := range s.actives() {
			if u.node == node && !slices.Contains(off, u.id) {
				return u.round
			}
		}
	}
	round := 1
	for _, v := range s.visits {
		if v.node == node && v.counts() && v.how != agentproto.FlowAgain && !slices.Contains(off, v.id) {
			round++
		}
	}
	return round
}

// wayText says in words which way led round to an earlier node.
func wayText(node agentproto.FlowNode, w agentproto.FlowWire) string {
	if w.Why != "" {
		return w.Why
	}
	for _, e := range node.Exits {
		if e.ID == w.Exit && e.Name != "" {
			return orText(node.Name, "The node") + ": " + e.Name
		}
	}
	return orText(node.Name, "The node") + " leads here again."
}

// othersActive reports whether a visit is under way besides those named.
func (s *State) othersActive(but []string) bool {
	for _, u := range s.actives() {
		if !slices.Contains(but, u.id) {
			return true
		}
	}
	return false
}

// goBack leaves a visit that did not hold: along the way back drawn for the
// reason, or the default of an exit without a wire.
func (s *State) goBack(v *visit, node agentproto.FlowNode, t Todo) []agentproto.FlowRecord {
	move := agentproto.FlowMove{Visit: v.id, Exit: t.Exit, Findings: t.Findings, With: t.With, Sign: Sign(t.Findings)}
	target, wire := "", ""
	if ways := s.graph.Out(node.ID, t.Exit); len(ways) > 0 {
		w := pickWay(ways, t.Reason)
		if !s.graph.Back(w.ID) {
			// Drawn to a node that comes later: nothing is done again, and
			// what was found goes on to whoever is to look at it.
			move.Sign = ""
			e := agentproto.FlowEnter{Visit: s.nextVisit(0), Node: w.To, Round: s.roundAt(w.To), From: v.id, Wire: w.ID, Findings: t.Findings}
			return []agentproto.FlowRecord{moveRec(move), {Kind: agentproto.FlowRecordEnter, Enter: &e}}
		}
		target, wire = w.To, w.ID
	} else {
		if join := s.graph.JoinAhead(node.ID); join != "" && t.Exit == agentproto.FlowExitNo {
			// A judge that stands beside others sends its findings on to
			// the Join, which leaves with all of them.
			move.Sign = ""
			e := agentproto.FlowEnter{Visit: s.nextVisit(0), Node: join, Round: s.roundAt(join), From: v.id, Findings: t.Findings}
			for _, w := range s.graph.Out(node.ID, agentproto.FlowExitOK) {
				if w.To == join {
					e.Wire = w.ID
				}
			}
			return []agentproto.FlowRecord{moveRec(move), {Kind: agentproto.FlowRecordEnter, Enter: &e}}
		}
		if t.Exit == agentproto.FlowExitStuck {
			if plan := s.graph.Plan(); plan != node.ID {
				target = plan
			}
		}
		if target == "" {
			target = s.workerBefore(v)
		}
	}

	// Progress instead of a limit (6.2): the same open findings as before
	// change one thing at a time.
	idle := 0
	if s.signs[move.Sign] {
		idle = s.idle + 1
	}
	fresh := false
	switch {
	case target == "":
		move.Try = agentproto.FlowTryUser
	case idle == 2:
		move.Try, fresh = agentproto.FlowTryHead, true
	case idle == 3:
		if plan := s.graph.Plan(); plan != "" && plan != target {
			move.Try, target, wire = agentproto.FlowTryWay, plan, ""
		} else {
			move.Try = agentproto.FlowTryUser
		}
	case idle > 3:
		move.Try = agentproto.FlowTryUser
	}
	if move.Try == agentproto.FlowTryUser {
		// The flow stops at "Waiting for you".
		return []agentproto.FlowRecord{moveRec(move)}
	}
	move.Back, move.Target = true, target
	move.Off = s.behindOf(target, append([]string{v.id}, t.With...))
	move.Past = s.past(target)
	e := agentproto.FlowEnter{Visit: s.nextVisit(0), Node: target, Round: s.roundAt(target, move.Off...), From: v.id, Wire: wire, Back: true, Findings: t.Findings, Fresh: fresh}
	return []agentproto.FlowRecord{moveRec(move), {Kind: agentproto.FlowRecordEnter, Enter: &e}}
}

// pickWay picks among several ways back the one for a reason, else the
// default.
func pickWay(ways []agentproto.FlowWire, reason string) agentproto.FlowWire {
	reason = strings.TrimSpace(reason)
	if reason != "" {
		for _, w := range ways {
			if w.ID == reason || strings.EqualFold(strings.TrimSpace(w.Why), reason) {
				return w
			}
		}
	}
	for _, w := range ways {
		if w.Default {
			return w
		}
	}
	for _, w := range ways {
		if strings.TrimSpace(w.Why) == "" {
			return w
		}
	}
	return ways[0]
}

// workerBefore is the Agent node nearest before a visit on the way it came,
// else on the way the drawing shows.
func (s *State) workerBefore(v *visit) string {
	behind := s.graph.Behind(v.node)
	for at, hops := s.byID[v.from], 0; at != nil && hops < len(s.visits); at, hops = s.byID[at.from], hops+1 {
		// After a move back the way it came leads through the judge that
		// sent it; only what lies before the node counts.
		if n, ok := s.graph.Node(at.node); ok && n.Kind == agentproto.FlowNodeAgent && !n.Off && behind[at.node] {
			return at.node
		}
	}
	return s.graph.NearestWorker(v.node)
}

// behindOf are the visits under way that going back to a node calls off:
// those of the node itself and of every node the way forward leads to from
// it. A way that waits at a Join is called off only when it came from there;
// the ways that came from elsewhere go on waiting.
func (s *State) behindOf(target string, but []string) []string {
	return s.calledOff(s.graph.Ahead(target), target, but)
}

// around are the visits under way that sending the flow to a node by hand
// calls off: those behind it as in behindOf, and those on the way that
// leads to it, since the flow now stands at that node. Ways beside it that
// neither lead to it nor from it go on.
func (s *State) around(target string, but []string) []string {
	on := s.graph.Ahead(target)
	for id := range s.graph.Behind(target) {
		on[id] = true
	}
	return s.calledOff(on, target, but)
}

func (s *State) calledOff(ahead map[string]bool, target string, but []string) []string {
	ahead[target] = true
	var out []string
	for _, u := range s.actives() {
		if slices.Contains(but, u.id) {
			continue
		}
		at := u.node
		if n, _ := s.graph.Node(u.node); n.Kind == agentproto.FlowNodeJoin {
			if from := s.byID[u.from]; from != nil {
				at = from.node
			}
		}
		if ahead[at] {
			out = append(out, u.id)
		}
	}
	return out
}

// past are the nodes behind a node that reached others already. Going back
// does not undo them.
func (s *State) past(target string) []string {
	ahead := s.graph.Ahead(target)
	var out []string
	for _, n := range s.drawing.Nodes {
		if !n.Reaches || !ahead[n.ID] && n.ID != target {
			continue
		}
		if v := s.last(n.ID); v != nil && v.left && !agentproto.FlowExitFails(v.exit) && !v.skipped {
			out = append(out, n.ID)
		}
	}
	return out
}

func moveRec(m agentproto.FlowMove) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordMove, Move: &m}
}

// Back sends the flow back to a node it has passed, by hand: at any time,
// while it runs, waits, or is over (docs/specs/workflows.md 6.5). how is
// FlowGoOn or FlowStartOver. from, when set, is the visit that asked and
// that the user answered with "change it": it is left by that answer.
func (s *State) Back(target, how, say, from string) ([]agentproto.FlowRecord, error) {
	node, ok := s.graph.Node(target)
	if !ok {
		return nil, refuse("there is no node %q", target)
	}
	if !canGoBackTo(node) {
		return nil, refuse("a run cannot be sent back to %s", orText(node.Name, "this node"))
	}
	if s.last(target) == nil {
		return nil, refuse("the run has not passed %q yet", node.Name)
	}
	switch how {
	case agentproto.FlowGoOn:
	case agentproto.FlowStartOver:
		if !s.start.Worktree {
			return nil, refuse("starting over needs a folder of the run's own; in the project's folder it can only go on from what is there")
		}
	default:
		return nil, refuse("a run goes back to go on, or to start over")
	}
	say = strings.TrimSpace(say)
	finding := agentproto.FlowFinding{Key: "user:" + Digest(say), Text: orText(say, agentproto.FlowWhyOnceMore.Text()), ByUser: true}
	move := agentproto.FlowMove{Back: true, Target: target, Hand: true, How: how, Findings: []agentproto.FlowFinding{finding}}
	var but []string
	if asked := s.byID[from]; asked != nil && asked.active() {
		move.Visit, move.Exit = asked.id, agentproto.FlowExitNo
		but = []string{asked.id}
	}
	move.Off = s.around(target, but)
	move.Past = s.past(target)
	e := agentproto.FlowEnter{
		Visit: s.nextVisit(0), Node: target, Round: s.roundAt(target, move.Off...), From: move.Visit, Back: true, Hand: true, Say: say,
		How: how, Fresh: how == agentproto.FlowStartOver, Findings: move.Findings,
	}
	return []agentproto.FlowRecord{moveRec(move), {Kind: agentproto.FlowRecordEnter, Enter: &e}}, nil
}

// judged is the last visit of a node when it was left because the node did
// not hold, and nobody counted it as passed since.
func (s *State) judged(node string) (*visit, error) {
	if _, ok := s.graph.Node(node); !ok {
		return nil, refuse("there is no node %q", node)
	}
	v := s.last(node)
	if v == nil || v.active() || !agentproto.FlowExitFails(v.exit) || v.passed {
		return nil, refuse("only a node that did not hold can be run once more or counted as passed")
	}
	// Its judgement can be taken back while the flow still does what that
	// judgement started. Once somebody sent the flow elsewhere on this
	// way, the judgement is history.
	came := map[string]bool{v.id: true}
	on := s.graph.Ahead(node)
	for id := range s.graph.Behind(node) {
		on[id] = true
	}
	on[node] = true
	for _, u := range s.visits {
		if u.enterSeq <= v.leftSeq {
			continue
		}
		if came[u.from] {
			came[u.id] = true
			continue
		}
		if n, _ := s.graph.Node(u.node); n.Kind == agentproto.FlowNodeJoin && u.active() {
			continue // another way came there, and waits for this one
		}
		if u.counts() && on[u.node] {
			return nil, refuse("the run has moved on since %s judged; send it back to a node instead", orText(s.nodeName(node), "this node"))
		}
	}
	return v, nil
}

func (s *State) nodeName(id string) string {
	n, _ := s.graph.Node(id)
	return n.Name
}

// Again runs a node that did not hold once more, and nothing else moves:
// what its "no" had started is called off. It is no new round.
func (s *State) Again(node string) ([]agentproto.FlowRecord, error) {
	v, err := s.judged(node)
	if err != nil {
		return nil, err
	}
	move := agentproto.FlowMove{Target: node, Hand: true, How: agentproto.FlowAgain, Off: ids(s.descendants(v.id))}
	e := agentproto.FlowEnter{Visit: s.nextVisit(0), Node: node, Round: v.round, From: v.from, Wire: v.wire, How: agentproto.FlowAgain, Hand: true, Findings: v.given}
	return []agentproto.FlowRecord{moveRec(move), {Kind: agentproto.FlowRecordEnter, Enter: &e}}, nil
}

// Pass counts a node that did not hold as passed: the user overrules its
// judge. What its "no" had started is called off, and the flow leaves the
// node by "holds".
func (s *State) Pass(node, why string) ([]agentproto.FlowRecord, error) {
	v, err := s.judged(node)
	if err != nil {
		return nil, err
	}
	n, _ := s.graph.Node(node)
	if !slices.Contains(agentproto.FlowExitsOf(n), agentproto.FlowExitOK) {
		return nil, refuse("%s has no way on that says it holds", orText(n.Name, "this node"))
	}
	move := agentproto.FlowMove{Hand: true, Off: ids(s.descendants(v.id))}
	out := []agentproto.FlowRecord{{Kind: agentproto.FlowRecordOverrule, Overrule: &agentproto.FlowOverrule{Visit: v.id, Why: strings.TrimSpace(why)}}}
	return append(out, s.forward(v, n, move, agentproto.FlowExitOK, handed{})...), nil
}

// Skip passes over the node the flow stands at, this once.
func (s *State) Skip(node, why string) ([]agentproto.FlowRecord, error) {
	n, ok := s.graph.Node(node)
	if !ok {
		return nil, refuse("there is no node %q", node)
	}
	if n.Kind == agentproto.FlowNodeStart || n.Kind == agentproto.FlowNodeEnd || n.Kind == agentproto.FlowNodeJoin {
		return nil, refuse("%s cannot be skipped", orText(n.Name, "this node"))
	}
	for _, v := range s.actives() {
		if v.node != node {
			continue
		}
		exit := agentproto.FlowExitOK
		if exits := agentproto.FlowExitsOf(n); !slices.Contains(exits, exit) && len(exits) > 0 {
			exit = exits[0]
		}
		move := agentproto.FlowMove{Visit: v.id, Exit: exit, Skipped: true, Hand: true, Why: orText(strings.TrimSpace(why), agentproto.FlowWhySkipped.Text())}
		return s.forward(v, n, move, exit, s.along(v, n, v.given)), nil
	}
	return nil, refuse("the run does not stand at %s; switch the node off to leave it out", orText(n.Name, "this node"))
}

// Give has another agent, or an agent on another computer, do a node from now
// on. When the run stands at the node, whoever does it now is taken off it, and
// a fresh session goes on from what is there. That is no new round, and the
// user is not asked again whether the node may begin.
func (s *State) Give(node string, to agentproto.FlowAgent, why string) ([]agentproto.FlowRecord, error) {
	n, ok := s.graph.Node(node)
	if !ok {
		return nil, refuse("there is no node %q", node)
	}
	name := orText(n.Name, "this node")
	if n.Kind != agentproto.FlowNodeAgent && n.Kind != agentproto.FlowNodeReview {
		return nil, refuse("no agent does %s, so it cannot be given to one", name)
	}
	if to == (agentproto.FlowAgent{}) {
		return nil, refuse("say which agent or which computer is to do %s", name)
	}
	n = n.Clone()
	who := agentproto.FlowWorker{}
	if n.Who != nil {
		who = *n.Who
	}
	was := who.FlowAgent
	if to.Agent != "" {
		computer := orText(to.Computer, was.Computer)
		who.FlowAgent = to
		who.Computer = computer
	} else {
		who.Model, who.Effort = orText(to.Model, was.Model), orText(to.Effort, was.Effort)
		who.ServiceTier, who.Computer = orText(to.ServiceTier, was.ServiceTier), orText(to.Computer, was.Computer)
	}
	var out []agentproto.FlowRecord
	if who.FlowAgent != was || who.Same != "" {
		who.Same, n.Who = "", &who
		out = append(out, agentproto.FlowRecord{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{
			Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpSet, Node: &n}}, Why: strings.TrimSpace(why),
		}})
	}
	for _, v := range s.actives() {
		if v.node != node || v.work == agentproto.FlowWorkDone || v.wait != nil && v.wait.For == agentproto.FlowWaitFirst {
			continue
		}
		how := v.how
		if how == agentproto.FlowStartOver && v.before != "" {
			how = agentproto.FlowGoOn // the folder was put back already
		}
		e := agentproto.FlowEnter{
			Visit: s.nextVisit(0), Node: node, Round: v.round, From: v.from, Wire: v.wire, Back: v.back, Findings: v.given,
			How: how, Fresh: true, First: v.first, Hand: true, Say: v.say,
		}
		return append(out, moveRec(agentproto.FlowMove{Target: node, Hand: true, Off: []string{v.id}, Why: strings.TrimSpace(why)}), agentproto.FlowRecord{Kind: agentproto.FlowRecordEnter, Enter: &e}), nil
	}
	if len(out) == 0 {
		return nil, refuse("%s is given to it already", name)
	}
	return out, nil
}

// Answer gives the user's answer to a visit that asks.
func (s *State) Answer(visitID, exit, text string, covers, pick []string) ([]agentproto.FlowRecord, error) {
	v := s.byID[visitID]
	if v == nil || !v.active() || v.wait == nil {
		return nil, refuse("nothing is asked there now")
	}
	a := agentproto.FlowAnswer{Visit: v.id, Exit: exit, Text: strings.TrimSpace(text), Covers: covers}
	switch v.wait.For {
	case agentproto.FlowWaitFirst:
		a.First = true
		if exit != agentproto.FlowExitOK {
			return nil, refuse("it begins on a yes; to stop it, send the run back, skip the node, or end the run")
		}
	case agentproto.FlowWaitUser:
		if w := v.wait; w.Step > 0 {
			// The node's script asks, with answers of its own.
			if !slices.ContainsFunc(w.Answers, func(e agentproto.FlowExit) bool { return e.ID == exit }) {
				return nil, refuse("%q is not an answer to what is asked", exit)
			}
			a.Step, a.Covers = w.Step, nil
			break
		}
		node, _ := s.graph.Node(v.node)
		if !slices.Contains(agentproto.FlowExitsOf(node), exit) {
			return nil, refuse("%q is not an answer of this node", exit)
		}
		a.Pick = pick
	default:
		return nil, refuse("nothing is asked there now")
	}
	return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordAnswer, Answer: &a}}, nil
}

// AskedVisit is the visit of a node that waits for the user's answer, or "".
func (s *State) AskedVisit(node string) string {
	for _, v := range s.actives() {
		if w := v.wait; w != nil && (node == "" || v.node == node) && (w.For == agentproto.FlowWaitUser || w.For == agentproto.FlowWaitFirst) {
			return v.id
		}
	}
	return ""
}

func ids(visits []*visit) []string {
	out := make([]string, len(visits))
	for i, v := range visits {
		out[i] = v.id
	}
	return out
}
