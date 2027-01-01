//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/codehost"
)

// What the Workflow engine needs of this computer: the chats of its nodes,
// the folder a run works in, and the facts that lie outside a run
// (docs/specs/workflows.md 6). The engine itself is a scheduler module.

// FlowNodeStart is the chat a node of a run needs.
type FlowNodeStart struct {
	// Run and Node name the run and the node, for the user to read.
	Run, Node      string
	FlowID, NodeID string
	ProjectID      string
	Title          string
	Mode           string
	// Folder is where the run works, and Branch the one of a folder of its
	// own.
	Folder, Branch string
	// Who is the agent that does the node, and At the other computer it runs
	// on, "" for this one.
	Who agentproto.FlowAgent
	At  string
	// Under is the chat the run was started from, and Bot the Bot whose run
	// it is, which lives on BotHost, "" for here.
	Under        agentproto.SessionRef
	Bot, BotHost string
	// Schedule is the scheduled task that started the run, if one did.
	Schedule string
	Issue    *agentproto.IssueRef
}

// StartFlowNode makes the chat that does a node of a run here, on the computer
// of its agent. It starts no turn.
func (s *Service) StartFlowNode(ctx context.Context, in FlowNodeStart) (agentproto.Session, error) {
	proj, ok := s.store.FindProject(in.ProjectID)
	if !ok {
		return agentproto.Session{}, errors.New("the run names no project on this computer, so the node has no folder to work in")
	}
	if proj.IsElsewhere() {
		return agentproto.Session{}, fmt.Errorf("the project is on %s; a run works on the computer that has its project", s.computerName(proj.Host.Device))
	}
	host := s.otherDevice(in.BotHost)
	bot, ofBot := s.Bot(in.Bot)
	if host != "" {
		bot = agentproto.Bot{ID: in.Bot}
	}
	if chat, _, ok := s.store.FindSession(bot.ChatSessionID); ofBot && ok {
		// The chat is the Bot's work: it runs on the Bot's agent, and never
		// looser than the user has the Bot now.
		in.Under = agentproto.SessionRef{SessionID: chat.ID}
		if agentproto.RuntimeModeRank(chat.RuntimeMode) < agentproto.RuntimeModeRank(in.Mode) {
			in.Mode = chat.RuntimeMode
		}
	}
	start := agentproto.FlowChatStart{
		ProjectID: proj.ID, Title: in.Title, Mode: in.Mode, Branch: strings.TrimSpace(in.Branch),
		Who: in.Who, SpawnedBy: in.Under, BotID: bot.ID, BotHost: host, Flow: in.FlowID, Node: in.NodeID, Schedule: in.Schedule,
	}
	if folder := strings.TrimSpace(in.Folder); folder != strings.TrimSpace(proj.RootPath) {
		start.Worktree = folder
	}
	if mgr := s.Worktrees(); mgr != nil && start.Worktree != "" {
		for _, lease := range mgr.ListByProject(proj.ID) {
			if lease.Path == start.Worktree {
				start.Lease = lease.ID
			}
		}
	}
	if in.Issue != nil && in.Issue.ID != "" {
		start.Issue = &agentproto.IssueBinding{IssueRef: *in.Issue, From: agentproto.LinkFromFact, Why: fmt.Sprintf("the node %q of the Workflow run %q", in.Node, in.Run)}
	}
	if in.At == "" {
		return s.StartFlowChat(ctx, start)
	}
	start.Who.Computer = ""
	if start.Who.Agent == "" {
		// What it would run on here, when that computer has it too.
		if like, err := s.flowAgent(ctx, proj.ID, in.Under.SessionID, agentproto.FlowAgent{}, agentproto.FlowAgent{}); err == nil {
			start.Like = agentproto.FlowAgent{Agent: agentproto.EngineForProfile(like), Model: like.Model, Effort: like.Effort, ServiceTier: like.ServiceTier}
		}
	}
	return s.startFlowChatOn(ctx, in.At, start)
}

