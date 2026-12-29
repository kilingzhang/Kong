//go:build !ios && !android

package issues

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
)

func decisionRec(text string) rec {
	yes := true
	return rec{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text, Decision: &yes}}
}

func (b *bench) brief(id string, by agentproto.IssueAuthor, told int64) (string, int64) {
	b.t.Helper()
	turn, err := b.Brief(id, by, told, "dev-remote", "")
	if err != nil {
		b.t.Fatal(err)
	}
	return turn.Text, turn.Told
}

// TestBrief: a session is told once what matters of its task, then only what
// others changed.
func TestBrief(t *testing.T) {
	b := newBench(t)
	me := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: "dev", ID: "s1", Name: "Mine"}
	other := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: "dev", ID: "s2", Name: "First look"}
	is, err := b.Create("", you, agentproto.IssueOpen{Title: "Fix the crash", Description: "It crashes.\n- [ ] Find the cause", Stage: "build"},
		decisionRec("Keep the old login page"))
	if err != nil {
		t.Fatal(err)
	}
	if turn, err := b.Brief(is.ID, me, 0, "dev-remote", ""); err != nil || !turn.Unlinked || turn.Text != "" {
		t.Errorf("a session the task does not link is told %+v, %v", turn, err)
	}
	b.change(is.ID, "", kong, linkRec(kong, agentproto.Resource{Kind: agentproto.ResourceSession, Device: "dev", ID: "s1"}, agentproto.RelationWorksOn))
	b.change(is.ID, "", other, commentRec(other, "The token is refreshed twice"))
	b.change(is.ID, "", me, commentRec(me, "What I wrote myself"))

	text, told := b.brief(is.ID, me, 0)
	for _, want := range []string{`T-1 · dev-remote, "Fix the crash"`, "stage is build", "Find the cause", "Keep the old login page", `the chat "First look": The token is refreshed twice`, briefRules} {
		if !strings.Contains(text, want) {
			t.Errorf("the brief lacks %q:\n%s", want, text)
		}
	}
	for _, no := range []string{"What I wrote myself", is.ID} {
		if strings.Contains(text, no) {
			t.Errorf("the brief holds %q:\n%s", no, text)
		}
	}

	if text, again := b.brief(is.ID, me, told); text != "" || again != told {
		t.Errorf("nothing changed, and it is told %q", text)
	}
	b.change(is.ID, "", me, stageRec(me, "test"))
	b.change(is.ID, "", you, decisionRec("Ship on Friday"))
	b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordBox, Box: &agentproto.IssueBox{Text: "Find the cause", On: true}})
	text, told = b.brief(is.ID, me, told)
	for _, want := range []string{"The person decided: Ship on Friday", "Done: Find the cause"} {
		if !strings.Contains(text, want) {
			t.Errorf("the news lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "old login") || strings.Contains(text, "stage") {
		t.Errorf("the news repeats what the session knows:\n%s", text)
	}
	// A decision that was changed is news again.
	was := "c2"
	now := "Remove the old login page"
	b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{ID: was, Text: &now}})
	if text, _ = b.brief(is.ID, me, told); !strings.Contains(text, now) || strings.Contains(text, "Friday") {
		t.Errorf("the changed decision is told as:\n%s", text)
	}
}

// TestProp_BriefIsShort: whatever a task holds, a turn carries little of it,
// and every decision is told once.
func TestProp_BriefIsShort(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		word := rapid.SampledFrom([]string{"a", "word", "登录", "– ", "\n", "very long and longer "})
		text := func(label string, n int) string {
			return "x" + strings.Join(rapid.SliceOfN(word, 0, n).Draw(t, label), "")
		}
		s := NewState("i")
		add := func(r rec) {
			r.Seq, r.AtMs, r.By = s.LastSeq()+1, 1, you
			if err := s.Apply(r); err != nil {
				t.Fatal(err)
			}
		}
		add(openRec("A task", text("description", 600)))
		told, times := int64(0), map[string]int{}
		for i := range rapid.IntRange(1, 12).Draw(t, "decisions") {
			add(decisionRec(fmt.Sprintf("<%d> %s", i, text("decision", 80))))
			if !rapid.Bool().Draw(t, "turn") {
				continue
			}
			out := s.news("T-1 · dev", agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s"}, told, "")
			if told == 0 {
				out = s.brief("T-1 · dev", agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s"}, false)
			}
			told = s.LastSeq()
			if len(out) > maxBrief {
				t.Fatalf("the brief has %d bytes", len(out))
			}
			for j := 0; j <= i; j++ {
				times[fmt.Sprint(j)] += strings.Count(out, fmt.Sprintf("<%d>", j))
			}
			if times[fmt.Sprint(i)] == 0 && !strings.Contains(out, "more, which the task tool reads") {
				t.Fatalf("the last decision is not told:\n%s", out)
			}
		}
		for j, n := range times {
			if n > 1 {
				t.Fatalf("decision %s is told %d times", j, n)
			}
		}
	})
}

