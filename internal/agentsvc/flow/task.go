//go:build !ios && !android

package flow

import (
	"cmp"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// The task a run counts for, and the tasks that came of what it found
// (docs/specs/workflows.md 7).

// CountFor has the run count for another task from now on. It returns no record
// when the run does so already, or when in leaves it out.
func (s *State) CountFor(in agentproto.FlowForTask) []agentproto.FlowRecord {
	was, _ := s.start.Owner.ForTask()
	if s.start.Owner.Kind == agentproto.FlowOwnerTask || was.ID == in.Issue.ID || in.From != nil && in.From.ID != was.ID {
		return nil
	}
	return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordTask, Task: &agentproto.FlowTask{Issue: in.Issue, Was: was, Left: in.Left}}}
}

func (s *State) applyTask(rec agentproto.FlowRecord) error {
	if s.start.Owner.Kind == agentproto.FlowOwnerTask {
		return refuse("a run that a task started stays with that task")
	}
	s.start.Owner.Task, s.taskSeq = rec.Task.Issue, rec.Seq
	return nil
}

func (s *State) applyFiled(f agentproto.FlowFiled) error {
	if f.Key == "" || f.Issue.ID == "" {
		return refuse("a finding that became a task names both")
	}
	if s.isFiled(f.FlowFindingRef) {
		return refuse("there is a task of this finding already")
	}
	s.filed = append(s.filed, f)
	return nil
}

func (s *State) isFiled(ref agentproto.FlowFindingRef) bool {
	return slices.ContainsFunc(s.filed, func(o agentproto.FlowFiled) bool { return o.FlowFindingRef == ref })
}

// Filed are the findings that are tasks of their own now, in the order they
// became some.
func (s *State) Filed() []agentproto.FlowFiled { return slices.Clone(s.filed) }

// stillHere leaves out the findings that are tasks of their own: the run does
// not settle those any more.
func (s *State) stillHere(findings []agentproto.FlowFinding) []agentproto.FlowFinding {
	if len(s.filed) == 0 {
		return findings
	}
	return slices.DeleteFunc(slices.Clone(findings), func(f agentproto.FlowFinding) bool { return s.isFiled(f.Ref()) })
}

// canGoBackTo reports whether a run can be sent back to a node of this kind.
func canGoBackTo(n agentproto.FlowNode) bool {
	switch n.Kind {
	case agentproto.FlowNodeCheck, agentproto.FlowNodeAsk, agentproto.FlowNodeWait, agentproto.FlowNodeBranch:
		return true
	}
	return hasWork(n)
}

// stages are the stages of the task the run can be sent back to, in the order
// of the work.
func (s *State) stages() []string {
	var out []string
	for _, n := range s.graph.Steps() {
		if n.Stage != "" && canGoBackTo(n) && s.last(n.ID) != nil && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, n.Stage) }) {
			out = append(out, n.Stage)
		}
	}
	return out
}

// nodeOfStage is the first node of a stage that the run has been at, where work
// is done when the stage has some.
func (s *State) nodeOfStage(stage string) (string, error) {
	first := ""
	for _, n := range s.graph.Steps() {
		if !strings.EqualFold(n.Stage, stage) || !canGoBackTo(n) || s.last(n.ID) == nil {
			continue
		}
		if hasWork(n) {
			return n.ID, nil
		}
		first = cmp.Or(first, n.ID)
	}
	if first == "" {
		return "", refuse("the run has not been at the stage %q", stage)
	}
	return first, nil
}

// CountFor has a run count for another task.
func (m *Module) CountFor(in agentproto.FlowForTask) (agentproto.Flow, []agentproto.FlowRecord, error) {
	return m.Do(in.Flow, "", agentproto.IssueAuthor{Kind: agentproto.IssueByKong}, func(st *State) ([]agentproto.FlowRecord, error) {
		return st.CountFor(in), nil
	})
}

// leaveRemarks keeps what a judge leaves for the user. It has looked at its
// earlier remarks again, so those it does not repeat are gone, but for the ones
// that are tasks of their own.
func (s *State) leaveRemarks(node string, found []agentproto.FlowFinding) {
	s.remarks = slices.DeleteFunc(s.remarks, func(f agentproto.FlowFinding) bool {
		return f.Node == node && !slices.ContainsFunc(s.filed, func(o agentproto.FlowFiled) bool { return o.FlowFindingRef == f.Ref() })
	})
	for _, f := range found {
		f.Node = node
		if f.Remark && !slices.ContainsFunc(s.remarks, func(o agentproto.FlowFinding) bool { return o.Ref() == f.Ref() }) {
			s.remarks = append(s.remarks, f)
		}
	}
}
