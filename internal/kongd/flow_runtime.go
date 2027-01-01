//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
	"kong/internal/agentsvc/flow/script"
	"kong/internal/agentsvc/sched/room"
	"kong/internal/agentsvc/sched/workflow"
	"kong/internal/agentsvc/worktree"
)

// The Workflow engine as this computer runs it (docs/specs/workflows.md 6):
// ordinary chats do the nodes, a run of a Git project works in a worktree of
// its own, the commands Kong judges by run in the system's shell, and rules
// and scripts run on moejs.

// newFlowEngine makes the engine over the runs of svc, or nil when this
// computer keeps none.
func newFlowEngine(svc *agentsvc.Service, rooms *room.Module) (*workflow.Module, error) {
	if svc.Flows() == nil {
		return nil, nil
	}
	return workflow.New(svc, workflow.Options{
		Flows:   svc.Flows(),
		Chats:   flowChats{svc: svc},
		Folders: flowFolders{svc: svc},
		World:   flowWorld{svc: svc},
		Shell: workflow.OSShell{Env: func(ctx context.Context) []string {
			// What the user's shell has on its path, as an agent's turn has.
			env, _ := svc.BuildBaseEnvironment(ctx)
			return env
		}},
		Rules: script.New(script.Options{}),
		Desk:  flowDesk{svc: svc},
		Hives: flowHives{svc: svc, rooms: rooms},
		Link:  svc.FlowLink(),
		Web:   flowWeb(),
	})
}

// goOnWithFlows has runs go on where they stood (docs/specs/workflows.md 8.3).
// It comes once this server has its addresses, so that no second one starts
// turns beside it, and before anybody can call it.
func (s *Server) goOnWithFlows() {
	if s.sched == nil || s.sched.Workflow == nil {
		return
	}
	s.sched.Workflow.Start(s.agent.SchedulerContext())
	s.agent.TellFlowsOfRestart()
}

// flowWeb sends what a script fetches. An address that does not begin to
// answer within a minute has failed; how long an answer takes has no limit.
func flowWeb() http.RoundTripper {
	web, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	web = web.Clone()
	web.ResponseHeaderTimeout = time.Minute
	return web
}

// flowDesk is what a script reaches of Kong outside its run's folder.
type flowDesk struct{ svc *agentsvc.Service }

var _ workflow.Desk = flowDesk{}

func (d flowDesk) Devices(context.Context) []workflow.Device {
	list := d.svc.FlowDevices()
	out := make([]workflow.Device, 0, len(list))
	for _, c := range list {
		out = append(out, workflow.Device{ID: c.ID, Name: c.Name, Online: c.Online, This: c.This})
	}
	return out
}

func (d flowDesk) Task(ctx context.Context, f agentproto.Flow, comment, change string) (map[string]any, error) {
	return d.svc.FlowTask(ctx, f, comment, change)
}

func (d flowDesk) Tell(ctx context.Context, f agentproto.Flow, node, text, change string) error {
	return d.svc.FlowTell(ctx, f, node, text, change)
}

// flowLeases are the worktrees of runs that are not over. No chat may hold
// one yet, so the sweep for orphans is told of them.
func flowLeases(svc *agentsvc.Service, mgr agentsvc.WorktreeManager) map[string]bool {
	out := map[string]bool{}
	flows := svc.Flows()
	if flows == nil || mgr == nil {
		return out
	}
	for _, sum := range flows.Unfinished() {
		f, err := flows.Flow(sum.ID)
		if err != nil || !f.Worktree || f.Project == nil {
			continue
		}
		for _, lease := range mgr.ListByProject(f.Project.ID) {
			if lease.Path == f.Folder || copyOfRun(lease, f.Branch) {
				out[lease.ID] = true
			}
		}
	}
	return out
}

// flowChats starts the chats of nodes.
type flowChats struct{ svc *agentsvc.Service }

var _ workflow.Chats = flowChats{}

func (c flowChats) Start(ctx context.Context, n workflow.NodeChat) (agentproto.Session, error) {
	run := n.FlowID
	if f, err := c.svc.Flows().Flow(n.FlowID); err == nil {
		run = f.Name
	}
	return c.svc.StartFlowNode(ctx, agentsvc.FlowNodeStart{
		Run: run, Node: n.Node.Name, FlowID: n.FlowID, NodeID: n.Node.ID, ProjectID: n.ProjectID, Title: n.Title, Mode: n.Mode,
		Folder: n.Folder, Branch: n.Branch, Who: n.Who, At: n.At, Under: n.Under, Bot: n.Bot, BotHost: n.BotHost, Schedule: n.Schedule, Issue: n.Issue,
	})
}

