//go:build !ios && !android

package flow

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// Summary is the flow as a list shows it.
func (s *State) Summary() agentproto.FlowSummary {
	sum := agentproto.FlowSummary{
		ID: s.id, Owner: s.start.Owner, Name: s.start.Name, Template: s.start.Template, TemplateHome: s.start.TemplateHome, Version: s.start.Version,
		Project: s.start.Project, State: s.phase, StartedAtMs: s.startedMs, UpdatedAtMs: s.updatedMs, EndedAtMs: s.endedMs, LastSeq: s.lastSeq, TaskSeq: s.taskSeq, Use: s.use,
	}
	if s.end != nil {
		sum.EndedHow, sum.EndName = s.end.How, s.end.Name
	}
	if s.phase == agentproto.FlowPaused {
		sum.Why = s.pausedWhy
	}
	for _, v := range s.visits {
		sum.Round = max(sum.Round, v.round)
	}
	seen := map[string]bool{}
	for _, v := range s.actives() {
		node, _ := s.graph.Node(v.node)
		if !seen[v.node] {
			seen[v.node] = true
			sum.At = append(sum.At, node.Name)
			if sum.Stage == "" {
				sum.Stage = node.Stage
			}
		}
		if w := v.wait; w != nil && s.phase == agentproto.FlowRunning && forUser(*w) && sum.Asks == "" {
			sum.State, sum.Asks = agentproto.FlowWaiting, orText(w.Text, node.Name)
			if w.Step > 0 {
				sum.Answers = slices.Clone(w.Answers)
			}
		}
	}
	if s.phase == agentproto.FlowRunning && s.stuck != "" && len(sum.At) == 0 {
		// It made no progress, or had nowhere to go back to.
		sum.State = agentproto.FlowWaiting
		if v := s.byID[s.stuck]; v != nil {
			node, _ := s.graph.Node(v.node)
			sum.At, sum.Asks, sum.Stage = []string{node.Name}, node.Name, node.Stage
		}
	}
	if sum.Stage == "" {
		sum.Stage = s.lastStage()
	}
	sum.Steps, sum.Stages = s.steps(sum.State), s.stages()
	return sum
}

// steps says how far the nodes are, for a run that stands so.
func (s *State) steps(state string) string {
	var out strings.Builder
	for _, n := range s.graph.Steps() {
		letter := byte(agentproto.FlowStepTodo)
		switch s.NodeState(n.ID).State {
		case agentproto.FlowNodeRunning, agentproto.FlowNodeIdle:
			letter = agentproto.FlowStepNow
		case agentproto.FlowNodeAsking:
			letter = agentproto.FlowStepAsks
		case agentproto.FlowNodeDone, agentproto.FlowNodePassed, agentproto.FlowNodeKept:
			letter = agentproto.FlowStepDone
		}
		if v := s.byID[s.stuck]; v != nil && v.node == n.ID && state == agentproto.FlowWaiting {
			letter = agentproto.FlowStepAsks
		}
		out.WriteByte(letter)
	}
	return out.String()
}

// lastStage is the stage of the node the flow was at last.
func (s *State) lastStage() string {
	for i := len(s.visits) - 1; i >= 0; i-- {
		if v := s.visits[i]; v.counts() {
			if node, ok := s.graph.Node(v.node); ok && node.Stage != "" {
				return node.Stage
			}
		}
	}
	return ""
}

// forUser reports whether it is the user that is waited for.
func forUser(w agentproto.FlowWait) bool {
	switch w.For {
	case agentproto.FlowWaitUser, agentproto.FlowWaitFirst, agentproto.FlowWaitStuck, agentproto.FlowWaitHive:
		return true
	case agentproto.FlowWaitFolder:
		return w.UntilMs == 0
	}
	return false
}

// Stuck is the visit after which the flow stopped for the user, or "".
func (s *State) Stuck() string { return s.stuck }

