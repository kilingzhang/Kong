//go:build !ios && !android

package flow

import (
	"slices"

	"kong/internal/agentproto"
)

// What the engine has to do for a visit.
const (
	// TodoNeeded: judge the node's "needed when" and record the fact.
	TodoNeeded = "needed"
	// TodoFirst: ask the user before the node begins: it reaches others, or
	// Kong would run a command (Condition) or a script (Script) that the user
	// has not seen.
	TodoFirst = "first"
	// TodoWork: start the node's work: a session, a script, flows of its own.
	TodoWork = "work"
	// TodoRule: work out the rule of a Branch or an Each.
	TodoRule = "rule"
	// TodoFact: judge one condition.
	TodoFact = "fact"
	// TodoAsk: put the node's question to the user.
	TodoAsk = "ask"
	// TodoLeave: all is known. Leave gives the records.
	TodoLeave = "leave"
	// TodoLost: nothing is under way and the run is not over, because the
	// node it stood at was taken out.
	TodoLost = "lost"
)

// Todo is one thing the engine has to do now.
type Todo struct {
	Kind  string
	Visit string
	Node  agentproto.FlowNode
	// Cond and Condition are the condition of a fact, needed, or rule todo.
	Cond      int
	Condition agentproto.FlowCondition
	// Pending says the fact was looked at and is not true yet: it is looked
	// at again when something changes or its time comes.
	Pending bool
	// Script says a first todo asks for the node's script.
	Script bool

	// Of a leave: the exit, what does not hold, and which way back the
	// findings are for.
	Exit     string
	Findings []agentproto.FlowFinding
	Reason   string
	Skipped  bool
	Why      string
	With     []string
}

// Next lists what the engine has to do now. It is empty while the flow waits
// for work that runs, for the user, or for a fact, and when it is paused or
// over.
func (s *State) Next() []Todo {
	if s.phase != agentproto.FlowRunning {
		return nil
	}
	actives := s.actives()
	if len(actives) == 0 {
		if s.stuck != "" {
			return nil
		}
		return []Todo{{Kind: TodoLost}}
	}
	var out []Todo
	for _, v := range actives {
		out = append(out, s.todo(v)...)
	}
	return out
}

func (s *State) todo(v *visit) []Todo {
	node, ok := s.graph.Node(v.node)
	if !ok {
		return nil // applyNodes calls such a visit off
	}
	leave := func(exit string) Todo { return Todo{Kind: TodoLeave, Visit: v.id, Node: node, Exit: exit} }
	if v.wait != nil && v.wait.For == agentproto.FlowWaitStuck {
		return nil
	}
	if node.Off {
		t := leave(agentproto.FlowExitOK)
		t.Skipped, t.Why = true, "It was left out."
		return []Todo{t}
	}
	switch node.Kind {
	case agentproto.FlowNodeStart:
		return []Todo{leave(agentproto.FlowExitOK)}
	case agentproto.FlowNodeEnd:
		return []Todo{leave("")}
	case agentproto.FlowNodeJoin:
		return s.joinTodo(v, node)
	}

	// A command an agent put in is run by Kong only after the user's yes, and
	// so is a look at what is the user's own.
	for _, c := range node.Conditions() {
		if s.conditionTrusted(c) {
			continue
		}
		if v.wait == nil {
			return []Todo{{Kind: TodoFirst, Visit: v.id, Node: node, Condition: c}}
		}
		return nil
	}

	// So is a script an agent put in, when it may use more than its own head.
	if !s.ScriptTrusted(node) {
		if v.wait == nil {
			return []Todo{{Kind: TodoFirst, Visit: v.id, Node: node, Script: true}}
		}
		return nil
	}

	// Is it needed at all? One more time and a move by hand do not ask.
	if node.Needed != nil && v.needed == nil && v.how != agentproto.FlowAgain && !v.hand {
		return []Todo{{Kind: TodoNeeded, Visit: v.id, Node: node, Cond: agentproto.FlowCondNeeded, Condition: *node.Needed, Pending: v.facts[agentproto.FlowCondNeeded].Pending}}
	}
	if v.needed != nil && !*v.needed {
		t := leave(agentproto.FlowExitOK)
		t.Skipped, t.Why = true, "It was not needed"
		if w := node.Needed; w != nil && w.Words != "" {
			t.Why += ": " + w.Words
		}
		t.Why += "."
		return []Todo{t}
	}
	// What reaches others waits for the user's yes.
	if node.Reaches && !v.first {
		if v.wait == nil {
			return []Todo{{Kind: TodoFirst, Visit: v.id, Node: node}}
		}
		return nil
	}

	switch node.Kind {
	case agentproto.FlowNodeAsk:
		if v.answer == nil {
			if v.wait == nil {
				return []Todo{{Kind: TodoAsk, Visit: v.id, Node: node}}
			}
			return nil
		}
	case agentproto.FlowNodeBranch, agentproto.FlowNodeEach:
		f, known := v.facts[agentproto.FlowCondRule]
		if (!known || f.Pending) && node.Rule != nil {
			return []Todo{{Kind: TodoRule, Visit: v.id, Node: node, Cond: agentproto.FlowCondRule, Condition: *node.Rule, Pending: f.Pending}}
		}
		if node.Kind == agentproto.FlowNodeBranch {
			return []Todo{leave(f.Value)}
		}
	}

	// The work.
	if hasWork(node) {
		switch v.work {
		case "":
			return []Todo{{Kind: TodoWork, Visit: v.id, Node: node}}
		case agentproto.FlowWorkStarted:
			return nil
		case agentproto.FlowWorkStuck:
			t := leave(agentproto.FlowExitStuck)
			t.Findings = []agentproto.FlowFinding{{Key: "stuck:" + node.ID + ":" + Digest(v.text), Node: node.ID, Text: orText(v.text, agentproto.FlowWhyNotSo.Text())}}
			t.Findings = alsoOpen(t.Findings, v.given)
			return []Todo{t}
		case agentproto.FlowWorkFailed:
			t := leave(agentproto.FlowExitNo)
			t.Findings = []agentproto.FlowFinding{{Key: "failed:" + node.ID + ":" + Digest(v.text), Node: node.ID, Text: orText(v.text, agentproto.FlowWhyNotHeld.Text())}}
			return []Todo{t}
		}
	}

	// The facts: all are looked at, so one round brings every finding.
	var todos []Todo
	var failed []agentproto.FlowFinding
	reason := ""
	for i, c := range node.Holds {
		f, known := v.facts[i]
		switch {
		case !known || f.Pending:
			todos = append(todos, Todo{Kind: TodoFact, Visit: v.id, Node: node, Cond: i, Condition: c, Pending: f.Pending})
		case !f.OK:
			failed = append(failed, FactFinding(node, i, f))
			if reason == "" {
				reason = c.Words
			}
		}
	}
	if len(todos) > 0 {
		return todos
	}
	if len(failed) > 0 {
		t := leave(agentproto.FlowExitNo)
		t.Findings, t.Reason = failed, reason
		return []Todo{t}
	}

	// Another session, and the user, come only after the facts hold.
	switch node.Kind {
	case agentproto.FlowNodeReview:
		if v.verdict != nil {
			if open := blocking(v.verdict.Findings); !v.verdict.Holds && len(open) > 0 {
				t := leave(agentproto.FlowExitNo)
				t.Findings, t.Reason = open, v.verdict.Reason
				return []Todo{t}
			}
		}
	case agentproto.FlowNodeAsk:
		// What stood open here goes along, whatever the user said: whoever
		// comes next settles it. What they left out stays behind.
		t := leave(v.answer.Exit)
		if agentproto.FlowExitFails(v.answer.Exit) {
			text := orText(v.answer.Text, agentproto.FlowWhyWantsElse.Text())
			t.Findings = []agentproto.FlowFinding{{Key: "user:" + Digest(text), Node: node.ID, Text: text, ByUser: true}}
		}
		t.Findings = alsoOpen(t.Findings, picked(s.stillHere(v.given), v.answer.Pick))
		return []Todo{t}
	case agentproto.FlowNodeScript:
		if v.workExit != "" {
			t := leave(v.workExit)
			if agentproto.FlowExitFails(v.workExit) {
				// What the script says goes back as a finding.
				text := orText(v.text, "The script says it did not hold.")
				t.Findings = []agentproto.FlowFinding{{Key: "script:" + node.ID + ":" + Digest(text), Node: node.ID, Text: text}}
			}
			return []Todo{t}
		}
	}
	return []Todo{leave(agentproto.FlowExitOK)}
}

