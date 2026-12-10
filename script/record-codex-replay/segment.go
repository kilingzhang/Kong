//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/dominicnunez/codex-sdk-go/appserver/replay"
	"github.com/dominicnunez/codex-sdk-go/appserver/transport"
)

// segment is one app-server process lifetime.
type segment struct {
	rec       *recording
	cancel    context.CancelFunc
	cmd       *exec.Cmd
	proc      *appserver.Process
	stderr    *tailBuffer
	c2sW      *io.PipeWriter
	s2cR      *io.PipeReader
	wg        sync.WaitGroup
	nextID    int
	done      chan struct{}
	closeOnce sync.Once
	waitOnce  sync.Once
	waitErr   error

	mu            sync.Mutex
	turns         map[string]*turnWatch
	handlerErrors []error
	pumpErrs      []error
	gate          chan struct{}

	// named and read track, per process, which threads were already named or
	// loaded. A fresh app-server starts with both empty.
	named map[string]bool
	read  map[string]bool
}

func startSegment(ctx context.Context, r *recording) (*segment, error) {
	segCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(segCtx, r.cfg.CodexBin, "app-server", "--listen", "stdio://")
	cmd.Dir = r.workspace
	cmd.Env = childEnv(r.cfg.CodexHome, r.isolatedHome, r.cfg.KeepEnv)
	stderrTail := &tailBuffer{limit: 8 << 10}
	cmd.Stderr = stderrTail

	childStdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	childStdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start codex app-server: %w", err)
	}
	s := &segment{
		rec:    r,
		cancel: cancel,
		cmd:    cmd,
		stderr: stderrTail,
		c2sW:   c2sW,
		s2cR:   s2cR,
		done:   make(chan struct{}),
		turns:  make(map[string]*turnWatch),
		named:  make(map[string]bool),
		read:   make(map[string]bool),
	}
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.recordPumpError(pumpNDJSON(c2sR, childStdin, replay.StepExpectOutbound, r.tap))
		_ = childStdin.Close()
	}()
	go func() {
		defer s.wg.Done()
		s.recordPumpError(pumpNDJSON(childStdout, s2cW, replay.StepEmitInbound, r.tap))
		_ = s2cW.Close()
	}()

	tr := transport.NewStdioTransport(s2cR, c2sW)
	proc, err := appserver.NewProcessFromTransport(tr, initializeParams(r.promptMode()),
		protocol.WithHandlerErrorCallback(s.onHandlerError))
	if err != nil {
		_ = s.abort()
		return nil, fmt.Errorf("connect to codex app-server: %w", err)
	}
	s.proc = proc
	s.listen()
	proc.Client.SetApprovalHandlers(s.approvalHandlers())

	resp, err := proc.Initialize(ctx)
	if err == nil {
		err = s.configRead(ctx)
	}
	if decodeErr := s.firstHandlerError(); err == nil && decodeErr != nil {
		err = decodeErr
	}
	if err != nil {
		_ = s.abort()
		return nil, fmt.Errorf("start codex app-server session: %w", err)
	}
	r.noteVersion("", resp.UserAgent)
	return s, nil
}

func (s *segment) listen() {
	client := s.proc.Client
	client.AddTurnStartedListener(func(n protocol.TurnStartedNotification) {
		s.watch(n.Turn.ID).markStarted()
	})
	client.AddTurnCompletedListener(func(n protocol.TurnCompletedNotification) {
		s.watch(n.Turn.ID).markCompleted()
	})
	client.AddItemStartedListener(func(n protocol.ItemStartedNotification) {
		item, ok := n.Item.Value.(*protocol.CommandExecutionThreadItem)
		if !ok {
			return
		}
		watch := s.watch(n.TurnID)
		if item.ProcessId != nil && *item.ProcessId != "" {
			watch.setRunning(item.ID, *item.ProcessId)
		}
		watch.markCommand()
	})
	client.AddItemCompletedListener(func(n protocol.ItemCompletedNotification) {
		if item, ok := n.Item.Value.(*protocol.CommandExecutionThreadItem); ok {
			s.watch(n.TurnID).clearRunning(item.ID)
		}
	})
}

// exit closes stdin and waits for the app-server to shut down on its own.
func (s *segment) exit() error {
	_ = s.c2sW.Close()
	if !s.waitForPumps(segmentExitGrace) {
		return errors.New("codex app-server did not exit after its stdin closed")
	}
	return s.finish(nil)
}

