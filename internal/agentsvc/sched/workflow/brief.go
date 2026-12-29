//go:build !ios && !android

package workflow

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// maxBrief bounds what a node's session is given when its turn starts
// (docs/specs/workflows.md 5).
const maxBrief = 4096

// part is one piece of a brief. When the whole is too long, the pieces that
// can give way are shortened, the last ones first, never below least.
type part struct {
	text  string
	least int
	fixed bool
}

// brief is what the session of a node is given: what is wanted, its node and
// how it is judged, what the node before left, and in a later round the
// findings that are still open. whole says the session has not been told
// about this visit yet; a session that is only asked to go on gets the
// short form. more is what the engine adds to what the run knows.
func brief(st *flow.State, v agentproto.FlowVisit, whole bool, more notes) string {
	start := st.Start()
	node, _ := st.Graph().Node(v.Node)
	var parts []part
	add := func(least int, format string, args ...any) {
		parts = append(parts, part{text: fmt.Sprintf(format, args...), least: least})
	}
	fixed := func(format string, args ...any) {
		parts = append(parts, part{text: fmt.Sprintf(format, args...), fixed: true})
	}

	fixed("You do one node of the Workflow run %q. Kong moves the run from node to node and judges each; you do only this node.", start.Name)
	fixed("Your node: %s%s", node.Name, roundText(v))
	if node.Work != "" {
		add(200, "%s", node.Work)
	}
	fixed("%s", ending(st, node, v))
	at := worksIn(st, v)
	if c := v.Copy; c != nil && len(c.Conflicts) > 0 {
		fixed("What you did and what a node beside yours did do not merge: %s. In your folder, run `git merge %s`, resolve it so that both hold, run the checks, and say done again.", strings.Join(c.Conflicts, ", "), start.Branch)
	}
	if !whole {
		if open := findings(v.Given, 160, 0); open != "" {
			add(200, "Still open:\n%s", open)
		}
		return fit(parts)
	}

	if start.Worktree && start.Folder != "" && node.Kind == agentproto.FlowNodeAgent {
		if at.Branch != start.Branch {
			fixed("Other nodes of the run change files at the same time, so you work in a folder of your own, on the branch %s. When you say done, Kong merges your work into the run's branch %s and judges it there: do not do that yourself.", at.Branch, start.Branch)
		} else {
			fixed("The run works in its own copy of the project, on the branch %s. Other nodes work in the same folder after you.", start.Branch)
		}
	}
	parts = append(parts, background(st, node, v, more)...)
	add(0, "The rest can be read with your tools: the run with the flow tool (action read), the task, earlier sessions, and the changes in the folder.")
	return fit(parts)
}

// roundText is the round of a visit after the first, behind the node's name.
func roundText(v agentproto.FlowVisit) string {
	if v.Round > 1 {
		return fmt.Sprintf(", round %d", v.Round)
	}
	return ""
}

