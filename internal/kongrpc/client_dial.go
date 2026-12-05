package kongrpc

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// An app can open several connections to the same host. This value lets the
// host show the running app once in its device list.
var pairedAppInstanceID = sync.OnceValue(rand.Text)

func (c *Client) dialAndHandshake(ctx context.Context, reconnectToken string) (err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return net.ErrClosed
	}
	opts := c.opts
	clientID := c.clientID
	c.mu.Unlock()
	stage := "dial"
	if opts.OnFailure != nil {
		started := time.Now()
		defer func() {
			c.observeFailure(ClientFailure{
				Stage: stage, ClientID: clientID, Duration: time.Since(started), Err: err,
			})
		}()
	}
	ws, err := DialWebSocketWithOptions(ctx, func(dCtx context.Context) (net.Conn, error) {
		return c.dialTransportWithPriority(dCtx, meshconn.IrohStreamPriorityControl)
	}, "/api/control", c.buildWSDialOptions(kongproto.ControlProtocol))
	if err != nil {
		return err
	}

	kind := opts.ClientKind
	if kind == "" {
		kind = "app"
	}
	rev := kongproto.CurrentAPIRevision
	if opts.APIRevision != nil {
		rev = *opts.APIRevision
	}
	c.mu.Lock()
	irohBidi := c.irohBidirectional
	c.mu.Unlock()
	var helloFeatures []string
	if !opts.DisableChunkedMessages {
		helloFeatures = append(helloFeatures, kongproto.FeatureChunkedMessages)
	}
	if opts.AgentIndexDelta {
		helloFeatures = append(helloFeatures, kongproto.FeatureAgentIndexDelta)
	}
	if opts.Bootstrap.OmitMutationIndex {
		helloFeatures = append(helloFeatures, kongproto.FeatureOmitMutationIndex)
	}
	if irohBidi && kind == "mesh_peer" {
		helloFeatures = append(helloFeatures, kongproto.FeatureP2PBidirectional)
	}
	hello := kongproto.HelloMessage{
		Type:           "hello",
		Protocol:       kongproto.ControlProtocol,
		APIRevision:    &rev,
		APIMinRevision: opts.APIMinRevision,
		ReconnectToken: reconnectToken,
		Features:       helloFeatures,
		ClientInfo: &kongproto.ClientSelfInfo{
			RemoteControl: opts.RemoteControl,
			Kind:          kind,
			Platform:      mapGOOS(runtime.GOOS),
			Name:          "Kong",
			Version:       kongproto.Version,
			Label:         opts.ClientLabel,
			Actions:       opts.Actions,
		},
	}
	if kind == "app" && opts.BearerToken != "" {
		hello.ClientInfo.AppInstanceID = pairedAppInstanceID()
		hello.PairingDevice = opts.PairingDevice
	}
	helloBytes, _ := json.Marshal(hello)
	helloSentAt := time.Now()
	stage = "hello_write"
	if err := ws.WriteText(helloBytes); err != nil {
		_ = ws.ForceClose()
		return err
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = ws.SetReadDeadline(dl)
	} else {
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	}
	stage = "welcome_read"
	op, rawWelcome, err := ws.ReadMessage()
	_ = ws.SetReadDeadline(time.Time{})
	handshakeRTTMs := int(time.Since(helloSentAt).Milliseconds())
	if err != nil {
		_ = ws.ForceClose()
		return err
	}
	stage = "welcome_decode"
	if op != WsOpText {
		_ = ws.ForceClose()
		return errors.New("unexpected binary welcome frame")
	}

	var welcome kongproto.WelcomeMessage
	if err := json.Unmarshal(rawWelcome, &welcome); err != nil || welcome.Type != "welcome" || welcome.Client == nil {
		_ = ws.ForceClose()
		return errors.New("invalid server welcome")
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = ws.ForceClose()
		return net.ErrClosed
	}
	oldWS := c.ws
	c.ws = ws
	c.clientID = welcome.Client.ID
	c.reconnectToken = welcome.Client.ReconnectToken
	c.resumed = welcome.Client.Resumed
	c.negotiatedRev = welcome.APIRevision
	c.features = append(c.features[:0], welcome.Features...)
	c.lastEventSeq = 0
	c.connected = true
	c.connectedAtUnix.Store(time.Now().UnixMilli())
	c.handshakeRTTMs.Store(int64(handshakeRTTMs))
	c.liveRTTMs.Store(0)
	c.mu.Unlock()

	if oldWS != nil && oldWS != ws {
		_ = oldWS.ForceClose()
	}
	go c.readLoop(ws)
	if kaInterval, kaTimeout := c.effectiveKeepAlive(); kaInterval > 0 {
		go c.keepAliveLoop(ws, kaInterval, kaTimeout)
	}
	return nil
}

