//go:build !ios && !android

package workflows

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// kind is the one kind of node the computer keeps for the user.
func (s *screen) kind() agentproto.FlowKind {
	s.t.Helper()
	menu := s.app.homes[devRemote].menu()
	if len(menu) != 1 {
		s.t.Fatalf("the computer keeps %d kinds of node", len(menu))
	}
	return menu[0]
}

// lastField writes into the last field with a name: that of a sheet, which
// lies over the page.
func (s *screen) lastField(name, text string) {
	s.t.Helper()
	n := 0
	for _, a := range s.AccessAll() {
		if a.Role == ui.RoleTextField && a.Name == name && a.Bounds.W > 0 {
			n++
		}
	}
	if n == 0 {
		s.t.Fatalf("no field named %q, texts=%q", name, s.Texts())
	}
	s.writeAt(name, n-1, text)
}

// A node of the user's own is made from the menu of kinds: the user says what
// it is to do, the code is written and tried in a sheet, and it is kept
// under a name with a mark, fields, and exits. From then on it stands first
// in the menu, a node of it is filled in in its panel, and changing the kind
// changes every node of it.
func TestANodeOfTheUsersOwn(t *testing.T) {
	a := newFakeApp()
	// A window tall enough that the whole sheet shows without scrolling.
	s := showOwn(t, a, flow.BuiltInReport, 1280, 1400)
	b := func() *board { return s.ctl.board }
	node := func(id string) agentproto.FlowNode {
		t.Helper()
		n := b().node(id)
		if n == nil {
			t.Fatalf("the canvas has no node %q", id)
		}
		return n.FlowNode
	}
	st := func() *ownState { return &s.ctl.own }

	// The menu of kinds ends with making one. That opens a sheet with the
	// sentence as what the node is to do, and puts nothing on the canvas yet.
	s.press(tx.FlowAddNode())
	s.has(tx.FlowOwnMake())
	s.Type("Tag the build for its channel")
	s.press(tx.FlowOwnMake())
	if calls := a.takeCalls(); len(calls) != 0 || !st().open || b().menu != nil || b().node("script-1") != nil {
		t.Fatalf("making a kind called %v, the sheet is open: %v", calls, st().open)
	}
	s.has(tx.FlowOwnTitle())
	if got := s.field(tx.FlowPanelScript()); got != "Tag the build for its channel" {
		t.Fatalf("the sheet says the node is to do %q", got)
	}
	// What is written in a field of the sheet stays as it is written until
	// the field is left: the space after a word is still there when the user
	// types the next one.
	s.lastField(tx.FlowPanelScript(), "Tag the build ")
	s.Type("for its channel")
	s.settle()
	if got := s.field(tx.FlowPanelScript()); got != "Tag the build for its channel" {
		t.Fatalf("written in two goes, the field holds %q", got)
	}

	// It is not kept without a name, nor without code.
	s.press(tx.FlowOwnKeep())
	s.has(tx.FlowOwnNoName())
	s.lastField(tx.FlowFieldName(), "Tag build")
	s.hasNot(tx.FlowOwnNoName())
	s.press(tx.FlowOwnKeep())
	s.has(tx.FlowOwnNoCode())
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("a kind without code called %v", calls)
	}

	// Its fields: one of a few choices, a switch, and a line. The first is
	// named in the user's language and gets an ID a script can read.
	s.press(tx.FlowOwnFieldAdd())
	s.write(tx.FlowOwnFieldLabel(), "Channel")
	a.pick(t, "flows-own-field-1", tx.FlowOwnFieldChoice())
	s.settle()
	s.write(tx.FlowOwnFieldOptions(), "beta, stable，beta")
	s.press(tx.FlowOwnFieldAdd())
	s.writeAt(tx.FlowOwnFieldLabel(), 1, "试运行")
	a.pick(t, "flows-own-field-2", tx.FlowOwnFieldSwitch())
	s.settle()
	s.press(tx.FlowOwnFieldAdd())
	s.writeAt(tx.FlowOwnFieldLabel(), 2, "Note")
	s.write(tx.FlowOwnFieldFirst(), "none")
	s.press(tx.FlowOwnFieldAdd()) // one that is never named is not kept
	want := []agentproto.FlowField{
		{ID: "channel", Label: "Channel", Kind: agentproto.FlowFieldChoice, Options: []string{"beta", "stable"}, Default: "beta"},
		{ID: "field", Label: "试运行", Kind: agentproto.FlowFieldSwitch},
		{ID: "note", Label: "Note", Default: "none"},
	}
	if got := st().defs(); len(got) != 3 || !slices.EqualFunc(got, want, func(a, b agentproto.FlowField) bool {
		return a.ID == b.ID && a.Label == b.Label && a.Kind == b.Kind && slices.Equal(a.Options, b.Options) && a.Default == b.Default
	}) {
		t.Fatalf("the fields are %+v", got)
	}

	// The code is written from the words by the computer's model, which is
	// told the fields. The sheet keeps it: no Workflow changes.
	code := "await kong.run(\"git tag \" + flow.fields.channel);\nreturn { text: flow.fields.channel };"
	a.written = agentproto.FlowWritten{Script: &agentproto.FlowScript{Code: code, Grants: agentproto.FlowGrants{Commands: []string{"git tag *"}}}}
	s.press(tx.FlowWriteCode())
	calls := a.takeCalls()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], `write {"template":"wf_1"`) || !strings.Contains(calls[0], `"fields":[{"id":"channel","label":"Channel","kind":"choice","options":["beta","stable"],"default":"beta"}`) {
		t.Fatalf("writing the code called %v", calls)
	}
	s.has(tx.FlowGrantCommand(), "git tag *")
	s.hasNot(tx.FlowOwnNoCode()) // what was missing is there now

	// A choice with nothing to choose from is not kept either.
	s.write(tx.FlowOwnFieldOptions(), " , ")
	s.press(tx.FlowOwnKeep())
	s.has(tx.FlowOwnNoOptions("Channel"))
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("a choice without choices called %v", calls)
	}
	s.write(tx.FlowOwnFieldOptions(), "beta, stable，beta")
	s.hasNot(tx.FlowOwnNoOptions("Channel"))

	// A mark, and an exit beside the two every script has.
	s.press(tx.FlowOwnMark(3))
	s.write(tx.FlowFieldExit(), "Skipped")
	s.Key(0, ui.KeyEnter)
	s.settle()
	s.lastField(tx.FlowOwnAbout(), "Tags the build")

	// A trial hands the script the fields as they are at first, and the
	// exits it may name.
	a.tried = agentproto.FlowTried{Text: "beta"}
	s.press(tx.FlowTry())
	if got := s.call("try"); !strings.Contains(got, `"node":"~kind"`) || !strings.Contains(got, `"fields":{"channel":"beta","field":"","note":"none"}`) || !strings.Contains(got, `"exits":[{"id":"skipped","name":"Skipped"}]`) {
		t.Fatalf("the trial was asked as %s", got)
	}
	s.shot("own-sheet")

	// Kept: the computer has the kind, and a node of it stands on the canvas
	// where the menu was asked for one, picked, with its fields.
	s.press(tx.FlowOwnKeep())
	calls = a.takeCalls()
	if len(calls) != 2 || !strings.HasPrefix(calls[0], "kind.save ") || !strings.HasPrefix(calls[1], "template.save ") || !strings.Contains(calls[1], changedAdded) || st().open {
		t.Fatalf("keeping the kind called %v", calls)
	}
	k := s.kind()
	if k.Name != "Tag build" || k.About != "Tags the build" || k.Mark != agentproto.FlowKindMarks[2] || k.Script.Code != code || k.Script.Words != "Tag the build for its channel" ||
		len(k.Fields) != 3 || len(k.Exits) != 1 || !slices.Equal(k.Script.Grants.Commands, []string{"git tag *"}) {
		t.Fatalf("the kind is %+v", k)
	}
	n := node("script-1")
	if n.Own != k.ID || n.Name != "Tag build" || n.Script == nil || n.Script.Code != code || n.Fields["channel"] != "beta" || n.Fields["note"] != "none" || len(n.Exits) != 1 || b().sel != "script-1" {
		t.Fatalf("the node is %+v, picked %q", n, b().sel)
	}

	// Its panel is where it is filled in: the choice, the switch, the line.
	s.has(tx.FlowOwnFields(), "Channel", "试运行", "Note", tx.FlowOwnChange())
	s.hasNot(tx.FlowWriteCode()) // the script is the kind's
	a.pick(t, "flows-ownf:script-1:channel", "stable")
	s.settle()
	if got := s.kept(); got != changedField || node("script-1").Fields["channel"] != "stable" {
		t.Fatalf("picking a choice was kept as %q: %+v", got, node("script-1").Fields)
	}
	s.flip("试运行")
	if got := s.kept(); got != changedField || node("script-1").Fields["field"] != agentproto.FlowFieldOn {
		t.Fatalf("the switch was kept as %q: %+v", got, node("script-1").Fields)
	}
	s.write("Note", "first try")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedField || node("script-1").Fields["note"] != "first try" {
		t.Fatalf("the line was kept as %q: %+v", got, node("script-1").Fields)
	}
	s.shot("own-node")

	// The menu of kinds has it first from now on, and a press adds another.
	s.press(tx.FlowPanelClose())
	s.press(tx.FlowAddNode())
	s.has("Tag build", "Tags the build")
	s.shot("own-menu")
	s.press("Tag build")
	if got := s.kept(); got != changedAdded || node("script-2").Own != k.ID || node("script-2").Fields["channel"] != "beta" {
		t.Fatalf("a second node of the kind was kept as %q: %+v", got, node("script-2"))
	}

	// The kind is changed in its sheet, which opens with what it has. Its
	// next version counts for every node of it on the canvas.
	s.press(tx.FlowOwnChange())
	if !st().open || st().name != "Tag build" || len(st().fields) != 3 || st().kind.ID != k.ID {
		t.Fatalf("the sheet of the kind opened with %+v", st())
	}
	// The code stands folded under the words, as in a node's panel.
	s.pressLast(tx.FlowPanelCode())
	if got := s.field(tx.FlowPanelCode()); got != code {
		t.Fatalf("the sheet of the kind has the code %q", got)
	}
	next := "return { text: \"tagged \" + flow.fields.channel };"
	s.write(tx.FlowPanelCode(), next)
	s.press(tx.FlowOwnKeep())
	calls = a.takeCalls()
	if len(calls) != 2 || !strings.HasPrefix(calls[0], `kind.save {"kind":{"id":"`+k.ID) || !strings.Contains(calls[1], changedKind) {
		t.Fatalf("changing the kind called %v", calls)
	}
	if k = s.kind(); k.Version != 2 || node("script-1").Script.Code != next || node("script-2").Script.Code != next || node("script-1").Fields["channel"] != "stable" {
		t.Fatalf("the kind is at version %d; the nodes run %q and %q", k.Version, node("script-1").Script.Code, node("script-2").Script.Code)
	}
	// Keeping it again as it is makes no version of the Workflow.
	s.press(tx.FlowOwnChange())
	s.press(tx.FlowOwnKeep())
	if calls = a.takeCalls(); len(calls) != 1 || !strings.HasPrefix(calls[0], "kind.save ") {
		t.Fatalf("keeping the kind unchanged called %v", calls)
	}

	// A Script node of the canvas is kept as a kind, and becomes a node of
	// it.
	s.press(tx.FlowPanelClose())
	s.press(tx.FlowAddNode())
	s.press(kindName(tx, agentproto.FlowNodeScript))
	a.takeCalls()
	s.write(tx.FlowPanelScript(), "Count the files.")
	a.written = agentproto.FlowWritten{Script: &agentproto.FlowScript{Code: "return { text: \"3\" };"}}
	s.press(tx.FlowWriteCode())
	a.takeCalls()
	s.press(tx.FlowOwnKeepNode())
	if n := st().b.node(draftNode); !st().open || st().into != "script-3" || n == nil || n.Script.Code != "return { text: \"3\" };" || n.Script.Words != "Count the files." {
		t.Fatalf("keeping a Script node opened %+v", st())
	}
	s.lastField(tx.FlowFieldName(), "Count files")
	s.press(tx.FlowOwnKeep())
	calls = a.takeCalls()
	if len(calls) != 2 || !strings.HasPrefix(calls[0], "kind.save ") || !strings.Contains(calls[1], changedKept) {
		t.Fatalf("keeping a Script node called %v", calls)
	}
	counted := node("script-3")
	if counted.Own == "" || counted.Own == k.ID || len(a.homes[devRemote].menu()) != 2 {
		t.Fatalf("the Script node is %+v", counted)
	}
	s.has(tx.FlowOwnChange())

	// Taken out of the menu after a second press. The node keeps its script
	// and is a Script node again.
	s.press(tx.FlowOwnChange())
	s.press(tx.FlowOwnDrop())
	s.has(tx.FlowOwnDropAsk("Count files"))
	if calls = a.takeCalls(); len(calls) != 0 {
		t.Fatalf("asking called %v", calls)
	}
	s.press(tx.FlowOwnDropYes())
	if calls = a.takeCalls(); len(calls) != 1 || calls[0] != `kind.delete {"id":"`+counted.Own+`"}` || st().open {
		t.Fatalf("taking the kind out called %v", calls)
	}
	s.press(tx.FlowAddNode())
	s.hasNot("Count files")
	s.Key(0, ui.KeyEscape)
	s.settle()
	if b().sel != "script-3" {
		s.pressNode("script-3")
	}
	s.has(tx.FlowWriteCode(), tx.FlowOwnKeepNode())
}

