package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

// ReplaySummary summarizes decoded SDK activity across all segments of a transcript.
type ReplaySummary struct {
	Scenario              string
	Segments              []SegmentSummary
	MethodsCalled         []string
	NotificationsReceived map[string]int
	ItemsCompletedByType  map[string]int
	ApprovalsHandled      int
	ModelReroutes         []protocol.ModelReroutedNotification
	PlanUpdates           []protocol.TurnPlanUpdatedNotification
	CompletedTurns        []protocol.TurnCompletedNotification
}

// SegmentSummary summarizes one segment execution within a transcript.
type SegmentSummary struct {
	Index           int
	ThreadsStarted  []string
	ThreadsResumed  []string
	ThreadsForked   []string
	ThreadsReverted []string
	TurnsStarted    []string
	TurnsSteered    []string
}

// ReplayTranscript executes every step of tr sequentially against an offline replay Peer
// and validates that codex-sdk-go decodes all outbound responses, notifications, and
// server-to-client approval/userInput requests with zero handler or protocol errors.
// A recorded notification that the transport never hands to the client fails the replay.
func ReplayTranscript(ctx context.Context, tr *Transcript) (*ReplaySummary, error) {
	if tr == nil {
		return nil, fmt.Errorf("transcript must not be nil")
	}
	summary := &ReplaySummary{
		Scenario:              tr.Start.Scenario,
		NotificationsReceived: make(map[string]int),
		ItemsCompletedByType:  make(map[string]int),
	}
	segments := tr.Segments()
	if len(segments) == 0 {
		return nil, fmt.Errorf("transcript %q has no replay segments", tr.Start.Scenario)
	}
	for _, seg := range segments {
		segSum, err := replaySegment(ctx, seg, summary)
		if err != nil {
			return nil, fmt.Errorf("segment %d: %w", seg.Index, err)
		}
		summary.Segments = append(summary.Segments, segSum)
	}
	return summary, nil
}

