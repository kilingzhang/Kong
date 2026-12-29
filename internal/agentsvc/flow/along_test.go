//go:build !ios && !android

package flow

import (
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func open(key, text string) agentproto.FlowFinding {
	return agentproto.FlowFinding{Key: key, Text: text}
}

func keys(findings []agentproto.FlowFinding) string {
	var out []string
	for _, f := range findings {
		out = append(out, f.Key)
	}
	return strings.Join(out, " ")
}

// TestCodeReviewFixesWhatTheUserChose follows a review whose readers found
// three things: the user keeps two and says how, and that is what the session
// that fixes is given, and what the judge of the fixes looks at.
func TestCodeReviewFixesWhatTheUserChose(t *testing.T) {
	w := newWorld(t, codeReview().Drawing, true)
	w.work = func(node string, round int) (string, *agentproto.FlowVerdict) {
		switch node {
		case "read":
			return agentproto.FlowWorkDone, &agentproto.FlowVerdict{Findings: []agentproto.FlowFinding{open("a", "Loses the draft."), open("b", "Runs twice.")}}
		case "safety":
			return agentproto.FlowWorkDone, &agentproto.FlowVerdict{Findings: []agentproto.FlowFinding{open("c", "Prints the key.")}}
		case "verify":
			return agentproto.FlowWorkDone, &agentproto.FlowVerdict{Findings: []agentproto.FlowFinding{open("a", "Loses the draft."), open("b", "Runs twice."), open("c", "Prints the key.")}}
		}
		return agentproto.FlowWorkDone, nil
	}
	w.answer = func(node string, _ int, _ bool) string {
		if node == "decide" || node == "accept" {
			return ""
		}
		return agentproto.FlowExitOK
	}
	w.run(200)
	d, ok := w.s.View().Decision()
	if !ok || d.Kind != agentproto.FlowDecideOpen || d.Node != "decide" || keys(d.Open) != "a b c" {
		t.Fatalf("the user is asked what is to become of the findings: %+v", d)
	}
	if len(d.Answers) != 3 || d.Answers[0].Name != "Fix these" || len(d.Answers[0].Covers) != 0 || !slices.Equal(d.Answers[1].Covers, []string{"post"}) || len(d.Answers[2].Covers) != 0 {
		t.Fatalf("posting is asked for once, by its own button: %+v", d.Answers)
	}
	recs, err := w.s.Answer(d.Visit, agentproto.FlowExitOK, "Keep the old format.", nil, []string{"a", "c"})
	w.must(you, recs, err)
	w.run(200)
	fix := w.s.last("fix")
	if fix == nil || keys(fix.given) != "a c" || fix.say != "Keep the old format." || fix.back {
		t.Fatalf("the fix is given what the user chose, with their words: %+v", fix)
	}
	if again := w.s.last("again"); again == nil || len(again.given) != 0 || again.say != "" {
		t.Fatalf("what was done with is not handed on: %+v", again)
	}
	d, ok = w.s.View().Decision()
	if !ok || d.Kind != agentproto.FlowDecideResult || d.Node != "accept" || d.Settled != 3 {
		t.Fatalf("then the user accepts the fixes: %+v", d)
	}
	w.checkReplay()
}

// TestAStuckFixComesBackWithWhatIsOpen has the session that fixes give up: the
// user is asked again and sees why, with the findings that are still open.
func TestAStuckFixComesBackWithWhatIsOpen(t *testing.T) {
	w := newWorld(t, codeReview().Drawing, true)
	w.work = func(node string, _ int) (string, *agentproto.FlowVerdict) {
		switch node {
		case "read", "verify":
			return agentproto.FlowWorkDone, &agentproto.FlowVerdict{Findings: []agentproto.FlowFinding{open("a", "Loses the draft.")}}
		case "fix":
			return agentproto.FlowWorkStuck, nil
		}
		return agentproto.FlowWorkDone, nil
	}
	w.answer = func(node string, round int, _ bool) string {
		if node == "decide" && round > 1 {
			return ""
		}
		return agentproto.FlowExitOK
	}
	w.run(200)
	d, ok := w.s.View().Decision()
	if !ok || d.Node != "decide" || len(d.Open) != 2 || d.Open[1].Key != "a" || !strings.HasPrefix(d.Open[0].Key, "stuck:fix") {
		t.Fatalf("the user sees why it is stuck and what is open: %+v", d.Open)
	}
}

func TestNothingFoundEndsTheReview(t *testing.T) {
	w := newWorld(t, codeReview().Drawing, true)
	w.run(200)
	if sum := w.s.Summary(); sum.State != agentproto.FlowOver || sum.EndName != "Nothing to fix" {
		t.Fatalf("a review that finds nothing asks nobody: %+v", sum)
	}
}

// TestOneYesAcceptsAndMerges is the answer that covers what brings the result
// out, and the one that does not.
func TestOneYesAcceptsAndMerges(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer int
		state  string
	}{{"accept and merge", 0, agentproto.FlowOver}, {"accept only", 1, agentproto.FlowWaiting}} {
		w := newWorld(t, development().Drawing, true)
		w.answer = func(node string, _ int, first bool) string {
			if node == "accept" || first {
				return ""
			}
			return agentproto.FlowExitOK
		}
		w.run(200)
		d, _ := w.s.View().Decision()
		if d.Kind != agentproto.FlowDecideResult || len(d.Answers) != 2 || !slices.Equal(d.Answers[0].Covers, []string{"merge"}) || !slices.Equal(d.Answers[1].Holds, []string{"merge"}) {
			t.Fatalf("%s: %+v", tc.name, d)
		}
		a := d.Answers[tc.answer]
		recs, err := w.s.Answer(d.Visit, a.Exit, "", a.Covers, nil)
		w.must(you, recs, err)
		w.run(200)
		if sum := w.s.Summary(); sum.State != tc.state {
			t.Fatalf("%s: %+v", tc.name, sum)
		}
		if tc.answer == 1 {
			if d, _ := w.s.View().Decision(); d.Kind != agentproto.FlowDecideReach || d.Node != "merge" {
				t.Fatalf("the merge still waits for its own yes: %+v", d)
			}
		}
	}
}

