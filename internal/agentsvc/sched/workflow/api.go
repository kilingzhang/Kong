//go:build !ios && !android

package workflow

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// ErrNotANode says a session that is no node of a run tried to speak as one.
var ErrNotANode = errors.New("this chat does no node of a Workflow run")

// Begin starts a run for the user, or for an agent the user asked.
func (m *Module) Begin(ctx context.Context, by agentproto.IssueAuthor, said *agentproto.IssueQuote, in agentproto.FlowBegin) (agentproto.Flow, error) {
	if in.Owner.Kind == agentproto.FlowOwnerNode {
		return agentproto.Flow{}, errors.New("a run inside a node is started by its run")
	}
	return m.begin(ctx, by, said, in, nil)
}

// begin starts a run. around is the run whose node it is: it shares that
// run's folder.
func (m *Module) begin(ctx context.Context, by agentproto.IssueAuthor, said *agentproto.IssueQuote, in agentproto.FlowBegin, around *flow.State) (agentproto.Flow, error) {
	start := agentproto.FlowStart{
		Owner: in.Owner, Name: strings.TrimSpace(in.Name), Wanted: strings.TrimSpace(in.Wanted),
		Mode: in.Mode, Who: in.Who, Allowed: in.Allowed, Files: in.Files, Chosen: strings.TrimSpace(in.Chosen), Hook: rand.Text(),
	}
	if start.Owner.Kind == "" {
		start.Owner.Kind = agentproto.FlowOwnerTrial
	}
	if strings.TrimSpace(in.Change) == "" {
		return agentproto.Flow{}, errors.New("a start names its change, so that it happens once")
	}
	f, err := m.make(ctx, by, said, in, start, around)
	if err != nil {
		return f, err
	}
	m.Look(context.WithoutCancel(ctx), f.ID)
	return m.flows.Flow(f.ID)
}

// make gives a run its drawing and its folder and writes its start. A start
// that came before is the run it made: nothing is prepared a second time.
func (m *Module) make(ctx context.Context, by agentproto.IssueAuthor, said *agentproto.IssueQuote, in agentproto.FlowBegin, start agentproto.FlowStart, around *flow.State) (agentproto.Flow, error) {
	m.starting.Lock()
	defer m.starting.Unlock()
	if f, found, err := m.flows.Begun(in.Change); err != nil || found {
		return f, err
	}
	if ref, ok := start.Owner.ForTask(); ok {
		// A task has one run at a time, whoever starts it.
		for _, sum := range m.flows.OfOwner(agentproto.FlowOwnerTask, ref.Device, ref.ID) {
			if sum.State != agentproto.FlowOver {
				return agentproto.Flow{}, fmt.Errorf("%w: the task has a run that is not over: %s (%s). End it first, or let it go on", flow.ErrRefused, sum.Name, sum.ID)
			}
		}
	}
	from := agentproto.Session{}
	if in.From != "" && m.host != nil {
		if sess, proj, ok := m.host.FindSession(in.From); ok {
			from = sess
			if in.ProjectID == "" {
				in.ProjectID = proj.ID
			}
		}
	}
	switch {
	case in.Drawing != nil:
		start.Drawing = in.Drawing.Clone()
		if in.TemplateHome != "" {
			// A Workflow of another computer came with the start.
			start.Template, start.TemplateHome, start.Version = in.Template, in.TemplateHome, in.Version
		} else if tpl, err := m.flows.Template(in.Template, in.Version); err == nil {
			// One of this computer, with changes that are kept nowhere yet.
			start.Template, start.Version, start.Name = tpl.ID, tpl.Version, cmp.Or(start.Name, tpl.Name)
		}
	case in.Template != "":
		tpl, err := m.flows.Template(in.Template, in.Version)
		// The version for the project or for all of them runs in its place, unless
		// a version was asked for by its number.
		if err == nil && in.Version == 0 {
			tpl, err = m.flows.ForProject(in.Template, m.projectOf(in, around))
		}
		if err != nil {
			return agentproto.Flow{}, err
		}
		start.Template, start.Version, start.Drawing = tpl.ID, tpl.Version, tpl.Drawing.Clone()
		if start.Name == "" {
			start.Name = tpl.Name
		}
	default:
		return agentproto.Flow{}, errors.New("a run needs a Workflow to run")
	}
	if start.Name == "" {
		start.Name = "Workflow"
	}
	// The run keeps its own copy of the kinds of nodes it uses.
	if err := m.flows.Own(&start.Drawing); err != nil {
		return agentproto.Flow{}, err
	}
	if marks := start.Drawing.Marks(); len(marks) > 0 {
		return agentproto.Flow{}, fmt.Errorf("the Workflow does not add up: %s", start.Drawing.MarkWords(marks[0]))
	}

	if start.Mode == "" && from.ID != "" {
		start.Mode = from.RuntimeModeFor("")
	}
	if start.Who.Agent == "" && from.ID != "" {
		// Nodes that name no agent run on the one of the chat it began in.
		own := from.EffectiveUserSelection()
		start.Who.Agent = agentproto.EngineForProfile(own)
		if start.Who.Model == "" {
			start.Who.Model = own.Model
		}
		if start.Who.Effort == "" {
			start.Who.Effort = own.Effort
		}
		if start.Who.ServiceTier == "" {
			start.Who.ServiceTier = own.ServiceTier
		}
	}
	if in.ProjectID == "" && around == nil {
		for _, n := range start.Drawing.Nodes {
			if !n.Off && (n.Kind == agentproto.FlowNodeAgent || n.Kind == agentproto.FlowNodeReview) {
				return agentproto.Flow{}, fmt.Errorf("%s is done by a session, and a session works in a project: name the project of the run", orText(n.Name, "A node"))
			}
		}
	}
	switch {
	case around != nil:
		a := around.Start()
		start.Project, start.Folder, start.Worktree, start.Branch, start.Base, start.Since = a.Project, a.Folder, a.Worktree, a.Branch, a.Base, a.Since
		start.Keeps = a.Keeps
		if v, ok := around.Visit(in.Owner.Visit); ok {
			start.Beside = besideOthers(around, v.Node)
		}
	case in.ProjectID != "":
		start.Project = &agentproto.IssueProject{ID: in.ProjectID}
		if err := m.place(ctx, &start, in); err != nil {
			return agentproto.Flow{}, err
		}
	}
	return m.flows.Start(in.Change, by, said, start)
}