func (c flowChats) Place(ctx context.Context, sessionID, folder, branch string) error {
	sess, proj, ok := roomCopies(c).chat(sessionID)
	if !ok {
		if _, computer, elsewhere := c.svc.RoomLink().Chat(sessionID); elsewhere && computer != "" {
			return nil // it has not asked for a folder yet, and is told this one
		}
		return agentsvc.ErrSessionNotFound
	}
	if at := strings.TrimSpace(sess.WorktreePath); at == folder || at == "" && folder == proj.RootPath {
		return nil
	}
	return roomCopies(c).place(ctx, sess, proj, folder, branch)
}

// flowHives has the hives of this computer do nodes.
type flowHives struct {
	svc   *agentsvc.Service
	rooms *room.Module
}

var _ workflow.Hives = flowHives{}

func (h flowHives) Open(ctx context.Context, n workflow.NodeHive) (string, error) {
	if err := h.heardOf(ctx, n.Lead); err != nil {
		return "", err
	}
	in := room.NodeOpen{Lead: n.Lead.SessionID, Title: n.Title, Goal: n.Goal, After: n.After, NamesFrom: n.NamesFrom}
	if len(n.Names) > 0 {
		in.Name = n.Names[0]
	}
	if n.Shared {
		in.Files = agentproto.RoomFilesShared
	}
	for i, a := range n.With {
		if a.Agent == "" && a.Computer == "" {
			a.Computer = n.Lead.Device // one more of the lead's own
		}
		in.With = append(in.With, room.With{Agent: a.Agent, Model: a.Model, ReasoningEffort: a.Effort, ServiceTier: a.ServiceTier, Computer: a.Computer})
		if i+1 < len(n.Names) {
			in.With[i].Name = n.Names[i+1]
		}
	}
	r, err := h.rooms.OpenForNode(ctx, in)
	return r.ID, err
}

// leadWait is how long a hive waits for word of a chat that another computer
// has just made. It comes with that computer's list of chats, in a moment.
const leadWait = 10 * time.Second

// heardOf waits until this computer knows the chat that is to lead a hive.
func (h flowHives) heardOf(ctx context.Context, lead agentproto.SessionRef) error {
	if lead.Device == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, leadWait)
	defer cancel()
	for {
		if _, _, ok := h.svc.RoomLink().Chat(lead.SessionID); ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s has not told of the session that leads the hive", h.svc.FlowLink().Name(lead.Device))
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (h flowHives) Hive(id string) (workflow.Hive, bool) {
	r, ok := h.rooms.Room(id)
	if !ok {
		return workflow.Hive{}, false
	}
	over, rests := r.State == agentproto.RoomStateEnded, h.rooms.AtRest(id)
	finished := r.State == agentproto.RoomStateFinished
	if over && r.Conclusion != "" {
		// A hive that was taken up again keeps its old conclusion.
		finished = !slices.ContainsFunc(r.Tasks, func(t agentproto.RoomTask) bool { return t.State != agentproto.RoomTaskDone })
	}
	out := workflow.Hive{
		ID: r.ID, Over: over, Finished: finished, Conclusion: r.Conclusion,
		Busy: !rests, Branch: r.Branch, Left: len(r.FilesToBring()) > 0,
	}
	if !over && !out.Finished {
		out.Waits = room.WaitsForPerson(r, rests)
	}
	return out, true
}

func (h flowHives) Led(sessionID string) (workflow.Hive, bool) {
	id, _, ok := h.rooms.RoomOf(sessionID)
	if !ok {
		return workflow.Hive{}, false
	}
	if r, ok := h.rooms.Room(id); !ok || r.Home != sessionID {
		return workflow.Hive{}, false
	}
	return h.Hive(id)
}

func (h flowHives) BringIn(ctx context.Context, id string) ([]string, error) {
	res, err := h.rooms.BringIn(ctx, id)
	if busy := (*room.BusyError)(nil); errors.As(err, &busy) {
		return nil, fmt.Errorf("%w: %w", workflow.ErrFolderBusy, err)
	}
	return res.Conflicts, err
}

func (h flowHives) Add(ctx context.Context, id, title, details string) error {
	_, err := h.rooms.AddTasks(ctx, id, agentproto.RoomAuthorKong, []agentproto.RoomTaskAdd{{Title: title, Details: details}})
	return err
}

func (h flowHives) Pause(ctx context.Context, id string) error { return h.rooms.Halt(ctx, id) }

func (h flowHives) Resume(ctx context.Context, id string) error { return h.rooms.Resume(ctx, id) }

func (h flowHives) End(ctx context.Context, id string) error { return h.rooms.End(ctx, id) }

// flowFolders gives runs their folders through Kong's worktree engine. It is
// plain Git, and the person's own checkout is never changed.
type flowFolders struct{ svc *agentsvc.Service }

var _ workflow.Folders = flowFolders{}

func (f flowFolders) Own(ctx context.Context, want workflow.OwnFolder) (workflow.Folder, error) {
	mgr := f.svc.Worktrees()
	if mgr == nil {
		return workflow.Folder{}, errors.New("Kong's worktree engine is not running")
	}
	proj, dir, err := f.svc.FlowFolder(want.ProjectID, want.From)
	if err != nil {
		return workflow.Folder{}, err
	}
	if has, err := worktree.HasCommit(ctx, dir); err != nil {
		return workflow.Folder{}, err
	} else if !has {
		return workflow.Folder{}, workflow.ErrNoGit
	}
	base, err := worktree.CurrentBase(ctx, dir)
	if err != nil {
		return workflow.Folder{}, err
	}
	origin := false
	if want.Base != nil {
		base, origin = want.Base.Ref, want.Base.FromOrigin
	}
	lease, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{
		ProjectID:         proj.ID,
		ProjectRoot:       proj.RootPath,
		MemberName:        want.Name,
		Origin:            agentproto.WorktreeOriginFlow,
		Branch:            "kong/" + want.Name,
		BaseRef:           base,
		StartFromOrigin:   origin,
		UseBranchHashPath: true,
	})
	if err != nil {
		return workflow.Folder{}, err
	}
	if want.Base != nil {
		base = lease.BaseRef
	}
	return workflow.Folder{Path: lease.Path, Branch: lease.Branch, Base: base}, nil
}

