package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
)

func QualifyAgentIndex(serverID string, snap agentproto.IndexSnapshot) agentproto.IndexSnapshot {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		return snap
	}
	out := snap
	if len(snap.Projects) > 0 {
		out.Projects = make([]agentproto.Project, len(snap.Projects))
		for i, p := range snap.Projects {
			p.ID = pathfmt.QualifyServerEntityID(sid, p.ID)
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
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		return delta
	}
	out := delta
	if len(delta.Projects) > 0 {
		out.Projects = make([]agentproto.Project, len(delta.Projects))
		for i, p := range delta.Projects {
			p.ID = pathfmt.QualifyServerEntityID(sid, p.ID)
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
			out.RemovedSessionIDs[i] = pathfmt.QualifyServerEntityID(sid, id)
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
			out.RemovedArchivedSessionIDs[i] = pathfmt.QualifyServerEntityID(sid, id)
		}
	}
	return out
}

func (g *Manager) ResyncAgentIndexAsync(serverID string) {
	sid := pathfmt.NormalizeServerID(serverID)
	go func() {
		ctx := context.Background()
		var snap agentproto.IndexSnapshot
		if _, err := g.CallAgentRPC(ctx, sid, "agent.index.list", kongproto.AgentIndexListInput{OmitArchived: true}, &snap); err != nil {
			return
		}
		g.host.PostHubUIUpdate(func() {
			if sid == LocalServerID {
				g.RecordLocalAgentIndex(snap)
				g.SyncLocalServerActiveTurnsFromIndex()
				g.host.MaybeApplyUpdateWhenIdle()
				g.host.MaybeAdvanceServerUpdate()
				g.host.PruneStaleBlockSessions()
				g.host.SyncAgentAttachments()
			} else {
				g.RecordServerAgentIndex(sid, snap)
				g.host.PruneStaleBlockSessions()
				g.host.SyncAgentAttachments()
			}
			g.host.InvalidateAllWindows()
		})
	}()
}

func qualifyAgentSessionStruct(sid string, s agentproto.Session) agentproto.Session {
	if sid == LocalServerID {
		return s
	}
	s.ID = pathfmt.QualifyServerEntityID(sid, s.ID)
	s.ProjectID = pathfmt.QualifyServerEntityID(sid, s.ProjectID)
	if s.Lineage.ForkedFromID != "" {
		s.Lineage.ForkedFromID = pathfmt.QualifyServerEntityID(sid, s.Lineage.ForkedFromID)
	}
	if s.Lineage.ParentSessionID != "" {
		s.Lineage.ParentSessionID = pathfmt.QualifyServerEntityID(sid, s.Lineage.ParentSessionID)
	}
	if s.Lineage.SpawnedBySessionID != "" {
		s.Lineage.SpawnedBySessionID = pathfmt.QualifyServerEntityID(sid, s.Lineage.SpawnedBySessionID)
	}
	if s.Lineage.WakeParentSessionID != "" {
		s.Lineage.WakeParentSessionID = pathfmt.QualifyServerEntityID(sid, s.Lineage.WakeParentSessionID)
	}
	if s.SideChat != nil && s.SideChat.MergeBackSourceSessionID != "" {
		sc := s.SideChat.Clone()
		sc.MergeBackSourceSessionID = pathfmt.QualifyServerEntityID(sid, sc.MergeBackSourceSessionID)
		s.SideChat = sc
	}
	return s
}

func qualifyAgentSessionEvent(serverID string, ev agentproto.SessionEvent) agentproto.SessionEvent {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		return ev
	}
	ev.SessionID = pathfmt.QualifyServerEntityID(sid, ev.SessionID)
	if ev.Request != nil {
		reqCopy := *ev.Request
		if reqCopy.SessionID != "" {
			reqCopy.SessionID = pathfmt.QualifyServerEntityID(sid, reqCopy.SessionID)
		}
		if reqCopy.SubagentSessionID != "" {
			reqCopy.SubagentSessionID = pathfmt.QualifyServerEntityID(sid, reqCopy.SubagentSessionID)
		}
		ev.Request = &reqCopy
	}
	if ev.Item != nil && (len(ev.Item.Subagents) > 0 || ev.Item.SessionProposal != nil) {
		itemCopy := *ev.Item
		qualifyTurnItemEntityIDs(sid, &itemCopy)
		ev.Item = &itemCopy
	}
	if len(ev.TurnItems) > 0 {
		itemsCopy := slices.Clone(ev.TurnItems)
		for i := range itemsCopy {
			qualifyTurnItemEntityIDs(sid, &itemsCopy[i])
		}
		ev.TurnItems = itemsCopy
	}
	return ev
}

