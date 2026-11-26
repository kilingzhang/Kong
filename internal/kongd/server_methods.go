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
	"kong/internal/termsvc"
)

type pendingPerformEntry struct {
	target *controlConn
	ch     chan ClientReplyInput
}

// stopBlockedLocked reports why server.stop must be refused unless the caller
// already confirmed the interruption. The remoteHost check is re-read here, after
// the caller's first probe, so a share that started in between still wins.
func (s *Server) stopBlockedLocked(force bool) *APIError {
	if force {
		return nil
	}
	if turns := s.activeTurnCountLocked(); turns > 0 {
		return NewAPIError(ErrCodeConflict, 409, fmt.Sprintf("server has %d active turn(s); stopping requires confirmation (force)", turns))
	}
	if streams, leases := s.remoteHost.Busy(); streams > 0 || leases > 0 {
		return NewAPIError(ErrCodeConflict, 409, fmt.Sprintf("server is sharing the desktop (%d screen session(s), %d control lease(s)); stopping requires confirmation (force)", streams, leases))
	}
	return nil
}

func (s *Server) statusLocked(caller *Principal) ServerStatus {
	var youCopy *Principal
	if caller != nil {
		cp := *caller
		youCopy = &cp
	}
	viewers, leases := s.remoteHost.Busy()
	card := s.currentNodeCardLocked()
	caps := card.Capabilities
	return ServerStatus{
		APIRevision:     CurrentAPIRevision,
		HostID:          s.hostID,
		HostLabel:       s.currentHostLabelLocked(),
		Settings:        s.settings,
		Network:         s.networkForCallerLocked(caller),
		Clients:         s.clientInfosLocked(),
		Running:         true,
		PID:             os.Getpid(),
		InstanceID:      s.instanceID,
		Version:         Version,
		ResponsiblePath: s.responsiblePath,
		Endpoint:        s.cfg.Endpoint,
		SocketPath:      s.cfg.SocketPath,
		StateDir:        s.cfg.StateDir,
		StartedAt:       s.startedAt,
		UptimeSec:       int64(time.Since(s.startedAt).Seconds()),
		ExitEmpty:       s.cfg.ExitEmpty,
		ClientCount:     len(s.clients),
		Config: ConfigSummary{
			Generation:   s.configGen,
			ScriptEngine: "moejs",
			PluginCount:  len(s.jsPlugins),
		},
		Listeners:     slices.Clone(s.listeners),
		You:           youCopy,
		StateRevision: s.stateRev,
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

func (s *Server) stateSnapshotLocked() StateSnapshot {
	cp := make(map[string]any, len(s.stateData))
	for k, v := range s.stateData {
		cp[k] = v
	}
	return StateSnapshot{
		Revision:  s.stateRev,
		Data:      cp,
		UpdatedAt: s.stateUpdatedAt,
	}
}

func (s *Server) clientSummaryLocked(cl *clientState) ClientSummary {
	return ClientSummary{
		ClientID:  cl.ID,
		Connected: cl.ActiveConn != nil,
		Info:      cl.Info,
		Principal: cl.Principal,
	}
}

func (s *Server) broadcastNodeEventRawLocked(nodeID, evType string, raw json.RawMessage) {
	for _, cl := range s.clients {
		if cl.ActiveConn != nil {
			cl.ActiveConn.enqueueNodeEvent(nodeID, evType, raw)
		}
	}
}

func (s *Server) broadcastAllLocked(evType string, payload any) {
	if evType == "network_changed" || evType == "server_settings_changed" {
		if s.meshRegistrar != nil {
			s.meshRegistrar.wakeNow()
		}
		s.broadcastNodeCardIfChangedLocked()
	}
	raw, _ := json.Marshal(payload)
	for _, cl := range s.clients {
		if cl.ActiveConn != nil {
			cl.ActiveConn.enqueueEvent(evType, raw)
		}
	}
	if srvScript := s.serverScript; srvScript != nil {
		go srvScript.emitEvent(context.Background(), evType, raw)
	}
}

func (s *Server) broadcastAgentIndexLocked(wireSnap agentsvc.IndexSnapshot) {
	var delta agentsvc.IndexDelta
	hasDelta := false
	if s.hasLastWireIndex {
		if wireSnap.Revision > 0 && wireSnap.Revision < s.lastWireMaxRev {
			return
		}
		var changed bool
		delta, changed = agentsvc.ComputeIndexDelta(s.lastWireIndex, wireSnap)
		if !changed {
			if wireSnap.Revision > s.lastWireMaxRev {
				s.lastWireMaxRev = wireSnap.Revision
			}
			return
		}
		if s.lastWireMaxRev > delta.BaseRevision {
			delta.BaseMaxRevision = s.lastWireMaxRev
		}
		hasDelta = true
	}
	s.lastWireIndex = wireSnap
	s.lastWireMaxRev = wireSnap.Revision
	s.hasLastWireIndex = true

	var rawDelta json.RawMessage
	var rawSnap json.RawMessage
	for _, cl := range s.clients {
		cc := cl.ActiveConn
		if cc == nil {
			continue
		}
		if hasDelta && cc.supportsFeature(FeatureAgentIndexDelta) {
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
	if srvScript := s.serverScript; srvScript != nil {
		if rawSnap == nil {
			rawSnap, _ = json.Marshal(wireSnap)
		}
		go srvScript.emitEvent(context.Background(), "agent_index_changed", rawSnap)
	}
}

func marshalResp(v any) (json.RawMessage, *APIError) {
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
	case BootstrapOutput:
		tv.AgentIndex = agentsvc.ProjectIndexForWire(tv.AgentIndex)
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
		return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
	}
	return json.RawMessage(b), nil
}

func (s *Server) dispatchMethod(ctx context.Context, cc *controlConn, p Principal, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	if strings.HasPrefix(method, "management.") {
		return s.dispatchManagement(ctx, cc, p, method, payload)
	}
	if strings.HasPrefix(method, "server.tailscale.") {
		return s.dispatchTailscaleMethod(ctx, cc, p, method, payload)
	}
	switch method {
	// --- Server Lifecycle & Introspection ---
	case "server.status":
		s.mu.Lock()
		st := s.statusLocked(&p)
		s.mu.Unlock()
		return marshalResp(st)

	case "server.version":
		return marshalResp(VersionInfo{
			Version:        Version,
			ControlProto:   ControlProtocol,
			APIMinRevision: MinAPIRevision,
			APIMaxRevision: CurrentAPIRevision,
			ScriptRuntime:  "github.com/MoeForge/moejs",
		})

	case "server.whoami":
		respPath := ""
		if sameUserManagement(p) || p.Transport == "internal" {
			respPath = s.responsiblePath
		}
		return marshalResp(WhoAmIOutput{
			You:             p,
			HostID:          s.hostID,
			ServerUID:       os.Getuid(),
			ServerPID:       os.Getpid(),
			ResponsiblePath: respPath,
		})

	case "server.bootstrap":
		var in BootstrapInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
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
		var hosts []HostRecord
		var extSnap PluginCatalogOutput
		if !in.Lite {
			if s.hosts != nil {
				if hOut, hErr := s.hosts.list(sameUserManagement(p)); hErr == nil {
					hosts = filterSelfHostRecords(hOut.Hosts, s.hostID)
				}
			}
			if s.extMgr != nil {
				extSnap = s.extMgr.CatalogSnapshot(ctx)
			} else {
				extSnap.Catalog = BuiltInExtensionCatalog()
			}
		}
		var agentIndex = s.agent.Index()
		var drafts map[string]agentsvc.ComposerDraft
		var meshProf *MeshProfile
		var nodeCfg *NodeConfig
		var wsLayout *WorkspaceLayoutDocument
		var meshNodes []MeshNodeSummary
		if !in.Lite {
			mp := s.MeshProfileSnapshot()
			meshProf = &mp
			nc := s.RedactedNodeConfig()
			nodeCfg = &nc
			wl := s.WorkspaceLayoutSnapshot()
			wsLayout = &wl
			if s.agent != nil {
				drafts = s.agent.ListDrafts()
			}
			if s.peerHub != nil {
				meshNodes = s.peerHub.MeshNodes(sameUserManagement(p))
			}
		}
		s.mu.Lock()
		clientID := ""
		if cc != nil && cc.client != nil {
			clientID = cc.client.ID
		}
		out := BootstrapOutput{
			ClientID:     clientID,
			ServerStatus: s.statusLocked(&p),
			AgentIndex:   agentIndex,
			Terminals:    terminals,
			DataTickets:  dataTickets,
		}
		if !in.Lite {
			out.State = s.stateSnapshotLocked()
			out.Plugins = s.listPluginsLocked()
			out.Extensions = extSnap.Extensions
			out.ExtCatalog = extSnap.Catalog
			out.Hosts = hosts
			out.MeshProfile = meshProf
			out.NodeConfig = nodeCfg
			out.WorkspaceLayout = wsLayout
			out.Drafts = drafts
			out.MeshNodes = meshNodes
		}
		s.mu.Unlock()
		return marshalResp(out)

	case "server.stop":
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, NewAPIError(ErrCodeRefused, 403, "server.stop requires a same-user Unix peer.")
		}
		var in struct {
			IfIdle bool `json:"if_idle"`
			// Force marks a stop the user already confirmed. Without it a
			// server with running turns refuses to go down, so no script or
			// stray caller can silently cut live sessions.
			Force bool `json:"force"`
		}
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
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
				return nil, NewAPIError(ErrCodeConflict, 409, fmt.Sprintf("server is busy (%d other active clients)", active))
			}
		}
		s.mu.Unlock()
		if flag, ok := ctx.Value(shutdownAfterResponseKey{}).(*bool); ok {
			*flag = true
		} else {
			go s.triggerShutdown()
		}
		return marshalResp(map[string]any{"stopping": true})

	case "server.config_reload", "plugin.reload":
		s.mu.Lock()
		s.reloadPluginsAndConfigLocked()
		s.configGen++
		gen := s.configGen
		plugins := s.listPluginsLocked()
		pDiags := slices.Clone(s.pluginDiags)
		sDiags := slices.Clone(s.scriptDiags)
		s.broadcastAllLocked("keymap_changed", map[string]any{"generation": gen})
		for _, pl := range plugins {
			if pl.Runtime == "moejs" {
				s.broadcastAllLocked("plugin_changed", pl)
			}
		}
		s.mu.Unlock()
		return marshalResp(map[string]any{
			"generation":         gen,
			"plugins":            plugins,
			"plugin_diagnostics": pDiags,
			"script_diagnostics": sDiags,
		})

	case "plugin.list":
		s.mu.Lock()
		plugins := s.listPluginsLocked()
		pDiags := slices.Clone(s.pluginDiags)
		s.mu.Unlock()
		return marshalResp(map[string]any{
			"plugins":     plugins,
			"diagnostics": pDiags,
		})

	case "help.all":
		return marshalResp(s.buildHelpObject())

	// --- Generic Shared State Store ---
	case "state.get":
		s.mu.Lock()
		snap := s.stateSnapshotLocked()
		s.mu.Unlock()
		return marshalResp(snap)

	case "state.set":
		var in struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || in.Data == nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "data object is required")
		}
		s.mu.Lock()
		snap, apiErr := s.commitStateLocked(in.Data)
		s.mu.Unlock()
		if apiErr != nil {
			return nil, apiErr
		}
		return marshalResp(snap)

	case "state.patch":
		var in struct {
			Merge *bool          `json:"merge,omitempty"`
			Patch map[string]any `json:"patch"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || in.Patch == nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "patch object is required")
		}
		merge := true
		if in.Merge != nil {
			merge = *in.Merge
		}
		s.mu.Lock()
		next := make(map[string]any, len(s.stateData)+len(in.Patch))
		if merge {
			for k, v := range s.stateData {
				next[k] = v
			}
		}
		for k, v := range in.Patch {
			if v == nil {
				delete(next, k)
			} else {
				next[k] = v
			}
		}
		snap, apiErr := s.commitStateLocked(next)
		s.mu.Unlock()
		if apiErr != nil {
			return nil, apiErr
		}
		return marshalResp(snap)

	// --- Client Management, moejs Scripts, Keymaps & Reverse RPC ---
	case "client.list":
		s.mu.Lock()
		out := make([]ClientSummary, 0, len(s.clients))
		for _, cl := range s.clients {
			out = append(out, s.clientSummaryLocked(cl))
		}
		s.mu.Unlock()
		return marshalResp(map[string]any{"clients": out})

	case "client.inspect":
		var in struct {
			ClientID string `json:"client_id"`
		}
		_ = json.Unmarshal(payload, &in)
		s.mu.Lock()
		targetID := in.ClientID
		if targetID == "" && cc != nil && cc.client != nil {
			targetID = cc.client.ID
		}
		cl, ok := s.clients[targetID]
		if !ok {
			s.mu.Unlock()
			return nil, NewAPIError(ErrCodeNotFound, 404, "client not found")
		}
		sum := s.clientSummaryLocked(cl)
		s.mu.Unlock()
		return marshalResp(sum)

	case "client.set_label":
		var in struct {
			Label string `json:"label"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid payload")
		}
		if cc == nil || cc.client == nil {
			return nil, NewAPIError(ErrCodeConflict, 409, "requires a client connection")
		}
		s.mu.Lock()
		if cc.client.Info == nil {
			cc.client.Info = &ClientSelfInfo{}
		}
		cc.client.Info.Label = in.Label
		sum := s.clientSummaryLocked(cc.client)
		s.broadcastAllLocked("client_changed", sum)
		s.mu.Unlock()
		return marshalResp(sum)

	case "client.set_script":
		return s.handleClientSetScript(cc, p, payload)

	case "client.keymap":
		return s.handleClientKeymap(cc)

	case "client.key":
		return s.handleClientKey(ctx, cc, p, payload)

	case "client.action":
		return s.handleClientAction(ctx, cc, p, payload)

	case "client.perform":
		return s.handleClientPerform(ctx, cc, p, payload)

	case "client.reply":
		return s.handleClientReply(cc, payload)
	}

	if strings.HasPrefix(method, "agent.") || strings.HasPrefix(method, "codex.") {
		return s.dispatchAgentMethod(ctx, cc, method, payload)
	}
	if strings.HasPrefix(method, "antigravity.") {
		return s.dispatchAntigravityMethod(ctx, cc, method, payload)
	}
	if strings.HasPrefix(method, "claude.") {
		return s.dispatchClaudeMethod(ctx, cc, method, payload)
	}
	if strings.HasPrefix(method, "cli.runtime.") || strings.HasPrefix(method, "kong.cli.") {
		return s.dispatchCLIRuntimeMethod(ctx, cc, method, payload)
	}
	if strings.HasPrefix(method, "usage.") {
		return s.dispatchUsageMethod(ctx, cc, method, payload)
	}
	if strings.HasPrefix(method, "creation.") {
		return s.dispatchCreationMethod(ctx, p, method, payload)
	}

	// 1. Check custom Go methods registered via Server.RegisterMethod.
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

	// 2. Check `<plugin_name>.<short_method>` across loaded moejs JS/TS plugins.
	s.mu.Lock()
	var matchedPlugin *MoeJSPlugin
	var shortMethod string
	for pName, pl := range s.jsPlugins {
		prefix := pName + "."
		if strings.HasPrefix(method, prefix) {
			short := strings.TrimPrefix(method, prefix)
			if short != "" && !strings.Contains(short, ".") {
				matchedPlugin = pl
				shortMethod = short
				break
			}
		}
	}
	s.mu.Unlock()
	if matchedPlugin != nil {
		return matchedPlugin.Call(ctx, shortMethod, payload)
	}

	return nil, NewAPIError(ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown method %q", method))
}

