//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

func (s *Server) handleControlWS(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	setIrohStreamPriorityFromContext(r.Context(), irohStreamPriorityControl)

	ws, err := upgradeWebSocketWithOptions(w, r, wsUpgradeOptions{
		AllowedSubprotocols: []string{ControlProtocol},
		AllowedOrigins:      s.cfg.WebSocketOriginPatterns,
		Principal:           p,
	})
	if err != nil {
		reason, status := controlUpgradeFailure(err)
		s.logControlHandshakeFailure(p, "upgrade", reason, status, 0)
		return
	}
	if ws.Subprotocol() != ControlProtocol {
		s.logControlHandshakeFailure(p, "upgrade", "control_subprotocol_required", 0, WSCloseProtocolError)
		_ = ws.CloseWithStatus(WSCloseProtocolError, "subprotocol kong.control.v1 required")
		return
	}

	_ = ws.SetReadDeadline(time.Now().Add(helloTimeout))
	op, rawHello, err := ws.ReadMessage()
	_ = ws.SetReadDeadline(time.Time{})
	if err != nil {
		reason, closeCode := controlTransportFailure(err)
		s.logControlHandshakeFailure(p, "hello_read", reason, 0, closeCode)
		_ = ws.ForceClose()
		return
	}
	if op != wsOpText {
		s.logControlHandshakeFailure(p, "hello_decode", "text_required", 0, WSCloseUnsupportedData)
		_ = ws.CloseWithStatus(WSCloseUnsupportedData, "protocol error")
		return
	}

	var hello HelloMessage
	if err := json.Unmarshal(rawHello, &hello); err != nil || hello.Type != "hello" || hello.Protocol != ControlProtocol {
		s.logControlHandshakeFailure(p, "hello_decode", "invalid_hello", 0, WSCloseProtocolError)
		_ = ws.CloseWithStatus(WSCloseProtocolError, "protocol error")
		return
	}

	// Control protocol revision negotiation (single current revision, no downgrade graph).
	rev, err := negotiateAPIRevision(hello)
	if err != nil {
		s.logControlHandshakeFailure(p, "negotiate", "incompatible_api_revision", 0, WSClosePolicyViolation)
		_ = ws.CloseWithStatus(WSClosePolicyViolation, err.Error())
		return
	}

	s.mu.Lock()
	if s.lifecycle.stopping {
		s.mu.Unlock()
		_ = ws.CloseWithStatus(WSCloseGoingAway, "server shutting down")
		return
	}

	var cl *clientState
	resumed := false
	var oldConn *controlConn

	if hello.ReconnectToken != "" {
		if cid, ok := s.tokens[hello.ReconnectToken]; ok {
			if existing, exists := s.clients[cid]; exists && s.samePrincipalIdentity(existing.Principal, p) {
				delete(s.tokens, hello.ReconnectToken)
				cl = existing
				resumed = true
				oldConn = cl.ActiveConn
			}
		}
	}

	newTok := randomHex(24)
	if cl == nil {
		cl = &clientState{
			ID:        "client:" + randomHex(12),
			Principal: p,
			Info:      hello.ClientInfo,
		}
		s.clients[cl.ID] = cl
	} else {
		cl.Principal = p
		if hello.ClientInfo != nil {
			cl.Info = hello.ClientInfo
		}
		cl.DisconnectedAt = time.Time{}
	}
	if hello.ClientInfo != nil {
		cl.RemoteControl = sameUserManagement(p) && hello.ClientInfo.RemoteControl
	}
	cl.ReconnectToken = newTok
	s.tokens[newTok] = cl.ID
	s.lifecycle.sawClient = true
	s.lifecycle.emptySince = time.Time{}

	cc := newControlConn(ws, rev, p, cl, hello.Features...)
	cc.logger = s.logger
	cl.ActiveConn = cc
	s.mu.Unlock()

	if oldConn != nil && oldConn != cc {
		_ = oldConn.ws.CloseWithStatus(WSCloseGoingAway, "replaced by reconnect")
	}

	welcome := WelcomeMessage{
		Type:     "welcome",
		Protocol: ControlProtocol,
		Limits:   ConnectionLimits{MaxMessageBytes: MaxMessageBytes},
		Client: &WelcomeClient{
			ID:             cl.ID,
			ReconnectToken: newTok,
			Resumed:        resumed,
		},
		Features:          s.welcomeFeatures(),
		APIRevision:       rev,
		APIServerRevision: CurrentAPIRevision,
		APIMinRevision:    MinAPIRevision,
	}
	welcomeBytes, _ := json.Marshal(welcome)
	if err := ws.WriteText(welcomeBytes); err != nil {
		reason, closeCode := controlTransportFailure(err)
		cc.logConnectionFailure("welcome_write", reason, closeCode, 0)
		s.onControlConnExit(cc, false)
		return
	}

	s.mu.Lock()
	if !resumed {
		s.broadcastAllLocked("client_joined", s.clientSummaryLocked(cl))
	} else {
		s.broadcastAllLocked("client_changed", s.clientSummaryLocked(cl))
	}
	s.mu.Unlock()

	if p.PairedClientID != "" && s.transports.pairing != nil && hello.ClientInfo != nil {
		if obs := observedPairedDeviceLabel(hello.ClientInfo); obs != "" {
			if updated, changed, err := s.transports.pairing.updateLabelIfGeneric(p.PairedClientID, obs); err == nil && changed {
				s.mu.Lock()
				s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": updated})
				s.mu.Unlock()
			}
		}
	}

	s.maybeWakeTailscaleAutoMeshForInboundPeer(p, hello.ClientInfo)

	if hello.ClientInfo != nil &&
		strings.EqualFold(strings.TrimSpace(hello.ClientInfo.Kind), "mesh_peer") &&
		cc.supportsFeature(FeatureP2PBidirectional) &&
		s.transports.p2p != nil {
		if remoteID, promoted := s.transports.p2p.PromoteInboundPeer(r.Context()); promoted && s.transports.peerHub != nil {
			s.transports.peerHub.NotifyPeerP2PReady(remoteID)
		}
	}

	s.serveControlConn(cc)
}