func replaySegment(ctx context.Context, seg Segment, summary *ReplaySummary) (SegmentSummary, error) {
	initParams := extractSegmentInitParams(seg)
	peer, err := NewSegmentPeer(seg, PeerOptions{
		InitParams: initParams,
	})
	if err != nil {
		return SegmentSummary{}, err
	}
	defer func() { _ = peer.Close() }()

	client := peer.Client()
	tracker := newSegmentNotificationTracker(summary)
	unsubs := tracker.attach(client)
	delivery := newNotificationDelivery(seg)
	unsubs = append(unsubs, delivery.attach(client)...)
	defer func() {
		for _, u := range unsubs {
			u()
		}
	}()

	approvals := buildSegmentApprovalQueue(seg)
	client.SetApprovalHandlers(approvals.handlers(func() {
		tracker.incApproval()
	}))

	segSum := SegmentSummary{Index: seg.Index}
	var sentInitialized bool

	for i := 0; i < len(seg.Steps); i++ {
		st := seg.Steps[i]
		if st.Type != StepExpectOutbound || st.IsClientResponse() {
			continue
		}
		method := st.FrameMethod()
		summary.MethodsCalled = append(summary.MethodsCalled, method)

		switch method {
		case "initialize":
			// Wait until "initialized" is next if present; Process.Initialize emits both.
			if i+1 < len(seg.Steps) && seg.Steps[i+1].Type == StepExpectOutbound && seg.Steps[i+1].FrameMethod() == "initialized" {
				if _, err := peer.Process().Initialize(ctx); err != nil {
					return segSum, err
				}
				sentInitialized = true
				continue
			}
			var params protocol.InitializeParams
			if len(st.FrameParams()) > 0 {
				_ = json.Unmarshal(st.FrameParams(), &params)
			}
			if _, err := client.Initialize(ctx, params); err != nil {
				return segSum, err
			}
		case "initialized":
			if sentInitialized {
				sentInitialized = false
				continue
			}
			if _, err := peer.Process().Initialize(ctx); err != nil {
				return segSum, err
			}
		case "config/read":
			var params protocol.ConfigReadParams
			if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
				return segSum, fmt.Errorf("decode config/read params: %w", err)
			}
			if _, err := client.Config.Read(ctx, params); err != nil {
				return segSum, err
			}
		case "thread/start":
			params, err := decodeThreadStartParams(st.FrameParams())
			if err != nil {
				return segSum, err
			}
			resp, err := client.Thread.Start(ctx, params)
			if err != nil {
				return segSum, err
			}
			segSum.ThreadsStarted = append(segSum.ThreadsStarted, resp.Thread.ID)
		case "thread/resume":
			params, err := decodeThreadResumeParams(st.FrameParams())
			if err != nil {
				return segSum, err
			}
			resp, err := client.Thread.Resume(ctx, params)
			if err != nil {
				return segSum, err
			}
			segSum.ThreadsResumed = append(segSum.ThreadsResumed, resp.Thread.ID)
		case "thread/fork":
			params, err := decodeThreadForkParams(st.FrameParams())
			if err != nil {
				return segSum, err
			}
			resp, err := client.Thread.Fork(ctx, params)
			if err != nil {
				return segSum, err
			}
			segSum.ThreadsForked = append(segSum.ThreadsForked, resp.Thread.ID)
		case "thread/name/set":
			var params protocol.ThreadSetNameParams
			if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
				return segSum, fmt.Errorf("decode thread/name/set params: %w", err)
			}
			if _, err := client.Thread.SetName(ctx, params); err != nil {
				return segSum, err
			}
		case "thread/read":
			var params protocol.ThreadReadParams
			if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
				return segSum, fmt.Errorf("decode thread/read params: %w", err)
			}
			if _, err := client.Thread.Read(ctx, params); err != nil {
				return segSum, err
			}
		case "thread/turns/list":
			var params protocol.ThreadTurnsListParams
			if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
				return segSum, fmt.Errorf("decode thread/turns/list params: %w", err)
			}
			if _, err := client.Thread.TurnsList(ctx, params); err != nil {
				return segSum, err
			}
		case "thread/revert":
			var params protocol.ThreadRevertParams
			if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
				return segSum, fmt.Errorf("decode thread/revert params: %w", err)
			}
			resp, err := client.Thread.Revert(ctx, params)
			if err != nil {
				return segSum, err
			}
			segSum.ThreadsReverted = append(segSum.ThreadsReverted, resp.Thread.ID)
		case "thread/backgroundTerminals/terminate":
			var params protocol.ThreadBackgroundTerminalsTerminateParams
			if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
				return segSum, fmt.Errorf("decode thread/backgroundTerminals/terminate params: %w", err)
			}
			if _, err := client.Thread.TerminateBackgroundTerminals(ctx, params); err != nil {
				return segSum, err
			}
		case "turn/start":
			var params protocol.TurnStartParams
			if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
				return segSum, fmt.Errorf("decode turn/start params: %w", err)
			}
			resp, err := client.Turn.Start(ctx, params)
			if err != nil {
				return segSum, err
			}
			segSum.TurnsStarted = append(segSum.TurnsStarted, resp.Turn.ID)
			if err := awaitExpectedSegmentActivityBeforeNextStep(ctx, seg.Steps, i+1, tracker); err != nil {
				return segSum, err
			}
		case "turn/steer":
			var params protocol.TurnSteerParams
			if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
				return segSum, fmt.Errorf("decode turn/steer params: %w", err)
			}
			resp, err := client.Turn.Steer(ctx, params)
			if err != nil {
				return segSum, err
			}
			segSum.TurnsSteered = append(segSum.TurnsSteered, resp.TurnID)
			if err := awaitExpectedSegmentActivityBeforeNextStep(ctx, seg.Steps, i+1, tracker); err != nil {
				return segSum, err
			}
		case "turn/interrupt":
			var params protocol.TurnInterruptParams
			if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
				return segSum, fmt.Errorf("decode turn/interrupt params: %w", err)
			}
			if _, err := client.Turn.Interrupt(ctx, params); err != nil {
				return segSum, err
			}
			if err := awaitExpectedSegmentActivityBeforeNextStep(ctx, seg.Steps, i+1, tracker); err != nil {
				return segSum, err
			}
		default:
			return segSum, fmt.Errorf("unsupported outbound replay method %q", method)
		}
	}

	if err := peer.WaitDone(ctx); err != nil {
		return segSum, err
	}
	<-client.Done()
	if err := delivery.awaitDelivered(ctx); err != nil {
		return segSum, err
	}
	if errs := peer.HandlerErrors(); len(errs) > 0 {
		return segSum, errs[0]
	}
	return segSum, nil
}