func (f flowFolders) Ready(ctx context.Context, projectID string, folder workflow.Folder) error {
	return f.svc.RestoreFlowFolder(ctx, projectID, folder.Path, folder.Branch)
}

func (f flowFolders) Root(projectID, from string) (string, error) {
	_, dir, err := f.svc.FlowFolder(projectID, from)
	return dir, err
}

// copyOfRun reports whether a worktree is the copy that a node of the run on a
// branch works in.
func copyOfRun(lease agentsvc.WorktreeLease, branch string) bool {
	return branch != "" && lease.Origin == agentproto.WorktreeOriginFlow && strings.HasPrefix(lease.Branch, branch+"-")
}

// copyAt finds the copy on a branch, and brings one back that Kong took away
// while nothing in it was uncommitted. made says it is new.
func (f flowFolders) copyAt(ctx context.Context, projectID string, run workflow.Folder, branch string) (at workflow.Folder, lease string, made bool, err error) {
	mgr := f.svc.Worktrees()
	if mgr == nil {
		return at, "", false, errors.New("Kong's worktree engine is not running")
	}
	proj, ok := f.svc.FindProject(projectID)
	if !ok {
		return at, "", false, fmt.Errorf("no project %s", projectID)
	}
	for _, l := range mgr.ListByProject(proj.ID) {
		if l.Branch == branch {
			return workflow.Folder{Path: l.Path, Branch: branch, Base: run.Branch}, l.ID, false, f.svc.RestoreFlowFolder(ctx, projectID, l.Path, branch)
		}
	}
	had, err := worktree.HasBranch(ctx, run.Path, branch)
	if err != nil {
		return at, "", false, err
	}
	l, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{
		ProjectID: proj.ID, ProjectRoot: proj.RootPath, MemberName: strings.TrimPrefix(branch, "kong/"),
		Origin: agentproto.WorktreeOriginFlow, Branch: branch, BaseRef: run.Branch, UseBranchHashPath: true,
	})
	return workflow.Folder{Path: l.Path, Branch: branch, Base: run.Branch}, l.ID, !had, err
}

func (f flowFolders) Copy(ctx context.Context, projectID string, run workflow.Folder, name string, without []string) (workflow.Folder, error) {
	if _, err := worktree.CommitAll(ctx, run.Path, leftByRun); err != nil {
		return workflow.Folder{}, err
	}
	at, lease, made, err := f.copyAt(ctx, projectID, run, run.Branch+"-"+name)
	if err != nil {
		return workflow.Folder{}, err
	}
	if made {
		conflicts, err := worktree.TakeBack(ctx, at.Path, without, "Start over: take back what the node did before")
		if err == nil && len(conflicts) > 0 {
			err = fmt.Errorf("what came later stands on what the node did before: %s", strings.Join(conflicts, ", "))
		}
		if err != nil {
			_ = f.svc.Worktrees().Release(ctx, lease, true)
			_ = worktree.DropBranch(ctx, run.Path, at.Branch)
			return workflow.Folder{}, err
		}
		return at, nil
	}
	if _, err := worktree.CommitAll(ctx, at.Path, leftByNode); err != nil {
		return workflow.Folder{}, err
	}
	if worktree.FastForward(ctx, at.Path, run.Branch) != nil {
		// It holds work that is not in the run's folder yet. What does not
		// merge now is its session's to resolve when it has finished.
		_, err = worktree.MergeIntoCheckout(ctx, at.Path, run.Branch, "Bring the copy up to the Workflow run")
	}
	return at, err
}

