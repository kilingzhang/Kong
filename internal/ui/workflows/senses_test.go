//go:build !ios && !android

package workflows

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// launch is a Workflow that waits twice for something outside of it: for the
// call of the service that puts the version online, and for the page that
// says so.
func launch() agentproto.FlowDrawing {
	return agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Build the new version and hand it to the service that puts it online."},
			{ID: "online", Kind: agentproto.FlowNodeWait, Name: "Online", Holds: []agentproto.FlowCondition{{
				Kind: agentproto.FlowFactEvent, Words: "The service says the version is online", Shows: "succeeded",
				Sense: &agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook},
			}}},
			{ID: "page", Kind: agentproto.FlowNodeWait, Name: "Status page", Holds: []agentproto.FlowCondition{{
				Kind: agentproto.FlowFactEvent, Shows: "All systems normal",
				Sense: &agentproto.BotTrigger{Type: agentproto.BotTriggerWatch, URL: "https://status.example.com", EveryMinutes: 15},
			}}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "build"},
			{ID: "w2", From: "build", Exit: agentproto.FlowExitOK, To: "online"},
			{ID: "w3", From: "online", Exit: agentproto.FlowExitOK, To: "page"},
			{ID: "w4", From: "page", Exit: agentproto.FlowExitOK, To: "end"},
		},
	}
}

func (a *fakeApp) launch(sc *script) {
	a.homes[devRemote].start("run-1", agentproto.FlowStart{
		Name: wanted, Wanted: wanted, Drawing: launch(), Project: kongProject, Folder: "/work/kong-wf", Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, sc)
}

// A node that waits for a call says what has to come, and shows the address
// for it, which a press takes along with its key.
func TestAWaitForACallShowsItsAddress(t *testing.T) {
	a := newFakeApp()
	a.launch(play())
	s := showPage(t, a, 1280, 800)
	s.pressNode("online")
	path := "/api/hooks/run-1/" + testKey
	s.has("The service says the version is online", tx.FlowFactCall()+" · "+tx.FlowFactShows("succeeded"), tx.FlowHookAddress(), path, tx.BotsWebhookUnreachable())
	s.shot("wait-call")
	s.press(tx.FlowHookCopy())
	if got := s.Clipboard(); got != path {
		t.Fatalf("the copied address is %q", got)
	}
	if !s.offered(tx.BotsCopied()) {
		t.Error("the button does not say that it copied")
	}

	// A computer that services outside can reach gives the whole address, and
	// says nothing about who can use it.
	a = newFakeApp()
	a.homes[devRemote].reach = "https://studio.example.com"
	a.launch(play())
	s = showPage(t, a, 1280, 800)
	s.pressNode("online")
	s.has("https://studio.example.com" + path)
	s.hasNot(tx.BotsWebhookUnreachable())

	// The wait for a page has no address.
	s.press(tx.FlowPanelClose())
	s.pressNode("page")
	s.has("status.example.com", tx.FlowFactShows("All systems normal"))
	s.hasNot(tx.FlowHookAddress())
}

// What happened stands under the condition with what it brought, and while a
// page cannot be looked at the node says so.
func TestAWaitSaysWhatHappenedAndWhatIsInTheWay(t *testing.T) {
	a := newFakeApp()
	sc := play()
	sc.comes = map[string]agentproto.FlowFact{
		"online": {OK: true, Output: agentproto.FlowWhyCalled.Text(), Value: "{\"state\": \"succeeded\", \"version\": \"0.2.70\"}"},
		"page":   {Pending: true, Output: agentproto.FlowWhyUnread.Text("status.example.com", "the page answered 503")},
	}
	a.launch(sc)
	s := showPage(t, a, 1280, 800)
	s.pressNode("online")
	s.has(tx.FlowWhyCalled(), `"version": "0.2.70"`)
	s.hasNot(tx.FlowHookAddress(), "A call came in.")
	once := func(text string) {
		t.Helper()
		if n := strings.Count(strings.Join(s.Texts(), "\n"), text); n != 1 {
			t.Errorf("%q shows %d times", text, n)
		}
	}
	once(`"version": "0.2.70"`)
	s.shot("wait-heard")
	s.press(tx.FlowPanelClose())
	s.pressNode("page")
	once("the page answered 503")
	b := s.ctl.board
	if got := b.waitWords(b.node("page"), &pen{tx: tx}); got != tx.FlowWhyUnread("status.example.com", "the page answered 503") {
		t.Errorf("the node on the canvas says %q", got)
	}
	s.hasNot("could not be looked at", tx.FlowWhyCalled())
	s.shot("wait-trouble")
}

// An agent that has the run look with the user's sign-ins needs their yes,
// and the node says at what.
func TestALookWithTheUsersSignInsIsAskedFor(t *testing.T) {
	a := newFakeApp()
	a.launch(play().asking("orders"))
	home := a.homes[devRemote]
	watch := agentproto.FlowNode{ID: "orders", Kind: agentproto.FlowNodeWait, Name: "Orders", Holds: []agentproto.FlowCondition{{
		Kind: agentproto.FlowFactEvent, Sense: &agentproto.BotTrigger{Type: agentproto.BotTriggerWatch, URL: "https://shop.example.com/orders", InBrowser: true, EveryMinutes: 15},
	}}}
	into := launch().Wires[2]
	into.To = watch.ID
	home.must("run-1", agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s-build"}, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: []agentproto.FlowOp{
		{Op: agentproto.FlowOpAdd, Node: &watch},
		{Op: agentproto.FlowOpWire, Wire: &into},
		{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{ID: "w5", From: watch.ID, Exit: agentproto.FlowExitOK, To: "page"}},
	}}}}, nil)
	home.must("run-1", byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordFact, Fact: &agentproto.FlowFact{Visit: "v3", OK: true, Output: agentproto.FlowWhyCalled.Text(), Value: "succeeded"}}}, nil)
	home.go_("run-1")
	s := showPage(t, a, 1280, 800)
	if s.state("orders") != agentproto.FlowNodeAsking {
		t.Fatalf("the look is %q", s.state("orders"))
	}
	s.has("shop.example.com/orders") // its panel is there at once
	s.shot("wait-look-asked")
	if all := strings.Join(s.Texts(), "\n"); strings.Contains(all, "An agent wants") {
		t.Error("the question stands in English")
	}
}

// A phone shows the same in the sheet of the node.
func TestAPhoneShowsTheAddressOfAWait(t *testing.T) {
	a := newFakeApp()
	a.launch(play())
	s := showPhone(t, a)
	s.press(wanted)
	s.shot("phone-wait")
	s.press("Online")
	s.has(tx.FlowHookAddress(), testKey)
	s.shot("phone-wait-call")
}