func (c *Client) keepAliveLoop(ws *WSConn, interval, timeout time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	maxConsecutiveTimeouts := 1
	if !strings.HasPrefix(c.endpoint, "unix://") && timeout >= 5*time.Second {
		maxConsecutiveTimeouts = 2
	}
	consecutiveTimeouts := 0
	for {
		select {
		case <-ws.ClosedChan():
			return
		case <-ticker.C:
			// Skip sending an extra Ping if traffic or a server heartbeat just arrived.
			if time.Since(ws.LastReadAt()) < interval/2 {
				consecutiveTimeouts = 0
				continue
			}
			pingStarted := time.Now()
			pCtx, cancel := context.WithTimeout(context.Background(), timeout)
			err := ws.PingPong(pCtx)
			cancel()
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					if time.Since(ws.LastReadAt()) < timeout {
						consecutiveTimeouts = 0
						continue
					}
					consecutiveTimeouts++
					if consecutiveTimeouts < maxConsecutiveTimeouts {
						continue
					}
				}
				c.mu.Lock()
				current := c.ws == ws && !c.closed
				clientID := c.clientID
				c.mu.Unlock()
				if current {
					c.observeFailure(ClientFailure{Stage: "keepalive", ClientID: clientID, Err: err})
					_ = ws.ForceClose()
				}
				return
			}
			consecutiveTimeouts = 0
			pingRTTMs := int(time.Since(pingStarted).Milliseconds())
			c.liveRTTMs.Store(int64(pingRTTMs))
			c.mu.Lock()
			onRTT := c.opts.OnRTT
			c.mu.Unlock()
			if onRTT != nil {
				onRTT(pingRTTMs)
			}
		}
	}
}

// Reconnect resumes this client on the daemon using its rotated `reconnect_token`
// and refreshes `server.bootstrap`.
func (c *Client) Reconnect(ctx context.Context) (BootstrapOutput, error) {
	c.closeSSH()
	c.mu.Lock()
	tok := c.reconnectToken
	hasIroh := c.irohConn != nil
	c.mu.Unlock()

	if hasIroh {
		// Reusing an existing Iroh QUIC connection is instant when only the
		// WebSocket closed, but if the QUIC path itself is dead, OpenStream
		// succeeds locally and blocks until timeout. Bound the reuse attempt so
		// we fall back promptly to a fresh P2P dial.
		reuseTimeout := 4 * time.Second
		if hasIroh || strings.HasPrefix(c.endpoint, "p2p://") || strings.HasPrefix(c.endpoint, "relay://") {
			reuseTimeout = 6 * time.Second
		}
		if dl, ok := ctx.Deadline(); ok {
			if rem := time.Until(dl); rem > 0 && rem/2 < reuseTimeout {
				reuseTimeout = max(rem/2, time.Second)
			}
		}
		reuseCtx, cancel := context.WithTimeout(ctx, reuseTimeout)
		err := c.dialAndHandshake(reuseCtx, tok)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return BootstrapOutput{}, ctx.Err()
			}
			c.closeP2P()
			if err := c.dialAndHandshake(ctx, tok); err != nil {
				return BootstrapOutput{}, err
			}
		}
	} else if err := c.dialAndHandshake(ctx, tok); err != nil {
		return BootstrapOutput{}, err
	}
	boot, _, err := c.Bootstrap(ctx)
	return boot, err
}

