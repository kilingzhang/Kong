package agentproto

import (
	"slices"
	"strconv"
	"strings"
)

// The agents that do a node together have names, and the characters that go
// with them (docs/specs/workflows.md 3.3). They are the same in the drawing, in
// every run of it, and in the hive that does the node.

// FlowRunAgent names, among the agents of a hive, the one the run is done by,
// where another one leads.
const FlowRunAgent = "run"

// maxFlowName bounds a name of a team.
const maxFlowName = 40

// Team are the names of the agents that do node, the one that leads first. It
// is empty where one agent does it alone.
func (w *FlowWorker) Team(node string) []string {
	if w == nil || len(w.Hive) == 0 {
		return nil
	}
	out := make([]string, 1+len(w.Hive))
	given := func(name string) bool {
		return slices.ContainsFunc(out, func(have string) bool { return strings.EqualFold(have, name) })
	}
	for i := range min(len(w.Names), len(out)) {
		if name := strings.TrimSpace(w.Names[i]); name != "" && len(name) <= maxFlowName && !given(name) {
			out[i] = name
		}
	}
	for i := range out {
		if out[i] == "" {
			if out[i] = NextRoomName(node, out); out[i] == "" {
				out[i] = "Member " + strconv.Itoa(i+1)
			}
		}
	}
	return out
}

// Join has one more agent do node.
func (w *FlowWorker) Join(node string, a FlowAgent) {
	w.Names = w.Team(node)
	w.Hive = append(slices.Clone(w.Hive), a)
	w.Names = w.Team(node)
}

// Leave takes the i'th agent beside the one that leads out of node. The others
// keep their names.
func (w *FlowWorker) Leave(node string, i int) {
	if i < 0 || i >= len(w.Hive) {
		return
	}
	w.Names = slices.Delete(w.Team(node), i+1, i+2)
	w.Hive = slices.Delete(slices.Clone(w.Hive), i, i+1)
	if len(w.Hive) == 0 {
		w.Hive, w.Names = nil, nil
	}
}

// Lead has the i'th agent beside the one that leads lead node instead, and that
// one take part in it. Everybody stays the agent they were.
func (w *FlowWorker) Lead(node string, i int) {
	if i < 0 || i >= len(w.Hive) || w.Same != "" {
		return
	}
	names, was := w.Team(node), w.FlowAgent
	if was.Agent == "" {
		was.Agent = FlowRunAgent
	}
	team := []FlowAgent{was}
	for _, a := range w.Hive {
		if a.Agent == "" { // another of the one that led
			at := a.Computer
			if a = was; at != "" {
				a.Computer = at
			}
		}
		team = append(team, a)
	}
	lead, name := team[i+1], names[i+1]
	if lead.Agent == FlowRunAgent {
		lead.Agent = ""
	}
	w.FlowAgent, w.Others = lead, nil
	w.Hive = slices.Delete(team, i+1, i+2)
	w.Names = append([]string{name}, slices.Delete(names, i+1, i+2)...)
}
