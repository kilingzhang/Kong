package main

import (
	"cmp"
	"context"
	"strings"
	"time"

	"kong/internal/agentproto"
	mobileclient "kong/internal/client/mobile"
	"kong/internal/kongrpc"
	chat "kong/internal/ui/chat"
	"kong/locales"
)

func (a *app) mobileRuntime() *mobileclient.Controller {
	if a.subsystems.mobile == nil {
		a.subsystems.mobile = mobileclient.NewController(&mobileRuntimeHost{a: a})
	}
	return a.subsystems.mobile
}

type mobileRuntimeHost struct {
	a *app
}

func (h *mobileRuntimeHost) IsDesktopPlatform() bool { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *mobileRuntimeHost) RuntimeReady() bool      { return h.a.winLifecycle.runtimeReady }
func (h *mobileRuntimeHost) AllowQuit() bool         { return h.a.allowQuit }
func (h *mobileRuntimeHost) ServerGen() uint64       { return h.a.server.Gen }
func (h *mobileRuntimeHost) AgentStateDir() string   { return h.a.chatCtrl().AgentStateDir() }
func (h *mobileRuntimeHost) CurrentLocale() string   { return h.a.currentLocale() }
func (h *mobileRuntimeHost) Msg() locales.Messages   { return h.a.msg() }
func (h *mobileRuntimeHost) BackgroundKeepAliveEnabled() bool {
	return h.a.prefs.Network.BackgroundKeepAlive
}
func (h *mobileRuntimeHost) RecordDiag(category, event string, fields map[string]any) {
	h.a.shell().RecordDiag(category, event, fields)
}
func (h *mobileRuntimeHost) RunUI(fn func())       { h.a.gwMgr().RunHubUIUpdate(fn) }
func (h *mobileRuntimeHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *mobileRuntimeHost) MarkVisibleActiveSessionRead() {
	h.a.chatCtrl().MarkVisibleActiveSessionRead()
}
func (h *mobileRuntimeHost) OnMobileCaptureEvent(event string, at time.Time) {
	h.a.shell().OnMobileCaptureEvent(event, at)
}
func (h *mobileRuntimeHost) ActiveRemoteHostConnectionCount() int {
	if h.a.server.Connected || h.a.server.Connecting {
		return 1
	}
	if gw := h.a.gateway(); gw != nil && gw.Connected() {
		return 1
	}
	return 0
}
func (h *mobileRuntimeHost) HasTasks() bool {
	a := h.a
	return a.agentsAtWork() || a.outbox().Pending() || a.gwMgr().SendingFiles() ||
		len(a.remoteDesktop().ResidentSessions()) > 0 || a.voice().IsActive("")
}

// agentsAtWork reports whether an agent works, or waits for an answer, on any
// computer this device knows.
func (a *app) agentsAtWork() bool {
	st := &a.chatCtrl().State
	for _, sess := range st.Index.Sessions {
		if sess.ArchivedAt != nil {
			continue
		}
		if sess.Status == "running" || sess.HasActiveWork() || a.sidebarUI().SessionPendingCount(sess) > 0 {
			return true
		}
		if sv := st.Sessions[sess.ID]; sv != nil && (sv.Status == "running" || len(sv.PendingRequests) > 0) {
			return true
		}
	}
	return false
}

func (h *mobileRuntimeHost) ActiveKongdClient() *kongrpc.Client { return h.a.activeKongdClient() }
func (h *mobileRuntimeHost) TriggerCloudMeshSync()              { h.a.cloudMesh().TriggerSync() }
func (h *mobileRuntimeHost) NotifyNetworkPathChanged() {
	h.a.gwMgr().NotifyNetworkPathChanged()
	h.a.remoteDesktop().NotifyNetworkOrHostReady("")
}
func (h *mobileRuntimeHost) ProbeMobileIngressIfOffline() {
	h.a.gwMgr().ProbeMobileIngressIfOffline()
}
func (h *mobileRuntimeHost) DrainMobileOutboxForAllConnected() {
	h.a.outbox().DrainForAllConnected()
}
func (h *mobileRuntimeHost) ConnectServerAsync() { h.a.gwMgr().ConnectServerAsync() }
func (h *mobileRuntimeHost) IsLocalMachineNode(serverID string) bool {
	return h.a.gwMgr().IsLocalMachineNode(serverID)
}
func (h *mobileRuntimeHost) ServerLabel(serverID string) string {
	return h.a.gwMgr().ServerLabel(serverID)
}
func (h *mobileRuntimeHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *mobileRuntimeHost) ServerClientFor(serverID string) *kongrpc.Client {
	return h.a.gwMgr().ServerClientFor(serverID)
}
func (h *mobileRuntimeHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, params, out)
}

