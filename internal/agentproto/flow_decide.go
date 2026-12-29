package agentproto

import (
	"slices"
	"strconv"
	"strings"
)

// What a run asks the user, with all they need to answer it
// (docs/specs/workflows.md 7.1). The sessions of the nodes leave the words and
// the pictures, Kong adds what it knows for a fact, and every place that asks
// the user shows the same: the line over a message box, the canvas, a task, a
// phone, a notification, and the chat that is told of the run.

// FlowShown is what the session of a node leaves for the user to read. The
// next node reads the text beside it.
type FlowShown struct {
	// Short is one plain sentence in the user's language: what is planned, or
	// what came of it.
	Short string `json:"short,omitempty"`
	// Items are the pieces of a plan with how each is proven, or the pieces
	// that are done with what proved them.
	Items []FlowItem `json:"items,omitempty"`
	// Leaves is what the work leaves alone, or how large it is.
	Leaves string `json:"leaves,omitempty"`
	// Pictures are files to look at.
	Pictures []FlowPicture `json:"pictures,omitempty"`
}

// Empty reports whether there is nothing in it.
func (s *FlowShown) Empty() bool {
	return s == nil || s.Short == "" && s.Leaves == "" && len(s.Items) == 0 && len(s.Pictures) == 0
}

// Clone returns a copy that shares nothing with s.
func (s *FlowShown) Clone() *FlowShown {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Items, cp.Pictures = slices.Clone(s.Items), slices.Clone(s.Pictures)
	return &cp
}

// FlowItem is one piece of a plan.
type FlowItem struct {
	Text  string `json:"text"`
	Proof string `json:"proof,omitempty"`
	// Done is said by the node that did it.
	Done bool `json:"done,omitempty"`
}

// FlowPicture is a picture at a path on a computer: Device, or the run's own.
type FlowPicture struct {
	Path   string `json:"path"`
	Device string `json:"device,omitempty"`
}

// What a run can ask the user.
const (
	// FlowDecidePlan: is this what is to be done?
	FlowDecidePlan = "plan"
	// FlowDecideResult: is this what was wanted?
	FlowDecideResult = "result"
	// FlowDecideOpen: what is to become of what was found?
	FlowDecideOpen = "open"
	// FlowDecideReach: may the node begin that reaches others?
	FlowDecideReach = "reach"
	// FlowDecideRun: may Kong run what an agent put in?
	FlowDecideRun = "run"
	// FlowDecideScript: what a script asks, with answers of its own.
	FlowDecideScript = "script"
	// FlowDecideStuck: the run stands still, and a yes does not help.
	FlowDecideStuck = "stuck"
)

// FlowDecision is what a run asks the user.
type FlowDecision struct {
	Kind string `json:"kind"`
	// Visit and Node are the one that asks, and Name what the node is called.
	Visit string `json:"visit,omitempty"`
	Node  string `json:"node"`
	Name  string `json:"name,omitempty"`
	// Asks is the question in the words of the node, or Kong's.
	Asks string `json:"asks,omitempty"`
	FlowShown
	// Whole is all that the node before left, From is that node, and Session
	// the one that did it.
	Whole   string      `json:"whole,omitempty"`
	From    string      `json:"from,omitempty"`
	Session *SessionRef `json:"session,omitempty"`
	// Checks counts the conditions that Kong found to hold, Settled what
	// judges found on the way that is settled now, and ItemsDone the items
	// that are done, where Kong knows that all are.
	Checks    int `json:"checks,omitempty"`
	Settled   int `json:"settled,omitempty"`
	ItemsDone int `json:"items_done,omitempty"`
	// Open are the findings the answer is about.
	Open []FlowFinding `json:"open,omitempty"`
	// Differs are the nodes in which the run is another than its Workflow, as
	// far as the user has not said yes to them yet.
	Differs []FlowFit `json:"differs,omitempty"`
	// Answers are what the user can say with one press, the yes first.
	Answers []FlowDecideAnswer `json:"answers,omitempty"`
}

// FlowDecideAnswer is one thing the user can say with one press.
type FlowDecideAnswer struct {
	Exit string `json:"exit"`
	// Name is what the node or its script calls it.
	Name string `json:"name,omitempty"`
	// Covers are nodes that reach others and that this yes is for as well, and
	// Holds says that they wait for a yes of their own after this one.
	Covers []string `json:"covers,omitempty"`
	Holds  []string `json:"holds,omitempty"`
}

