//go:build !ios && !android

package flow

import (
	"kong/internal/agentproto"
)

// cost is what the turns of a visit used, and how long they took.
type cost struct {
	use    agentproto.ModelUse
	workMs int64
}

// applySpent counts a turn for its visit, whether that was left meanwhile or
// not, and for a run that is over too: what was used was used.
func (s *State) applySpent(spent agentproto.FlowSpent) error {
	v := s.byID[spent.Visit]
	if v == nil {
		return refuse("there is no visit %q", spent.Visit)
	}
	v.use, v.workMs = v.use.Plus(spent.Use), v.workMs+max(spent.WorkMs, 0)
	s.use = s.use.Plus(spent.Use)
	return nil
}

// machineMs is how long the commands or the script of a visit took, which
// cost no tokens. A check that waits for the code host, the clock, or an
// event does no work meanwhile, and neither does a script that waits for the
// user, a session, or the clock.
func (s *State) machineMs(v *visit) int64 {
	n, ok := s.drawing.Node(v.node)
	if !ok || v.leftMs == 0 || v.skipped || v.off {
		return 0
	}
	ms := v.leftMs - v.enteredMs
	switch n.Kind {
	case agentproto.FlowNodeCheck:
		for _, h := range n.Holds {
			switch h.Kind {
			case agentproto.FlowFactRequest, agentproto.FlowFactTime, agentproto.FlowFactEvent:
				return 0
			}
		}
	case agentproto.FlowNodeScript:
		for _, step := range v.steps {
			switch step.Call {
			case agentproto.FlowCallAsk, agentproto.FlowCallAgent, agentproto.FlowCallWait:
				ms -= max(step.EndedMs-step.AtMs, 0)
			}
		}
	default:
		return 0
	}
	return max(ms, 0)
}

func (s *State) applyLimit(l agentproto.FlowLimit) error {
	switch {
	case s.phase == agentproto.FlowOver:
		return refuse("the run is over")
	case l.Tokens < 0:
		return refuse("a limit is a number of tokens, or 0 for none")
	case l.Tokens > 0 && l.Tokens <= s.use.Tokens:
		return refuse("the run has used %d tokens already", s.use.Tokens)
	}
	s.limit = l.Tokens
	return nil
}

// Use is what the run used so far.
func (s *State) Use() agentproto.ModelUse { return s.use }

// Reaches reports whether use more takes a run that goes on to the number of
// tokens at which the user wants to be asked, and which that is.
func (s *State) Reaches(use agentproto.ModelUse) (limit int64, reached bool) {
	return s.limit, s.phase == agentproto.FlowRunning && s.overLimit(use)
}

func (s *State) overLimit(more agentproto.ModelUse) bool {
	return s.limit > 0 && s.use.Tokens+more.Tokens >= s.limit
}

// Spender is the visit a session works for: the last one it was given.
func (s *State) Spender(sessionID string) (visit string, ok bool) {
	here := func(ref *agentproto.SessionRef) bool {
		return ref != nil && ref.SessionID == sessionID
	}
	for i := len(s.visits) - 1; i >= 0; i-- {
		v := s.visits[i]
		if here(v.session) {
			return v.id, true
		}
		for _, step := range v.steps {
			if here(step.Session) {
				return v.id, true
			}
		}
	}
	return "", false
}

// HiveSpender is the visit a hive works for.
func (s *State) HiveSpender(hive string) (visit string, ok bool) {
	for i := len(s.visits) - 1; i >= 0; i-- {
		if v := s.visits[i]; hive != "" && v.hive == hive {
			return v.id, true
		}
	}
	return "", false
}
