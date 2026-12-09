//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/netproxy"
)

type pendingPerformEntry struct {
	target *clientState
	ch     chan kongproto.ClientReplyInput
}

// stopBlocked reports why server.stop must be refused unless the caller already
// confirmed the interruption. The remoteHost check is re-read here, after the
// caller's first probe, so a share that started in between still wins. It asks
// other subsystems, so it runs without s.mu.
func (s *Server) stopBlocked(force bool) *kongproto.APIError {
	if force {
		return nil
	}
	if turns := s.activeTurnCount(); turns > 0 {
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, fmt.Sprintf("server has %d active turn(s); stopping requires confirmation (force)", turns))
	}
	if streams, leases := s.remoteHost.Busy(); streams > 0 || leases > 0 {
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, fmt.Sprintf("server is sharing the desktop (%d screen session(s), %d control lease(s)); stopping requires confirmation (force)", streams, leases))
	}
	return nil
}

// statusProbe is the part of a status document that other subsystems own. Asking
// them takes their locks and can be slow, so it happens before s.mu is taken: a
// stuck agent or screen share then delays that one reply, not every request.
type statusProbe struct {
	activeTurns   int
	screenViewers int
	controlLeases int
	capabilities  kongproto.NodeCapabilities
	proxy         kongproto.ProxyStatus
}

func (s *Server) probeStatus() statusProbe {
	viewers, leases := s.remoteHost.Busy()
	return statusProbe{
		activeTurns:   s.activeTurnCount(),
		screenViewers: viewers,
		controlLeases: leases,
		capabilities:  *s.nodeCapabilities(),
		proxy:         netproxy.EffectiveStatus(),
	}
}

// status builds the status document. A caller that also needs s.mu for other
// work calls probeStatus before locking and statusLocked inside.
func (s *Server) status(caller *kongproto.Principal) kongproto.ServerStatus {
	probe := s.probeStatus()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked(caller, probe)
}

func (s *Server) statusLocked(caller *kongproto.Principal, probe statusProbe) kongproto.ServerStatus {
	var youCopy *kongproto.Principal
	if caller != nil {
		cp := *caller
		youCopy = &cp
	}
	card := s.nodeCardLocked(probe.capabilities)
	caps := card.Capabilities
	return kongproto.ServerStatus{
		HostID:          s.hostID,
		HostLabel:       s.currentHostLabelLocked(),
		Settings:        s.settings,
		Network:         s.networkForCallerLocked(caller),
		Clients:         s.clientInfosLocked(),
		Running:         true,
		PID:             os.Getpid(),
		InstanceID:      s.instanceID,
		Features:        s.welcomeFeatures(),
		Version:         kongproto.Version,
		ResponsiblePath: s.responsiblePath,
		Endpoint:        s.cfg.Endpoint,
		SocketPath:      s.cfg.SocketPath,
		StateDir:        s.cfg.StateDir,
		StartedAt:       s.startedAt,
		UptimeSec:       int64(time.Since(s.startedAt).Seconds()),
		ExitEmpty:       s.cfg.ExitEmpty,
		ClientCount:     len(s.clients),
		Config: kongproto.ConfigSummary{
			Generation: s.configGen,
		},
		Listeners:     slices.Clone(s.listeners),
		You:           youCopy,
		ServerDomain:  ServerDomainID(),
		ActiveTurns:   probe.activeTurns,
		ScreenViewers: probe.screenViewers,
		ControlLeases: probe.controlLeases,
		Capabilities:  &caps,
		NodeCard:      &card,
		Proxy:         &probe.proxy,
	}
}

// activeTurnCount counts sessions whose turn a server restart would cut.
func (s *Server) activeTurnCount() int {
	if s.agent == nil {
		return 0
	}
	return s.agent.ActiveTurnCount()
}

func (s *Server) clientSummaryLocked(cl *clientState) kongproto.ClientSummary {
	return kongproto.ClientSummary{
		ClientID:  cl.ID,
		Connected: cl.connected(),
		Info:      cl.Info,
		Principal: cl.Principal,
	}
}

func isMeshPeerClient(cl *clientState) bool {
	return cl != nil && cl.Info != nil && strings.EqualFold(strings.TrimSpace(cl.Info.Kind), "mesh_peer")
}

func (s *Server) broadcastNodeEventRawLocked(nodeID, evType string, raw json.RawMessage) {
	for _, cl := range s.clients {
		if !isMeshPeerClient(cl) {
			cl.enqueueNodeEvent(nodeID, evType, raw)
		}
	}
}