// Decision is what the run asks the user now.
func (f Flow) Decision() (FlowDecision, bool) {
	if f.State != FlowWaiting {
		return FlowDecision{}, false
	}
	for _, v := range f.Visits {
		if v.State == FlowNodeAsking && v.Wait != nil {
			return f.DecisionOf(v), true
		}
	}
	// It made no progress, or had nowhere to go back to: the node it stopped
	// after did not hold.
	for i := len(f.Visits) - 1; i >= 0; i-- {
		v := f.Visits[i]
		if v.Try != FlowTryUser || v.Off {
			continue
		}
		n, _ := f.Drawing.Node(v.Node)
		d := FlowDecision{Kind: FlowDecideStuck, Visit: v.ID, Node: v.Node, Name: n.Name, Asks: v.Text, Session: v.Session}
		d.Open = openFindings(v.Findings)
		return d, true
	}
	return FlowDecision{}, false
}

// DecisionOf is what a visit asks that waits for the user.
func (f Flow) DecisionOf(v FlowVisit) FlowDecision {
	n, _ := f.Drawing.Node(v.Node)
	d := FlowDecision{Visit: v.ID, Node: v.Node, Name: n.Name, Session: v.Session}
	w := FlowWait{}
	if v.Wait != nil {
		w = *v.Wait
	}
	d.Asks = w.Text
	switch {
	case w.For == FlowWaitFirst:
		d.Kind = FlowDecideRun
		if why, _ := ParseFlowWhy(w.Text); why == FlowWhyReaches {
			d.Kind = FlowDecideReach
			f.tell(&d, v)
		}
		d.Answers = []FlowDecideAnswer{{Exit: FlowExitOK}}
		return d
	case w.For == FlowWaitUser && w.Step > 0:
		d.Kind = FlowDecideScript
		for _, a := range w.Answers {
			d.Answers = append(d.Answers, FlowDecideAnswer{Exit: a.ID, Name: a.Name})
		}
		return d
	case w.For != FlowWaitUser:
		d.Kind = FlowDecideStuck
		return d
	}
	d.Open = openFindings(v.Given)
	f.tell(&d, v)
	d.Answers = f.answersOf(n, d.Kind)
	d.Differs = f.unsaid(v)
	return d
}

// tell fills in what the nodes before a visit left, and what Kong knows of
// them for a fact.
func (f Flow) tell(d *FlowDecision, v FlowVisit) {
	from, plans := f.leftBy(v, len(d.Open) > 0)
	if d.Kind == "" && plans && len(d.Open) == 0 {
		d.Kind = FlowDecidePlan
	}
	if from != nil {
		if d.From, d.Whole, d.Session = from.Node, from.Text, from.Session; from.Shown != nil {
			d.FlowShown = *from.Shown.Clone()
		}
		if d.Short == "" {
			d.Short = firstSentence(from.Text)
		}
	}
	if d.Kind == FlowDecidePlan {
		return
	}
	if d.Kind == "" {
		if d.Kind = FlowDecideResult; len(d.Open) > 0 {
			d.Kind = FlowDecideOpen
		}
	}
	d.Pictures = f.pictures(from, v)
	d.Checks, d.ItemsDone = f.holds(v.Node)
	d.Settled = f.settled(d.Open)
}

// leftBy is the visit whose session did what a visit asks about: the last
// Agent on the way it came, or for findings the last session, which found them.
// plans says that this one plans.
func (f Flow) leftBy(v FlowVisit, judges bool) (from *FlowVisit, plans bool) {
	at := map[string]int{}
	for i, u := range f.Visits {
		at[u.ID] = i
	}
	for id, hops := v.From, 0; id != "" && hops < len(f.Visits); hops++ {
		i, ok := at[id]
		if !ok {
			return nil, false
		}
		u := f.Visits[i]
		n, _ := f.Drawing.Node(u.Node)
		if n.Kind == FlowNodeAgent || judges && n.Kind == FlowNodeReview {
			return &u, n.Plans
		}
		if n.Kind == FlowNodeScript || n.Kind == FlowNodeFlow || n.Kind == FlowNodeEach {
			if u.Text != "" {
				return &u, false
			}
		}
		id = u.From
	}
	return nil, false
}