// background is what whoever does a node has to know beside its work: what is
// wanted and agreed, how it is judged, what the node before left, and what is
// still open.
func background(st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit, more notes) []part {
	var parts []part
	add := func(least int, format string, args ...any) {
		parts = append(parts, part{text: fmt.Sprintf(format, args...), least: least})
	}
	if wanted := st.Start().Wanted; wanted != "" {
		add(200, "Wanted:\n%s", wanted)
	}
	if more.files != "" {
		parts = append(parts, part{text: more.files, fixed: true})
	}
	if plan := st.Graph().Plan(); plan != "" && plan != node.ID {
		if text, ok := st.Result(plan, ""); ok {
			add(150, "Agreed in the plan:\n%s", text)
		}
	}
	if judged := judgedBy(node); judged != "" {
		add(80, "It holds when:\n%s", judged)
	}
	for _, l := range leftBefore(st, v) {
		add(120, "%s left for you:\n%s", l.name, l.text)
	}
	if v.Say != "" && !slices.ContainsFunc(v.Given, func(f agentproto.FlowFinding) bool { return f.ByUser && f.Text == v.Say }) {
		add(120, "The user says:\n%s", v.Say)
	}
	if open := findings(v.Given, 260, 300); open != "" {
		head := "Still open, to be settled now:"
		if v.How == agentproto.FlowAgain {
			head = "Run once more. Last time this was open:"
		}
		add(300, "%s\n%s", head, open)
	}
	if node.Kind == agentproto.FlowNodeReview {
		last, remarks := lastFindings(st, v)
		if last != "" {
			add(200, "Your findings of the round before. Look at whether they are settled and at what changed since, not at everything again; give one that is still open its key again:\n%s", last)
		} else if set := findings(toSettle(st, v), 200, 0); set != "" {
			add(200, "This was to be settled by the work you judge:\n%s", set)
		}
		if remarks != "" {
			add(100, "Your remarks of the round before, which held nothing up. Give one that is still so its key again, and leave out what is settled:\n%s", remarks)
		}
		if filed := filedFindings(st); filed != "" {
			add(100, "These are tasks of their own now, so leave them out:\n%s", filed)
		}
	}
	if v.Fresh || v.Head > 0 {
		if tried := triedBefore(st, v); tried != "" {
			add(100, "A session before you tried this and left:\n%s", tried)
		} else if v.How != agentproto.FlowStartOver && node.Kind == agentproto.FlowNodeAgent && begunBefore(st, v) {
			add(100, "Another session began this node and was taken off it. What it changed is in the folder: look at that first, and go on from there.")
		}
	}
	if more.hive != "" {
		add(200, "%s", more.hive)
	}
	if more.address != "" && node.Kind == agentproto.FlowNodeAgent {
		parts = append(parts, part{text: fmt.Sprintf("Calls from outside to this run come in at %s and reach %s. Give the address to whatever has to report back, and to nobody else.", more.address, listeners(st)), fixed: true})
	}
	return parts
}

// notes is what a brief has beside what the run itself knows: what an earlier
// hive of the node left, the address for calls from outside, and the files the
// user attached.
type notes struct{ hive, address, files string }

func (m *Module) notes(st *flow.State, v agentproto.FlowVisit) notes {
	return notes{hive: m.hiveNote(st, v), address: m.address(st), files: m.attached(st)}
}

// filesNamed is how many of the attached files a brief names one by one.
const filesNamed = 12

// attached names the files the user attached when they started the run. They lie
// on the computer of the owner's chat.
func (m *Module) attached(st *flow.State) string {
	start := st.Start()
	if len(start.Files) == 0 {
		return ""
	}
	text := "The user attached these files. Read the ones you need"
	if at := start.Owner.Device; at != "" && m.link != nil {
		text += fmt.Sprintf("; they are on %s", m.link.Name(at))
	}
	text += ":\n- " + strings.Join(start.Files[:min(len(start.Files), filesNamed)], "\n- ")
	if more := len(start.Files) - filesNamed; more > 0 {
		text += fmt.Sprintf("\nand %d more in %s", more, filepath.Dir(start.Files[filesNamed]))
	}
	return text
}

// address is where calls to a run come in when a node of it listens for one,
// with its key, so that it is all a caller needs.
func (m *Module) address(st *flow.State) string {
	key := st.Start().Hook
	if key == "" || !st.Drawing().Calls() {
		return ""
	}
	path := flow.HookPath + st.ID() + "/" + key
	if m.world != nil {
		if at := m.world.Address(path); at != "" {
			return at
		}
	}
	return path
}

// listeners names the nodes that listen for a call.
func listeners(st *flow.State) string {
	var names []string
	for _, n := range st.Drawing().Nodes {
		if (agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{n}}).Calls() {
			names = append(names, strconv.Quote(orText(n.Name, n.ID)))
		}
	}
	return "the node " + strings.Join(names, " and the node ")
}

// hiveGoal is the goal of the hive that does a node: the node's work and all
// that whoever does it has to know. Every member is told it.
func hiveGoal(st *flow.State, v agentproto.FlowVisit, more notes) string {
	node, _ := st.Graph().Node(v.Node)
	return fit(append([]part{{text: node.Work, least: 400}}, background(st, node, v, more)...))
}

