//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

// rpcRequest is one request as the session layer received it.
type rpcRequest struct {
	Method    string
	NodeID    string
	Forwarded bool
	OmitIndex bool
	// IdempotencyKey is the caller's key for a request that is not
	// idempotent by itself.
	IdempotencyKey string
	// FirstSent is how long ago the request was first sent, on a retry after
	// a broken stream, or zero.
	FirstSent time.Duration
	// AcceptZstd is the caller's offer of a compressed reply.
	AcceptZstd bool
	Payload    json.RawMessage
	// Budget is the time the caller still waits, or zero when it sent none.
	Budget     time.Duration
	admittedAt time.Time
}

// handleRPC serves `POST /api/rpc/<method>`: one request on its own stream.
// The handler's context ends with the caller's budget or when the caller
// closes the stream, on every hop.
func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	kongrpc.OfferZstd(w.Header())
	if r.Method != http.MethodPost {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusMethodNotAllowed, "POST required"))
		return
	}
	p := principalFromContext(r.Context())
	if !kongrpc.CheckRequestOrigin(r, s.cfg.WebSocketOriginPatterns) {
		s.logAdmissionFailure(p, "origin", "cross_site_origin", http.StatusForbidden)
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeRefused, http.StatusForbidden, "origin not allowed"))
		return
	}
	if !s.checkAdmission(p) {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeRefused, http.StatusForbidden, "forbidden"))
		return
	}
	req := rpcRequest{
		Method:         strings.TrimPrefix(r.URL.Path, kongproto.RPCPathPrefix),
		NodeID:         strings.TrimSpace(r.Header.Get(kongproto.HeaderNode)),
		Forwarded:      r.Header.Get(kongproto.HeaderForwarded) == "1",
		OmitIndex:      r.Header.Get(kongproto.HeaderOmitIndex) == "1",
		IdempotencyKey: strings.TrimSpace(r.Header.Get(kongproto.HeaderIdempotencyKey)),
		AcceptZstd:     kongrpc.OffersZstd(r.Header),
		admittedAt:     time.Now(),
	}
	if ms, err := strconv.ParseInt(r.Header.Get(kongproto.HeaderFirstSentMs), 10, 64); err == nil && ms > 0 {
		req.FirstSent = time.Duration(ms) * time.Millisecond
	}
	spec, declared := kongproto.LookupMethod(req.Method)
	callerKey := rpcCallerKey(p, r)
	if declared {
		meshconn.SetRequestLane(r.Context(), spec.Lane)
		release, apiErr, logIt := s.rpcAdmission.admit(callerKey, req.NodeID, spec, req.admittedAt)
		if apiErr != nil {
			if logIt && s.logger != nil {
				s.logger.Printf("rpc refused: %s from %s: %s lane full", req.Method, p.Display, spec.Lane)
			}
			writeAPIError(w, apiErr)
			return
		}
		defer release()
	}
	if ms, err := strconv.ParseInt(r.Header.Get(kongproto.HeaderBudgetMs), 10, 64); err == nil && ms > 0 {
		req.Budget = time.Duration(ms) * time.Millisecond
	}
	payload, err := io.ReadAll(io.LimitReader(r.Body, kongproto.MaxRequestBytes+1))
	if err != nil {
		writeAPIError(w, kongproto.ErrLinkLost("request body: "+err.Error()))
		return
	}
	if len(payload) > kongproto.MaxRequestBytes {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeTooLarge, http.StatusRequestEntityTooLarge, "request exceeds the size limit"))
		return
	}
	if payload, err = kongrpc.DecodeRequest(r.Header, payload); err != nil {
		apiErr, _ := kongproto.AsAPIError(err)
		writeAPIError(w, apiErr)
		return
	}
	req.Payload = payload

	ctx := r.Context()
	budget := req.Budget
	if budget <= 0 && declared {
		budget = spec.Budget()
	}
	if budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	caller := s.lookupClient(r.Header.Get(kongproto.HeaderClient), p)

	if !s.IsLocalNodeID(req.NodeID) {
		s.transports.peerHub.ForwardRequest(ctx, w, caller, req)
		return
	}

	if req.Method == "ai.proxy.stream" {
		// The budget ends when the reply starts, and the caller keeps it: it
		// closes the stream when no reply comes. Here it would cut the reply.
		s.handleAIProxyStreamRPC(r.Context(), w, s.effectivePrincipalForRequest(p, req.Forwarded), req.Payload)
		return
	}

	shutdownAfterResponse := false
	ctx = context.WithValue(ctx, shutdownAfterResponseKey{}, &shutdownAfterResponse)
	run := func() (int, []byte, bool) {
		started := time.Now()
		res, apiErr := s.dispatchMethod(ctx, caller, s.effectivePrincipalForRequest(p, req.Forwarded), req.Method, req.Payload)
		w.Header().Set(kongproto.HeaderHandlerMs, strconv.FormatInt(time.Since(started).Milliseconds(), 10))
		if apiErr != nil {
			apiErr = sessionErrorFor(ctx, apiErr)
			s.logRequestFailure(caller, p, req, "dispatch", apiErr.Code, apiErr.Status)
			status, body := apiErrorReply(apiErr)
			// A request ended by its own cancel or deadline keeps nothing, so
			// its retry runs again.
			return status, body, ctx.Err() == nil
		}
		if len(res) == 0 {
			res = json.RawMessage("{}")
		} else {
			res = replyWithoutIndex(caller, req, res)
		}
		s.logRequestTiming(caller, p, req, len(res))
		return http.StatusOK, res, true
	}
	if spec.AfterRestart == kongproto.RefuseRetry && mayHaveRunBefore(s.startedAt, req.admittedAt, req.FirstSent) {
		s.logRequestFailure(caller, p, req, "dispatch", kongproto.ErrCodeRefused, http.StatusConflict)
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeRefused, http.StatusConflict, "Kong restarted on this device while the command was on its way. It may have run already, so it was not run a second time."))
		return
	}
	write := func(status int, body []byte) {
		setReplyLane(r.Context(), spec, int64(len(body)))
		kongrpc.WriteReply(w, r, status, body)
	}
	if req.IdempotencyKey != "" && !spec.Idempotent {
		s.rpcAdmission.replyOnce(ctx, callerKey+"\x00"+req.IdempotencyKey, run, write)
	} else {
		status, body, _ := run()
		write(status, body)
	}
	if shutdownAfterResponse {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		go s.triggerShutdown()
	}
}

