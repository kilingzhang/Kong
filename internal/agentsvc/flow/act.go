//go:build !ios && !android

package flow

import (
	"fmt"

	"kong/internal/agentproto"
)

// Act is what the user does to a run with one press: pause, resume, end,
// send it back to a node, run a node again, count it as passed, skip it,
// give it to somebody else, answer what it asks, change its nodes and wires, or put a node back to
// what the run began with. It returns the records that do it, or why the run
// refuses.
func Act(st *State, in agentproto.FlowAct, text string) ([]agentproto.FlowRecord, error) {
	switch in.Do {
	case agentproto.FlowDoPause:
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{Why: text}}}, nil
	case agentproto.FlowDoResume:
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordResume, Resume: &agentproto.FlowResume{}}}, nil
	case agentproto.FlowDoEnd:
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped, Why: text}}}, nil
	case agentproto.FlowDoBack:
		if in.Node == "" && in.Stage != "" {
			node, err := st.nodeOfStage(in.Stage)
			if err != nil {
				return nil, err
			}
			in.Node = node
		}
		return st.Back(in.Node, in.How, text, askedAhead(st, in.Node))
	case agentproto.FlowDoAgain:
		return st.Again(in.Node)
	case agentproto.FlowDoPass:
		return st.Pass(in.Node, text)
	case agentproto.FlowDoSkip:
		return st.Skip(in.Node, text)
	case agentproto.FlowDoGive:
		if in.Who == nil {
			return nil, fmt.Errorf("%w: say which agent or which computer is to do the node", ErrRefused)
		}
		return st.Give(in.Node, *in.Who, text)
	case agentproto.FlowDoAnswer:
		visit := st.AskedVisit(in.Node)
		if visit == "" {
			return nil, fmt.Errorf("%w: nothing is asked there now", ErrRefused)
		}
		return st.Answer(visit, in.Exit, text, in.Covers, in.Pick)
	case agentproto.FlowDoChange:
		ops := NameOps(st.Drawing(), in.Ops)
		next, err := Edit(st.Drawing(), ops)
		if err != nil {
			return nil, err
		}
		if marks := next.Marks(); len(marks) > 0 {
			return nil, fmt.Errorf("%w: with this change the Workflow does not add up: %s", ErrRefused, next.MarkWords(marks[0]))
		}
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: ops, Why: text, Places: in.Places}}}, nil
	case agentproto.FlowDoRestore:
		ops, err := Restore(st.Drawing(), st.Began(), in.Node)
		if err != nil {
			return nil, err
		}
		if len(ops) == 0 {
			return nil, fmt.Errorf("%w: that node is as the run began with it", ErrRefused)
		}
		next, err := Edit(st.Drawing(), ops)
		if err != nil {
			return nil, err
		}
		if marks := next.Marks(); len(marks) > 0 {
			return nil, fmt.Errorf("%w: with this change the Workflow does not add up: %s", ErrRefused, next.MarkWords(marks[0]))
		}
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: ops, Why: text}}}, nil
	}
	if in.Do == agentproto.FlowDoLimit {
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordLimit, Limit: &agentproto.FlowLimit{Tokens: in.Tokens}}}, nil
	}
	return nil, fmt.Errorf("%w: a run knows no %q", ErrRefused, in.Do)
}

// askedAhead is the visit that asks the user at a node the way leads to from
// target. Sent back from a node that asks, the answer is "change it".
func askedAhead(st *State, target string) string {
	ahead := st.Graph().Ahead(target)
	for _, v := range st.Active() {
		if w := v.Wait; w != nil && w.For == agentproto.FlowWaitUser && ahead[v.Node] {
			return v.ID
		}
	}
	return ""
}