// flowAgent is what a node's chat runs on: the agent the node names, which
// has to be installed here unless it is the one the run began with; else the
// agent of the chat the run was started from, with its account; else the one
// the project's chats used last; else like, the one the computer of the run
// would take, when it is installed here too; else the first one this computer
// has, Codex first.
func (s *Service) flowAgent(ctx context.Context, projectID, under string, who, like agentproto.FlowAgent) (agentproto.ExecutionProfile, error) {
	named := strings.ToLower(strings.TrimSpace(who.Agent))
	if known, ok := agentproto.ParseEngine(named); ok {
		named = known
	}
	own, found := agentproto.ExecutionProfile{}, false
	if sess, _, ok := s.store.FindSession(under); ok {
		own, found = sess.EffectiveUserSelection(), true
	}
	if named != "" && (!found || agentproto.EngineForProfile(own) != named) {
		if agents := s.InstalledAgents(ctx); named != agentproto.EngineFake && !slices.Contains(agents, named) { // a test's own agent has no program
			return agentproto.ExecutionProfile{}, fmt.Errorf("%s is not installed on %s, which has %s", named, s.thisComputerName(), strings.Join(agents, ", "))
		}
		return agentproto.NewUserSelectionProfile(named, who.Model, who.Effort, who.ServiceTier), nil
	}
	if !found {
		var last agentproto.Session
		for _, sess := range s.store.activeSessionsForAutoArchive() {
			if sess.ProjectID == projectID && sess.Lineage.Kind == agentproto.LineageKindRoot && sess.BotID == "" && sess.UpdatedAt > last.UpdatedAt {
				last = sess
			}
		}
		if last.ID != "" {
			own, found = last.EffectiveUserSelection(), true
		}
	}
	if !found || agentproto.EngineForProfile(own) == "" {
		agents := s.InstalledAgents(ctx)
		if len(agents) == 0 {
			return agentproto.ExecutionProfile{}, fmt.Errorf("no agent is installed on %s", s.thisComputerName())
		}
		own = agentAmong(agents, like)
	}
	if who.Model != "" {
		own.Model = who.Model
	}
	if who.Effort != "" {
		own.Effort = who.Effort
	}
	if who.ServiceTier != "" {
		own.ServiceTier = who.ServiceTier
	}
	return own, nil
}

// agentAmong is the agent of these for a chat that nothing else says one for.
func agentAmong(agents []string, like agentproto.FlowAgent) agentproto.ExecutionProfile {
	switch {
	case slices.Contains(agents, like.Agent):
		return agentproto.NewUserSelectionProfile(like.Agent, like.Model, like.Effort, like.ServiceTier)
	case slices.Contains(agents, agentproto.EngineCodex):
		return agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "", "", "")
	}
	return agentproto.NewUserSelectionProfile(agents[0], "", "", "")
}

// FlowFolder is the folder a run of a project starts from: the checkout the
// chat from works in, also when it lives on another computer, else the
// project's own folder.
func (s *Service) FlowFolder(projectID, from string) (agentproto.Project, string, error) {
	proj, ok := s.store.FindProject(projectID)
	if !ok {
		return agentproto.Project{}, "", fmt.Errorf("no project %s on this computer", projectID)
	}
	if proj.IsElsewhere() {
		return proj, "", fmt.Errorf("the project is on %s; a run works on the computer that has its project", s.computerName(proj.Host.Device))
	}
	dir := strings.TrimSpace(proj.RootPath)
	if sess, _, ok := s.folderUser(from); ok && sess.ProjectID == proj.ID && strings.TrimSpace(sess.WorktreePath) != "" {
		dir = strings.TrimSpace(sess.WorktreePath)
	}
	if dir == "" {
		return proj, "", errors.New("the project has no folder on this computer")
	}
	return proj, dir, nil
}

// RestoreFlowFolder brings a run's own folder back from its branch after
// Kong took the clean worktree away. A folder that is there is left alone.
func (s *Service) RestoreFlowFolder(ctx context.Context, projectID, path, branch string) error {
	if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
		return nil
	}
	proj, ok := s.store.FindProject(projectID)
	if !ok {
		return fmt.Errorf("no project %s on this computer", projectID)
	}
	_, err := s.restoreWorktree(ctx, agentproto.Session{WorktreePath: path, Branch: branch}, proj)
	return err
}

