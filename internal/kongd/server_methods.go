//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongrpc"
	"kong/internal/termsvc"
)

type pendingPerformEntry struct {
	target *controlConn
	ch     chan kongrpc.ClientReplyInput
}

// stopBlockedLocked reports why server.stop must be refused unless the caller
// already confirmed the interruption. The remoteHost check is re-read here, after
// the caller's first probe, so a share that started in between still wins.
func (s *Server) stopBlockedLocked(force bool) *kongrpc.APIError {
	if force {
		return nil
	}
	if turns := s.activeTurnCountLocked(); turns > 0 {
		return kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, fmt.Sprintf("server has %d active turn(s); stopping requires confirmation (force)", turns))
	}
	if streams, leases := s.remoteHost.Busy(); streams > 0 || leases > 0 {
		return kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, fmt.Sprintf("server is sharing the desktop (%d screen session(s), %d control lease(s)); stopping requires confirmation (force)", streams, leases))
	}
	return nil
}

func (s *Server) statusLocked(caller *kongrpc.Principal) kongrpc.ServerStatus {
	var youCopy *kongrpc.Principal
	if caller != nil {
		cp := *caller
		youCopy = &cp
	}
	viewers, leases := s.remoteHost.Busy()
	card := s.currentNodeCardLocked()
	caps := card.Capabilities
	return kongrpc.ServerStatus{
		APIRevision:     kongrpc.CurrentAPIRevision,
		HostID:          s.hostID,
		HostLabel:       s.currentHostLabelLocked(),
		Settings:        s.settings,
		Network:         s.networkForCallerLocked(caller),
		Clients:         s.clientInfosLocked(),
		Running:         true,
		PID:             os.Getpid(),
		InstanceID:      s.instanceID,
		Version:         kongrpc.Version,
		ResponsiblePath: s.responsiblePath,
		Endpoint:        s.cfg.Endpoint,
		SocketPath:      s.cfg.SocketPath,
		StateDir:        s.cfg.StateDir,
		StartedAt:       s.startedAt,
		UptimeSec:       int64(time.Since(s.startedAt).Seconds()),
		ExitEmpty:       s.cfg.ExitEmpty,
		ClientCount:     len(s.clients),
		Config: kongrpc.ConfigSummary{
			Generation:  s.configGen,
			PluginCount: len(s.listPluginsLocked()),
		},
		Listeners:     slices.Clone(s.listeners),
		You:           youCopy,
		ServerDomain:  ServerDomainID(),
		ActiveTurns:   s.activeTurnCountLocked(),
		ScreenViewers: viewers,
		ControlLeases: leases,
		Capabilities:  &caps,
		NodeCard:      &card,
	}
}

// activeTurnCountLocked counts sessions whose turn a server restart would cut.
func (s *Server) activeTurnCountLocked() int {
	if s.agent == nil {
		return 0
	}
	return s.agent.ActiveTurnCount()
}

func (s *Server) clientSummaryLocked(cl *clientState) kongrpc.ClientSummary {
	return kongrpc.ClientSummary{
		ClientID:  cl.ID,
		Connected: cl.ActiveConn != nil,
		Info:      cl.Info,
		Principal: cl.Principal,
	}
}

func isMeshPeerClient(cl *clientState) bool {
	return cl != nil && cl.Info != nil && strings.EqualFold(strings.TrimSpace(cl.Info.Kind), "mesh_peer")
}

func (s *Server) broadcastNodeEventRawLocked(nodeID, evType string, raw json.RawMessage) {
	for _, cl := range s.clients {
		if cl.ActiveConn != nil && !isMeshPeerClient(cl) {
			cl.ActiveConn.enqueueNodeEvent(nodeID, evType, raw)
		}
	}
}

