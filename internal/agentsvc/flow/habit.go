//go:build !ios && !android

package flow

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Learning (docs/specs/workflows.md 4.4): a change that three runs of one
// Workflow made in the same way is offered to the Workflow once. It is
// counted from the runs as they stand, and no model looks for it. A no is
// remembered, and nothing changes a Workflow but the user's yes.

const (
	// habitRuns is how many runs make a change one that is offered.
	habitRuns = 3
	// habitLook is how many of a Workflow's newest runs are looked at.
	habitLook = 10
)

// habitKey names a difference so that the same change in another run has
// the same name: a node of that kind and name was added, that node was left
// out or switched on, or it says exactly this now.
func habitKey(now agentproto.FlowDrawing, f agentproto.FlowFit) string {
	switch f.How {
	case agentproto.FlowFitAdded:
		return "added:" + f.Kind + ":" + strings.ToLower(strings.Join(strings.Fields(f.Name), " "))
	case agentproto.FlowFitOut:
		return "out:" + f.Node
	case agentproto.FlowFitOn:
		return "on:" + f.Node
	}
	sum := sha256.Sum256([]byte(fitSign(now, f)))
	return f.How + ":" + f.Node + ":" + hex.EncodeToString(sum[:8])
}

// goal is the Workflow that takes what a run changed.
type goal struct {
	// tpl is that Workflow. While there is false it is the one of Kong the
	// run began as, of which the run's project has no version yet.
	tpl   agentproto.FlowTemplate
	there bool
	// project is set where the changes of a run of one of Kong's Workflows
	// go to its project's own version; runs of other projects do not count
	// with it. in is that project as the run names it.
	project string
	in      *agentproto.IssueProject
}

// goalOf finds the Workflow that takes what a run changed: the one it began
// as when that is the user's own, and for one that comes with Kong the own
// version of the run's project, which is made when it first takes a change
// unless there is one for every project.
// m.mu is held.
func (m *Module) goalOf(s *State) (goal, error) {
	id := s.start.Template
	if s.start.TemplateHome != "" {
		return goal{}, refuse("the Workflow this run began as is on another computer; keep the run as a Workflow of your own here instead")
	}
	if tpl, ok := m.templates[id]; ok && tpl.DeletedAtMs == 0 {
		return goal{tpl: tpl, there: true}, nil
	}
	i := slices.IndexFunc(BuiltIn(), func(b agentproto.FlowTemplate) bool { return b.ID == id })
	if i < 0 {
		return goal{}, refuse("the Workflow this run began as is not there any more")
	}
	p := m.here(s.start.Project)
	if p == nil {
		return goal{}, refuse("this run began as a Workflow that comes with Kong, and it has no project that could have its own version; keep the run as a Workflow of your own instead")
	}
	if own, ok := m.versionFor(id, p); ok {
		return goal{tpl: own, there: true, project: p.ID, in: p}, nil
	}
	if all, ok := m.versionFor(id, nil); ok {
		return goal{tpl: all, there: true}, nil
	}
	return goal{tpl: BuiltIn()[i], project: p.ID, in: p}, nil
}

func declinedKey(template, project, habit string) string {
	return template + "\n" + project + "\n" + habit
}

// alike are the runs that count together with one: the newest of the same
// Workflow, and for one of Kong's of the same project. m.mu is held.
func (m *Module) alike(s *State, g goal) []string {
	var sums []agentproto.FlowSummary
	for _, sum := range m.known {
		if sum.ID == s.id || sum.Template != s.start.Template {
			continue
		}
		if p := m.here(sum.Project); g.project != "" && (p == nil || p.ID != g.project) {
			continue
		}
		sums = append(sums, sum)
	}
	slices.SortFunc(sums, func(a, b agentproto.FlowSummary) int {
		return cmp.Or(cmp.Compare(b.StartedAtMs, a.StartedAtMs), strings.Compare(a.ID, b.ID))
	})
	if len(sums) > habitLook-1 {
		sums = sums[:habitLook-1]
	}
	ids := make([]string, len(sums))
	for i, sum := range sums {
		ids[i] = sum.ID
	}
	return ids
}

// often says of each difference of a run how many runs of its Workflow made
// the same change, where that is enough to offer it to the Workflow, the
// Workflow has it not, and the user did not say no to it. m.mu is held.
func (m *Module) often(s *State, g goal, fits []agentproto.FlowFit) {
	open := map[string][]int{}
	for i, f := range fits {
		if key := habitKey(s.drawing, f); !f.Kept && !m.declined[declinedKey(s.start.Template, g.project, key)] {
			open[key] = append(open[key], i)
		}
	}
	if len(open) == 0 {
		return
	}
	count := map[string]int{}
	for _, id := range m.alike(s, g) {
		o, err := m.load(id)
		if err != nil {
			continue
		}
		// A run counts once, however often it made the change.
		seen := map[string]bool{}
		for _, f := range o.fits {
			key := habitKey(o.drawing, f)
			if _, ok := open[key]; ok && !seen[key] {
				seen[key] = true
				count[key]++
			}
		}
	}
	for key, at := range open {
		if n := count[key] + 1; n >= habitRuns {
			for _, i := range at {
				fits[i].Runs = n
			}
		}
	}
}

// Decline remembers that the user does not want what a run did to a node in
// the Workflow: it is not offered again, for this Workflow and this change.
// The change can still be taken by hand.
func (m *Module) Decline(flowID, node string) (agentproto.Flow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load(flowID)
	if err != nil {
		return agentproto.Flow{}, err
	}
	g, err := m.goalOf(s)
	if err != nil {
		return agentproto.Flow{}, err
	}
	i := slices.IndexFunc(s.fits, func(f agentproto.FlowFit) bool { return f.Node == node })
	if i < 0 {
		return agentproto.Flow{}, refuse("the run did not change a node %q", node)
	}
	key := habitKey(s.drawing, s.fits[i])
	row := kongdb.FlowDeclinedRow{TemplateID: s.start.Template, ProjectID: g.project, Habit: key, AtMs: m.now().UnixMilli()}
	if err := m.db.DeclineFlowHabit(row); err != nil {
		return agentproto.Flow{}, fmt.Errorf("remember the no: %w", err)
	}
	m.declined[declinedKey(row.TemplateID, row.ProjectID, row.Habit)] = true
	// Other runs that showed the offer show it no longer.
	if m.onTemplates != nil {
		m.onTemplates()
	}
	return m.show(s), nil
}
