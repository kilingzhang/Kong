//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// modelStub is an AI provider whose model answers with say.
type modelStub struct {
	mu     sync.Mutex
	asked  string
	answer string
	first  []string
}

// say is what the model answers from now on, after each of first once.
func (m *modelStub) say(answer string, first ...string) {
	m.mu.Lock()
	m.answer, m.first = answer, first
	m.mu.Unlock()
}

func newModelStub(t *testing.T, on *homeServer) *modelStub {
	t.Helper()
	m := &modelStub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.Unmarshal(raw, &body)
		m.mu.Lock()
		defer m.mu.Unlock()
		if len(body.Messages) > 0 {
			m.asked = body.Messages[0].Content
		}
		answer := m.answer
		if len(m.first) > 0 {
			answer, m.first = m.first[0], m.first[1:]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": answer}}}})
	}))
	t.Cleanup(srv.Close)
	on.aiProviders.Configure(kongproto.NodeAIConfig{
		DefaultProviderID: "stub",
		Providers:         []kongproto.AIProviderConfig{{ID: "stub", Name: "Stub", Protocol: kongproto.AIProtocolOpenAICompatible, Enabled: true, BaseURL: srv.URL, DefaultModel: "m"}},
	}, map[string]string{"stub": "key"}, "")
	return m
}

