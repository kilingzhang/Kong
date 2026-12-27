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
	// ref is the task, and seen and stage are what it was told last.
	ref   agentproto.IssueRef
	seen  agentproto.ResourceSeen
	stage string
	// linked says that the task was told of the run since Kong started.
	linked bool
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
	if told == nil {
		if sum.Owner.Kind != agentproto.FlowOwnerTask && !gone {
			return
		}
		told = &flowTold{}
		if sum.Owner.Kind == agentproto.FlowOwnerTask {
			told.ref = agentproto.IssueRef{Device: sum.Owner.Device, ID: sum.Owner.ID}
		}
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
		now := told.sum
		if now.EndedAtMs < 0 {
			delete(s.issues.flows, now.ID)
		}
		s.issues.mu.Unlock()
		s.tellOfFlow(now, told)
	})
}

// tellOfFlow tells the task of a run how the run stands. The task links the
// run from its first change on, hears where it stands whenever that changes,
// and is moved to the stage the run enters.
func (s *Service) tellOfFlow(sum agentproto.FlowSummary, told *flowTold) {
	run := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: s.thisComputer(), ID: sum.ID}
	seen := agentproto.FlowSeen(sum, s.nowMs())
	if sum.EndedAtMs < 0 {
		// Every task here that links the run hears that it is gone, also one
		// the run was never started for.
		refs := []agentproto.IssueRef{}
		if told.ref.ID != "" {
			refs = append(refs, told.ref)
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
	ref := told.ref
	if !told.linked {
		told.linked = true
		// The same change counts once: after a restart it is sent again and
		// changes nothing, so a run that the user took off the task stays off.
		s.sendIssueNews(ref.Device, agentproto.IssueNews{
			ID: ref.ID, Change: "flow-" + sum.ID + "-begun", By: issueByKong,
			Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
				Resource: run, Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromFact, Why: "the task was handed to it", ResourceSeen: seen,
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
}

// stageOfFlow moves the task of a run to the stage the run entered, when the
// task still has the run working on it and can have that stage.
func (s *Service) stageOfFlow(ref agentproto.IssueRef, run agentproto.Resource, sum agentproto.FlowSummary) {
	ctx := s.serviceRunCtx()
	is, err := s.readIssue(ctx, ref, 0)
	if err != nil || strings.EqualFold(is.Stage, sum.Stage) {
		return
	}
	if !slices.ContainsFunc(is.Links, func(l agentproto.ResourceLink) bool {
		return l.Relation == agentproto.RelationWorksOn && l.Key() == run.Key()
	}) {
		return
	}
	stages, known := issueCall{Service: s, ctx: ctx}.stagesOf(is.Project)
	i := slices.IndexFunc(stages, func(st string) bool { return strings.EqualFold(st, sum.Stage) })
	if !known || i < 0 {
		return
	}
	s.sendIssueNews(ref.Device, agentproto.IssueNews{
		ID: ref.ID, Change: fmt.Sprintf("flow-%s-stage-%d", sum.ID, sum.LastSeq),
		By:      agentproto.IssueAuthor{Kind: agentproto.IssueByKong, Device: run.Device, ID: run.ID, Name: sum.Name},
		Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: &stages[i]}}},
	})
}
