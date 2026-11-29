package main

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
)

func qualifyAgentIndex(serverID string, snap agentproto.IndexSnapshot) agentproto.IndexSnapshot {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return snap
	}
	out := snap
	if len(snap.Projects) > 0 {
		out.Projects = make([]agentproto.Project, len(snap.Projects))
		for i, p := range snap.Projects {
			p.ID = qualifyServerEntityID(sid, p.ID)
			out.Projects[i] = p
		}
	}
	if len(snap.Sessions) > 0 {
		out.Sessions = make([]agentproto.Session, len(snap.Sessions))
		for i, s := range snap.Sessions {
			out.Sessions[i] = qualifyAgentSessionStruct(sid, s)
		}
	}
	if len(snap.ArchivedSessions) > 0 {
		out.ArchivedSessions = make([]agentproto.Session, len(snap.ArchivedSessions))
		for i, s := range snap.ArchivedSessions {
			out.ArchivedSessions[i] = qualifyAgentSessionStruct(sid, s)
		}
	}
	return out
}

func qualifyAgentIndexDelta(serverID string, delta agentproto.IndexDelta) agentproto.IndexDelta {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return delta
	}
	out := delta
	if len(delta.Projects) > 0 {
		out.Projects = make([]agentproto.Project, len(delta.Projects))
		for i, p := range delta.Projects {
			p.ID = qualifyServerEntityID(sid, p.ID)
			out.Projects[i] = p
		}
	}
	if len(delta.UpsertedSessions) > 0 {
		out.UpsertedSessions = make([]agentproto.Session, len(delta.UpsertedSessions))
		for i, s := range delta.UpsertedSessions {
			out.UpsertedSessions[i] = qualifyAgentSessionStruct(sid, s)
		}
	}
	if len(delta.RemovedSessionIDs) > 0 {
		out.RemovedSessionIDs = make([]string, len(delta.RemovedSessionIDs))
		for i, id := range delta.RemovedSessionIDs {
			out.RemovedSessionIDs[i] = qualifyServerEntityID(sid, id)
		}
	}
	if len(delta.UpsertedArchivedSessions) > 0 {
		out.UpsertedArchivedSessions = make([]agentproto.Session, len(delta.UpsertedArchivedSessions))
		for i, s := range delta.UpsertedArchivedSessions {
			out.UpsertedArchivedSessions[i] = qualifyAgentSessionStruct(sid, s)
		}
	}
	if len(delta.RemovedArchivedSessionIDs) > 0 {
		out.RemovedArchivedSessionIDs = make([]string, len(delta.RemovedArchivedSessionIDs))
		for i, id := range delta.RemovedArchivedSessionIDs {
			out.RemovedArchivedSessionIDs[i] = qualifyServerEntityID(sid, id)
		}
	}
	return out
}

