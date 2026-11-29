package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/kilingzhang/acp-sdk-go/acp"
	"github.com/kilingzhang/acp-sdk-go/protocol"
	"github.com/kilingzhang/acp-sdk-go/transport"
)

// ReplaySummary summarizes decoded SDK activity across all segments of an acp_transcript.ndjson fixture.
type ReplaySummary struct {
	Scenario            string
	Segments            []SegmentSummary
	MethodsCalled       []string
	UpdatesByKind       map[string]int
	UnknownUpdates      []string
	ToolCallCount       int
	PlanUpdates         []protocol.PlanUpdate
	UsageUpdates        []protocol.UsageUpdate
	CommandLists        [][]string
	PermissionsHandled  int
	ElicitationsHandled int
	CompletedPrompts    []protocol.PromptResult
}

// SegmentSummary records session IDs and prompt results observed in one process lifetime segment.
type SegmentSummary struct {
	Index           int
	Backend         string
	SessionIDs      []string
	ForkedIDs       []string
	PromptResults   []protocol.PromptResult
	SlashCommandSet []string
}

type approvalResponseQueue struct {
	mu          sync.Mutex
	permissions []json.RawMessage
	elicitation []json.RawMessage
}

func buildApprovalResponseQueue(seg Segment) *approvalResponseQueue {
	q := &approvalResponseQueue{}
	inboundMethods := make(map[string]string)
	for _, st := range seg.Steps {
		if st.Type == StepEmitInbound {
			method := st.FrameMethod()
			if method != "" {
				if idKey, _, ok := st.FrameIDKey(); ok {
					inboundMethods[idKey] = method
				}
			}
			continue
		}
		if st.Type != StepExpectOutbound || !st.IsClientResponse() {
			continue
		}
		idKey, _, ok := st.FrameIDKey()
		if !ok {
			continue
		}
		res := st.FrameResult()
		switch inboundMethods[idKey] {
		case "session/request_permission":
			q.permissions = append(q.permissions, append(json.RawMessage(nil), res...))
		case "elicitation/create":
			q.elicitation = append(q.elicitation, append(json.RawMessage(nil), res...))
		}
	}
	return q
}

func (q *approvalResponseQueue) nextPermission() any {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.permissions) == 0 {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
	}
	raw := q.permissions[0]
	q.permissions = q.permissions[1:]
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
	}
	return out
}

func (q *approvalResponseQueue) nextElicitation() any {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.elicitation) == 0 {
		return map[string]any{"action": "decline"}
	}
	raw := q.elicitation[0]
	q.elicitation = q.elicitation[1:]
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{"action": "decline"}
	}
	return out
}