// A run shows what the fields of a node of the user's own kind hold, under
// the names its kind gives them.
func TestARunShowsTheFieldsOfANode(t *testing.T) {
	a := newFakeApp()
	home := a.homes[devRemote]
	home.kinds = []agentproto.FlowKind{{
		ID: "kind_1", Name: "Tag build", Mark: "tag", Version: 1, Script: agentproto.FlowScript{Words: "Tag the build.", Code: "return {};"},
		Fields: []agentproto.FlowField{{ID: "channel", Label: "Channel", Kind: agentproto.FlowFieldChoice, Options: []string{"beta", "stable"}}, {ID: "dry", Label: "Dry run", Kind: agentproto.FlowFieldSwitch}},
	}}
	d := released()
	d.Nodes[1] = agentproto.FlowNode{ID: "release", Kind: agentproto.FlowNodeScript, Name: "Tag the beta", Own: "kind_1", Script: &home.kinds[0].Script,
		Fields: map[string]string{"channel": "stable", "dry": agentproto.FlowFieldOn, "left": "over"}}
	home.start("run-1", agentproto.FlowStart{Name: "Ship 0.3", Wanted: "Ship 0.3", Drawing: d, Project: kongProject, Folder: "/work/kong-wf", Worktree: true}, play("release"))
	s := showPage(t, a, 1280, 800)
	b := s.ctl.board
	d0 := &pen{ctl: s.ctl, tx: tx}
	if n := b.node("release"); n == nil || b.who(n, d0) != "Tag build" {
		t.Fatalf("the node of the run says who does it as %q", b.who(n, d0))
	}
	s.pressNode("release")
	s.has(tx.FlowOwnFields(), "Channel", "stable", "Dry run", tx.FlowAnswerYes(), "left", "over", "Tag the build.")
	s.hasNot(tx.FlowOwnChange())
}