func (c *Client) readLoop(ws *WSConn) {
	var exitErr error
	var reportedInvalidFrame bool
	reportInvalidFrame := func(stage string, err error) {
		if reportedInvalidFrame || c.opts.OnFailure == nil {
			return
		}
		reportedInvalidFrame = true
		c.mu.Lock()
		clientID := c.clientID
		current := c.ws == ws && !c.closed
		c.mu.Unlock()
		if current {
			c.observeFailure(ClientFailure{Stage: stage, ClientID: clientID, Err: err})
		}
	}
	var reassembler kongproto.ChunkReassembler
	dispatchMessage := func(msgBytes []byte) {
		var peek struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(msgBytes, &peek); err != nil {
			reportInvalidFrame("frame_decode", err)
			return
		}

		switch peek.Type {
		case "response":
			var resp kongproto.ResponseMessage
			if err := json.Unmarshal(msgBytes, &resp); err != nil {
				reportInvalidFrame("response_frame_decode", err)
				return
			}
			c.mu.Lock()
			ch, ok := c.pending[resp.ID]
			if ok {
				delete(c.pending, resp.ID)
			}
			c.mu.Unlock()
			if ok {
				ch <- resp
			}

		case "event":
			var ev kongproto.EventMessage
			if err := json.Unmarshal(msgBytes, &ev); err != nil {
				reportInvalidFrame("event_frame_decode", err)
				return
			}
			c.handleIncomingEvent(ev)
		}
	}
	for {
		op, raw, err := ws.ReadMessage()
		if err != nil {
			exitErr = err
			break
		}
		if op != WsOpText {
			continue
		}
		var peek struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &peek); err != nil {
			reportInvalidFrame("frame_decode", err)
			continue
		}
		if peek.Type == "chunk" {
			var chunk kongproto.ChunkMessage
			if err := json.Unmarshal(raw, &chunk); err != nil {
				reportInvalidFrame("chunk_frame_decode", err)
				continue
			}
			assembled, ready, aErr := reassembler.Add(chunk)
			if aErr != nil {
				reportInvalidFrame("chunk_reassemble", aErr)
				continue
			}
			if ready {
				dispatchMessage(assembled)
			}
			continue
		}
		dispatchMessage(raw)
	}

	_ = ws.ForceClose()

	c.mu.Lock()
	if c.ws != ws {
		c.mu.Unlock()
		return
	}
	wasConnected := c.connected
	isClosed := c.closed
	clientID := c.clientID
	c.connected = false
	for id, ch := range c.pending {
		delete(c.pending, id)
		close(ch)
	}
	onDisc := c.opts.OnDisconnect
	c.mu.Unlock()

	if !isClosed && wasConnected {
		var closeErr *WSCloseError
		if !errors.As(exitErr, &closeErr) || closeErr.Code != kongproto.WSCloseNormal {
			c.observeFailure(ClientFailure{Stage: "read", ClientID: clientID, Err: exitErr})
		}
		if onDisc != nil {
			onDisc(exitErr)
		}
	}
}

func (c *Client) handleIncomingEvent(ev kongproto.EventMessage) {
	c.mu.Lock()
	c.lastEventSeq = ev.Seq
	onEv := c.opts.OnEvent
	onPerf := c.opts.OnPerform
	c.mu.Unlock()

	if ev.Payload.Type == "client_perform_requested" {
		var req kongproto.ClientPerformEvent
		if json.Unmarshal(ev.Payload.Payload, &req) == nil && req.RequestID != "" {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				defer cancel()
				if onPerf == nil {
					_, _ = c.CallRaw(ctx, "client.reply", kongproto.ClientReplyInput{
						RequestID: req.RequestID,
						Error:     "client does not support action " + req.Action,
					})
					return
				}
				res, err := onPerf(ctx, req.Action, req.Args)
				reply := kongproto.ClientReplyInput{RequestID: req.RequestID}
				if err != nil {
					reply.Error = err.Error()
				} else if res != nil {
					b, _ := json.Marshal(res)
					reply.Result = b
				}
				_, _ = c.CallRaw(ctx, "client.reply", reply)
			}()
		}
	}

	if ev.Payload.Type == "state_changed" {
		var snap kongproto.StateSnapshot
		if json.Unmarshal(ev.Payload.Payload, &snap) == nil {
			c.mu.Lock()
			if snap.Revision >= c.state.Revision {
				c.state = snap
			}
			c.mu.Unlock()
		}
	}

	if onEv != nil {
		onEv(SequencedEvent{
			Seq:    ev.Seq,
			Type:   ev.Payload.Type,
			NodeID: ev.Payload.NodeID,
			Data:   ev.Payload.Payload,
		})
	}
}