// DropFlowFolder takes the worktree of a removed run away, when no chat was
// ever put into it and nothing in it is uncommitted. Otherwise it stays for
// the worktree rules, which go by its chats. The branch stays either way.
func (s *Service) DropFlowFolder(ctx context.Context, projectID, path string) error {
	mgr := s.Worktrees()
	if mgr == nil || strings.TrimSpace(path) == "" {
		return nil
	}
	if len(s.store.ListSessionsByWorktreePath(path, true)) > 0 {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	for _, lease := range mgr.ListByProject(projectID) {
		if lease.Path == path {
			// Not forced: a folder with work that is not committed is refused.
			return mgr.Release(ctx, lease.ID, false)
		}
	}
	return nil
}

// FlowItems are the boxes of the task a run belongs to that are not ticked,
// and how many boxes it has. A run of anything else has none. The error is
// ErrPeerOffline while the computer of the task does not answer.
func (s *Service) FlowItems(ctx context.Context, f agentproto.Flow) (open []string, total int, err error) {
	ref, ok := s.flowTaskOf(f)
	if !ok {
		return nil, 0, nil
	}
	issue, err := s.readIssue(ctx, ref, 0)
	switch {
	case err != nil && s.otherDevice(ref.Device) != "" && !issueAnswered(err):
		return nil, 0, fmt.Errorf("%w: %w", ErrPeerOffline, err)
	case err != nil:
		return nil, 0, err
	}
	boxes := agentproto.TextBoxes(issue.Description)
	for _, b := range boxes {
		if !b.On {
			open = append(open, b.Text)
		}
	}
	return open, len(boxes), nil
}

// FlowRequest says whether the pull or merge request of a run's branch is as
// far as what names: its checks green, approved, or merged. pending says it
// can still get there. It asks the code host.
func (s *Service) FlowRequest(ctx context.Context, projectID, branch, what string) (ok, pending bool, text string, err error) {
	proj, found := s.store.FindProject(projectID)
	if !found || proj.IsElsewhere() {
		return false, false, "", errors.New("the run has no project on this computer")
	}
	if branch == "" {
		return false, false, agentproto.FlowWhyNoBranch.Text(), nil
	}
	repo, parsed := codehost.ParseRepo(repoAddress(ctx, proj.RootPath))
	if !parsed {
		return false, false, agentproto.FlowWhyNoCodeHost.Text(), nil
	}
	links, err := s.requestsOfBranch(ctx, repo, branch)
	if err != nil {
		return false, false, "", err
	}
	seen := make([]agentproto.ResourceSeen, 0, len(links))
	for _, l := range links {
		seen = append(seen, l.ResourceSeen)
	}
	ok, pending, text = FlowRequestStands(what, branch, seen)
	return ok, pending, text, nil
}

// FlowRequestStands judges the requests of a branch, the newest first.
func FlowRequestStands(what, branch string, requests []agentproto.ResourceSeen) (ok, pending bool, text string) {
	if len(requests) == 0 {
		return false, true, agentproto.FlowWhyNoRequest.Text(branch)
	}
	r := requests[0]
	name := strings.TrimSpace(fmt.Sprintf("#%d %s", r.Number, r.Title))
	if r.Number == 0 {
		name = r.Title
	}
	if r.State == agentproto.SeenMerged {
		return true, false, agentproto.FlowWhyMerged.Text(name)
	}
	if r.State == agentproto.SeenClosed {
		return false, false, agentproto.FlowWhyClosed.Text(name)
	}
	switch what {
	case agentproto.FlowRequestMerged:
		return false, true, agentproto.FlowWhyNotMerged.Text(name)
	case agentproto.FlowRequestApproved:
		switch r.Review {
		case agentproto.SeenApproved:
			return true, false, agentproto.FlowWhyApproved.Text(name)
		case agentproto.SeenChanges:
			return false, false, agentproto.FlowWhyChanges.Text(name)
		}
		return false, true, agentproto.FlowWhyReview.Text(name)
	case agentproto.FlowRequestChecks:
		switch r.Checks {
		case agentproto.SeenPassed:
			return true, false, agentproto.FlowWhyChecksGreen.Text(name)
		case agentproto.SeenBroken:
			return false, false, agentproto.FlowWhyChecksFailed.Text(name)
		case agentproto.SeenPending:
			return false, true, agentproto.FlowWhyChecksRun.Text(name)
		}
		// A request without checks has nothing that can fail.
		return true, false, agentproto.FlowWhyNoChecks.Text(name)
	}
	return false, false, fmt.Sprintf("Kong does not know the request state %q.", what)
}
