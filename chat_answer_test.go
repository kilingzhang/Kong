//go:build !ios && !android

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/ui/chat"
)

// chosenBy is a model that picks the first choice whose name or key has what a
// word of the user stands for.
func chosenBy(words map[string]string, why string) func(agentproto.FlowChoose) agentproto.FlowChosen {
	return func(in agentproto.FlowChoose) agentproto.FlowChosen {
		for word, want := range words {
			if !strings.Contains(in.Text, word) {
				continue
			}
			for _, o := range in.Options {
				if o.Key == want || o.Name == want {
					return agentproto.FlowChosen{Key: o.Key, Why: why}
				}
			}
		}
		return agentproto.FlowChosen{Key: in.Options[len(in.Options)-1].Key}
	}
}

// focusedPane is the message box in view.
func focusedPane(a *app) *chat.PaneView {
	return a.chatCtrl().State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
}

// TestWordsInTheChatAnswerItsRun writes what is wrong into the message box
// under a question: the lines over it say where the work goes, the run has the
// answer, and the chat keeps the message (docs/specs/workflows.md 7.2).
func TestWordsInTheChatAnswerItsRun(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	h.mu.Lock()
	h.means = chosenBy(map[string]string{"dark": "back:plan", "price": "chat"}, "")
	h.mu.Unlock()
	a.chatCtrl().HandleAgentServerEvent("agent_flow_shelf_changed", []byte("{}"))
	a.chatCtrl().BindActivePaneToSession("sess-1")
	settleTasks(tt)
	h.mu.Lock()
	run, err := h.begin(agentproto.FlowBegin{Change: "one", Template: flow.BuiltInDevelopment, ProjectID: "proj-1", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: "sess-1"}, Wanted: "Sign in with a passkey"})
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.finish(t, run.ID, "Two items.")
	waitTasks(t, tt, "the question", func() bool { return flowButtonShows(tt, tx.FlowYesPlan()) && tt.HasText(tx.FlowSayPlan()) })

	const words = "The dark theme too, please"
	pane := focusedPane(a)
	pane.CompFocus.ComposerHandle.Focus()
	settleTasks(tt)
	tt.Type(words)
	waitTasks(t, tt, "what the words do", func() bool { return tt.HasText(tx.FlowSaysAsk(tx.FlowWordPlan())) })
	shotTasks(tt, "chat-answer-words")

	// The computer refuses: the words are back, with the reason.
	h.mu.Lock()
	h.refuse = errors.New("the disk is full")
	h.mu.Unlock()
	tt.Key(0, ui.KeyEnter)
	h.wait(t, "flow.answer_in_chat")
	waitTasks(t, tt, "the words back in the box", func() bool {
		return pane.Draft == words && strings.Contains(strings.Join(tt.Texts(), "\n"), "the disk is full")
	})
	h.mu.Lock()
	h.refuse = nil
	h.mu.Unlock()
	waitTasks(t, tt, "what the words do again", func() bool { return tt.HasText(tx.FlowSaysAsk(tx.FlowWordPlan())) })
	tt.Key(0, ui.KeyEnter)
	sent := h.wait(t, "flow.answer_in_chat")
	for _, want := range []string{`"session_id":"sess-1"`, `"do":"answer"`, `"node":"agree"`, `"exit":"no"`, `"prompt":"` + words + `"`} {
		if !strings.Contains(sent, want) {
			t.Fatalf("the answer lacks %s: %s", want, sent)
		}
	}
	waitTasks(t, tt, "the chat with the message", func() bool { return pane.Draft == "" && tt.HasText(words) && !flowButtonShows(tt, tx.FlowYesPlan()) })
	shotTasks(tt, "chat-answered")
	h.mu.Lock()
	defer h.mu.Unlock()
	if v := h.runs[run.ID].Active(); len(v) != 1 || v[0].Node != "plan" || v[0].Round != 2 {
		t.Fatalf("the plan is not written again: %+v", v)
	}
}

// TestReturnBeforeTheWordsAreRead sends at once: the message goes when Kong
// knows what it means, and one for the agent of the chat goes to that.
func TestReturnBeforeTheWordsAreRead(t *testing.T) {
	a, gw, tt, tx, h := flowStartApp(t)
	h.mu.Lock()
	h.means = chosenBy(map[string]string{"dark": "back:plan", "price": "chat"}, "")
	h.mu.Unlock()
	a.chatCtrl().HandleAgentServerEvent("agent_flow_shelf_changed", []byte("{}"))
	a.chatCtrl().BindActivePaneToSession("sess-1")
	h.mu.Lock()
	run, err := h.begin(agentproto.FlowBegin{Change: "one", Template: flow.BuiltInDevelopment, ProjectID: "proj-1", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: "sess-1"}, Wanted: "Sign in with a passkey"})
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.finish(t, run.ID, "Two items.")
	waitTasks(t, tt, "the question", func() bool { return flowButtonShows(tt, tx.FlowYesPlan()) })
	pane := focusedPane(a)
	pane.CompFocus.ComposerHandle.Focus()
	settleTasks(tt)

	tt.Type("The dark theme too")
	tt.Key(0, ui.KeyEnter)
	if sent := h.wait(t, "flow.answer_in_chat"); !strings.Contains(sent, `"exit":"no"`) {
		t.Fatalf("the answer sent %s", sent)
	}
	waitTasks(t, tt, "the empty box", func() bool { return pane.Draft == "" && !flowButtonShows(tt, tx.FlowYesPlan()) })
	if n := gw.CallCount("agent.turn.start"); n != 0 {
		t.Fatalf("the agent of the chat got the answer %d times", n)
	}

	h.finish(t, run.ID, "Three items.")
	waitTasks(t, tt, "the next question", func() bool { return flowButtonShows(tt, tx.FlowYesPlan()) })
	tt.Type("What is the price of that?")
	tt.Key(0, ui.KeyEnter)
	waitTasks(t, tt, "the words to the agent", func() bool { return gw.CallCount("agent.turn.start") == 1 })
	if state := h.state(run.ID).State; state != agentproto.FlowWaiting {
		t.Fatalf("after a question to the agent the run is %q", state)
	}
}

