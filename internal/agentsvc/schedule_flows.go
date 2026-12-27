//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// A schedule can start a Workflow in place of a chat (docs/specs/workflows.md
// 7). The schedule keeps which one, its prompt is what a run is to reach, and
// each run is kept by the computer that has the project, where its chats work.

// pickedScheduleFlow completes the Workflow that a save sets. What a schedule
// has already is kept as it is when it cannot be looked up any more: its runs
// say why they do not start.
func (s *Service) pickedScheduleFlow(want, has *agentproto.ScheduledFlow, projectID, projectHost string) (*agentproto.ScheduledFlow, error) {
	if want == nil || strings.TrimSpace(want.Template) == "" {
		return want, nil
	}
	want = want.Clone()
	want.Template = strings.TrimSpace(want.Template)
	if projectHost != "" {
		return want, nil // the computer of the project knows its Workflows
	}
	if s.sched.flows.mod == nil {
		return nil, errNoFlowsHere
	}
	tpl, err := s.scheduleFlowHere(want.Template, projectID)
	if err != nil {
		if has != nil && has.Template == want.Template {
			want.Name = has.Name
			return want, nil
		}
		return nil, err
	}
	want.Name = tpl.Name
	want.Allowed = slices.DeleteFunc(want.Allowed, func(id string) bool {
		n, ok := tpl.Drawing.Node(id)
		return !ok || !n.Reaches
	})
	return want, nil
}

// flowBusy is why a schedule did not start its Workflow.
const flowBusy = "The last run is not over yet, so this did not run."

var errNoFlowsHere = errors.New("Workflows are not running on this computer")

// scheduleFlowHere is the Workflow that a run in a project here would run: the
// project's own version where there is one.
func (s *Service) scheduleFlowHere(id, projectID string) (agentproto.FlowTemplate, error) {
	tpl, err := s.sched.flows.mod.ForProject(id, &agentproto.IssueProject{ID: projectID})
	if err == nil && tpl.DeletedAtMs != 0 {
		err = fmt.Errorf("the Workflow %q was deleted", tpl.Name)
	}
	return tpl, err
}

// nextScheduleFlow is the setting of a schedule after a save: want, unless that
// leaves it as it is.
func nextScheduleFlow(want, has *agentproto.ScheduledFlow) *agentproto.ScheduledFlow {
	switch {
	case want == nil:
		return has.Clone()
	case want.Template == "":
		return nil
	}
	return want.Clone()
}

// startScheduledFlow starts the Workflow of a schedule's run on this computer.
// A run that was asked for before is the one it started then.
func (s *Service) startScheduledFlow(ctx context.Context, run agentproto.ScheduledRun) (out agentproto.ScheduledRunStarted, err error) {
	task, mod, engine := run.Task, s.Flows(), s.FlowEngine()
	if mod == nil || engine == nil {
		return out, errNoFlowsHere
	}
	home := cmp.Or(run.Host, s.thisComputer())
	change := "schedule-" + cmp.Or(run.ID, newID("srun"))
	if f, begun, err := mod.Begun(change); err != nil || begun {
		out.FlowID = f.ID
		return out, err
	}
	if _, err := s.scheduleFlowHere(task.Flow.Template, task.ProjectID); err != nil {
		return out, err
	}
	begin := agentproto.FlowBegin{
		Change: change, Template: task.Flow.Template, Wanted: run.Prompt, Allowed: task.Flow.Allowed,
		Owner:     agentproto.FlowOwner{Kind: agentproto.FlowOwnerSchedule, Device: home, ID: task.ID, Title: task.Title},
		ProjectID: task.ProjectID, Mode: task.RuntimeMode,
		Who: agentproto.FlowAgent{Agent: task.Engine, Model: task.Model, Effort: task.ReasoningEffort, ServiceTier: task.ServiceTier},
	}
	if task.Flow.OneAtATime {
		out.FlowID, out.Busy = unfinishedFlow(mod.OfOwner(begin.Owner.Kind, home, task.ID))
	}
	if i := task.Issue; i != nil && i.Ref != nil && !out.Busy {
		// The run is handed the schedule's task, which has one run at a time.
		begin.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: i.Ref.Device, ID: i.Ref.ID, Title: i.Ref.Title}
		out.FlowID, out.Busy = unfinishedFlow(mod.OfOwner(begin.Owner.Kind, i.Ref.Device, i.Ref.ID))
	}
	if out.Busy {
		return out, nil
	}
	switch w := agentproto.NormalizeScheduledTaskWorkspaceStrategy(task.WorkspaceStrategy); w.Type {
	case agentproto.ScheduledWorkspaceWorktree:
		begin.Base = &agentproto.FlowBase{Ref: strings.TrimSpace(w.BaseRef), FromOrigin: w.StartFromOrigin}
		if !s.isNonGitOrSystemProject(task.ProjectID) {
			begin.Folder = agentproto.FlowFolderOwn
		}
	case agentproto.ScheduledWorkspaceExistingWorktree:
		begin.Folder, begin.Checkout = agentproto.FlowFolderProject, strings.TrimSpace(w.WorktreePath)
	default:
		begin.Folder = agentproto.FlowFolderProject
	}
	by := agentproto.IssueAuthor{Kind: agentproto.IssueByKong, Device: home, ID: task.ID, Name: task.Title}
	f, err := engine.Begin(ctx, by, nil, begin)
	out.FlowID = f.ID
	return out, err
}