// mayHaveRunBefore reports whether a request that arrived at now, first sent
// firstSent earlier, may have run on the server before this one: the keys that
// server had seen went with it. Zero is a request sent for the first time.
func mayHaveRunBefore(startedAt, now time.Time, firstSent time.Duration) bool {
	return firstSent > 0 && now.Add(-firstSent).Before(startedAt)
}

// setReplyLane moves the stream of a reply of size bytes to the priority its
// content travels at. The request came in at its method's own lane.
func setReplyLane(ctx context.Context, spec kongproto.MethodSpec, size int64) {
	if lane := spec.DataLane(size); lane != spec.Lane {
		meshconn.SetRequestLane(ctx, lane)
	}
}

// sessionErrorFor reports a handler error that came from the request's own
// deadline or cancel as the transport error it is.
func sessionErrorFor(ctx context.Context, apiErr *kongproto.APIError) *kongproto.APIError {
	if ctx.Err() == nil || kongproto.IsTransportErrorCode(apiErr.Code) {
		return apiErr
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return kongproto.ErrDeadlineExceeded(apiErr.Message)
	}
	return &kongproto.APIError{Code: kongproto.ErrCodeCancelled, Status: 499, Message: apiErr.Message}
}

// writeAPIError writes err as an APIError reply.
func writeAPIError(w http.ResponseWriter, err error) {
	apiErr, ok := kongproto.AsAPIError(err)
	if !ok {
		apiErr = kongproto.NewAPIError(kongproto.ErrCodeInternal, http.StatusInternalServerError, err.Error())
	}
	status, body := apiErrorReply(apiErr)
	kongrpc.WriteReply(w, nil, status, body)
}

// apiErrorReply is the status and body of an APIError reply.
func apiErrorReply(apiErr *kongproto.APIError) (int, []byte) {
	status := apiErr.Status
	if status < 400 || status > 599 {
		status = http.StatusInternalServerError
	}
	body, _ := json.Marshal(apiErr)
	return status, append(body, '\n')
}