// hiveBrief is what the lead of a node's hive is told about the run, beside
// what the hive itself tells it.
func hiveBrief(st *flow.State, v agentproto.FlowVisit) string {
	start := st.Start()
	node, _ := st.Graph().Node(v.Node)
	text := fmt.Sprintf(`Your hive does one node of the Workflow run %q: %s%s. The node is finished when the hive is.`, start.Name, node.Name, roundText(v))
	if start.Worktree {
		text += " Kong then takes the hive's work into the run's folder, judges the node, and moves the run on."
	} else {
		text += " Kong then judges the node and moves the run on."
	}
	text += ` Nobody has to say done for it. When it cannot be done this way, call the flow tool with action "stuck" and the reason.`
	if node.Plans {
		text += mayFit
	}
	return text
}

// mayFit tells the session of a node that plans what it may do to the run.
const mayFit = ` You may fit the run to this work: with action "change", add, change, connect, or leave out nodes in ops, with the reason in text. Action "guide" shows how ops are written. The user sees every change before they agree.`

// ending tells a session how its node ends, by its kind.
func ending(st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) string {
	if node.Kind == agentproto.FlowNodeReview {
		text := `You did not do this work, and you change nothing. Judge it against what was wanted and agreed: does the result do it, is something broken, was it proven? Then call the flow tool with action "verdict": holds true, or findings. Each finding says what is wrong, where, and what happens because of it. A matter of taste is a remark: it goes to the user and holds nothing up. The user reads all of them: write in their language, and begin each with one short sentence that says by itself what is wrong.`
		if reasons := reasonsBack(st, node); len(reasons) > 1 {
			text += " When it does not hold, give the reason that fits: " + strings.Join(reasons, " | ") + "."
		}
		return text + showing(st, node, v)
	}
	text := `When your node is finished, call the flow tool with action "done" and a few lines for the next node: what you did, and where it is. When it cannot be done this way, call it with action "stuck" and the reason. Ending your turn without either is not taken as finished.`
	if node.Plans {
		text += mayFit
	}
	if node.Reaches {
		text += " This node reaches others or cannot be undone; the user said yes to it."
	}
	return text + showing(st, node, v)
}

// reasonsBack are the reasons the ways back of a judge are for.
func reasonsBack(st *flow.State, node agentproto.FlowNode) []string {
	var out []string
	for _, w := range st.Graph().Out(node.ID, agentproto.FlowExitNo) {
		if w.Why != "" {
			out = append(out, w.Why)
		}
	}
	return out
}

// judgedBy says in lines what a node holds on.
func judgedBy(node agentproto.FlowNode) string {
	var lines []string
	for _, c := range node.Holds {
		switch {
		case c.Words != "":
			lines = append(lines, "- "+c.Words)
		case c.Command != "":
			lines = append(lines, "- this command ends well: "+c.Command)
		case c.Kind == agentproto.FlowFactItems:
			lines = append(lines, "- every item is ticked")
		case len(c.Files) > 0:
			lines = append(lines, "- files: "+strings.Join(c.Files, ", ")+" ("+orText(c.How, agentproto.FlowFilesExist)+")")
		case c.Sense != nil:
			lines = append(lines, "- "+sensedBy(c))
		}
	}
	return strings.Join(lines, "\n")
}

// sensedBy says what a condition waits for to happen.
func sensedBy(c agentproto.FlowCondition) string {
	t, text := *c.Sense, ""
	switch t.Type {
	case agentproto.BotTriggerWebhook:
		text = "a call from outside comes in"
	case agentproto.BotTriggerKongEvent:
		text = strings.Join(t.Events, " or ")
		for _, of := range []string{t.Session, t.Project, t.Device} {
			if of != "" {
				text += " of " + of
			}
		}
	default:
		text = t.WatchedName() + " changes"
	}
	if c.Shows != "" {
		text += ", showing " + c.Shows
	}
	return text
}

// left is what a node left in words.
type left struct{ name, text string }

// leftBefore is what the nearest node before a visit left in words, on the
// way the run came, with what the waits on that way heard, the last first.
func leftBefore(st *flow.State, v agentproto.FlowVisit) []left {
	var out []left
	seen, told := map[string]bool{}, map[string]bool{v.Node: true}
	for at := v.From; at != "" && !seen[at]; {
		seen[at] = true
		prev, ok := st.Visit(at)
		if !ok {
			break
		}
		if prev.Text != "" && !told[prev.Node] {
			told[prev.Node] = true
			n, _ := st.Graph().Node(prev.Node)
			out = append(out, left{orText(n.Name, "The node before"), prev.Text})
			if n.Kind != agentproto.FlowNodeWait {
				break
			}
		}
		at = prev.From
	}
	return out
}