func (c *Client) CallRawWithSeq(ctx context.Context, method string, params any) (json.RawMessage, uint64, error) {
	return c.callRawWithSeq(ctx, "", false, false, method, params, nil)
}

// CallNode sends an RPC targeted at a specific mesh node_id (empty targets the
// ingress server itself) and decodes the response into out when non-nil.
func (c *Client) CallNode(ctx context.Context, nodeID, method string, params any, out any) (uint64, error) {
	var decode func(json.RawMessage) error
	if out != nil {
		decode = func(raw json.RawMessage) error {
			return json.Unmarshal(raw, out)
		}
	}
	_, seq, err := c.callRawWithSeq(ctx, nodeID, false, false, method, params, decode)
	return seq, err
}

// CallNodeRaw sends an RPC targeted at nodeID and returns the raw JSON response.
func (c *Client) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error) {
	return c.callRawWithSeq(ctx, nodeID, false, false, method, params, nil)
}

// CallNodeForwarded forwards a single-hop cross-node RPC on behalf of an external caller.
func (c *Client) CallNodeForwarded(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error) {
	return c.callRawWithSeq(ctx, nodeID, true, false, method, params, nil)
}

// CallNodeForwardedWithOmitIndex forwards a single-hop cross-node RPC and marks
// whether the caller opted into omitting redundant full `"index"` snapshots.
func (c *Client) CallNodeForwardedWithOmitIndex(ctx context.Context, nodeID, method string, params any, omitIndex bool) (json.RawMessage, uint64, error) {
	return c.callRawWithSeq(ctx, nodeID, true, omitIndex, method, params, nil)
}

func (c *Client) callRawWithSeq(ctx context.Context, nodeID string, forwarded, omitIndex bool, method string, params any, decode func(json.RawMessage) error) (_ json.RawMessage, _ uint64, err error) {
	reqID := strconv.FormatUint(c.reqCounter.Add(1), 10)
	stage := "params_encode"
	var clientID string
	if c.opts.OnFailure != nil {
		started := time.Now()
		defer func() {
			c.observeFailure(ClientFailure{
				Stage: stage, Method: method, RequestID: reqID, ClientID: clientID,
				Duration: time.Since(started), Err: err,
			})
		}()
	}
	var rawParams json.RawMessage
	if params != nil {
		switch v := params.(type) {
		case json.RawMessage:
			rawParams = v
		default:
			b, err := json.Marshal(params)
			if err != nil {
				return nil, 0, err
			}
			rawParams = b
		}
	}

	stage = "request_encode"
	reqBytes, err := json.Marshal(kongproto.RequestMessage{
		Type:      "request",
		ID:        reqID,
		Method:    method,
		NodeID:    strings.TrimSpace(nodeID),
		Forwarded: forwarded,
		OmitIndex: omitIndex,
		Payload:   rawParams,
	})
	if err != nil {
		return nil, 0, err
	}

	ch := make(chan kongproto.ResponseMessage, 1)
	c.mu.Lock()
	ws := c.ws
	clientID = c.clientID
	if ws == nil || !c.connected {
		c.mu.Unlock()
		stage = "not_connected"
		return nil, 0, ErrNotConnected
	}
	c.pending[reqID] = ch
	c.mu.Unlock()

	stage = "write"
	writeReq := func() error {
		if len(reqBytes) > kongproto.MaxMessageBytes && !c.opts.DisableChunkedMessages && c.SupportsFeature(kongproto.FeatureChunkedMessages) && len(reqBytes) <= kongproto.MaxChunkedMessageBytes {
			frames, cErr := kongproto.EncodeChunkedFrames("req-"+reqID, reqBytes)
			if cErr != nil {
				return cErr
			}
			for _, frame := range frames {
				if wErr := ws.writeText(ctx, frame); wErr != nil {
					return wErr
				}
			}
			return nil
		}
		return ws.writeText(ctx, reqBytes)
	}
	if err := writeReq(); err != nil {
		c.mu.Lock()
		delete(c.pending, reqID)
		c.mu.Unlock()
		if !errors.Is(err, ErrWSFrameTooLarge) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			// A transport write error means the underlying socket/QUIC stream is
			// broken; force-close immediately so readLoop exits and triggers
			// reconnect instead of leaving a half-dead zombie socket.
			_ = ws.ForceClose()
			err = controlWriteError{err}
		}
		return nil, 0, err
	}

	select {
	case <-ctx.Done():
		stage = "wait_response"
		c.mu.Lock()
		delete(c.pending, reqID)
		c.mu.Unlock()
		return nil, 0, ctx.Err()
	case resp, ok := <-ch:
		if !ok {
			stage = "connection_closed"
			return nil, 0, ErrControlClosed
		}
		if resp.Error != nil {
			stage = "response_error"
			return nil, resp.Seq, resp.Error
		}
		if decode != nil && len(resp.Payload) > 0 {
			stage = "response_decode"
			if err := decode(resp.Payload); err != nil {
				return nil, resp.Seq, err
			}
		}
		return resp.Payload, resp.Seq, nil
	}
}

