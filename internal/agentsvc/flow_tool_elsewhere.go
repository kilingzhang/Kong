//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// Workflows and runs live on one computer each, and the flow tool reaches them
// all (docs/specs/workflows.md 9): find looks everywhere, and what is done to a
// run or a Workflow is done on the computer that has it, for the chat here.

// elsewhere is the other computer that has what the call is about, "" for this
// one: the one it names, that of the run it names, or that of the chat's own
// run. A start and a search work that out themselves.
func (c flowCall) elsewhere() (string, error) {
	if callFromElsewhere(c.ctx) != nil || c.in.Action == "start" {
		return "", nil
	}
	if name := strings.TrimSpace(c.in.Computer); name != "" {
		return c.FlowLink().Find(name)
	}
	if id := strings.TrimSpace(c.in.Run); id != "" {
		n, ok := c.followedFlow(id)
		if !ok {
			return "", nil
		}
		return c.otherDevice(n.Flow.Home), nil
	}
	if c.in.Workflow != "" || c.in.Own != "" || c.inNode() || !slices.Contains(flowActionsOnRun, c.in.Action) {
		return "", nil
	}
	sum, _ := c.ownFlow()
	return c.otherDevice(sum.Home), nil
}

// flowActionsOnRun are about the chat's own run when they name none.
var flowActionsOnRun = []string{"read", "change", "try", "decline", "pause", "resume", "back", "again", "pass", "skip", "give", "end", "answer", "restore", "limit", "make_tasks"}

// ownFlow is the run that belongs to the chat or to its task: one that is not
// over, else the last.
func (c flowCall) ownFlow() (last agentproto.FlowSummary, ok bool) {
	if c.caller == nil {
		return last, false
	}
	owner := agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: c.caller.ID}
	if o, ok := c.caller.FlowOwner(); ok {
		owner = o
	}
	var runs []agentproto.FlowSummary
	if from := callFromElsewhere(c.ctx); from != nil {
		runs = c.sched.flows.mod.OfOwner(owner.Kind, from.Device, owner.ID)
	} else {
		runs = c.flowsOf(owner.Kind, owner.ID)
	}
	if b := c.issueHolder(*c.caller).Issue; b != nil {
		runs = append(runs, c.sched.flows.mod.OfOwner(agentproto.FlowOwnerTask, b.Device, b.ID)...)
	}
	for _, sum := range runs {
		if sum.State != agentproto.FlowOver {
			return sum, true
		}
	}
	if len(runs) == 0 {
		return last, false
	}
	return runs[0], true
}

// on has another computer make the call.
func (c flowCall) on(device string, args json.RawMessage) (json.RawMessage, error) {
	in, err := c.toolCall(args)
	if err != nil {
		return nil, err
	}
	return c.askFlowComputer(device, in)
}

// toolCall is the call as another computer gets it. What the user said is
// looked up here, where the chat is.
func (c flowCall) toolCall(args json.RawMessage) (agentproto.SessionToolInput, error) {
	in := agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolFlow, Args: args, Caller: c.asCaller(c.caller)}
	if strings.TrimSpace(c.in.Said) == "" {
		return in, nil
	}
	said, err := c.quote("ask for that")
	in.Caller.Said = said
	return in, err
}

// act does something to a run on another computer for the chat here. said is the
// message of the user that asks for it.
func (c flowCall) act(device string, said *agentproto.IssueQuote, args map[string]any) (out flowRead, err error) {
	in := agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolFlow, Caller: c.asCaller(c.caller)}
	if in.Caller.Said = said; said != nil {
		args["said"] = said.Text
	}
	if in.Args, err = json.Marshal(args); err != nil {
		return out, err
	}
	answer, err := c.askFlowComputer(device, in)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(answer, &out)
}

func (c flowCall) askFlowComputer(device string, in agentproto.SessionToolInput) (json.RawMessage, error) {
	at, err := c.findSessionComputer(device)
	if err != nil {
		return nil, err
	}
	out, err := c.askComputerTo(c.ctx, *at, in)
	if apiErr := (*kongproto.APIError)(nil); errors.As(err, &apiErr) && (apiErr.Code == kongproto.ErrCodeMethodNotFound || apiErr.Code == kongproto.ErrCodeUnsupportedByPeer) {
		err = fmt.Errorf("the Kong on %s has to be updated first", at.name())
	}
	return out, err
}

// flowShelves reads the runs and the Workflows of the user's other computers at
// once. silent names those that did not answer.
func (s *Service) flowShelves(ctx context.Context, runs bool) (found []flowShelf, silent []string) {
	ctx, cancel := context.WithTimeout(ctx, issueAskWait)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range s.otherComputers() {
		wg.Go(func() {
			at := flowShelf{device: c.HostID}
			err := ErrPeerOffline
			if c.Online {
				err = s.callAgentAPI(ctx, c.HostID, "agent.flow.shelf", struct{}{}, &at.FlowShelfOutput)
			}
			if err == nil && runs {
				err = s.callAgentAPI(ctx, c.HostID, "agent.flow.list", struct{}{}, &at.FlowListOutput)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				silent = append(silent, c.name())
				return
			}
			found = append(found, at)
		})
	}
	wg.Wait()
	slices.SortFunc(found, func(a, b flowShelf) int { return strings.Compare(a.device, b.device) })
	slices.Sort(silent)
	return found, silent
}

// flowShelf is what another computer has of Workflows.
type flowShelf struct {
	device string
	agentproto.FlowShelfOutput
	agentproto.FlowListOutput
}