// notificationDelivery counts the recorded notification frames the transport
// hands to the client. A notification has no id, so the transport drops an
// invalid one, such as a frame with the wrong jsonrpc version, without an
// error to report; comparing the counts turns that silent loss into a
// replay failure.
type notificationDelivery struct {
	mu        sync.Mutex
	expected  map[string]int
	delivered map[string]int
}

func newNotificationDelivery(seg Segment) *notificationDelivery {
	expected := make(map[string]int)
	for _, st := range seg.Steps {
		if st.Type != StepEmitInbound || st.FrameMethod() == "" {
			continue
		}
		if _, _, hasID := st.FrameIDKey(); hasID {
			continue
		}
		expected[st.FrameMethod()]++
	}
	return &notificationDelivery{
		expected:  expected,
		delivered: make(map[string]int, len(expected)),
	}
}

func (d *notificationDelivery) attach(client *protocol.Client) []func() {
	unsubs := make([]func(), 0, len(d.expected))
	for method := range d.expected {
		unsubs = append(unsubs, client.AddNotificationListener(method, func(context.Context, protocol.Notification) {
			d.mu.Lock()
			d.delivered[method]++
			d.mu.Unlock()
		}))
	}
	return unsubs
}

// missing returns the recorded notifications the client has not received.
func (d *notificationDelivery) missing() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var missing []string
	for method, want := range d.expected {
		if got := d.delivered[method]; got < want {
			missing = append(missing, fmt.Sprintf("%s (%d of %d)", method, got, want))
		}
	}
	slices.Sort(missing)
	return missing
}

