//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// What the task of a Workflow run hears of the run (docs/specs/workflows.md 7,
// docs/specs/tasks.md 3.2). The run is one of the things that work on the
// task: the task links it, knows how it stands, and is at the stage the run
// is at.

// flowTold is what the task of a run here knows of the run.
type flowTold struct {
	// due says that somebody is about to tell the task more, and sum is the
	// newest the run was seen as.
	due bool
	sum agentproto.FlowSummary
	// ref is the task, or none, and seen and stage are what it was told last.
	ref   agentproto.IssueRef
	seen  agentproto.ResourceSeen
	stage string
	// linked says that the task was told of the run since Kong started, and
	// made is when the run ended whose result the task has.
	linked bool
	made   int64
	// left are the tasks it counted for before, which have to hear so.
	left []agentproto.FlowTask
}

// flowChanged hears that a run here changed, with the records that changed
// it. It does not wait.
func (s *Service) flowChanged(sum agentproto.FlowSummary, records []agentproto.FlowRecord) {
	if s.issues.mod == nil {
		return
	}
	gone := sum.EndedAtMs < 0
	s.issues.mu.Lock()
	defer s.issues.mu.Unlock()
	told := s.issues.flows[sum.ID]
	ref, ok := sum.Owner.ForTask()
	var turned []agentproto.FlowTask
	for _, r := range records {
		if r.Task != nil {
			turned = append(turned, *r.Task)
		}
	}
	if told == nil {
		if !ok && !gone && len(turned) == 0 {
			return
		}
		told = &flowTold{ref: ref}
		// A run that began before Kong started is at its stage already: the
		// task is moved when the run moves on, not when Kong comes back.
		if !slices.ContainsFunc(records, func(r agentproto.FlowRecord) bool { return r.Kind == agentproto.FlowRecordStart }) {
			told.stage = sum.Stage
		}
		if s.issues.flows == nil {
			s.issues.flows = map[string]*flowTold{}
		}
		s.issues.flows[sum.ID] = told
	}
	if len(turned) > 0 {
		// The next task is told of the run anew, and is at its stage.
		told.ref, told.linked, told.made, told.seen, told.stage = ref, false, 0, agentproto.ResourceSeen{}, ""
		told.left = append(told.left, turned...)
	}
	if gone {
		// A removed run says nothing but that it is gone.
		sum.Owner, sum.Name = told.sum.Owner, told.sum.Name
	}
	told.sum = sum
	if told.due {
		return
	}
	told.due = true
	s.issues.work.run(&s.sched.schedWG, "flow/"+sum.ID, func() {
		s.issues.mu.Lock()
		told.due = false
		now, ref, left := told.sum, told.ref, told.left
		told.left = nil
		if now.EndedAtMs < 0 {
			delete(s.issues.flows, now.ID)
		}
		s.issues.mu.Unlock()
		s.leftByFlow(now, left)
		s.tellOfFlow(now, ref, told)
	})
}

// tellOfFlow tells the task of a run how the run stands. The task links the
// run from its first change on, hears where it stands whenever that changes,
// is moved to the stage the run enters, and keeps what came of the run.
func (s *Service) tellOfFlow(sum agentproto.FlowSummary, ref agentproto.IssueRef, told *flowTold) {
	run := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: s.thisComputer(), ID: sum.ID}
	seen := agentproto.FlowSeen(sum, s.nowMs())
	if sum.EndedAtMs < 0 {
		// Every task here that links the run hears that it is gone, also one
		// the run was never started for.
		refs := []agentproto.IssueRef{}
		if ref.ID != "" {
			refs = append(refs, ref)
		}
		for _, l := range s.issues.mod.LinksTo(run) {
			if ref := l.Issue.Ref(); !slices.ContainsFunc(refs, ref.Is) {
				refs = append(refs, ref)
			}
		}
		for _, ref := range refs {
			s.tellIssue(ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{Resource: &run, ResourceSeen: seen}})
		}
		return
	}
	if ref.ID == "" {
		return
	}
	if !told.linked {
		told.linked = true
		// The same change counts once: after a restart it is sent again and
		// changes nothing, so a run that the user took off the task stays off.
		change, why := "flow-"+sum.ID+"-begun", "the task was handed to it"
		if sum.TaskSeq > 0 {
			change, why = fmt.Sprintf("flow-%s-task-%d", sum.ID, sum.TaskSeq), "its chat works on the task"
		}
		s.sendIssueNews(ref.Device, agentproto.IssueNews{
			ID: ref.ID, Change: change, By: issueByKong,
			Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
				Resource: run, Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromFact, Why: why, ResourceSeen: seen,
			}}},
		})
		told.seen = seen
	}
	if !seen.SameState(told.seen) {
		told.seen = seen
		s.tellIssue(ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{Resource: &run, ResourceSeen: seen}})
	}
	if sum.Stage != "" && sum.Stage != told.stage && sum.State != agentproto.FlowOver {
		told.stage = sum.Stage
		s.stageOfFlow(ref, run, sum)
	}
	if sum.State == agentproto.FlowOver && sum.EndedHow == agentproto.FlowEnded && told.made != sum.EndedAtMs {
		told.made = sum.EndedAtMs
		s.resultOfFlow(ref, run, sum)
	}
}

// stageOfFlow tells the task of a run that the run entered a stage. Whether the
// task goes there is for the computer that keeps it (stageOfRun): only there is
// it known what the task was told before.
func (s *Service) stageOfFlow(ref agentproto.IssueRef, run agentproto.Resource, sum agentproto.FlowSummary) {
	s.sendIssueNews(ref.Device, agentproto.IssueNews{
		ID: ref.ID, Change: fmt.Sprintf("flow-%s-stage-%d", sum.ID, sum.LastSeq),
		By:      agentproto.IssueAuthor{Kind: agentproto.IssueByKong, Device: run.Device, ID: run.ID, Name: sum.Name},
		Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: &sum.Stage}}},
	})
}

// stageOfRun is the change that moves a task here to the stage a run is at, in
// the project's own spelling. There is none when the task cannot have that stage
// or has it already.
func (s *Service) stageOfRun(id, stage string) (agentproto.IssueRecord, bool) {
	is, err := s.issues.mod.Issue(id)
	if err != nil || strings.EqualFold(is.Stage, stage) {
		return agentproto.IssueRecord{}, false
	}
	stages, known := issueCall{Service: s, ctx: s.serviceRunCtx()}.stagesOf(is.Project)
	i := slices.IndexFunc(stages, func(st string) bool { return strings.EqualFold(st, stage) })
	if !known || i < 0 {
		return agentproto.IssueRecord{}, false
	}
	return agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: &stages[i]}}, true
}
