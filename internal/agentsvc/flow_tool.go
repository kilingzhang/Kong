//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// The flow tool (docs/specs/workflows.md 9): what an agent does with
// Workflows and their runs, and `kong flow` for the user. Whatever the user
// can do with a run an agent can too, in the words the user asked for it.

type flowToolInput struct {
	Action   string `json:"action"`
	Run      string `json:"run"`
	Workflow string `json:"workflow"`
	Query    string `json:"query"`
	Over     bool   `json:"over"`

	Name       string   `json:"name"`
	About      string   `json:"about"`
	Wanted     string   `json:"wanted"`
	Task       string   `json:"task"`
	ProjectID  string   `json:"project_id"`
	Everywhere bool     `json:"everywhere"`
	Folder     string   `json:"folder"`
	Yes        []string `json:"yes"`

	Node      string                  `json:"node"`
	Stage     string                  `json:"stage"`
	StartOver bool                    `json:"start_over"`
	Tokens    int64                   `json:"tokens"`
	Exit      string                  `json:"exit"`
	Text      string                  `json:"text"`
	Said      string                  `json:"said"`
	Ops       []agentproto.FlowOp     `json:"ops"`
	Drawing   *agentproto.FlowDrawing `json:"drawing"`
	Who       *agentproto.FlowAgent   `json:"who"`

	Results  map[string]string `json:"results"`
	Holds    bool              `json:"holds"`
	Findings []flowToolFinding `json:"findings"`
	// Short, Items, Leaves, and Pictures are what a node gives the person to
	// read, and Pick the findings they answered about.
	Short    string                `json:"short"`
	Items    []agentproto.FlowItem `json:"items"`
	Leaves   string                `json:"leaves"`
	Pictures []string              `json:"pictures"`
	Pick     []string              `json:"pick"`

	Rule   string                 `json:"rule"`
	Where  string                 `json:"where"`
	Script *agentproto.FlowScript `json:"script"`
	Fields map[string]string      `json:"fields"`
	Own    string                 `json:"own"`
	Kind   *agentproto.FlowKind   `json:"kind"`
	// Version reads an earlier version of a Workflow.
	Version int `json:"version"`

	// Computer is where the run or the Workflow is, or where the run starts.
	Computer string `json:"computer"`
	// GrantsOK says that the person knows what the scripts of a Workflow of
	// another computer may use on the one it starts on.
	GrantsOK bool `json:"grants_ok"`
	// Begin is a start that another computer of the user worked out.
	Begin *agentproto.FlowBegin `json:"begin"`
}

type flowToolFinding struct {
	Text   string `json:"text"`
	Where  string `json:"where"`
	Remark bool   `json:"remark"`
	Unsure bool   `json:"unsure"`
}

// flowsFound is how many runs one answer lists, and flowVersionsShown how
// many versions of a Workflow.
const (
	flowsFound        = 20
	flowVersionsShown = 30
)

// flowCall is one use of the tool.
type flowCall struct {
	*Service
	ctx context.Context
	in  flowToolInput
	// ops are the changes as they were written (wholeNodes).
	ops []json.RawMessage
	// caller is the chat, or nil for the user.
	caller *agentproto.Session
	engine FlowEngine
}

// HandleFlowToolMCP implements `flow` and `kong flow <action>`.
func (s *Service) HandleFlowToolMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	c := flowCall{Service: s, ctx: ctx, engine: s.FlowEngine()}
	if err := json.Unmarshal(rawArgs, &c.in); err != nil {
		return nil, fmt.Errorf("invalid flow arguments: %w", err)
	}
	var err error
	if c.caller, err = s.resolveCaller(ctx, callerSessionID); err != nil {
		return nil, err
	}
	if err := strictFlow(rawArgs); err != nil {
		return nil, err
	}
	var written struct{ Ops []json.RawMessage }
	if json.Unmarshal(rawArgs, &written) == nil {
		c.ops = written.Ops
	}
	// A change of a Workflow is its next version.
	if c.in.Action == "change" && strings.TrimSpace(c.in.Run) == "" && strings.TrimSpace(c.in.Workflow) != "" {
		c.in.Action = "save_template"
	}
	if home := c.runsElsewhere(); home != "" {
		return c.onRunsComputer(home, rawArgs)
	}
	if at, err := c.elsewhere(); err != nil {
		return nil, err
	} else if at != "" {
		out, err := c.on(at, rawArgs)
		if err == nil {
			c.talksOf(out, at)
		}
		return out, err
	}
	if s.sched.flows.mod == nil || c.engine == nil {
		return nil, errors.New("Workflows are not running on this computer")
	}
	run := map[string]func() (any, error){
		"find": c.find, "read": c.read, "start": c.start, "change": c.change, "save_template": c.saveTemplate, "delete_template": c.deleteTemplate,
		"guide": c.guide, "try": c.try, "save_node": c.saveNode, "delete_node": c.deleteNode, "decline": c.decline,
		"pause": c.byHand, "resume": c.byHand, "back": c.byHand, "again": c.byHand, "pass": c.byHand,
		"skip": c.byHand, "give": c.byHand, "end": c.byHand, "answer": c.byHand, "restore": c.byHand, "limit": c.byHand,
		"done": c.say, "stuck": c.say, "verdict": c.say, "make_tasks": c.makeTasks,
	}[c.in.Action]
	if run == nil {
		return nil, fmt.Errorf("unknown action %q", c.in.Action)
	}
	if err := c.computersByID(); err != nil {
		return nil, err
	}
	if c.caller != nil && c.in.Action != "find" && c.in.Action != "read" && c.in.Action != "guide" && !c.inNode() && !c.caller.MayWorkOnIssue() && !c.caller.IsBotChat() {
		return nil, fmt.Errorf("%w: this chat can find and read Workflows. The chat it belongs to works with them", ErrCapabilityDenied)
	}
	out, err := run()
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(out)
	if err == nil {
		c.talksOf(raw, "")
	}
	return raw, err
}

