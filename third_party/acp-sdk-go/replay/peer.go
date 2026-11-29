package replay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/kilingzhang/acp-sdk-go/transport"
)

// PeerOptions configures an in-memory ACP JSON-RPC replay peer backing a recorded Segment.
type PeerOptions struct {
	// AllowSkipAuxiliaryOutbound skips optional teardown/setup steps such as session/set_mode,
	// session/set_mcp_servers, or session/close when caller behavior diverges slightly from recording.
	AllowSkipAuxiliaryOutbound bool

	// KeepAliveAfterSteps keeps the stdout pipe open after consuming all recorded steps.
	KeepAliveAfterSteps bool
}

// RecordedOutbound captures an outbound JSON-RPC call seen by Peer during replay.
type RecordedOutbound struct {
	Method string
	Params json.RawMessage
}

// Peer emulates the ACP backend process side of a recorded Segment over stdio pipes.
type Peer struct {
	opts    PeerOptions
	seg     Segment
	c2sR    *io.PipeReader
	c2sW    *io.PipeWriter
	s2cR    *io.PipeReader
	s2cW    *io.PipeWriter
	loopWG  sync.WaitGroup
	closeMu sync.Mutex
	closed  bool

	mu                    sync.Mutex
	cursor                int
	done                  bool
	doneCh                chan struct{}
	readyCancelCh         chan struct{}
	spawns                []transport.SpawnSpec
	recorded              []RecordedOutbound
	skippedReqIDs         map[string]bool
	idRemap               map[string]json.RawMessage
	pendingServerRequests map[string]string
	protocolErrors        []error
}

// NewSegmentPeer creates an in-memory replay Peer connected to seg.
func NewSegmentPeer(seg Segment, opts PeerOptions) *Peer {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	return &Peer{
		opts:                  opts,
		seg:                   seg,
		c2sR:                  c2sR,
		c2sW:                  c2sW,
		s2cR:                  s2cR,
		s2cW:                  s2cW,
		doneCh:                make(chan struct{}),
		readyCancelCh:         make(chan struct{}, 4),
		skippedReqIDs:         make(map[string]bool),
		idRemap:               make(map[string]json.RawMessage),
		pendingServerRequests: make(map[string]string),
	}
}

// Factory returns a transport.Factory wiring one ACP Client/Driver session to this Peer.
func (p *Peer) Factory() transport.Factory {
	return func(_ context.Context, spec transport.SpawnSpec) (transport.StdioPipes, error) {
		p.mu.Lock()
		p.spawns = append(p.spawns, spec)
		p.mu.Unlock()

		p.loopWG.Add(1)
		go p.serveOutbound()

		return transport.StdioPipes{
			PID:    99100 + p.seg.Index,
			Stdin:  p.c2sW,
			Stdout: p.s2cR,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait: func() error {
				<-p.doneCh
				return nil
			},
			Kill: func() error {
				return p.Close()
			},
		}, nil
	}
}

// ReadyForCancel signals when the replay cursor pauses on a recorded `session/cancel` step.
func (p *Peer) ReadyForCancel() <-chan struct{} {
	return p.readyCancelCh
}

// Spawns returns every transport.SpawnSpec captured by Factory.
func (p *Peer) Spawns() []transport.SpawnSpec {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]transport.SpawnSpec(nil), p.spawns...)
}

// Recorded returns outbound JSON-RPC methods received from the client.
func (p *Peer) Recorded() []RecordedOutbound {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]RecordedOutbound(nil), p.recorded...)
}

// ProtocolErrors returns any step-matching or framing errors recorded during replay.
func (p *Peer) ProtocolErrors() []error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]error(nil), p.protocolErrors...)
}

// RemainingSteps reports how many recorded steps remain unconsumed.
func (p *Peer) RemainingSteps() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cursor >= len(p.seg.Steps) {
		return 0
	}
	return len(p.seg.Steps) - p.cursor
}