// lookupClient returns the registered client a request names, when the
// request comes from the same identity that registered it.
func (s *Server) lookupClient(id string, p kongproto.Principal) *clientState {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cl := s.clients[id]
	if cl == nil || !s.samePrincipalIdentity(cl.Principal, p) {
		return nil
	}
	return cl
}

// handleEvents serves `POST /api/events`: it registers the client (or finds
// it again) and streams its outbox from the client's cursor until the client
// goes away or opens a newer events stream.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	p := principalFromContext(r.Context())
	if !kongrpc.CheckRequestOrigin(r, s.cfg.WebSocketOriginPatterns) {
		s.logAdmissionFailure(p, "origin", "cross_site_origin", http.StatusForbidden)
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	if !s.checkAdmission(p) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var open kongproto.EventsOpen
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&open); err != nil || strings.TrimSpace(open.ClientID) == "" || len(open.ClientID) > 128 {
		s.logEventsFailure(p, "open_decode", "invalid_open")
		http.Error(w, "invalid events open", http.StatusBadRequest)
		return
	}
	meshconn.SetRequestLane(r.Context(), kongproto.LaneNormal)
	if open.Info != nil {
		open.Info.AppInstanceID = boundedAppInstanceID(open.Info.AppInstanceID)
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stream := &eventsStream{cancel: cancel, done: make(chan struct{})}
	defer close(stream.done)

	s.mu.Lock()
	if s.lifecycle.stopping {
		s.mu.Unlock()
		http.Error(w, "server shutting down", http.StatusServiceUnavailable)
		return
	}
	cl := s.clients[open.ClientID]
	known := cl != nil && s.samePrincipalIdentity(cl.Principal, p)
	if cl != nil && !known {
		// Another identity cannot take over a client.
		s.mu.Unlock()
		http.Error(w, "client belongs to another caller", http.StatusForbidden)
		return
	}
	var replaced *eventsStream
	if !known {
		cl = newClientState(open.ClientID, p, open.Info, open.Features)
		s.clients[cl.ID] = cl
	} else {
		cl.Principal = p
		if open.Info != nil {
			cl.Info = open.Info
		}
		cl.setFeatures(open.Features)
		replaced = cl.stream
	}
	if open.Info != nil {
		cl.RemoteControl = sameUserManagement(p) && open.Info.RemoteControl
	}
	cursor := open.Cursor
	if known && open.Epoch != cl.Epoch {
		cursor = ^uint64(0) // another incarnation's cursor: start over
	}
	start, resumed := cl.out.resume(cursor)
	cl.stream = stream
	cl.DisconnectedAt = time.Time{}
	cl.connectedAt = time.Now()
	s.lifecycle.sawClient = true
	s.lifecycle.emptySince = time.Time{}
	if known {
		s.broadcastAllLocked("client_changed", s.clientSummaryLocked(cl))
	} else {
		s.broadcastAllLocked("client_joined", s.clientSummaryLocked(cl))
	}
	welcome := kongproto.EventsWelcome{
		Type:       kongproto.EventsFrameWelcome,
		ClientID:   cl.ID,
		Epoch:      cl.Epoch,
		Resumed:    resumed,
		Seq:        start,
		Bootstrap:  len(open.Bootstrap) > 0 && (!known || !resumed),
		InstanceID: s.instanceID,
		Features:   s.welcomeFeatures(),
	}
	s.mu.Unlock()
	hello := s.linkHello()
	welcome.Hello = &hello
	if replaced != nil {
		replaced.cancel()
		<-replaced.done
	}

	if open.Info != nil && strings.EqualFold(strings.TrimSpace(open.Info.Kind), "mesh_peer") && s.transports.peerHub != nil {
		if peerHostID := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(open.Info.Label), "kongd-peer:")); peerHostID != "" {
			// It is alive: our own session to it should not wait out a retry.
			s.transports.peerHub.KickPeer(peerHostID)
		}
	}

	err := s.writeEvents(ctx, w, r, cl, welcome, open.Bootstrap)
	if err != nil && ctx.Err() == nil {
		s.logEventsFailure(p, "write", "stream_failed")
	}
	s.endEventsStream(cl, stream)
}