// View is the whole flow, as a run is shown.
func (s *State) View() agentproto.Flow {
	out := agentproto.Flow{
		FlowSummary: s.Summary(),
		Wanted:      s.start.Wanted, Folder: s.start.Folder, Worktree: s.start.Worktree, Branch: s.start.Branch, Mode: s.start.Mode, Who: s.start.Who, Limit: s.limit,
		Chosen: s.start.Chosen, Allowed: slices.Clone(s.start.Allowed),
		Drawing: s.drawing.Clone(), Marks: s.drawing.Marks(), Changes: slices.Clone(s.changes), Fits: slices.Clone(s.fits), Remarks: slices.Clone(s.remarks), Filed: slices.Clone(s.filed),
	}
	for _, c := range s.calls {
		c.Text = cutText(c.Text, maxStepShown)
		out.Calls = append(out.Calls, c)
	}
	for _, v := range s.visits {
		out.Visits = append(out.Visits, s.showVisit(v))
	}
	for _, n := range s.drawing.Nodes {
		out.Nodes = append(out.Nodes, s.NodeState(n.ID))
	}
	for _, w := range s.drawing.Wires {
		if n := s.wireUse[w.ID]; n > 0 {
			out.Wires = append(out.Wires, agentproto.FlowWireUse{Wire: w.ID, Times: n})
		}
	}
	return out
}

// Visit shows one visit, by its ID.
func (s *State) Visit(id string) (agentproto.FlowVisit, bool) {
	v := s.byID[id]
	if v == nil {
		return agentproto.FlowVisit{}, false
	}
	return s.showVisit(v), true
}

// Active shows the visits that are under way.
func (s *State) Active() []agentproto.FlowVisit {
	var out []agentproto.FlowVisit
	for _, v := range s.actives() {
		out = append(out, s.showVisit(v))
	}
	return out
}

// First is the first visit of a node that counts, for how the folder was
// when the node began.
func (s *State) First(node string) (agentproto.FlowVisit, bool) {
	for _, v := range s.visits {
		if v.node == node && v.counts() {
			return s.showVisit(v), true
		}
	}
	return agentproto.FlowVisit{}, false
}

// Visits shows every visit, in the order they were entered.
func (s *State) Visits() []agentproto.FlowVisit {
	out := make([]agentproto.FlowVisit, len(s.visits))
	for i, v := range s.visits {
		out[i] = s.showVisit(v)
	}
	return out
}

func (s *State) showVisit(v *visit) agentproto.FlowVisit {
	out := agentproto.FlowVisit{
		ID: v.id, Node: v.node, Round: v.round, From: v.from, State: s.visitState(v), Exit: v.exit, Back: v.back, How: v.how,
		Fresh: v.fresh, Hand: v.hand, Say: v.say, Session: v.session, Agent: v.agent, Hive: v.hive, Flows: slices.Clone(v.flows), Work: v.work, Nudges: v.nudges, Head: v.head,
		EnteredMs: v.enteredMs, LeftMs: v.leftMs, Text: v.text, Results: cloneMap(v.results), Shown: v.shown.Clone(), Steps: shortSteps(v.steps), Log: v.log,
		Given: slices.Clone(v.given), Findings: slices.Clone(v.findings), Off: v.off, Passed: v.passed, PassedBy: v.passedBy,
		Skipped: v.skipped, Why: v.why, Try: v.try, With: slices.Clone(v.with), Into: v.into,
		Before: v.before, After: v.after, Kept: v.kept, Use: v.use, WorkMs: v.workMs + s.machineMs(v),
	}
	if v.wait != nil {
		wait := *v.wait
		out.Wait = &wait
	}
	if v.copy != nil {
		c := *v.copy
		c.Conflicts = slices.Clone(c.Conflicts)
		out.Copy = &c
	}
	for _, i := range sortedKeys(v.facts) {
		out.Facts = append(out.Facts, v.facts[i])
	}
	if v.verdict != nil && len(out.Findings) == 0 {
		out.Findings = slices.Clone(v.verdict.Findings)
	}
	return out
}

// maxStepShown bounds what a visit shows of a step's arguments and answer.
// The engine reads them whole with Steps.
const maxStepShown = 600

