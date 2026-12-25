package agentchat

import (
	"errors"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// What a chat has to do with tasks is asked on the chat's own computer. Chats
// are named by the IDs the app uses.

// analysisTimeout is a little more than a chat's computer gives the model.
const analysisTimeout = kongproto.ModelReplyBudget + time.Minute

// Bind has a chat work on a task from now on.
func (c *IssuesController) Bind(sessionID string, ref agentproto.IssueRef, done func(error)) {
	sid, raw := c.host.SplitServerEntityID(sessionID)
	c.call(sid, "agent.issue.bind", issueWriteTimeout, agentproto.IssueBindInput{SessionID: raw, Issue: ref}, &agentproto.IssueBindOutput{}, done)
}

// Unbind ends a chat's work on its task. With undo it was a mistake: what the
// chat wrote to the task and the links its work brought go too.
func (c *IssuesController) Unbind(sessionID string, undo bool, done func(error)) {
	sid, raw := c.host.SplitServerEntityID(sessionID)
	c.call(sid, "agent.issue.unbind", issueWriteTimeout, agentproto.IssueUnbindInput{SessionID: raw, Undo: undo}, &agentproto.IssueBindOutput{}, done)
}

// Analyze has a chat read and compared with the open tasks. It changes nothing.
func (c *IssuesController) Analyze(sessionID string, done func(agentproto.IssueAnalysis, error)) {
	sid, raw := c.host.SplitServerEntityID(sessionID)
	var out agentproto.IssueAnalysis
	c.call(sid, "agent.issue.analyze", analysisTimeout, agentproto.IssueAnalyzeInput{SessionID: raw}, &out, func(err error) { done(out, err) })
}

// NoModel reports whether an analysis failed because the computer has
// no model to ask.
func NoModel(err error) bool {
	var said *kongproto.APIError
	return errors.As(err, &said) && said.Code == kongproto.ErrCodeNotSupported
}

// Accept links what the user kept of an analysis. The answer can undo it whole.
func (c *IssuesController) Accept(sessionID string, in agentproto.IssueAcceptInput, done func(agentproto.IssueUndo, error)) {
	sid, raw := c.host.SplitServerEntityID(sessionID)
	in.SessionID = raw
	var out agentproto.IssueAcceptOutput
	c.call(sid, "agent.issue.accept", issueWriteTimeout, in, &out, func(err error) { done(out.Undo, err) })
}

// UndoAccept takes back what Accept did.
func (c *IssuesController) UndoAccept(sessionID string, undo agentproto.IssueUndo, done func(error)) {
	sid, _ := c.host.SplitServerEntityID(sessionID)
	c.call(sid, "agent.issue.undo", issueWriteTimeout, undo, &agentproto.IssueBindOutput{}, done)
}