// welcomeFeatures lists what this server build and host can actually do. The
// remoteHost entries appear only when the native desktop backend is present, so a
// client can hide desktop sharing instead of failing at the first call.
func (s *Server) welcomeFeatures() []string {
	features := []string{
		"extension_bundles", "reverse_rpc",
		"permessage_deflate", "data_tickets", "hosts_overlay", "workspace_fs",
		FeatureChunkedMessages, FeatureAgentIndexDelta, FeatureOmitMutationIndex, FeatureMeshRouting,
	}
	if s.remoteHost != nil {
		features = append(features, FeatureRemoteHostV1, FeatureRemoteHostPermissionsV1)
	}
	if s.remoteHost != nil && s.remoteHost.NativeAvailable() {
		features = append(features,
			FeatureRemoteHostStreamV1, FeatureRemoteHostInputV1,
			FeatureRemoteHostHEVCV1, FeatureRemoteHostIrohRTPV1)
	}
	return features
}

func (s *Server) serveControlConn(cc *controlConn) {
	connCtx, cancelConn := context.WithCancel(context.Background())
	defer cancelConn()

	go func() {
		for {
			select {
			case <-cc.doneCh:
				return
			case frame := <-cc.outCh:
				err := cc.ws.WriteText(frame)
				if err != nil && !errors.Is(err, net.ErrClosed) {
					reason, closeCode := controlTransportFailure(err)
					cc.logConnectionFailureOnce("write", reason, closeCode)
				}
				cc.mu.Lock()
				cc.backlogBytes = max(0, cc.backlogBytes-len(frame))
				if err != nil {
					cc.closed = true
				}
				cc.mu.Unlock()
				if err != nil {
					_ = cc.ws.ForceClose()
					return
				}
			}
		}
	}()

	go func() {
		for {
			select {
			case <-cc.doneCh:
				return
			case work := <-cc.orderedCh:
				s.executeRequest(work.ctx, cc, work.req)
			}
		}
	}()

	go func() {
		ticker := time.NewTicker(keepalivePingEvery)
		defer ticker.Stop()
		maxConsecutiveTimeouts := 1
		if cc.principal.Transport != "" && cc.principal.Transport != "unix" && cc.principal.Transport != "internal" {
			// Remote links (P2P, relay, Tailscale/WAN, SSH) can see brief >15s jitter spikes;
			// require two consecutive missed pongs before closing the session.
			maxConsecutiveTimeouts = 2
		}
		consecutiveTimeouts := 0
		for {
			select {
			case <-cc.doneCh:
				return
			case <-ticker.C:
				// Skip probing when client traffic just arrived recently.
				if time.Since(cc.ws.LastReadAt()) < keepalivePingEvery/2 {
					consecutiveTimeouts = 0
					continue
				}
				pCtx, pCancel := context.WithTimeout(connCtx, cc.keepalivePongWait())
				err := cc.ws.PingPong(pCtx)
				pCancel()
				if err != nil {
					if errors.Is(err, context.DeadlineExceeded) {
						// Do not drop an active connection if inbound frames arrived
						// while Pong was queued behind a large response on a slow link.
						if time.Since(cc.ws.LastReadAt()) < cc.keepalivePongWait() {
							consecutiveTimeouts = 0
							continue
						}
						consecutiveTimeouts++
						if consecutiveTimeouts < maxConsecutiveTimeouts {
							continue
						}
						cc.logConnectionFailureOnce("keepalive_pong", "timeout", WSCloseGoingAway)
						_ = cc.ws.CloseWithStatus(WSCloseGoingAway, "keepalive timeout")
					} else if !errors.Is(err, net.ErrClosed) && !errors.Is(err, context.Canceled) {
						reason, closeCode := controlTransportFailure(err)
						cc.logConnectionFailureOnce("keepalive_ping", reason, closeCode)
					}
					return
				}
				consecutiveTimeouts = 0
			}
		}
	}()

	cleanClose := false
	var reqReassembler chunkReassembler
	for {
		op, raw, err := cc.ws.ReadMessage()
		if err != nil {
			var ce *WSCloseError
			if errors.As(err, &ce) && ce.Code == WSCloseNormal {
				cleanClose = true
			} else {
				cc.logReadFailure(err)
			}
			break
		}
		if op != wsOpText {
			cc.logConnectionFailureOnce("request_decode", "text_required", WSCloseUnsupportedData)
			_ = cc.ws.CloseWithStatus(WSCloseUnsupportedData, "protocol error")
			break
		}

		var peek struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &peek); err != nil {
			cc.logConnectionFailureOnce("request_decode", "invalid_request", WSCloseProtocolError)
			_ = cc.ws.CloseWithStatus(WSCloseProtocolError, "protocol error")
			break
		}
		if peek.Type == "chunk" {
			var chunk ChunkMessage
			if err := json.Unmarshal(raw, &chunk); err != nil {
				cc.logConnectionFailureOnce("request_decode", "invalid_chunk", WSCloseProtocolError)
				_ = cc.ws.CloseWithStatus(WSCloseProtocolError, "protocol error")
				break
			}
			assembled, ready, aErr := reqReassembler.add(chunk)
			if aErr != nil {
				closeCode := WSCloseProtocolError
				if errors.Is(aErr, errChunkedMessageTooLarge) {
					closeCode = WSCloseMessageTooBig
				}
				cc.logConnectionFailureOnce("request_decode", "chunk_reassemble", closeCode)
				_ = cc.ws.CloseWithStatus(closeCode, aErr.Error())
				break
			}
			if !ready {
				continue
			}
			raw = assembled
		}

		var req controlRequest
		if err := json.Unmarshal(raw, &req.RequestMessage); err != nil || req.Type != "request" || req.ID == "" || req.Method == "" {
			cc.logConnectionFailureOnce("request_decode", "invalid_request", WSCloseProtocolError)
			_ = cc.ws.CloseWithStatus(WSCloseProtocolError, "protocol error")
			break
		}

		cc.mu.Lock()
		if _, dup := cc.inflight[req.ID]; dup {
			cc.mu.Unlock()
			s.logRequestFailure(cc, req, "request_admission", "duplicate_request_id", ErrCodeConflict, 0)
			_ = cc.ws.CloseWithStatus(WSCloseProtocolError, "duplicate request id")
			break
		}
		cc.inflight[req.ID] = struct{}{}
		cc.mu.Unlock()
		req.admittedAt = time.Now()

		if s.isOrderedMethod(req.Method) {
			select {
			case cc.orderedCh <- orderedWork{ctx: connCtx, req: req}:
			case <-connCtx.Done():
				break
			}
		} else {
			go s.executeRequest(connCtx, cc, req)
		}
	}

	close(cc.doneCh)
	cc.mu.Lock()
	cc.closed = true
	cc.mu.Unlock()
	s.onControlConnExit(cc, cleanClose)
}