// A field of a kind gets an ID a script can read it by: from its name, with
// a word in front where the name gives none, and one no other field has.
func TestAFieldHasAnIDOfItsOwn(t *testing.T) {
	st := ownState{fields: []fieldDraft{
		{FlowField: agentproto.FlowField{ID: "kept", Label: "Renamed since"}},
		{FlowField: agentproto.FlowField{Label: "Release  Channel"}},
		{FlowField: agentproto.FlowField{Label: "release channel"}},
		{FlowField: agentproto.FlowField{Label: "2nd try"}},
		{FlowField: agentproto.FlowField{Label: "渠道"}},
		{FlowField: agentproto.FlowField{Label: "备注"}},
		{FlowField: agentproto.FlowField{Label: "Kept"}},
		{FlowField: agentproto.FlowField{Label: "  "}},
	}}
	var got []string
	for _, f := range st.defs() {
		got = append(got, f.ID+"="+f.Label)
	}
	want := "kept=Renamed since|release_channel=Release Channel|release_channel_2=release channel|field_2nd_try=2nd try|field=渠道|field_2=备注|kept_2=Kept"
	if strings.Join(got, "|") != want {
		t.Fatalf("the fields are\n%s\nwant\n%s", strings.Join(got, "|"), want)
	}
}

// manyKinds gives the computer n kinds of the user's own, the last with a
// name longer than a line of the menu.
func manyKinds(a *fakeApp, n int) {
	home := a.homes[devRemote]
	for i := range n {
		k := agentproto.FlowKind{ID: fmt.Sprintf("kind_%d", i+1), Name: fmt.Sprintf("Kind %d", i+1), About: "Does a thing", Mark: agentproto.FlowKindMarks[i%len(agentproto.FlowKindMarks)],
			Version: 1, Script: agentproto.FlowScript{Words: "Do a thing.", Code: "return {};"}}
		if i == n-1 {
			k.Name = "Kind with a name that goes on and on past the edge of the menu"
		}
		home.kinds = append(home.kinds, k)
	}
}