// writeEvents writes the welcome, the server's state when the welcome
// announces it, and then the client's events as they come, compressed when the
// client offered it. A client that does not read only slows this stream: its
// outbox keeps what it can and the sender never waits.
func (s *Server) writeEvents(ctx context.Context, w http.ResponseWriter, r *http.Request, cl *clientState, welcome kongproto.EventsWelcome, bootstrap json.RawMessage) error {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	out := kongrpc.NewFrameWriter(w, r)
	defer out.Close()
	w.WriteHeader(http.StatusOK)
	line, _ := json.Marshal(welcome)
	if _, err := out.Write(append(line, '\n')); err != nil {
		return err
	}
	if err := out.Flush(); err != nil {
		return err
	}
	if welcome.Bootstrap {
		// What happens while the state is put together waits in the outbox.
		reply, apiErr := s.dispatchMethod(ctx, cl, principalFromContext(r.Context()), "server.bootstrap", bootstrap)
		if apiErr != nil {
			return apiErr
		}
		frame, err := json.Marshal(kongproto.EventsBootstrap{Type: kongproto.EventsFrameBootstrap, Reply: reply})
		if err != nil {
			return err
		}
		if _, err := out.Write(append(frame, '\n')); err != nil {
			return err
		}
		if err := out.Flush(); err != nil {
			return err
		}
	}
	resetFrame, _ := json.Marshal(kongproto.EventsReset{Type: kongproto.EventsFrameReset})
	resetFrame = append(resetFrame, '\n')
	after := welcome.Seq
	for {
		frames, last, reset := cl.out.next(after)
		if reset {
			if _, err := out.Write(resetFrame); err != nil {
				return err
			}
		}
		for _, f := range frames {
			if _, err := out.Write(f); err != nil {
				return err
			}
		}
		if reset || len(frames) > 0 {
			if err := out.Flush(); err != nil {
				return err
			}
		}
		after = last
		cl.out.markWritten(last)
		if cl.out.pending(after) {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-cl.out.wake:
		}
	}
}

// endEventsStream records that a client's events stream ended. The client
// stays registered for its grace period so a reopened stream resumes.
func (s *Server) endEventsStream(cl *clientState, stream *eventsStream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cl.stream != stream {
		return
	}
	cl.stream = nil
	if s.clients[cl.ID] != cl {
		return
	}
	cl.DisconnectedAt = time.Now()
	s.failClientCommandsLocked(cl.ID)
	s.broadcastAllLocked("client_changed", s.clientSummaryLocked(cl))
}

// closeClient ends a client at its own request.
func (s *Server) closeClient(cl *clientState) {
	if cl == nil {
		return
	}
	s.mu.Lock()
	if s.clients[cl.ID] != cl {
		s.mu.Unlock()
		return
	}
	stream := s.removeClientLocked(cl)
	s.mu.Unlock()
	s.releaseClient(cl, stream)
}

// removeClientLocked unregisters a client and returns its events stream for
// the caller to end once s.mu is released.
func (s *Server) removeClientLocked(cl *clientState) *eventsStream {
	stream := cl.stream
	cl.stream = nil
	delete(s.clients, cl.ID)
	if len(s.clients) == 0 {
		s.lifecycle.emptySince = time.Now()
	}
	s.failClientCommandsLocked(cl.ID)
	s.broadcastAllLocked("client_left", map[string]any{"client_id": cl.ID})
	return stream
}

// releaseClient drops what a removed client held: its events stream and its
// session subscriptions here and on peers.
func (s *Server) releaseClient(cl *clientState, stream *eventsStream) {
	if stream != nil {
		stream.cancel()
	}
	s.detachAllAgentSessions(cl)
	if s.transports.peerHub != nil {
		s.transports.peerHub.DetachAllForClient(cl)
	}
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
	s.checkOpenFiles()
	s.tickets.prune()
	if s.remoteHost != nil {
		s.remoteHost.Reap()
	}
	s.mu.Lock()
	now := time.Now()
	var expired []*clientState
	for _, cl := range s.clients {
		if !cl.connected() && !cl.DisconnectedAt.IsZero() && now.Sub(cl.DisconnectedAt) >= s.reconnectGracePeriodFor(cl) {
			s.removeClientLocked(cl)
			expired = append(expired, cl)
		}
	}
	shouldExit := s.shouldExitEmptyLocked(now)
	s.mu.Unlock()
	for _, cl := range expired {
		s.releaseClient(cl, nil)
	}
	if shouldExit {
		s.triggerShutdown()
	}
}