// inNode reports whether the chat does a node of a run.
func (c flowCall) inNode() bool {
	if c.caller == nil {
		return false
	}
	_, _, ok := c.engine.SeatOf(c.caller.ID)
	return ok || c.caller.Schedulers.Flow != nil
}

func (c flowCall) by() agentproto.IssueAuthor {
	if c.caller == nil {
		return agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	}
	by := c.issueAuthor(*c.caller)
	if from := callFromElsewhere(c.ctx); from != nil {
		by.Device = from.Device
	}
	return by
}

// quote is the user's word the call shows, looked up in what they wrote.
func (c flowCall) quote(what string) (*agentproto.IssueQuote, error) {
	return issueCall{Service: c.Service, ctx: c.ctx, caller: c.caller, in: issueToolInput{Said: c.in.Said}}.quote(what)
}

// meant is the run the call is about: the one it names, else the one the
// chat does a node of, else the one that belongs to the chat or to its task.
func (c flowCall) meant() (string, error) {
	if id := strings.TrimSpace(c.in.Run); id != "" {
		if _, err := c.sched.flows.mod.Flow(id); err != nil {
			return "", fmt.Errorf("there is no run %q here. List the runs with action find", id)
		}
		return id, nil
	}
	if c.caller == nil {
		return "", errors.New("say which run, by its id. List the runs with action find")
	}
	if id, _, ok := c.engine.SeatOf(c.caller.ID); ok {
		return id, nil
	}
	if sum, ok := c.ownFlow(); ok && c.otherDevice(sum.Home) == "" {
		return sum.ID, nil
	}
	return "", errors.New("this chat has no run. Say which one is meant, by its id; action find lists them")
}

// template finds a Workflow by its ID or its name.
func (c flowCall) template(text string) (agentproto.FlowTemplate, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return agentproto.FlowTemplate{}, errors.New("say which Workflow, by its id or its name. Action find lists them")
	}
	t, ok, err := pickTemplate(c.sched.flows.mod.Templates(), text)
	if err == nil && !ok {
		err = fmt.Errorf("there is no Workflow %q. Action find lists them", text)
	}
	return t, err
}

// pickTemplate finds the Workflow that an ID or a name means among all.
func pickTemplate(all []agentproto.FlowTemplate, text string) (agentproto.FlowTemplate, bool, error) {
	for _, t := range all {
		if t.ID == text {
			return t, true, nil
		}
	}
	var found []agentproto.FlowTemplate
	for _, t := range all {
		if strings.EqualFold(t.Name, text) {
			found = append(found, t)
		}
	}
	// A project's own version is called as the Workflow it is a version of:
	// the name means that Workflow, and the version is named by its id.
	if len(found) > 1 {
		found = slices.DeleteFunc(found, func(t agentproto.FlowTemplate) bool {
			return t.Base != "" && slices.ContainsFunc(found, func(o agentproto.FlowTemplate) bool { return o.ID == t.Base })
		})
	}
	switch len(found) {
	case 0:
		return agentproto.FlowTemplate{}, false, nil
	case 1:
		return found[0], true, nil
	}
	return agentproto.FlowTemplate{}, false, fmt.Errorf("%d Workflows are called %q. Name it by its id", len(found), text)
}