func TestSpans(t *testing.T) {
	type span = agentproto.IssueSpan
	for _, c := range []struct{ have, add, want []span }{
		{nil, []span{{FromMs: 5}}, []span{{FromMs: 5}}},
		{[]span{{FromMs: 5}}, []span{{FromMs: 5, ToMs: 9}}, []span{{FromMs: 5, ToMs: 9}}},
		{[]span{{FromMs: 5, ToMs: 9}}, []span{{FromMs: 12}}, []span{{FromMs: 5, ToMs: 9}, {FromMs: 12}}},
		// Stretches that touch are one.
		{[]span{{}}, []span{{FromMs: 12}}, []span{{}}},
		{[]span{{}}, []span{{FromMs: 12, ToMs: 20}}, []span{{ToMs: 20}}},
		// Told late and out of order.
		{[]span{{FromMs: 12}}, []span{{FromMs: 5, ToMs: 9}}, []span{{FromMs: 5, ToMs: 9}, {FromMs: 12}}},
	} {
		if got := mergeSpans(c.have, c.add); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%v and %v give %v, want %v", c.have, c.add, got, c.want)
		}
	}
}

// TestProp_StretchesHaveOneTask: whatever stretches of a chat are given to tasks
// or taken from them, each time belongs to the task that got it last.
func TestProp_StretchesHaveOneTask(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		const until = 12
		want := [until + 1]string{}
		var have []Owned
		draw := func(name string) agentproto.IssueSpan {
			from := rapid.Int64Range(0, until-1).Draw(t, name+" from")
			to := rapid.Int64Range(from, until).Draw(t, name+" to")
			if to == from {
				to = 0
			}
			return agentproto.IssueSpan{FromMs: from, ToMs: to}
		}
		in := func(s agentproto.IssueSpan, at int64) bool { return at >= s.FromMs && at < end(s) }
		for range rapid.IntRange(1, 8).Draw(t, "steps") {
			s, task := draw("stretch"), rapid.SampledFrom([]string{"", "a", "b", "c"}).Draw(t, "task")
			if task == "" {
				have = Take(have, s)
			} else {
				have = Give(have, Owned{Issue: agentproto.IssueRef{ID: task}, Span: s})
			}
			for at := range want {
				if in(s, int64(at)) {
					want[at] = task
				}
			}
		}
		for at := range want {
			var got []string
			for _, task := range []string{"a", "b", "c"} {
				for _, s := range SpansOf(have, agentproto.IssueRef{ID: task}) {
					if in(s, int64(at)) {
						got = append(got, task)
					}
				}
			}
			if strings.Join(got, "+") != want[at] {
				t.Fatalf("at %d the chat is for %q, want %q, of %+v", at, got, want[at], have)
			}
		}
	})
}

// TestNobodyWritesOverAChange: a chat that knows an older text than the one that
// stands does not replace it, and one that read it does.
func TestNobodyWritesOverAChange(t *testing.T) {
	b := newBench(t)
	a := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: "dev", ID: "s1"}
	other := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: "dev", ID: "s2"}
	is, err := b.Create("", you, agentproto.IssueOpen{Title: "Sign in", Description: "Old\n- [ ] Try it"})
	if err != nil {
		t.Fatal(err)
	}
	for _, by := range []agentproto.IssueAuthor{a, other} {
		b.change(is.ID, "", kong, linkRec(kong, agentproto.Resource{Kind: agentproto.ResourceSession, Device: by.Device, ID: by.ID}, agentproto.RelationWorksOn))
	}
	write := func(by agentproto.IssueAuthor, text string, read int64) error {
		_, err := b.Change(is.ID, "", by, rec{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Description: &text, Read: read}})
		return err
	}
	_, told := b.brief(is.ID, a, 0)
	for why, by := range map[string]agentproto.IssueAuthor{"the user": you, "another chat": other} {
		if err := write(by, "New from "+why+"\n- [ ] Try it", 0); err != nil {
			t.Fatal(err)
		}
		if err := write(a, "Mine", told); !errors.Is(err, ErrRefused) {
			t.Errorf("a chat wrote over what %s changed: %v", why, err)
		}
		_, told = b.brief(is.ID, a, told)
	}
	b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordBox, Box: &agentproto.IssueBox{Text: "Try it", On: true}})
	if err := write(a, "Mine", told); !errors.Is(err, ErrRefused) {
		t.Errorf("a chat wrote over a ticked box: %v", err)
	}
	_, told = b.brief(is.ID, a, told)
	b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: ptr("Fine")}})
	if err := write(a, "Mine", told); err != nil {
		t.Errorf("a chat that knows the text: %v", err)
	}
	if err := write(a, "Mine again", told); err != nil {
		t.Errorf("its own change is none it has to read: %v", err)
	}
}