// projectOf is the project a run that begins works in: that of the run it
// is a node of, else the one it names.
func (m *Module) projectOf(in agentproto.FlowBegin, around *flow.State) *agentproto.IssueProject {
	switch {
	case around != nil:
		return around.Start().Project
	case in.ProjectID != "":
		return &agentproto.IssueProject{ID: in.ProjectID}
	}
	return nil
}

// place gives a run the folder it works in: a worktree of its own in a Git
// project unless the project's folder was picked, and the project's folder
// where there is no Git (docs/specs/workflows.md 5). A worktree that cannot be
// made for another reason stops the start: the run must not turn up among the
// files the user is working on.
func (m *Module) place(ctx context.Context, start *agentproto.FlowStart, in agentproto.FlowBegin) error {
	if m.folders == nil {
		return nil
	}
	name, err := branchName()
	if err != nil {
		return err
	}
	start.Keeps = name
	if in.Folder != agentproto.FlowFolderProject {
		own, err := m.folders.Own(ctx, OwnFolder{ProjectID: in.ProjectID, Name: name, Base: in.Base, From: in.From})
		if err == nil {
			start.Folder, start.Worktree, start.Branch, start.Base = own.Path, true, own.Branch, own.Base
			if ref, snapErr := m.folders.Snapshot(ctx, own.Path, name+"/start"); snapErr == nil {
				start.Since = ref
			}
			return nil
		}
		if in.Folder == agentproto.FlowFolderOwn || !errors.Is(err, ErrNoGit) {
			return fmt.Errorf("the run cannot have a folder of its own: %w", err)
		}
	}
	start.Folder = in.Checkout
	if start.Folder == "" {
		if start.Folder, err = m.folders.Root(in.ProjectID, in.From); err != nil {
			return err
		}
	} else if info, err := os.Stat(start.Folder); err != nil || !info.IsDir() {
		return fmt.Errorf("the folder the run is to work in is not there: %s", start.Folder)
	}
	if ref, err := m.folders.Snapshot(ctx, start.Folder, name+"/start"); err == nil {
		start.Since = ref
	}
	return nil
}