// within finds a button by its name, and says whether all of it lies inside
// a part of the window.
func (s *screen) within(name string, in ui.Rect) (ui.Rect, bool) {
	for _, n := range s.AccessAll() {
		if n.Name == name && isButton(n) && n.Bounds.W > 0 {
			return n.Bounds, n.Bounds.X >= in.X && n.Bounds.X+n.Bounds.W <= in.X+in.W && n.Bounds.Y >= in.Y && n.Bounds.Y+n.Bounds.H <= in.Y+in.H
		}
	}
	return ui.Rect{}, false
}

// A user with many kinds of their own has a menu longer than a low window:
// it stays inside the canvas, the sentence stays at its top, the kinds
// scroll under it, and the canvas stands still meanwhile.
func TestTheMenuOfKindsFitsALowWindow(t *testing.T) {
	const long = "Kind with a name that goes on and on past the edge of the menu"
	a := newFakeApp()
	manyKinds(a, 6)
	s := showPage(t, a, 1280, 420)
	s.press(tx.FlowWordReport())
	b := s.ctl.board
	s.press(tx.FlowAddNode())
	s.has("Kind 1", tx.FlowMenuSay())
	first, ok := s.within("Kind 1", s.canvas())
	if !ok {
		t.Fatalf("the first kind lies at %+v, outside the canvas %+v", first, s.canvas())
	}
	if at, ok := s.within(tx.FlowOwnMake(), s.canvas()); ok {
		t.Fatalf("fifteen lines fit a window this low: the last lies at %+v", at)
	}
	// The line of a long name is no wider than the others. That the name
	// itself is cut shows in the picture.
	if at, ok := s.within(long, ui.Rect{X: first.X, Y: 0, W: first.W, H: 420}); !ok {
		t.Fatalf("the long name lies at %+v, the lines at %+v", at, first)
	}
	s.shot("own-menu-low")
	view := b.view
	s.Scroll(ui.Point{X: first.X + first.W/2, Y: first.Y + first.H/2}, 0, 600)
	s.settle()
	if at, ok := s.within(tx.FlowOwnMake(), s.canvas()); !ok || b.view != view {
		t.Fatalf("after scrolling the last line lies at %+v, the canvas moved: %v", at, b.view != view)
	}
	// The sentence did not scroll away.
	s.write(tx.FlowMenuSay(), "Tag the build")
	s.shot("own-menu-low-end")
	s.press(tx.FlowOwnMake())
	if !s.ctl.own.open || s.field(tx.FlowPanelScript()) != "Tag the build" {
		t.Fatalf("the last line of the menu opens the sheet: %v", s.ctl.own.open)
	}
}

