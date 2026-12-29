package agentchat

import (
	"errors"
	"slices"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// Words are read by the first computer in reach that has a model for it, and
// one that lost its model is passed over.
func TestWordsAreReadWhereThereIsAModel(t *testing.T) {
	h := newFlowsTestHost("a", "b", "c", "d")
	h.models = map[string]string{"b": "gone", "c": "fine", "d": "fine"}
	c := NewFlowsController(h)
	c.Templates()
	in := agentproto.FlowChoose{For: agentproto.FlowChooseWorkflow, Text: "Fix the typo"}
	if c.CanChoose([]string{"a"}) || !c.CanChoose([]string{"a", "b"}) {
		t.Fatal("a computer without a model can choose, or one with a model cannot")
	}
	h.calls = nil
	var got agentproto.FlowChosen
	var failed error
	read := func(out agentproto.FlowChosen, err error) { got, failed = out, err }
	c.Choose([]string{"a", "b", "c", "d"}, in, read)
	if want := []string{"b agent.flow.choose", "c agent.flow.choose"}; got.Key != "fine" || failed != nil || !slices.Equal(h.calls, want) {
		t.Fatalf("chosen %+v, %v, by %v", got, failed, h.calls)
	}
	if c.CanChoose([]string{"b"}) {
		t.Fatal("a computer that lost its model is asked again")
	}
	h.hosts["c"], h.hosts["d"] = false, false
	if c.Choose([]string{"a", "b", "c", "d"}, in, read); !errors.Is(failed, ErrFlowNoModel) {
		t.Fatalf("with no model in reach: %v", failed)
	}
	// Any other failure is the answer.
	h.hosts["c"], h.refuse = true, &kongproto.APIError{Code: "timeout", Message: "too slow"}
	if c.Choose([]string{"c"}, in, read); failed == nil || errors.Is(failed, ErrFlowNoModel) || !c.CanChoose([]string{"c"}) {
		t.Fatalf("a model that is slow: %v", failed)
	}
}

// A drawing is changed on the computer that keeps it, or else on another with a
// model, which is told of no project and no kind of node that is not there.
func TestADrawingIsChangedWhereThereIsAModel(t *testing.T) {
	h := newFlowsTestHost("a", "b")
	h.models = map[string]string{"a": "old", "b": "fine"}
	c := NewFlowsController(h)
	c.Templates()
	in := agentproto.FlowDraw{For: agentproto.FlowDrawChange, Words: "Test it too", ProjectID: "p"}
	said := ""
	drawn := func(out agentproto.FlowDrawn, err error) {
		if said = out.Say; err != nil {
			said = err.Error()
		}
	}
	if c.Draw([]string{"a", "b"}, "a", in, drawn); said != `b keeps false project ""` {
		t.Fatalf("drawn elsewhere: %s", said)
	}
	if !c.CanChoose([]string{"a"}) {
		t.Fatal("a computer that changes no drawing reads no words any more")
	}
	if c.Draw([]string{"b"}, "b", in, drawn); said != `b keeps true project "p"` {
		t.Fatalf("drawn where it is kept: %s", said)
	}
}