// Remove removes a run that is over, with the runs inside its nodes, the
// snapshots Kong kept for it, and its own folder when nothing uses that and
// nothing in it is uncommitted. The run's branch stays.
func (m *Module) Remove(ctx context.Context, id string) error {
	st, err := m.flows.State(id)
	if err != nil {
		return err
	}
	start := st.Start()
	if start.Owner.Kind == agentproto.FlowOwnerNode {
		return fmt.Errorf("%w: a run inside a node goes with its run", flow.ErrRefused)
	}
	var inner []string
	for _, v := range st.Visits() {
		inner = append(inner, v.Flows...)
	}
	if err := m.flows.Remove(id); err != nil {
		return err
	}
	for _, child := range inner {
		_ = m.flows.Remove(child)
	}
	m.mu.Lock()
	delete(m.runs, id)
	for session, at := range m.seats {
		if at.flow == id {
			delete(m.seats, session)
		}
	}
	for hive, run := range m.led {
		if run == id {
			delete(m.led, hive)
		}
	}
	m.mu.Unlock()
	if m.folders != nil && start.Folder != "" && start.Keeps != "" {
		project := ""
		if start.Project != nil {
			project = start.Project.ID
		}
		folder := Folder{Path: start.Folder, Branch: start.Branch, Base: start.Base}
		if !start.Worktree {
			folder.Branch = ""
		}
		if err := m.folders.Drop(ctx, project, folder, start.Keeps); err != nil {
			return fmt.Errorf("the run is removed, but what Kong kept of its folder is still there: %w", err)
		}
	}
	return nil
}

// branchName names the branch of a run's own folder, and what its snapshots
// are kept under. It is made before the run has its ID.
func branchName() (string, error) {
	var b [5]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "wf-" + hex.EncodeToString(b[:]), nil
}

// Sharing lists the runs that are not over and work in the same folder as a
// run, when that folder is not its own: Kong says so, since they may change
// the same files.
func (m *Module) Sharing(id string) []agentproto.FlowSummary {
	st, err := m.flows.State(id)
	if err != nil || st.Start().Worktree || st.Start().Folder == "" {
		return nil
	}
	var out []agentproto.FlowSummary
	for _, sum := range m.flows.Unfinished() {
		if sum.ID == id || sum.Owner.Kind == agentproto.FlowOwnerNode {
			continue
		}
		if other, err := m.flows.State(sum.ID); err == nil && other.Start().Folder == st.Start().Folder {
			out = append(out, sum)
		}
	}
	return out
}

// Act does one thing to a run by hand: for the user, or for an agent that
// quotes the words in which the user asked for it (docs/specs/workflows.md
// 6.5, 9).
func (m *Module) Act(ctx context.Context, by agentproto.IssueAuthor, said *agentproto.IssueQuote, in agentproto.FlowAct) (agentproto.Flow, error) {
	text := strings.TrimSpace(in.Text)
	if in.Do == agentproto.FlowDoChange {
		ops, err := m.flows.OwnOps(in.Ops)
		if err != nil {
			f, _ := m.flows.Flow(in.Flow)
			return f, err
		}
		in.Ops = ops
	}
	if err := m.knowsComputers(&in); err != nil {
		f, _ := m.flows.Flow(in.Flow)
		return f, err
	}
	brought, err := m.passes(ctx, in)
	if err != nil {
		f, _ := m.flows.Flow(in.Flow)
		return f, err
	}
	out, _, err := m.write(ctx, in.Flow, in.Change, by, func(st *flow.State) ([]agentproto.FlowRecord, error) {
		recs, err := flow.Act(st, in, text)
		if err == nil {
			recs = append(brought, recs...)
		}
		for i := range recs {
			recs[i].Said = said
		}
		return recs, err
	})
	if err != nil {
		return out, err
	}
	m.Look(context.WithoutCancel(ctx), in.Flow)
	return m.flows.Flow(in.Flow)
}

// knowsComputers checks the computers a change names, so that a wrong name is
// refused at once and not when the run comes to the node. A node is given to
// a computer by its ID, which stays when the computer is renamed.
func (m *Module) knowsComputers(in *agentproto.FlowAct) error {
	check := func(who agentproto.FlowAgent) error {
		if _, err := m.computerOf(who); err != nil {
			return fmt.Errorf("%w: %w", flow.ErrRefused, err)
		}
		return nil
	}
	if in.Who != nil {
		if err := check(*in.Who); err != nil {
			return err
		}
		who := *in.Who
		if at, _ := m.computerOf(who); at != "" {
			who.Computer = at
		}
		in.Who = &who
	}
	for _, op := range in.Ops {
		if op.Node == nil || op.Node.Who == nil {
			continue
		}
		who := op.Node.Who
		for _, a := range append(append([]agentproto.FlowAgent{who.FlowAgent}, who.Others...), who.Hive...) {
			if err := check(a); err != nil {
				return err
			}
		}
	}
	return nil
}