// TestLinkAutomatically: a chat that did two things is taken apart, the user
// accepts it, and one step takes all of it back.
func TestLinkAutomatically(t *testing.T) {
	b := newIssueBench(t)
	known := b.make(b.project, "Fix the sign-in crash")
	chat := b.create(t, b.ctx, nil)
	analyze := func() agentproto.IssueAnalysis {
		t.Helper()
		var out agentproto.IssueAnalysis
		callInto(t, b.ctx, b.chat.rpc, "agent.issue.analyze", agentproto.IssueAnalyzeInput{SessionID: chat.ID}, &out)
		return out
	}
	b.send(t, b.ctx, chat.ID, "The app closes after signing in, please look")
	if _, err := b.chat.rpc.CallRaw(b.ctx, "agent.issue.analyze", agentproto.IssueAnalyzeInput{SessionID: chat.ID}); err == nil || !strings.Contains(err.Error(), "AI provider") {
		t.Errorf("without a model the analysis says %v", err)
	}
	model := newModelStub(t, b.chat)

	fix := ""
	b.work(chat, b.repo, []string{"main.txt"}, func() { fix = b.commit(b.repo, "Fix it") })
	b.project.agent.LookForCode()
	b.send(t, b.ctx, chat.ID, "Now rename the button to Continue")

	model.say(`Here it is: {"stretches":[
		{"from":3,"to":9,"name":"Rename the button","task":"new","title":"Rename the button","relation":"works_on","sure":true,"quote":"Rename  the button","why":"you asked for it"},
		{"from":1,"to":2,"task":"C1","relation":"works_on","sure":true,"quote":"it crashes all the time","why":"it is about signing in"},
		{"from":2,"to":1,"task":"C1"},{"from":1,"to":3,"task":"C40"},{"from":1,"to":3,"task":"new"}]}`)
	got := analyze()
	eventually(t, "the commit to be known", func() bool {
		if len(got.Commits) == 0 {
			got = analyze()
		}
		return len(got.Commits) == 1
	})
	model.mu.Lock()
	for _, want := range []string{"C1: T-1 · ", "closes after signing in", `commit "Fix it"`, "Now rename the button"} {
		if !strings.Contains(model.asked, want) {
			t.Errorf("the model was not told %q:\n%s", want, model.asked)
		}
	}
	model.mu.Unlock()
	if len(got.Turns) != 3 || got.Files != 1 || len(got.Stretches) != 2 {
		t.Fatalf("the analysis is %+v", got)
	}
	one, two := got.Stretches[0], got.Stretches[1]
	if one.From != 1 || one.To != 2 || !one.Issue.Is(known.Ref()) || one.Sure || one.Said != nil || one.Span.FromMs != 0 || one.Span.ToMs != got.Turns[2].AtMs {
		t.Errorf("the first stretch is %+v", one)
	}
	if links := got.LinksIn(one.Span); len(links) != 1 || links[0].ID != fix || len(got.LinksIn(two.Span)) != 0 {
		t.Errorf("the first stretch brings %+v", links)
	}
	if two.From != 3 || two.To != 3 || two.Issue.ID != "" || two.Issue.Title != "Rename the button" || !two.Sure || two.Said == nil || two.Span != (agentproto.IssueSpan{FromMs: got.Turns[2].AtMs}) {
		t.Errorf("the second stretch is %+v", two)
	}
	if len(b.issue(b.project, known.ID).Links) != 0 || b.session(t, chat.ID).Issue != nil {
		t.Error("the analysis alone linked something")
	}

	accept := func(in agentproto.IssueAcceptInput) agentproto.IssueAcceptOutput {
		t.Helper()
		in.SessionID = chat.ID
		var out agentproto.IssueAcceptOutput
		callInto(t, b.ctx, b.chat.rpc, "agent.issue.accept", in, &out)
		return out
	}
	undo := func(in agentproto.IssueUndo) {
		t.Helper()
		callInto(t, b.ctx, b.chat.rpc, "agent.issue.undo", in, nil)
		b.unlinked(b.project, known.ID, chat.ID)
		b.codeIs("no commit after the undo", known.ID, agentproto.ResourceCommit)
		if b.session(t, chat.ID).Issue != nil {
			t.Error("the chat still works on a task")
		}
	}
	done := accept(agentproto.IssueAcceptInput{Stretches: got.Stretches, Later: 2, Home: b.project.hostID})
	if len(done.Undo.Made) != 1 || done.Session.Issue == nil || !done.Session.Issue.Is(done.Undo.Made[0]) || done.Session.Issue.SinceMs != two.Span.FromMs {
		t.Fatalf("the chat works on %+v, and %+v was made", done.Session.Issue, done.Undo.Made)
	}
	made := done.Undo.Made[0]
	link := b.link(b.project, known.ID, chat.ID, "the first stretch at its task", anyLink)
	if !slices.Equal(link.Spans, []agentproto.IssueSpan{one.Span}) || link.From != agentproto.LinkFromProposal || link.By.Kind != agentproto.IssueByPerson {
		t.Errorf("the first task links the chat as %+v", link)
	}
	link = b.link(b.project, made.ID, chat.ID, "the second stretch at the new task", anyLink)
	if !link.Current() || !slices.Equal(link.Spans, []agentproto.IssueSpan{two.Span}) {
		t.Errorf("the new task links the chat as %+v", link)
	}
	b.codeIs("the commit at its task", known.ID, agentproto.ResourceCommit, fix+": main.txt")
	if again := analyze(); len(again.Stretches) != 2 || !again.Stretches[0].Linked {
		t.Errorf("the next analysis proposes the same again: %+v", again.Stretches)
	}

	undo(done.Undo)
	if is := b.issue(b.project, made.ID); is.DeletedAtMs == 0 {
		t.Error("the new task is still there")
	}

	// The user takes the commit out, and lets the turns to come be for nothing.
	done = accept(agentproto.IssueAcceptInput{Stretches: got.Stretches[:1], Except: []string{fix}})
	b.link(b.project, known.ID, chat.ID, "the stretch", func(l agentproto.ResourceLink) bool { return !l.Current() })
	if done.Session.Issue != nil {
		t.Errorf("the chat works on %+v", done.Session.Issue)
	}
	b.send(t, b.ctx, chat.ID, "Go on")
	if got := b.told(); got != "" {
		t.Errorf("the chat is told of a task it is done with:\n%s", got)
	}
	b.codeIs("the commit to be left out", known.ID, agentproto.ResourceCommit)
	undo(done.Undo)
}