func qualifyTurnItemEntityIDs(sid string, it *agentproto.TurnItem) {
	if it == nil {
		return
	}
	if len(it.Subagents) > 0 {
		subs := slices.Clone(it.Subagents)
		for i := range subs {
			if subs[i].SessionID != "" {
				subs[i].SessionID = pathfmt.QualifyServerEntityID(sid, subs[i].SessionID)
			}
		}
		it.Subagents = subs
	}
	if it.SessionProposal != nil {
		prop := it.SessionProposal.Clone()
		if prop.CallerSessionID != "" {
			prop.CallerSessionID = pathfmt.QualifyServerEntityID(sid, prop.CallerSessionID)
		}
		if prop.CreatedSessionID != "" {
			prop.CreatedSessionID = pathfmt.QualifyServerEntityID(sid, prop.CreatedSessionID)
		}
		if prop.ProjectID != "" {
			prop.ProjectID = pathfmt.QualifyServerEntityID(sid, prop.ProjectID)
		}
		if src := strings.TrimSpace(prop.SourceSessionID); src != "" && !strings.EqualFold(src, "self") {
			prop.SourceSessionID = pathfmt.QualifyServerEntityID(sid, prop.SourceSessionID)
		}
		it.SessionProposal = prop
	}
}

// QualifyTerminalInfo names a terminal of serverID, its project and its chat as
// this client knows them. The chat can live on another computer.
func (g *Manager) QualifyTerminalInfo(serverID string, info kongproto.SessionInfo) kongproto.SessionInfo {
	sid := pathfmt.NormalizeServerID(serverID)
	info.ID = pathfmt.QualifyServerEntityID(sid, info.ID)
	info.ProjectID = pathfmt.QualifyServerEntityID(sid, info.ProjectID)
	if info.AgentSessionHost != "" {
		sid = g.ServerIDForDevice(info.AgentSessionHost)
	}
	info.AgentSessionID = pathfmt.QualifyServerEntityID(sid, info.AgentSessionID)
	return info
}

// RouteAgentRPC picks the server for a call from the IDs in its params, and
// returns the params with the IDs that server knows. A server_id decides. Then
// a chat does, which can live on another computer than its project, and only
// then a project.
func (g *Manager) RouteAgentRPC(defaultServerID string, params any) (serverID string, wireParams any) {
	serverID = pathfmt.NormalizeServerID(defaultServerID)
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
	mutated, decided := false, false
	if explicitSID, ok := m["server_id"].(string); ok && strings.TrimSpace(explicitSID) != "" {
		serverID, decided = pathfmt.NormalizeServerID(explicitSID), true
		delete(m, "server_id")
		mutated = true
	}
	// own returns id as its server knows it. An ID that names no server is one of
	// the default server.
	own := func(id string) string {
		sid, rawID := pathfmt.SplitServerEntityID(id)
		if sid != LocalServerID {
			if mutated = true; !decided {
				serverID = sid
			}
		}
		decided = true
		return rawID
	}
	for _, field := range []string{
		"session_id", "sessionId",
		"parent_session_id", "parentSessionId",
		"origin_session_id", "originSessionId",
		"target_session_id", "targetSessionId",
	} {
		if id, _ := m[field].(string); id != "" {
			m[field] = own(id)
		}
	}
	if list, ok := m["session_ids"].([]any); ok {
		for i := range list {
			if id, _ := list[i].(string); id != "" {
				list[i] = own(id)
			}
		}
	}
	for _, field := range []string{"project_id", "projectId"} {
		if id, _ := m[field].(string); id != "" {
			m[field] = own(id)
		}
	}
	if !mutated && serverID == LocalServerID {
		return LocalServerID, params
	}
	rewritten, err := json.Marshal(m)
	if err != nil {
		return serverID, params
	}
	return serverID, json.RawMessage(rewritten)
}

type HostNotConnectedError struct {
	ServerID string
}

func (e HostNotConnectedError) Error() string {
	if pathfmt.NormalizeServerID(e.ServerID) == LocalServerID {
		return "not connected to local Kong server"
	}
	return "not connected to host " + e.ServerID
}