func (c flowCall) find() (any, error) {
	query := strings.ToLower(strings.TrimSpace(c.in.Query))
	fits := func(texts ...string) bool {
		return query == "" || slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(strings.ToLower(t), query) })
	}
	out := struct {
		Workflows []flowTemplateShown `json:"workflows"`
		// Nodes are the kinds of nodes the person made.
		Nodes []flowKindShown `json:"own_nodes,omitempty"`
		Runs  []flowShown     `json:"runs"`
		More  int             `json:"more_runs,omitempty"`
		// NotAnswered are computers that may have more.
		NotAnswered []string `json:"computers_not_answered,omitempty"`
	}{Workflows: []flowTemplateShown{}, Runs: []flowShown{}}
	runs := c.sched.flows.mod.Flows()
	add := func(shelf flowShelf) {
		name := ""
		if shelf.device != "" {
			name = c.computerName(shelf.device)
		}
		for _, t := range shelf.Templates {
			// One that comes with Kong is on every computer.
			if fits(t.ID, t.Name, t.About) && (name == "" || !t.BuiltIn) {
				one := templateShown(t)
				one.Computer = name
				out.Workflows = append(out.Workflows, one)
			}
		}
		for _, k := range shelf.Kinds {
			if fits(k.ID, k.Name, k.About) {
				one := kindShown(k)
				one.Computer = name
				out.Nodes = append(out.Nodes, one)
			}
		}
		for _, sum := range shelf.Flows {
			sum.Home = shelf.device
			runs = append(runs, sum)
		}
	}
	add(flowShelf{FlowShelfOutput: agentproto.FlowShelfOutput{Templates: c.sched.flows.mod.Templates(), Kinds: c.sched.flows.mod.Kinds()}})
	if callFromElsewhere(c.ctx) == nil && strings.TrimSpace(c.in.Computer) == "" {
		var found []flowShelf
		found, out.NotAnswered = c.flowShelves(c.ctx, true)
		for _, shelf := range found {
			add(shelf)
		}
	}
	slices.SortStableFunc(runs, func(a, b agentproto.FlowSummary) int { return cmp.Compare(b.UpdatedAtMs, a.UpdatedAtMs) })
	for _, sum := range runs {
		if sum.Owner.Kind == agentproto.FlowOwnerNode || sum.State == agentproto.FlowOver && !c.in.Over || !fits(sum.ID, sum.Name, sum.Owner.Title) {
			continue
		}
		if len(out.Runs) == flowsFound {
			out.More++
			continue
		}
		out.Runs = append(out.Runs, c.shown(sum))
	}
	return out, nil
}

var errNoWorkflow = errors.New("there is no such Workflow")

// workflowFor finds the Workflow a run on a computer is to begin as, "" for this
// one: among those there, then those here, then those of the other computers.
// One that lies elsewhere goes along whole, and grants are what its scripts may
// use on the computer they come to.
func (c flowCall) workflowFor(device, text string, begin *agentproto.FlowBegin) (tpl agentproto.FlowTemplate, grants []agentproto.FlowGranted, err error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return tpl, nil, errors.New("say which Workflow, by its id or its name. Action find lists them")
	}
	local := flowShelf{FlowShelfOutput: agentproto.FlowShelfOutput{Templates: c.sched.flows.mod.Templates()}}
	shelves := []flowShelf{local}
	var silent []string
	if _, ok, err := pickTemplate(local.Templates, text); device != "" || err == nil && !ok {
		var found []flowShelf
		found, silent = c.flowShelves(c.ctx, false)
		shelves = append(shelves, found...)
		slices.SortStableFunc(shelves, func(a, b flowShelf) int {
			rank := func(s flowShelf) int {
				switch s.device {
				case device:
					return 0
				case "":
					return 1
				}
				return 2
			}
			return rank(a) - rank(b)
		})
	}
	for _, shelf := range shelves {
		tpl, ok, err := pickTemplate(shelf.Templates, text)
		if err != nil {
			return tpl, nil, err
		}
		if !ok {
			continue
		}
		begin.Template = tpl.ID
		if shelf.device == device || tpl.BuiltIn {
			return tpl, nil, nil
		}
		whole := agentproto.FlowTemplateOutput{}
		if shelf.device == "" {
			whole.Template, err = c.sched.flows.mod.Whole(tpl.ID, 0)
		} else {
			err = c.callAgentAPI(c.ctx, shelf.device, "agent.flow.template.get", agentproto.FlowTemplateGetInput{ID: tpl.ID, Whole: true}, &whole)
		}
		if err != nil {
			return tpl, nil, fmt.Errorf("%q could not be taken along from %s: %w", tpl.Name, c.computerName(shelf.device), err)
		}
		tpl = whole.Template
		tpl.Home = cmp.Or(shelf.device, c.thisComputer())
		begin.Drawing, begin.Version, begin.TemplateHome = &tpl.Drawing, tpl.Version, tpl.Home
		begin.Name = cmp.Or(begin.Name, tpl.Name)
		return tpl, tpl.Drawing.Granted(), nil
	}
	if len(silent) > 0 {
		return tpl, nil, fmt.Errorf("%w: %q. %s did not answer and may have it. Action find lists them", errNoWorkflow, text, strings.Join(silent, ", "))
	}
	return tpl, nil, fmt.Errorf("%w: %q. Action find lists them", errNoWorkflow, text)
}