func (a *app) resyncAgentIndexAsync(serverID string) {
	sid := normalizeServerID(serverID)
	go func() {
		timeout := 10 * time.Second
		if sid != localServerID {
			timeout = 25 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var snap agentproto.IndexSnapshot
		if _, err := a.callAgentRPC(ctx, sid, "agent.index.list", kongproto.AgentIndexListInput{OmitArchived: true}, &snap); err != nil {
			return
		}
		a.postHubUIUpdate(func() {
			if sid == localServerID {
				a.recordLocalAgentIndex(snap)
				a.syncLocalServerActiveTurnsFromIndex()
				a.maybeApplyUpdateWhenIdle()
				a.maybeAdvanceServerUpdate()
				a.pruneStaleBlockSessions()
				a.syncAgentAttachments()
			} else {
				a.recordServerAgentIndex(sid, snap)
			}
			a.invalidateAllWindows()
		})
	}()
}

func qualifyAgentSessionStruct(sid string, s agentproto.Session) agentproto.Session {
	if sid == localServerID {
		return s
	}
	s.ID = qualifyServerEntityID(sid, s.ID)
	s.ProjectID = qualifyServerEntityID(sid, s.ProjectID)
	if s.Lineage.ForkedFromID != "" {
		s.Lineage.ForkedFromID = qualifyServerEntityID(sid, s.Lineage.ForkedFromID)
	}
	if s.Lineage.ParentSessionID != "" {
		s.Lineage.ParentSessionID = qualifyServerEntityID(sid, s.Lineage.ParentSessionID)
	}
	if s.SideChat != nil && s.SideChat.MergeBackSourceSessionID != "" {
		sc := s.SideChat.Clone()
		sc.MergeBackSourceSessionID = qualifyServerEntityID(sid, sc.MergeBackSourceSessionID)
		s.SideChat = sc
	}
	return s
}

func qualifyAgentSessionEvent(serverID string, ev agentproto.SessionEvent) agentproto.SessionEvent {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return ev
	}
	ev.SessionID = qualifyServerEntityID(sid, ev.SessionID)
	if ev.Request != nil {
		reqCopy := *ev.Request
		if reqCopy.SessionID != "" {
			reqCopy.SessionID = qualifyServerEntityID(sid, reqCopy.SessionID)
		}
		if reqCopy.SubagentSessionID != "" {
			reqCopy.SubagentSessionID = qualifyServerEntityID(sid, reqCopy.SubagentSessionID)
		}
		ev.Request = &reqCopy
	}
	if ev.Item != nil && len(ev.Item.Subagents) > 0 {
		itemCopy := *ev.Item
		itemCopy.Subagents = slices.Clone(itemCopy.Subagents)
		for i := range itemCopy.Subagents {
			if itemCopy.Subagents[i].SessionID != "" {
				itemCopy.Subagents[i].SessionID = qualifyServerEntityID(sid, itemCopy.Subagents[i].SessionID)
			}
		}
		ev.Item = &itemCopy
	}
	if len(ev.TurnItems) > 0 {
		itemsCopy := slices.Clone(ev.TurnItems)
		for i := range itemsCopy {
			if len(itemsCopy[i].Subagents) > 0 {
				subs := slices.Clone(itemsCopy[i].Subagents)
				for j := range subs {
					if subs[j].SessionID != "" {
						subs[j].SessionID = qualifyServerEntityID(sid, subs[j].SessionID)
					}
				}
				itemsCopy[i].Subagents = subs
			}
		}
		ev.TurnItems = itemsCopy
	}
	return ev
}

func qualifyTerminalInfos(serverID string, list []kongproto.SessionInfo) []kongproto.SessionInfo {
	sid := normalizeServerID(serverID)
	if sid == localServerID || len(list) == 0 {
		return slices.Clone(list)
	}
	out := make([]kongproto.SessionInfo, len(list))
	for i, info := range list {
		info.ID = qualifyServerEntityID(sid, info.ID)
		info.ProjectID = qualifyServerEntityID(sid, info.ProjectID)
		info.AgentSessionID = qualifyServerEntityID(sid, info.AgentSessionID)
		out[i] = info
	}
	return out
}

func qualifySingleTerminalInfo(serverID string, info kongproto.SessionInfo) kongproto.SessionInfo {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return info
	}
	info.ID = qualifyServerEntityID(sid, info.ID)
	if info.ProjectID != "" {
		info.ProjectID = qualifyServerEntityID(sid, info.ProjectID)
	}
	if info.AgentSessionID != "" {
		info.AgentSessionID = qualifyServerEntityID(sid, info.AgentSessionID)
	}
	return info
}

func (a *app) routeAgentRPC(defaultServerID string, params any) (serverID string, wireParams any) {
	serverID = normalizeServerID(defaultServerID)
	if params == nil {
		return serverID, nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return serverID, params
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return serverID, params
	}
	if explicitSID, ok := m["server_id"].(string); ok && strings.TrimSpace(explicitSID) != "" {
		serverID = normalizeServerID(explicitSID)
		delete(m, "server_id")
	}
	idFields := []string{
		"session_id", "sessionId",
		"project_id", "projectId",
		"parent_session_id", "parentSessionId",
		"origin_session_id", "originSessionId",
		"target_session_id", "targetSessionId",
	}
	mutated := false
	for _, field := range idFields {
		val, ok := m[field].(string)
		if !ok || val == "" {
			continue
		}
		if sid, rawID := splitServerEntityID(val); sid != localServerID {
			serverID = sid
			m[field] = rawID
			mutated = true
		}
	}
	if !mutated && serverID == localServerID {
		return localServerID, params
	}
	rewritten, err := json.Marshal(m)
	if err != nil {
		return serverID, params
	}
	return serverID, json.RawMessage(rewritten)
}