func shouldSkipBroadcastForMeshPeer(evType string) bool {
	switch evType {
	case "creation_changed", "workspace_layout_changed",
		"hosts_changed", "client_joined", "client_left", "client_changed",
		kongproto.EventMeshLinkChanged:
		return true
	default:
		return false
	}
}

func (s *Server) broadcastAllLocked(evType string, payload any) {
	if evType == "network_changed" || evType == "server_settings_changed" {
		if s.meshSync.meshRegistrar != nil {
			s.meshSync.meshRegistrar.wakeNow()
		}
		s.broadcastNodeCardIfChangedLocked()
	}
	skipPeer := shouldSkipBroadcastForMeshPeer(evType)
	var raw json.RawMessage
	for _, cl := range s.clients {
		if skipPeer && isMeshPeerClient(cl) {
			continue
		}
		if raw == nil {
			raw, _ = json.Marshal(payload)
		}
		cl.enqueueEvent(evType, raw)
	}
}

func marshalResp(v any) (json.RawMessage, *kongproto.APIError) {
	switch tv := v.(type) {
	case agentproto.IndexSnapshot:
		v = agentproto.ProjectIndexForWire(tv)
	case *agentproto.IndexSnapshot:
		if tv != nil {
			proj := agentproto.ProjectIndexForWire(*tv)
			v = &proj
		}
	case agentproto.Session:
		v = agentproto.StripInternalSessionFields(tv)
	case *agentproto.Session:
		if tv != nil {
			clean := agentproto.StripInternalSessionFields(*tv)
			v = &clean
		}
	case agentproto.EnqueueTurnResult:
		tv.Session = agentproto.StripInternalSessionFields(tv.Session)
		v = tv
	case agentproto.SteerQueuedTurnResult:
		tv.Session = agentproto.StripInternalSessionFields(tv.Session)
		v = tv
	case agentproto.HydrateResult:
		tv.Session = agentproto.StripInternalSessionFields(tv.Session)
		v = tv
	case *agentproto.HydrateResult:
		if tv != nil {
			cp := *tv
			cp.Session = agentproto.StripInternalSessionFields(cp.Session)
			v = &cp
		}
	case kongrpc.BootstrapOutput:
		if !tv.AgentIndexUnchanged {
			tv.AgentIndex = agentproto.ProjectIndexForWire(tv.AgentIndex)
		}
		v = tv
	case map[string]any:
		if idx, ok := tv["index"]; ok {
			switch iv := idx.(type) {
			case agentproto.IndexSnapshot:
				tv["index"] = agentproto.ProjectIndexForWire(iv)
			case *agentproto.IndexSnapshot:
				if iv != nil {
					proj := agentproto.ProjectIndexForWire(*iv)
					tv["index"] = &proj
				}
			}
		}
		if sessVal, ok := tv["session"]; ok {
			switch sv := sessVal.(type) {
			case agentproto.Session:
				tv["session"] = agentproto.StripInternalSessionFields(sv)
			case *agentproto.Session:
				if sv != nil {
					clean := agentproto.StripInternalSessionFields(*sv)
					tv["session"] = &clean
				}
			}
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	return json.RawMessage(b), nil
}

func (s *Server) handleServerBootstrap(ctx context.Context, caller *clientState, p kongproto.Principal, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in kongrpc.BootstrapInput
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &in)
	}
	isMeshPeer := in.PeerOnly || (caller != nil && caller.Info != nil &&
		strings.EqualFold(strings.TrimSpace(caller.Info.Kind), "mesh_peer"))
	var terminals []kongproto.SessionInfo
	if s.terms != nil {
		terminals = s.terms.List()
	}
	var dataTickets map[string]string
	if in.WantDataTickets && s.tickets != nil && len(terminals) > 0 {
		dataTickets = make(map[string]string, len(terminals))
		for _, term := range terminals {
			if tok := s.tickets.issue(term.ID, p); tok != "" {
				dataTickets[term.ID] = tok
			}
		}
	}
	var hosts []kongproto.HostRecord
	if !in.Lite {
		if !isMeshPeer && s.transports.hosts != nil {
			if hOut, hErr := s.transports.hosts.list(sameUserManagement(p)); hErr == nil {
				hosts = filterSelfHostRecords(hOut.Hosts, s.hostID)
			}
		}
	}
	omitArch := in.OmitArchived || isMeshPeer
	var agentIndex agentproto.IndexSnapshot
	if omitArch {
		agentIndex = s.agent.ActiveIndex()
	} else {
		agentIndex = s.agent.Index()
	}
	var indexUnchanged bool
	var indexDeltas []agentproto.IndexDelta
	if in.KnownIndexRevision > 0 &&
		strings.TrimSpace(in.KnownInstanceID) != "" &&
		strings.TrimSpace(in.KnownInstanceID) == s.instanceID {
		s.mu.Lock()
		deltas, unchanged, ok := s.agentSubState.deltaRing.catchUp(in.KnownIndexRevision, agentIndex.Revision, omitArch)
		s.mu.Unlock()
		if unchanged {
			indexUnchanged = true
			agentIndex = agentproto.IndexSnapshot{}
		} else if ok {
			indexDeltas = deltas
			agentIndex = agentproto.IndexSnapshot{}
		}
	}
	var drafts map[string]agentproto.ComposerDraft
	var meshProf *kongproto.MeshProfile
	var nodeCfg *kongproto.NodeConfig
	var wsLayout *kongproto.WorkspaceLayoutDocument
	var meshNodes []kongrpc.MeshNodeSummary
	var accountLimits []kongproto.ProviderAccountLimits
	if !in.Lite {
		nc := s.RedactedNodeConfig()
		nodeCfg = &nc
		accountLimits = s.cachedAccountLimits()
		if s.agent != nil {
			drafts = s.agent.ListDrafts()
			if drafts == nil {
				drafts = make(map[string]agentproto.ComposerDraft)
			}
		}
		if !isMeshPeer {
			mp := s.MeshProfileSnapshot()
			meshProf = &mp
			wl := s.WorkspaceLayoutSnapshot()
			wsLayout = &wl
			if s.transports.peerHub != nil {
				meshNodes = s.transports.peerHub.MeshNodesForBootstrap(sameUserManagement(p), in.KnownPeerRevisions, in.OmitArchived)
			}
		}
	}
	// Takes the settings lock, which must not be acquired while holding s.mu.
	var legacyPrefs json.RawMessage
	if in.NeedLegacyDevicePreferences && !isMeshPeer {
		legacyPrefs = s.LegacyDevicePreferencesRaw()
		if legacyPrefs == nil {
			// A non-nil empty document tells a current client that this server
			// understood the request and has no pre-migration snapshot to adopt.
			legacyPrefs = json.RawMessage("{}")
		}
	}
	probe := s.probeStatus()
	s.mu.Lock()
	clientID := ""
	if caller != nil {
		clientID = caller.ID
	}
	out := kongrpc.BootstrapOutput{
		ClientID:            clientID,
		ServerStatus:        s.statusLocked(&p, probe),
		AgentIndex:          agentIndex,
		AgentIndexUnchanged: indexUnchanged,
		AgentIndexDeltas:    indexDeltas,
		Terminals:           terminals,
		DataTickets:         dataTickets,

		LegacyDevicePreferences: legacyPrefs,
	}
	if !in.Lite {
		out.NodeConfig = nodeCfg
		out.Drafts = drafts
		out.AccountLimits = accountLimits
		if !isMeshPeer {
			out.Hosts = hosts
			out.MeshProfile = meshProf
			out.WorkspaceLayout = wsLayout
			out.MeshNodes = meshNodes
		}
	}
	s.mu.Unlock()
	return marshalResp(out)
}

