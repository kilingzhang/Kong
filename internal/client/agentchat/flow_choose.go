package agentchat

import (
	"errors"
	"slices"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// What the user writes stands for a choice (docs/specs/workflows.md 4.7, 7.2),
// and a model says which one. It is the model that a computer has set up for
// work outside a chat, and not every computer has one.

// ErrFlowNoModel says that no computer that can be asked has such a model.
var ErrFlowNoModel = errors.New("no computer in reach has an AI provider for this")

const flowChooseTimeout = kongproto.ModelReplyBudget + 15*time.Second

// CanChoose reports whether one of the computers has a model that says which
// choice words mean.
func (c *FlowsController) CanChoose(serverIDs []string) bool {
	return c != nil && len(c.choosers(serverIDs)) > 0
}

func (c *FlowsController) choosers(serverIDs []string) []string {
	var out []string
	for _, id := range serverIDs {
		sid := c.host.NormalizeServerID(id)
		if slices.Contains(out, sid) || !c.server(sid).chooses || !c.host.HasControlBackendFor(sid) {
			continue
		}
		out = append(out, sid)
	}
	return out
}

// Choose asks which of the choices the user's words mean, on the first of the
// computers that has a model for it.
func (c *FlowsController) Choose(serverIDs []string, in agentproto.FlowChoose, done func(agentproto.FlowChosen, error)) {
	var out agentproto.FlowChosen
	c.askModel(serverIDs, "agent.flow.choose", func(string) any { return in }, &out, func(err error) { done(out, err) })
}

// Draw has a model change a drawing as the user says it, on the first of the
// computers that has one. keeps is the computer that keeps the Workflow: what
// lies there alone, the user's own kinds of nodes and the project, is named to
// no other. Nothing is kept by it.
func (c *FlowsController) Draw(serverIDs []string, keeps string, in agentproto.FlowDraw, done func(agentproto.FlowDrawn, error)) {
	var out agentproto.FlowDrawn
	keeps = c.host.NormalizeServerID(keeps)
	c.askModel(serverIDs, "agent.flow.draw", func(sid string) any {
		at := in
		if at.Keeps = sid == keeps; !at.Keeps {
			at.ProjectID = ""
		}
		return at
	}, &out, func(err error) { done(out, err) })
}

// askModel asks the first of the computers that has a model. One that has none
// any more, or whose Kong does not know the question, hands it to the next.
func (c *FlowsController) askModel(serverIDs []string, method string, in func(serverID string) any, out any, done func(error)) {
	left := c.choosers(serverIDs)
	if len(left) == 0 {
		done(ErrFlowNoModel)
		return
	}
	sid := left[0]
	c.call(sid, method, flowChooseTimeout, in(sid), out, func(err error) {
		var said *kongproto.APIError
		if errors.As(err, &said) && (said.Code == kongproto.ErrCodeNotSupported || said.Code == kongproto.ErrCodeMethodNotFound) {
			if said.Code == kongproto.ErrCodeNotSupported {
				c.server(sid).chooses = false
				c.rev++
			}
			c.askModel(left[1:], method, in, out, done)
			return
		}
		done(err)
	})
}
