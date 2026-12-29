//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
)

// Starting a run with the flow tool. A run lives with its project
// (docs/specs/workflows.md 8.1), so the start is worked out here, where the
// chat is, and made on the computer of the project.

// start begins a run for the user, or for an agent the user asked.
func (c flowCall) start() (any, error) {
	if from := callFromElsewhere(c.ctx); from != nil {
		if c.in.Begin == nil {
			return nil, errors.New("the start of a run comes worked out from the computer of its chat")
		}
		f, err := c.engine.Begin(c.ctx, c.by(), from.Said, *c.in.Begin)
		if err != nil {
			return nil, err
		}
		return c.readRun(f), nil
	}
	if c.inNode() {
		return nil, fmt.Errorf("%w: this chat does a node of a run, and nodes start no runs of their own", ErrCapabilityDenied)
	}
	ofBot := c.caller != nil && c.caller.BotID != ""
	if ofBot && c.caller.BotHost != "" {
		return nil, fmt.Errorf("a Workflow of a bot is started on the bot's own computer, %s, and this session works on another one", c.computerName(c.caller.BotHost))
	}
	// A bot has Workflows run as it has helpers work: nobody has to ask for
	// each. A yes ahead to what reaches others is the user's all the same.
	// Words that are given are kept.
	var said *agentproto.IssueQuote
	var err error
	if !ofBot || len(c.in.Yes) > 0 || c.in.GrantsOK || strings.TrimSpace(c.in.Said) != "" {
		if said, err = c.quote("start a Workflow"); err != nil {
			return nil, err
		}
	}
	begin := agentproto.FlowBegin{
		Change: newID("flowstart"), Name: strings.TrimSpace(c.in.Name), Wanted: strings.TrimSpace(c.in.Wanted),
		ProjectID: strings.TrimSpace(c.in.ProjectID), Folder: strings.TrimSpace(c.in.Folder), Allowed: c.in.Yes,
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial},
	}
	switch begin.Folder {
	case "", agentproto.FlowFolderOwn, agentproto.FlowFolderProject:
	default:
		return nil, fmt.Errorf("folder is %q or %q", agentproto.FlowFolderOwn, agentproto.FlowFolderProject)
	}
	task, err := c.startsFor(&begin)
	if err != nil {
		return nil, err
	}
	at, err := c.startsOn(&begin, task)
	if err != nil {
		return nil, err
	}
	tpl, grants, err := c.workflowFor(at, c.in.Workflow, &begin)
	if err != nil {
		return nil, err
	}
	if len(grants) > 0 && !c.in.GrantsOK {
		return nil, fmt.Errorf("%s Tell the person, and start it with grants_ok once they agree", c.newGrants(tpl, at, grants))
	}
	f, err := c.beginOn(at, said, begin)
	if err != nil {
		return nil, err
	}
	return struct {
		flowRead
		Note string `json:"note"`
	}{f, "Kong runs it from here and starts the sessions of its nodes. Do not do its nodes yourself; tell the person it has started."}, nil
}

// newGrants says what the scripts of a Workflow of another computer may use on
// the one the run is to start on: the user sees that before the first run there
// (docs/specs/workflows.md 10).
func (c flowCall) newGrants(tpl agentproto.FlowTemplate, at string, grants []agentproto.FlowGranted) string {
	var may []string
	for _, g := range grants {
		may = append(may, fmt.Sprintf("%q: %s", g.Name, g.Grants.Words()))
	}
	return fmt.Sprintf("%q comes from %s, and its scripts would run on %s. In words for the user: %s", tpl.Name, c.computerName(tpl.Home), c.computerName(at), strings.Join(may, " "))
}