func shouldSkipBroadcastForMeshPeer(evType string) bool {
	switch evType {
	case "creation_changed", "workspace_layout_changed",
		"hosts_changed", "client_joined", "client_left", "client_changed":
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
		if cl.ActiveConn == nil || (skipPeer && isMeshPeerClient(cl)) {
			continue
		}
		if raw == nil {
			raw, _ = json.Marshal(payload)
		}
		cl.ActiveConn.enqueueEvent(evType, raw)
	}
}

func (s *Server) broadcastAgentIndexLocked(wireSnap agentsvc.IndexSnapshot) {
	var delta agentsvc.IndexDelta
	hasDelta := false
	if s.agentSubState.hasLastWireIndex {
		if wireSnap.Revision > 0 && wireSnap.Revision < s.agentSubState.lastWireMaxRev {
			return
		}
		var changed bool
		delta, changed = agentsvc.ComputeIndexDelta(s.agentSubState.lastWireIndex, wireSnap)
		if !changed {
			if wireSnap.Revision > s.agentSubState.lastWireMaxRev {
				s.agentSubState.lastWireMaxRev = wireSnap.Revision
			}
			s.agentSubState.deltaRing.advanceNoOp(wireSnap.Revision)
			return
		}
		if wireSnap.Revision <= s.agentSubState.lastWireMaxRev {
			s.agentSubState.deltaRing.reset(0)
			hasDelta = false
		} else {
			if s.agentSubState.lastWireMaxRev > delta.BaseRevision {
				delta.BaseMaxRevision = s.agentSubState.lastWireMaxRev
			}
			hasDelta = true
			s.agentSubState.deltaRing.record(delta)
		}
	} else {
		s.agentSubState.deltaRing.reset(wireSnap.Revision)
	}
	s.agentSubState.lastWireIndex = wireSnap
	if wireSnap.Revision >= s.agentSubState.lastWireMaxRev {
		s.agentSubState.lastWireMaxRev = wireSnap.Revision
	}
	s.agentSubState.hasLastWireIndex = true

	var rawDelta json.RawMessage
	var rawSnap json.RawMessage
	for _, cl := range s.clients {
		cc := cl.ActiveConn
		if cc == nil {
			continue
		}
		if hasDelta && cc.supportsFeature(kongrpc.FeatureAgentIndexDelta) {
			if rawDelta == nil {
				rawDelta, _ = json.Marshal(delta)
			}
			cc.enqueueEvent("agent_index_delta", rawDelta)
			continue
		}
		if rawSnap == nil {
			rawSnap, _ = json.Marshal(wireSnap)
		}
		cc.enqueueEvent("agent_index_changed", rawSnap)
	}
}

func marshalResp(v any) (json.RawMessage, *kongrpc.APIError) {
	switch tv := v.(type) {
	case agentsvc.IndexSnapshot:
		v = agentsvc.ProjectIndexForWire(tv)
	case *agentsvc.IndexSnapshot:
		if tv != nil {
			proj := agentsvc.ProjectIndexForWire(*tv)
			v = &proj
		}
	case agentsvc.Session:
		v = agentsvc.StripInternalSessionFields(tv)
	case *agentsvc.Session:
		if tv != nil {
			clean := agentsvc.StripInternalSessionFields(*tv)
			v = &clean
		}
	case agentsvc.EnqueueTurnResult:
		tv.Session = agentsvc.StripInternalSessionFields(tv.Session)
		v = tv
	case agentsvc.SteerQueuedTurnResult:
		tv.Session = agentsvc.StripInternalSessionFields(tv.Session)
		v = tv
	case agentsvc.HydrateResult:
		tv.Session = agentsvc.StripInternalSessionFields(tv.Session)
		v = tv
	case *agentsvc.HydrateResult:
		if tv != nil {
			cp := *tv
			cp.Session = agentsvc.StripInternalSessionFields(cp.Session)
			v = &cp
		}
	case kongrpc.BootstrapOutput:
		if !tv.AgentIndexUnchanged {
			tv.AgentIndex = agentsvc.ProjectIndexForWire(tv.AgentIndex)
		}
		v = tv
	case map[string]any:
		if idx, ok := tv["index"]; ok {
			switch iv := idx.(type) {
			case agentsvc.IndexSnapshot:
				tv["index"] = agentsvc.ProjectIndexForWire(iv)
			case *agentsvc.IndexSnapshot:
				if iv != nil {
					proj := agentsvc.ProjectIndexForWire(*iv)
					tv["index"] = &proj
				}
			}
		}
		if sessVal, ok := tv["session"]; ok {
			switch sv := sessVal.(type) {
			case agentsvc.Session:
				tv["session"] = agentsvc.StripInternalSessionFields(sv)
			case *agentsvc.Session:
				if sv != nil {
					clean := agentsvc.StripInternalSessionFields(*sv)
					tv["session"] = &clean
				}
			}
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeInternal, 500, err.Error())
	}
	return json.RawMessage(b), nil
}