// leftByNode names the commit of what a node left uncommitted in its copy.
const leftByNode = "Work of the node left uncommitted"

func (f flowFolders) BringIn(ctx context.Context, projectID string, run, from workflow.Folder, message string) (string, []string, error) {
	if busy, ok := f.svc.HasActiveTurnInCheckout(run.Path); ok {
		return "", nil, fmt.Errorf("%w: %q", workflow.ErrFolderBusy, busy.Title)
	}
	at, _, _, err := f.copyAt(ctx, projectID, run, from.Branch)
	if err != nil {
		return "", nil, err
	}
	for dir, left := range map[string]string{at.Path: leftByNode, run.Path: leftByRun} {
		if _, err := worktree.CommitAll(ctx, dir, left); err != nil {
			return "", nil, err
		}
	}
	res, err := worktree.MergeIntoCheckout(ctx, run.Path, from.Branch, message)
	if err == nil && len(res.Conflicts) == 0 {
		// The copy moves up to the run's newest work for its next round.
		_ = worktree.FastForward(ctx, at.Path, run.Branch)
	}
	return res.Commit, res.Conflicts, err
}

func (f flowFolders) Snapshot(ctx context.Context, dir, name string) (string, error) {
	return worktree.Snapshot(ctx, dir, name, "Kong: the folder of a Workflow run")
}

func (f flowFolders) Restore(ctx context.Context, dir, ref string) error {
	if busy, ok := f.svc.HasActiveTurnInCheckout(dir); ok {
		return fmt.Errorf("%q still works in the folder", busy.Title)
	}
	return worktree.RestoreSnapshot(ctx, dir, ref)
}

func (f flowFolders) Changed(ctx context.Context, dir, since string) ([]workflow.Change, error) {
	files, err := worktree.ChangedSince(ctx, dir, since)
	out := make([]workflow.Change, len(files))
	for i, c := range files {
		out[i] = workflow.Change(c)
	}
	return out, err
}

func (f flowFolders) Drop(ctx context.Context, projectID string, folder workflow.Folder, keeps string) error {
	// The names are the repository's, whichever checkout asks.
	dir := folder.Path
	if proj, ok := f.svc.FindProject(projectID); ok && proj.RootPath != "" {
		dir = proj.RootPath
	}
	err := worktree.DropSnapshots(ctx, dir, keeps)
	if folder.Branch == "" {
		return err
	}
	paths := []string{folder.Path}
	if mgr := f.svc.Worktrees(); mgr != nil {
		for _, lease := range mgr.ListByProject(projectID) {
			if copyOfRun(lease, folder.Branch) {
				paths = append(paths, lease.Path)
			}
		}
	}
	for _, path := range paths {
		// A folder with work that is not committed stays, which is no failure.
		if dropErr := f.svc.DropFlowFolder(ctx, projectID, path); dropErr != nil && !errors.Is(dropErr, worktree.ErrWorktreeDirty) {
			err = errors.Join(err, dropErr)
		}
	}
	return err
}

// flowWorld tells the facts outside a run: the boxes of its task and how its
// pull or merge request stands.
type flowWorld struct{ svc *agentsvc.Service }

var _ workflow.World = flowWorld{}

func (w flowWorld) Items(ctx context.Context, f agentproto.Flow) ([]string, int, error) {
	return w.svc.FlowItems(ctx, f)
}

func (w flowWorld) Request(ctx context.Context, f agentproto.Flow, what string) (bool, bool, string, error) {
	if f.Project == nil {
		return false, false, "The run has no project.", nil
	}
	return w.svc.FlowRequest(ctx, f.Project.ID, f.Branch, what)
}

func (w flowWorld) Sensed(_ context.Context, l flow.Listen) (agentproto.FlowSensed, error) {
	return w.svc.FlowSensed(l), nil
}

func (w flowWorld) Address(path string) string { return w.svc.FlowAddress(path) }