// The phone's sheet of kinds does the same: the kinds scroll, and the
// sentence under them stays on the screen.
func TestTheSheetOfKindsFitsThePhone(t *testing.T) {
	a := newFakeApp()
	manyKinds(a, 12)
	a.ofYours(flow.BuiltInDevelopment)
	s := showPhone(t, a)
	s.press(tx.FlowWordDevelopment())
	s.press(tx.FlowWordBuild())
	s.press(tx.FlowPhoneAddAfter())
	screen := ui.Rect{W: phoneW, H: phoneH}
	first, ok := s.within("Kind 1", screen)
	if !ok {
		t.Fatalf("the first kind lies at %+v", first)
	}
	said := false
	for _, n := range s.AccessAll() {
		said = said || n.Role == ui.RoleTextField && n.Name == tx.FlowMenuSay() && n.Bounds.H > 0 && n.Bounds.Y+n.Bounds.H <= phoneH
	}
	if at, ok := s.within(tx.FlowOwnMake(), screen); ok || !said {
		t.Fatalf("the last kind lies at %+v on the screen: %v, the sentence is on it: %v", at, ok, said)
	}
	s.shot("phone-own-kinds-many")
	s.Scroll(ui.Point{X: first.X + first.W/2, Y: first.Y + first.H/2}, 0, 2000)
	s.settle()
	if at, ok := s.within(tx.FlowOwnMake(), screen); !ok {
		t.Fatalf("after scrolling the last kind lies at %+v", at)
	}
	s.shot("phone-own-kinds-many-end")
}