// methodBinding runs one declared method on this server.
type methodBinding func(ctx context.Context, caller *clientState, p kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError)

// builtinMethods are served by dispatchBuiltinMethod on every server.
var builtinMethods = map[string]bool{
	"server.status": true, "server.hello": true, "server.bootstrap": true, "server.stop": true, "server.config_reload": true,
	"help.all": true, "client.perform": true, "client.reply": true, "client.close": true,
}

// routerFor returns the prefix router that serves every declared method under
// its prefix without a registered handler of its own.
func (s *Server) routerFor(method string) methodBinding {
	switch {
	case strings.HasPrefix(method, "management."):
		return s.dispatchManagement
	case strings.HasPrefix(method, "agent."):
		return func(ctx context.Context, caller *clientState, _ kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
			return s.dispatchAgentMethod(ctx, caller, method, payload)
		}
	case strings.HasPrefix(method, "provider."):
		return func(ctx context.Context, caller *clientState, _ kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
			return s.dispatchProviderMethod(ctx, caller, method, payload)
		}
	case strings.HasPrefix(method, "kong.cli."):
		return func(ctx context.Context, caller *clientState, _ kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
			return s.dispatchCLIRuntimeMethod(ctx, caller, method, payload)
		}
	case strings.HasPrefix(method, "usage."):
		return func(ctx context.Context, caller *clientState, _ kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
			return s.dispatchUsageMethod(ctx, caller, method, payload)
		}
	case strings.HasPrefix(method, "creation."):
		return func(ctx context.Context, _ *clientState, p kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
			return s.dispatchCreationMethod(ctx, p, method, payload)
		}
	}
	return nil
}