// flowShown is a run as an agent reads it in a list.
type flowShown struct {
	Run      string   `json:"run"`
	Name     string   `json:"name"`
	Workflow string   `json:"workflow,omitempty"`
	For      string   `json:"for,omitempty"`
	State    string   `json:"state"`
	At       []string `json:"at,omitempty"`
	Asks     string   `json:"asks,omitempty"`
	// Answers are the answers a script's question takes.
	Answers []string `json:"answers,omitempty"`
	Why     string   `json:"why,omitempty"`
	Round   int      `json:"round,omitempty"`
	Ended   string   `json:"ended,omitempty"`
	Changed string   `json:"changed"`
	// Computer is where it is, when that is another one.
	Computer string `json:"computer,omitempty"`
}

func (c flowCall) shown(sum agentproto.FlowSummary) flowShown {
	out := flowShown{
		Run: sum.ID, Name: sum.Name, Workflow: sum.Template, State: sum.State, At: sum.At, Asks: sum.Asks, Answers: flowAnswerWords(sum.Answers), Why: sum.Why,
		Round: sum.Round, Changed: issueTime(sum.UpdatedAtMs),
	}
	if sum.State == agentproto.FlowOver {
		out.Ended = strings.TrimSpace(sum.EndedHow + " " + sum.EndName)
	}
	switch o := sum.Owner; o.Kind {
	case agentproto.FlowOwnerTask:
		out.For = "task " + c.issueNameOf(agentproto.IssueRef{Device: o.Device, ID: o.ID})
	case agentproto.FlowOwnerChat:
		out.For = "chat " + firstNonEmptyString(o.Title, o.ID)
	case agentproto.FlowOwnerBot:
		out.For = "bot " + firstNonEmptyString(o.Title, o.ID)
		if name := c.botRoutineName(o.Routine); name != "" {
			out.For += ", routine " + name
		}
	case agentproto.FlowOwnerNode:
		out.For = "a node of run " + o.ID
	case agentproto.FlowOwnerTrial:
	default:
		out.For = strings.TrimSpace(o.Kind + " " + firstNonEmptyString(o.Title, o.ID))
	}
	if ref, ok := sum.Owner.ForTask(); ok && sum.Owner.Kind != agentproto.FlowOwnerTask {
		out.For += ", for task " + c.issueNameOf(ref)
	}
	if at := c.otherDevice(sum.Home); at != "" {
		out.Computer = c.computerName(at)
	}
	return out
}

// flowTemplateShown is a Workflow in a list.
type flowTemplateShown struct {
	Workflow string `json:"workflow"`
	Name     string `json:"name"`
	About    string `json:"about,omitempty"`
	Nodes    string `json:"nodes"`
	Own      bool   `json:"own,omitempty"`
	Project  string `json:"project,omitempty"`
	// VersionOf names the Workflow this is the project's own version of:
	// where that one is started in the project, this one runs.
	VersionOf string `json:"version_of,omitempty"`
	// Computer keeps it, when that is another one.
	Computer string `json:"computer,omitempty"`
}

func templateShown(t agentproto.FlowTemplate) flowTemplateShown {
	names := make([]string, 0, len(t.Drawing.Nodes))
	for _, n := range t.Drawing.Nodes {
		if !n.Off && n.Kind != agentproto.FlowNodeStart && n.Kind != agentproto.FlowNodeEnd {
			names = append(names, n.Name)
		}
	}
	out := flowTemplateShown{Workflow: t.ID, Name: t.Name, About: t.About, Nodes: strings.Join(names, ", "), Own: !t.BuiltIn, VersionOf: t.Base}
	if t.Project != nil {
		out.Project = firstNonEmptyString(t.Project.Name, t.Project.ID)
	}
	return out
}

// drawn is a drawing as an agent reads it: without where things lie on the
// canvas, which is Kong's to tidy.
func (c flowCall) drawn(d agentproto.FlowDrawing) agentproto.FlowDrawing {
	d = tidy(d)
	c.computersByName(d)
	return d
}

func tidy(d agentproto.FlowDrawing) agentproto.FlowDrawing {
	d = d.Clone()
	for i := range d.Nodes {
		d.Nodes[i].X, d.Nodes[i].Y = 0, 0
		if body := d.Nodes[i].Body; body != nil {
			inner := tidy(*body)
			d.Nodes[i].Body = &inner
		}
	}
	d.Notes = nil
	return d
}