// On the phone the kinds are a sheet that ends with making one's own, the
// kind is written in a sheet as wide as the screen, and the node made from
// it stands behind the node it was asked from, open to be filled in.
func TestANodeOfTheUsersOwnOnThePhone(t *testing.T) {
	a := newFakeApp()
	a.ofYours(flow.BuiltInDevelopment)
	s := showPhone(t, a)
	s.press(tx.FlowWordDevelopment())
	b := func() *board { return s.ctl.board }
	s.press(tx.FlowWordBuild())
	s.press(tx.FlowPhoneAddAfter())
	s.has(tx.FlowOwnMake(), tx.FlowOwnMakeNote())
	s.press(tx.FlowOwnMake())
	if calls := a.takeCalls(); len(calls) != 0 || !s.ctl.own.open || b().menu != nil {
		t.Fatalf("making a kind called %v, the sheet is open: %v", calls, s.ctl.own.open)
	}
	s.has(tx.FlowOwnTitle(), tx.FlowOwnKeep())
	s.lastField(tx.FlowFieldName(), "Tag build")
	s.lastField(tx.FlowOwnAbout(), "Tags the build")
	s.lastField(tx.FlowPanelScript(), "Tag the build")
	a.written = agentproto.FlowWritten{Script: &agentproto.FlowScript{Code: "return { text: flow.fields.channel };"}}
	s.press(tx.FlowWriteCode())
	if got := s.call("write"); !strings.Contains(got, `"node":{"id":"~kind"`) || !strings.Contains(got, `"words":"Tag the build"`) {
		t.Fatalf("writing the code was asked as %s", got)
	}
	s.shot("phone-own-sheet")
	s.press(tx.FlowOwnFieldAdd())
	s.write(tx.FlowOwnFieldLabel(), "Channel")
	s.shot("phone-own-sheet-field")

	// Kept: the node stands between Build and what came behind it, and its
	// sheet opens with the field.
	s.press(tx.FlowOwnKeep())
	calls := a.takeCalls()
	if len(calls) != 2 || !strings.HasPrefix(calls[0], "kind.save ") || !strings.HasPrefix(calls[1], "template.save ") || s.ctl.own.open {
		t.Fatalf("keeping the kind called %v", calls)
	}
	k := s.kind()
	added := b().sel
	if n := b().node(added); n == nil || n.Own != k.ID || n.Name != "Tag build" {
		t.Fatalf("the new node %q is %+v", added, n)
	}
	if got := ways(b().drawing); !strings.Contains(got, "build.ok>"+added) || !strings.Contains(got, added+".ok>check") {
		t.Fatalf("the new node does not stand between the two: %s", got)
	}
	s.has(tx.FlowOwnFields(), "Channel", tx.FlowOwnChange())
	s.shot("phone-own-node")

	// The kinds have it first from now on.
	s.press(tx.FlowPhoneAddAfter())
	s.has("Tag build", "Tags the build", tx.FlowOwnMake())
	s.shot("phone-own-kinds")
}