// shortSteps are the steps of a visit as they are shown: what is long is cut.
func shortSteps(steps []agentproto.FlowStep) []agentproto.FlowStep {
	if len(steps) == 0 {
		return nil
	}
	out := slices.Clone(steps)
	for i := range out {
		st := &out[i]
		for _, text := range []*string{&st.Args, &st.Got, &st.Result} {
			if len(*text) > maxStepShown {
				*text, st.Cut = cutText(*text, maxStepShown), true
			}
		}
	}
	return out
}

// cutText shortens a text to at most n bytes at a rune's edge.
func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// Steps are the calls the script of a visit made, whole, in the order it
// made them.
func (s *State) Steps(visit string) []agentproto.FlowStep {
	v := s.byID[visit]
	if v == nil {
		return nil
	}
	return slices.Clone(v.steps)
}

// Step is one call the script of a visit made, whole, by its number.
func (s *State) Step(visit string, n int) (agentproto.FlowStep, bool) {
	v := s.byID[visit]
	if v == nil || n < 1 || n > len(v.steps) {
		return agentproto.FlowStep{}, false
	}
	return v.steps[n-1], true
}

// Input is what the script of a visit is handed, as JSON, or "" before its
// work started.
func (s *State) Input(visit string) string {
	if v := s.byID[visit]; v != nil {
		return v.input
	}
	return ""
}

func sortedKeys(m map[int]agentproto.FlowFact) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func (s *State) visitState(v *visit) string {
	switch {
	case v.off:
		return agentproto.FlowNodeTodo
	case v.active():
		node, _ := s.graph.Node(v.node)
		switch {
		case v.wait != nil && forUser(*v.wait):
			return agentproto.FlowNodeAsking
		case v.wait != nil, node.Kind == agentproto.FlowNodeJoin:
			return agentproto.FlowNodeIdle
		}
		return agentproto.FlowNodeRunning
	case v.skipped:
		return agentproto.FlowNodePassed
	case agentproto.FlowExitFails(v.exit) && !v.passed:
		return agentproto.FlowNodeFailed
	}
	return agentproto.FlowNodeDone
}

// NodeState is where a node stands: by its last visit that counts, and by
// what going back made of it since.
func (s *State) NodeState(id string) agentproto.FlowNodeState {
	node, _ := s.graph.Node(id)
	out := agentproto.FlowNodeState{Node: id}
	v := s.last(id)
	if v == nil {
		if node.Off {
			out.State = agentproto.FlowNodeOff
		}
		return out
	}
	out.Visit, out.Round, out.State = v.id, v.round, s.visitState(v)
	if v.active() {
		return out
	}
	// A move back that passed this node since makes what it did old: to be
	// judged again when the flow went on from what is there, not reached
	// when it started over. What reached others stays as it is.
	for i := len(s.backs) - 1; i >= 0 && s.backs[i].seq > v.leftSeq; i-- {
		b := s.backs[i]
		if b.target != id && !s.graph.Ahead(b.target)[id] {
			continue
		}
		switch {
		case node.Reaches && out.State == agentproto.FlowNodeDone:
			out.State = agentproto.FlowNodeKept
		case b.over:
			out.State, out.Round, out.Visit = agentproto.FlowNodeTodo, 0, ""
		default:
			out.State = agentproto.FlowNodeStale
		}
		break
	}
	return out
}

// Session is the session that did a node last, for going on in it.
func (s *State) Session(node string) *agentproto.SessionRef {
	for i := len(s.visits) - 1; i >= 0; i-- {
		if v := s.visits[i]; v.node == node && v.session != nil {
			return v.session
		}
	}
	return nil
}

// Result is what a node left last under a name, with whether it left it.
func (s *State) Result(node, name string) (string, bool) {
	if v := s.last(node); v != nil {
		if name == "" {
			return v.text, v.text != ""
		}
		value, ok := v.results[name]
		return value, ok
	}
	return "", false
}

// Remarks are the matters of taste the judges left for the user.
func (s *State) Remarks() []agentproto.FlowFinding { return slices.Clone(s.remarks) }
