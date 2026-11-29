//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func (d *Driver) handleDynamicToolCall(ctx context.Context, params protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error) {
	d.mu.RLock()
	handler := d.dynamicTools[strings.TrimSpace(params.Tool)]
	d.mu.RUnlock()
	if handler != nil {
		resp, err := handler(ctx, params)
		if resp.ContentItems == nil {
			resp.ContentItems = []protocol.DynamicToolCallOutputContentItemWrapper{}
		}
		return resp, err
	}

	declinedResp := protocol.DynamicToolCallResponse{
		Success:      false,
		ContentItems: []protocol.DynamicToolCallOutputContentItemWrapper{},
	}
	if d.svc == nil {
		return declinedResp, nil
	}
	sess, _, subagent, ok := d.svc.ResolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return declinedResp, nil
	}

	toolName := strings.TrimSpace(params.Tool)
	var rawArgs json.RawMessage
	if params.Arguments != nil {
		if b, mErr := json.Marshal(params.Arguments); mErr == nil {
			rawArgs = b
		}
	}

	if agentsvc.IsBuiltInControlToolName(toolName) {
		handled, resText, success, callErr := d.svc.CallGatewayTool(ctx, sess.ID, params.CallID, toolName, params.Arguments, rawArgs)
		if handled {
			items := []protocol.DynamicToolCallOutputContentItemWrapper{}
			if strings.TrimSpace(resText) != "" {
				items = append(items, protocol.DynamicToolCallOutputContentItemWrapper{
					Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: resText},
				})
			}
			return protocol.DynamicToolCallResponse{
				Success:      success && callErr == nil,
				ContentItems: items,
			}, nil
		}
	}

	turnID := d.svc.ResolveTurnIDForThread(sess, params.ThreadID, params.TurnID)
	if dec, aErr := d.svc.EvaluateSchedulerApproval(ctx, sess, agentsvc.ApprovalRequest{
		TurnID:        turnID,
		ItemID:        params.CallID,
		Kind:          agentproto.PendingRequestDynamicToolCall,
		ToolName:      toolName,
		ToolNamespace: derefStr(params.Namespace),
		Arguments:     rawArgs,
	}); aErr == nil && dec.Action == agentsvc.ApprovalDeny {
		items := []protocol.DynamicToolCallOutputContentItemWrapper{}
		if strings.TrimSpace(dec.Reason) != "" {
			items = append(items, protocol.DynamicToolCallOutputContentItemWrapper{
				Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: dec.Reason},
			})
		}
		return protocol.DynamicToolCallResponse{
			Success:      false,
			ContentItems: items,
		}, nil
	}

	req := agentproto.PendingRequest{
		Kind:          agentproto.PendingRequestDynamicToolCall,
		SessionID:     sess.ID,
		ThreadID:      params.ThreadID,
		TurnID:        turnID,
		ItemID:        params.CallID,
		ToolName:      params.Tool,
		ToolNamespace: derefStr(params.Namespace),
		ToolArguments: formatToolArgumentsJSON(params.Arguments),
	}
	agentsvc.ApplySubagentAttribution(&req, subagent)

	rawResp, err := d.svc.WaitPendingRequest(ctx, req, declinedResp, func(decision agentproto.RequestDecision) (any, string, error) {
		switch strings.TrimSpace(decision.Action) {
		case "accept":
			outText := ""
			if vals := decision.Answers["output"]; len(vals) > 0 {
				outText = strings.Join(vals, "\n")
			} else if vals := decision.Answers["text"]; len(vals) > 0 {
				outText = strings.Join(vals, "\n")
			}
			items := []protocol.DynamicToolCallOutputContentItemWrapper{}
			if strings.TrimSpace(outText) != "" {
				items = append(items, protocol.DynamicToolCallOutputContentItemWrapper{
					Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: outText},
				})
			}
			return protocol.DynamicToolCallResponse{
				Success:      true,
				ContentItems: items,
			}, "accepted", nil
		case "decline", "cancel":
			outcome := "declined"
			if strings.TrimSpace(decision.Action) == "cancel" {
				outcome = "cancelled"
			}
			return declinedResp, outcome, nil
		default:
			return nil, "", fmt.Errorf("invalid dynamic tool decision action %q", decision.Action)
		}
	})
	if err != nil {
		return declinedResp, err
	}
	resp, ok := rawResp.(protocol.DynamicToolCallResponse)
	if !ok {
		return declinedResp, nil
	}
	if resp.ContentItems == nil {
		resp.ContentItems = []protocol.DynamicToolCallOutputContentItemWrapper{}
	}
	return resp, nil
}

func (d *Driver) handleChatgptAuthTokensRefresh(ctx context.Context, params protocol.ChatgptAuthTokensRefreshParams) (protocol.ChatgptAuthTokensRefreshResponse, error) {
	if d.svc == nil {
		return protocol.ChatgptAuthTokensRefreshResponse{}, errors.New("chatgpt auth token refresh not configured")
	}
	res, err := d.svc.RefreshChatGPTAuthTokens(ctx, agentsvc.ChatGPTAuthTokensRefreshParams{
		Reason:            string(params.Reason),
		PreviousAccountID: derefStr(params.PreviousAccountID),
	})
	if err != nil {
		return protocol.ChatgptAuthTokensRefreshResponse{}, err
	}
	var planType *string
	if cleanPlan := strings.TrimSpace(derefStr(res.ChatGPTPlanType)); cleanPlan != "" {
		planType = &cleanPlan
	}
	return protocol.ChatgptAuthTokensRefreshResponse{
		AccessToken:      res.AccessToken,
		ChatgptAccountID: res.ChatGPTAccountID,
		ChatgptPlanType:  planType,
	}, nil
}

func (d *Driver) handleAttestationGenerate(ctx context.Context, _ protocol.AttestationGenerateParams) (protocol.AttestationGenerateResponse, error) {
	if d.svc == nil {
		return protocol.AttestationGenerateResponse{}, errors.New("client attestation provider not configured")
	}
	tok, err := d.svc.GenerateClientAttestation(ctx)
	if err != nil {
		return protocol.AttestationGenerateResponse{}, err
	}
	return protocol.AttestationGenerateResponse{Token: tok}, nil
}
