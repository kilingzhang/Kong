package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
)

// TestProp_AcceptAndUndo: whatever stretches the user accepts, each belongs to
// its task alone, the tasks and the chat agree on it, and an undo brings back
// exactly what was there.
func TestProp_AcceptAndUndo(t *testing.T) {
	w := newIssueWorld(t, "mac")
	svc, ctx := w.svc["mac"], context.Background()
	proj, _, err := svc.AddProject("Game", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(rt *rapid.T) {
		chat, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "Chat", Engine: agentproto.EngineCodex})
		if err != nil {
			rt.Fatal(err)
		}
		var tasks []agentproto.IssueRef
		for i := range 3 {
			is, err := svc.CreateIssue(ctx, newID("change"), agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, agentproto.IssueOpen{Title: fmt.Sprintf("Task %d", i)}, nil)
			if err != nil {
				rt.Fatal(err)
			}
			tasks = append(tasks, is.Ref())
		}
		now := svc.currentTime().UnixMilli()
		seen := func() string {
			got, _, _ := svc.store.FindSessionAny(chat.ID)
			owned, _, _ := svc.chatStretches(ctx, got)
			out := ""
			for _, ref := range tasks {
				out += fmt.Sprint(issues.SpansOf(owned, ref), " ")
			}
			if b := got.Issue; b != nil {
				open := openStretch(owned)
				if open == nil || !open.Issue.Is(b.IssueRef) {
					rt.Fatalf("the chat works on %+v, and its tasks say %+v", b, owned)
				}
				out += b.ID
			}
			return out
		}
		for range rapid.IntRange(1, 4).Draw(rt, "rounds") {
			before := seen()
			var list []agentproto.IssueStretch
			for range rapid.IntRange(1, 3).Draw(rt, "stretches") {
				from := rapid.Int64Range(0, 9).Draw(rt, "from")
				to := rapid.Int64Range(from+1, 10).Draw(rt, "to")
				span := agentproto.IssueSpan{ToMs: now - 1000 + to*100}
				if from > 0 {
					span.FromMs = now - 1000 + from*100
				}
				if to == 10 {
					span.ToMs = 0
				}
				list = append(list, agentproto.IssueStretch{Issue: rapid.SampledFrom(tasks).Draw(rt, "task"), Span: span, Relation: agentproto.RelationWorksOn})
			}
			later := rapid.IntRange(0, len(list)).Draw(rt, "later")
			out, err := svc.AcceptIssues(ctx, agentproto.IssueAcceptInput{SessionID: chat.ID, Stretches: list, Later: later})
			if err != nil {
				rt.Fatal(err)
			}
			seen()
			switch {
			case later == 0 && out.Session.Issue != nil, later > 0 && (out.Session.Issue == nil || !out.Session.Issue.Is(list[later-1].Issue)):
				rt.Fatalf("the turns to come are for %+v, want stretch %d of %+v", out.Session.Issue, later, list)
			}
			if rapid.Bool().Draw(rt, "undo") {
				if _, err := svc.UndoIssues(ctx, out.Undo); err != nil {
					rt.Fatal(err)
				}
				if after := seen(); after != before {
					rt.Fatalf("after the undo the chat belongs to\n%s\nbefore it was\n%s", after, before)
				}
			}
		}
	})
}

// TestProp_AnalysisAnswer: whatever a model answers, a proposal names turns that
// exist, a task the chat can have or a title, and no turn works for two.
func TestProp_AnalysisAnswer(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := &issueAnalysis{sess: agentproto.Session{ID: "chat"}}
		for i := range rapid.IntRange(1, 6).Draw(t, "turns") {
			a.turns = append(a.turns, analyzedTurn{atMs: int64(i+1) * 10, HydrateTurn: agentproto.HydrateTurn{
				TurnID: fmt.Sprint(i), Items: []agentproto.TurnItem{{Kind: "user", Text: fmt.Sprintf("please do thing %d", i)}},
			}})
		}
		for i := range rapid.IntRange(0, 3).Draw(t, "tasks") {
			a.candidates = append(a.candidates, agentproto.IssueSummary{ID: fmt.Sprint("t", i), Home: "mac", Title: fmt.Sprint("Task ", i)})
		}
		var lines []answeredStretch
		for range rapid.IntRange(0, 5).Draw(t, "lines") {
			lines = append(lines, answeredStretch{
				From: rapid.IntRange(-1, 8).Draw(t, "from"), To: rapid.IntRange(-1, 8).Draw(t, "to"),
				Task:     rapid.SampledFrom([]string{"C1", "c2", "C3", "C9", "new", "NEW", "none", "", "C0"}).Draw(t, "task"),
				Title:    rapid.SampledFrom([]string{"", "Task 0", "Other", "A\nnew  one"}).Draw(t, "title"),
				Relation: rapid.SampledFrom([]string{"works_on", "mentions", "", "blocks"}).Draw(t, "relation"),
				Quote:    rapid.SampledFrom([]string{"", "do  THING 0", "never said"}).Draw(t, "quote"), Sure: true,
			})
		}
		raw, _ := json.Marshal(map[string]any{"stretches": lines})
		got, err := a.stretches(a.read(), "Sure!\n```json\n"+string(raw)+"\n```", "mac")
		if err != nil {
			t.Fatal(err)
		}
		works := map[int]bool{}
		for _, st := range got {
			if st.From < 1 || st.To < st.From || st.To > len(a.turns) || st.Span != a.read().Span(st.From, st.To) {
				t.Fatalf("a stretch of %d turns is %+v", len(a.turns), st)
			}
			known := slices.ContainsFunc(a.candidates, func(c agentproto.IssueSummary) bool { return c.ID == st.Issue.ID })
			if st.Issue.ID == "" && st.Issue.Title == "" || st.Issue.ID != "" && !known {
				t.Fatalf("a stretch belongs to %+v", st.Issue)
			}
			if st.Said != nil && st.Said.Text == "never said" {
				t.Fatalf("a made up quote stands in %+v", st)
			}
			if st.Relation != agentproto.RelationWorksOn {
				continue
			}
			for turn := st.From; turn <= st.To; turn++ {
				if works[turn] {
					t.Fatalf("turn %d works for two tasks in %+v", turn, got)
				}
				works[turn] = true
			}
		}
	})
}

func TestAnalysisPromptOfALongChat(t *testing.T) {
	a := &issueAnalysis{}
	long := string(slices.Repeat([]byte("word "), 1000))
	for i := range 200 {
		a.turns = append(a.turns, analyzedTurn{atMs: int64(i + 1), user: fmt.Sprintf("<%d> %s", i+1, long), reply: long})
	}
	name := func(agentproto.IssueRef) string { return "" }
	whole, outline := a.prompt(name, true), a.prompt(name, false)
	if len(whole) > 2*maxTranscript || len(outline) > 200*(turnBegins+100)+len(issueAnalysisRules) {
		t.Errorf("the chat takes %d bytes, and its outline %d", len(whole), len(outline))
	}
	for _, text := range []string{whole, outline} {
		for i := range a.turns {
			if want := fmt.Sprintf("Turn %d,", i+1); !strings.Contains(text, want) || !strings.Contains(text, fmt.Sprintf("<%d>", i+1)) {
				t.Fatalf("%s is missing", want)
			}
		}
	}
	if whole == outline {
		t.Error("a model without the chat gets no messages")
	}
}
