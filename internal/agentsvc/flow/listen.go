//go:build !ios && !android

package flow

import (
	"maps"
	"slices"

	"kong/internal/agentproto"
)

// Listen is a condition of a run that waits for something to happen
// (docs/specs/workflows.md 3.4).
type Listen struct {
	Flow, Visit string
	Cond        int
	Sense       agentproto.FlowSense
	// Paused says the run stands still. What happens meanwhile counts all the
	// same; it is only not looked for.
	Paused bool
}

// Listens are the conditions of the run that wait for something to happen.
func (s *State) Listens() []Listen {
	if s.phase == agentproto.FlowOver {
		return nil
	}
	var out []Listen
	for _, v := range s.actives() {
		node, _ := s.graph.Node(v.node)
		for _, cond := range sortedKeys(v.facts) {
			c, ok := ConditionAt(node, cond)
			if !ok || !v.facts[cond].Pending || c.Kind != agentproto.FlowFactEvent {
				continue
			}
			if sense, err := c.Listens(); err == nil {
				out = append(out, Listen{Flow: s.id, Visit: v.id, Cond: cond, Sense: sense, Paused: s.phase == agentproto.FlowPaused})
			}
		}
	}
	return out
}

// Listens are the conditions of every run here that wait for something to
// happen. It is asked often, so it is kept.
func (m *Module) Listens() []Listen {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listens == nil {
		m.listens = map[string][]Listen{}
		for id, sum := range m.known {
			if sum.State == agentproto.FlowOver {
				continue
			}
			if s, err := m.load(id); err == nil {
				m.noteListens(s)
			}
		}
	}
	var out []Listen
	for _, id := range slices.Sorted(maps.Keys(m.listens)) {
		out = append(out, m.listens[id]...)
	}
	return out
}

// noteListens keeps what a run listens for now.
func (m *Module) noteListens(s *State) {
	if m.listens == nil {
		return // nobody asked yet
	}
	if all := s.Listens(); len(all) > 0 {
		m.listens[s.id] = all
	} else {
		delete(m.listens, s.id)
	}
}