func (g *Manager) FormatAppError(err error) string {
	if err == nil {
		return ""
	}
	var hErr HostNotConnectedError
	if errors.As(err, &hErr) {
		sid := pathfmt.NormalizeServerID(hErr.ServerID)
		if sid == LocalServerID {
			return g.host.Msg().AgentStatusOffline()
		}
		return g.host.Msg().RemoteHostNotConnected(g.ServerLabel(sid))
	}
	if apiErr, ok := kongproto.AsAPIError(err); ok && apiErr.Device != "" {
		device := g.ServerLabel(g.ServerIDForDevice(apiErr.Device))
		switch apiErr.Code {
		case kongproto.ErrCodeFilesOffline:
			return g.host.Msg().ChatFilesOfflineFmt(device)
		}
	}
	return strings.TrimSpace(err.Error())
}

// callAgentRPC routes an agent RPC to the owning mesh node strictly over Kong's
// single active GatewayClient.
func (g *Manager) CallAgentRPC(ctx context.Context, defaultServerID, method string, params any, target any) (string, error) {
	sid, _, err := g.CallAgentRPCWithGeneration(ctx, defaultServerID, method, params, target)
	return sid, err
}

func (g *Manager) CallAgentRPCWithGeneration(ctx context.Context, defaultServerID, method string, params any, target any) (string, uint64, error) {
	sid, wireParams := g.RouteAgentRPC(defaultServerID, params)
	gen := g.ServerGenFor(sid)
	err := g.callAgentServer(ctx, sid, method, wireParams, target)
	return sid, gen, err
}

func (g *Manager) callAgentServer(ctx context.Context, sid, method string, wireParams, target any) error {
	gw := g.Gateway()
	if gw == nil && sid == LocalServerID && g.host.IsRuntimeReady() {
		if waited, err := g.AwaitLocalConnectClient(ctx); err == nil && waited != nil {
			gw = WrapKongdClient(waited)
		}
	}
	if gw == nil || !gw.Connected() {
		if cli := g.ServerClientFor(sid); cli != nil {
			var decode func(json.RawMessage) error
			if target != nil {
				decode = func(raw json.RawMessage) error {
					return json.Unmarshal(g.qualifyReply(sid, raw), target)
				}
			}
			return cli.CallWithDecoder(ctx, method, wireParams, decode)
		}
		return HostNotConnectedError{ServerID: sid}
	}

	if target == nil {
		return gw.CallNode(ctx, g.TargetNodeID(sid), method, wireParams, nil)
	}
	raw, err := gw.CallNodeRaw(ctx, g.TargetNodeID(sid), method, wireParams)
	if err != nil {
		return err
	}
	if len(raw) > 0 && string(raw) != "null" {
		return json.Unmarshal(g.qualifyReply(sid, raw), target)
	}
	return nil
}

func (g *Manager) CanApplyAgentRPCResult(sid, sessionID string, sv *agentchat.SessionCore, gen uint64, err error) bool {
	if g.host.LookupSessionCore(sessionID) != sv {
		return false
	}
	if err == nil {
		return true
	}
	if sid == LocalServerID {
		return g.ServerGenFor(sid) == gen
	}
	return true
}

func (g *Manager) CanApplyAgentCreateResult(sid string, gen uint64, err error) bool {
	if sid == LocalServerID {
		return g.ServerGenFor(sid) == gen
	}
	return true
}

func (g *Manager) RemoteAttachmentStageTimeout(serverID string, atts []string, media []agentproto.MediaInput) time.Duration {
	if g.IsLocalMachineNode(serverID) || (len(atts) == 0 && len(media) == 0) {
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

// StageRemoteTurnAttachments uploads client-picked local files to the target
// mesh node before starting or steering a remote turn, rewriting both structured
// media/attachment paths and inline citation paths to their uploaded destinations.
func (g *Manager) StageRemoteTurnAttachments(ctx context.Context, serverID, prompt string, atts []string, media []agentproto.MediaInput) (string, []string, []agentproto.MediaInput, error) {
	if g.IsLocalMachineNode(serverID) || (len(atts) == 0 && len(media) == 0) {
		return prompt, atts, media, nil
	}
	client := g.ActiveKongdClient()
	targetNode := g.TargetNodeID(serverID)
	if client == nil {
		client = g.ServerClientFor(serverID)
		targetNode = ""
	}
	if client == nil {
		return prompt, atts, media, nil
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
		if cleaned := filepath.Clean(clean); cleaned != clean {
			uploaded[cleaned] = remotePath
		}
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
					return "", nil, nil, uErr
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
				return "", nil, nil, uErr
			}
			if ok {
				outAtts[i] = remotePath
			} else {
				outAtts[i] = p
			}
		}
	}
	return citation.RewriteFilePaths(prompt, uploaded), outAtts, outMedia, nil
}

