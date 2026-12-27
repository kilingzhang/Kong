//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
)

// Agents call a computer by its name, and a drawing keeps its ID, which stays
// when the computer is renamed. The flow tool puts the one for the other on the
// way in and out (docs/specs/workflows.md 9).

// eachAgent calls do for every agent that a node names.
func eachAgent(n *agentproto.FlowNode, do func(*agentproto.FlowAgent) error) error {
	if n == nil {
		return nil
	}
	if w := n.Who; w != nil {
		if err := do(&w.FlowAgent); err != nil {
			return err
		}
		for _, list := range [][]agentproto.FlowAgent{w.Others, w.Hive} {
			for i := range list {
				if err := do(&list[i]); err != nil {
					return err
				}
			}
		}
	}
	if n.Body != nil {
		for i := range n.Body.Nodes {
			if err := eachAgent(&n.Body.Nodes[i], do); err != nil {
				return err
			}
		}
	}
	return nil
}

// computersByID has what a call says name computers by their IDs.
func (c flowCall) computersByID() error {
	id := func(who *agentproto.FlowAgent) error {
		if who.Computer == "" {
			return nil
		}
		at, err := c.FlowLink().Find(who.Computer)
		if err == nil && at == "" {
			at = c.thisComputer()
		}
		if err == nil {
			who.Computer = at
		}
		return err
	}
	if c.in.Who != nil {
		if err := id(c.in.Who); err != nil {
			return err
		}
	}
	for _, op := range c.in.Ops {
		if err := eachAgent(op.Node, id); err != nil {
			return err
		}
	}
	if c.in.Drawing != nil {
		for i := range c.in.Drawing.Nodes {
			if err := eachAgent(&c.in.Drawing.Nodes[i], id); err != nil {
				return err
			}
		}
	}
	return nil
}

// computersByName has a drawing that an agent is to read name computers as the
// user does.
func (c flowCall) computersByName(d agentproto.FlowDrawing) {
	for i := range d.Nodes {
		_ = eachAgent(&d.Nodes[i], func(who *agentproto.FlowAgent) error {
			if who.Computer != "" {
				who.Computer = c.computerName(who.Computer)
			}
			return nil
		})
	}
}