// WaitDone waits until all recorded steps are consumed or ctx expires.
func (p *Peer) WaitDone(ctx context.Context) error {
	select {
	case <-p.doneCh:
		return errors.Join(p.ProtocolErrors()...)
	case <-ctx.Done():
		return fmt.Errorf("wait ACP replay segment done (remaining=%d): %w", p.RemainingSteps(), ctx.Err())
	}
}

// Close closes the in-memory pipes and waits for background reader completion.
func (p *Peer) Close() error {
	p.closeMu.Lock()
	if p.closed {
		p.closeMu.Unlock()
		p.loopWG.Wait()
		return nil
	}
	p.closed = true
	p.closeMu.Unlock()

	_ = p.s2cW.Close()
	_ = p.c2sR.Close()
	_ = p.c2sW.Close()
	_ = p.s2cR.Close()
	p.loopWG.Wait()
	return nil
}

func (p *Peer) recordProtocolError(err error) {
	if err == nil {
		return
	}
	p.mu.Lock()
	p.protocolErrors = append(p.protocolErrors, err)
	p.mu.Unlock()
}

func (p *Peer) serveOutbound() {
	defer p.loopWG.Done()

	p.mu.Lock()
	if err := p.emitReadyInboundLocked(); err != nil {
		p.mu.Unlock()
		p.recordProtocolError(err)
		return
	}
	p.mu.Unlock()

	reader := bufio.NewReaderSize(p.c2sR, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			if hErr := p.handleOutboundLine(trimmed); hErr != nil {
				p.recordProtocolError(hErr)
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
				p.recordProtocolError(fmt.Errorf("read outbound line: %w", err))
			}
			p.mu.Lock()
			if !p.done && p.opts.AllowSkipAuxiliaryOutbound {
				p.skipTrailingAuxiliaryLocked()
			}
			_ = p.s2cW.Close()
			p.mu.Unlock()
			return
		}
	}
}

func (p *Peer) skipTrailingAuxiliaryLocked() {
	for p.cursor < len(p.seg.Steps) {
		st := p.seg.Steps[p.cursor]
		if st.Type == StepExpectOutbound && p.isSkippableMethod(st.FrameMethod()) {
			if recIDKey, _, ok := st.FrameIDKey(); ok {
				p.skippedReqIDs[recIDKey] = true
			}
			p.cursor++
			continue
		}
		if st.Type == StepEmitInbound {
			idKey, _, hasID := extractFrameID(st.Frame)
			if hasID && p.skippedReqIDs[idKey] {
				delete(p.skippedReqIDs, idKey)
				p.cursor++
				continue
			}
		}
		break
	}
	if p.cursor >= len(p.seg.Steps) && !p.done {
		p.done = true
		close(p.doneCh)
		if !p.opts.KeepAliveAfterSteps {
			_ = p.s2cW.Close()
		}
	}
}

