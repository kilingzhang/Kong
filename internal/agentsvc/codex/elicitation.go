//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func (d *Driver) handleToolRequestUserInputHost(ctx context.Context, params protocol.ToolRequestUserInputParams) (protocol.ToolRequestUserInputResponse, error) {
	defaultResp := protocol.ToolRequestUserInputResponse{
		Answers: emptyAnswers(params.Questions),
	}
	if d.svc == nil {
		return defaultResp, nil
	}
	sess, _, subagent, ok := d.svc.ResolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return defaultResp, nil
	}

	questions := make([]agentproto.PendingQuestion, 0, len(params.Questions))
	for _, q := range params.Questions {
		pq := agentproto.PendingQuestion{
			ID:       q.ID,
			Header:   q.Header,
			Question: q.Question,
			IsOther:  true,
			IsSecret: q.IsSecret,
		}
		if q.Options != nil {
			for _, o := range *q.Options {
				pq.Options = append(pq.Options, agentproto.PendingQuestionOption{
					Label:       o.Label,
					Description: o.Description,
				})
			}
		}
		questions = append(questions, pq)
	}

	turnID := d.svc.ResolveTurnIDForThread(sess, params.ThreadID, params.TurnID)
	if dec, aErr := d.svc.EvaluateSchedulerApproval(ctx, sess, agentsvc.ApprovalRequest{
		TurnID:      turnID,
		ItemID:      params.ItemID,
		Kind:        agentproto.PendingRequestUserInput,
		IsUserInput: true,
	}); aErr == nil && dec.Action == agentsvc.ApprovalDeny {
		return defaultResp, nil
	}

	req := agentproto.PendingRequest{
		Kind:      agentproto.PendingRequestUserInput,
		SessionID: sess.ID,
		ThreadID:  params.ThreadID,
		TurnID:    turnID,
		ItemID:    params.ItemID,
		Questions: questions,
	}
	agentsvc.ApplySubagentAttribution(&req, subagent)

	resp, err := d.svc.WaitPendingRequest(ctx, req, defaultResp, func(decision agentproto.RequestDecision) (any, string, error) {
		switch strings.TrimSpace(decision.Action) {
		case "", "answer", "answered", "accept":
			ans := make(map[string]protocol.ToolRequestUserInputAnswer, len(params.Questions))
			for _, q := range params.Questions {
				vals := append([]string(nil), decision.Answers[q.ID]...)
				if vals == nil {
					vals = []string{}
				}
				ans[q.ID] = protocol.ToolRequestUserInputAnswer{Answers: vals}
			}
			return protocol.ToolRequestUserInputResponse{Answers: ans}, "answered", nil
		case "cancel", "decline":
			return defaultResp, "cancelled", nil
		default:
			return nil, "", fmt.Errorf("invalid user input decision action %q", decision.Action)
		}
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.ToolRequestUserInputResponse)
	return typed, nil
}

func (d *Driver) handleMcpElicitationHost(ctx context.Context, params protocol.McpServerElicitationRequestParams) (protocol.McpServerElicitationRequestResponse, error) {
	defaultResp := protocol.McpServerElicitationRequestResponse{
		Action: protocol.McpServerElicitationActionCancel,
	}
	if d.svc == nil {
		return defaultResp, nil
	}
	sess, _, subagent, ok := d.svc.ResolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return protocol.McpServerElicitationRequestResponse{
			Action: protocol.McpServerElicitationActionDecline,
		}, nil
	}
	if call, ok := d.projectCall(sess.ID, params); ok {
		return d.askAboutProjectCall(ctx, params, call)
	}

	var stdProps map[string]any
	var stdReq []string
	if params.RequestedSchema != nil {
		stdProps = params.RequestedSchema.Properties
		stdReq = params.RequestedSchema.Required
	}
	cwd := sess.WorktreePath
	if _, proj, found := d.svc.FindSessionByID(sess.ID); found {
		cwd = agentsvc.FirstNonEmptyTrimmed(d.svc.ResolveSessionCwd(sess, proj), cwd)
	}
	req := agentproto.PendingRequest{
		Kind:              agentproto.PendingRequestMcpElicitation,
		SessionID:         sess.ID,
		ThreadID:          params.ThreadID,
		TurnID:            d.svc.ResolveTurnIDForThread(sess, params.ThreadID, derefStr(params.TurnID)),
		ItemID:            derefStr(params.ElicitationID),
		Cwd:               cwd,
		Reason:            params.Message,
		ServerName:        params.ServerName,
		ElicitationMode:   string(params.Mode),
		ElicitationURL:    derefStr(params.URL),
		ElicitationFields: agentsvc.ParseMCPElicitationFields(string(params.Mode), stdProps, stdReq, nil),
		PushHooks:         agentsvc.DetectGitPushRepoHooks(cwd, params.Message),
	}
	agentsvc.ApplySubagentAttribution(&req, subagent)
	if sess.BotID != "" {
		describeToolCall(&req, params.Meta)
	}

	resp, err := d.svc.WaitPendingRequest(ctx, req, defaultResp, func(decision agentproto.RequestDecision) (any, string, error) {
		switch strings.TrimSpace(decision.Action) {
		case "accept":
			out := protocol.McpServerElicitationRequestResponse{
				Action: protocol.McpServerElicitationActionAccept,
			}
			if len(req.ElicitationFields) > 0 || len(decision.Answers) > 0 {
				content := agentsvc.CoerceMCPElicitationContent(req.ElicitationFields, decision.Answers)
				if len(content) > 0 || len(req.ElicitationFields) > 0 {
					if content == nil {
						content = map[string]any{}
					}
					out.Content = content
				}
			}
			return out, "accepted", nil
		case "decline":
			return protocol.McpServerElicitationRequestResponse{
				Action: protocol.McpServerElicitationActionDecline,
			}, "declined", nil
		case "cancel":
			return defaultResp, "cancelled", nil
		default:
			return nil, "", fmt.Errorf("invalid elicitation decision action %q", decision.Action)
		}
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.McpServerElicitationRequestResponse)
	return typed, nil
}

// describeToolCall fills in which tool Codex asks about and what it gets,
// which it says only in _meta. A Bot's card shows the call by them, and tells
// one call from another when it keeps the answer.
func describeToolCall(req *agentproto.PendingRequest, meta any) {
	tool, params, ok := askedToolCall(meta)
	if !ok {
		return
	}
	req.ToolName, req.ToolArguments = tool, string(params)
	// Codex words the question itself, and it says no more than the card does.
	if tool != "" && strings.Contains(req.Reason, `run tool "`+tool+`"`) {
		req.Reason = ""
	}
}

// askedToolCall reads the call of a tool that Codex asks about.
func askedToolCall(meta any) (tool string, params json.RawMessage, ok bool) {
	var call struct {
		Kind   string          `json:"codex_approval_kind"`
		Tool   string          `json:"tool_name"`
		Params json.RawMessage `json:"tool_params"`
	}
	raw, err := json.Marshal(meta)
	if err != nil || json.Unmarshal(raw, &call) != nil || call.Kind != "mcp_tool_call" {
		return "", nil, false
	}
	return call.Tool, call.Params, true
}
