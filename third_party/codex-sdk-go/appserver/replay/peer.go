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

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/dominicnunez/codex-sdk-go/appserver/transport"
)

// PeerOptions configures a replay stdio peer backing a codex-sdk-go Client/Process.
type PeerOptions struct {
	// AllowSkipAuxiliaryOutbound permits higher-level drivers (such as Kong's thin
	// adapter) to omit recorder-only config/read and thread/name/set calls, synthesize
	// child thread/read metadata lookups, answer account/read and model/list rereads
	// made after account/updated, and remap JSON-RPC request IDs.
	AllowSkipAuxiliaryOutbound bool

	// AllowSkipTerminateBackground automatically bypasses thread/backgroundTerminals/terminate
	// steps when AllowSkipAuxiliaryOutbound is enabled and the caller uses OS reaping instead.
	AllowSkipTerminateBackground bool

	// InitParams overrides the initialize handshake parameters configured on Process.
	InitParams *appserver.InitializeParams

	// ClientOptions forwards extra client options to protocol.NewClient.
	ClientOptions []appserver.ClientOption

	// OnHandlerError receives protocol decode errors reported via WithHandlerErrorCallback.
	OnHandlerError func(method string, err error)

	// KeepAliveAfterSteps keeps the server->client pipe open after all transcript steps are
	// emitted so higher-level tests can still perform synthetic thread/read hydration RPCs.
	KeepAliveAfterSteps bool
}

type recordedThreadState struct {
	raw        json.RawMessage
	turnOrder  []string
	turnsByID  map[string]map[string]any
	itemOrders map[string][]string
	itemsByID  map[string]map[string]json.RawMessage
}

// Peer emulates the Codex app-server side of a recorded Segment over in-memory stdio pipes.
type Peer struct {
	opts    PeerOptions
	seg     Segment
	proc    *appserver.Process
	tr      *transport.StdioTransport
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
	skippedReqIDs         map[string]bool
	idRemap               map[string]json.RawMessage
	pendingServerRequests map[string]string
	threadsByID           map[string]json.RawMessage
	threadStates          map[string]*recordedThreadState
	seenThreadIDs         map[string]bool
	lastAccountUpdated    json.RawMessage
	handlerErrors         []error
	protocolErrors        []error
}

// NewSegmentPeer creates an in-memory StdioTransport + appserver.Process connected to seg.
func NewSegmentPeer(seg Segment, opts PeerOptions) (*Peer, error) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	p := &Peer{
		opts:                  opts,
		seg:                   seg,
		c2sR:                  c2sR,
		c2sW:                  c2sW,
		s2cR:                  s2cR,
		s2cW:                  s2cW,
		doneCh:                make(chan struct{}),
		skippedReqIDs:         make(map[string]bool),
		idRemap:               make(map[string]json.RawMessage),
		pendingServerRequests: make(map[string]string),
		threadsByID:           make(map[string]json.RawMessage),
		threadStates:          make(map[string]*recordedThreadState),
		seenThreadIDs:         make(map[string]bool),
	}

	clientOpts := make([]appserver.ClientOption, 0, len(opts.ClientOptions)+1)
	clientOpts = append(clientOpts, protocol.WithHandlerErrorCallback(func(method string, err error) {
		p.recordHandlerError(method, err)
	}))
	clientOpts = append(clientOpts, opts.ClientOptions...)

	tr := transport.NewStdioTransport(s2cR, c2sW)
	proc, err := appserver.NewProcessFromTransport(tr, opts.InitParams, clientOpts...)
	if err != nil {
		_ = tr.Close()
		_ = c2sR.Close()
		_ = c2sW.Close()
		_ = s2cR.Close()
		_ = s2cW.Close()
		return nil, err
	}
	p.tr = tr
	p.proc = proc

	p.loopWG.Add(1)
	go p.serveOutbound()
	return p, nil
}

// Process returns the appserver.Process backed by this replay peer.
func (p *Peer) Process() *appserver.Process {
	return p.proc
}

// Client returns the protocol.Client backed by this replay peer.
func (p *Peer) Client() *protocol.Client {
	if p.proc == nil {
		return nil
	}
	return p.proc.Client
}

// HandlerErrors returns all protocol handler/decode errors observed during replay.
func (p *Peer) HandlerErrors() []error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]error(nil), p.handlerErrors...)
}

// ProtocolErrors returns any step-matching or transport errors observed by the peer.
func (p *Peer) ProtocolErrors() []error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]error(nil), p.protocolErrors...)
}

// RemainingSteps reports how many recorded steps in the segment have not yet been consumed.
func (p *Peer) RemainingSteps() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cursor >= len(p.seg.Steps) {
		return 0
	}
	return len(p.seg.Steps) - p.cursor
}