// Say takes what the session of a node says about its node: that it is
// finished, that it cannot be done this way, or its verdict as a judge. It
// returns what the session is told. The run moves on when the session's turn
// has ended.
func (m *Module) Say(ctx context.Context, by agentproto.IssueAuthor, sessionID string, in agentproto.FlowSay) (string, error) {
	m.mu.Lock()
	at, ok := m.seats[sessionID]
	id := at.flow
	if ok && at.device != "" {
		// It speaks within a turn, also when this Kong did not see it start.
		m.runLocked(id).inTurn[sessionID] = true
	}
	m.mu.Unlock()
	if !ok {
		return "", ErrNotANode
	}
	text := strings.TrimSpace(in.Text)
	leads := false
	if m.hives != nil {
		_, leads = m.hives.Led(sessionID)
	}
	forScript := false
	_, _, err := m.write(ctx, id, "", by, func(st *flow.State) ([]agentproto.FlowRecord, error) {
		v, ok := seatVisit(st, sessionID)
		if !ok {
			// A session a script started speaks to the script.
			if sv, step, found := seatStep(st, sessionID); found {
				forScript = true
				return sayStep(sv, step, sessionID, in, text)
			}
		}
		if !ok || v.Work != agentproto.FlowWorkStarted {
			return nil, fmt.Errorf("%w: your node is not under way now; the run has moved on", flow.ErrRefused)
		}
		node, _ := st.Graph().Node(v.Node)
		judge := node.Kind == agentproto.FlowNodeReview
		switch in.Say {
		case agentproto.FlowSayDone:
			if judge {
				return nil, fmt.Errorf(`%w: you judge this node: say what you found with action "verdict"`, flow.ErrRefused)
			}
			if leads {
				return nil, fmt.Errorf("%w: your hive does this node, so it is finished when the hive is: put what is left on the hive's list, and have the hive finish", flow.ErrRefused)
			}
			shown, err := shownBy(st, node, v, in)
			if err != nil {
				return nil, err
			}
			return []agentproto.FlowRecord{workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkDone, Text: text, Results: in.Results, Shown: shown})}, nil
		case agentproto.FlowSayStuck:
			if text == "" {
				return nil, fmt.Errorf("%w: say why it cannot be done this way", flow.ErrRefused)
			}
			return []agentproto.FlowRecord{workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkStuck, Text: text})}, nil
		case agentproto.FlowSayVerdict:
			if !judge {
				return nil, fmt.Errorf(`%w: you do this node and do not judge it: say "done" or "stuck"`, flow.ErrRefused)
			}
			verdict := agentproto.FlowVerdict{Visit: v.ID, Holds: in.Holds, Reason: strings.TrimSpace(in.Reason), Text: text}
			for _, f := range in.Findings {
				f.Text = strings.TrimSpace(f.Text)
				if f.Text == "" {
					continue
				}
				f.Node, f.ByUser = node.ID, false
				if f.Key == "" {
					f.Key = "r:" + node.ID + ":" + flow.Digest(f.Text)
				}
				verdict.Findings = append(verdict.Findings, f)
			}
			if !verdict.Holds && !blocks(verdict.Findings) {
				return nil, fmt.Errorf("%w: a verdict that does not hold names at least one finding that is no remark", flow.ErrRefused)
			}
			shown, err := shownBy(st, node, v, in)
			if err != nil {
				return nil, err
			}
			return []agentproto.FlowRecord{
				{Kind: agentproto.FlowRecordVerdict, Verdict: &verdict},
				workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkDone, Text: text, Shown: shown}),
			}, nil
		}
		return nil, fmt.Errorf("%w: a node says done, stuck, or verdict", flow.ErrRefused)
	})
	if err != nil {
		return "", err
	}
	if forScript {
		return "Noted. End your turn now: the node that asked for this work goes on with what you left.", nil
	}
	m.mu.Lock()
	inTurn := m.runLocked(id).inTurn[sessionID]
	m.mu.Unlock()
	if !inTurn {
		// It spoke outside a turn Kong saw start: nothing is left to wait for.
		m.Look(context.WithoutCancel(ctx), id)
	}
	return "Noted. End your turn now: Kong judges the node and moves the run on once your turn has ended. If the run comes back to this node, you are woken here with what is still open.", nil
}

func blocks(findings []agentproto.FlowFinding) bool {
	for _, f := range findings {
		if !f.Remark {
			return true
		}
	}
	return false
}
