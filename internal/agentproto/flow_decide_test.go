package agentproto

import (
	"slices"
	"testing"
)

// mail is a Workflow that reads mail, asks which of it to answer, writes the
// answers, and sends them.
func mail(more ...FlowWire) FlowDrawing {
	return FlowDrawing{
		Nodes: []FlowNode{
			{ID: "start", Kind: FlowNodeStart}, {ID: "read", Kind: FlowNodeAgent, Name: "Read", Work: "Read it."},
			{ID: "choose", Kind: FlowNodeAsk, Name: "You choose", Work: "Which ones?"},
			{ID: "draft", Kind: FlowNodeAgent, Name: "Draft", Work: "Write the answers."},
			{ID: "agree", Kind: FlowNodeAsk, Name: "You agree", Work: "Send them?"},
			{ID: "send", Kind: FlowNodeAgent, Name: "Send", Work: "Send them.", Reaches: true},
			{ID: "log", Kind: FlowNodeAgent, Name: "Note", Work: "Note it.", Reaches: true}, {ID: "end", Kind: FlowNodeEnd},
		},
		Wires: append([]FlowWire{
			{ID: "1", From: "start", Exit: FlowExitOK, To: "read"}, {ID: "2", From: "read", Exit: FlowExitOK, To: "choose"},
			{ID: "3", From: "choose", Exit: FlowExitOK, To: "draft"}, {ID: "6", From: "send", Exit: FlowExitOK, To: "log"}, {ID: "7", From: "log", Exit: FlowExitOK, To: "end"},
		}, more...),
	}
}

// TestAYesIsOnlyForWhatTheUserHasSeen: the yes that also sends is offered where
// the user has before them what is sent, and not while it is still to be
// written.
func TestAYesIsOnlyForWhatTheUserHasSeen(t *testing.T) {
	for name, c := range map[string]struct {
		wires       []FlowWire
		asks, came  string
		covers      []string
		holds, only []string
	}{
		"asked again behind the drafts": {
			wires: []FlowWire{{ID: "4", From: "draft", Exit: FlowExitOK, To: "agree"}, {ID: "5", From: "agree", Exit: FlowExitOK, To: "send"}},
			asks:  "choose", came: "read",
		},
		"nobody asks behind the drafts": {
			wires: []FlowWire{{ID: "4", From: "draft", Exit: FlowExitOK, To: "send"}},
			asks:  "choose", came: "read", only: []string{"send", "log"},
		},
		"the drafts are there": {
			wires: []FlowWire{{ID: "4", From: "draft", Exit: FlowExitOK, To: "agree"}, {ID: "5", From: "agree", Exit: FlowExitOK, To: "send"}},
			asks:  "agree", came: "draft", covers: []string{"send", "log"}, holds: []string{"send", "log"},
		},
	} {
		f := Flow{FlowSummary: FlowSummary{State: FlowWaiting}, Drawing: mail(c.wires...), Visits: []FlowVisit{
			{ID: "v1", Node: c.came, Text: "Three letters."},
			{ID: "v2", Node: c.asks, From: "v1", State: FlowNodeAsking, Wait: &FlowWait{For: FlowWaitUser, Text: "?"}},
		}}
		d, ok := f.Decision()
		if !ok || d.Kind != FlowDecideResult {
			t.Fatalf("%s: %v %+v", name, ok, d)
		}
		last := d.Answers[len(d.Answers)-1]
		if want := append(slices.Clone(c.holds), c.only...); !slices.Equal(last.Holds, want) || len(last.Covers) != 0 {
			t.Errorf("%s: the plain yes %+v, want it to hold %v", name, last, want)
		}
		if len(c.covers) == 0 && len(d.Answers) != 1 || len(c.covers) > 0 && (len(d.Answers) != 2 || !slices.Equal(d.Answers[0].Covers, c.covers)) {
			t.Errorf("%s: the answers are %+v", name, d.Answers)
		}
	}
}

// TestWhoWritesForTheUser: the node whose work the user reads next.
func TestWhoWritesForTheUser(t *testing.T) {
	g := mail(FlowWire{ID: "4", From: "draft", Exit: FlowExitOK, To: "send"}).Graph()
	for node, want := range map[string][2]bool{"read": {true, false}, "draft": {true, false}, "send": {false, false}, "log": {false, true}} {
		if got := [2]bool{g.AskedNext(node), g.EndsNext(node)}; got != want {
			t.Errorf("%s: asked next and the end next are %v, want %v", node, got, want)
		}
	}
}