// ReplayTranscript executes tr step-by-step against Peer and acp.Client, asserting zero unknown
// sessionUpdate events, clean JSON-RPC decode, and exact outbound/inbound transcript alignment.
func ReplayTranscript(ctx context.Context, tr *Transcript) (*ReplaySummary, error) {
	if tr == nil {
		return nil, fmt.Errorf("transcript must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	summary := &ReplaySummary{
		Scenario:      tr.Start.Scenario,
		UpdatesByKind: make(map[string]int),
	}
	segments := tr.Segments()
	if len(segments) == 0 {
		return nil, fmt.Errorf("transcript %q has no segments", tr.Start.Scenario)
	}
	for _, seg := range segments {
		segSum, err := replaySegment(ctx, tr.Start.Backend, seg, summary)
		if err != nil {
			return nil, fmt.Errorf("segment %d: %w", seg.Index, err)
		}
		summary.Segments = append(summary.Segments, segSum)
	}
	return summary, nil
}

func replaySegment(ctx context.Context, backend string, seg Segment, summary *ReplaySummary) (SegmentSummary, error) {
	segSum := SegmentSummary{Index: seg.Index, Backend: backend}
	peer := NewSegmentPeer(seg, PeerOptions{})
	defer func() { _ = peer.Close() }()

	approvals := buildApprovalResponseQueue(seg)

	var (
		mu         sync.Mutex
		decodeErrs []error
		subEvents  int
	)
	recordUpdate := func(ev protocol.SessionUpdateEvent) {
		mu.Lock()
		defer mu.Unlock()
		kind := ev.UpdateKind()
		summary.UpdatesByKind[kind]++
		switch u := ev.(type) {
		case protocol.UnknownSessionUpdate:
			summary.UnknownUpdates = append(summary.UnknownUpdates, u.Kind)
		case protocol.ToolCallUpdate:
			summary.ToolCallCount++
		case protocol.PlanUpdate:
			summary.PlanUpdates = append(summary.PlanUpdates, u)
		case protocol.UsageUpdate:
			summary.UsageUpdates = append(summary.UsageUpdates, u)
		case protocol.AvailableCommandsUpdate:
			summary.CommandLists = append(summary.CommandLists, u.Commands)
			segSum.SlashCommandSet = append([]string(nil), u.Commands...)
		}
	}

	var client *acp.Client
	var unsub func()
	var subWG sync.WaitGroup

	type promptOutcome struct {
		res protocol.PromptResult
		err error
	}
	var pendingPromptCh chan promptOutcome

	for i := 0; i < len(seg.Steps); i++ {
		st := seg.Steps[i]
		if st.Type != StepExpectOutbound || st.IsClientResponse() {
			continue
		}
		method := st.FrameMethod()
		summary.MethodsCalled = append(summary.MethodsCalled, method)

		switch method {
		case "initialize":
			var initParams protocol.InitializeParams
			if len(st.FrameParams()) > 0 {
				_ = json.Unmarshal(st.FrameParams(), &initParams)
			}
			var clientName, clientTitle, clientVer string
			if info := initParams.ClientInfo; info != nil {
				clientName, _ = info["name"].(string)
				clientTitle, _ = info["title"].(string)
				clientVer, _ = info["version"].(string)
			}
			var err error
			client, err = acp.StartClient(ctx, acp.ClientOptions{
				Spec:          transport.SpawnSpec{Backend: backend},
				Factory:       peer.Factory(),
				ClientName:    clientName,
				ClientTitle:   clientTitle,
				ClientVersion: clientVer,
				OnUpdate:      recordUpdate,
				OnPermission: func(_ context.Context, _ protocol.PermissionRequest) (any, error) {
					mu.Lock()
					summary.PermissionsHandled++
					mu.Unlock()
					return approvals.nextPermission(), nil
				},
				OnElicitation: func(_ context.Context, _ protocol.ElicitationRequest) (any, error) {
					mu.Lock()
					summary.ElicitationsHandled++
					mu.Unlock()
					return approvals.nextElicitation(), nil
				},
				OnDecodeError: func(m string, e error) {
					mu.Lock()
					decodeErrs = append(decodeErrs, fmt.Errorf("decode %s: %w", m, e))
					mu.Unlock()
				},
			})
			if err != nil {
				return segSum, err
			}
			defer func() { _ = client.Close() }()
			ch, fn := client.Subscribe()
			unsub = fn
			subWG.Add(1)
			go func() {
				defer subWG.Done()
				for range ch {
					mu.Lock()
					subEvents++
					mu.Unlock()
				}
			}()

		case "session/new", "session/resume", "session/load", "session/fork":
			if client == nil {
				return segSum, fmt.Errorf("%s before initialize", method)
			}
			var p struct {
				SessionID  string `json:"sessionId"`
				Cwd        string `json:"cwd"`
				MCPServers []any  `json:"mcpServers"`
			}
			if len(st.FrameParams()) > 0 {
				_ = json.Unmarshal(st.FrameParams(), &p)
			}
			var (
				res protocol.SessionResult
				err error
			)
			switch method {
			case "session/new":
				res, err = client.NewSession(ctx, p.Cwd, p.MCPServers)
				segSum.SessionIDs = append(segSum.SessionIDs, res.SessionID)
			case "session/resume", "session/load":
				res, err = client.ResumeOrLoadSession(ctx, p.SessionID, p.Cwd, p.MCPServers)
				segSum.SessionIDs = append(segSum.SessionIDs, res.SessionID)
			case "session/fork":
				res, err = client.ForkSession(ctx, p.SessionID, p.Cwd, p.MCPServers)
				segSum.ForkedIDs = append(segSum.ForkedIDs, res.SessionID)
			}
			if err != nil && !protocol.IsMethodNotFound(err) {
				return segSum, err
			}

		case "session/set_mode":
			var p struct {
				SessionID string `json:"sessionId"`
				ModeID    string `json:"modeId"`
			}
			_ = json.Unmarshal(st.FrameParams(), &p)
			if err := client.SetMode(ctx, p.SessionID, p.ModeID); err != nil {
				return segSum, err
			}

		case "session/set_model":
			var p struct {
				SessionID string `json:"sessionId"`
				ModelID   string `json:"modelId"`
			}
			_ = json.Unmarshal(st.FrameParams(), &p)
			if _, err := client.SetModel(ctx, p.SessionID, p.ModelID, ""); err != nil && !protocol.IsMethodNotFound(err) {
				return segSum, err
			}

		case "session/set_config_option":
			var p struct {
				SessionID string `json:"sessionId"`
				ConfigID  string `json:"configId"`
				Value     string `json:"value"`
			}
			_ = json.Unmarshal(st.FrameParams(), &p)
			if _, err := client.SetConfigOption(ctx, p.SessionID, p.ConfigID, p.Value); err != nil {
				return segSum, err
			}

		case "session/set_mcp_servers":
			var p struct {
				SessionID  string `json:"sessionId"`
				MCPServers []any  `json:"mcpServers"`
			}
			_ = json.Unmarshal(st.FrameParams(), &p)
			if err := client.SetMCPServers(ctx, p.SessionID, p.MCPServers); err != nil {
				return segSum, err
			}

		case "session/prompt":
			var p struct {
				SessionID string           `json:"sessionId"`
				Prompt    []map[string]any `json:"prompt"`
			}
			_ = json.Unmarshal(st.FrameParams(), &p)
			if promptFollowedByCancel(seg.Steps[i+1:], st) {
				pendingPromptCh = make(chan promptOutcome, 1)
				go func(sid string, prompt []map[string]any) {
					res, err := client.Prompt(ctx, sid, prompt, nil)
					pendingPromptCh <- promptOutcome{res: res, err: err}
				}(p.SessionID, p.Prompt)
				select {
				case <-peer.ReadyForCancel():
				case out := <-pendingPromptCh:
					pendingPromptCh = nil
					if out.err != nil {
						return segSum, out.err
					}
					segSum.PromptResults = append(segSum.PromptResults, out.res)
					summary.CompletedPrompts = append(summary.CompletedPrompts, out.res)
				case <-ctx.Done():
					return segSum, ctx.Err()
				}
				continue
			}
			res, err := client.Prompt(ctx, p.SessionID, p.Prompt, nil)
			if err != nil {
				return segSum, err
			}
			segSum.PromptResults = append(segSum.PromptResults, res)
			summary.CompletedPrompts = append(summary.CompletedPrompts, res)

		case "session/cancel":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(st.FrameParams(), &p)
			if err := client.Cancel(p.SessionID); err != nil {
				return segSum, err
			}
			if pendingPromptCh != nil {
				select {
				case out := <-pendingPromptCh:
					pendingPromptCh = nil
					if out.err != nil {
						return segSum, out.err
					}
					segSum.PromptResults = append(segSum.PromptResults, out.res)
					summary.CompletedPrompts = append(summary.CompletedPrompts, out.res)
				case <-ctx.Done():
					return segSum, ctx.Err()
				}
			}

		case "session/close":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(st.FrameParams(), &p)
			if err := client.CloseSession(ctx, p.SessionID); err != nil && !strings.Contains(err.Error(), "closed") {
				return segSum, err
			}

		default:
			return segSum, fmt.Errorf("unsupported ACP replay outbound method %q", method)
		}
	}

	if err := peer.WaitDone(ctx); err != nil {
		return segSum, err
	}
	if client != nil {
		<-client.Done()
	}
	if unsub != nil {
		unsub()
	}
	subWG.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(decodeErrs) > 0 {
		return segSum, decodeErrs[0]
	}
	if len(summary.UnknownUpdates) > 0 {
		return segSum, fmt.Errorf("encountered unexpected UnknownSessionUpdate kinds: %v", summary.UnknownUpdates)
	}
	if subEvents == 0 && len(summary.UpdatesByKind) > 0 {
		return segSum, fmt.Errorf("Subscribe() received 0 events while OnUpdate recorded %d", len(summary.UpdatesByKind))
	}
	return segSum, nil
}

func promptFollowedByCancel(rest []StepEntry, promptStep StepEntry) bool {
	promptID, _, hasID := promptStep.FrameIDKey()
	for _, nx := range rest {
		if nx.Type == StepExpectOutbound && !nx.IsClientResponse() && nx.FrameMethod() == "session/cancel" {
			return true
		}
		if nx.Type == StepEmitInbound && hasID {
			if idKey, _, ok := nx.FrameIDKey(); ok && idKey == promptID {
				return false
			}
		}
	}
	return false
}
