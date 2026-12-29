package agentproto

import "slices"

// What ties a run of a Workflow to the tasks it counts for and to those that
// came of it (docs/specs/workflows.md 7).

const (
	// FlowRecordTask changes the task a run counts for, and FlowRecordFiled
	// notes that something its judges found is a task of its own now.
	FlowRecordTask  = "task"
	FlowRecordFiled = "filed"
)

// PeerNoteFlowTask tells the computer of a run which task it counts for from
// now on.
const PeerNoteFlowTask = "flow_task"

// FlowTask is the task a run counts for from this record on.
type FlowTask struct {
	// Issue is that task, or none, and Was the one before it.
	Issue IssueRef `json:"issue,omitzero"`
	Was   IssueRef `json:"was,omitzero"`
	// Left is what Was keeps of the run (FlowLeft*).
	Left string `json:"left,omitempty"`
}

// What a task keeps of a run that counts for it no more.
const (
	// FlowLeftBefore has it remember the run as one that worked on it before.
	FlowLeftBefore = ""
	// FlowLeftNever says that the run did nothing for it.
	FlowLeftNever = "never"
	// FlowLeftKnown says that the user took the run off the task, or tied it to
	// it in another way, so the task is as they want it.
	FlowLeftKnown = "known"
)

// FlowFiled says which task a finding of a run became.
type FlowFiled struct {
	FlowFindingRef
	Issue IssueRef `json:"issue"`
}

// FlowFindingRef names a finding of a run: the judge that found it, and its key
// there.
type FlowFindingRef struct {
	Node string `json:"node,omitempty"`
	Key  string `json:"key"`
}

// Ref names the finding in its run.
func (f FlowFinding) Ref() FlowFindingRef { return FlowFindingRef{Node: f.Node, Key: f.Key} }

// FiledAs is the task that a finding of the run became.
func (f Flow) FiledAs(finding FlowFinding) (IssueRef, bool) {
	i := slices.IndexFunc(f.Filed, func(o FlowFiled) bool { return o.FlowFindingRef == finding.Ref() })
	if i < 0 {
		return IssueRef{}, false
	}
	return f.Filed[i].Issue, true
}

// Finding is a finding of the run as it was said last, by its name: one of a
// judge, or one that was left for the user.
func (f Flow) Finding(ref FlowFindingRef) (FlowFinding, bool) {
	for i := len(f.Visits) - 1; i >= 0; i-- {
		for _, all := range [][]FlowFinding{f.Visits[i].Findings, f.Visits[i].Given} {
			for _, o := range all {
				if o.Ref() == ref {
					return o, true
				}
			}
		}
	}
	for _, o := range f.Remarks {
		if o.Ref() == ref {
			return o, true
		}
	}
	return FlowFinding{}, false
}

// FindingCalled finds a finding of the run by its key alone.
func (f Flow) FindingCalled(key string) (FlowFindingRef, bool) {
	for i := len(f.Visits) - 1; i >= 0; i-- {
		for _, o := range slices.Concat(f.Visits[i].Findings, f.Visits[i].Given) {
			if o.Key == key {
				return o.Ref(), true
			}
		}
	}
	for _, o := range f.Remarks {
		if o.Key == key {
			return o.Ref(), true
		}
	}
	return FlowFindingRef{}, false
}

// FlowForTask has a run count for another task.
type FlowForTask struct {
	Flow string `json:"flow"`
	// Issue is the task from now on, or none.
	Issue IssueRef `json:"issue,omitzero"`
	// From leaves the run alone when it counts for another task than this one,
	// or, when it names none, for any.
	From *IssueRef `json:"from,omitempty"`
	// Left is what the task before keeps of the run (FlowLeft*).
	Left string `json:"left,omitempty"`
}

// FlowFileInput makes tasks of findings of a run.
type FlowFileInput struct {
	Flow     string           `json:"flow"`
	Findings []FlowFindingRef `json:"findings"`
	// Home is the computer that keeps the new tasks, that of the run's own
	// task when it is empty, else the one of the run.
	Home string `json:"home,omitempty"`
}

// FlowFileOutput is the run with the tasks that came of it.
type FlowFileOutput struct {
	Flow  Flow        `json:"flow"`
	Filed []FlowFiled `json:"filed"`
}