// WaitDone waits until all steps in the segment are consumed (and inbound stream closed) or ctx expires.
func (p *Peer) WaitDone(ctx context.Context) error {
	select {
	case <-p.doneCh:
		errs := append(p.ProtocolErrors(), p.HandlerErrors()...)
		return errors.Join(errs...)
	case <-ctx.Done():
		return fmt.Errorf("wait replay segment done (remaining=%d): %w", p.RemainingSteps(), ctx.Err())
	}
}

// Close shuts down the replay pipes, transport, and background reader loop.
func (p *Peer) Close() error {
	p.closeMu.Lock()
	if p.closed {
		p.closeMu.Unlock()
		p.loopWG.Wait()
		return nil
	}
	p.closed = true
	p.closeMu.Unlock()

	var errs []error
	if p.proc != nil {
		errs = append(errs, p.proc.Close())
	}
	_ = p.s2cW.Close()
	_ = p.c2sR.Close()
	_ = p.c2sW.Close()
	_ = p.s2cR.Close()
	p.loopWG.Wait()
	return errors.Join(errs...)
}

func (p *Peer) recordHandlerError(method string, err error) {
	if err == nil {
		return
	}
	p.mu.Lock()
	p.handlerErrors = append(p.handlerErrors, fmt.Errorf("handler %s: %w", method, err))
	p.mu.Unlock()
	if p.opts.OnHandlerError != nil {
		p.opts.OnHandlerError(method, err)
	}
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
			return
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

	if p.opts.AllowSkipAuxiliaryOutbound && outMethod == "thread/read" {
		if p.cursor >= len(p.seg.Steps) && p.opts.KeepAliveAfterSteps {
			return p.synthesizeThreadReadLocked(obj["params"], outIDRaw)
		}
		if p.cursor < len(p.seg.Steps) && p.nextExpectedMethodLocked() != "thread/read" {
			return p.synthesizeThreadReadLocked(obj["params"], outIDRaw)
		}
	}
	if p.opts.AllowSkipAuxiliaryOutbound && hasOutID && !p.expectsMethodAtCursorLocked(outMethod) {
		switch outMethod {
		case "account/read":
			return p.synthesizeAccountReadLocked(outIDRaw)
		case "model/list":
			return p.synthesizeModelListLocked(outIDRaw)
		}
	}

	if err := p.emitReadyInboundLocked(); err != nil {
		return err
	}

	if p.opts.AllowSkipAuxiliaryOutbound && outMethod != "" {
		for p.cursor < len(p.seg.Steps) {
			st := p.seg.Steps[p.cursor]
			if st.Type == StepEmitInbound {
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

func (p *Peer) nextExpectedMethodLocked() string {
	for i := p.cursor; i < len(p.seg.Steps); i++ {
		if p.seg.Steps[i].Type == StepExpectOutbound {
			return p.seg.Steps[i].FrameMethod()
		}
	}
	return ""
}

func (p *Peer) isSkippableMethod(method string) bool {
	switch method {
	case "config/read", "thread/name/set", "account/read", "model/list":
		return true
	case "thread/backgroundTerminals/terminate":
		return p.opts.AllowSkipTerminateBackground
	default:
		return false
	}
}

// expectsMethodAtCursorLocked reports whether the recorded step at the cursor is
// an outbound request for method, which must be matched against the transcript.
func (p *Peer) expectsMethodAtCursorLocked(method string) bool {
	if method == "" || p.cursor >= len(p.seg.Steps) {
		return false
	}
	st := p.seg.Steps[p.cursor]
	return st.Type == StepExpectOutbound && st.FrameMethod() == method
}

// synthesizeAccountReadLocked answers a reread that the recorded client never
// sent. The app-server emits account/updated and expects clients to reread the
// account, so the newest notification is the peer's account snapshot.
func (p *Peer) synthesizeAccountReadLocked(reqID json.RawMessage) error {
	if len(p.lastAccountUpdated) == 0 {
		return errors.New("cannot synthesize account/read before account/updated")
	}
	var update struct {
		AuthMode *string `json:"authMode"`
		PlanType *string `json:"planType"`
	}
	if err := json.Unmarshal(p.lastAccountUpdated, &update); err != nil {
		return fmt.Errorf("decode account/updated params: %w", err)
	}

	var result any
	switch {
	case update.AuthMode == nil:
		result = map[string]any{"account": nil, "requiresOpenaiAuth": true}
	case *update.AuthMode == "chatgpt":
		planType := protocol.PlanTypeUnknown
		if update.PlanType != nil && *update.PlanType != "" {
			planType = protocol.PlanType(*update.PlanType)
		}
		result = map[string]any{
			"account": map[string]any{
				"type":     "chatgpt",
				"email":    nil,
				"planType": planType,
			},
			"requiresOpenaiAuth": true,
		}
	case *update.AuthMode == "apikey":
		result = map[string]any{
			"account":            map[string]any{"type": "apiKey"},
			"requiresOpenaiAuth": false,
		}
	default:
		return fmt.Errorf("cannot synthesize account/read for authMode %q", *update.AuthMode)
	}
	return p.writeSynthesizedResultLocked(reqID, result)
}

// synthesizeModelListLocked answers a model/list reread with an empty catalog,
// because the recorded transcripts never contain a model list to replay.
func (p *Peer) synthesizeModelListLocked(reqID json.RawMessage) error {
	return p.writeSynthesizedResultLocked(reqID, map[string]any{"data": []any{}})
}

func (p *Peer) writeSynthesizedResultLocked(reqID json.RawMessage, result any) error {
	frame, err := json.Marshal(map[string]any{"id": reqID, "result": result})
	if err != nil {
		return err
	}
	if _, err := p.s2cW.Write(append(frame, '\n')); err != nil {
		if errors.Is(err, io.ErrClosedPipe) {
			return nil
		}
		return fmt.Errorf("write synthesized result: %w", err)
	}
	return nil
}

func (p *Peer) emitReadyInboundLocked() error {
	for p.cursor < len(p.seg.Steps) {
		st := p.seg.Steps[p.cursor]
		if p.opts.AllowSkipAuxiliaryOutbound && p.opts.AllowSkipTerminateBackground &&
			st.Type == StepExpectOutbound && st.FrameMethod() == "thread/backgroundTerminals/terminate" {
			if recIDKey, _, ok := st.FrameIDKey(); ok {
				p.skippedReqIDs[recIDKey] = true
			}
			p.cursor++
			continue
		}
		if st.Type != StepEmitInbound {
			break
		}
		if err := p.emitSingleInboundLocked(st); err != nil {
			return err
		}
		p.cursor++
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

	frameBytes = NormalizeLegacyInboundFrame(frameBytes)
	p.captureThreadSnapshots(frameBytes)
	p.captureAccountUpdate(frameBytes)

	if _, err := p.s2cW.Write(append(frameBytes, '\n')); err != nil {
		if errors.Is(err, io.ErrClosedPipe) {
			return nil
		}
		return fmt.Errorf("write inbound frame %s: %w", st.Label, err)
	}
	return nil
}

// captureAccountUpdate keeps the newest account/updated payload as the peer's
// account snapshot. It reads the normalized frame, which is what the client saw.
func (p *Peer) captureAccountUpdate(raw []byte) {
	var env struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Method != protocol.NotifyAccountUpdated {
		return
	}
	if len(env.Params) == 0 || string(env.Params) == "null" {
		p.lastAccountUpdated = json.RawMessage("{}")
		return
	}
	p.lastAccountUpdated = append(json.RawMessage(nil), env.Params...)
}

func (p *Peer) ensureThreadStateLocked(tid string) *recordedThreadState {
	if tid == "" {
		return nil
	}
	st, ok := p.threadStates[tid]
	if !ok {
		st = &recordedThreadState{
			turnsByID:  make(map[string]map[string]any),
			itemOrders: make(map[string][]string),
			itemsByID:  make(map[string]map[string]json.RawMessage),
		}
		p.threadStates[tid] = st
	}
	return st
}

func (p *Peer) captureThreadSnapshots(raw []byte) {
	var env struct {
		Method string `json:"method"`
		Params struct {
			ThreadID string          `json:"threadId"`
			TurnID   string          `json:"turnId"`
			Turn     json.RawMessage `json:"turn"`
			Thread   json.RawMessage `json:"thread"`
			Item     json.RawMessage `json:"item"`
		} `json:"params"`
		Result struct {
			Thread json.RawMessage `json:"thread"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return
	}
	var itemMeta struct {
		ID                string   `json:"id"`
		Type              string   `json:"type"`
		AgentThreadID     string   `json:"agentThreadId"`
		ReceiverThreadIDs []string `json:"receiverThreadIds"`
	}
	if len(env.Params.Item) > 0 {
		_ = json.Unmarshal(env.Params.Item, &itemMeta)
	}
	captureThread := func(threadRaw json.RawMessage) {
		if len(threadRaw) == 0 || bytes.Equal(bytes.TrimSpace(threadRaw), []byte("null")) {
			return
		}
		var meta struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(threadRaw, &meta) == nil && meta.ID != "" {
			cp := append(json.RawMessage(nil), threadRaw...)
			p.threadsByID[meta.ID] = cp
			p.seenThreadIDs[meta.ID] = true
			if st := p.ensureThreadStateLocked(meta.ID); st != nil {
				st.raw = cp
			}
		}
	}
	captureThread(env.Params.Thread)
	captureThread(env.Result.Thread)
	if itemMeta.AgentThreadID != "" {
		p.seenThreadIDs[itemMeta.AgentThreadID] = true
	}
	for _, tid := range itemMeta.ReceiverThreadIDs {
		if tid != "" {
			p.seenThreadIDs[tid] = true
		}
	}
	if tid := strings.TrimSpace(env.Params.ThreadID); tid != "" {
		st := p.ensureThreadStateLocked(tid)
		switch env.Method {
		case "turn/started", "turn/completed":
			var turnMap map[string]any
			if len(env.Params.Turn) > 0 && json.Unmarshal(env.Params.Turn, &turnMap) == nil {
				if turnID, _ := turnMap["id"].(string); turnID != "" {
					if _, exists := st.turnsByID[turnID]; !exists {
						st.turnOrder = append(st.turnOrder, turnID)
					}
					prev := st.turnsByID[turnID]
					// Preserve items array already accumulated from item/completed if turn/completed carries empty items.
					if itemsRaw, hasItems := turnMap["items"].([]any); !hasItems || len(itemsRaw) == 0 {
						if prev != nil && prev["items"] != nil {
							turnMap["items"] = prev["items"]
						}
					}
					st.turnsByID[turnID] = turnMap
				}
			}
		case "item/completed":
			turnID := strings.TrimSpace(env.Params.TurnID)
			itemID := strings.TrimSpace(itemMeta.ID)
			if turnID != "" && itemID != "" && len(env.Params.Item) > 0 {
				if _, exists := st.turnsByID[turnID]; !exists {
					st.turnOrder = append(st.turnOrder, turnID)
					st.turnsByID[turnID] = map[string]any{
						"id":     turnID,
						"status": "completed",
						"items":  []any{},
					}
				}
				if st.itemsByID[turnID] == nil {
					st.itemsByID[turnID] = make(map[string]json.RawMessage)
				}
				if _, seenItem := st.itemsByID[turnID][itemID]; !seenItem {
					st.itemOrders[turnID] = append(st.itemOrders[turnID], itemID)
				}
				st.itemsByID[turnID][itemID] = append(json.RawMessage(nil), env.Params.Item...)
			}
		}
	}
}

func (p *Peer) synthesizeThreadReadLocked(paramsRaw json.RawMessage, reqID json.RawMessage) error {
	var params struct {
		ThreadID     string `json:"threadId"`
		IncludeTurns bool   `json:"includeTurns"`
	}
	_ = json.Unmarshal(paramsRaw, &params)
	tid := strings.TrimSpace(params.ThreadID)
	threadRaw, ok := p.threadsByID[tid]
	if !ok {
		synth := map[string]any{
			"id":            tid,
			"sessionId":     tid,
			"projectId":     nil,
			"cliVersion":    "0.156.1",
			"createdAt":     0,
			"updatedAt":     0,
			"cwd":           "/tmp/codex-replay",
			"modelProvider": "openai",
			"preview":       "",
			"source":        "vscode",
			"status":        map[string]any{"type": "idle"},
			"turns":         []any{},
			"ephemeral":     false,
		}
		b, _ := json.Marshal(synth)
		threadRaw = b
	}
	if params.IncludeTurns {
		if st := p.threadStates[tid]; st != nil && len(st.turnOrder) > 0 {
			var threadMap map[string]any
			if json.Unmarshal(threadRaw, &threadMap) == nil && threadMap != nil {
				existingTurns, _ := threadMap["turns"].([]any)
				if len(existingTurns) == 0 {
					var builtTurns []any
					for _, turnID := range st.turnOrder {
						turnMap := make(map[string]any, len(st.turnsByID[turnID]))
						for k, v := range st.turnsByID[turnID] {
							turnMap[k] = v
						}
						if itemIDs := st.itemOrders[turnID]; len(itemIDs) > 0 {
							items := make([]json.RawMessage, 0, len(itemIDs))
							for _, iid := range itemIDs {
								if rawItem, ok := st.itemsByID[turnID][iid]; ok {
									items = append(items, rawItem)
								}
							}
							turnMap["items"] = items
							turnMap["itemsView"] = "full"
						}
						builtTurns = append(builtTurns, turnMap)
					}
					threadMap["turns"] = builtTurns
					if updated, err := json.Marshal(threadMap); err == nil {
						threadRaw = updated
					}
				}
			}
		}
	}
	respFrame, err := json.Marshal(struct {
		ID     json.RawMessage `json:"id"`
		Result struct {
			Thread json.RawMessage `json:"thread"`
		} `json:"result"`
	}{
		ID: reqID,
		Result: struct {
			Thread json.RawMessage `json:"thread"`
		}{Thread: threadRaw},
	})
	if err != nil {
		return err
	}
	_, wErr := p.s2cW.Write(append(respFrame, '\n'))
	if errors.Is(wErr, io.ErrClosedPipe) {
		return nil
	}
	return wErr
}