// handlerFor returns how this server serves a declared method, or nil when it
// does not serve it (for example desktop sharing on a host without it).
func (s *Server) handlerFor(method string) methodBinding {
	s.mu.Lock()
	entry, registered := s.goMethods[method]
	s.mu.Unlock()
	if registered {
		return func(ctx context.Context, _ *clientState, p kongproto.Principal, _ string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
			res, apiErr := entry.handler(ctx, p, payload)
			if apiErr != nil {
				return nil, apiErr
			}
			return marshalResp(res)
		}
	}
	if builtinMethods[method] {
		return s.dispatchBuiltinMethod
	}
	return s.routerFor(method)
}

// linkHello states this computer in the hello of every link and events
// stream: its build and the methods it serves.
func (s *Server) linkHello() kongproto.Hello {
	served := s.servedMethods()
	names := make([]string, len(served))
	for i, m := range served {
		names[i] = m.Name
	}
	return kongproto.NewHello(kongproto.Version, kongproto.DeviceKindComputer, names)
}

// servedMethods lists the declared methods this server serves.
func (s *Server) servedMethods() []kongproto.MethodSpec {
	all := kongproto.Methods()
	out := all[:0]
	for _, m := range all {
		if s.handlerFor(m.Name) != nil {
			out = append(out, m)
		}
	}
	return out
}

func (s *Server) dispatchMethod(ctx context.Context, caller *clientState, p kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if _, declared := kongproto.LookupMethod(method); !declared {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown method %q", method))
	}
	h := s.handlerFor(method)
	if h == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, fmt.Sprintf("method %q is not served by this device", method))
	}
	return h(ctx, caller, p, method, payload)
}

func (s *Server) dispatchBuiltinMethod(ctx context.Context, caller *clientState, p kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	// --- Server Lifecycle & Introspection ---
	case "server.status":
		return marshalResp(s.status(&p))

	case "server.hello":
		return marshalResp(s.linkHello())

	case "server.bootstrap":
		return s.handleServerBootstrap(ctx, caller, p, payload)

	case "server.stop":
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "server.stop requires a same-user Unix peer.")
		}
		var in struct {
			IfIdle bool `json:"if_idle"`
			// Force marks a stop the user already confirmed. Without it a
			// server with running turns refuses to go down, so no script or
			// stray caller can silently cut live sessions.
			Force  bool   `json:"force"`
			Reason string `json:"reason,omitempty"`
		}
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		reason := strings.ToLower(strings.TrimSpace(in.Reason))
		if reason == "" {
			reason = kongproto.StopReasonStopping
		}
		if apiErr := s.stopBlocked(in.Force); apiErr != nil {
			return nil, apiErr
		}
		s.mu.Lock()
		if in.IfIdle {
			callerID := ""
			if caller != nil {
				callerID = caller.ID
			}
			active := 0
			for id, cl := range s.clients {
				if id == callerID {
					continue
				}
				if cl.connected() || (!cl.DisconnectedAt.IsZero() && time.Since(cl.DisconnectedAt) < s.reconnectGracePeriodFor(cl)) {
					active++
				}
			}
			if active > 0 {
				s.mu.Unlock()
				return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, fmt.Sprintf("server is busy (%d other active clients)", active))
			}
		}
		s.lifecycle.stopReason = reason
		if reason == kongproto.StopReasonRestarting {
			s.lifecycle.presenceState = kongproto.NodePresenceRestarting
		} else {
			s.lifecycle.presenceState = kongproto.NodePresenceStopped
		}
		s.lifecycle.presenceChangedMs = time.Now().UnixMilli()
		s.mu.Unlock()
		if flag, ok := ctx.Value(shutdownAfterResponseKey{}).(*bool); ok {
			*flag = true
		} else {
			go s.triggerShutdown()
		}
		return marshalResp(map[string]any{"stopping": true})

	case "server.config_reload":
		s.mu.Lock()
		s.configGen++
		gen := s.configGen
		s.mu.Unlock()
		return marshalResp(map[string]any{"generation": gen})

	case "help.all":
		return marshalResp(s.buildHelpObject())

	// --- Reverse RPC ---
	case "client.perform":
		return s.handleClientPerform(ctx, caller, p, payload)

	case "client.reply":
		return s.handleClientReply(caller, payload)

	case "client.close":
		s.closeClient(caller)
		return marshalResp(map[string]any{"closed": caller != nil})
	}
	return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown method %q", method))
}