// pictures are those of the work and of the judges that looked at it since.
func (f Flow) pictures(from *FlowVisit, till FlowVisit) []FlowPicture {
	var out []FlowPicture
	on := from == nil
	for _, u := range f.Visits {
		if u.ID == till.ID {
			break
		}
		if on = on || u.ID == from.ID; !on || u.Off || u.Shown == nil {
			continue
		}
		for _, p := range u.Shown.Pictures {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// holds counts the conditions Kong found to hold on the way to a node, and the
// items that it found to be done.
func (f Flow) holds(node string) (checks, items int) {
	behind := f.Drawing.Graph().Behind(node)
	last := map[string]string{}
	for _, s := range f.Nodes {
		if s.State == FlowNodeDone && behind[s.Node] {
			last[s.Visit] = s.Node
		}
	}
	for _, v := range f.Visits {
		id, ok := last[v.ID]
		if !ok {
			continue
		}
		n, _ := f.Drawing.Node(id)
		for _, fact := range v.Facts {
			if fact.Cond < 0 || fact.Cond >= len(n.Holds) || !fact.OK || fact.Pending {
				continue
			}
			if n.Holds[fact.Cond].Kind != FlowFactItems {
				checks++
				continue
			}
			if why, args := ParseFlowWhy(fact.Output); why == FlowWhyItemsDone && len(args) == 1 {
				if count, err := strconv.Atoi(args[0]); err == nil {
					items = max(items, count)
				}
			}
		}
	}
	return checks, items
}

// settled counts what other sessions found on the way and what does not stand
// open any more.
func (f Flow) settled(open []FlowFinding) int {
	found := map[string]bool{}
	for _, v := range f.Visits {
		n, _ := f.Drawing.Node(v.Node)
		if n.Kind != FlowNodeReview || v.Off || v.Passed || !FlowExitFails(v.Exit) {
			continue
		}
		for _, x := range v.Findings {
			if !x.Remark && !x.ByUser {
				found[x.Key] = true
			}
		}
	}
	for _, x := range open {
		delete(found, x.Key)
	}
	return len(found)
}

// unsaid are the differences from the Workflow that came about since the user
// said yes for the last time.
func (f Flow) unsaid(v FlowVisit) []FlowFit {
	since := int64(0)
	for _, u := range f.Visits {
		n, _ := f.Drawing.Node(u.Node)
		if n.Kind == FlowNodeAsk && u.ID != v.ID && !u.Off && !u.Skipped && u.LeftMs > 0 && u.Exit != "" && !FlowExitFails(u.Exit) {
			since = max(since, u.LeftMs)
		}
	}
	var out []FlowFit
	for _, fit := range f.Fits {
		if fit.AtMs > since {
			out = append(out, fit)
		}
	}
	return out
}

// answersOf are the presses of a node that asks. "Change it" is none of them:
// that is said in words.
func (f Flow) answersOf(n FlowNode, kind string) []FlowDecideAnswer {
	g := f.Drawing.Graph()
	var out []FlowDecideAnswer
	for _, exit := range FlowExitsOf(n) {
		if FlowExitFails(exit) {
			continue
		}
		a := FlowDecideAnswer{Exit: exit}
		if i := slices.IndexFunc(n.Exits, func(e FlowExit) bool { return e.ID == exit }); i >= 0 {
			a.Name = n.Exits[i].Name
		}
		var reach []string
		for _, id := range g.ReachesNext(n.ID, exit) {
			if !slices.Contains(f.Allowed, id) {
				reach = append(reach, id)
			}
		}
		seen := slices.DeleteFunc(g.reachesSeen(n.ID, exit), func(id string) bool { return !slices.Contains(reach, id) })
		switch {
		case len(reach) == 0:
		case exit == FlowExitOK && a.Name == "" && kind == FlowDecideResult && len(seen) == 0:
			a.Holds = reach
		case exit == FlowExitOK && a.Name == "" && kind == FlowDecideResult:
			// One yes to the result and to what brings it out. Who wants to
			// wait with that says only the first.
			a.Covers, a.Holds = seen, slices.DeleteFunc(slices.Clone(reach), func(id string) bool { return slices.Contains(seen, id) })
			out = append(out, a)
			a.Covers, a.Holds = nil, reach
		case exit != FlowExitOK && g.leadsTo(n.ID, exit, reach[0]):
			// The answer is called after what it does.
			a.Covers = reach[:1]
		}
		out = append(out, a)
	}
	return out
}

func openFindings(all []FlowFinding) []FlowFinding {
	var out []FlowFinding
	for _, f := range all {
		if !f.Remark {
			out = append(out, f)
		}
	}
	return out
}

// firstSentence is what stands in for a sentence no node gave: the first line
// of what it left that says something.
func firstSentence(text string) string { return FirstWords(text, 200) }

// FirstWords is the first line of a Markdown text that says something, as
// plain words, cut after room characters.
func FirstWords(text string, room int) string {
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(line, "#>*- \t")); line != "" {
			return PreviewMarkdownSourceWithBudget(PlainDigestText(line), room)
		}
	}
	return ""
}

// ReachesNext are the nodes that reach others and that an exit leads to before
// the user is asked again, in the order of the work.
func (g *FlowGraph) ReachesNext(node, exit string) []string {
	return g.reaches(node, exit, func(FlowNode) bool { return false })
}

// reachesSeen are those of them that bring out what the user has before them.
// Where another node works first, what it makes is not there yet, and a yes to
// sending or merging that would be a yes to something nobody has seen.
func (g *FlowGraph) reachesSeen(node, exit string) []string {
	return g.reaches(node, exit, func(n FlowNode) bool {
		makes := n.Kind == FlowNodeAgent || n.Kind == FlowNodeScript || n.Kind == FlowNodeFlow || n.Kind == FlowNodeEach
		return makes && !n.Reaches && !n.Off
	})
}

func (g *FlowGraph) reaches(node, exit string, stops func(FlowNode) bool) []string {
	on := map[string]bool{}
	var walk func(id, exit string)
	walk = func(id, exit string) {
		for _, w := range g.Out(id, exit) {
			n, _ := g.Node(w.To)
			if g.back[w.ID] || on[w.To] || FlowExitFails(w.Exit) || n.Kind == FlowNodeAsk && !n.Off {
				continue
			}
			if on[w.To] = true; !stops(n) {
				walk(w.To, "")
			}
		}
	}
	walk(node, exit)
	var out []string
	for _, id := range g.Order() {
		if n, _ := g.Node(id); on[id] && n.Reaches && !n.Off {
			out = append(out, id)
		}
	}
	return out
}

// leadsTo reports whether an exit leads straight to a node.
func (g *FlowGraph) leadsTo(node, exit, to string) bool {
	return slices.ContainsFunc(g.Out(node, exit), func(w FlowWire) bool { return w.To == to })
}

// AskedNext reports whether the user reads what a node leaves before another
// session works on it: the next to come after an Agent is a node that asks, or
// one that reaches others and so asks first, or a judge's findings go straight
// to one.
func (g *FlowGraph) AskedNext(node string) bool {
	seen := map[string]bool{}
	asks := func(w FlowWire) bool {
		n, _ := g.Node(w.To)
		return n.Kind == FlowNodeAsk && !n.Off && !g.back[w.ID]
	}
	n, _ := g.Node(node)
	switch n.Kind {
	case FlowNodeReview:
		return slices.ContainsFunc(g.Out(node, FlowExitNo), asks)
	case FlowNodeAgent:
		return g.ahead(node, seen, func(w FlowWire) bool {
			to, _ := g.Node(w.To)
			return asks(w) || to.Reaches && !to.Off && !n.Reaches
		})
	}
	return false
}

// EndsNext reports whether a run is over after a node, so that what the node
// leaves is what the user reads of it.
func (g *FlowGraph) EndsNext(node string) bool {
	n, _ := g.Node(node)
	return n.Kind == FlowNodeAgent && g.ahead(node, map[string]bool{}, func(w FlowWire) bool {
		to, _ := g.Node(w.To)
		return to.Kind == FlowNodeEnd
	})
}

// ItemsNext reports whether Kong looks at the items of the plan before another
// session works on what a node leaves.
func (g *FlowGraph) ItemsNext(node string) bool {
	return g.ahead(node, map[string]bool{}, func(w FlowWire) bool {
		n, _ := g.Node(w.To)
		return !n.Off && slices.ContainsFunc(n.Holds, func(c FlowCondition) bool { return c.Kind == FlowFactItems })
	})
}

// ahead looks for a wire on the way forward from a node, up to the next node
// that does work of its own.
func (g *FlowGraph) ahead(node string, seen map[string]bool, is func(FlowWire) bool) bool {
	for _, w := range g.out[node] {
		if g.back[w.ID] || FlowExitFails(w.Exit) || seen[w.ID] {
			continue
		}
		seen[w.ID] = true
		if is(w) {
			return true
		}
		n, _ := g.Node(w.To)
		if n.Off || n.Kind == FlowNodeCheck || n.Kind == FlowNodeReview || n.Kind == FlowNodeJoin || n.Kind == FlowNodeBranch || n.Kind == FlowNodeWait {
			if g.ahead(w.To, seen, is) {
				return true
			}
		}
	}
	return false
}