// findings lists findings, each with its key, where it is, and the output
// that shows it.
func findings(list []agentproto.FlowFinding, textMax, outputMax int) string {
	var b strings.Builder
	for _, f := range list {
		if f.Remark {
			continue
		}
		who := ""
		if f.ByUser {
			who = "the user: "
		}
		fmt.Fprintf(&b, "- %s%s", who, cut(f.Text, textMax))
		if f.Where != "" {
			fmt.Fprintf(&b, " (%s)", cut(f.Where, 80))
		}
		b.WriteByte('\n')
		if outputMax > 0 && f.Output != "" {
			for _, line := range strings.Split(cutTail(f.Output, outputMax), "\n") {
				b.WriteString("    " + line + "\n")
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// lastFindings are what a judge found when it judged last, with their keys:
// what had to be settled, and what it left for the user.
func lastFindings(st *flow.State, v agentproto.FlowVisit) (open, remarks string) {
	visits := st.Visits()
	for i := len(visits) - 1; i >= 0; i-- {
		u := visits[i]
		if u.Node != v.Node || u.ID == v.ID || u.Off || u.Exit == "" {
			continue
		}
		view := st.View()
		var b, r strings.Builder
		for _, f := range u.Findings {
			line := fmt.Sprintf("- [%s] %s\n", f.Key, cut(f.Text, 160))
			if !f.Remark {
				b.WriteString(line)
			} else if _, filed := view.FiledAs(agentproto.FlowFinding{Node: u.Node, Key: f.Key}); !filed {
				r.WriteString(line)
			}
		}
		return strings.TrimRight(b.String(), "\n"), strings.TrimRight(r.String(), "\n")
	}
	return "", ""
}

// filedFindings are the findings that somebody else settles, in a task of
// their own.
func filedFindings(st *flow.State) string {
	var b strings.Builder
	view := st.View()
	for _, f := range view.Filed {
		if finding, ok := view.Finding(f.FlowFindingRef); ok {
			fmt.Fprintf(&b, "- %s\n", cut(finding.Text, 160))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// toSettle is what the work before a judge was given to settle.
func toSettle(st *flow.State, v agentproto.FlowVisit) []agentproto.FlowFinding {
	seen := map[string]bool{}
	for at := v.From; at != "" && !seen[at]; {
		seen[at] = true
		prev, ok := st.Visit(at)
		if !ok {
			return nil
		}
		if n, _ := st.Graph().Node(prev.Node); n.Kind == agentproto.FlowNodeAgent {
			return prev.Given
		}
		at = prev.From
	}
	return nil
}

// triedBefore is what earlier visits of the node left in words.
func triedBefore(st *flow.State, v agentproto.FlowVisit) string {
	var lines []string
	for _, u := range st.Visits() {
		if u.Node == v.Node && u.ID != v.ID && u.Text != "" {
			lines = append(lines, fmt.Sprintf("- round %d: %s", u.Round, cut(u.Text, 200)))
		}
	}
	return strings.Join(lines, "\n")
}

// begunBefore reports whether another session worked on the node already.
func begunBefore(st *flow.State, v agentproto.FlowVisit) bool {
	return v.Head > 0 || slices.ContainsFunc(st.Visits(), func(u agentproto.FlowVisit) bool {
		return u.Node == v.Node && u.ID != v.ID && u.Session != nil
	})
}

// fit joins the parts of a brief and shortens those that can give way, the
// last ones first, until the whole fits.
func fit(parts []part) string {
	size := func() int {
		n := 0
		for _, p := range parts {
			n += len(p.text) + 2
		}
		return n
	}
	for i := len(parts) - 1; i >= 0 && size() > maxBrief; i-- {
		p := &parts[i]
		if p.fixed || len(p.text) <= p.least {
			continue
		}
		over := size() - maxBrief
		p.text = cut(p.text, max(p.least, len(p.text)-over-3))
	}
	texts := make([]string, 0, len(parts))
	for _, p := range parts {
		if p.text != "" {
			texts = append(texts, p.text)
		}
	}
	out := strings.Join(texts, "\n\n")
	if len(out) > maxBrief {
		out = cut(out, maxBrief-3)
	}
	return out
}