// TestAutoPicksTheWorkflow writes what is to be done with the Workflow on: Kong
// says which one fits and why, Return starts that one, and what the user picks
// by hand stays (docs/specs/workflows.md 4.7).
func TestAutoPicksTheWorkflow(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	const words, why = "The save button of the settings cannot be read in the dark theme", "one place in the interface, no plan needed"
	h.mu.Lock()
	h.means = chosenBy(map[string]string{"save button": tx.FlowWordSmallFix(), "all payments": tx.FlowWordDevelopment()}, why)
	h.mu.Unlock()
	a.chatCtrl().HandleAgentServerEvent("agent_flow_shelf_changed", []byte("{}"))
	settleTasks(tt)
	pane := focusedPane(a)
	if pane.CompFocus.ComposerHandle.Focus(); flowButtonShows(tt, tx.FlowTitle()) {
		clickNamed(t, tt, ui.RoleButton, tx.FlowTitle())
	}
	waitTasks(t, tt, "the Workflow in the message box", func() bool { return pane.Flow.On && tt.HasText(tx.FlowAutoPlaceholder()) })
	shotTasks(tt, "auto-empty")
	tt.Type(words)
	waitTasks(t, tt, "the Workflow that fits", func() bool {
		return tt.HasText(tx.FlowWordSmallFix()) && tt.HasText(why) && tt.HasText(tx.FlowAutoOther())
	})
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, tx.FlowAuto()); !ok {
		t.Fatalf("the button does not say that Kong picks: %v", tt.Texts())
	}
	shotTasks(tt, "auto-picked")

	// Another one is a press away, and Auto is the first line of the picker.
	clickNamed(t, tt, ui.RoleButton, tx.FlowAutoOther())
	settleTasks(tt)
	shotTasks(tt, "auto-picker")
	if !flowButtonShows(tt, tx.FlowBoxOff()) || !flowButtonShows(tt, tx.FlowAuto()) {
		t.Fatalf("the picker does not open: %v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordResearch())
	settleTasks(tt)
	if tt.HasText(why) || pane.Flow.Pick.ID != flow.BuiltInResearch {
		t.Fatalf("after picking Research the box has %+v: %v", pane.Flow.Pick, tt.Texts())
	}
	clickNamed(t, tt, ui.RolePopUpButton, tx.FlowWordResearch())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.FlowAuto())
	waitTasks(t, tt, "Auto again", func() bool { return pane.Flow.Pick.ID == "" && tt.HasText(why) })

	tt.Key(0, ui.KeyEnter)
	call := h.wait(t, "session.create")
	for _, want := range []string{`"template":"` + flow.BuiltInSmallFix + `"`, `"chosen":"` + why + `"`} {
		if !strings.Contains(call, want) {
			t.Fatalf("the start lacks %s: %s", want, call)
		}
	}
	waitTasks(t, tt, "the chat with its run", func() bool { return flowButtonShows(tt, tx.FlowTitle()+" "+tx.FlowWordSmallFix()) })

	// In a chat that goes on, Return comes before Kong has picked: the message
	// goes as soon as it has.
	pane = focusedPane(a)
	(&flowPicker{t: t, a: a, tt: tt, tx: tx, h: h}).turnOn()
	tt.Type("Rebuild all payments")
	waitTasks(t, tt, "the Workflow over the message", func() bool { return tt.HasText(tx.FlowAutoOther()) && tt.HasText(tx.FlowWordDevelopment()) })
	shotTasks(tt, "auto-in-chat")
	tt.Type(" and the invoices")
	tt.Key(0, ui.KeyEnter)
	if call := h.wait(t, "flow.begin_in_chat"); !strings.Contains(call, `"template":"`+flow.BuiltInDevelopment+`"`) || !strings.Contains(call, `"prompt":"Rebuild all payments and the invoices"`) {
		t.Fatalf("the start sent %s", call)
	}
	waitTasks(t, tt, "the empty box", func() bool { return pane.Draft == "" && !pane.Flow.On })
}
