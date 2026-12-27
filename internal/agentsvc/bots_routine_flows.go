//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// A routine can have a Workflow run in place of a helper (docs/specs/workflows.md
// 7). Its instruction is what the run is to reach, the run belongs to the bot,
// and the next one begins when that one is over.

// botRoutineFlowArg is what the routine tool takes about it. What is left out
// stays as it is.
type botRoutineFlowArg struct {
	// Workflow is its name or ID, or "none" for a helper again.
	Workflow *string `json:"workflow"`
	// Project is where the runs work, by name, or "none" for the bot's folder.
	Project *string `json:"project"`
}

func saysNone(text *string) bool {
	return text != nil && strings.EqualFold(strings.TrimSpace(*text), "none")
}

// routineFlowSet is the Workflow a bot sets for a routine that has has. It is
// nil when the call says nothing of one.
func (s *Service) routineFlowSet(ctx context.Context, arg botRoutineFlowArg, has *agentproto.BotRoutineFlow) (*agentproto.BotRoutineFlow, error) {
	switch {
	case arg.Workflow == nil && arg.Project == nil:
		return nil, nil
	case saysNone(arg.Workflow):
		return &agentproto.BotRoutineFlow{}, nil
	case s.Flows() == nil:
		return nil, &agentproto.BotInvalidError{Field: "workflow", Reason: errNoFlowsHere.Error()}
	}
	out := has.Clone()
	if arg.Workflow != nil && strings.TrimSpace(*arg.Workflow) != "" {
		tpl, err := flowCall{Service: s}.template(*arg.Workflow)
		if err != nil {
			return nil, &agentproto.BotInvalidError{Field: "workflow", Reason: "there is none called " + *arg.Workflow + ". work with action list shows them"}
		}
		if out == nil {
			out = &agentproto.BotRoutineFlow{}
		}
		if out.Template != tpl.ID {
			out.Template, out.Allowed = tpl.ID, nil
		}
	}
	if out == nil {
		if saysNone(arg.Project) || strings.TrimSpace(*arg.Project) == "" {
			return nil, nil
		}
		return nil, &agentproto.BotInvalidError{Field: "project", Reason: "it goes with workflow. For a helper, name the project in the instruction"}
	}
	switch {
	case arg.Project == nil:
	case saysNone(arg.Project):
		out.ProjectID = ""
	default:
		id, host, err := s.projectNamed(ctx, *arg.Project)
		if err == nil && host != "" {
			err = fmt.Errorf("it is on %s, and the Workflow of a routine runs on your own computer, %s. A Workflow you start with work can run there", s.computerName(host), s.thisComputerName())
		}
		if err != nil {
			return nil, &agentproto.BotInvalidError{Field: "project", Reason: err.Error()}
		}
		out.ProjectID = id
	}
	return out, nil
}

// pickedRoutineFlow completes the Workflow that a save sets. What a routine
// has already is kept as it is when it cannot be looked up any more: its runs
// say why they do not start.
func (s *Service) pickedRoutineFlow(want, has *agentproto.BotRoutineFlow) (*agentproto.BotRoutineFlow, error) {
	want = want.Clone()
	want.Template, want.ProjectID = strings.TrimSpace(want.Template), strings.TrimSpace(want.ProjectID)
	if want.Template == "" {
		return nil, nil
	}
	if has != nil && has.Template == want.Template && has.ProjectID == want.ProjectID {
		want.Name, want.Project = has.Name, has.Project
		if s.Flows() == nil {
			return want, nil
		}
	} else if s.Flows() == nil {
		return nil, &agentproto.BotInvalidError{Field: "workflow", Reason: errNoFlowsHere.Error()}
	}
	tpl, err := s.scheduleFlowHere(want.Template, want.ProjectID)
	if err != nil {
		if want.Name != "" {
			return want, nil
		}
		return nil, &agentproto.BotInvalidError{Field: "workflow", Reason: err.Error()}
	}
	want.Name = tpl.Name
	if want.ProjectID == "" {
		want.Project = ""
	} else if proj, ok := s.store.FindProject(want.ProjectID); ok && !proj.IsElsewhere() {
		want.Project = proj.Name
	} else if want.Project == "" {
		return nil, &agentproto.BotInvalidError{Field: "project", Reason: "there is no such project on this computer"}
	}
	want.Allowed = slices.DeleteFunc(want.Allowed, func(id string) bool {
		n, ok := tpl.Drawing.Node(id)
		return !ok || !n.Reaches
	})
	return want, nil
}

// botFlowWanted is what a run of a routine is to reach: its instruction, with
// what happened when something other than the clock started it.
func botFlowWanted(r agentproto.BotRoutine, causes []botRunCause) string {
	causes = slices.DeleteFunc(slices.Clone(causes), func(c botRunCause) bool { return c.text == "" })
	if len(causes) == 0 {
		return r.Instruction
	}
	var sb strings.Builder
	sb.WriteString(r.Instruction + "\n\nWhat started this run:\n")
	writeBotRunCauses(&sb, causes)
	return strings.TrimSpace(sb.String())
}

