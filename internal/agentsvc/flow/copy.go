//go:build !ios && !android

package flow

import "kong/internal/agentproto"

// applyCopy takes how the work of a visit in a folder of its own stands. Work
// that does not merge is its session's again.
func (s *State) applyCopy(c agentproto.FlowCopy) error {
	v := s.byID[c.Visit]
	if v == nil {
		return refuse("there is no visit %q", c.Visit)
	}
	v.copy = &c
	switch {
	case c.In:
		if v.active() {
			v.wait = nil
		}
	case len(c.Conflicts) > 0 && v.active():
		v.work, v.nudges, v.wait = agentproto.FlowWorkStarted, 0, nil
	}
	return nil
}