type hostNotConnectedError struct {
	serverID string
}

func (e hostNotConnectedError) Error() string {
	if normalizeServerID(e.serverID) == localServerID {
		return "not connected to local Kong server"
	}
	return "not connected to host " + e.serverID
}

func (a *app) formatAppError(err error) string {
	if err == nil {
		return ""
	}
	var hErr hostNotConnectedError
	if errors.As(err, &hErr) {
		sid := normalizeServerID(hErr.serverID)
		if sid == localServerID {
			return a.msg().AgentStatusOffline()
		}
		return a.msg().RemoteHostNotConnected(a.serverLabel(sid))
	}
	return strings.TrimSpace(err.Error())
}

// callAgentRPC routes an agent RPC to the owning mesh node strictly over Kong's
// single active GatewayClient.
func (a *app) callAgentRPC(ctx context.Context, defaultServerID, method string, params any, target any) (string, error) {
	sid, _, err := a.callAgentRPCWithGeneration(ctx, defaultServerID, method, params, target)
	return sid, err
}

func (a *app) callAgentRPCWithGeneration(ctx context.Context, defaultServerID, method string, params any, target any) (string, uint64, error) {
	sid, wireParams := a.routeAgentRPC(defaultServerID, params)
	gen := a.serverGenFor(sid)

	gw := a.gateway()
	if gw == nil && sid == localServerID && a.winLifecycle.runtimeReady {
		if waited, err := a.awaitLocalConnectClient(ctx); err == nil && waited != nil {
			gw = gateway.WrapKongdClient(waited)
		}
	}
	if gw == nil || !gw.Connected() {
		if cli := a.serverClientFor(sid); cli != nil {
			var decode func(json.RawMessage) error
			if target != nil {
				decode = func(raw json.RawMessage) error {
					if sid != localServerID {
						raw = qualifyAgentRawPayload(sid, raw)
					}
					return json.Unmarshal(raw, target)
				}
			}
			_, err := cli.CallWithDecoder(ctx, method, wireParams, decode)
			return sid, gen, err
		}
		return sid, gen, hostNotConnectedError{serverID: sid}
	}

	if sid == localServerID {
		_, err := gw.CallNode(ctx, "", method, wireParams, target)
		return sid, gen, err
	}
	if target == nil {
		_, err := gw.CallNode(ctx, a.targetNodeID(sid), method, wireParams, nil)
		return sid, gen, err
	}
	raw, _, err := gw.CallNodeRaw(ctx, a.targetNodeID(sid), method, wireParams)
	if err != nil {
		return sid, gen, err
	}
	if len(raw) > 0 && string(raw) != "null" {
		if uErr := json.Unmarshal(qualifyAgentRawPayload(sid, raw), target); uErr != nil {
			return sid, gen, uErr
		}
	}
	return sid, gen, nil
}

func (a *app) canApplyAgentRPCResult(sid, sessionID string, sv *agentSessionView, gen uint64, err error) bool {
	if a.agent.sessions[sessionID] != sv {
		return false
	}
	if err == nil {
		return true
	}
	if sid == localServerID {
		return a.serverGenFor(sid) == gen
	}
	return true
}

func (a *app) canApplyAgentCreateResult(sid string, gen uint64, err error) bool {
	if sid == localServerID {
		return a.serverGenFor(sid) == gen
	}
	return true
}

func (a *app) remoteAttachmentStageTimeout(serverID string, atts []string, media []agentproto.MediaInput) time.Duration {
	if a.isLocalMachineNode(serverID) || (len(atts) == 0 && len(media) == 0) {
		return 35 * time.Second
	}
	seen := make(map[string]struct{}, len(atts)+len(media))
	var totalBytes int64
	addPath := func(raw string) {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			return
		}
		if _, dup := seen[clean]; dup {
			return
		}
		seen[clean] = struct{}{}
		if st, err := os.Stat(clean); err == nil && !st.IsDir() {
			totalBytes += st.Size()
		}
	}
	for _, m := range media {
		localPath := strings.TrimSpace(m.Path)
		if localPath == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "file://") {
			if u, uErr := url.Parse(strings.TrimSpace(m.URL)); uErr == nil && u.Path != "" {
				localPath = u.Path
			}
		}
		if localPath != "" {
			addPath(localPath)
		}
	}
	for _, p := range atts {
		addPath(p)
	}
	const (
		minStageTimeout  = 60 * time.Second
		maxStageTimeout  = 5 * time.Minute
		floorBytesPerSec = 256 << 10
	)
	extra := time.Duration((totalBytes+floorBytesPerSec-1)/floorBytesPerSec) * time.Second
	timeout := 30*time.Second + extra
	if timeout < minStageTimeout {
		return minStageTimeout
	}
	if timeout > maxStageTimeout {
		return maxStageTimeout
	}
	return timeout
}