// botFlowRunChange names the start of the Workflow of a routine's run: asked
// for again, it is the run it made.
func botFlowRunChange(runID string) string { return "routine-" + runID }

// startRoutineFlow starts the Workflow of a routine's run. One that cannot
// start fails the run, and the user hears of it.
func (s *Service) startRoutineFlow(r agentproto.BotRoutine, runID, wanted string) {
	ctx := s.bots.ctx
	b, ok := s.Bot(r.BotID)
	if !ok {
		return
	}
	engine := s.FlowEngine()
	err := errNoFlowsHere
	var f agentproto.Flow
	if engine != nil && s.Flows() != nil {
		if _, err = s.scheduleFlowHere(r.Flow.Template, r.Flow.ProjectID); err == nil {
			begin := s.botFlowBegin(ctx, b, agentproto.FlowBegin{
				Change: botFlowRunChange(runID), Template: r.Flow.Template, Name: r.Name, Wanted: wanted,
				ProjectID: r.Flow.ProjectID, Allowed: slices.Clone(r.Flow.Allowed),
			}, true, r.ID)
			by := agentproto.IssueAuthor{Kind: agentproto.IssueByBot, Device: s.thisComputer(), ID: b.ID, Name: b.Name}
			f, err = engine.Begin(ctx, by, nil, begin)
		}
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return // Kong stops; the run is looked at when it is back
		}
		s.finishBotRuns([]string{runID}, agentproto.BotRunFailed, firstLine(err.Error()), "")
		s.queueBotPost(b, botPost{BotID: b.ID, Title: r.Name, Status: "failed", Text: locFailedHelper(b, r.Name, err), RoutineID: r.ID})
		return
	}
	s.tendRoutineFlow(runID, f.ID)
	s.notifyBotsChanged()
}

// tendRoutineFlow keeps the Workflow run that a routine's run started with it,
// and ends the routine's run when that one is over. It reports false when there
// is no such run.
func (s *Service) tendRoutineFlow(runID, flowID string) bool {
	mod := s.Flows()
	if mod == nil {
		return false
	}
	f, found, err := mod.Begun(botFlowRunChange(runID))
	if err != nil {
		return true // looked at again
	}
	if !found {
		return false
	}
	if flowID != f.ID || s.routineRunFlow(runID) == "" {
		s.noteRoutineFlow(runID, f.ID)
	}
	if f.State != agentproto.FlowOver {
		return true
	}
	status, errText := agentproto.BotRunSucceeded, ""
	if f.EndedHow != agentproto.FlowEnded {
		status, errText = agentproto.BotRunFailed, agentproto.BotRunErrStopped
	}
	s.finishBotRuns([]string{runID}, status, errText, "")
	return true
}

func (s *Service) routineRunFlow(runID string) string {
	id := ""
	s.withRoutineRun(runID, func(_ *botRoutineRecord, run *agentproto.BotRoutineRun) { id = run.FlowID })
	return id
}

func (s *Service) noteRoutineFlow(runID, flowID string) {
	s.withRoutineRun(runID, func(r *botRoutineRecord, run *agentproto.BotRoutineRun) {
		run.FlowID = flowID
		s.saveBotRoutineLocked(r)
	})
}

// withRoutineRun has do look at a run of a routine.
func (s *Service) withRoutineRun(runID string, do func(*botRoutineRecord, *agentproto.BotRoutineRun)) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.routines {
		for i := range r.Runs {
			if r.Runs[i].ID == runID {
				do(r, &r.Runs[i])
				return
			}
		}
	}
}

// flowRoutineOf is the routine whose Workflow a session does a node of, "" for
// any other session.
func (s *Service) flowRoutineOf(sess agentproto.Session) string {
	mod := s.Flows()
	if sess.Lineage.Kind != agentproto.LineageKindFlowNode || sess.Schedulers.Flow == nil || mod == nil {
		return ""
	}
	f, err := mod.Flow(sess.Schedulers.Flow.Flow)
	if err != nil {
		return ""
	}
	return s.flowOwnerOf(f).Routine
}

// botFlowMoved hears that a run changed, and ends the run of the routine that
// began it once it is over. It does not wait.
func (s *Service) botFlowMoved(sum agentproto.FlowSummary) {
	if sum.Owner.Kind != agentproto.FlowOwnerBot || sum.Owner.Routine == "" || sum.State != agentproto.FlowOver || s.bots == nil {
		return
	}
	s.issues.work.run(&s.sched.schedWG, "flow-routine/"+sum.ID, func() {
		runID := ""
		s.bots.mu.Lock()
		if r := s.bots.routines[sum.Owner.Routine]; r != nil {
			if run := r.running(); run != nil && run.FlowID == sum.ID {
				runID = run.ID
			}
		}
		s.bots.mu.Unlock()
		if runID != "" {
			s.tendRoutineFlow(runID, sum.ID)
		}
	})
}