// TestClosedTaskStays: a chat that goes on after the task was closed is told so,
// and changes nothing of it but may still comment.
func TestClosedTaskStays(t *testing.T) {
	b := newBench(t)
	a := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: "dev", ID: "s1"}
	is := b.create("", "Sign in", linkRec(kong, agentproto.Resource{Kind: agentproto.ResourceSession, Device: "dev", ID: "s1"}, agentproto.RelationWorksOn))
	b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: agentproto.IssueCompleted}})
	edit := rec{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: ptr(agentproto.IssueStageTest)}}
	if _, err := b.Change(is.ID, "", a, edit); !errors.Is(err, ErrRefused) {
		t.Errorf("a closed task was changed: %v", err)
	}
	b.change(is.ID, "", a, rec{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: ptr("One more thing")}})
	turn, err := b.Brief(is.ID, a, 0, "dev-remote", "")
	if err != nil || !turn.Closed || !strings.Contains(turn.Text, briefClosed) || strings.Contains(turn.Text, briefRules) {
		t.Errorf("told of a closed task: %+v, %v", turn, err)
	}
	b.change(is.ID, "", a, rec{Kind: agentproto.IssueRecordReopen, Reopen: &agentproto.IssueReopen{Said: &agentproto.IssueQuote{Device: "dev", SessionID: "s1", Text: "open it again"}}}, edit)
}

// TestARunKeepsTheStage: a chat that does a node of a run leaves to the run what
// the run does, and does not hear of it as news.
func TestARunKeepsTheStage(t *testing.T) {
	b := newBench(t)
	a := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: "dev", ID: "s1"}
	run := agentproto.IssueAuthor{Kind: agentproto.IssueByKong, Device: "dev", ID: "flow-1", Name: "Development"}
	flow := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: "dev", ID: "flow-1"}
	is := b.create("", "Sign in", linkRec(kong, flow, agentproto.RelationWorksOn),
		linkRec(kong, agentproto.Resource{Kind: agentproto.ResourceSession, Device: "dev", ID: "s1"}, agentproto.RelationWorksOn))
	told := func(after int64, of string) (string, int64) {
		t.Helper()
		turn, err := b.Brief(is.ID, a, after, "dev-remote", of)
		if err != nil {
			t.Fatal(err)
		}
		return turn.Text, turn.Told
	}
	first, seq := told(0, "flow-1")
	if !strings.Contains(first, briefInRun) || strings.Contains(first, briefRules) {
		t.Errorf("a chat of the run is told:\n%s", first)
	}
	if text, _ := told(0, "flow-2"); !strings.Contains(text, briefRules) {
		t.Errorf("a chat of a run that does not work on the task is told:\n%s", text)
	}
	b.change(is.ID, "", run, rec{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: ptr(agentproto.IssueStageTest)}})
	if text, _ := told(seq, "flow-1"); text != "" {
		t.Errorf("what the run did is news to its own chat:\n%s", text)
	}
	if text, _ := told(seq, ""); !strings.Contains(text, "The stage is now test.") {
		t.Errorf("another chat hears:\n%s", text)
	}
	b.change(is.ID, "", kong, rec{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{LinkID: "l2", ResourceSeen: agentproto.ResourceSeen{State: agentproto.SeenClosed}}})
	if text, _ := told(0, "flow-1"); !strings.Contains(text, briefRules) {
		t.Errorf("once the run is over its chat is told:\n%s", text)
	}
}

// TestChatHearsOfEveryProperty: what the user sets on the page reaches the chat
// that keeps the task true.
func TestChatHearsOfEveryProperty(t *testing.T) {
	b := newBench(t)
	a := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, Device: "dev", ID: "s1"}
	is := b.create("", "Sign in", linkRec(kong, agentproto.Resource{Kind: agentproto.ResourceSession, Device: "dev", ID: "s1"}, agentproto.RelationWorksOn))
	_, told := b.brief(is.ID, a, 0)
	set := func(priority string, labels ...string) {
		b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Priority: &priority, Labels: &labels}})
	}
	expect := func(told int64, want ...string) int64 {
		t.Helper()
		text, next := b.brief(is.ID, a, told)
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("not told %q:\n%s", w, text)
			}
		}
		return next
	}
	set("low", "later", "web")
	told = expect(told, "New priority: low.", "New labels: later, web.")
	expect(0, "Its priority is low.", "Its labels: later, web.")
	set("")
	expect(told, "It has no priority any more.", "It has no labels any more.")
}