func (s *Server) isOrderedMethod(method string) bool {
	s.mu.Lock()
	entry, ok := s.goMethods[method]
	s.mu.Unlock()
	return ok && entry.ordered
}

func (s *Server) onControlConnExit(cc *controlConn, cleanClose bool) {
	s.detachAllAgentSessions(cc)
	if s.transports.peerHub != nil {
		s.transports.peerHub.DetachAllForConn(cc)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cl := cc.client
	if cl == nil || cl.ActiveConn != cc {
		return
	}
	cl.ActiveConn = nil
	s.failClientCommandsLocked(cl.ID)

	if cleanClose {
		s.removeClientLocked(cl)
	} else {
		cl.DisconnectedAt = time.Now()
		s.broadcastAllLocked("client_changed", ClientSummary{
			ClientID:  cl.ID,
			Connected: cl.ActiveConn != nil,
			Info:      cl.Info,
			Principal: cl.Principal,
		})
	}
}

func (s *Server) removeClientLocked(cl *clientState) {
	delete(s.tokens, cl.ReconnectToken)
	delete(s.clients, cl.ID)
	if len(s.clients) == 0 {
		s.lifecycle.emptySince = time.Now()
	}
	s.broadcastAllLocked("client_left", map[string]any{"client_id": cl.ID})
}

func (s *Server) shouldExitEmptyLocked(now time.Time) bool {
	if !s.cfg.ExitEmpty || len(s.clients) > 0 {
		return false
	}
	policy := s.exitEmptyPolicy()
	if s.lifecycle.sawClient {
		return !s.lifecycle.emptySince.IsZero() && now.Sub(s.lifecycle.emptySince) >= policy.cleanEmptyGrace
	}
	return !s.lifecycle.listenStartedAt.IsZero() && now.Sub(s.lifecycle.listenStartedAt) >= policy.startupGrace
}

func (s *Server) reapExpired() {
	s.tickets.prune()
	if s.remoteHost != nil {
		s.remoteHost.Reap()
	}
	s.mu.Lock()
	now := time.Now()
	for _, cl := range s.clients {
		if cl.ActiveConn == nil && !cl.DisconnectedAt.IsZero() && now.Sub(cl.DisconnectedAt) >= s.reconnectGracePeriodFor(cl) {
			s.removeClientLocked(cl)
		}
	}
	shouldExit := s.shouldExitEmptyLocked(now)
	s.mu.Unlock()
	if shouldExit {
		s.triggerShutdown()
	}
}

func (s *Server) executeRequest(ctx context.Context, cc *controlConn, req controlRequest) {
	shutdownAfterResponse := false
	ctx = context.WithValue(ctx, shutdownAfterResponseKey{}, &shutdownAfterResponse)
	defer func() {
		cc.mu.Lock()
		delete(cc.inflight, req.ID)
		cc.mu.Unlock()
	}()

	watermark := cc.currentSeq()

	payload := req.Payload

	var resPayload json.RawMessage
	var apiErr *APIError
	if !s.IsLocalNodeID(req.NodeID) {
		forwardReq := req.RequestMessage
		forwardReq.Payload = payload
		resPayload, apiErr = s.transports.peerHub.RouteRequest(ctx, cc, forwardReq)
	} else {
		effectivePrincipal := effectivePrincipalForRequest(cc.principal, req.RequestMessage)
		resPayload, apiErr = s.dispatchMethod(ctx, cc, effectivePrincipal, req.Method, payload)
	}
	if apiErr != nil {
		reason := ""
		if errors.Is(ctx.Err(), context.Canceled) {
			reason = "connection_canceled"
		}
		s.logRequestFailure(cc, req, "dispatch", reason, apiErr.Code, apiErr.Status)
		s.sendResponse(cc, req, ResponseMessage{
			Type:  "response",
			ID:    req.ID,
			Seq:   watermark,
			Error: apiErr,
		})
		return
	}
	if len(resPayload) == 0 {
		resPayload = json.RawMessage("{}")
	} else {
		resPayload = stripRedundantIndexForDeltaConn(cc, req.RequestMessage, resPayload)
	}
	s.sendResponse(cc, req, ResponseMessage{
		Type:    "response",
		ID:      req.ID,
		Seq:     watermark,
		Payload: resPayload,
	})
	if shutdownAfterResponse {
		go s.triggerShutdown()
	}
}

// negotiateAPIRevision enforces the supported control protocol revision range
// [MinAPIRevision, CurrentAPIRevision] without a multi-step downgrade graph.
func negotiateAPIRevision(hello HelloMessage) (int, error) {
	clientMax := 0
	if hello.APIRevision != nil {
		clientMax = *hello.APIRevision
	}
	clientMin := 0
	if hello.APIMinRevision != nil {
		clientMin = *hello.APIMinRevision
	}
	if clientMin < 0 || clientMax < clientMin {
		return 0, fmt.Errorf("invalid API revision range [%d..%d]", clientMin, clientMax)
	}
	if clientMax < MinAPIRevision {
		return 0, fmt.Errorf("no common API revision: client speaks %d..%d, server requires >= %d (update client)", clientMin, clientMax, MinAPIRevision)
	}
	if clientMin > CurrentAPIRevision {
		return 0, fmt.Errorf("no common API revision: client requires >= %d, server speaks %d..%d (update server)", clientMin, MinAPIRevision, CurrentAPIRevision)
	}
	if clientMax < CurrentAPIRevision {
		return clientMax, nil
	}
	return CurrentAPIRevision, nil
}

// flushOutgoing preserves the final stopping event before a normal shutdown close.
func (cc *controlConn) flushOutgoing(ctx context.Context) {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		cc.mu.Lock()
		pending := cc.backlogBytes
		closed := cc.closed
		cc.mu.Unlock()
		if pending == 0 || closed {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (cc *controlConn) keepalivePongWait() time.Duration {
	if cc != nil && cc.principal.Transport != "" && cc.principal.Transport != "unix" {
		return keepalivePongWaitRemote
	}
	return keepalivePongWait
}
