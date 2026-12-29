package agentproto

import "slices"

// FlowOutcome is what came of a run that reached its end
// (docs/specs/workflows.md 7.3): what was made, what Kong knows of it for a
// fact, and what was done with it.
type FlowOutcome struct {
	FlowShown
	// Whole is all that the node which made it left, From is that node, and
	// Session the one that did it.
	Whole   string      `json:"whole,omitempty"`
	From    string      `json:"from,omitempty"`
	Session *SessionRef `json:"session,omitempty"`

	// Left are the findings the user knows of and left as they are, and
	// Settled how many others are settled.
	Left      []FlowFinding `json:"left,omitempty"`
	Checks    int           `json:"checks,omitempty"`
	Settled   int           `json:"settled,omitempty"`
	ItemsDone int           `json:"items_done,omitempty"`
	// After are the nodes that did something with it, such as the one that
	// merged it, in order.
	After []FlowAfter `json:"after,omitempty"`
}

// FlowAfter is what a node did with what a run made.
type FlowAfter struct {
	Node string `json:"node"`
	Name string `json:"name"`
	Text string `json:"text"`
}

// Outcome is what came of a run that reached an end.
func (f Flow) Outcome() (FlowOutcome, bool) {
	var out FlowOutcome
	if f.State != FlowOver || f.EndedHow == FlowStopped {
		return out, false
	}
	at := map[string]int{}
	end := -1
	for i, v := range f.Visits {
		at[v.ID] = i
		if n, _ := f.Drawing.Node(v.Node); n.Kind == FlowNodeEnd && !v.Off {
			end = i
		}
	}
	if end < 0 {
		return out, false
	}
	out.Left = f.leftOpen()
	var made, judged *FlowVisit
	for id, hops := f.Visits[end].From, 0; id != "" && hops < len(f.Visits); hops++ {
		i, ok := at[id]
		if !ok {
			break
		}
		v := f.Visits[i]
		n, _ := f.Drawing.Node(v.Node)
		id = v.From
		if v.Skipped || v.Text == "" && v.Shown.Empty() || n.Kind == FlowNodeAsk {
			continue
		}
		if n.Kind == FlowNodeReview {
			if judged == nil {
				judged = &v
			}
			continue
		}
		if n.Plans && judged != nil {
			// Nothing was made after the plan: what the last judge says of
			// it is what came of the run.
			made = judged
			break
		}
		if !n.Reaches {
			made = &v
			break
		}
		text := firstSentence(v.Text)
		if v.Shown != nil && v.Shown.Short != "" {
			text = v.Shown.Short
		}
		out.After = append(out.After, FlowAfter{Node: v.Node, Name: n.Name, Text: text})
	}
	slices.Reverse(out.After)
	if made == nil && len(out.After) == 0 {
		made = judged
	}
	if made != nil {
		if made.Shown != nil {
			out.FlowShown = *made.Shown.Clone()
		}
		if out.Short == "" {
			out.Short = firstSentence(made.Text)
		}
		out.Whole, out.From, out.Session = made.Text, made.Node, made.Session
	}
	out.Pictures = f.pictures(made, f.Visits[end])
	out.Checks, out.ItemsDone = f.holds(f.Visits[end].Node)
	out.Settled = f.settled(out.Left)
	return out, made != nil || len(out.After) > 0 || len(out.Left) > 0
}

// leftOpen are the findings that the user was shown and that no node was given
// after their answer: they ended the run with them, or picked others.
func (f Flow) leftOpen() []FlowFinding {
	var out []FlowFinding
	for _, v := range f.Visits {
		if n, _ := f.Drawing.Node(v.Node); n.Kind != FlowNodeAsk || v.Off || v.Skipped || v.Exit == "" {
			continue
		}
		taken := map[string]bool{}
		for _, u := range f.Visits {
			if n, _ := f.Drawing.Node(u.Node); u.From != v.ID || u.Off || n.Kind == FlowNodeEnd {
				continue
			}
			for _, x := range u.Given {
				taken[x.Key] = true
			}
		}
		for _, x := range openFindings(v.Given) {
			out = slices.DeleteFunc(out, func(o FlowFinding) bool { return o.Key == x.Key })
			if !taken[x.Key] {
				out = append(out, x)
			}
		}
	}
	return out
}

// Answered is what the user said at a visit that asked, as its button names
// it, "" for a visit that got no answer.
func (f Flow) Answered(v FlowVisit) string {
	n, _ := f.Drawing.Node(v.Node)
	if n.Kind != FlowNodeAsk || v.Off || v.Skipped || v.Exit == "" {
		return ""
	}
	for _, e := range n.Exits {
		if e.ID == v.Exit && e.Name != "" {
			return e.Name
		}
	}
	switch v.Exit {
	case FlowExitOK:
		return "Yes"
	case FlowExitNo:
		return "No"
	}
	return v.Exit
}
