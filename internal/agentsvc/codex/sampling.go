//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

type threadSampleParams struct {
	ThreadID       string `json:"threadId"`
	ExpectedTurnID string `json:"expectedTurnId,omitempty"`
	Prompt         string `json:"prompt"`
	Effort         string `json:"effort,omitempty"`
}

type threadSampleResponse struct {
	SourceTurnID string  `json:"sourceTurnId,omitempty"`
	Text         *string `json:"text,omitempty"`
}

var sampleCancelSeq atomic.Uint64

// SampleThreadText executes a side-effect-free Codex thread/sample RPC.
func (d *Driver) SampleThreadText(ctx context.Context, req agentsvc.ThreadSampleRequest) (agentsvc.ThreadSampleResult, error) {
	if !d.ProtocolProfile().SupportsPromptSuggestion {
		return agentsvc.ThreadSampleResult{}, errors.New("codex runtime does not support thread/sample")
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil || proc == nil || proc.Client == nil {
		if err == nil {
			err = errors.New("codex process unavailable")
		}
		return agentsvc.ThreadSampleResult{}, err
	}
	paramsBytes, err := json.Marshal(threadSampleParams{
		ThreadID:       strings.TrimSpace(req.ThreadID),
		ExpectedTurnID: strings.TrimSpace(req.ExpectedTurnID),
		Prompt:         req.Prompt,
		Effort:         agentsvc.FirstNonEmptyTrimmed(req.Effort, "low"),
	})
	if err != nil {
		return agentsvc.ThreadSampleResult{}, err
	}
	reqID := strings.TrimSpace(req.RequestID)
	if reqID == "" {
		reqID = agentsvc.NewEntityID("sample")
	}
	resp, err := proc.Client.Send(ctx, protocol.Request{
		JSONRPC: "2.0",
		ID:      protocol.RequestID{Value: reqID},
		Method:  "thread/sample",
		Params:  paramsBytes,
	})
	if err != nil {
		return agentsvc.ThreadSampleResult{}, err
	}
	if len(resp.Result) == 0 {
		return agentsvc.ThreadSampleResult{}, errors.New("empty thread/sample response")
	}
	var decoded threadSampleResponse
	if err := json.Unmarshal(resp.Result, &decoded); err != nil {
		return agentsvc.ThreadSampleResult{}, err
	}
	text := ""
	if decoded.Text != nil {
		text = strings.TrimSpace(*decoded.Text)
	}
	return agentsvc.ThreadSampleResult{
		ResponseID:   reqID,
		SourceTurnID: strings.TrimSpace(decoded.SourceTurnID),
		Text:         text,
	}, nil
}

// CancelThreadSample sends a best-effort thread/sample/cancel notification for reqID.
func (d *Driver) CancelThreadSample(reqID string) {
	cleanID := strings.TrimSpace(reqID)
	if cleanID == "" {
		return
	}
	d.mu.RLock()
	proc := d.procState.proc
	d.mu.RUnlock()
	if proc == nil || proc.Client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	params, err := json.Marshal(struct {
		RequestID string `json:"requestId"`
	}{RequestID: cleanID})
	if err != nil {
		return
	}
	seq := sampleCancelSeq.Add(1)
	_, _ = proc.Client.Send(ctx, protocol.Request{
		JSONRPC: "2.0",
		ID:      protocol.RequestID{Value: agentsvc.NewEntityID("sample-cancel") + "-" + string(rune('0'+seq%10))},
		Method:  "thread/sample/cancel",
		Params:  params,
	})
}

// LatestCompletedTurnID finds the newest settled turn ID for sess via paginated thread inspection.
func (d *Driver) LatestCompletedTurnID(ctx context.Context, sess agentproto.Session, proj agentproto.Project) (string, error) {
	threadID := sess.NativeThreadIDForEngine(agentproto.EngineCodex)
	if threadID == "" {
		threadID = sess.ActiveNativeThreadID()
	}
	if threadID == "" {
		return "", nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := d.ensureHistoryThread(rpcCtx, proc, sess, proj, threadID); err != nil {
		return "", err
	}
	if d.ProtocolProfile().UsePaginatedHydration {
		desc := protocol.SortDirectionDesc
		notLoaded := protocol.TurnItemsViewNotLoaded
		resp, err := proc.Client.Thread.TurnsList(rpcCtx, protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			ItemsView:     &notLoaded,
			Limit:         protocol.Ptr(uint32(10)),
			SortDirection: &desc,
		})
		if err == nil {
			for _, t := range resp.Data {
				if t.Status != protocol.TurnStatusInProgress && strings.TrimSpace(t.ID) != "" {
					return strings.TrimSpace(t.ID), nil
				}
			}
			return "", nil
		}
		// Only a thread that cannot be paged may be read whole.
		if !d.threadReadsFullHistory(rpcCtx, proc, threadID) {
			return "", err
		}
	}
	readResp, err := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
		ThreadID:     threadID,
		IncludeTurns: protocol.Ptr(true),
	})
	if err != nil {
		return "", err
	}
	for i := len(readResp.Thread.Turns) - 1; i >= 0; i-- {
		t := readResp.Thread.Turns[i]
		if t.Status != protocol.TurnStatusInProgress && strings.TrimSpace(t.ID) != "" {
			return strings.TrimSpace(t.ID), nil
		}
	}
	return "", nil
}

// SampleHandoff generates a concise handoff summary using side-effect-free thread/sample.
func (d *Driver) SampleHandoff(ctx context.Context, req agentsvc.ProviderHandoffRequest) (string, error) {
	threadID := strings.TrimSpace(req.Binding.NativeThreadID)
	if threadID == "" {
		return "", errors.New("codex thread unavailable for handoff")
	}
	res, err := d.SampleThreadText(ctx, agentsvc.ThreadSampleRequest{
		ThreadID: threadID,
		Prompt:   req.Prompt,
		Effort:   "low",
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(res.Text) == "" {
		return "", errors.New("empty thread/sample text")
	}
	return res.Text, nil
}