func (s *Server) handleClientPerform(ctx context.Context, caller *clientState, p kongproto.Principal, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in kongproto.ClientPerformInput
	if err := json.Unmarshal(payload, &in); err != nil || in.Action == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "action is required")
	}
	if in.Action == kongproto.BrowserHostAction {
		// Hosted pages act with this host's sign-ins: only the browserhost
		// methods, which check remote control permission, may ask for them.
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Use the browserhost methods to open pages.")
	}

	s.mu.Lock()
	var target *clientState
	if in.ClientID != "" {
		target = s.clients[in.ClientID]
	} else {
		// Prefer a local desktop app connected over the unix control socket
		// so local actions (such as relaunch_app during updates) never get
		// routed to a remote/LAN/Tailscale/iOS client.
		for _, cl := range s.clients {
			if cl.connected() && cl.Info != nil && cl.Info.Kind == "app" && cl.Principal.Transport == "unix" {
				target = cl
				break
			}
		}
		if target == nil && in.Action != "relaunch_app" {
			for _, cl := range s.clients {
				if cl.connected() && cl.Info != nil && cl.Info.Kind == "app" {
					target = cl
					break
				}
			}
		}
		if target == nil && in.Action != "relaunch_app" {
			for _, cl := range s.clients {
				if cl.connected() {
					target = cl
					break
				}
			}
		}
	}
	if target == nil {
		s.mu.Unlock()
		return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "target client not found")
	}
	if !target.connected() {
		s.mu.Unlock()
		return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 409, "target client is disconnected")
	}
	isSelfCall := caller != nil && caller == target
	if !isSelfCall && !sameUserManagement(p) && p.Transport != "internal" && !target.RemoteControl {
		s.mu.Unlock()
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Remote Control is disabled in the target client.")
	}

	var requester kongproto.ClientSummary
	if caller != nil {
		requester = s.clientSummaryLocked(caller)
	} else {
		requester = kongproto.ClientSummary{ClientID: "server", Connected: true, Principal: p}
	}
	return s.performOnClientLocked(ctx, target, requester, in.Action, in.Args)
}

// performOnClientLocked sends action to target's UI as a reverse RPC and waits
// for its client.reply. The caller holds s.mu, which this releases.
func (s *Server) performOnClientLocked(ctx context.Context, target *clientState, requester kongproto.ClientSummary, action string, args json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	reqID := "perform:" + randomHex(12)
	replyCh := make(chan kongproto.ClientReplyInput, 1)
	s.pendingPerforms[reqID] = pendingPerformEntry{
		target: target,
		ch:     replyCh,
	}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pendingPerforms, reqID)
		s.mu.Unlock()
	}()

	evBytes, _ := json.Marshal(kongproto.ClientPerformEvent{
		RequestID: reqID,
		Action:    action,
		Args:      args,
		Requester: requester,
	})
	target.enqueueEvent("client_perform_requested", evBytes)

	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	select {
	case reply := <-replyCh:
		if reply.Error != "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, reply.Error)
		}
		if len(reply.Result) == 0 {
			return json.RawMessage(`{"ok":true}`), nil
		}
		return reply.Result, nil
	case <-waitCtx.Done():
		return nil, kongproto.NewAPIError(kongproto.ErrCodeTimeout, 504, "timed out waiting for client.reply")
	}
}

func (s *Server) handleClientReply(caller *clientState, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in kongproto.ClientReplyInput
	if err := json.Unmarshal(payload, &in); err != nil || in.RequestID == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "request_id is required")
	}
	s.mu.Lock()
	entry, ok := s.pendingPerforms[in.RequestID]
	s.mu.Unlock()
	if !ok {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "no pending perform request with that id")
	}
	if entry.target == nil || caller == nil || entry.target != caller {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "cannot reply to another client's perform request")
	}
	select {
	case entry.ch <- in:
	default:
	}
	return marshalResp(map[string]any{"replied": true})
}