// awaitDelivered waits briefly for the client's notification queue to drain,
// then fails if any recorded notification was never delivered.
func (d *notificationDelivery) awaitDelivered(ctx context.Context) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		missing := d.missing()
		if len(missing) == 0 {
			return nil
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return fmt.Errorf("recorded notifications never reached the client: %s", strings.Join(missing, ", "))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func awaitExpectedSegmentActivityBeforeNextStep(ctx context.Context, steps []StepEntry, fromIdx int, tracker *segmentNotificationTracker) error {
	var targetTurns []string
	var targetThreads []string
	for j := fromIdx; j < len(steps); j++ {
		st := steps[j]
		if st.Type == StepExpectOutbound && !st.IsClientResponse() {
			break
		}
		if st.Type != StepEmitInbound {
			continue
		}
		method := st.FrameMethod()
		switch method {
		case "turn/completed":
			var p struct {
				ThreadID string `json:"threadId"`
				Turn     struct {
					ID string `json:"id"`
				} `json:"turn"`
			}
			if json.Unmarshal(st.FrameParams(), &p) == nil && p.Turn.ID != "" {
				targetTurns = append(targetTurns, p.Turn.ID)
			}
		case "thread/started":
			var p struct {
				Thread struct {
					ID string `json:"id"`
				} `json:"thread"`
			}
			if json.Unmarshal(st.FrameParams(), &p) == nil && p.Thread.ID != "" {
				targetThreads = append(targetThreads, p.Thread.ID)
			}
		}
	}
	for _, tid := range targetThreads {
		if err := tracker.waitThreadStarted(ctx, tid); err != nil {
			return err
		}
	}
	for _, turnID := range targetTurns {
		if err := tracker.waitTurnCompleted(ctx, turnID); err != nil {
			return err
		}
	}
	return nil
}

func extractSegmentInitParams(seg Segment) *appserver.InitializeParams {
	for _, st := range seg.Steps {
		if st.Type == StepExpectOutbound && st.FrameMethod() == "initialize" {
			var p appserver.InitializeParams
			if len(st.FrameParams()) > 0 && json.Unmarshal(st.FrameParams(), &p) == nil {
				return &p
			}
		}
	}
	return nil
}

func decodeThreadStartParams(raw json.RawMessage) (protocol.ThreadStartParams, error) {
	var wire struct {
		ApprovalPolicy        *protocol.AskForApprovalWrapper `json:"approvalPolicy,omitempty"`
		ApprovalsReviewer     *protocol.ApprovalsReviewer     `json:"approvalsReviewer,omitempty"`
		BaseInstructions      *string                         `json:"baseInstructions,omitempty"`
		Config                json.RawMessage                 `json:"config,omitempty"`
		Cwd                   *string                         `json:"cwd,omitempty"`
		DeveloperInstructions *string                         `json:"developerInstructions,omitempty"`
		Ephemeral             *bool                           `json:"ephemeral,omitempty"`
		Model                 *string                         `json:"model,omitempty"`
		ModelProvider         *string                         `json:"modelProvider,omitempty"`
		Personality           *protocol.Personality           `json:"personality,omitempty"`
		Sandbox               *protocol.SandboxMode           `json:"sandbox,omitempty"`
		ServiceName           *string                         `json:"serviceName,omitempty"`
		SessionStartSource    *protocol.ThreadStartSource     `json:"sessionStartSource,omitempty"`
		ThreadSource          *protocol.ThreadSource          `json:"threadSource,omitempty"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return protocol.ThreadStartParams{}, fmt.Errorf("decode thread/start params: %w", err)
	}
	out := protocol.ThreadStartParams{
		ApprovalsReviewer:     wire.ApprovalsReviewer,
		BaseInstructions:      wire.BaseInstructions,
		Config:                wire.Config,
		Cwd:                   wire.Cwd,
		DeveloperInstructions: wire.DeveloperInstructions,
		Ephemeral:             wire.Ephemeral,
		Model:                 wire.Model,
		ModelProvider:         wire.ModelProvider,
		Personality:           wire.Personality,
		Sandbox:               wire.Sandbox,
		ServiceName:           wire.ServiceName,
		SessionStartSource:    wire.SessionStartSource,
		ThreadSource:          wire.ThreadSource,
	}
	if wire.ApprovalPolicy != nil && wire.ApprovalPolicy.Value != nil {
		v := wire.ApprovalPolicy.Value
		out.ApprovalPolicy = &v
	}
	return out, nil
}

func decodeThreadResumeParams(raw json.RawMessage) (protocol.ThreadResumeParams, error) {
	var wire struct {
		ThreadID              string                          `json:"threadId"`
		ApprovalPolicy        *protocol.AskForApprovalWrapper `json:"approvalPolicy,omitempty"`
		ApprovalsReviewer     *protocol.ApprovalsReviewer     `json:"approvalsReviewer,omitempty"`
		BaseInstructions      *string                         `json:"baseInstructions,omitempty"`
		Config                json.RawMessage                 `json:"config,omitempty"`
		Cwd                   *string                         `json:"cwd,omitempty"`
		DeveloperInstructions *string                         `json:"developerInstructions,omitempty"`
		ExcludeTurns          *bool                           `json:"excludeTurns,omitempty"`
		Model                 *string                         `json:"model,omitempty"`
		ModelProvider         *string                         `json:"modelProvider,omitempty"`
		Personality           *protocol.Personality           `json:"personality,omitempty"`
		Sandbox               *protocol.SandboxMode           `json:"sandbox,omitempty"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return protocol.ThreadResumeParams{}, fmt.Errorf("decode thread/resume params: %w", err)
	}
	out := protocol.ThreadResumeParams{
		ThreadID:              wire.ThreadID,
		ApprovalsReviewer:     wire.ApprovalsReviewer,
		BaseInstructions:      wire.BaseInstructions,
		Config:                wire.Config,
		Cwd:                   wire.Cwd,
		DeveloperInstructions: wire.DeveloperInstructions,
		ExcludeTurns:          wire.ExcludeTurns,
		Model:                 wire.Model,
		ModelProvider:         wire.ModelProvider,
		Personality:           wire.Personality,
		Sandbox:               wire.Sandbox,
	}
	if wire.ApprovalPolicy != nil && wire.ApprovalPolicy.Value != nil {
		v := wire.ApprovalPolicy.Value
		out.ApprovalPolicy = &v
	}
	return out, nil
}

func decodeThreadForkParams(raw json.RawMessage) (protocol.ThreadForkParams, error) {
	var wire struct {
		ThreadID              string                          `json:"threadId"`
		ApprovalPolicy        *protocol.AskForApprovalWrapper `json:"approvalPolicy,omitempty"`
		ApprovalsReviewer     *protocol.ApprovalsReviewer     `json:"approvalsReviewer,omitempty"`
		BaseInstructions      *string                         `json:"baseInstructions,omitempty"`
		Config                json.RawMessage                 `json:"config,omitempty"`
		Cwd                   *string                         `json:"cwd,omitempty"`
		DeveloperInstructions *string                         `json:"developerInstructions,omitempty"`
		Ephemeral             *bool                           `json:"ephemeral,omitempty"`
		ExcludeTurns          *bool                           `json:"excludeTurns,omitempty"`
		LastTurnID            *string                         `json:"lastTurnId,omitempty"`
		Model                 *string                         `json:"model,omitempty"`
		ModelProvider         *string                         `json:"modelProvider,omitempty"`
		Sandbox               *protocol.SandboxMode           `json:"sandbox,omitempty"`
		ThreadSource          *protocol.ThreadSource          `json:"threadSource,omitempty"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return protocol.ThreadForkParams{}, fmt.Errorf("decode thread/fork params: %w", err)
	}
	out := protocol.ThreadForkParams{
		ThreadID:              wire.ThreadID,
		ApprovalsReviewer:     wire.ApprovalsReviewer,
		BaseInstructions:      wire.BaseInstructions,
		Config:                wire.Config,
		Cwd:                   wire.Cwd,
		DeveloperInstructions: wire.DeveloperInstructions,
		Ephemeral:             wire.Ephemeral,
		ExcludeTurns:          wire.ExcludeTurns,
		LastTurnID:            wire.LastTurnID,
		Model:                 wire.Model,
		ModelProvider:         wire.ModelProvider,
		Sandbox:               wire.Sandbox,
		ThreadSource:          wire.ThreadSource,
	}
	if wire.ApprovalPolicy != nil && wire.ApprovalPolicy.Value != nil {
		v := wire.ApprovalPolicy.Value
		out.ApprovalPolicy = &v
	}
	return out, nil
}

type recordedApprovalEntry struct {
	label  string
	result json.RawMessage
}

type segmentApprovalQueue struct {
	mu      sync.Mutex
	entries []recordedApprovalEntry
}

func buildSegmentApprovalQueue(seg Segment) *segmentApprovalQueue {
	var q segmentApprovalQueue
	for _, st := range seg.Steps {
		if st.Type == StepExpectOutbound && st.IsClientResponse() {
			q.entries = append(q.entries, recordedApprovalEntry{
				label:  st.Label,
				result: st.FrameResult(),
			})
		}
	}
	return &q
}

func (q *segmentApprovalQueue) nextResult(expectedLabel string) (json.RawMessage, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, entry := range q.entries {
		if entry.label == "" || entry.label == expectedLabel {
			q.entries = append(q.entries[:i], q.entries[i+1:]...)
			return entry.result, nil
		}
	}
	return nil, fmt.Errorf("no recorded outbound response left for %s", expectedLabel)
}

func (q *segmentApprovalQueue) handlers(onHandled func()) protocol.ApprovalHandlers {
	return protocol.ApprovalHandlers{
		OnCommandExecutionRequestApproval: func(_ context.Context, _ protocol.CommandExecutionRequestApprovalParams) (protocol.CommandExecutionRequestApprovalResponse, error) {
			raw, err := q.nextResult("item/commandExecution/requestApproval")
			if err != nil {
				return protocol.CommandExecutionRequestApprovalResponse{}, err
			}
			var resp protocol.CommandExecutionRequestApprovalResponse
			if err := json.Unmarshal(raw, &resp); err != nil {
				return resp, err
			}
			onHandled()
			return resp, nil
		},
		OnFileChangeRequestApproval: func(_ context.Context, _ protocol.FileChangeRequestApprovalParams) (protocol.FileChangeRequestApprovalResponse, error) {
			raw, err := q.nextResult("item/fileChange/requestApproval")
			if err != nil {
				return protocol.FileChangeRequestApprovalResponse{}, err
			}
			var resp protocol.FileChangeRequestApprovalResponse
			if err := json.Unmarshal(raw, &resp); err != nil {
				return resp, err
			}
			onHandled()
			return resp, nil
		},
		OnToolRequestUserInput: func(_ context.Context, _ protocol.ToolRequestUserInputParams) (protocol.ToolRequestUserInputResponse, error) {
			raw, err := q.nextResult("item/tool/requestUserInput")
			if err != nil {
				return protocol.ToolRequestUserInputResponse{}, err
			}
			var resp protocol.ToolRequestUserInputResponse
			if err := json.Unmarshal(raw, &resp); err != nil {
				return resp, err
			}
			onHandled()
			return resp, nil
		},
		OnPermissionsRequestApproval: func(_ context.Context, _ protocol.PermissionsRequestApprovalParams) (protocol.PermissionsRequestApprovalResponse, error) {
			raw, err := q.nextResult("item/permissions/requestApproval")
			if err != nil {
				return protocol.PermissionsRequestApprovalResponse{}, err
			}
			var resp protocol.PermissionsRequestApprovalResponse
			if err := json.Unmarshal(raw, &resp); err != nil {
				return resp, err
			}
			onHandled()
			return resp, nil
		},
		OnMcpServerElicitationRequest: func(_ context.Context, _ protocol.McpServerElicitationRequestParams) (protocol.McpServerElicitationRequestResponse, error) {
			raw, err := q.nextResult("mcpServer/elicitation/request")
			if err != nil {
				return protocol.McpServerElicitationRequestResponse{}, err
			}
			var resp protocol.McpServerElicitationRequestResponse
			if err := json.Unmarshal(raw, &resp); err != nil {
				return resp, err
			}
			onHandled()
			return resp, nil
		},
		OnDynamicToolCall: func(_ context.Context, _ protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error) {
			raw, err := q.nextResult("item/tool/call")
			if err != nil {
				return protocol.DynamicToolCallResponse{}, err
			}
			var resp protocol.DynamicToolCallResponse
			if err := json.Unmarshal(raw, &resp); err != nil {
				return resp, err
			}
			onHandled()
			return resp, nil
		},
	}
}

type segmentNotificationTracker struct {
	mu             sync.Mutex
	cond           *sync.Cond
	summary        *ReplaySummary
	completedTurns map[string]bool
	startedThreads map[string]bool
}

func newSegmentNotificationTracker(summary *ReplaySummary) *segmentNotificationTracker {
	t := &segmentNotificationTracker{
		summary:        summary,
		completedTurns: make(map[string]bool),
		startedThreads: make(map[string]bool),
	}
	t.cond = sync.NewCond(&t.mu)
	return t
}

func (t *segmentNotificationTracker) incApproval() {
	t.mu.Lock()
	t.summary.ApprovalsHandled++
	t.mu.Unlock()
}

func (t *segmentNotificationTracker) note(method string) {
	t.mu.Lock()
	t.summary.NotificationsReceived[method]++
	t.mu.Unlock()
}

func (t *segmentNotificationTracker) waitTurnCompleted(ctx context.Context, turnID string) error {
	return t.waitCondition(ctx, fmt.Sprintf("turn/completed %s", turnID), func() bool {
		return t.completedTurns[turnID]
	})
}

func (t *segmentNotificationTracker) waitThreadStarted(ctx context.Context, threadID string) error {
	return t.waitCondition(ctx, fmt.Sprintf("thread/started %s", threadID), func() bool {
		return t.startedThreads[threadID]
	})
}

func (t *segmentNotificationTracker) waitCondition(ctx context.Context, desc string, pred func() bool) error {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		t.mu.Lock()
		t.cond.Broadcast()
		t.mu.Unlock()
	})
	defer stop()

	t.mu.Lock()
	defer t.mu.Unlock()
	for !pred() {
		if ctx.Err() != nil {
			_ = done
			return fmt.Errorf("waiting for %s: %w", desc, ctx.Err())
		}
		t.cond.Wait()
	}
	return nil
}

func (t *segmentNotificationTracker) attach(client *protocol.Client) []func() {
	return []func(){
		client.AddThreadStartedListener(func(n protocol.ThreadStartedNotification) {
			t.mu.Lock()
			t.summary.NotificationsReceived[protocol.NotifyThreadStarted]++
			t.startedThreads[n.Thread.ID] = true
			t.cond.Broadcast()
			t.mu.Unlock()
		}),
		client.AddTurnStartedListener(func(protocol.TurnStartedNotification) { t.note(protocol.NotifyTurnStarted) }),
		client.AddTurnCompletedListener(func(n protocol.TurnCompletedNotification) {
			t.mu.Lock()
			t.summary.NotificationsReceived[protocol.NotifyTurnCompleted]++
			t.summary.CompletedTurns = append(t.summary.CompletedTurns, n)
			t.completedTurns[n.Turn.ID] = true
			t.cond.Broadcast()
			t.mu.Unlock()
		}),
		client.AddItemStartedListener(func(protocol.ItemStartedNotification) { t.note(protocol.NotifyItemStarted) }),
		client.AddItemCompletedListener(func(n protocol.ItemCompletedNotification) {
			t.mu.Lock()
			t.summary.NotificationsReceived[protocol.NotifyItemCompleted]++
			t.summary.ItemsCompletedByType[threadItemTypeName(n.Item.Value)]++
			t.mu.Unlock()
		}),
		client.AddAgentMessageDeltaListener(func(protocol.AgentMessageDeltaNotification) { t.note(protocol.NotifyAgentMessageDelta) }),
		client.AddCommandExecutionOutputDeltaListener(func(protocol.CommandExecutionOutputDeltaNotification) {
			t.note(protocol.NotifyCommandExecutionOutputDelta)
		}),
		client.AddPlanDeltaListener(func(protocol.PlanDeltaNotification) { t.note(protocol.NotifyPlanDelta) }),
		client.AddReasoningSummaryPartAddedListener(func(protocol.ReasoningSummaryPartAddedNotification) {
			t.note(protocol.NotifyReasoningSummaryPartAdded)
		}),
		client.AddReasoningSummaryTextDeltaListener(func(protocol.ReasoningSummaryTextDeltaNotification) {
			t.note(protocol.NotifyReasoningSummaryTextDelta)
		}),
		client.AddReasoningTextDeltaListener(func(protocol.ReasoningTextDeltaNotification) { t.note(protocol.NotifyReasoningTextDelta) }),
		client.AddTurnPlanUpdatedListener(func(n protocol.TurnPlanUpdatedNotification) {
			t.mu.Lock()
			t.summary.NotificationsReceived[protocol.NotifyTurnPlanUpdated]++
			t.summary.PlanUpdates = append(t.summary.PlanUpdates, n)
			t.mu.Unlock()
		}),
		client.AddThreadTokenUsageUpdatedListener(func(protocol.ThreadTokenUsageUpdatedNotification) {
			t.note(protocol.NotifyThreadTokenUsageUpdated)
		}),
		client.AddThreadStatusChangedListener(func(protocol.ThreadStatusChangedNotification) {
			t.note(protocol.NotifyThreadStatusChanged)
		}),
		client.AddThreadNameUpdatedListener(func(protocol.ThreadNameUpdatedNotification) {
			t.note(protocol.NotifyThreadNameUpdated)
		}),
		client.AddThreadSettingsUpdatedListener(func(protocol.ThreadSettingsUpdatedNotification) {
			t.note(protocol.NotifyThreadSettingsUpdated)
		}),
		client.AddThreadRevertedListener(func(protocol.ThreadRevertedNotification) {
			t.note("thread/reverted")
		}),
		client.AddThreadGoalClearedListener(func(protocol.ThreadGoalClearedNotification) {
			t.note("thread/goal/cleared")
		}),
		client.AddModelReroutedListener(func(n protocol.ModelReroutedNotification) {
			t.mu.Lock()
			t.summary.NotificationsReceived[protocol.NotifyModelRerouted]++
			t.summary.ModelReroutes = append(t.summary.ModelReroutes, n)
			t.mu.Unlock()
		}),
		client.AddAccountUpdatedListener(func(protocol.AccountUpdatedNotification) { t.note(protocol.NotifyAccountUpdated) }),
		client.AddAccountRateLimitsUpdatedListener(func(protocol.AccountRateLimitsUpdatedNotification) {
			t.note(protocol.NotifyAccountRateLimitsUpdated)
		}),
		client.AddConfigWarningListener(func(protocol.ConfigWarningNotification) { t.note(protocol.NotifyConfigWarning) }),
		client.AddDeprecationNoticeListener(func(protocol.DeprecationNoticeNotification) { t.note(protocol.NotifyDeprecationNotice) }),
		client.AddWarningListener(func(protocol.WarningNotification) { t.note("warning") }),
		client.AddMcpServerStatusUpdatedListener(func(protocol.McpServerStatusUpdatedNotification) {
			t.note("mcpServer/startupStatus/updated")
		}),
		client.AddRemoteControlStatusChangedListener(func(protocol.RemoteControlStatusChangedNotification) {
			t.note("remoteControl/status/changed")
		}),
		client.AddServerRequestResolvedListener(func(protocol.ServerRequestResolvedNotification) {
			t.note(protocol.NotifyServerRequestResolved)
		}),
	}
}

func threadItemTypeName(item protocol.ThreadItem) string {
	switch it := item.(type) {
	case *protocol.UserMessageThreadItem:
		return "userMessage"
	case *protocol.AgentMessageThreadItem:
		return "agentMessage"
	case *protocol.ReasoningThreadItem:
		return "reasoning"
	case *protocol.PlanThreadItem:
		return "plan"
	case *protocol.CommandExecutionThreadItem:
		return "commandExecution"
	case *protocol.FileChangeThreadItem:
		return "fileChange"
	case *protocol.McpToolCallThreadItem:
		return "mcpToolCall"
	case *protocol.DynamicToolCallThreadItem:
		return "dynamicToolCall"
	case *protocol.CollabAgentToolCallThreadItem:
		return "collabAgentToolCall"
	case *protocol.SubAgentActivityThreadItem:
		return "subAgentActivity"
	case *protocol.WebSearchThreadItem:
		return "webSearch"
	case *protocol.ImageViewThreadItem:
		return "imageView"
	case *protocol.ContextCompactionThreadItem:
		return "contextCompaction"
	case *protocol.UnknownThreadItem:
		return "unknown:" + it.Type
	default:
		return fmt.Sprintf("%T", item)
	}
}
