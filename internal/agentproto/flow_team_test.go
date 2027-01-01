package agentproto

import (
	"slices"
	"testing"
)

func TestTeamKeepsItsNames(t *testing.T) {
	given := RoomMemberNames("build")
	w := &FlowWorker{}
	if w.Team("build") != nil {
		t.Fatal("an agent alone has a name")
	}
	w.Join("build", FlowAgent{Agent: "codex"})
	w.Join("build", FlowAgent{})
	w.Join("build", FlowAgent{Agent: "kimi"})
	if got := w.Team("build"); !slices.Equal(got, given[:4]) {
		t.Fatalf("team %v, want %v", got, given[:4])
	}
	w.Leave("build", 0)
	if got, want := w.Team("build"), []string{given[0], given[2], given[3]}; !slices.Equal(got, want) {
		t.Fatalf("after one left: %v, want %v", got, want)
	}
	w.Join("build", FlowAgent{Agent: "claude"})
	if got, want := w.Team("build"), []string{given[0], given[2], given[3], given[1]}; !slices.Equal(got, want) {
		t.Fatalf("after one came: %v, want %v", got, want)
	}
	w.Names = []string{"", given[3], given[3], "  "}
	if got := w.Team("build"); len(got) != 4 || got[1] != given[3] || got[2] == given[3] || slices.Contains(got, "") {
		t.Fatalf("a name twice: %v", got)
	}
	for range 3 {
		w.Leave("build", 0)
	}
	if w.Hive != nil || w.Names != nil {
		t.Fatalf("an agent alone keeps %+v", w)
	}
}

func TestAnotherOneLeads(t *testing.T) {
	w := &FlowWorker{Hive: []FlowAgent{{Agent: "codex", Model: "gpt"}, {}, {Computer: "mac"}}}
	names := w.Team("build")
	w.Lead("build", 0)
	if w.FlowAgent != (FlowAgent{Agent: "codex", Model: "gpt"}) {
		t.Fatalf("lead %+v", w.FlowAgent)
	}
	run := FlowAgent{Agent: FlowRunAgent}
	if want := []FlowAgent{run, run, {Agent: FlowRunAgent, Computer: "mac"}}; !slices.Equal(w.Hive, want) {
		t.Fatalf("hive %+v", w.Hive)
	}
	if got, want := w.Team("build"), []string{names[1], names[0], names[2], names[3]}; !slices.Equal(got, want) {
		t.Fatalf("team %v, want %v", got, want)
	}
	w.Lead("build", 0)
	if w.FlowAgent != (FlowAgent{}) || w.Hive[0] != (FlowAgent{Agent: "codex", Model: "gpt"}) {
		t.Fatalf("back: %+v", w)
	}
	if got := w.Team("build"); !slices.Equal(got, names) {
		t.Fatalf("back: %v, want %v", got, names)
	}
	same := &FlowWorker{Same: "plan", Hive: []FlowAgent{{Agent: "codex"}}}
	if same.Lead("build", 0); same.Agent != "" || same.Same != "plan" {
		t.Fatalf("a chat that goes on was replaced: %+v", same)
	}
}