// joinTodo lets a Join go on once every way that can still come has come.
// All ways that wait there leave together, with the first.
func (s *State) joinTodo(v *visit, node agentproto.FlowNode) []Todo {
	var waiting []*visit
	for _, u := range s.actives() {
		if u.node == node.ID {
			waiting = append(waiting, u)
			continue
		}
		if s.graph.Ahead(u.node)[node.ID] {
			return nil // a way is still on its way here
		}
	}
	if len(waiting) == 0 || waiting[0] != v {
		return nil
	}
	t := Todo{Kind: TodoLeave, Visit: v.id, Node: node, Exit: agentproto.FlowExitOK}
	for _, u := range waiting {
		t.Findings = append(t.Findings, blocking(u.given)...)
		if u != v {
			t.With = append(t.With, u.id)
		}
	}
	if len(t.Findings) > 0 {
		t.Exit = agentproto.FlowExitNo
	}
	return []Todo{t}
}

// hasWork reports whether a node of this kind does something before it is
// judged.
func hasWork(n agentproto.FlowNode) bool {
	switch n.Kind {
	case agentproto.FlowNodeAgent, agentproto.FlowNodeReview, agentproto.FlowNodeScript, agentproto.FlowNodeFlow, agentproto.FlowNodeEach:
		return true
	}
	return false
}

// blocking are the findings that hold a flow up: all but remarks.
func blocking(findings []agentproto.FlowFinding) []agentproto.FlowFinding {
	var out []agentproto.FlowFinding
	for _, f := range findings {
		if !f.Remark {
			out = append(out, f)
		}
	}
	return out
}

// alsoOpen adds what still stands open to the findings of a move.
func alsoOpen(findings, open []agentproto.FlowFinding) []agentproto.FlowFinding {
	for _, f := range blocking(open) {
		if !slices.ContainsFunc(findings, func(g agentproto.FlowFinding) bool { return g.Key == f.Key }) {
			findings = append(findings, f)
		}
	}
	return findings
}

// picked are the findings the user kept in, all without a pick.
func picked(findings []agentproto.FlowFinding, pick []string) []agentproto.FlowFinding {
	if len(pick) == 0 {
		return findings
	}
	var out []agentproto.FlowFinding
	for _, f := range findings {
		if slices.Contains(pick, f.Key) {
			out = append(out, f)
		}
	}
	return out
}

func orText(text, or string) string {
	if text == "" {
		return or
	}
	return text
}