// abort kills the app-server. It is the fallback for failed recordings.
func (s *segment) abort() error {
	s.cancel()
	_ = s.c2sW.Close()
	_ = s.s2cR.Close()
	s.waitForPumps(segmentExitGrace)
	return s.finish(errors.New("codex app-server was aborted"))
}

func (s *segment) waitForPumps(grace time.Duration) bool {
	finished := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
		return true
	case <-time.After(grace):
		s.cancel()
		<-finished
		return false
	}
}

// finish releases pending approvals, collects pump errors, and reaps the
// process exactly once. A clean exit requires exit code 0.
func (s *segment) finish(cause error) error {
	s.closeOnce.Do(func() { close(s.done) })
	if s.proc != nil {
		_ = s.proc.Close()
	}
	_ = s.s2cR.Close()
	s.wg.Wait()
	errs := append([]error{cause}, s.pendingPumpErrors()...)
	s.waitOnce.Do(func() { s.waitErr = s.cmd.Wait() })
	if cause == nil && s.waitErr != nil {
		errs = append(errs, fmt.Errorf("codex app-server exited with error: %w\n%s", s.waitErr, s.stderr.String()))
	}
	return errors.Join(errs...)
}

// configRead rereads the config through this process, so it also works while
// the segment is still starting and is not yet the recording's active one.
func (s *segment) configRead(ctx context.Context) error {
	return s.request(ctx, "config/read", map[string]any{"cwd": s.rec.workspace, "includeLayers": false}, nil)
}

func (s *segment) watch(turnID string) *turnWatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	watch, ok := s.turns[turnID]
	if !ok {
		watch = newTurnWatch()
		s.turns[turnID] = watch
	}
	return watch
}

func (s *segment) recordPumpError(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	s.pumpErrs = append(s.pumpErrs, err)
	s.mu.Unlock()
}

func (s *segment) pendingPumpErrors() []error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]error(nil), s.pumpErrs...)
}

// onHandlerError records SDK decode failures. A frame the SDK cannot read
// would otherwise only be discovered later by the offline replay, so recording
// stops at the first one.
func (s *segment) onHandlerError(method string, err error) {
	s.mu.Lock()
	s.handlerErrors = append(s.handlerErrors, fmt.Errorf("the SDK cannot decode %s frames: %w", method, err))
	s.mu.Unlock()
}

func (s *segment) firstHandlerError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.handlerErrors) == 0 {
		return nil
	}
	return s.handlerErrors[0]
}

// holdApprovals keeps approvals waiting while a steered turn receives its steer.
func (s *segment) holdApprovals() {
	s.mu.Lock()
	s.gate = make(chan struct{})
	s.mu.Unlock()
}

func (s *segment) releaseApprovals() {
	s.mu.Lock()
	if s.gate != nil {
		close(s.gate)
		s.gate = nil
	}
	s.mu.Unlock()
}