func (s *Server) handleServerBootstrap(ctx context.Context, cc *controlConn, p kongrpc.Principal, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	var in kongrpc.BootstrapInput
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &in)
	}
	isMeshPeer := in.PeerOnly || (cc != nil && cc.client != nil && cc.client.Info != nil &&
		strings.EqualFold(strings.TrimSpace(cc.client.Info.Kind), "mesh_peer"))
	var terminals []termsvc.SessionInfo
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
	var hosts []kongrpc.HostRecord
	var extSnap kongrpc.PluginCatalogOutput
	if !in.Lite {
		if !isMeshPeer && s.transports.hosts != nil {
			if hOut, hErr := s.transports.hosts.list(sameUserManagement(p)); hErr == nil {
				hosts = filterSelfHostRecords(hOut.Hosts, s.hostID)
			}
		}
		if s.extMgr != nil {
			extSnap = s.extMgr.CatalogSnapshot(ctx)
		} else {
			extSnap.Catalog = kongrpc.BuiltInExtensionCatalog()
		}
	}
	agentIndex := s.agent.Index()
	omitArch := in.OmitArchived || isMeshPeer
	var indexUnchanged bool
	var indexDeltas []agentsvc.IndexDelta
	if in.KnownIndexRevision > 0 &&
		strings.TrimSpace(in.KnownInstanceID) != "" &&
		strings.TrimSpace(in.KnownInstanceID) == s.instanceID {
		s.mu.Lock()
		deltas, unchanged, ok := s.agentSubState.deltaRing.catchUp(in.KnownIndexRevision, agentIndex.Revision, omitArch)
		s.mu.Unlock()
		if unchanged {
			indexUnchanged = true
			agentIndex = agentsvc.IndexSnapshot{}
		} else if ok {
			indexDeltas = deltas
			agentIndex = agentsvc.IndexSnapshot{}
		}
	}
	if !indexUnchanged && len(indexDeltas) == 0 && omitArch {
		agentIndex.ArchivedSessions = nil
	}
	var drafts map[string]agentsvc.ComposerDraft
	var meshProf *kongrpc.MeshProfile
	var nodeCfg *kongrpc.NodeConfig
	var wsLayout *kongrpc.WorkspaceLayoutDocument
	var meshNodes []kongrpc.MeshNodeSummary
	if !in.Lite {
		nc := s.RedactedNodeConfig()
		nodeCfg = &nc
		if s.agent != nil {
			drafts = s.agent.ListDrafts()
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
	s.mu.Lock()
	clientID := ""
	if cc != nil && cc.client != nil {
		clientID = cc.client.ID
	}
	out := kongrpc.BootstrapOutput{
		ClientID:            clientID,
		ServerStatus:        s.statusLocked(&p),
		AgentIndex:          agentIndex,
		AgentIndexUnchanged: indexUnchanged,
		AgentIndexDeltas:    indexDeltas,
		Terminals:           terminals,
		DataTickets:         dataTickets,
	}
	if !in.Lite {
		out.Extensions = extSnap.Extensions
		out.NodeConfig = nodeCfg
		out.Drafts = drafts
		if !isMeshPeer {
			out.Plugins = s.listPluginsLocked()
			out.ExtCatalog = extSnap.Catalog
			out.Hosts = hosts
			out.MeshProfile = meshProf
			out.WorkspaceLayout = wsLayout
			out.MeshNodes = meshNodes
		}
	}
	s.mu.Unlock()
	return marshalResp(out)
}

func (s *Server) dispatchMethod(ctx context.Context, cc *controlConn, p kongrpc.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	if strings.HasPrefix(method, "management.") {
		return s.dispatchManagement(ctx, cc, p, method, payload)
	}
	switch method {
	// --- Server Lifecycle & Introspection ---
	case "server.status":
		s.mu.Lock()
		st := s.statusLocked(&p)
		s.mu.Unlock()
		return marshalResp(st)

	case "server.whoami":
		respPath := ""
		if sameUserManagement(p) || p.Transport == "internal" {
			respPath = s.responsiblePath
		}
		return marshalResp(kongrpc.WhoAmIOutput{
			You:             p,
			HostID:          s.hostID,
			ServerUID:       os.Getuid(),
			ServerPID:       os.Getpid(),
			ResponsiblePath: respPath,
		})

	case "server.bootstrap":
		return s.handleServerBootstrap(ctx, cc, p, payload)

	case "server.stop":
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeRefused, 403, "server.stop requires a same-user Unix peer.")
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
			reason = kongrpc.StopReasonStopping
		}
		s.mu.Lock()
		if apiErr := s.stopBlockedLocked(in.Force); apiErr != nil {
			s.mu.Unlock()
			return nil, apiErr
		}
		if in.IfIdle {
			callerID := ""
			if cc != nil && cc.client != nil {
				callerID = cc.client.ID
			}
			active := 0
			for id, cl := range s.clients {
				if id == callerID {
					continue
				}
				if cl.ActiveConn != nil || (!cl.DisconnectedAt.IsZero() && time.Since(cl.DisconnectedAt) < s.reconnectGracePeriodFor(cl)) {
					active++
				}
			}
			if active > 0 {
				s.mu.Unlock()
				return nil, kongrpc.NewAPIError(kongrpc.ErrCodeConflict, 409, fmt.Sprintf("server is busy (%d other active clients)", active))
			}
		}
		s.lifecycle.stopReason = reason
		if reason == kongrpc.StopReasonRestarting {
			s.lifecycle.presenceState = kongrpc.NodePresenceRestarting
		} else {
			s.lifecycle.presenceState = kongrpc.NodePresenceStopped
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
		plugins := s.listPluginsLocked()
		s.mu.Unlock()
		return marshalResp(map[string]any{
			"generation": gen,
			"plugins":    plugins,
		})

	case "help.all":
		return marshalResp(s.buildHelpObject())

	// --- Reverse RPC ---
	case "client.perform":
		return s.handleClientPerform(ctx, cc, p, payload)

	case "client.reply":
		return s.handleClientReply(cc, payload)
	}

	if strings.HasPrefix(method, "agent.") {
		return s.dispatchAgentMethod(ctx, cc, method, payload)
	}
	if strings.HasPrefix(method, "provider.") {
		return s.dispatchProviderMethod(ctx, cc, method, payload)
	}
	if strings.HasPrefix(method, "kong.cli.") {
		return s.dispatchCLIRuntimeMethod(ctx, cc, method, payload)
	}
	if strings.HasPrefix(method, "usage.") {
		return s.dispatchUsageMethod(ctx, cc, method, payload)
	}
	if strings.HasPrefix(method, "creation.") {
		return s.dispatchCreationMethod(ctx, p, method, payload)
	}

	// Check custom Go methods registered via Server.RegisterMethod.
	s.mu.Lock()
	goEntry, hasGo := s.goMethods[method]
	s.mu.Unlock()
	if hasGo {
		res, apiErr := goEntry.handler(ctx, p, payload)
		if apiErr != nil {
			return nil, apiErr
		}
		return marshalResp(res)
	}

	return nil, kongrpc.NewAPIError(kongrpc.ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown method %q", method))
}

func (s *Server) handleClientPerform(ctx context.Context, cc *controlConn, p kongrpc.Principal, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	var in kongrpc.ClientPerformInput
	if err := json.Unmarshal(payload, &in); err != nil || in.Action == "" {
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "action is required")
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
			if cl.ActiveConn != nil && cl.Info != nil && cl.Info.Kind == "app" && cl.Principal.Transport == "unix" {
				target = cl
				break
			}
		}
		if target == nil && in.Action != "relaunch_app" {
			for _, cl := range s.clients {
				if cl.ActiveConn != nil && cl.Info != nil && cl.Info.Kind == "app" {
					target = cl
					break
				}
			}
		}
		if target == nil && in.Action != "relaunch_app" {
			for _, cl := range s.clients {
				if cl.ActiveConn != nil {
					target = cl
					break
				}
			}
		}
	}
	if target == nil {
		s.mu.Unlock()
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeNotFound, 404, "target client not found")
	}
	if target.ActiveConn == nil {
		s.mu.Unlock()
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeClientUnavailable, 409, "target client is disconnected")
	}
	isSelfCall := cc != nil && cc.client == target
	if !isSelfCall && !sameUserManagement(p) && p.Transport != "internal" && !target.RemoteControl {
		s.mu.Unlock()
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeRefused, 403, "Remote Control is disabled in the target client.")
	}

	reqID := "perform:" + randomHex(12)
	replyCh := make(chan kongrpc.ClientReplyInput, 1)
	targetConn := target.ActiveConn
	s.pendingPerforms[reqID] = pendingPerformEntry{
		target: targetConn,
		ch:     replyCh,
	}

	var requester kongrpc.ClientSummary
	if cc != nil && cc.client != nil {
		requester = s.clientSummaryLocked(cc.client)
	} else {
		requester = kongrpc.ClientSummary{ClientID: "server", Connected: true, Principal: p}
	}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pendingPerforms, reqID)
		s.mu.Unlock()
	}()

	evBytes, _ := json.Marshal(kongrpc.ClientPerformEvent{
		RequestID: reqID,
		Action:    in.Action,
		Args:      in.Args,
		Requester: requester,
	})
	targetConn.enqueueEvent("client_perform_requested", evBytes)

	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	select {
	case reply := <-replyCh:
		if reply.Error != "" {
			return nil, kongrpc.NewAPIError(kongrpc.ErrCodeRefused, 403, reply.Error)
		}
		if len(reply.Result) == 0 {
			return json.RawMessage(`{"ok":true}`), nil
		}
		return reply.Result, nil
	case <-waitCtx.Done():
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeTimeout, 504, "timed out waiting for client.reply")
	}
}

func (s *Server) handleClientReply(cc *controlConn, payload json.RawMessage) (json.RawMessage, *kongrpc.APIError) {
	var in kongrpc.ClientReplyInput
	if err := json.Unmarshal(payload, &in); err != nil || in.RequestID == "" {
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeBadRequest, 400, "request_id is required")
	}
	s.mu.Lock()
	entry, ok := s.pendingPerforms[in.RequestID]
	s.mu.Unlock()
	if !ok {
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeNotFound, 404, "no pending perform request with that id")
	}
	if entry.target == nil || cc == nil || entry.target != cc {
		return nil, kongrpc.NewAPIError(kongrpc.ErrCodeRefused, 403, "cannot reply to another client's perform request")
	}
	select {
	case entry.ch <- in:
	default:
	}
	return marshalResp(map[string]any{"replied": true})
}