func (g *Manager) OnRemoteProjectAddedForBlock(serverID string, qualifiedRaw json.RawMessage, bindBlockID string) {
	var out struct {
		Project agentproto.Project       `json:"project"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if json.Unmarshal(qualifiedRaw, &out) != nil || out.Project.ID == "" {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	g.rt.Mu.Lock()
	if out.Index.Revision > 0 || len(out.Index.Projects) > 0 || len(out.Index.Sessions) > 0 {
		if sid != LocalServerID {
			st := g.rt.Nodes[sid]
			if st == nil {
				st = &MeshNodeState{ServerConnState: ServerConnState{Gen: 1, Connected: true}}
				g.rt.Nodes[sid] = st
			}
			st.AgentIndex = QualifyAgentIndex(sid, out.Index)
		} else {
			g.rt.LocalAgentIndex = out.Index
		}
	} else {
		proj := out.Project
		if sid != LocalServerID {
			proj.ID = pathfmt.QualifyServerEntityID(sid, proj.ID)
			st := g.rt.Nodes[sid]
			if st == nil {
				st = &MeshNodeState{ServerConnState: ServerConnState{Gen: 1, Connected: true}}
				g.rt.Nodes[sid] = st
			}
			st.AgentIndex.Projects = UpsertAgentProject(st.AgentIndex.Projects, proj)
		} else {
			g.rt.LocalAgentIndex.Projects = UpsertAgentProject(g.rt.LocalAgentIndex.Projects, proj)
		}
	}
	g.rt.Mu.Unlock()

	g.host.OnRemoteProjectAdded(out.Project.ID, bindBlockID)
	g.RebuildMergedAgentIndex()
	g.host.InvalidateAllWindows()
}

func UpsertAgentProject(list []agentproto.Project, proj agentproto.Project) []agentproto.Project {
	for i := range list {
		if list[i].ID == proj.ID {
			list[i] = proj
			return list
		}
	}
	return append(list, proj)
}

func QualifyAgentRawPayload(serverID string, raw json.RawMessage) json.RawMessage {
	return qualifyPayload(serverID, raw, pathfmt.NormalizeServerID)
}

// qualifyReply is the reply of a server with IDs that name their server. A chat
// is named after the computer it lives on, and its project after its own.
func (g *Manager) qualifyReply(serverID string, raw json.RawMessage) json.RawMessage {
	return qualifyPayload(serverID, raw, g.ServerIDForDevice)
}

func qualifyPayload(serverID string, raw json.RawMessage, serverOf func(device string) string) json.RawMessage {
	sid := pathfmt.NormalizeServerID(serverID)
	if len(raw) == 0 || sid == LocalServerID && !bytes.Contains(raw, []byte(`"project_host"`)) && !bytes.Contains(raw, []byte(`"spawned_by_device"`)) {
		return raw
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return raw
	}
	qualifyMapEntityIDs(sid, obj, "", serverOf)
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

func qualifyMapEntityIDs(sid string, m map[string]any, parentKey string, serverOf func(device string) string) {
	projectServer, spawnerServer := sid, sid
	if host, _ := m["project_host"].(string); host != "" {
		projectServer = serverOf(host)
	}
	if device, _ := m["spawned_by_device"].(string); device != "" {
		spawnerServer = serverOf(device)
	}
	for k, v := range m {
		switch tv := v.(type) {
		case string:
			switch k {
			case "session_id", "sessionId", "subagent_session_id", "subagentSessionId", "sender_session_id", "forked_from_id", "forkedFromId", "parent_session_id", "parentSessionId", "caller_session_id", "callerSessionId", "created_session_id", "createdSessionId", "origin_session_id", "originSessionId", "target_session_id", "targetSessionId", "merge_back_source_session_id":
				if tv != "" {
					m[k] = pathfmt.QualifyServerEntityID(sid, tv)
				}
			case "project_id", "projectId":
				if tv != "" {
					m[k] = pathfmt.QualifyServerEntityID(projectServer, tv)
				}
			case "spawned_by_session_id", "spawnedBySessionId", "wake_parent_session_id", "wakeParentSessionId":
				if tv != "" {
					m[k] = pathfmt.QualifyServerEntityID(spawnerServer, tv)
				}
			case "source_session_id", "sourceSessionId":
				if tv != "" && !strings.EqualFold(strings.TrimSpace(tv), "self") {
					m[k] = pathfmt.QualifyServerEntityID(sid, tv)
				}
			case "id":
				if host, _ := m["host"].(map[string]any); parentKey == "project" && host != nil {
					// A project that the chat's computer only knows of.
					if device, _ := host["device"].(string); device != "" {
						m[k] = pathfmt.QualifyServerEntityID(serverOf(device), tv)
						continue
					}
				}
				if parentKey == "project" || parentKey == "projects" || parentKey == "session" || parentKey == "sessions" || parentKey == "archived_sessions" || parentKey == "forked_session" {
					if tv != "" {
						m[k] = pathfmt.QualifyServerEntityID(sid, tv)
					}
				}
			}
		case map[string]any:
			qualifyMapEntityIDs(sid, tv, k, serverOf)
		case []any:
			for i, elem := range tv {
				switch sub := elem.(type) {
				case map[string]any:
					qualifyMapEntityIDs(sid, sub, k, serverOf)
				case string:
					switch k {
					case "settled_ids", "session_ids", "archived_ids", "unarchived_ids", "updated_ids":
						if sub != "" {
							tv[i] = pathfmt.QualifyServerEntityID(sid, sub)
						}
					}
				}
			}
		}
	}
}

func (g *Manager) RecordLocalAgentIndex(snap agentproto.IndexSnapshot) {
	g.RecordServerAgentIndex(LocalServerID, snap)
}

func (g *Manager) RecordLocalMutationAgentIndex(snap *agentproto.IndexSnapshot) {
	g.RecordMutationAgentIndex(LocalServerID, snap)
}

// recordMutationAgentIndex updates a node's index from a mutation RPC reply
// only when the server included a non-empty, non-stale index snapshot.
// Servers omit "index" for FeatureOmitMutationIndex callers and deliver the
// update over ordered agent_index_delta events instead.
func (g *Manager) RecordMutationAgentIndex(serverID string, snap *agentproto.IndexSnapshot) {
	if snap == nil {
		return
	}
	if snap.Revision == 0 && len(snap.Projects) == 0 && len(snap.Sessions) == 0 && len(snap.ArchivedSessions) == 0 && len(snap.Profiles) == 0 {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	g.RecordServerAgentIndex(sid, *snap)
}

func (g *Manager) RecordServerAgentIndex(serverID string, snap agentproto.IndexSnapshot) {
	sid := pathfmt.NormalizeServerID(serverID)
	// Every index path funnels through here, so a stale snapshot (for example
	// a resync reply racing an ordered delta event) must not overwrite a newer
	// index. Snapshots without a revision are always applied.
	if snap.Revision > 0 {
		g.rt.Mu.RLock()
		var curRev uint64
		if sid == LocalServerID {
			curRev = g.rt.LocalAgentIndex.Revision
		} else if st := g.rt.Nodes[sid]; st != nil {
			curRev = st.AgentIndex.Revision
		}
		g.rt.Mu.RUnlock()
		if curRev > 0 && snap.Revision < curRev {
			return
		}
	}
	g.rt.Mu.Lock()
	hasRemote := len(g.rt.Hosts) > 0
	if !hasRemote {
		for _, st := range g.rt.Nodes {
			if st != nil && !st.Summary.IsIngress {
				hasRemote = true
				break
			}
		}
	}
	if sid == LocalServerID {
		g.rt.LocalAgentIndex = snap
		if g.srv.Client != nil && snap.Revision > 0 {
			g.srv.Client.RecordAgentIndexRevision(snap.Revision)
		}
	} else {
		st := g.rt.Nodes[sid]
		if st == nil {
			st = &MeshNodeState{ServerConnState: ServerConnState{Gen: 1, Connected: true}}
			g.rt.Nodes[sid] = st
		}
		st.AgentIndex = QualifyAgentIndex(sid, snap)
		if g.srv.Client != nil && snap.Revision > 0 && strings.TrimSpace(st.Summary.InstanceID) != "" {
			g.srv.Client.RecordPeerAgentIndexRevision(sid, st.Summary.InstanceID, snap.Revision)
		}
	}
	if len(snap.ArchivedSessions) > 0 {
		if g.rt.ArchivedLoaded == nil {
			g.rt.ArchivedLoaded = make(map[string]bool)
		}
		g.rt.ArchivedLoaded[sid] = true
	}
	g.rt.Mu.Unlock()
	g.BumpStateRev()
	if sid == LocalServerID {
		g.host.SetAgentIndexLoaded(true)
	}
	g.ScheduleClientCacheSaveNodeIndex(sid, g.CurrentServerInstanceIDFor(sid), snap)

	if sid == LocalServerID && !hasRemote {
		g.host.ApplyAgentIndex(g.withChatsInProjects(snap))
		return
	}
	g.RebuildMergedAgentIndex()
}

func (g *Manager) RebuildMergedAgentIndex() {
	g.rt.Mu.RLock()
	merged := g.rt.LocalAgentIndex
	merged.Projects = slices.Clone(merged.Projects)
	merged.Sessions = slices.Clone(merged.Sessions)
	merged.ArchivedSessions = slices.Clone(merged.ArchivedSessions)
	merged.ProjectRefs = slices.Clone(merged.ProjectRefs)
	seenHost := make(map[string]bool, len(g.rt.Hosts)+len(g.rt.Nodes))
	for _, h := range g.rt.Hosts {
		if h.Disabled {
			continue
		}
		st := g.rt.Nodes[h.ID]
		if st == nil || st.Summary.IsIngress {
			continue
		}
		seenHost[h.ID] = true
		merged.Projects = append(merged.Projects, st.AgentIndex.Projects...)
		merged.Sessions = append(merged.Sessions, st.AgentIndex.Sessions...)
		merged.ArchivedSessions = append(merged.ArchivedSessions, st.AgentIndex.ArchivedSessions...)
		merged.ProjectRefs = append(merged.ProjectRefs, st.AgentIndex.ProjectRefs...)
	}
	meshIDs := make([]string, 0, len(g.rt.Nodes))
	for id, st := range g.rt.Nodes {
		if st == nil || st.Summary.IsIngress || seenHost[id] || st.Record.Disabled {
			continue
		}
		// Once the server's mesh list is known, a node it does not list is a
		// computer that was removed; a late event for it must not bring its
		// projects back. Before that, cached nodes stand in for the list.
		if g.rt.MeshSnapshotApplied && !st.InMesh {
			continue
		}
		meshIDs = append(meshIDs, id)
	}
	slices.Sort(meshIDs)
	for _, id := range meshIDs {
		st := g.rt.Nodes[id]
		if st == nil {
			continue
		}
		seenHost[id] = true
		idx := st.AgentIndex
		if len(idx.Projects) == 0 && len(idx.Sessions) == 0 && len(idx.ArchivedSessions) == 0 && st.InMesh {
			idx = QualifyAgentIndex(id, st.Summary.AgentIndex)
		}
		merged.Projects = append(merged.Projects, idx.Projects...)
		merged.Sessions = append(merged.Sessions, idx.Sessions...)
		merged.ArchivedSessions = append(merged.ArchivedSessions, idx.ArchivedSessions...)
		merged.ProjectRefs = append(merged.ProjectRefs, idx.ProjectRefs...)
	}
	g.rt.Mu.RUnlock()
	g.BumpStateRev()
	g.host.ApplyAgentIndex(g.withChatsInProjects(merged))
}

// withChatsInProjects names the project of each chat, and the chat that started
// it, after the computer that holds them, which can be another one than the
// chat's (docs/specs/chat-home.md 9). The project of a computer that is not in
// the list is shown as the chat's computer remembers it, so that its chats stay
// in reach. A chat that is moving is listed once, on the computer it goes to.
func (g *Manager) withChatsInProjects(snap agentproto.IndexSnapshot) agentproto.IndexSnapshot {
	servers := map[string]string{}
	onDevice := func(device, id string) string {
		server, ok := servers[device]
		if !ok {
			server = g.ServerIDForDevice(device)
			servers[device] = server
		}
		_, raw := pathfmt.SplitServerEntityID(id)
		return pathfmt.QualifyServerEntityID(server, raw)
	}
	inUse, left := map[string]bool{}, map[string]bool{}
	place := func(sessions []agentproto.Session) []agentproto.Session {
		if !slices.ContainsFunc(sessions, func(s agentproto.Session) bool { return s.ProjectHost != "" || s.Lineage.SpawnedByDevice != "" }) {
			return sessions
		}
		sessions = slices.Clone(sessions)
		for i := range sessions {
			s := &sessions[i]
			if s.ProjectHost != "" {
				s.ProjectID = onDevice(s.ProjectHost, s.ProjectID)
				inUse[s.ProjectID] = true
				if was := onDevice(s.ProjectHost, s.ID); was != s.ID {
					left[was] = true
				}
			}
			if lin := &s.Lineage; lin.SpawnedByDevice != "" {
				if lin.SpawnedBySessionID != "" {
					lin.SpawnedBySessionID = onDevice(lin.SpawnedByDevice, lin.SpawnedBySessionID)
				}
				if lin.WakeParentSessionID != "" {
					lin.WakeParentSessionID = onDevice(lin.SpawnedByDevice, lin.WakeParentSessionID)
				}
			}
		}
		return sessions
	}
	snap.Sessions, snap.ArchivedSessions = place(snap.Sessions), place(snap.ArchivedSessions)
	if hasLeft := func(s agentproto.Session) bool { return left[s.ID] }; len(left) > 0 {
		snap.Sessions = slices.DeleteFunc(slices.Clone(snap.Sessions), hasLeft)
		snap.ArchivedSessions = slices.DeleteFunc(slices.Clone(snap.ArchivedSessions), hasLeft)
	}
	for _, p := range snap.Projects {
		delete(inUse, p.ID)
	}
	for _, ref := range snap.ProjectRefs {
		if !ref.IsElsewhere() {
			continue
		}
		if ref.ID = onDevice(ref.Host.Device, ref.ID); inUse[ref.ID] {
			delete(inUse, ref.ID)
			snap.Projects = append(slices.Clip(snap.Projects), ref)
		}
	}
	return snap
}

func (g *Manager) OnRemoteHostAgentDisconnected(serverID string) {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		return
	}
	g.rt.Mu.Lock()
	if cur := g.rt.Nodes[sid]; cur != nil {
		cur.Providers.DaemonLoading = false
		cur.Providers.AntigravityLoading = false
		cur.Providers.AntigravityAutoRefreshed = false
	}
	g.rt.Mu.Unlock()
	if g.extB.ExtBinariesServerLoading != nil {
		delete(g.extB.ExtBinariesServerLoading, sid)
	}
	if g.extB.ExtBinariesServerLoaded != nil {
		delete(g.extB.ExtBinariesServerLoaded, sid)
	}
	if g.extB.ExtBinariesServerFailedAt != nil {
		delete(g.extB.ExtBinariesServerFailedAt, sid)
	}
	g.host.ResetServerSessionsForDisconnect(sid)
}

func (g *Manager) PrepareReattachSessionsForServer(serverID string, sameEpoch bool) {
	sid := pathfmt.NormalizeServerID(serverID)
	if !sameEpoch {
		g.host.InvalidateThumbFreshnessForServer(sid)
	}
	g.host.ResetServerSessionsForReattach(sid, sameEpoch)
}

func (g *Manager) ReattachDisconnectedSessionsForServer(serverID string, sameEpoch bool) {
	g.PrepareReattachSessionsForServer(serverID, sameEpoch)
	g.host.SyncAgentAttachments()
}

func (g *Manager) ServerGenFor(serverID string) uint64 {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		return g.srv.Gen
	}
	g.rt.Mu.RLock()
	defer g.rt.Mu.RUnlock()
	if st := g.rt.Nodes[sid]; st != nil && st.Gen > 0 {
		return st.Gen
	}
	return g.srv.Gen
}

func (g *Manager) ApplyRemoteTerminalSessionIndex(serverID string, list []kongproto.SessionInfo) {
	sid := pathfmt.NormalizeServerID(serverID)
	qualified := make([]kongproto.SessionInfo, len(list))
	for i, info := range list {
		qualified[i] = g.QualifyTerminalInfo(sid, info)
	}
	g.host.ApplyRemoteTerminalSessionIndex(sid, qualified)
}
