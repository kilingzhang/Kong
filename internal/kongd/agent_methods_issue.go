//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/issues"
	"kong/internal/kongproto"
)

// dispatchAgentIssueMethod serves the tasks whose home is this computer, for
// the user (docs/specs/tasks.md 9.3). A call about a task that moved answers
// with its pointer, which names the new home.
func (s *Server) dispatchAgentIssueMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if !strings.HasPrefix(method, "agent.issue.") {
		return nil, errAgentMethodUnhandled
	}
	mod := s.agent.Issues()
	if mod == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "tasks unavailable")
	}
	you := agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	author := func(by *agentproto.IssueAuthor) (agentproto.IssueAuthor, error) {
		switch {
		case by == nil:
			return you, nil
		case by.IsAgent():
			return *by, nil
		}
		return you, fmt.Errorf("%w: only an agent is named as the author", issues.ErrRefused)
	}
	switch method {
	case "agent.issue.list":
		return issueCall(payload, func(in agentproto.IssueListInput) (out agentproto.IssueListOutput, err error) {
			out.Issues, out.More, err = mod.List(in.After, agentproto.MaxIssuePage)
			return out, err
		})
	case "agent.issue.get":
		return issueCall(payload, func(in agentproto.IssueGetInput) (agentproto.IssueOutput, error) {
			is, err := mod.Issue(in.ID)
			if err == nil && in.Before == 0 {
				s.agent.IssueShown(in.ID)
			}
			return issueOutput(is, in.Before), err
		})
	case "agent.issue.create":
		return issueCall(payload, func(in agentproto.IssueCreateInput) (agentproto.IssueOutput, error) {
			by, err := author(in.By)
			if err != nil {
				return agentproto.IssueOutput{}, err
			}
			is, err := s.agent.CreateIssue(ctx, in.Change, by, in.Open, in.Records)
			return issueOutput(is, 0), err
		})
	case "agent.issue.change":
		return issueCall(payload, func(in agentproto.IssueChangeInput) (agentproto.IssueOutput, error) {
			by, err := author(in.By)
			if err != nil {
				return agentproto.IssueOutput{}, err
			}
			is, err := s.agent.ChangeIssue(in.ID, in.Change, by, in.Records)
			if errors.Is(err, issues.ErrMoved) {
				err = nil
			}
			return issueOutput(is, 0), err
		})
	case "agent.issue.resolve":
		return issueCall(payload, func(in agentproto.IssueResolveInput) (agentproto.IssueResolveOutput, error) {
			return s.agent.ResolveForIssue(ctx, in)
		})
	case "agent.issue.offers":
		return issueCall(payload, func(in agentproto.IssueOffersInput) (agentproto.IssueOffersOutput, error) {
			return s.agent.OffersForIssue(ctx, in)
		})
	case "agent.issue.requests":
		return issueCall(payload, func(in agentproto.IssueRequestsInput) (agentproto.IssueRequestsOutput, error) {
			return s.agent.RequestsForIssue(ctx, in)
		})
	case "agent.issue.bind":
		return issueCall(payload, func(in agentproto.IssueBindInput) (agentproto.IssueBindOutput, error) {
			if _, err := author(in.By); err != nil {
				return agentproto.IssueBindOutput{}, err
			}
			sess, err := s.agent.BindIssue(ctx, in)
			return agentproto.IssueBindOutput{Session: sess}, err
		})
	case "agent.issue.unbind":
		return issueCall(payload, func(in agentproto.IssueUnbindInput) (agentproto.IssueBindOutput, error) {
			sess, err := s.agent.LeaveIssue(in.SessionID, in.Undo)
			return agentproto.IssueBindOutput{Session: sess}, err
		})
	case "agent.issue.analyze":
		return issueCall(payload, func(in agentproto.IssueAnalyzeInput) (agentproto.IssueAnalysis, error) {
			return s.agent.AnalyzeIssues(ctx, in.SessionID)
		})
	case "agent.issue.accept":
		return issueCall(payload, func(in agentproto.IssueAcceptInput) (agentproto.IssueAcceptOutput, error) {
			return s.agent.AcceptIssues(ctx, in)
		})
	case "agent.issue.undo":
		return issueCall(payload, func(in agentproto.IssueUndo) (agentproto.IssueBindOutput, error) {
			sess, err := s.agent.UndoIssues(ctx, in)
			return agentproto.IssueBindOutput{Session: sess}, err
		})
	case "agent.issue.work":
		return issueCall(payload, func(in agentproto.IssueWorkInput) (agentproto.IssueWorkOutput, error) {
			return s.agent.CommitsOfChat(ctx, in)
		})
	case "agent.issue.search":
		return issueCall(payload, func(in agentproto.IssueSearchInput) (agentproto.IssueSearchOutput, error) {
			found, err := mod.Search(in)
			return agentproto.IssueSearchOutput{Found: found}.Page(agentproto.MaxIssuePage), err
		})
	case "agent.issue.number":
		return issueCall(payload, func(in agentproto.IssueNumberInput) (agentproto.IssueNumberOutput, error) {
			n, err := mod.Number(in.ID, in.Take)
			return agentproto.IssueNumberOutput{Number: n}, err
		})
	case "agent.issue.move":
		return issueCall(payload, func(in agentproto.IssueMoveInput) (agentproto.IssueOutput, error) {
			is, err := s.agent.MoveIssue(ctx, you, in)
			if errors.Is(err, issues.ErrMoved) {
				err = nil
			}
			return issueOutput(is, 0), err
		})
	case "agent.issue.records":
		return issueCall(payload, func(in agentproto.IssueRecordsInput) (out agentproto.IssueRecordsOutput, err error) {
			out.Records, out.More, err = mod.Records(in.ID, in.After, agentproto.MaxIssuePage)
			return out, err
		})
	case "agent.issue.file.read":
		return issueCall(payload, s.agent.IssueFile)
	case "agent.issue.file.add":
		return issueCall(payload, func(in agentproto.IssueFileAddInput) (agentproto.IssueFileAddOutput, error) {
			f, err := mod.AddFile(in)
			return agentproto.IssueFileAddOutput{File: f}, err
		})
	}
	return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown method "+method)
}

func issueOutput(is agentproto.Issue, before int64) agentproto.IssueOutput {
	return agentproto.IssueOutput{Issue: is.Page(before, agentproto.MaxIssuePage)}
}

func issueCall[In, Out any](payload json.RawMessage, call func(In) (Out, error)) (json.RawMessage, *kongproto.APIError) {
	var in In
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	out, err := call(in)
	if err != nil {
		return nil, issueError(err)
	}
	return marshalResp(out)
}

func issueError(err error) *kongproto.APIError {
	switch {
	case errors.Is(err, issues.ErrNoIssue):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, agentsvc.ErrNoIssueModel):
		return kongproto.NewAPIError(kongproto.ErrCodeNotSupported, 501, err.Error())
	case errors.Is(err, issues.ErrRefused), errors.Is(err, issues.ErrDeleted):
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, err.Error())
	}
	return mapAgentError(err)
}
