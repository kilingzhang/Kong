//go:build !ios && !android

package workflow

import (
	"context"
	"strconv"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
)

// What a run costs (docs/specs/workflows.md 8.5): every turn that works for a
// node is counted there, in the round it was for.

// spender is the visit a session's turn counts for.
type spender struct{ flow, visit string }

// spenderOf finds it for a session with a seat in a run. The other members of
// the hive of a node have none: HiveRested counts them.
func (m *Module) spenderOf(s *agentproto.Session) (spender, bool) {
	m.mu.Lock()
	at, seated := m.seats[s.ID]
	m.mu.Unlock()
	if !seated {
		return spender{}, false
	}
	st, err := m.flows.State(at.flow)
	if err != nil {
		return spender{}, false
	}
	visit, ok := st.Spender(s.ID)
	return spender{flow: at.flow, visit: visit}, ok
}

// turnBegins notes for whom a turn works. By its end the run may have gone
// back, and the session may work for another visit.
func (m *Module) turnBegins(s *agentproto.Session) {
	if at, ok := m.spenderOf(s); ok {
		m.mu.Lock()
		m.spends[s.ID] = at
		m.mu.Unlock()
	}
}

// turnSpent counts a turn that has ended.
func (m *Module) turnSpent(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) {
	m.mu.Lock()
	at, ok := m.spends[s.ID]
	delete(m.spends, s.ID)
	m.mu.Unlock()
	if !ok {
		// Kong restarted meanwhile, or it was given the node while it worked.
		if at, ok = m.spenderOf(s); !ok {
			return
		}
	}
	m.count(ctx, at, s.ID, outcome.TurnID, outcome.Use, outcome.DurationMs)
}

// count writes down what a turn used. The turn of the lead of a node's hive
// comes here twice, as that of the node's session and as that of a member; its
// name has it counted once.
func (m *Module) count(ctx context.Context, at spender, sessionID, turnID string, use agentproto.ModelUse, workMs int64) {
	if use.Tokens <= 0 && workMs <= 0 {
		return
	}
	change := ""
	if turnID != "" {
		change = "spent/" + sessionID + "/" + turnID
	}
	spent := agentproto.FlowSpent{Visit: at.visit, Use: use, WorkMs: workMs}
	for id := at.flow; id != ""; {
		_, _, err := m.write(ctx, id, change, kong, func(st *flow.State) ([]agentproto.FlowRecord, error) {
			recs := []agentproto.FlowRecord{{Kind: agentproto.FlowRecordSpent, Spent: &spent}}
			if limit, reached := st.Reaches(spent.Use); reached {
				recs = append(recs, agentproto.FlowRecord{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{
					Why: agentproto.FlowWhySpent.Text(strconv.FormatInt(st.Use().Plus(spent.Use).Tokens, 10), strconv.FormatInt(limit, 10)),
				}})
			}
			return recs, nil
		})
		if err != nil {
			return
		}
		// A run inside a node counts at that node too.
		st, err := m.flows.State(id)
		if err != nil {
			return
		}
		id = ""
		if o := st.Start().Owner; o.Kind == agentproto.FlowOwnerNode {
			id, spent.Visit = o.ID, o.Visit
		}
	}
}