// TestThePlansItemsAreLookedAt has a run without a task: its items are those
// the plan lists, and Kong looks at what the nodes said of them.
func TestThePlansItemsAreLookedAt(t *testing.T) {
	w := newWorld(t, development().Drawing, true)
	w.work = func(string, int) (string, *agentproto.FlowVerdict) { return "", nil }
	w.answer = func(node string, _ int, _ bool) string {
		if node == "accept" {
			return ""
		}
		return agentproto.FlowExitOK
	}
	done := func(node string, shown *agentproto.FlowShown) {
		t.Helper()
		w.run(200)
		v := w.s.last(node)
		w.must(kong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: v.id, State: agentproto.FlowWorkDone, Text: "Done.", Shown: shown}}}, nil)
	}
	done("plan", &agentproto.FlowShown{Short: "Two things.", Items: []agentproto.FlowItem{{Text: "A panel", Proof: "Look at it"}, {Text: "The keys work", Proof: "A test"}}})
	if left, total := w.s.ItemsLeft(nil); len(left) != 2 || total != 2 {
		t.Fatalf("both are open: %v of %d", left, total)
	}
	w.run(200)
	if left, _ := w.s.ItemsLeft([]agentproto.FlowItem{{Text: "the keys  work", Done: true}}); !slices.Equal(left, []string{"A panel"}) {
		t.Fatalf("one is left: %v", left)
	}
	done("build", &agentproto.FlowShown{Short: "Both work.", Items: []agentproto.FlowItem{{Text: "Panel is there", Done: true}, {Text: "Keys", Done: true}}})
	if left, _ := w.s.ItemsLeft(nil); len(left) != 0 {
		t.Fatalf("said in other words and in order, both are done: %v", left)
	}
}

func TestFullAccessAsksForNoCommand(t *testing.T) {
	for _, tc := range []struct {
		mode string
		asks bool
	}{{agentproto.RuntimeModeFullAccess, false}, {"", false}, {agentproto.RuntimeModeAuto, true}, {agentproto.RuntimeModeWorkspaceWrite, true}} {
		w := newWorld(t, smallFix().Drawing, true)
		w.s.start.Mode = tc.mode
		check, _ := w.s.Drawing().Node("check")
		check.Holds = append(check.Holds, agentproto.FlowCondition{Kind: agentproto.FlowFactCommand, Command: "make check"})
		by := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s-build"}
		w.must(by, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpSet, Node: &check}}}}}, nil)
		if w.s.Trusted("make check") == tc.asks {
			t.Fatalf("mode %q: asks %v", tc.mode, tc.asks)
		}
		look := agentproto.FlowCondition{Kind: agentproto.FlowFactEvent, Sense: &agentproto.BotTrigger{Type: agentproto.BotTriggerWatch, URL: "https://example.org", InBrowser: true}}
		if look.UsesUser() && w.s.conditionTrusted(look) {
			t.Fatalf("mode %q: a look with the user's sign-ins needs their yes", tc.mode)
		}
	}
}