// startsFor says what a run is started for: another task that the call names,
// else the chat, or the bot whose chat it is, with the task that chat works on.
func (c flowCall) startsFor(begin *agentproto.FlowBegin) (task *agentproto.Issue, err error) {
	var ref *agentproto.IssueRef
	var holder *agentproto.Session
	if c.caller != nil {
		h := c.issueHolder(*c.caller)
		holder = &h
		begin.From = h.ID
		begin.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: h.ID, Title: h.Title}
		if b, ok := c.Bot(c.caller.BotID); ok {
			begin.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: b.ID, Title: b.Name, Own: true}
			if h := c.caller.Helper; h != nil {
				begin.Owner.Own, begin.Owner.Routine = !h.ForUser, h.RoutineID
			}
		}
		if b := h.Issue; b != nil {
			ref, begin.Owner.Task = &b.IssueRef, b.IssueRef
		}
	}
	if name := strings.TrimSpace(c.in.Task); name != "" {
		called, err := issueCall{Service: c.Service, ctx: c.ctx, caller: c.caller, holder: holder}.called(name)
		if err != nil {
			return nil, err
		}
		if ref = &called; !called.Is(begin.Owner.Task) {
			begin.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: ref.Device, ID: ref.ID, Title: ref.Title}
		}
	}
	if ref == nil {
		return nil, nil
	}
	issue, err := c.readIssue(c.ctx, *ref, 0)
	if err != nil {
		return nil, nil // a task out of reach hears of its run later
	}
	if begin.Owner.Kind == agentproto.FlowOwnerTask {
		begin.Owner.Title = issue.Title
	} else {
		begin.Owner.Task.Title = issue.Title
	}
	begin.Wanted = cmp.Or(begin.Wanted, issue.Title)
	return &issue, nil
}

// startsOn is the other computer a run starts on, "" for this one: that of its
// project, which is the one the call names, else the chat's, else the task's.
// The call can name a computer too, and has to with a project of that one.
func (c flowCall) startsOn(begin *agentproto.FlowBegin, task *agentproto.Issue) (string, error) {
	named := strings.TrimSpace(c.in.Computer)
	at, err := c.FlowLink().Find(named)
	if err != nil {
		return "", err
	}
	var chat agentproto.Session
	if c.caller != nil {
		chat = c.issueHolder(*c.caller)
	}
	// chatsAt is where the chat's project is. A bot's chat has none.
	chatsAt := c.otherDevice(chat.ProjectHost)
	hasProject := chatsAt != "" && chat.ProjectID != ""
	if proj, ok := c.store.FindProject(chat.ProjectID); ok && !hasProject {
		hasProject = !proj.IsSystem() && !proj.IsBotWorkspace()
	}
	switch {
	case begin.ProjectID != "":
		home := c.projectHome(&chat, begin.ProjectID)
		if named != "" && home != at {
			return "", fmt.Errorf("the project is on %s, and a run works on the computer of its project", c.computerName(home))
		}
		at = home
	case hasProject && (named == "" || at == chatsAt):
		at, begin.ProjectID = chatsAt, chat.ProjectID
	case task != nil && task.Project != nil && (named == "" || at == c.otherDevice(task.Project.Device)):
		at, begin.ProjectID = c.otherDevice(task.Project.Device), task.Project.ID
	}
	c.takeAlong(at, chat, begin)
	return at, nil
}

// takeAlong gives a start what a computer cannot look up about a chat that
// lives on another one.
func (c flowCall) takeAlong(at string, chat agentproto.Session, begin *agentproto.FlowBegin) {
	if o := &begin.Owner; at != "" && o.Kind != agentproto.FlowOwnerTrial {
		o.Device = cmp.Or(o.Device, c.thisComputer())
	}
	if chat.ID == "" || at == "" {
		return
	}
	begin.Mode = cmp.Or(begin.Mode, chat.RuntimeModeFor(""))
	if at != c.otherDevice(chat.ProjectHost) {
		// The chat works on nothing there: an agent of that computer does it.
		begin.From = ""
		return
	}
	// The chat's agent works on that project from here, and so do the nodes
	// that name no other.
	if begin.Who.Agent == "" {
		sel := chat.EffectiveUserSelection()
		begin.Who = agentproto.FlowAgent{
			Agent: agentproto.EngineForProfile(sel), Model: sel.Model, Effort: cmp.Or(begin.Who.Effort, sel.Effort), ServiceTier: sel.ServiceTier, Computer: begin.Who.Computer,
		}
	}
	begin.Who.Computer = cmp.Or(begin.Who.Computer, c.thisComputer())
}

// beginOn starts a run on a computer, "" for this one.
func (c flowCall) beginOn(device string, said *agentproto.IssueQuote, begin agentproto.FlowBegin) (out flowRead, err error) {
	if device == "" {
		f, err := c.engine.Begin(c.ctx, c.by(), said, begin)
		if err != nil {
			return out, err
		}
		return c.readRun(f), nil
	}
	return c.act(device, said, map[string]any{"action": "start", "begin": begin})
}