// stageRemoteTurnAttachments uploads client-picked local files to the target
// mesh node before starting or steering a remote turn.
func (a *app) stageRemoteTurnAttachments(ctx context.Context, serverID string, atts []string, media []agentproto.MediaInput) ([]string, []agentproto.MediaInput, error) {
	if a.isLocalMachineNode(serverID) || (len(atts) == 0 && len(media) == 0) {
		return atts, media, nil
	}
	client := a.activeKongdClient()
	targetNode := a.targetNodeID(serverID)
	if client == nil {
		client = a.serverClientFor(serverID)
		targetNode = ""
	}
	if client == nil {
		return atts, media, nil
	}
	uploaded := make(map[string]string, len(atts)+len(media))
	uploadOnce := func(localPath, name, mimeType string) (string, bool, error) {
		clean := strings.TrimSpace(localPath)
		if clean == "" {
			return localPath, false, nil
		}
		if remotePath, ok := uploaded[clean]; ok {
			return remotePath, true, nil
		}
		st, err := os.Stat(clean)
		if err != nil || st.IsDir() {
			return localPath, false, nil
		}
		if strings.TrimSpace(name) == "" {
			name = filepath.Base(clean)
		}
		remotePath, uErr := client.UploadNodeAttachmentFile(ctx, targetNode, clean, name, mimeType)
		if uErr != nil {
			return "", false, uErr
		}
		uploaded[clean] = remotePath
		return remotePath, true, nil
	}

	var outMedia []agentproto.MediaInput
	if len(media) > 0 {
		outMedia = make([]agentproto.MediaInput, len(media))
		for i, m := range media {
			localPath := strings.TrimSpace(m.Path)
			fromFileURL := false
			if localPath == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "file://") {
				if u, uErr := url.Parse(strings.TrimSpace(m.URL)); uErr == nil && u.Path != "" {
					localPath = u.Path
					fromFileURL = true
				}
			}
			if localPath != "" && (m.URL == "" || fromFileURL) {
				remotePath, ok, uErr := uploadOnce(localPath, m.Name, m.MimeType)
				if uErr != nil {
					return nil, nil, uErr
				}
				if ok {
					m.Path = remotePath
					if fromFileURL {
						m.URL = ""
					}
				}
			}
			outMedia[i] = m
		}
	}

	var outAtts []string
	if len(atts) > 0 {
		outAtts = make([]string, len(atts))
		for i, p := range atts {
			remotePath, ok, uErr := uploadOnce(p, filepath.Base(p), "")
			if uErr != nil {
				return nil, nil, uErr
			}
			if ok {
				outAtts[i] = remotePath
			} else {
				outAtts[i] = p
			}
		}
	}
	return outAtts, outMedia, nil
}