func (s *Server) handleClientSetScript(cc *controlConn, p Principal, payload json.RawMessage) (json.RawMessage, *APIError) {
	if cc == nil || cc.client == nil {
		return nil, NewAPIError(ErrCodeConflict, 409, "client.set_script requires a client connection")
	}
	var in SetScriptInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}

	caller := func(ctx context.Context, method string, raw json.RawMessage) (json.RawMessage, *APIError) {
		return s.dispatchMethod(ctx, cc, p, method, raw)
	}
	bundle, diags := compileScriptBundle(in.Scripts, caller, s.logger)

	s.mu.Lock()
	cc.client.Script = bundle
	s.mu.Unlock()

	return marshalResp(SetScriptOutput{
		Bindings:    bundle.bindingKeys(),
		Diagnostics: diags,
	})
}

func (s *Server) handleClientKeymap(cc *controlConn) (json.RawMessage, *APIError) {
	var entries []KeymapEntry
	s.mu.Lock()
	srvScript := s.serverScript
	var cliScript *scriptBundle
	if cc != nil && cc.client != nil {
		cliScript = cc.client.Script
	}
	s.mu.Unlock()

	entries = append(entries, srvScript.keymapEntries("config")...)
	entries = append(entries, cliScript.keymapEntries("client")...)
	return marshalResp(map[string]any{"bindings": entries})
}