func (p *Peer) handleOutboundLine(raw []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("invalid outbound JSON frame %q: %w", string(raw), err)
	}

	var outMethod string
	if mRaw, ok := obj["method"]; ok {
		_ = json.Unmarshal(mRaw, &outMethod)
	}
	outIDKey, outIDRaw, hasOutID := extractFrameID(raw)
	isResp := outMethod == "" && hasOutID && (len(obj["result"]) > 0 || len(obj["error"]) > 0)

	p.mu.Lock()
	defer p.mu.Unlock()

	if outMethod != "" {
		p.recorded = append(p.recorded, RecordedOutbound{
			Method: outMethod,
			Params: append(json.RawMessage(nil), obj["params"]...),
		})
	}

	if err := p.emitReadyInboundLocked(); err != nil {
		return err
	}

	if p.opts.AllowSkipAuxiliaryOutbound && outMethod != "" {
		for p.cursor < len(p.seg.Steps) {
			st := p.seg.Steps[p.cursor]
			if st.Type == StepEmitInbound {
				idKey, _, hasID := extractFrameID(st.Frame)
				if hasID && p.skippedReqIDs[idKey] {
					delete(p.skippedReqIDs, idKey)
					p.cursor++
					continue
				}
				if err := p.emitSingleInboundLocked(st); err != nil {
					return err
				}
				p.cursor++
				continue
			}
			if st.Type != StepExpectOutbound {
				break
			}
			recMethod := st.FrameMethod()
			if recMethod == outMethod || !p.isSkippableMethod(recMethod) {
				break
			}
			if recIDKey, _, ok := st.FrameIDKey(); ok {
				p.skippedReqIDs[recIDKey] = true
			}
			p.cursor++
		}
	}

	if p.cursor >= len(p.seg.Steps) {
		if p.opts.AllowSkipAuxiliaryOutbound && outMethod == "session/close" && hasOutID {
			respBytes, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      outIDRaw,
				"result":  map[string]any{},
			})
			_, _ = p.s2cW.Write(append(respBytes, '\n'))
			return nil
		}
		return fmt.Errorf("unexpected outbound frame %q after transcript end (isResp=%v)", outMethod, isResp)
	}

	st := p.seg.Steps[p.cursor]
	if st.Type != StepExpectOutbound {
		return fmt.Errorf("step %d: expected %s, got step type %s", p.cursor, outMethod, st.Type)
	}

	if isResp {
		if !st.IsClientResponse() {
			return fmt.Errorf("step %d: received client response for id=%s, but expected outbound method %q", p.cursor, outIDKey, st.FrameMethod())
		}
		delete(p.pendingServerRequests, outIDKey)
	} else {
		recMethod := st.FrameMethod()
		if recMethod != outMethod {
			return fmt.Errorf("step %d: expected outbound method %q, got %q", p.cursor, recMethod, outMethod)
		}
		if recIDKey, _, ok := st.FrameIDKey(); ok && hasOutID {
			p.idRemap[recIDKey] = append(json.RawMessage(nil), outIDRaw...)
		}
	}

	p.cursor++
	return p.emitReadyInboundLocked()
}

func (p *Peer) isSkippableMethod(method string) bool {
	switch method {
	case "session/set_mode", "session/set_mcp_servers", "session/close":
		return true
	default:
		return false
	}
}

func (p *Peer) emitReadyInboundLocked() error {
	for p.cursor < len(p.seg.Steps) {
		st := p.seg.Steps[p.cursor]
		if st.Type != StepEmitInbound {
			break
		}
		if err := p.emitSingleInboundLocked(st); err != nil {
			return err
		}
		p.cursor++
	}
	if p.cursor < len(p.seg.Steps) {
		st := p.seg.Steps[p.cursor]
		if st.Type == StepExpectOutbound && st.FrameMethod() == "session/cancel" {
			select {
			case p.readyCancelCh <- struct{}{}:
			default:
			}
		}
	}
	if p.cursor >= len(p.seg.Steps) && !p.done {
		p.done = true
		close(p.doneCh)
		if !p.opts.KeepAliveAfterSteps {
			_ = p.s2cW.Close()
		}
	}
	return nil
}

func (p *Peer) emitSingleInboundLocked(st StepEntry) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(st.Frame, &obj); err != nil {
		return fmt.Errorf("step %d (%s): decode inbound frame: %w", p.cursor, st.Label, err)
	}

	methodRaw, hasMethod := obj["method"]
	idKey, _, hasID := extractFrameID(st.Frame)
	isRPCResponse := !hasMethod && hasID && (len(obj["result"]) > 0 || len(obj["error"]) > 0)

	if isRPCResponse && p.skippedReqIDs[idKey] {
		delete(p.skippedReqIDs, idKey)
		return nil
	}

	if hasMethod && hasID {
		var method string
		_ = json.Unmarshal(methodRaw, &method)
		p.pendingServerRequests[idKey] = method
	}

	frameBytes := st.Frame
	if isRPCResponse {
		if mappedID, ok := p.idRemap[idKey]; ok {
			obj["id"] = mappedID
			rebuilt, err := json.Marshal(obj)
			if err != nil {
				return fmt.Errorf("remap response id: %w", err)
			}
			frameBytes = rebuilt
		}
	}

	if _, err := p.s2cW.Write(append(frameBytes, '\n')); err != nil {
		if errors.Is(err, io.ErrClosedPipe) {
			return nil
		}
		return fmt.Errorf("write inbound frame %s: %w", st.Label, err)
	}
	return nil
}
