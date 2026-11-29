package replay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/transport"
)

// PeerStats summarizes inbound emissions, interrupts, permission decisions, and any mismatch
// observed while executing a recorded segment through Peer.
type PeerStats struct {
	EmittedInbound    int
	ResultFrames      int
	InterruptsSeen    int
	ApprovalResponses []RecordedPermission
	MismatchErr       error
}

// Peer emulates the Claude Code CLI side of an NDJSON session from recorded Segment expectations.
type Peer struct {
	mu               sync.Mutex
	seg              *Segment
	sessionID        string
	cursor           int
	outW             *io.PipeWriter
	inR              *io.PipeReader
	errW             *io.PipeWriter
	uuidMap          map[string]string
	waitingPermID    string
	expectedBehavior string
	permSeq          int
	lastPermTool     string
	readyToInterrupt chan struct{}
	doneCh           chan struct{}
	closed           bool
	stats            PeerStats
}

// NewSegmentPeer creates an in-memory replay Peer bound to seg.
func NewSegmentPeer(seg *Segment, fallbackSessionID string) *Peer {
	return &Peer{
		seg:              seg,
		sessionID:        SegmentSessionID(seg, fallbackSessionID),
		uuidMap:          make(map[string]string),
		readyToInterrupt: make(chan struct{}, 8),
		doneCh:           make(chan struct{}),
	}
}

// ProcessFactory returns a transport.ProcessFactory wiring stdin/stdout/stderr pipes to this Peer.
func (p *Peer) ProcessFactory() transport.ProcessFactory {
	return func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		errR, errW := io.Pipe()

		p.mu.Lock()
		if p.seg == nil {
			p.mu.Unlock()
			_ = inW.Close()
			_ = outW.Close()
			_ = errW.Close()
			return transport.ProcessPipes{}, errors.New("unexpected process spawn without segment")
		}
		p.outW = outW
		p.inR = inR
		p.errW = errW
		p.mu.Unlock()

		go p.serveLoop(inR, outW, errW)

		return transport.ProcessPipes{
			PID:    99002,
			Stdin:  inW,
			Stdout: outR,
			Stderr: errR,
			Wait: func() error {
				<-p.doneCh
				return nil
			},
			Kill: func() error {
				_ = inW.Close()
				_ = outW.Close()
				return nil
			},
		}, nil
	}
}

// NewForkPeerFactory returns a single-use ProcessFactory simulating a `--fork-session` process
// returning forkedSessionID in its `initialize` control_response.
func NewForkPeerFactory(forkedSessionID string) transport.ProcessFactory {
	return func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		errR, errW := io.Pipe()
		done := make(chan struct{})

		go func() {
			defer close(done)
			defer outW.Close()
			defer errW.Close()
			sc := bufio.NewScanner(inR)
			sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			for sc.Scan() {
				var env struct {
					Type      string `json:"type"`
					RequestID string `json:"request_id"`
				}
				if json.Unmarshal(sc.Bytes(), &env) == nil && env.Type == "control_request" {
					b, _ := json.Marshal(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"request_id": env.RequestID,
							"subtype":    "success",
							"response":   map[string]any{"session_id": forkedSessionID},
						},
					})
					_, _ = outW.Write(append(b, '\n'))
				}
			}
		}()

		return transport.ProcessPipes{
			PID:    99001,
			Stdin:  inW,
			Stdout: outR,
			Stderr: errR,
			Wait:   func() error { <-done; return nil },
			Kill:   func() error { _ = inW.Close(); _ = outW.Close(); return nil },
		}, nil
	}
}

// ReadyToInterrupt signals when the transcript has reached a recorded `query.interrupt` expectation.
func (p *Peer) ReadyToInterrupt() <-chan struct{} {
	return p.readyToInterrupt
}

// WaitPromptBoundary waits until the Peer cursor pauses at the next `prompt.offer` expectation.
func (p *Peer) WaitPromptBoundary(ctx context.Context) error {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		atPrompt := p.cursor < len(p.seg.Entries) &&
			p.seg.Entries[p.cursor].Type == "expect_outbound" &&
			FrameType(p.seg.Entries[p.cursor].Frame) == "prompt.offer"
		p.mu.Unlock()
		if atPrompt {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	return errors.New("timed out waiting for prompt boundary")
}

// WaitDrained waits up to 3s for all segment entries to be emitted/consumed.
func (p *Peer) WaitDrained(ctx context.Context) error {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		rem := len(p.seg.Entries) - p.cursor
		p.mu.Unlock()
		if rem == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	p.mu.Lock()
	rem := len(p.seg.Entries) - p.cursor
	p.mu.Unlock()
	if rem == 0 {
		return nil
	}
	return fmt.Errorf("replay peer still has %d unconsumed entries", rem)
}

// Stats returns a snapshot of observed counts, approval responses, and any mismatch error.
func (p *Peer) Stats() PeerStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	cp := p.stats
	cp.ApprovalResponses = append([]RecordedPermission(nil), p.stats.ApprovalResponses...)
	return cp
}