func (s *segment) awaitApprovalGate(ctx context.Context) error {
	s.mu.Lock()
	gate := s.gate
	s.mu.Unlock()
	if gate == nil {
		return nil
	}
	select {
	case <-gate:
		return nil
	case <-s.done:
		return errors.New("the app-server session ended with an approval pending")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// request sends one raw JSON-RPC request. Building params as plain JSON keeps
// the recorded wire shape identical to the existing fixtures; the SDK's own
// struct encoding is exercised separately by the offline replay.
func (s *segment) request(ctx context.Context, method string, params map[string]any, out any) error {
	if err := s.firstHandlerError(); err != nil {
		return err
	}
	s.mu.Lock()
	s.nextID++
	id := fmt.Sprintf("rec-%d", s.nextID)
	s.mu.Unlock()
	frame, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: marshal params: %w", method, err)
	}
	resp, err := s.proc.Client.Send(ctx, protocol.Request{
		ID:     protocol.RequestID{Value: id},
		Method: method,
		Params: frame,
	})
	if err != nil {
		if decodeErr := s.firstHandlerError(); decodeErr != nil {
			return fmt.Errorf("%s: %w", method, decodeErr)
		}
		return fmt.Errorf("%s: %w", method, err)
	}
	if out == nil || len(resp.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(resp.Result, out); err != nil {
		return fmt.Errorf("%s: decode result: %w", method, err)
	}
	return nil
}

// approvalHandlers answers server requests the way the T3 recorder does, so a
// re-recording captures the same server behavior for the same decisions.
func (s *segment) approvalHandlers() protocol.ApprovalHandlers {
	awaitGate := s.awaitApprovalGate
	return protocol.ApprovalHandlers{
		OnApplyPatchApproval: func(ctx context.Context, _ protocol.ApplyPatchApprovalParams) (protocol.ApplyPatchApprovalResponse, error) {
			if err := awaitGate(ctx); err != nil {
				return protocol.ApplyPatchApprovalResponse{}, err
			}
			return protocol.ApplyPatchApprovalResponse{
				Decision: protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionApproved},
			}, nil
		},
		OnExecCommandApproval: func(ctx context.Context, _ protocol.ExecCommandApprovalParams) (protocol.ExecCommandApprovalResponse, error) {
			if err := awaitGate(ctx); err != nil {
				return protocol.ExecCommandApprovalResponse{}, err
			}
			return protocol.ExecCommandApprovalResponse{
				Decision: protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionApproved},
			}, nil
		},
		OnCommandExecutionRequestApproval: func(ctx context.Context, _ protocol.CommandExecutionRequestApprovalParams) (protocol.CommandExecutionRequestApprovalResponse, error) {
			if err := awaitGate(ctx); err != nil {
				return protocol.CommandExecutionRequestApprovalResponse{}, err
			}
			return protocol.CommandExecutionRequestApprovalResponse{
				Decision: protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAccept},
			}, nil
		},
		OnFileChangeRequestApproval: func(ctx context.Context, _ protocol.FileChangeRequestApprovalParams) (protocol.FileChangeRequestApprovalResponse, error) {
			if err := awaitGate(ctx); err != nil {
				return protocol.FileChangeRequestApprovalResponse{}, err
			}
			return protocol.FileChangeRequestApprovalResponse{
				Decision: protocol.FileChangeApprovalDecisionAccept,
			}, nil
		},
		OnPermissionsRequestApproval: func(ctx context.Context, params protocol.PermissionsRequestApprovalParams) (protocol.PermissionsRequestApprovalResponse, error) {
			if err := awaitGate(ctx); err != nil {
				return protocol.PermissionsRequestApprovalResponse{}, err
			}
			scope := protocol.PermissionGrantScopeTurn
			return protocol.PermissionsRequestApprovalResponse{
				Permissions: protocol.GrantedPermissionProfile{
					FileSystem: params.Permissions.FileSystem,
					Network:    params.Permissions.Network,
				},
				Scope: &scope,
			}, nil
		},
		OnToolRequestUserInput: func(ctx context.Context, params protocol.ToolRequestUserInputParams) (protocol.ToolRequestUserInputResponse, error) {
			if err := awaitGate(ctx); err != nil {
				return protocol.ToolRequestUserInputResponse{}, err
			}
			answers := make(map[string]protocol.ToolRequestUserInputAnswer, len(params.Questions))
			for _, q := range params.Questions {
				answer := "ok"
				if q.Options != nil && len(*q.Options) > 0 {
					answer = (*q.Options)[0].Label
				}
				answers[q.ID] = protocol.ToolRequestUserInputAnswer{Answers: []string{answer}}
			}
			return protocol.ToolRequestUserInputResponse{Answers: answers}, nil
		},
		OnMcpServerElicitationRequest: func(ctx context.Context, _ protocol.McpServerElicitationRequestParams) (protocol.McpServerElicitationRequestResponse, error) {
			if err := awaitGate(ctx); err != nil {
				return protocol.McpServerElicitationRequestResponse{}, err
			}
			return protocol.McpServerElicitationRequestResponse{
				Action: protocol.McpServerElicitationActionAccept,
			}, nil
		},
		OnDynamicToolCall: func(ctx context.Context, params protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error) {
			if err := awaitGate(ctx); err != nil {
				return protocol.DynamicToolCallResponse{}, err
			}
			return protocol.DynamicToolCallResponse{
				Success: false,
				ContentItems: []protocol.DynamicToolCallOutputContentItemWrapper{{
					Value: &protocol.InputTextDynamicToolCallOutputContentItem{
						Text: "Replay dynamic tool handler did not execute external tool: " + params.Tool,
					},
				}},
			}, nil
		},
	}
}