// welcomeFeatures lists what this server build and host can actually do. The
// remoteHost entries appear only when the native desktop backend is present, so a
// client can hide desktop sharing instead of failing at the first call.
func (s *Server) welcomeFeatures() []string {
	features := []string{
		"reverse_rpc", "data_tickets", "hosts_overlay", "workspace_fs",
		kongproto.FeatureAgentIndexDelta, kongproto.FeatureOmitMutationIndex, kongproto.FeatureMeshRouting,
	}
	if s.remoteHost != nil {
		features = append(features, kongproto.FeatureRemoteHostV1, kongproto.FeatureRemoteHostPermissionsV1)
	}
	if s.remoteHost != nil && s.remoteHost.NativeAvailable() {
		features = append(features,
			kongproto.FeatureRemoteHostStreamV1, kongproto.FeatureRemoteHostInputV1,
			kongproto.FeatureRemoteHostHEVCV1, kongproto.FeatureRemoteHostIrohRTPV1)
	}
	if s.remoteHost != nil && s.remoteHost.NativeAvailable() && runtime.GOOS == "darwin" {
		features = append(features, kongproto.FeatureBrowserHostV1)
	}
	return features
}

// flushClientEvents waits, up to ctx, until every connected client's events
// stream has written what is in its outbox now.
func (s *Server) flushClientEvents(ctx context.Context, clients []*clientState) {
	for _, cl := range clients {
		cl.out.waitWritten(ctx)
	}
}

// connectedClientsLocked lists the clients with an events stream.
func (s *Server) connectedClientsLocked() []*clientState {
	var out []*clientState
	for _, cl := range s.clients {
		if cl.connected() {
			out = append(out, cl)
		}
	}
	return out
}

// effectivePrincipalForRequest enforces the cross-hop boundary: a forwarded
// request never runs as the person at this computer, even when it arrived on
// the local socket over SSH. It runs as the device that forwarded it, which
// admitted the original caller under the same rule (docs/specs/devices.md
// 2.5); a request forwarded over the local socket runs as this device.
func (s *Server) effectivePrincipalForRequest(connPrincipal kongproto.Principal, forwarded bool) kongproto.Principal {
	if !forwarded {
		return connPrincipal
	}
	out := kongproto.Principal{
		Kind:      kongproto.PrincipalKindExternal,
		Admission: kongproto.AdmissionAnonymous,
		Transport: "mesh_forward",
		Path:      "mesh_forward",
		Display:   connPrincipal.Display,
	}
	switch {
	case principalDeviceKey(connPrincipal) != "":
		out.Admission = kongproto.AdmissionDevice
		out.DeviceKey = principalDeviceKey(connPrincipal)
	case isPrincipalLocal(connPrincipal):
		out.Admission = kongproto.AdmissionDevice
		out.DeviceKey = s.devicesList().snapshot().Self
	case connPrincipal.Admission == kongproto.AdmissionTailscale:
		out.Admission = kongproto.AdmissionTailscale
		out.TailnetLogin = connPrincipal.TailnetLogin
		out.TailnetUserID = connPrincipal.TailnetUserID
	}
	return out
}

func (s *Server) logEventsFailure(p kongproto.Principal, stage, reason string) {
	fields := controlConnectionFields(p, stage, reason)
	logServerDiagnostic(s.logger, "control_rpc", "events_failed", fields)
}

// boundedAppInstanceID keeps an app instance ID a client sent when it is
// short and printable, and drops it otherwise.
func boundedAppInstanceID(id string) string {
	const maxAppInstanceIDBytes = 128
	if len(id) > maxAppInstanceIDBytes || strings.ContainsFunc(id, unicode.IsControl) {
		return ""
	}
	return strings.TrimSpace(id)
}