func (s *Server) handleClientKey(ctx context.Context, cc *controlConn, p Principal, payload json.RawMessage) (json.RawMessage, *APIError) {
	var in struct {
		Key  string         `json:"key"`
		Data map[string]any `json:"data,omitempty"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Key) == "" {
		return nil, NewAPIError(ErrCodeBadRequest, 400, "key is required")
	}

	s.mu.Lock()
	var cliScript *scriptBundle
	clientID := ""
	if cc != nil && cc.client != nil {
		cliScript = cc.client.Script
		clientID = cc.client.ID
	}
	srvScript := s.serverScript
	s.mu.Unlock()

	evCtx := map[string]any{
		"key":       in.Key,
		"client_id": clientID,
		"data":      in.Data,
	}

	if handled, delegated, res, apiErr := cliScript.runKey(ctx, in.Key, evCtx); handled {
		if apiErr != nil {
			return nil, apiErr
		}
		if delegated != "" {
			actPayload, _ := json.Marshal(map[string]any{"action": delegated, "args": in.Data})
			return s.handleClientAction(ctx, cc, p, actPayload)
		}
		return marshalResp(map[string]any{"handled": true, "source": "client", "result": res})
	}

	if handled, delegated, res, apiErr := srvScript.runKey(ctx, in.Key, evCtx); handled {
		if apiErr != nil {
			return nil, apiErr
		}
		if delegated != "" {
			actPayload, _ := json.Marshal(map[string]any{"action": delegated, "args": in.Data})
			return s.handleClientAction(ctx, cc, p, actPayload)
		}
		return marshalResp(map[string]any{"handled": true, "source": "config", "result": res})
	}

	return marshalResp(map[string]any{"handled": false})
}

func (s *Server) handleClientAction(ctx context.Context, cc *controlConn, p Principal, payload json.RawMessage) (json.RawMessage, *APIError) {
	var in struct {
		Action string          `json:"action"`
		Args   json.RawMessage `json:"args,omitempty"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || in.Action == "" {
		return nil, NewAPIError(ErrCodeBadRequest, 400, "action is required")
	}

	s.mu.Lock()
	var cliScript *scriptBundle
	clientID := ""
	if cc != nil && cc.client != nil {
		cliScript = cc.client.Script
		clientID = cc.client.ID
	}
	srvScript := s.serverScript
	s.mu.Unlock()

	actCtx := map[string]any{
		"action":    in.Action,
		"client_id": clientID,
	}

	if found, res, apiErr := cliScript.runAction(ctx, in.Action, actCtx, in.Args); found {
		return res, apiErr
	}
	if found, res, apiErr := srvScript.runAction(ctx, in.Action, actCtx, in.Args); found {
		return res, apiErr
	}

	return s.dispatchMethod(ctx, cc, p, in.Action, in.Args)
}

func (s *Server) handleClientPerform(ctx context.Context, cc *controlConn, p Principal, payload json.RawMessage) (json.RawMessage, *APIError) {
	var in ClientPerformInput
	if err := json.Unmarshal(payload, &in); err != nil || in.Action == "" {
		return nil, NewAPIError(ErrCodeBadRequest, 400, "action is required")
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
		return nil, NewAPIError(ErrCodeNotFound, 404, "target client not found")
	}
	if target.ActiveConn == nil {
		s.mu.Unlock()
		return nil, NewAPIError(ErrCodeClientUnavailable, 409, "target client is disconnected")
	}
	isSelfCall := cc != nil && cc.client == target
	if !isSelfCall && !sameUserManagement(p) && p.Transport != "internal" && !target.RemoteControl {
		s.mu.Unlock()
		return nil, NewAPIError(ErrCodeRefused, 403, "Remote Control is disabled in the target client.")
	}

	reqID := "perform:" + randomHex(12)
	replyCh := make(chan ClientReplyInput, 1)
	targetConn := target.ActiveConn
	s.pendingPerforms[reqID] = pendingPerformEntry{
		target: targetConn,
		ch:     replyCh,
	}

	var requester ClientSummary
	if cc != nil && cc.client != nil {
		requester = s.clientSummaryLocked(cc.client)
	} else {
		requester = ClientSummary{ClientID: "server", Connected: true, Principal: p}
	}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pendingPerforms, reqID)
		s.mu.Unlock()
	}()

	evBytes, _ := json.Marshal(ClientPerformEvent{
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
			return nil, NewAPIError(ErrCodeRefused, 403, reply.Error)
		}
		if len(reply.Result) == 0 {
			return json.RawMessage(`{"ok":true}`), nil
		}
		return reply.Result, nil
	case <-waitCtx.Done():
		return nil, NewAPIError(ErrCodeTimeout, 504, "timed out waiting for client.reply")
	}
}

func (s *Server) handleClientReply(cc *controlConn, payload json.RawMessage) (json.RawMessage, *APIError) {
	var in ClientReplyInput
	if err := json.Unmarshal(payload, &in); err != nil || in.RequestID == "" {
		return nil, NewAPIError(ErrCodeBadRequest, 400, "request_id is required")
	}
	s.mu.Lock()
	entry, ok := s.pendingPerforms[in.RequestID]
	s.mu.Unlock()
	if !ok {
		return nil, NewAPIError(ErrCodeNotFound, 404, "no pending perform request with that id")
	}
	if entry.target == nil || cc == nil || entry.target != cc {
		return nil, NewAPIError(ErrCodeRefused, 403, "cannot reply to another client's perform request")
	}
	select {
	case entry.ch <- in:
	default:
	}
	return marshalResp(map[string]any{"replied": true})
}