// unfinishedFlow is the first of some runs that is not over.
func unfinishedFlow(runs []agentproto.FlowSummary) (id string, ok bool) {
	i := slices.IndexFunc(runs, func(f agentproto.FlowSummary) bool { return f.State != agentproto.FlowOver })
	if i < 0 {
		return "", false
	}
	return runs[i].ID, true
}

// scheduleFlowArg is what schedule_save takes as workflow. What is left out
// stays as it is.
type scheduleFlowArg struct {
	// Workflow is its ID or its name, or "none".
	Workflow   string    `json:"workflow"`
	OneAtATime *bool     `json:"one_at_a_time"`
	Yes        *[]string `json:"yes"`
}

// none reports whether the schedule is to start no Workflow any more.
func (a *scheduleFlowArg) none() bool {
	return a != nil && strings.EqualFold(strings.TrimSpace(a.Workflow), "none")
}

// scheduleFlowWords checks that the user asked for the Workflow an agent sets
// for a schedule, as they do for one that starts now. The words are looked up on the
// computer of the chat.
func (s *Service) scheduleFlowWords(ctx context.Context, caller *agentproto.Session, in scheduleTaskMCPInput) error {
	if in.Workflow == nil || in.Workflow.none() || caller == nil || callFromElsewhere(ctx) != nil {
		return nil
	}
	c := flowCall{Service: s, ctx: ctx, engine: s.FlowEngine(), caller: caller, in: flowToolInput{Said: in.Said}}
	switch {
	case c.engine != nil && c.inNode():
		return fmt.Errorf("%w: this chat does a node of a run, and nodes start no runs of their own", ErrCapabilityDenied)
	case !caller.MayWorkOnIssue() && !caller.IsBotChat():
		return fmt.Errorf("%w: the chat this one belongs to works with Workflows", ErrCapabilityDenied)
	case strings.TrimSpace(in.Workflow.Workflow) == "" && in.Workflow.Yes == nil:
		return nil
	}
	_, err := c.quote("set a schedule to a Workflow, or say yes to a node for its runs")
	return err
}

// scheduleFlowSet is the Workflow an agent sets for a schedule that has has.
// It is nil when the call leaves it as it is.
func (s *Service) scheduleFlowSet(arg *scheduleFlowArg, has *agentproto.ScheduledFlow, projectID, projectHost string) (*agentproto.ScheduledFlow, error) {
	switch {
	case arg == nil:
		return nil, nil
	case arg.none():
		return &agentproto.ScheduledFlow{}, nil
	case s.sched.flows.mod == nil:
		return nil, errNoFlowsHere
	}
	out := has.Clone()
	if name := strings.TrimSpace(arg.Workflow); name != "" {
		tpl, err := flowCall{Service: s}.template(name)
		if err != nil {
			return nil, err
		}
		if projectHost != "" && !tpl.BuiltIn {
			return nil, fmt.Errorf("%q is a Workflow of this computer, and a run works on the one of its project, %s. Have that one keep the schedule, with keep_on, and name a Workflow it has", tpl.Name, s.computerName(projectHost))
		}
		if out == nil || out.Template != tpl.ID {
			out = &agentproto.ScheduledFlow{Template: tpl.ID, OneAtATime: out != nil && out.OneAtATime}
		}
		out.Name = tpl.Name
	}
	if out == nil {
		return nil, errors.New("say which Workflow, by its id or its name. Action find of the flow tool lists them")
	}
	if arg.OneAtATime != nil {
		out.OneAtATime = *arg.OneAtATime
	}
	if arg.Yes != nil {
		tpl, err := s.scheduleFlowHere(out.Template, projectID)
		for _, id := range *arg.Yes {
			if n, ok := tpl.Drawing.Node(id); err == nil && (!ok || !n.Reaches) {
				return nil, fmt.Errorf("%q has no node %q that reaches others. Action read of the flow tool lists its nodes", tpl.Name, id)
			}
		}
		out.Allowed = slices.Clone(*arg.Yes)
	}
	return out, nil
}

// checkScheduleFlowCall refuses what a call says of a chat for a schedule
// that starts a Workflow.
func checkScheduleFlowCall(in scheduleTaskMCPInput) error {
	if run := strings.TrimSpace(in.RunIn); run != "" && !strings.EqualFold(run, scheduleChatNone) || in.FreshSession != nil && *in.FreshSession {
		return errors.New("a Workflow starts chats of its own for its nodes, so it goes on in none. Leave out run_in and fresh_session")
	}
	if in.DeviceRequirements != nil || in.ServerID != nil && strings.TrimSpace(*in.ServerID) != "" {
		return errors.New("a run of a Workflow works on the computer of its project. Leave out server_id and device_requirements")
	}
	return nil
}

// scheduleFlowShown is the Workflow of a schedule, as an agent reads it.
type scheduleFlowShown struct {
	Workflow   string   `json:"workflow"`
	Name       string   `json:"name,omitempty"`
	OneAtATime bool     `json:"one_at_a_time"`
	Yes        []string `json:"yes,omitempty"`
}

func shownScheduleFlow(f *agentproto.ScheduledFlow) *scheduleFlowShown {
	if f == nil {
		return nil
	}
	return &scheduleFlowShown{Workflow: f.Template, Name: f.Name, OneAtATime: f.OneAtATime, Yes: f.Allowed}
}