func (h *mobileRuntimeHost) LiveActivityMeshSnapshot() mobileclient.MeshSnapshot {
	snap := mobileclient.MeshSnapshot{
		IsInlineTestGateway: h.a.gwMgr().IsInlineTestGateway(),
		ServerConnected:     h.a.server.Connected,
		ServerStatusHostID:  strings.TrimSpace(h.a.server.Status.HostID),
	}
	if gw := h.a.gateway(); gw != nil {
		snap.GatewayConnected = gw.Connected()
		snap.GatewayHostID = strings.TrimSpace(gw.HostID())
	}
	h.a.gw.Mu.RLock()
	defer h.a.gw.Mu.RUnlock()
	snap.ActiveGatewayID = strings.TrimSpace(h.a.gw.ActiveGatewayID)
	snap.Nodes = make([]mobileclient.MeshNodeSnapshot, 0, len(h.a.gw.Nodes))
	for sid, st := range h.a.gw.Nodes {
		if st == nil {
			continue
		}
		snap.Nodes = append(snap.Nodes, mobileclient.MeshNodeSnapshot{
			ServerID:  sid,
			HostID:    firstNonEmptyString(st.Summary.HostID, st.Record.HostID),
			IsIngress: st.Summary.IsIngress,
			Online:    st.Summary.Online,
			Connected: st.Connected,
			HasClient: st.Client != nil,
		})
	}
	snap.Hosts = make([]mobileclient.MeshHostSnapshot, 0, len(h.a.gw.Hosts))
	for _, host := range h.a.gw.Hosts {
		snap.Hosts = append(snap.Hosts, mobileclient.MeshHostSnapshot{
			ServerID: host.ID,
			HostID:   host.HostID,
			Disabled: host.Disabled,
		})
	}
	return snap
}

func (h *mobileRuntimeHost) LiveActivitySessionsSnapshot() []mobileclient.SessionActivityInfo {
	var out []mobileclient.SessionActivityInfo
	sidebar, rows := h.a.sidebarUI(), h.a.chatCtrl().AgentSessionRows()
	for row := range h.a.chatCtrl().AgentRowSessions() {
		sess := *row
		sv := h.a.chatCtrl().State.Sessions[sess.ID]
		pendingApprovals, pendingInputs := 0, 0
		if sv != nil && len(sv.PendingRequests) > 0 {
			for _, req := range sv.PendingRequests {
				if req.Kind == "user_input" || req.Kind == "ask_user" {
					pendingInputs++
				} else {
					pendingApprovals++
				}
			}
		} else {
			pendingApprovals, _ = sidebar.OwnPendingCounts(sess)
		}
		// A helper counts for the chat it works for, and its question is what the
		// row opens.
		opens := cmp.Or(sidebar.AsksInRow(sess), sess.ID)
		helpers := rows.Helpers(sess.ID)
		pendingApprovals, pendingInputs = pendingApprovals+helpers.Approvals, pendingInputs+helpers.Waiting-helpers.Approvals
		effStatus := sess.Status
		if sv != nil && (sv.Status == "running" || (effStatus != "running" && sv.Status == "error")) {
			effStatus = sv.Status
		}
		var turnStartedAtMs int64
		if sess.TurnStartedAt != nil {
			turnStartedAtMs = *sess.TurnStartedAt
		}
		projName := ""
		if proj, ok := h.a.chatCtrl().AgentFindProject(sess.ProjectID); ok {
			projName = proj.Name
		}
		out = append(out, mobileclient.SessionActivityInfo{
			ID:                opens,
			Title:             strings.TrimSpace(agentproto.CleanSubagentResultPreview(chat.AgentSessionTitleText(sess.Title), 0)),
			ProjectName:       projName,
			Status:            effStatus,
			HasActiveWork:     sess.HasActiveWork() || helpers.Working > 0,
			SettledAtPresent:  sess.SettledAt != nil,
			HasUnread:         sess.HasUnread,
			TurnStartedAtMs:   turnStartedAtMs,
			UpdatedAtMs:       sess.UpdatedAt,
			PendingApprovals:  pendingApprovals,
			PendingUserInputs: pendingInputs,
		})
	}
	return out
}

func (h *mobileRuntimeHost) ResolveSessionID(rawID string) (string, bool) {
	if rawID == "" {
		return "", false
	}
	if _, exists := h.a.chatCtrl().AgentFindSession(rawID); exists {
		return rawID, true
	}
	if !strings.HasPrefix(rawID, "@") {
		suffix := "/" + rawID
		for _, s := range h.a.chatCtrl().State.Index.Sessions {
			if strings.HasSuffix(s.ID, suffix) {
				return s.ID, true
			}
		}
	}
	return "", false
}

func (h *mobileRuntimeHost) OpenSessionDeepLink(resolved string) {
	h.a.wsCtrl().EnterPhoneThreadView()
	h.a.chatCtrl().BindActivePaneToSession(resolved)
	h.a.invalidateAllWindows()
}
