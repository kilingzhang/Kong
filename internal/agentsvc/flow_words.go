//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// What a run asks the user and what came of it, for an agent: the chat of the
// run is told with these words, and read of the flow tool shows them. They say
// what the card says that the user looks at (docs/specs/workflows.md 7.1).

// flowInWords is what a run has to say as it stands: its question with all the
// user needs to answer it, or what came of it, "" for neither.
// A Bot answers with the exit alone, which its tool takes.
func flowInWords(f agentproto.Flow) string {
	if d, ok := f.Decision(); ok {
		return flowDecisionWords(d, f.Owner.Kind == agentproto.FlowOwnerBot)
	}
	if o, ok := f.Outcome(); ok {
		return strings.TrimSpace(flowOutcomeWords(o) + "\n" + lastAnswerWords(f))
	}
	return ""
}

func flowDecisionWords(d agentproto.FlowDecision, bot bool) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	if d.Asks != "" {
		line("The question: %s", d.Asks)
	}
	shownWords(line, d.FlowShown, d.Kind == agentproto.FlowDecidePlan)
	factWords(line, d.Checks, d.Settled, d.ItemsDone)
	if len(d.Open) > 0 {
		line("Findings, each with its key:")
		for _, x := range d.Open {
			where := ""
			if x.Where != "" {
				where = " (" + x.Where + ")"
			}
			line("- [%s] %s%s", x.Key, x.Text, where)
		}
	}
	if len(d.Differs) > 0 {
		names := make([]string, 0, len(d.Differs))
		for _, fit := range d.Differs {
			names = append(names, fmt.Sprintf("%s (%s)", fit.Name, fit.How))
		}
		line("In this run other than in the Workflow: %s", strings.Join(names, ", "))
	}
	if len(d.Answers) > 0 {
		if bot {
			line("What the user can say, as the exit of action answer:")
		} else {
			line("What the user can say, as action answer with node %s:", d.Node)
		}
		for _, a := range d.Answers {
			text := "exit " + a.Exit
			if bot && len(a.Covers) > 0 {
				text += "+" + strings.Join(a.Covers, "+")
			}
			if a.Name != "" {
				text += " (" + a.Name + ")"
			}
			switch {
			case len(a.Covers) > 0 && bot:
				text += ": they agree, and " + strings.Join(a.Covers, ", ") + " may begin too"
			case len(a.Covers) > 0:
				text += fmt.Sprintf(", yes [%s]: they agree, and that node may begin too", strings.Join(a.Covers, ", "))
			case len(a.Holds) > 0:
				text += fmt.Sprintf(": they agree, and %s asks once more", strings.Join(a.Holds, ", "))
			case a.Exit == agentproto.FlowExitOK && a.Name == "":
				text += ": they agree"
			}
			line("- %s", text)
		}
		switch d.Kind {
		case agentproto.FlowDecidePlan, agentproto.FlowDecideResult:
			line("- exit no, with their words in text: something has to change. The work goes back and goes on from what is there")
		case agentproto.FlowDecideOpen:
			if bot {
				break
			}
			line("- with pick, the keys of the findings they mean, when they do not mean all; their words go in text")
			line("- what they want done another time becomes a task of its own with action make_tasks and pick")
		}
	}
	return strings.TrimSpace(b.String())
}

func flowOutcomeWords(o agentproto.FlowOutcome) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	shownWords(line, o.FlowShown, false)
	factWords(line, o.Checks, o.Settled, o.ItemsDone)
	if len(o.Left) > 0 {
		line("Found, and left open by the user's own answer:")
		for _, x := range o.Left {
			line("- %s", strings.TrimSpace(x.Text+" "+x.Where))
		}
	}
	for _, a := range o.After {
		line("%s: %s", a.Name, a.Text)
	}
	return strings.TrimSpace(b.String())
}

// lastAnswerWords is what the user said last in a run, so that whoever tells
// them how it ended knows that it was their answer.
func lastAnswerWords(f agentproto.Flow) string {
	for _, v := range slices.Backward(f.Visits) {
		if said := f.Answered(v); said != "" {
			n, _ := f.Drawing.Node(v.Node)
			return fmt.Sprintf("The user's last answer, at %q: %s", firstNonEmptyString(n.Name, v.Node), said)
		}
	}
	return ""
}

func shownWords(line func(string, ...any), s agentproto.FlowShown, plan bool) {
	if s.Short != "" {
		line("In a sentence: %s", s.Short)
	}
	for i, item := range s.Items {
		text := fmt.Sprintf("%d. %s", i+1, item.Text)
		if item.Proof != "" {
			text = strings.TrimRight(text, ".。") + ". Proof: " + item.Proof
		}
		if !plan && !item.Done {
			text += " (not done)"
		}
		line("%s", text)
	}
	if s.Leaves != "" {
		line("Left alone: %s", s.Leaves)
	}
	if len(s.Pictures) > 0 {
		paths := make([]string, 0, len(s.Pictures))
		for _, p := range s.Pictures {
			paths = append(paths, p.Path)
		}
		line("Pictures the user sees with it: %s", strings.Join(paths, ", "))
	}
}

func factWords(line func(string, ...any), checks, settled, items int) {
	var facts []string
	fact := func(n int, one, many string) {
		switch {
		case n == 1:
			facts = append(facts, "1 "+one)
		case n > 1:
			facts = append(facts, fmt.Sprintf("%d %s", n, many))
		}
	}
	fact(checks, "check holds", "checks hold")
	fact(settled, "finding of the reviewers is settled", "findings of the reviewers are settled")
	fact(items, "item of the plan is done", "items of the plan are done")
	if len(facts) > 0 {
		line("Kong knows: %s.", strings.Join(facts, ", "))
	}
}