func (a *app) onRemoteProjectAddedForBlock(serverID string, qualifiedRaw json.RawMessage, bindBlockID string) {
	var out struct {
		Project agentproto.Project       `json:"project"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if json.Unmarshal(qualifiedRaw, &out) != nil || out.Project.ID == "" {
		return
	}
	sid := normalizeServerID(serverID)
	a.gw.mu.Lock()
	if out.Index.Revision > 0 || len(out.Index.Projects) > 0 || len(out.Index.Sessions) > 0 {
		if sid != localServerID {
			st := a.gw.nodes[sid]
			if st == nil {
				st = &meshNodeState{serverConnState: serverConnState{gen: 1, connected: true}}
				a.gw.nodes[sid] = st
			}
			st.agentIndex = qualifyAgentIndex(sid, out.Index)
		} else {
			a.gw.localAgentIndex = out.Index
		}
	} else {
		proj := out.Project
		if sid != localServerID {
			proj.ID = qualifyServerEntityID(sid, proj.ID)
			st := a.gw.nodes[sid]
			if st == nil {
				st = &meshNodeState{serverConnState: serverConnState{gen: 1, connected: true}}
				a.gw.nodes[sid] = st
			}
			st.agentIndex.Projects = upsertAgentProject(st.agentIndex.Projects, proj)
		} else {
			a.gw.localAgentIndex.Projects = upsertAgentProject(a.gw.localAgentIndex.Projects, proj)
		}
	}
	a.gw.mu.Unlock()

	delete(a.agent.collapsedProjects, out.Project.ID)
	a.agent.sidebarSearch.selectedProjectID = out.Project.ID
	a.agent.sidebarSearch.selectedProjectAuto = false
	a.rebuildMergedAgentIndex()
	if bindBlockID != "" {
		a.agentSelectProjectForPane(bindBlockID, out.Project.ID)
	} else if _, blk := a.ensureChatTargetInActiveWindow(); blk != nil {
		a.agentSelectProjectForPane(blk.ID, out.Project.ID)
		a.switchChatBlockToDraft(blk, out.Project.ID)
	}
	a.invalidateAllWindows()
}

func upsertAgentProject(list []agentproto.Project, proj agentproto.Project) []agentproto.Project {
	for i := range list {
		if list[i].ID == proj.ID {
			list[i] = proj
			return list
		}
	}
	return append(list, proj)
}

func qualifyAgentRawPayload(serverID string, raw json.RawMessage) json.RawMessage {
	sid := normalizeServerID(serverID)
	if sid == localServerID || len(raw) == 0 {
		return raw
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return raw
	}
	qualifyMapEntityIDs(sid, obj, "")
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

func qualifyMapEntityIDs(sid string, m map[string]any, parentKey string) {
	for k, v := range m {
		switch tv := v.(type) {
		case string:
			switch k {
			case "session_id", "sessionId", "subagent_session_id", "subagentSessionId", "sender_session_id", "project_id", "projectId", "forked_from_id", "forkedFromId", "parent_session_id", "parentSessionId", "origin_session_id", "originSessionId", "target_session_id", "targetSessionId", "merge_back_source_session_id":
				if tv != "" {
					m[k] = qualifyServerEntityID(sid, tv)
				}
			case "id":
				if parentKey == "project" || parentKey == "projects" || parentKey == "session" || parentKey == "sessions" || parentKey == "archived_sessions" || parentKey == "forked_session" {
					if tv != "" {
						m[k] = qualifyServerEntityID(sid, tv)
					}
				}
			}
		case map[string]any:
			qualifyMapEntityIDs(sid, tv, k)
		case []any:
			for _, elem := range tv {
				if sub, ok := elem.(map[string]any); ok {
					qualifyMapEntityIDs(sid, sub, k)
				}
			}
		}
	}
}

func (a *app) recordLocalAgentIndex(snap agentproto.IndexSnapshot) {
	a.recordServerAgentIndex(localServerID, snap)
}

func (a *app) recordLocalMutationAgentIndex(snap *agentproto.IndexSnapshot) {
	a.recordMutationAgentIndex(localServerID, snap)
}

// recordMutationAgentIndex updates a node's index from a mutation RPC reply
// only when the server included a non-empty, non-stale index snapshot.
// Servers omit "index" for FeatureOmitMutationIndex callers and deliver the
// update over ordered agent_index_delta events instead.
func (a *app) recordMutationAgentIndex(serverID string, snap *agentproto.IndexSnapshot) {
	if snap == nil {
		return
	}
	if snap.Revision == 0 && len(snap.Projects) == 0 && len(snap.Sessions) == 0 && len(snap.ArchivedSessions) == 0 && len(snap.Profiles) == 0 {
		return
	}
	sid := normalizeServerID(serverID)
	if snap.Revision > 0 {
		var curRev uint64
		a.gw.mu.RLock()
		if sid == localServerID {
			curRev = a.gw.localAgentIndex.Revision
		} else if st := a.gw.nodes[sid]; st != nil {
			curRev = st.agentIndex.Revision
		}
		a.gw.mu.RUnlock()
		if curRev > 0 && snap.Revision < curRev {
			return
		}
	}
	a.recordServerAgentIndex(sid, *snap)
}

func (a *app) recordServerAgentIndex(serverID string, snap agentproto.IndexSnapshot) {
	sid := normalizeServerID(serverID)
	a.gw.mu.Lock()
	hasRemote := len(a.gw.hosts) > 0
	if !hasRemote {
		for _, st := range a.gw.nodes {
			if st != nil && !st.Summary.IsIngress {
				hasRemote = true
				break
			}
		}
	}
	if sid == localServerID {
		a.gw.localAgentIndex = snap
		if a.server.client != nil && snap.Revision > 0 {
			a.server.client.RecordAgentIndexRevision(snap.Revision)
		}
	} else {
		st := a.gw.nodes[sid]
		if st == nil {
			st = &meshNodeState{serverConnState: serverConnState{gen: 1, connected: true}}
			a.gw.nodes[sid] = st
		}
		st.agentIndex = qualifyAgentIndex(sid, snap)
		if a.server.client != nil && snap.Revision > 0 && strings.TrimSpace(st.Summary.InstanceID) != "" {
			a.server.client.RecordPeerAgentIndexRevision(sid, st.Summary.InstanceID, snap.Revision)
		}
	}
	if len(snap.ArchivedSessions) > 0 {
		if a.gw.archivedLoaded == nil {
			a.gw.archivedLoaded = make(map[string]bool)
		}
		a.gw.archivedLoaded[sid] = true
	}
	a.gw.mu.Unlock()
	if sid == localServerID {
		a.agent.indexLoaded = true
	}
	a.scheduleClientCacheSaveNodeIndex(sid, a.currentServerInstanceIDFor(sid), snap)

	if sid == localServerID && !hasRemote {
		a.applyAgentIndex(snap)
		return
	}
	a.rebuildMergedAgentIndex()
}

func (a *app) rebuildMergedAgentIndex() {
	a.gw.mu.RLock()
	merged := a.gw.localAgentIndex
	merged.Projects = slices.Clone(merged.Projects)
	merged.Sessions = slices.Clone(merged.Sessions)
	merged.ArchivedSessions = slices.Clone(merged.ArchivedSessions)
	seenHost := make(map[string]bool, len(a.gw.hosts)+len(a.gw.nodes))
	for _, h := range a.gw.hosts {
		if h.Disabled {
			continue
		}
		st := a.gw.nodes[h.ID]
		if st == nil || st.Summary.IsIngress {
			continue
		}
		seenHost[h.ID] = true
		merged.Projects = append(merged.Projects, st.agentIndex.Projects...)
		merged.Sessions = append(merged.Sessions, st.agentIndex.Sessions...)
		merged.ArchivedSessions = append(merged.ArchivedSessions, st.agentIndex.ArchivedSessions...)
	}
	for id, st := range a.gw.nodes {
		if st == nil || st.Summary.IsIngress || seenHost[id] || st.record.Disabled {
			continue
		}
		seenHost[id] = true
		idx := st.agentIndex
		if len(idx.Projects) == 0 && len(idx.Sessions) == 0 && len(idx.ArchivedSessions) == 0 && st.inMesh {
			idx = qualifyAgentIndex(id, st.Summary.AgentIndex)
		}
		merged.Projects = append(merged.Projects, idx.Projects...)
		merged.Sessions = append(merged.Sessions, idx.Sessions...)
		merged.ArchivedSessions = append(merged.ArchivedSessions, idx.ArchivedSessions...)
	}
	a.gw.mu.RUnlock()
	a.applyAgentIndex(merged)
}

func (a *app) onRemoteHostAgentDisconnected(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	a.gw.mu.Lock()
	if cur := a.gw.nodes[sid]; cur != nil {
		cur.providers.daemonLoading = false
		cur.providers.antigravityLoading = false
		cur.providers.antigravityAutoRefreshed = false
	}
	a.gw.mu.Unlock()
	if a.agent.binExtB.extBinariesServerLoading != nil {
		delete(a.agent.binExtB.extBinariesServerLoading, sid)
	}
	if a.agent.binExtB.extBinariesServerLoaded != nil {
		delete(a.agent.binExtB.extBinariesServerLoaded, sid)
	}
	if a.agent.binExtB.extBinariesServerFailedAt != nil {
		delete(a.agent.binExtB.extBinariesServerFailedAt, sid)
	}
	if a.settingsDeferred.remoteDevices != nil {
		if r := a.settingsDeferred.remoteDevices[sid]; r != nil {
			r.claudeForm.statusQuery = nil
		}
	}
	if a.agent.prefetchActive != nil {
		delete(a.agent.prefetchActive, sid)
	}
	for id := range a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			delete(a.agent.attached, id)
		}
	}
	for pid := range a.agent.statCaches.skillsLoading {
		if ownerSID, _ := splitServerEntityID(pid); ownerSID == sid {
			delete(a.agent.statCaches.skillsLoading, pid)
		}
	}
	for id, sv := range a.agent.sessions {
		if sv == nil {
			continue
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			sv.stopDetachTimer()
			sv.hydration.attachOp++
			sv.hydration.attachInFlight = false
			sv.hydration.hydrating = false
			if sv.hydration.hydrated {
				sv.hydration.needsHydrate = true
			}
		}
	}
}

func (a *app) prepareReattachSessionsForServer(serverID string, sameEpoch bool) {
	sid := normalizeServerID(serverID)
	if !sameEpoch {
		a.invalidateImageThumbFreshnessForServer(sid)
	}
	if a.agent.prefetchActive != nil {
		delete(a.agent.prefetchActive, sid)
	}
	for id := range a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			delete(a.agent.attached, id)
		}
	}
	for id, view := range a.agent.sessions {
		if view == nil {
			continue
		}
		ownerSID, _ := splitServerEntityID(id)
		if ownerSID == sid {
			view.stopDetachTimer()
			view.hydration.attachOp++
			view.hydration.attachInFlight = false
			view.hydration.hydrating = false
			if sameEpoch && view.hydration.hydrated {
				view.hydration.needsHydrate = false
			} else {
				view.lastSeq = 0
				if view.hydration.hydrated {
					view.hydration.needsHydrate = true
				}
			}
		}
	}
}

func (a *app) reattachDisconnectedSessionsForServer(serverID string, sameEpoch bool) {
	a.prepareReattachSessionsForServer(serverID, sameEpoch)
	a.syncAgentAttachments()
}

func (a *app) serverGenFor(serverID string) uint64 {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.server.gen
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if st := a.gw.nodes[sid]; st != nil && st.gen > 0 {
		return st.gen
	}
	return a.server.gen
}

func (a *app) applyRemoteTerminalSessionIndex(serverID string, list []kongproto.SessionInfo) []kongproto.SessionInfo {
	sid := normalizeServerID(serverID)
	qualified := qualifyTerminalInfos(sid, list)
	a.gw.mu.Lock()
	if st := a.gw.nodes[sid]; st != nil {
		st.terminals = qualified
	}
	a.gw.mu.Unlock()

	var liveCwds []struct {
		blockID string
		cwd     string
	}
	a.term.mu.Lock()
	if a.term.sessions == nil {
		a.term.sessions = make(map[string]kongproto.SessionInfo)
	}
	prefix := "@" + sid + "/"
	for k := range a.term.sessions {
		if strings.HasPrefix(k, prefix) {
			delete(a.term.sessions, k)
		}
	}
	for _, info := range qualified {
		a.term.sessions[info.ID] = info
	}
	for blockID, v := range a.term.views {
		if v == nil || !strings.HasPrefix(v.terminalID, prefix) {
			continue
		}
		if info, ok := a.term.sessions[v.terminalID]; ok {
			v.info = info
			v.hasInfo = true
			if strings.TrimSpace(info.Cwd) != "" {
				liveCwds = append(liveCwds, struct {
					blockID string
					cwd     string
				}{blockID: blockID, cwd: info.Cwd})
			}
		}
	}
	a.term.mu.Unlock()

	for _, item := range liveCwds {
		if blk, _, _ := a.findTerminalBlock(item.blockID); blk != nil {
			a.setTerminalBlockCwd(blk, item.cwd)
		}
	}
	return qualified
}