func (c *Client) CallRaw(ctx context.Context, method string, params any) (json.RawMessage, error) {
	raw, _, err := c.CallRawWithSeq(ctx, method, params)
	return raw, err
}

func (c *Client) Call(ctx context.Context, method string, params any, target any) (uint64, error) {
	if target == nil {
		return c.CallWithDecoder(ctx, method, params, nil)
	}
	return c.CallWithDecoder(ctx, method, params, func(raw json.RawMessage) error {
		return json.Unmarshal(raw, target)
	})
}

// CallWithDecoder keeps response decoding in the request's diagnostic scope.
func (c *Client) CallWithDecoder(ctx context.Context, method string, params any, decode func(json.RawMessage) error) (uint64, error) {
	_, seq, err := c.callRawWithSeq(ctx, "", false, false, method, params, decode)
	return seq, err
}

func (c *Client) takeDataTicket(terminalID string) string {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.dataTickets[terminalID]
	if ok {
		delete(c.dataTickets, terminalID)
	}
	if !ok || !now.Before(entry.expiresAt) {
		return ""
	}
	return entry.token
}

func (c *Client) Close(_ context.Context) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.connected = false
	ws := c.ws
	c.ws = nil
	mediaHC := c.mediaHTTP
	c.mediaHTTP = nil
	for id, ch := range c.pending {
		delete(c.pending, id)
		close(ch)
	}
	c.mu.Unlock()
	if mediaHC != nil {
		if tr, ok := mediaHC.Transport.(*http.Transport); ok && tr != nil {
			tr.CloseIdleConnections()
		}
	}
	if ws != nil {
		_ = ws.CloseWithStatus(kongproto.WSCloseNormal, "")
	}
	c.closeSSH()
	c.closeP2P()
}

func (c *Client) SimulateAbnormalDrop() {
	c.mu.Lock()
	ws := c.ws
	c.connected = false
	c.mu.Unlock()
	if ws != nil {
		_ = ws.ForceClose()
	}
}

func (c *Client) NegotiatedRevision() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.negotiatedRev
}

func (c *Client) Endpoint() string {
	return c.endpoint
}

func (c *Client) Info() (clientID string, adopted, resumed bool, st kongproto.ServerStatus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clientID, c.adopted, c.resumed, c.status
}

func (c *Client) ServerHostID() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.status.HostID)
}

func (c *Client) Connected() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected && !c.closed
}

func mapGOOS(goos string) string {
	if goos == "darwin" {
		return "macos"
	}
	return goos
}