// flowRead is a whole run as an agent reads it.
type flowRead struct {
	flowShown
	// Said is what it asks the person, with what they need to answer it, or
	// what came of it.
	Said   string `json:"in_words,omitempty"`
	Chosen string `json:"workflow_chosen_because,omitempty"`
	Wanted string `json:"wanted,omitempty"`
	Folder string `json:"folder,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Path is the way it took: each visit as node and round.
	Path string     `json:"path,omitempty"`
	Open []flowOpen `json:"open,omitempty"`
	// Remarks are what the judges left for the person, each with its key.
	Remarks []string `json:"remarks,omitempty"`
	Marks   []string `json:"marks,omitempty"`
	Shares  []string `json:"shares_folder_with,omitempty"`
	// Differs are the nodes in which the run differs from the Workflow it
	// began as.
	Differs []flowDiffers `json:"differs_from_workflow,omitempty"`
	// Tokens is what it used so far, Limit where it asks the person, and
	// Spent the same by node and round.
	Tokens  int64                  `json:"tokens,omitempty"`
	Cached  int64                  `json:"tokens_read_from_cache,omitempty"`
	Limit   int64                  `json:"asks_at_tokens,omitempty"`
	Spent   []flowSpent            `json:"spent,omitempty"`
	Drawing agentproto.FlowDrawing `json:"drawing"`
}

// flowDiffers is one node in which a run differs from its Workflow: added,
// out, on, changed, or ways, with who did it and why.
type flowDiffers struct {
	Node string `json:"node"`
	Name string `json:"name"`
	How  string `json:"how"`
	By   string `json:"by,omitempty"`
	Why  string `json:"why,omitempty"`
	// InWorkflow says the Workflow has it too by now.
	InWorkflow bool `json:"in_workflow,omitempty"`
	// Runs is how many runs of the Workflow did the same, where Kong offers
	// the person to write it into the Workflow.
	Runs int `json:"runs,omitempty"`
}

// flowSpent is what one round of a node used.
type flowSpent struct {
	Node    string  `json:"node"`
	Round   int     `json:"round"`
	Tokens  int64   `json:"tokens,omitempty"`
	Minutes float64 `json:"minutes,omitempty"`
}

// fitCalled finds a node in which a run differs from its Workflow, by its
// ID or its name. One that was taken out is in no drawing any more.
func fitCalled(f agentproto.Flow, text string) (string, bool) {
	found := ""
	for _, fit := range f.Fits {
		switch {
		case fit.Node == text:
			return fit.Node, true
		case strings.EqualFold(fit.Name, text) && found == "":
			found = fit.Node
		case strings.EqualFold(fit.Name, text):
			return "", false
		}
	}
	return found, found != ""
}

// flowOpen is a visit under way.
type flowOpen struct {
	Node    string `json:"node"`
	Round   int    `json:"round"`
	State   string `json:"state"`
	Waits   string `json:"waits,omitempty"`
	Session string `json:"session,omitempty"`
	// Computer is where that session lives when it is not on the run's own.
	Computer string `json:"computer,omitempty"`
	// Hive is the hive the session leads for the node, by the ID its own
	// tools take.
	Hive     string   `json:"hive,omitempty"`
	Findings []string `json:"findings,omitempty"`
}

func (c flowCall) readRun(f agentproto.Flow) flowRead {
	out := flowRead{flowShown: c.shown(f.FlowSummary), Said: flowInWords(f), Chosen: f.Chosen, Wanted: f.Wanted, Folder: f.Folder, Branch: f.Branch, Drawing: c.drawn(f.Drawing),
		Tokens: f.Use.Tokens, Cached: f.Use.Cached, Limit: f.Limit}
	var path []string
	for _, v := range f.Visits {
		step := fmt.Sprintf("%s%d", v.Node, v.Round)
		switch {
		case v.Off:
			step += "(called off)"
		case v.Skipped:
			step += "(skipped)"
		case v.Passed:
			step += "(counted as passed)"
		}
		path = append(path, step)
		if v.Use.Tokens > 0 || v.WorkMs > 0 {
			out.Spent = append(out.Spent, flowSpent{Node: v.Node, Round: v.Round, Tokens: v.Use.Tokens, Minutes: math.Round(float64(v.WorkMs)/6000) / 10})
		}
		if v.LeftMs != 0 || v.Off {
			continue
		}
		open := flowOpen{Node: v.Node, Round: v.Round, State: v.State, Hive: v.Hive}
		if v.Wait != nil {
			open.Waits = strings.TrimSpace(v.Wait.For + ": " + v.Wait.Text)
		}
		if v.Session != nil {
			open.Session = v.Session.SessionID
			if at := c.otherDevice(v.Session.Device); at != "" {
				open.Computer = c.computerName(at)
			}
		}
		for _, g := range v.Given {
			open.Findings = append(open.Findings, c.findingLine(f, g))
		}
		out.Open = append(out.Open, open)
	}
	for _, g := range f.Remarks {
		out.Remarks = append(out.Remarks, c.findingLine(f, g))
	}
	out.Path = strings.Join(path, " ")
	for _, m := range f.Marks {
		out.Marks = append(out.Marks, f.Drawing.MarkWords(m))
	}
	for _, other := range c.engine.Sharing(f.ID) {
		out.Shares = append(out.Shares, other.Name+" ("+other.ID+")")
	}
	for _, fit := range f.Fits {
		by := fit.By.Name
		switch {
		case fit.By.Kind == agentproto.IssueByPerson:
			by = "the person"
		case fit.By.ID != "" && by != "":
			by += " (" + fit.By.ID + ")"
		case by == "":
			by = fit.By.ID
		}
		out.Differs = append(out.Differs, flowDiffers{Node: fit.Node, Name: fit.Name, How: fit.How, By: by, Why: fit.Why, InWorkflow: fit.Kept, Runs: fit.Runs})
	}
	return out
}

func (c flowCall) read() (any, error) {
	if strings.TrimSpace(c.in.Own) != "" {
		return c.kind(c.in.Own)
	}
	if strings.TrimSpace(c.in.Workflow) != "" && strings.TrimSpace(c.in.Run) == "" {
		t, err := c.template(c.in.Workflow)
		if err != nil {
			return nil, err
		}
		// An earlier version is read as it was. Keeping it again with
		// save_template brings it back.
		newest := t.Version
		if c.in.Version > 0 && c.in.Version != newest {
			if t, err = c.sched.flows.mod.Template(t.ID, c.in.Version); err != nil {
				return nil, err
			}
		}
		type version struct {
			Version int    `json:"version"`
			Changed string `json:"changed,omitempty"`
			At      string `json:"at,omitempty"`
		}
		out := struct {
			flowTemplateShown
			Version int    `json:"version"`
			Newest  int    `json:"newest,omitempty"`
			Changed string `json:"changed,omitempty"`
			// Versions are those of one of the person's own, the newest
			// first; More says how many earlier ones are not listed.
			Versions []version              `json:"versions,omitempty"`
			More     int                    `json:"more,omitempty"`
			Marks    []string               `json:"marks,omitempty"`
			Drawing  agentproto.FlowDrawing `json:"drawing"`
		}{flowTemplateShown: templateShown(t), Version: t.Version, Changed: t.Changed, Drawing: c.drawn(t.Drawing)}
		if t.Version != newest {
			out.Newest = newest
		}
		if !t.BuiltIn {
			all, err := c.sched.flows.mod.TemplateVersions(t.ID)
			if err != nil {
				return nil, err
			}
			for i, v := range all {
				if i >= flowVersionsShown {
					out.More = len(all) - i
					break
				}
				out.Versions = append(out.Versions, version{Version: v.Version, Changed: v.Changed, At: issueTime(v.ChangedAtMs)})
			}
		}
		for _, m := range t.Drawing.Marks() {
			out.Marks = append(out.Marks, t.Drawing.MarkWords(m))
		}
		return out, nil
	}
	id, err := c.meant()
	if err != nil {
		return nil, err
	}
	f, err := c.sched.flows.mod.Flow(id)
	if err != nil {
		return nil, err
	}
	return c.readRun(f), nil
}

// change fits the nodes and wires of a run, with the reason
// (docs/specs/workflows.md 4.3).
func (c flowCall) change() (any, error) {
	id, err := c.meant()
	if err != nil {
		return nil, err
	}
	if err := c.ownRun(id); err != nil {
		return nil, err
	}
	if len(c.in.Ops) == 0 {
		return nil, errors.New("say what changes in ops: add, set, remove, off, on, wire, unwire")
	}
	if strings.TrimSpace(c.in.Text) == "" {
		return nil, errors.New("say why in text: the person reads the reason next to the change")
	}
	// A node the person put into the run themselves is left out in their
	// words only (4.3). Other changes need none.
	var said *agentproto.IssueQuote
	if strings.TrimSpace(c.in.Said) != "" {
		if said, err = c.quote("change a run"); err != nil {
			return nil, err
		}
	}
	was, err := c.sched.flows.mod.Flow(id)
	if err != nil {
		return nil, fmt.Errorf("there is no run %q here", id)
	}
	if err := c.wholeNodes(was.Drawing); err != nil {
		return nil, err
	}
	f, err := c.engine.Act(c.ctx, c.by(), said, agentproto.FlowAct{Flow: id, Change: newID("flowchange"), Do: agentproto.FlowDoChange, Ops: c.in.Ops, Text: c.in.Text})
	if err != nil {
		return nil, err
	}
	return c.readRun(f), nil
}

// wholeNodes gives each changed node what the drawing has of it. An agent says
// what is to be different: asked for the whole node, it leaves something out,
// and that would be gone from the Workflow.
func (c *flowCall) wholeNodes(d agentproto.FlowDrawing) error {
	ops, err := flowDrawOps(d, c.ops)
	if err != nil {
		return fmt.Errorf("nothing was done. %w", err)
	}
	c.in.Ops = ops
	return c.computersByID()
}

// ownRun keeps the chat of a node to the run it works in.
func (c flowCall) ownRun(id string) error {
	if c.caller == nil {
		return nil
	}
	if own, _, ok := c.engine.SeatOf(c.caller.ID); ok && own != id {
		return fmt.Errorf("%w: this chat does a node of another run", ErrCapabilityDenied)
	}
	return nil
}

// byHand does what the user does to a run by hand, for the user, or for an
// agent with the words they asked for it in (docs/specs/workflows.md 6.5).
func (c flowCall) byHand() (any, error) {
	if c.inNode() {
		return nil, fmt.Errorf("%w: this chat does a node of the run. Say done, stuck, or your verdict; the person moves the run", ErrCapabilityDenied)
	}
	id, err := c.meant()
	if err != nil {
		return nil, err
	}
	var said *agentproto.IssueQuote
	if c.in.Action != "end" || !c.beganIt(id) || strings.TrimSpace(c.in.Said) != "" {
		if said, err = c.quote(c.in.Action + " a run"); err != nil {
			return nil, err
		}
	}
	act := agentproto.FlowAct{
		Flow: id, Change: newID("flowact"), Do: c.in.Action, Node: strings.TrimSpace(c.in.Node), Exit: strings.TrimSpace(c.in.Exit),
		Text: c.in.Text, Covers: c.in.Yes, Pick: c.in.Pick, Tokens: c.in.Tokens, Who: c.in.Who,
	}
	if c.in.StartOver {
		act.How = agentproto.FlowStartOver
	}
	if c.in.Action == "back" && act.Node == "" {
		act.Stage = strings.TrimSpace(c.in.Stage)
	}
	if act.Do == agentproto.FlowDoBack && strings.TrimSpace(act.Text) == "" && said != nil {
		act.Text = said.Text // the node hears what the person said
	}
	switch c.in.Action {
	case "back", "again", "pass", "skip", "give", "answer":
		if act.Stage != "" {
			break
		}
		if act.Node == "" {
			return nil, errors.New("say which node, by its id. Action read shows the nodes")
		}
		f, err := c.sched.flows.mod.Flow(id)
		if err != nil {
			return nil, err
		}
		if act.Node, err = nodeCalled(f.Drawing, act.Node); err != nil {
			return nil, err
		}
	case "restore":
		f, err := c.sched.flows.mod.Flow(id)
		if err != nil {
			return nil, err
		}
		node, ok := fitCalled(f, act.Node)
		if !ok {
			return nil, errors.New("say which node, by its id or name, among those read lists under differs_from_workflow")
		}
		act.Node = node
	}
	f, err := c.engine.Act(c.ctx, c.by(), said, act)
	if err != nil {
		return nil, err
	}
	return c.readRun(f), nil
}

// beganIt reports whether the chat is that of the bot that began a run by
// itself: nobody has to ask it to end that one.
func (c flowCall) beganIt(id string) bool {
	f, err := c.sched.flows.mod.Flow(id)
	return err == nil && c.caller != nil && c.caller.IsBotChat() && f.Owner.Own && f.Owner.Kind == agentproto.FlowOwnerBot && f.Owner.ID == c.caller.BotID
}

// nodeCalled finds a node of a drawing by its ID or its name.
func nodeCalled(d agentproto.FlowDrawing, text string) (string, error) {
	if _, ok := d.Node(text); ok {
		return text, nil
	}
	var found []string
	for _, n := range d.Nodes {
		if strings.EqualFold(n.Name, text) {
			found = append(found, n.ID)
		}
	}
	if len(found) == 1 {
		return found[0], nil
	}
	return "", fmt.Errorf("the run has no node %q. Action read shows the nodes", text)
}

// say takes what the chat of a node says about its node.
func (c flowCall) say() (any, error) {
	if c.caller == nil {
		return nil, errors.New("only the session of a node says this")
	}
	in := agentproto.FlowSay{Say: c.in.Action, Text: c.in.Text, Results: c.in.Results, Holds: c.in.Holds}
	in.Shown = &agentproto.FlowShown{Short: c.in.Short, Items: c.in.Items, Leaves: c.in.Leaves}
	for _, path := range c.in.Pictures {
		in.Shown.Pictures = append(in.Shown.Pictures, agentproto.FlowPicture{Path: path})
	}
	if c.in.Action == agentproto.FlowSayVerdict {
		in.Reason = c.in.Text
		for _, f := range c.in.Findings {
			in.Findings = append(in.Findings, agentproto.FlowFinding{Text: f.Text, Where: f.Where, Remark: f.Remark, Unsure: f.Unsure})
		}
	}
	told, err := c.engine.Say(c.ctx, c.by(), c.caller.ID, in)
	if err != nil {
		return nil, err
	}
	return map[string]string{"note": told}, nil
}

// deleteTemplate takes a Workflow of the user's own out of the list. Runs
// that were started from it go on, and its versions stay.
func (c flowCall) deleteTemplate() (any, error) {
	if c.inNode() {
		return nil, fmt.Errorf("%w: this chat does a node of a run. It changes its run with action change", ErrCapabilityDenied)
	}
	if _, err := c.quote("delete a Workflow"); err != nil {
		return nil, err
	}
	tpl, err := c.template(c.in.Workflow)
	if err != nil {
		return nil, err
	}
	if tpl.BuiltIn {
		return nil, fmt.Errorf("%q comes with Kong and stays. Only a Workflow of the person's own can be deleted", tpl.Name)
	}
	if err := c.sched.flows.mod.DeleteTemplate(tpl.ID); err != nil {
		return nil, err
	}
	return map[string]string{"deleted": tpl.ID, "note": "Runs that were started from it go on."}, nil
}

// saveTemplate keeps a Workflow under a name: a new one, the next version
// of one of the user's own, or the drawing of a run.
func (c flowCall) saveTemplate() (any, error) {
	if c.inNode() {
		return nil, fmt.Errorf("%w: this chat does a node of a run. It changes its run with action change", ErrCapabilityDenied)
	}
	said, err := c.quote("save a Workflow")
	if err != nil {
		return nil, err
	}
	tpl := agentproto.FlowTemplate{Name: c.in.Name, About: strings.TrimSpace(c.in.About)}
	changed := strings.TrimSpace(c.in.Text)
	// from says a Workflow that is there gives the drawing.
	c.in.Workflow = cmp.Or(strings.TrimSpace(c.in.Workflow), c.talkedOf())
	from := c.in.Workflow != ""
	if c.caller != nil && from && changed == "" && (c.in.Drawing != nil || len(c.in.Ops) > 0) {
		return nil, errors.New("say in text what this version changes, as a short line: the person reads it beside the canvas")
	}
	if from {
		old, err := c.template(c.in.Workflow)
		if err != nil {
			return nil, err
		}
		tpl = old
		if name := strings.TrimSpace(c.in.Name); name != "" {
			tpl.Name = name
		}
		if about := strings.TrimSpace(c.in.About); about != "" {
			tpl.About = about
		}
	}
	place := false
	if c.in.Everywhere {
		// For every project: the version of one of Kong's that runs in its
		// place, or one of the person's own that was a project's so far.
		if !from || strings.TrimSpace(c.in.ProjectID) != "" {
			return nil, errors.New("everywhere goes with workflow, and without project_id")
		}
		if tpl.BuiltIn {
			if all, err := c.sched.flows.mod.ForProject(tpl.ID, nil); err != nil {
				return nil, err
			} else if all.ID != tpl.ID {
				all.Name, all.About = cmp.Or(strings.TrimSpace(c.in.Name), all.Name), cmp.Or(strings.TrimSpace(c.in.About), all.About)
				tpl = all
			} else {
				tpl.Base, tpl.ID, tpl.BuiltIn = tpl.ID, "", false
			}
		}
		tpl.Project = nil
		if place = true; changed == "" {
			changed = agentproto.FlowChangedForAll
		}
	}
	// For a project: its own version of the Workflow named, which runs
	// there in that one's place, or a new Workflow of that project alone.
	if id := strings.TrimSpace(c.in.ProjectID); id != "" {
		proj, ok := c.store.FindProject(id)
		if !ok {
			return nil, fmt.Errorf("there is no project %q on this computer", id)
		}
		project := &agentproto.IssueProject{ID: proj.ID}
		switch own, err := c.sched.flows.mod.ForProject(tpl.ID, project); {
		case !from:
			tpl.Project = project
		case tpl.Project != nil && !tpl.Project.SameAs(project):
			return nil, fmt.Errorf("%q belongs to another project", tpl.Name)
		case tpl.Project != nil:
		case err != nil:
			return nil, err
		case own.ID != tpl.ID:
			// The project has its version: this is that one's next.
			name, about := tpl.Name, tpl.About
			if tpl = own; strings.TrimSpace(c.in.Name) != "" {
				tpl.Name = name
			}
			if strings.TrimSpace(c.in.About) != "" {
				tpl.About = about
			}
		default:
			tpl.Base, tpl.Project, tpl.ID, tpl.BuiltIn = tpl.ID, project, "", false
			if changed == "" {
				changed = agentproto.FlowChangedForProject
			}
		}
	}
	// What a run did to one node goes into the Workflow it began as.
	if run, node := strings.TrimSpace(c.in.Run), strings.TrimSpace(c.in.Node); run != "" && node != "" {
		f, err := c.sched.flows.mod.Flow(run)
		if err != nil {
			return nil, fmt.Errorf("there is no run %q here", run)
		}
		id, ok := fitCalled(f, node)
		if !ok {
			return nil, errors.New("say which node, by its id or name, among those read lists under differs_from_workflow")
		}
		saved, err := c.sched.flows.mod.Take(run, id)
		if err != nil {
			return nil, err
		}
		return c.templateSaved(saved), nil
	}
	was := tpl.Drawing
	switch {
	case c.in.Drawing != nil:
		tpl.Drawing = flow.NameWires(*c.in.Drawing)
	case len(c.in.Ops) > 0:
		// The Workflow as it is, with what the person asked for changed.
		if !from {
			return nil, errors.New("ops change a Workflow that is there: name it in workflow. A new one takes its nodes and wires in drawing")
		}
		if err := c.wholeNodes(tpl.Drawing); err != nil {
			return nil, err
		}
		ops, err := c.sched.flows.mod.OwnOps(c.in.Ops)
		if err != nil {
			return nil, err
		}
		if tpl.Drawing, err = flow.Edit(tpl.Drawing, flow.NameOps(tpl.Drawing, ops)); err != nil {
			return nil, err
		}
	case c.in.Version > 0 && tpl.ID != "":
		// An earlier version comes back as the next one.
		was, err := c.sched.flows.mod.Template(tpl.ID, c.in.Version)
		if err != nil {
			return nil, err
		}
		if tpl.Drawing = was.Drawing; changed == "" {
			changed = fmt.Sprintf(agentproto.FlowChangedBack, c.in.Version)
		}
	case strings.TrimSpace(c.in.Run) != "":
		f, err := c.sched.flows.mod.Flow(strings.TrimSpace(c.in.Run))
		if err != nil {
			return nil, fmt.Errorf("there is no run %q here", c.in.Run)
		}
		tpl.Drawing = f.Drawing
	case !from:
		return nil, errors.New("give the nodes and wires in drawing, or the run to take them from in run")
	}
	if said != nil && changed == "" {
		changed = "Saved by " + c.by().Name + "."
	}
	if err := c.addsUp(was, tpl.Drawing); err != nil {
		return nil, err
	}
	by := c.by()
	saved, err := c.sched.flows.mod.KeepTemplate(tpl, changed, &by, place)
	if err != nil {
		return nil, err
	}
	return c.templateSaved(saved), nil
}

// decline remembers that the person does not want what a run did to a node
// in its Workflow: Kong offers it no more.
func (c flowCall) decline() (any, error) {
	if c.inNode() {
		return nil, fmt.Errorf("%w: this chat does a node of a run. The person says what goes into the Workflow", ErrCapabilityDenied)
	}
	if _, err := c.quote("say no for the person"); err != nil {
		return nil, err
	}
	id, err := c.meant()
	if err != nil {
		return nil, err
	}
	f, err := c.sched.flows.mod.Flow(id)
	if err != nil {
		return nil, err
	}
	node, ok := fitCalled(f, strings.TrimSpace(c.in.Node))
	if !ok {
		return nil, errors.New("say which node, by its id or name, among those read lists under differs_from_workflow")
	}
	if f, err = c.sched.flows.mod.Decline(id, node); err != nil {
		return nil, err
	}
	return c.readRun(f), nil
}

// flowTemplateSaved is a Workflow as it was kept, with what does not add up.
type flowTemplateSaved struct {
	flowTemplateShown
	Version int      `json:"version"`
	Changed string   `json:"changed,omitempty"`
	Marks   []string `json:"marks,omitempty"`
}

func (c flowCall) templateSaved(saved agentproto.FlowTemplate) flowTemplateSaved {
	out := flowTemplateSaved{flowTemplateShown: templateShown(saved), Version: saved.Version, Changed: saved.Changed}
	for _, m := range saved.Drawing.Marks() {
		out.Marks = append(out.Marks, saved.Drawing.MarkWords(m))
	}
	return out
}