func (p *Peer) serveLoop(inR *io.PipeReader, outW, errW *io.PipeWriter) {
	defer close(p.doneCh)
	defer func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		_ = outW.Close()
		_ = errW.Close()
	}()
	sc := bufio.NewScanner(inR)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		p.handleClientLine(sc.Bytes())
	}
}

func (p *Peer) emitRaw(raw []byte) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	rewritten := rewriteUUIDs(raw, p.uuidMap)
	w := p.outW
	p.mu.Unlock()
	if w != nil {
		_, _ = w.Write(append(rewritten, '\n'))
	}
}

func (p *Peer) emitJSON(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	p.emitRaw(b)
}

func rewriteUUIDs(raw []byte, uuidMap map[string]string) []byte {
	if len(uuidMap) == 0 {
		return raw
	}
	s := string(raw)
	changed := false
	for oldUUID, newUUID := range uuidMap {
		if oldUUID != "" && newUUID != "" && oldUUID != newUUID && strings.Contains(s, oldUUID) {
			s = strings.ReplaceAll(s, oldUUID, newUUID)
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return []byte(s)
}

func (p *Peer) advanceLocked() {
	for p.cursor < len(p.seg.Entries) {
		e := p.seg.Entries[p.cursor]
		ft := FrameType(e.Frame)
		switch {
		case e.Type == "expect_outbound" && ft == "prompt.offer":
			return
		case e.Type == "expect_outbound" && ft == "query.interrupt":
			select {
			case p.readyToInterrupt <- struct{}{}:
			default:
			}
			return
		case e.Type == "expect_outbound" && ft == "permission.response":
			return
		case e.Type == "expect_outbound" && ft == "subagent.lookup":
			p.cursor++
		case e.Type == "emit_inbound" && ft == "subagent.found":
			p.cursor++
		case e.Type == "emit_inbound" && ft == "permission.request":
			p.cursor++
			p.permSeq++
			reqID := fmt.Sprintf("replay-perm-%d", p.permSeq)
			ctrlReq, toolName := translatePermissionRequestToCLI(reqID, e.Frame)
			p.waitingPermID = reqID
			p.lastPermTool = toolName
			p.expectedBehavior = ""
			if p.cursor < len(p.seg.Entries) && p.seg.Entries[p.cursor].Type == "expect_outbound" && FrameType(p.seg.Entries[p.cursor].Frame) == "permission.response" {
				var exp struct {
					Result struct {
						Behavior string `json:"behavior"`
					} `json:"result"`
				}
				_ = json.Unmarshal(p.seg.Entries[p.cursor].Frame, &exp)
				p.expectedBehavior = strings.ToLower(strings.TrimSpace(exp.Result.Behavior))
			}
			p.mu.Unlock()
			p.emitJSON(ctrlReq)
			p.mu.Lock()
			return
		case e.Type == "emit_inbound":
			p.cursor++
			p.stats.EmittedInbound++
			if ft == "result" {
				p.stats.ResultFrames++
			}
			frameCopy := append([]byte(nil), e.Frame...)
			p.mu.Unlock()
			p.emitRaw(frameCopy)
			p.mu.Lock()
		default:
			p.cursor++
		}
	}
}

func translatePermissionRequestToCLI(reqID string, raw json.RawMessage) (map[string]any, string) {
	var f struct {
		ToolName string          `json:"toolName"`
		Input    json.RawMessage `json:"input"`
		Options  struct {
			Suggestions    json.RawMessage `json:"suggestions,omitempty"`
			BlockedPath    string          `json:"blockedPath,omitempty"`
			DecisionReason string          `json:"decisionReason,omitempty"`
			Title          string          `json:"title,omitempty"`
			Description    string          `json:"description,omitempty"`
			ToolUseID      string          `json:"toolUseID,omitempty"`
		} `json:"options"`
	}
	_ = json.Unmarshal(raw, &f)
	req := map[string]any{
		"subtype":     protocol.ControlSubtypeCanUseTool,
		"tool_name":   f.ToolName,
		"input":       f.Input,
		"tool_use_id": f.Options.ToolUseID,
	}
	if f.Options.DecisionReason != "" {
		req["decision_reason"] = f.Options.DecisionReason
	}
	if f.Options.Title != "" {
		req["title"] = f.Options.Title
	}
	if f.Options.Description != "" {
		req["description"] = f.Options.Description
	}
	if f.Options.BlockedPath != "" {
		req["blocked_path"] = f.Options.BlockedPath
	}
	if len(f.Options.Suggestions) > 0 {
		req["permission_suggestions"] = f.Options.Suggestions
	}
	return map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    req,
	}, f.ToolName
}

func (p *Peer) handleClientLine(raw []byte) {
	var env struct {
		Type      string          `json:"type"`
		RequestID string          `json:"request_id"`
		UUID      string          `json:"uuid"`
		Request   json.RawMessage `json:"request"`
		Response  struct {
			RequestID string          `json:"request_id"`
			Subtype   string          `json:"subtype"`
			Response  json.RawMessage `json:"response"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return
	}
	switch env.Type {
	case "control_request":
		var req struct {
			Subtype string `json:"subtype"`
		}
		_ = json.Unmarshal(env.Request, &req)
		respPayload := map[string]any{"ok": true}
		if req.Subtype == protocol.ControlSubtypeInitialize {
			respPayload = map[string]any{"session_id": p.sessionID}
		} else if req.Subtype == protocol.ControlSubtypeMCPServerStatus {
			respPayload = map[string]any{"mcpServers": []map[string]any{}}
		}
		p.emitJSON(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"request_id": env.RequestID,
				"subtype":    "success",
				"response":   respPayload,
			},
		})
		if req.Subtype == protocol.ControlSubtypeInitialize {
			p.mu.Lock()
			p.advanceLocked()
			p.mu.Unlock()
		}
		if req.Subtype == protocol.ControlSubtypeInterrupt {
			p.mu.Lock()
			if p.cursor < len(p.seg.Entries) && p.seg.Entries[p.cursor].Type == "expect_outbound" && FrameType(p.seg.Entries[p.cursor].Frame) == "query.interrupt" {
				p.cursor++
			}
			p.stats.InterruptsSeen++
			p.advanceLocked()
			atEnd := p.cursor >= len(p.seg.Entries)
			w := p.outW
			p.mu.Unlock()
			if atEnd && w != nil {
				_ = w.Close()
			}
		}
	case "control_response":
		p.mu.Lock()
		if p.waitingPermID != "" && env.Response.RequestID == p.waitingPermID {
			var body struct {
				Behavior string `json:"behavior"`
			}
			_ = json.Unmarshal(env.Response.Response, &body)
			gotBehavior := strings.ToLower(strings.TrimSpace(body.Behavior))
			if p.expectedBehavior != "" && gotBehavior != p.expectedBehavior {
				p.stats.MismatchErr = fmt.Errorf("permission behavior mismatch for %s: got %q, want %q", p.lastPermTool, gotBehavior, p.expectedBehavior)
			}
			p.stats.ApprovalResponses = append(p.stats.ApprovalResponses, RecordedPermission{
				ToolName: p.lastPermTool,
				Behavior: gotBehavior,
			})
			p.waitingPermID = ""
			p.expectedBehavior = ""
			if p.cursor < len(p.seg.Entries) && p.seg.Entries[p.cursor].Type == "expect_outbound" && FrameType(p.seg.Entries[p.cursor].Frame) == "permission.response" {
				p.cursor++
			}
			p.advanceLocked()
		}
		p.mu.Unlock()
	case "user":
		p.mu.Lock()
		if p.cursor < len(p.seg.Entries) && p.seg.Entries[p.cursor].Type == "expect_outbound" && FrameType(p.seg.Entries[p.cursor].Frame) == "prompt.offer" {
			offer := ParsePromptOffer(p.seg.Entries[p.cursor].Frame)
			if offer.RecordedUUID != "" && strings.TrimSpace(env.UUID) != "" {
				p.uuidMap[offer.RecordedUUID] = strings.TrimSpace(env.UUID)
			}
			p.cursor++
			p.advanceLocked()
		}
		p.mu.Unlock()
	}
}
