//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// The chat a Workflow run was started from is woken when the run asks the
// user, when somebody else paused it, and when it is over: once for each, and
// never for what the user or the chat itself did to the run. A run that stood
// still before Kong started is not told again.
func TestTheChatOfARunHearsWhatItNeedsToKnow(t *testing.T) {
	s := newPropService(t, Options{StateDir: t.TempDir()})
	s.SetSessionDirectory(SessionDirectory{Self: "mac"})
	proj, _, err := s.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	chat, _, err := s.CreateSession(proj.ID, "Sign in with a passkey", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var woken []string
	s.sched.flows.mu.Lock()
	s.sched.flows.wakeChat = func(_ context.Context, sessionID, prompt string) error {
		mu.Lock()
		defer mu.Unlock()
		woken = append(woken, sessionID+"\n"+prompt)
		return nil
	}
	s.sched.flows.mu.Unlock()
	wakes := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), woken...)
	}
	// settled waits until every wake that was asked for was made.
	settled := func(want int) []string {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); len(wakes()) < want; time.Sleep(2 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%d wakes, want %d: %q", len(wakes()), want, wakes())
			}
		}
		time.Sleep(30 * time.Millisecond)
		if got := wakes(); len(got) != want {
			t.Fatalf("%d wakes, want %d: %q", len(got), want, got)
		}
		return wakes()
	}
	kong, you := agentproto.IssueAuthor{Kind: agentproto.IssueByKong}, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	self := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: chat.ID}
	run := func(id string) agentproto.FlowSummary {
		return agentproto.FlowSummary{
			ID: id, Name: "Development", State: agentproto.FlowRunning, StartedAtMs: 1,
			Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: chat.ID, Title: chat.Title},
		}
	}
	rec := func(kind string, by agentproto.IssueAuthor) agentproto.FlowRecord {
		return agentproto.FlowRecord{Kind: kind, By: by}
	}
	sum := run("flow-1")
	tell := func(change func(*agentproto.FlowSummary), records ...agentproto.FlowRecord) {
		sum.LastSeq++
		change(&sum)
		s.flowHasNews(sum, records)
	}

	// A run at work has nothing to say.
	tell(func(*agentproto.FlowSummary) {}, rec(agentproto.FlowRecordStart, self))
	tell(func(f *agentproto.FlowSummary) { f.At = []string{"Plan"} }, rec(agentproto.FlowRecordEnter, kong))
	settled(0)

	// It asks: the chat is woken with the question and how it is answered.
	tell(func(f *agentproto.FlowSummary) {
		f.State, f.At, f.Asks = agentproto.FlowWaiting, []string{"You agree"}, "Is the plan good to build?"
	}, rec(agentproto.FlowRecordWait, kong))
	got := settled(1)[0]
	for _, want := range []string{chat.ID + "\n", agentproto.TurnItemSourceFlowWake, "flow-1", `waits for the user at "You agree"`, "Is the plan good to build?", "action answer", "Do not answer for them"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the wake lacks %q: %s", want, got)
		}
	}
	// The same question is asked once, whatever else changes meanwhile.
	tell(func(*agentproto.FlowSummary) {}, rec(agentproto.FlowRecordNodes, self))
	settled(1)

	// The answer lets it go on, and the next question is a new one.
	tell(func(f *agentproto.FlowSummary) { f.State, f.At, f.Asks = agentproto.FlowRunning, []string{"Build"}, "" }, rec(agentproto.FlowRecordAnswer, you))
	tell(func(f *agentproto.FlowSummary) {
		f.State, f.At, f.Asks = agentproto.FlowWaiting, []string{"You accept"}, "Is it what you wanted?"
	}, rec(agentproto.FlowRecordWait, kong))
	if got := settled(2)[1]; !strings.Contains(got, "Is it what you wanted?") || strings.Contains(got, "stage of its task") {
		t.Fatalf("the second question woke the chat with %s", got)
	}
	// From here on the run counts for a task, whose stage and result it writes.
	sum.Owner.Task = agentproto.IssueRef{ID: "issue-1", Number: 1}

	// A pause by the user's hand wakes nobody; one by somebody else does.
	tell(func(f *agentproto.FlowSummary) { f.State, f.Asks = agentproto.FlowPaused, "" }, rec(agentproto.FlowRecordPause, you))
	settled(2)
	tell(func(f *agentproto.FlowSummary) { f.State = agentproto.FlowRunning }, rec(agentproto.FlowRecordResume, you))
	tell(func(f *agentproto.FlowSummary) {
		f.State, f.Why = agentproto.FlowPaused, "the agent's account is at its usage limit"
	}, rec(agentproto.FlowRecordPause, kong))
	if got := settled(3)[2]; !strings.Contains(got, "was paused: the agent's account is at its usage limit") || !strings.Contains(got, "action resume") || !strings.Contains(got, "add no comment about the run to the task") {
		t.Fatalf("the pause woke the chat with %s", got)
	}

	// It reaches an end: the chat hears which.
	tell(func(f *agentproto.FlowSummary) { f.State, f.Why = agentproto.FlowRunning, "" }, rec(agentproto.FlowRecordResume, you))
	tell(func(f *agentproto.FlowSummary) {
		f.State, f.At, f.EndedHow, f.EndName, f.EndedAtMs = agentproto.FlowOver, nil, agentproto.FlowEnded, "Done", 9
	}, rec(agentproto.FlowRecordEnd, kong))
	if got := settled(4)[3]; !strings.Contains(got, `is over: it reached the end "Done"`) || !strings.Contains(got, "Action read") {
		t.Fatalf("the end woke the chat with %s", got)
	}
	// A removed run says nothing more.
	tell(func(f *agentproto.FlowSummary) { f.EndedAtMs = -1 })
	settled(4)

	// A run the chat's own agent ends, or the user, wakes nobody.
	sum = run("flow-2")
	tell(func(*agentproto.FlowSummary) {}, rec(agentproto.FlowRecordStart, self))
	tell(func(f *agentproto.FlowSummary) { f.State, f.EndedAtMs = agentproto.FlowOver, 9 }, rec(agentproto.FlowRecordEnd, self))
	sum = run("flow-3")
	tell(func(*agentproto.FlowSummary) {}, rec(agentproto.FlowRecordStart, you))
	tell(func(f *agentproto.FlowSummary) { f.State, f.EndedAtMs = agentproto.FlowOver, 9 }, rec(agentproto.FlowRecordEnd, you))
	settled(4)

	// A run that waited when Kong started is not told again by a change that
	// leaves it waiting, and is told when it asks anew.
	sum = run("flow-4")
	tell(func(f *agentproto.FlowSummary) {
		f.State, f.Asks = agentproto.FlowWaiting, "Is the plan good to build?"
	}, rec(agentproto.FlowRecordNodes, self))
	settled(4)
	tell(func(f *agentproto.FlowSummary) { f.State, f.Asks = agentproto.FlowRunning, "" }, rec(agentproto.FlowRecordAnswer, you))
	tell(func(f *agentproto.FlowSummary) { f.State, f.Asks = agentproto.FlowWaiting, "Is it what you wanted?" }, rec(agentproto.FlowRecordWait, kong))
	settled(5)

	// A run of a task, and one of a chat that lives elsewhere or is gone,
	// wake nobody here.
	sum = run("flow-5")
	sum.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: "mac", ID: "i1"}
	tell(func(f *agentproto.FlowSummary) { f.State, f.Asks = agentproto.FlowWaiting, "?" }, rec(agentproto.FlowRecordWait, kong))
	sum = run("flow-6")
	sum.Owner.Device = "game"
	tell(func(f *agentproto.FlowSummary) { f.State, f.Asks = agentproto.FlowWaiting, "?" }, rec(agentproto.FlowRecordWait, kong))
	sum = run("flow-7")
	sum.Owner.ID = "sess-gone"
	tell(func(f *agentproto.FlowSummary) { f.State, f.Asks = agentproto.FlowWaiting, "?" }, rec(agentproto.FlowRecordWait, kong))
	settled(5)
}
