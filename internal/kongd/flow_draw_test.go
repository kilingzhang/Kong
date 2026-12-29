//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// drawnFrom is a small Workflow with places of its own.
func drawnFrom() agentproto.FlowDrawing {
	return agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start", X: 10, Y: 40},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Make the change.", Stage: "build", X: 200, Y: 20},
			{ID: "review", Kind: agentproto.FlowNodeReview, Name: "Review", Work: "Is it right?", X: 500, Y: 20},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done", X: 800, Y: 40},
		},
		Wires: []agentproto.FlowWire{
			{ID: "a", From: "start", Exit: "ok", To: "build"}, {ID: "b", From: "build", Exit: "ok", To: "review"},
			{ID: "c", From: "review", Exit: "ok", To: "end"}, {ID: "d", From: "review", Exit: "no", To: "build"},
		},
	}
}

// files puts empty files into the project.
func (b *flowBench) files(names ...string) {
	b.t.Helper()
	for _, name := range names {
		at := filepath.Join(b.repo, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			b.t.Fatal(err)
		}
		if err := os.WriteFile(at, nil, 0o644); err != nil {
			b.t.Fatal(err)
		}
	}
	runGitTest(b.t, b.repo, "add", ".")
}

// drawCall asks a computer to change a drawing.
func drawCall(b *flowBench, in agentproto.FlowDraw) (out agentproto.FlowDrawn, err error) {
	raw, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.draw", in)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

// The user says what is to happen between two nodes. The model hears where,
// what the user reads on the canvas, and which commands the project has; what
// does not add up goes back to it before the user sees it.
func TestADrawingGetsANodeAtAWord(t *testing.T) {
	b := newFlowBench(t)
	for name, text := range map[string]string{
		"Makefile":  "VERSION := 1\n.PHONY: test\ntest: build\n\tgo test ./...\nlint:\n\tgo vet\n",
		"AGENTS.md": "Run the tests before you commit.\n",
	} {
		if err := os.WriteFile(filepath.Join(b.repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	in := agentproto.FlowDraw{
		For: agentproto.FlowDrawStep, Words: "跑一遍测试", Wire: "b", Drawing: drawnFrom(), Name: "My way", Keeps: true, ProjectID: b.projectID,
	}
	in.Drawing.Nodes[1].Name, in.Drawing.Nodes[2].Name = "实现", "审查"
	if _, err := drawCall(b, in); err == nil || !strings.Contains(err.Error(), "AI provider") {
		t.Fatalf("without a provider: %v", err)
	}
	m := newModelStub(t, b.hs)

	// The first answer leaves the check without a way in, and goes back.
	check := `{"op": "add", "node": {"id": "tests", "kind": "check", "name": "测试", "holds": [{"kind": "command", "command": "make test", "words": "测试通过"}]}}`
	m.say(`{"ops": [{"op": "unwire", "id": "b"}, `+check+`, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "tests"}}, {"op": "wire", "wire": {"from": "tests", "exit": "ok", "to": "review"}}, {"op": "wire", "wire": {"from": "tests", "exit": "no", "to": "build"}}], "say": "**审查**之前先跑一遍测试，没过就回到实现。"}`,
		`{"ops": [`+check+`], "say": "x"}`)
	got, err := drawCall(b, in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Say != "审查之前先跑一遍测试，没过就回到实现。" || len(got.Ops) != 5 || len(got.Drawing.Marks()) != 0 {
		t.Fatalf("drew %+v", got)
	}
	n, ok := got.Drawing.Node("tests")
	if review, _ := got.Drawing.Node("review"); !ok || n.X <= 200 || review.X <= n.X {
		t.Fatalf("the new node stands at %v, the one behind it at %v", n.X, review.X)
	}
	for _, want := range []string{
		"make test", "make lint", "Run the tests before you commit.", `THE PROJECT "Game"`, `between "实现" and "审查"`, "跑一遍测试",
		"could not be used: with it the drawing does not add up",
	} {
		if !strings.Contains(m.asked, want) {
			t.Errorf("the model was not told %q:\n%s", want, m.asked)
		}
	}
	if strings.Contains(m.asked, "make VERSION") {
		t.Error("a variable of the Makefile is told as a command")
	}
}

// The words are about one node: it keeps what the model did not speak of, a
// rule that cannot be read goes back, and the model may ask instead.
func TestANodeChangesAtAWord(t *testing.T) {
	b := newFlowBench(t)
	m := newModelStub(t, b.hs)

	in := agentproto.FlowDraw{For: agentproto.FlowDrawChange, Words: "Look at the phone layout too.", Node: "review", Drawing: drawnFrom()}
	m.say(`{"ops": [{"op": "set", "node": {"id": "review", "work": "Is it right, on the phone too?"}}], "say": "Review looks at the phone layout too."}`)
	got, err := drawCall(b, in)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := got.Drawing.Node("review"); n.Work != "Is it right, on the phone too?" || n.Name != "Review" || n.Kind != agentproto.FlowNodeReview || n.X != 500 {
		t.Fatalf("the node is %+v", n)
	}
	if !strings.Contains(m.asked, `They stand at the node review, which they read as "Review"`) || strings.Contains(m.asked, "THE PROJECT") {
		t.Fatalf("the model was asked:\n%s", m.asked)
	}

	// null takes a field away, and a semicolon behind a rule goes.
	in.For, in.Words, in.Drawing.Nodes[2].Stage = agentproto.FlowDrawNeeded, "Only when code changed.", "test"
	m.say(`{"ops": [{"op": "set", "node": {"id": "review", "stage": null, "needed": {"kind": "rule", "words": "Only when code changed", "rule": "files.some(f => !f.endsWith('.md'));"}}}], "say": "Review runs only when code changed."}`,
		`{"ops": [{"op": "set", "node": {"id": "review", "needed": {"kind": "rule", "words": "x", "rule": "files.some("}}}], "say": "x"}`)
	if got, err = drawCall(b, in); err != nil {
		t.Fatal(err)
	}
	if n, _ := got.Drawing.Node("review"); n.Needed == nil || n.Needed.Rule != "files.some(f => !f.endsWith('.md'))" || n.Stage != "" || n.Work == "" {
		t.Fatalf("the node is %+v", n)
	}

	in.For, in.Words = agentproto.FlowDrawHolds, "Our release check passes."
	m.say(`{"ops": [], "say": "Which command is your release check?"}`)
	if got, err = drawCall(b, in); err != nil || len(got.Ops) != 0 || got.Say != "Which command is your release check?" || len(got.Drawing.Nodes) != 4 {
		t.Fatalf("asked back: %+v, %v", got, err)
	}

	// A word that no drawing knows is refused, and so is a call about nothing.
	in.For = agentproto.FlowDrawChange
	m.say(`{"ops": [{"op": "set", "node": {"id": "review", "task": "x"}}], "say": "x"}`)
	if _, err = drawCall(b, in); err == nil || !strings.Contains(err.Error(), "no change that can be used") || !strings.Contains(m.asked, `unknown field "task"`) {
		t.Fatalf("an unknown word: %v\n%s", err, m.asked)
	}
	for _, bad := range []agentproto.FlowDraw{
		{For: agentproto.FlowDrawChange, Drawing: drawnFrom()},
		{For: agentproto.FlowDrawChange, Words: "x", Node: "nobody", Drawing: drawnFrom()},
		{For: agentproto.FlowDrawStep, Words: "x", Wire: "nowhere", Drawing: drawnFrom()},
		{For: "dance", Words: "x", Drawing: drawnFrom()},
	} {
		if _, err := drawCall(b, bad); err == nil {
			t.Errorf("%+v was drawn", bad)
		}
	}
}

// What does not add up is put right without a word, all of it, and a run is
// kept as a Workflow with a name.
func TestADrawingIsMendedAndARunIsKept(t *testing.T) {
	b := newFlowBench(t)
	m := newModelStub(t, b.hs)
	broken := drawnFrom()
	broken.Wires = broken.Wires[:2]
	in := agentproto.FlowDraw{For: agentproto.FlowDrawMend, Language: "zh-Hans", Drawing: broken}
	m.say(`{"ops": [{"op": "wire", "wire": {"from": "review", "exit": "ok", "to": "end"}}], "say": "审查通过后就结束。"}`, `{"ops": [], "say": "x"}`)
	got, err := drawCall(b, in)
	if err != nil || len(got.Drawing.Marks()) != 0 {
		t.Fatalf("mended: %+v, %v", got, err)
	}
	if !strings.Contains(m.asked, "WHAT DOES NOT ADD UP") || !strings.Contains(m.asked, "zh-Hans") {
		t.Fatalf("the model was asked:\n%s", m.asked)
	}

	in = agentproto.FlowDraw{For: agentproto.FlowDrawKeep, Drawing: drawnFrom()}
	m.say(`{"ops": [], "say": "Kept.", "name": "Fix and look", "about": "A small fix, reviewed"}`, `{"ops": [], "say": "Kept."}`)
	if got, err = drawCall(b, in); err != nil || got.Name != "Fix and look" || got.About != "A small fix, reviewed" {
		t.Fatalf("kept: %+v, %v", got, err)
	}
}

// What the user put in a moment ago is not put right by taking it out. A step
// goes into the way, and where the ways of a Branch lead they are asked. What
// they answer is done, also when it is to go.
func TestARepairKeepsWhatTheUserMade(t *testing.T) {
	b := newFlowBench(t)
	m := newModelStub(t, b.hs)
	with := func(n agentproto.FlowNode) agentproto.FlowDraw {
		d := drawnFrom()
		d.Nodes = append(d.Nodes, n)
		return agentproto.FlowDraw{For: agentproto.FlowDrawMend, Drawing: d}
	}
	between := `{"ops": [{"op": "unwire", "id": "b"}, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "log"}}, {"op": "wire", "wire": {"from": "log", "exit": "ok", "to": "review"}}], "say": "Changelog comes after Build."}`
	step := with(agentproto.FlowNode{ID: "log", Kind: agentproto.FlowNodeAgent, Name: "Changelog", Work: "Write the changelog."})
	for bad, why := range map[string]string{
		`{"ops": [{"op": "remove", "id": "log"}], "say": "Took it out."}`: "takes the node log out",
		`{"ops": [{"op": "off", "id": "log"}], "say": "Left it out."}`:    "",
		`{"ops": [{"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "log"}}, {"op": "wire", "wire": {"from": "log", "exit": "ok", "to": "end"}}], "say": "It runs beside."}`: "beside the way",
		`{"ops": [{"op": "unwire", "id": "b"}, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "log"}}], "say": "It ends there."}`:                                         "",
		`{"ops": [], "say": "All is well."}`: "say asks nothing",
	} {
		m.say(between, bad)
		got, err := drawCall(b, step)
		if err != nil || got.Say != "Changelog comes after Build." || len(got.Drawing.Marks()) != 0 {
			t.Errorf("after %s: %+v, %v", bad, got, err)
		}
		if !strings.Contains(m.asked, "could not be used") || !strings.Contains(m.asked, why) {
			t.Errorf("%s was not sent back for %q", bad, why)
		}
	}

	// Where two ways run side by side it may stand in one of them.
	both := step
	both.Drawing = step.Drawing.Clone()
	both.Drawing.Nodes = append(both.Drawing.Nodes, agentproto.FlowNode{ID: "look", Kind: agentproto.FlowNodeReview, Name: "Look", Work: "Look at it."})
	both.Drawing.Wires = append(both.Drawing.Wires, agentproto.FlowWire{ID: "two", From: "build", Exit: agentproto.FlowExitOK, To: "look"}, agentproto.FlowWire{ID: "on", From: "look", Exit: agentproto.FlowExitOK, To: "end"})
	m.say(between)
	if got, err := drawCall(b, both); err != nil || got.Say != "Changelog comes after Build." {
		t.Fatalf("in one of two ways: %+v, %v", got, err)
	}

	branch := with(agentproto.FlowNode{ID: "which", Kind: agentproto.FlowNodeBranch, Name: "Which way", Rule: &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Words: "Many files changed", Rule: "files.length > 3"},
		Exits: []agentproto.FlowExit{{ID: "yes", Name: "Yes"}, {ID: "otherwise", Name: "Otherwise"}}})
	ways := `{"ops": [{"op": "unwire", "id": "b"}, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "which"}}, {"op": "wire", "wire": {"from": "which", "exit": "yes", "to": "review"}}, {"op": "wire", "wire": {"from": "which", "exit": "otherwise", "to": "end"}}], "say": "Few files skip the review."}`
	m.say(`{"ops": [], "say": "Should few files skip Review?"}`, ways)
	got, err := drawCall(b, branch)
	if err != nil || len(got.Ops) != 0 || got.Say != "Should few files skip Review?" {
		t.Fatalf("a Branch that leads nowhere: %+v, %v", got, err)
	}
	branch.Words = "(Should few files skip Review?)\nyes"
	m.say(ways)
	if got, err = drawCall(b, branch); err != nil || got.Say != "Few files skip the review." || len(got.Drawing.Marks()) != 0 {
		t.Fatalf("after the answer: %+v, %v", got, err)
	}
	branch.Words = "(Should few files skip Review?)\nno, delete it"
	m.say(`{"ops": [{"op": "remove", "id": "which"}], "say": "Which way is gone."}`)
	if got, err = drawCall(b, branch); err != nil || len(got.Drawing.Nodes) != len(drawnFrom().Nodes) {
		t.Fatalf("after they said it is to go: %+v, %v", got, err)
	}
}

// A way that the user cut in two is joined where it was cut. A real model led
// the loose end back in at an earlier node, so that a review ran beside the
// question it was to come before.
func TestARepairJoinsAWayThatWasCut(t *testing.T) {
	b := newFlowBench(t)
	m := newModelStub(t, b.hs)
	d := drawnFrom()
	d.Nodes = append(d.Nodes, agentproto.FlowNode{ID: "ask", Kind: agentproto.FlowNodeAsk, Name: "You decide", Work: "Is it good?"})
	d.Wires[2].To = "ask"
	d.Wires = append(d.Wires, agentproto.FlowWire{ID: "e", From: "ask", Exit: agentproto.FlowExitOK, To: "end"}, agentproto.FlowWire{ID: "f", From: "ask", Exit: agentproto.FlowExitNo, To: "build"})
	d.Wires = append(d.Wires[:2:2], d.Wires[3:]...) // the way from Review to the question
	joined := `{"ops": [{"op": "wire", "wire": {"from": "review", "exit": "ok", "to": "ask"}}], "say": "Review leads to your question again."}`
	for bad, why := range map[string]string{
		`{"ops": [{"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "ask"}}], "say": "Build leads to the question."}`:                                                                      "still nothing comes behind",
		`{"ops": [{"op": "wire", "wire": {"from": "review", "exit": "ok", "to": "ask"}}, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "ask"}}], "say": "Both lead to the question."}`: "side by side",
	} {
		m.say(joined, bad)
		got, err := drawCall(b, agentproto.FlowDraw{For: agentproto.FlowDrawMend, Drawing: d})
		if err != nil || got.Say != "Review leads to your question again." || len(got.Drawing.Marks()) != 0 {
			t.Errorf("after %s: %+v, %v", bad, got, err)
		}
		if !strings.Contains(m.asked, "cut in two") || !strings.Contains(m.asked, why) {
			t.Errorf("%s was not sent back for %q: %s", bad, why, m.asked)
		}
	}
}

// A sentence makes a whole node of the user's own.
func TestANodeOfTheUsersOwnIsWrittenFromASentence(t *testing.T) {
	b := newFlowBench(t)
	write := func(in agentproto.FlowWrite) (agentproto.FlowWritten, error) {
		raw, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.write", in)
		var out agentproto.FlowWriteOutput
		if err == nil {
			err = json.Unmarshal(raw, &out)
		}
		return out.Written, err
	}
	m := newModelStub(t, b.hs)
	js := "```js\nconst out = await kong.run(\"git tag v\" + flow.fields.version);\nreturn { exit: out.ok ? \"\" : \"no\" };\n```\nGRANTS: {\"commands\": [\"git tag *\"]}"
	m.say("```json\n{\"name\": \"Tag it\", \"about\": \"Puts a tag on the commit.\", \"mark\": \"star\", \"fields\": [{\"id\": \"version\", \"label\": \"\"}], \"exits\": [{\"id\": \"no\", \"name\": \"Failed\"}, {\"id\": \"there\", \"name\": \"Is there\"}]}\n```\n"+js,
		js, "{\"name\": \"\"}\n"+js, js)
	if got, err := write(agentproto.FlowWrite{Words: "Tag the commit with a version."}); err == nil {
		t.Fatalf("three useless answers were taken: %+v", got)
	}
	got, err := write(agentproto.FlowWrite{Words: "Tag the commit with a version."})
	if err != nil || got.Kind == nil {
		t.Fatalf("%+v, %v", got, err)
	}
	k := *got.Kind
	if k.Name != "Tag it" || k.About != "Puts a tag on the commit" || k.Mark != "code" || len(k.Fields) != 1 || k.Fields[0].Label != "version" || len(k.Exits) != 1 || k.Exits[0].ID != "there" {
		t.Fatalf("the kind is %+v", k)
	}
	if k.Script.Words != "Tag the commit with a version." || !strings.HasPrefix(k.Script.Code, "const out") || !slices.Equal(k.Script.Grants.Commands, []string{"git tag *"}) {
		t.Fatalf("its script is %+v", k.Script)
	}
	// A key to every address is asked about once, and a name that no script has
	// goes back until it is right.
	post := func(body, host string) string {
		return "```json\n{\"name\": \"Tell them\", \"fields\": [{\"id\": \"hook\", \"label\": \"Address\"}]}\n```\n```js\nconst r = await kong.fetch(flow.fields.hook, {method: \"POST\", body: " + body + "});\nreturn { exit: r.ok ? \"\" : \"no\" };\n```\nGRANTS: {\"addresses\": [\"" + host + "\"]}"
	}
	m.say(post("flow.before", "hooks.slack.com"), post("flow.before", "*"), post("flow.text", "hooks.slack.com"))
	if got, err = write(agentproto.FlowWrite{Words: "Say it in Slack."}); err != nil || !slices.Equal(got.Kind.Script.Grants.Addresses, []string{"hooks.slack.com"}) || !strings.Contains(got.Kind.Script.Code, "flow.before") {
		t.Fatalf("%+v, %v", got.Kind, err)
	}
	if !strings.Contains(m.asked, "flow has no text") {
		t.Fatalf("the model was not told of a name there is none of:\n%s", m.asked)
	}
	m.say(post("flow.before", "*"))
	if got, err = write(agentproto.FlowWrite{Words: "Send it to an address."}); err != nil || !slices.Equal(got.Kind.Script.Grants.Addresses, []string{"*"}) || !strings.Contains(m.asked, "open every address") {
		t.Fatalf("%+v, %v", got.Kind, err)
	}
	m.say("```json\n{\"name\": \"Tag it\", \"about\": \"Puts a tag on the commit.\", \"fields\": [{\"id\": \"version\"}]}\n```\n" + js)

	// One that is there is changed, and stays the one it is.
	k.ID, k.Version = "kind_1", 3
	if got, err = write(agentproto.FlowWrite{Words: "Push it too.", Own: &k}); err != nil || got.Kind.ID != "kind_1" || got.Kind.Version != 3 {
		t.Fatalf("%+v, %v", got.Kind, err)
	}
	if !strings.Contains(m.asked, "THE NODE AS IT IS NOW") || !strings.Contains(m.asked, "git tag v") {
		t.Fatalf("the model was asked:\n%s", m.asked)
	}
}

// What a model makes up goes back to it: an agent there is none of, a model that
// nobody named, and a rule that says the same whatever happens. A wire that is
// there is not drawn twice.
func TestWhatAModelMakesUpGoesBack(t *testing.T) {
	b := newFlowBench(t)
	m := newModelStub(t, b.hs)
	ask := agentproto.FlowDraw{For: agentproto.FlowDrawChange, Words: "let Codex look at it", Node: "review", Drawing: drawnFrom()}
	who := func(who string) string {
		return `{"ops": [{"op": "set", "node": {"id": "review", "who": ` + who + `}}], "say": "Codex reviews now."}`
	}
	for _, c := range []struct{ name, first, told string }{
		{"agent", who(`{"agent": "reviewer"}`), `there is no agent "reviewer"`},
		{"model", who(`{"agent": "codex", "model": "gpt-6"}`), `the person named no model "gpt-6"`},
		{"rule", `{"ops": [{"op": "set", "node": {"id": "review", "holds": [{"kind": "rule", "words": "It is clean", "rule": "false"}]}}], "say": "x"}`, "the same whatever happens"},
	} {
		m.say(who(`{"agent": "codex"}`), c.first)
		got, err := drawCall(b, ask)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if n, _ := got.Drawing.Node("review"); n.Who == nil || n.Who.Agent != "codex" || n.Who.Model != "" {
			t.Errorf("%s: the node is done by %+v", c.name, n.Who)
		}
		if !strings.Contains(m.asked, c.told) {
			t.Errorf("%s: the model was not told %q", c.name, c.told)
		}
	}

	ask.Words = "let opus look at it"
	m.say(who(`{"agent": "codex", "model": "claude-opus-5-5"}`))
	if got, err := drawCall(b, ask); err != nil {
		t.Fatal(err)
	} else if n, _ := got.Drawing.Node("review"); n.Who == nil || n.Who.Model != "claude-opus-5-5" {
		t.Errorf("a model that was named is left out: %+v", n.Who)
	}

	broken := drawnFrom()
	broken.Wires = slices.Delete(broken.Wires, 1, 2)
	m.say(`{"ops": [{"op": "wire", "wire": {"from": "start", "exit": "ok", "to": "build"}}, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "review"}}], "say": "Build leads to Review again."}`)
	got, err := drawCall(b, agentproto.FlowDraw{For: agentproto.FlowDrawMend, Drawing: broken})
	if err != nil || len(got.Ops) != 1 || len(got.Drawing.Wires) != 4 {
		t.Fatalf("mended with %+v: %v", got.Ops, err)
	}
}

// A question costs the user a turn, and a guess a wrong Workflow. A model that
// asks what a condition means looks once more, and so does one that adds no node
// for what is to happen, or takes another out for it. What a new step is may be
// asked at once.
func TestAModelLooksOnceMore(t *testing.T) {
	b := newFlowBench(t)
	m := newModelStub(t, b.hs)
	holds := `{"ops": [{"op": "set", "node": {"id": "review", "work": "Is it right, and is nothing in it suspicious?"}}], "say": "Review looks for that."}`
	step := `{"ops": [{"op": "unwire", "id": "b"}, {"op": "add", "node": {"id": "tell", "kind": "agent", "name": "Tell them", "work": "Say how it went."}}, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "tell"}}, {"op": "wire", "wire": {"from": "tell", "exit": "ok", "to": "review"}}], "say": "They are told."}`
	question := `{"ops": [], "say": "What do you mean?"}`
	script := func(code, grants string) string {
		return `{"ops": [{"op": "unwire", "id": "b"}, {"op": "add", "node": {"id": "send", "kind": "script", "name": "Send it", "script": {"words": "Send it.", "code": "` + code + `", "grants": ` + grants + `}}}, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "send"}}, {"op": "wire", "wire": {"from": "send", "exit": "ok", "to": "review"}}], "say": "It is sent."}`
	}
	for _, c := range []struct {
		name, about, first, then, told string
		say                            string
	}{
		{"a condition", agentproto.FlowDrawHolds, question, holds, "take in its ordinary meaning", "Review looks for that."},
		{"a step that is none", agentproto.FlowDrawStep, `{"ops": [{"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "end"}}], "say": "It is done after Build."}`, step, "it adds no node that does that", "They are told."},
		{"a step for another", agentproto.FlowDrawStep, `{"ops": [{"op": "remove", "id": "review"}, {"op": "add", "node": {"id": "tell", "kind": "agent", "name": "Tell them", "work": "Say it."}}, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "tell"}}, {"op": "wire", "wire": {"from": "tell", "exit": "ok", "to": "end"}}], "say": "They are told, and it is done."}`, step, "it takes a node out that was there", "They are told."},
		{"a step that changes another", agentproto.FlowDrawStep, strings.Replace(step, `{"ops": [`, `{"ops": [{"op": "set", "node": {"id": "review", "work": "Review it and send it out."}}, `, 1), step, "it changes what a node does that was there", "They are told."},
		{"a release nobody spoke of", agentproto.FlowDrawStep, script(`await kong.run('git push', {once: true})`, `{"commands": ["git push"]}`), step, "cannot be taken back", "They are told."},
		{"an address nobody gave", agentproto.FlowDrawStep, script(`await kong.fetch('https://hooks.slack.com/services/T0', {method: 'POST', body: flow.before})`, `{"addresses": ["hooks.slack.com"]}`), step, "the address https://hooks.slack.com/services/T0, which they did not give", "They are told."},
		{"a field of no kind", agentproto.FlowDrawStep, script(`return flow.fields.hook`, `{}`), step, "flow has no fields", "They are told."},
		{"a way to itself", agentproto.FlowDrawStep, strings.Replace(step, `"to": "review"`, `"to": "tell"`, 1), step, "would lead to itself", "They are told."},
		{"a step", agentproto.FlowDrawStep, question, "", "", "What do you mean?"},
	} {
		m.asked = ""
		if c.then == "" {
			m.say(c.first)
		} else {
			m.say(c.then, c.first)
		}
		got, err := drawCall(b, agentproto.FlowDraw{For: c.about, Words: "send it out", Node: map[bool]string{true: "review", false: "build"}[c.about == agentproto.FlowDrawHolds], Drawing: drawnFrom()})
		if err != nil || got.Say != c.say {
			t.Errorf("%s: it says %q: %v", c.name, got.Say, err)
		}
		if again := strings.Contains(m.asked, "could not be used"); again != (c.then != "") || !strings.Contains(m.asked, c.told) {
			t.Errorf("%s: the model was asked:\n%s", c.name, m.asked)
		}
	}
}

// A rule about files is held against the files of the project. One that picks
// none goes back once, one whose words leave open what they mean is shown with
// what it picks, and trying a rule says the same.
func TestARuleSaysWhichFilesItMeans(t *testing.T) {
	b := newFlowBench(t)
	b.files("net/a.go", "net/b.go", "ui/a.go", "ui/net.css", "docs/net.md")
	m := newModelStub(t, b.hs)
	node := agentproto.FlowNode{
		ID: "sort", Kind: agentproto.FlowNodeBranch, Name: "Network?",
		Exits: []agentproto.FlowExit{{ID: "yes", Name: "Yes"}, {ID: "otherwise", Name: "Otherwise"}},
		Rule:  &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Words: "the network code changed"},
	}
	write := func() string {
		t.Helper()
		var out agentproto.FlowWriteOutput
		callInto(t, b.ctx, b.hs.rpc, "agent.flow.write", agentproto.FlowWrite{Node: node, Cond: agentproto.FlowCondRule, ProjectID: b.projectID}, &out)
		return out.Written.Rule
	}
	rule := func(re, example, gives string) string {
		return "```js\nfiles.some(f => " + re + ".test(f)) ? \"yes\" : \"otherwise\"\n```\nCASES: [{\"knows\": {\"files\": [\"" + example + "\"]}, \"gives\": \"" + gives + "\"}, {\"knows\": {}, \"gives\": \"otherwise\"}]"
	}
	m.say(rule(`/^net\//`, "net/a.go", "yes"), rule(`/^network\//`, "network/a.go", "yes"))
	if got := write(); !strings.Contains(got, `/^net\//`) || !strings.Contains(m.asked, "not one file of the project") {
		t.Fatalf("the rule is %s, and the model was asked:\n%s", got, m.asked)
	}
	m.say(rule(`/net/`, "ui/net.css", "otherwise"))
	vague := write()
	if !strings.Contains(vague, "/net/") {
		t.Fatalf("words that leave it open came to %q", vague)
	}
	var out agentproto.FlowTryOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.try", agentproto.FlowTry{Template: flow.BuiltInDevelopment, Node: "review", ProjectID: b.projectID, Cond: agentproto.FlowCondRule, Rule: vague}, &out)
	if p := out.Tried.Picks; p == nil || p.Files != 4 || p.Project != "Game" || !slices.Equal(p.Places, []string{"net/", "docs/", "ui/net.css"}) {
		t.Fatalf("the rule picks %+v", p)
	}
}

// Words that no rule can tell are not made into one: the model says why, and a
// node that can takes the place of the old one, with its wires.
func TestAJudgementTakesThePlaceOfARule(t *testing.T) {
	b := newFlowBench(t)
	b.files("ui/list.go", "ui/list_test.go")
	m := newModelStub(t, b.hs)
	branch := agentproto.FlowNode{
		ID: "sort", Kind: agentproto.FlowNodeBranch, Name: "Good?", Stage: "test",
		Exits: []agentproto.FlowExit{{ID: "yes", Name: "Yes"}, {ID: "otherwise", Name: "Otherwise"}},
		Rule:  &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Words: "the code is good"},
	}
	write := func() (agentproto.FlowWritten, error) {
		raw, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.write", agentproto.FlowWrite{Node: branch, Cond: agentproto.FlowCondRule, Language: "en", ProjectID: b.projectID})
		var out agentproto.FlowWriteOutput
		if err == nil {
			err = json.Unmarshal(raw, &out)
		}
		return out.Written, err
	}
	m.say("CANNOT: Whether code is good is a judgement, and a review makes it.\n")
	if got, err := write(); err != nil || got.Cannot != "Whether code is good is a judgement, and a review makes it." || got.Rule != "" {
		t.Fatalf("what no rule can tell came to %+v: %v", got, err)
	}
	if !strings.Contains(m.asked, "at the top: 1 files, .txt") || !strings.Contains(m.asked, "speaks the language en") {
		t.Fatalf("the model was asked:\n%s", m.asked)
	}

	// A rule that does not do what the model says the words mean goes back.
	branch.Rule.Words = "a test changed"
	cases := "\nCASES: [{\"knows\": {\"files\": [\"ui/list_test.go\"]}, \"gives\": \"yes\"}, {\"knows\": {\"files\": [\"ui/list.go\"]}, \"gives\": \"otherwise\"}, {\"knows\": {}, \"gives\": \"otherwise\"}]"
	right := `files.some(f => /_test\.go$/.test(f)) ? "yes" : "otherwise"`
	m.say("```js\n"+right+"\n```"+cases, "```js\nfiles.some(f => /\\btest\\b/.test(f)) ? \"yes\" : \"otherwise\"\n```"+cases)
	if got, err := write(); err != nil || got.Rule != right {
		t.Fatalf("the rule is %+v: %v", got, err)
	}
	if want := `for {"files":["ui/list_test.go"]} the rule gives "otherwise", and your example says "yes"`; !strings.Contains(m.asked, want) {
		t.Fatalf("the model was not told %q:\n%s", want, m.asked)
	}

	// A script is granted what its code uses, and one that is a function nobody
	// calls, or that names no command for the one it runs, goes back.
	script := "const now = await kong.files.read(\"VERSION\");\nconst out = await kong.run(\"git tag\");\nreturn { text: now + out.output };"
	node := agentproto.FlowNode{ID: "tag", Kind: agentproto.FlowNodeScript, Name: "Tag", Script: &agentproto.FlowScript{Words: "Say the version and the tags."}}
	for told, first := range map[string]string{
		"one function that nothing calls": "```js\nasync function main(flow, kong) {\n" + script + "\n}\n```\nGRANTS: {\"commands\": [\"git tag\"]}",
		"its grants name no commands":     "```js\n" + script + "\n```\nGRANTS: {\"files\": true}",
		`the exit "none"`:                 "```js\nconst out = await kong.run(\"git tag\");\nreturn { exit: out.output === \"\" ? \"none\" : \"\" };\n```\nGRANTS: {\"commands\": [\"git tag\"]}",
	} {
		m.say("```js\n"+script+"\n```\nGRANTS: {\"commands\": [\"git tag\"], \"tell\": true}", first)
		raw, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.write", agentproto.FlowWrite{Node: node, Script: true})
		var out agentproto.FlowWriteOutput
		if err == nil {
			err = json.Unmarshal(raw, &out)
		}
		if s := out.Written.Script; err != nil || s == nil || s.Code != script || !s.Grants.Files || s.Grants.Tell || !slices.Equal(s.Grants.Commands, []string{"git tag"}) {
			t.Fatalf("the script is %+v: %v", out.Written, err)
		}
		if !strings.Contains(m.asked, told) {
			t.Errorf("the model was not told %q:\n%s", told, m.asked)
		}
	}

	// The first answer keeps the kind, and goes back.
	d := drawnFrom()
	branch.X, branch.Y = 40, 60
	d.Nodes = append(d.Nodes, branch)
	for i := range d.Wires {
		if d.Wires[i].ID == "b" {
			d.Wires[i].To = "sort"
		}
	}
	d.Wires = append(d.Wires, agentproto.FlowWire{ID: "y", From: "sort", Exit: "yes", To: "review"}, agentproto.FlowWire{ID: "z", From: "sort", Exit: "otherwise", To: "build"})
	m.say(`{"ops": [{"op": "set", "node": {"id": "sort", "kind": "review", "name": "Is it good?", "work": "Judge whether the code is good."}}], "say": "A review judges it now."}`,
		`{"ops": [{"op": "set", "node": {"id": "sort", "name": "Is it good?"}}], "say": "x"}`)
	got, err := drawCall(b, agentproto.FlowDraw{For: agentproto.FlowDrawJudge, Node: "sort", Words: "the code is good", Drawing: d})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.asked, "is still a branch") {
		t.Errorf("the model was not told what was wrong:\n%s", m.asked)
	}
	n, ok := got.Drawing.Node("review-1")
	if _, there := got.Drawing.Node("sort"); there || !ok || n.Kind != agentproto.FlowNodeReview || n.Rule != nil || len(n.Exits) != 0 || n.X != 40 || n.Stage != "test" {
		t.Fatalf("in the place of the rule stands %+v", n)
	}
	var ways []string
	for _, w := range got.Drawing.Wires {
		if w.From == "review-1" || w.To == "review-1" {
			ways = append(ways, w.From+"."+w.Exit+">"+w.To)
		}
	}
	if slices.Sort(ways); !slices.Equal(ways, []string{"build.ok>review-1", "review-1.no>build", "review-1.ok>review"}) {
		t.Fatalf("its wires are %v", ways)
	}
}
