//go:build !ios && !android

package flow

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// The items of a plan (docs/specs/workflows.md 5.1). The node that plans lists
// them for the user, and the nodes after it say which are done. A run for a
// task has the boxes of that task instead, which the user sees and ticks too.

// PlanItems are the items of the plan as it stands now.
func (s *State) PlanItems() []agentproto.FlowItem {
	if v := s.planned(); v != nil {
		return slices.Clone(v.shown.Items)
	}
	return nil
}

// planned is the visit that made the plan which counts.
func (s *State) planned() *visit {
	plan := s.graph.Plan()
	if plan == "" {
		return nil
	}
	if v := s.last(plan); v != nil && v.shown != nil {
		return v
	}
	return nil
}

// ItemsLeft are the items of the plan that no node said to be done since, with
// how many there are. also is what a node is about to say. A hive keeps a list
// of its own and finishes when that is done, so nothing is left after one.
func (s *State) ItemsLeft(also []agentproto.FlowItem) (left []string, total int) {
	plan := s.planned()
	if plan == nil || len(plan.shown.Items) == 0 {
		return nil, 0
	}
	items := plan.shown.Items
	done := make([]bool, len(items))
	mark := func(said []agentproto.FlowItem) {
		for i, item := range items {
			at := slices.IndexFunc(said, func(x agentproto.FlowItem) bool { return sameItem(x.Text, item.Text) })
			if at < 0 && len(said) == len(items) {
				at = i // in the order of the plan, in other words
			}
			if at >= 0 {
				done[i] = said[at].Done
			}
		}
	}
	for _, v := range s.visits {
		if v.enterSeq <= plan.enterSeq || v.off || v.work != agentproto.FlowWorkDone {
			continue
		}
		if v.hive != "" && v.shown == nil {
			return nil, 0
		}
		if v.shown != nil {
			mark(v.shown.Items)
		}
	}
	mark(also)
	for i, item := range items {
		if !done[i] {
			left = append(left, item.Text)
		}
	}
	return left, len(items)
}

func sameItem(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}
