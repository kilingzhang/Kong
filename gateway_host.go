package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	chat "kong/internal/ui/chat"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/applecloud"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/sshaskpass"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
	"kong/locales"
)

const (
	localServerID           = gateway.LocalServerID
	serverErrScopeServer    = kit.ServerErrScopeServer
	serverErrScopeTailscale = kit.ServerErrScopeTailscale
	serverErrScopeClient    = kit.ServerErrScopeClient
)

type (
	serverConnState       = gateway.ServerConnState
	hostNotConnectedError = gateway.HostNotConnectedError
)

func normalizeServerID(id string) string { return pathfmt.NormalizeServerID(id) }
func firstNonEmptyString(values ...string) string {
	return pathfmt.FirstNonEmptyString(values...)
}
func qualifyServerEntityID(serverID, rawID string) string {
	return pathfmt.QualifyServerEntityID(serverID, rawID)
}
func splitServerEntityID(qualified string) (serverID, rawID string) {
	return pathfmt.SplitServerEntityID(qualified)
}

func (a *app) gwMgr() *gateway.Manager {
	if a == nil {
		return nil
	}
	if a.subsystems.gwMgr != nil {
		return a.subsystems.gwMgr
	}
	cc := a.ensureChatCtrl()
	st := &cc.State
	if st.StatCaches.CodeLinkStatCache == nil {
		st.StatCaches.CodeLinkStatCache = make(map[string]pathfmt.PathKind)
	}
	if st.StatCaches.RemoteCodeLinkStatCache == nil {
		st.StatCaches.RemoteCodeLinkStatCache = make(map[string]*chat.AgentRemoteStatEntry)
	}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:   &a.gw,
		Srv:  &a.server,
		ExtB: &st.BinExtB,
		FSCache: &gateway.FSCacheState{
			CodeLinkStatCache:       st.StatCaches.CodeLinkStatCache,
			RemoteCodeLinkStatCache: st.StatCaches.RemoteCodeLinkStatCache,
		},
		Prefs:      &a.prefs,
		NodeBridge: &a.nodeBridge,
		Host:       &gatewayHost{a: a},
	})
	a.subsystems.gwMgr = mgr
	cc.SetGatewayManager(mgr)
	return mgr
}

func (a *app) gateway() gateway.Client {
	return a.gwMgr().Gateway()
}

func (a *app) activeKongdClient() *kongrpc.Client {
	return a.gwMgr().ActiveKongdClient()
}

func (a *app) canApplyAgentRPCResult(sid, sessionID string, sv *chat.SessionView, gen uint64, err error) bool {
	var core *agentchat.SessionCore
	if sv != nil {
		core = &sv.SessionCore
	}
	return a.gwMgr().CanApplyAgentRPCResult(sid, sessionID, core, gen, err)
}

func (a *app) invalidateAllWindows() {
	if a.shell().Dispatch.DeferInvalidate() {
		return
	}
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Invalidate()
	}
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
		a.winLifecycle.settingsWin.Invalidate()
	}
	if a.winLifecycle.desktopWin != nil && !a.winLifecycle.desktopWin.IsDestroyed() {
		a.winLifecycle.desktopWin.Invalidate()
	}
}

// blockWorkspaceServerID returns the computer of what a pane shows: of a chat
// the one that keeps it, of everything beside a chat the one with its folder.
func (a *app) blockWorkspaceServerID(blk *UIBlock) string {
	if blk == nil {
		return localServerID
	}
	if blk.Kind == blockKindExplorer {
		return a.explorer().ExplorerServerID(blk.ID)
	}
	if blk.Kind == blockKindTerminal && blk.ProjectID == "" && blk.ServerID != "" {
		// It may be on the computer of the agent, without the project.
		return kit.ServerIDForBlock(blk)
	}
	if id := firstNonEmptyString(blk.SessionID, blk.OwnerSessionID, blk.AgentSessionID); id != "" {
		if sess, ok := a.chatCtrl().AgentFindSessionAny(id); ok && sess.ProjectHost != "" && blk.Kind != blockKindAgentChat {
			return kit.SessionFilesServerID(sess)
		}
		sid, _ := splitServerEntityID(id)
		return sid
	}
	if blk.ProjectID != "" {
		sid, _ := splitServerEntityID(blk.ProjectID)
		return sid
	}
	if blk.TerminalID != "" {
		sid, _ := splitServerEntityID(blk.TerminalID)
		return sid
	}
	return kit.ServerIDForBlock(blk)
}

func (a *app) blockWorkspaceServerIDByID(blockID string) string {
	if blockID == "" {
		return localServerID
	}
	if a.layout != nil {
		if blk := a.layout.Blocks[blockID]; blk != nil {
			return a.blockWorkspaceServerID(blk)
		}
	}
	if a.subsystems.chat != nil {
		if blk := a.subsystems.chat.SessionOverviewPreviewBlock(blockID); blk != nil {
			return a.blockWorkspaceServerID(blk)
		}
	}
	return localServerID
}

type gatewayHost struct {
	a *app
}

func (h *gatewayHost) PostHubUIUpdate(fn func())             { h.a.postHubUIUpdate(fn) }
func (h *gatewayHost) InvalidateAllWindows()                 { h.a.invalidateAllWindows() }
func (h *gatewayHost) InvalidateSettingsViews()              { h.a.invalidateSettingsViews() }
func (h *gatewayHost) RefreshMain()                          { h.a.refreshMain() }
func (h *gatewayHost) OpenMainWindow()                       { h.a.wsCtrl().OpenMainWindow() }
func (h *gatewayHost) OpenSettings()                         { h.a.openSettings() }
func (h *gatewayHost) ClearBackgrounded()                    { h.a.backgrounded = false }
func (h *gatewayHost) RelaunchForInstall()                   { h.a.shell().RelaunchForInstall() }
func (h *gatewayHost) PreferencesChanged()                   { h.a.preferencesChanged() }
func (h *gatewayHost) OnDevicePreferencesApplied()           { h.a.adoptDevicePreferences() }
func (h *gatewayHost) RefreshCreationStatus()                { h.a.creation.RefreshStatus() }
func (h *gatewayHost) HandleCreationEvent(d json.RawMessage) { h.a.creation.HandleEvent(d) }
func (h *gatewayHost) IsTestProcess() bool                   { return flag.Lookup("test.v") != nil }
func (h *gatewayHost) IsDesktopPlatform() bool               { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *gatewayHost) IsAllowQuit() bool                     { return h.a.allowQuit }
func (h *gatewayHost) IsRuntimeReady() bool                  { return h.a.winLifecycle.runtimeReady }
func (h *gatewayHost) WithE2E() bool                         { return creationui.WithE2E }
func (h *gatewayHost) IsPersistSettings() bool               { return h.a.persistSettings }
func (h *gatewayHost) RemoteMediaCacheDir() string           { return h.a.paneMaps.remoteMediaCacheDir }
func (h *gatewayHost) LocalSettingsTargetLabel(tx locales.Messages) string {
	return h.a.settingsCtrl().LocalSettingsTargetLabel(tx)
}
func (h *gatewayHost) Msg() locales.Messages { return h.a.msg() }
func (h *gatewayHost) TransportBadgeText(tx locales.Messages, kind string) string {
	return kit.TransportBadgeText(tx, kind)
}
func (h *gatewayHost) InvalidateAgentCodeLinkCachesForServer(sid string) {
	h.a.chatCtrl().InvalidateCodeLinkCachesForServer(sid)
}
func (h *gatewayHost) NotifyRemoteDesktopNetworkOrHostReady(hostID string) {
	h.a.remoteDesktop().NotifyNetworkOrHostReady(hostID)
}
func (h *gatewayHost) SetWorkspaceSection(section string) error {
	if section != sectionWorkspace && section != sectionAppearance {
		return errors.New("Unknown workspace")
	}
	h.a.section = section
	return nil
}

func (h *gatewayHost) OpenExternalURL(rawURL string) error {
	if h.a.subsystems.devices != nil && h.a.subsystems.devices.Tailscale.OpenExternalURL != nil {
		return h.a.subsystems.devices.Tailscale.OpenExternalURL(rawURL)
	}
	return mygo.Shell.OpenExternal(rawURL)
}

func (h *gatewayHost) ConfirmServerAction(title, detail, confirm string, onConfirm func()) {
	h.a.subsystems.devices.ConfirmServerAction(title, detail, confirm, onConfirm)
}

func (h *gatewayHost) SyncTrayMenu()           { h.a.shell().SyncTrayMenu() }
func (h *gatewayHost) SyncUIDispatchEvidence() { h.a.shell().SyncUIDispatchEvidence() }
func (h *gatewayHost) RecordDiag(category, msg string, attrs map[string]any) {
	h.a.shell().RecordDiag(category, msg, attrs)
}
func (h *gatewayHost) HandleActivity(id, title, body, status string) {
	h.a.shell().HandleActivity(shellui.ActivityEvent{ID: id, Title: title, Body: body, Status: status})
}
func (h *gatewayHost) ClearActivityIfPresent(id string) { h.a.shell().ClearActivityIfPresent(id) }
func (h *gatewayHost) ApplyLocalNodeOnboarding(nc kongproto.NodeConfig) {
	h.a.shell().ApplyLocalNodeOnboarding(nc)
}
func (h *gatewayHost) IsServerUpdatePending() bool { return h.a.shell().ServerUpdate.UpdatePending }
func (h *gatewayHost) IsServerUpdateRestarting() bool {
	return h.a.shell().ServerUpdate.UpdateRestarting
}
func (h *gatewayHost) NoteServerUpdateStatus(runningDomain string) {
	h.a.shell().NoteServerUpdateStatus(runningDomain)
}
func (h *gatewayHost) MaybeApplyUpdateWhenIdle()    { h.a.shell().MaybeApplyUpdateWhenIdle() }
func (h *gatewayHost) MaybeAdvanceServerUpdate()    { h.a.shell().MaybeAdvanceServerUpdate() }
func (h *gatewayHost) ResetServerUpdateRestarting() { h.a.shell().ResetServerUpdateRestarting() }
func (h *gatewayHost) UpdateDockVisibility()        { h.a.shell().UpdateDockVisibility() }
func (h *gatewayHost) MaybeOpenOnboardingAfterBootstrap(m bool) {
	h.a.shell().MaybeOpenOnboardingAfterBootstrap(m)
}
func (h *gatewayHost) RecordControlFailure(serverID string, f kongrpc.ClientFailure) {
	h.a.shell().RecordControlFailure(serverID, f)
}

func (h *gatewayHost) OnTerminalsServerConnected(t []kongproto.SessionInfo) {
	h.a.term.OnServerConnected(t)
}
func (h *gatewayHost) OnTerminalsServerDisconnected() { h.a.term.OnServerDisconnected() }
func (h *gatewayHost) ApplyRemoteTerminalSessionIndex(sid string, list []kongproto.SessionInfo) {
	h.a.term.ApplyRemoteSessionIndex(sid, list)
}
func (h *gatewayHost) HandleTerminalServerEvent(evType string, data json.RawMessage) {
	h.a.term.HandleServerEvent(evType, data)
}
func (h *gatewayHost) HandleTerminalEvent(ev kongproto.Event) { h.a.term.HandleEvent(ev) }
func (h *gatewayHost) ApplyUsageSettingsEvent(sid string, st kongproto.UsageSettings) {
	h.a.usage.ApplySettingsEvent(sid, st)
}
func (h *gatewayHost) ApplyUsageRateLimitsEvent(sid string, lim kongproto.ProviderAccountLimits) {
	h.a.usage.ApplyRateLimitsEvent(sid, lim)
}
func (h *gatewayHost) HandleDeviceStateChangedEvent(sid string, data json.RawMessage) {
	h.a.subsystems.simDevices.HandleStateChangedEvent(sid, data)
}
func (h *gatewayHost) NoteDevicesList(out kongproto.DevicesListOutput) {
	h.a.subsystems.devices.NoteDevicesList(out)
}

func (h *gatewayHost) ApplyDevicesAsks(sid string, asks kongproto.DevicesAsks) {
	h.a.subsystems.devices.ApplyDevicesAsks(sid, asks)
}

func (h *gatewayHost) NoteDeviceJoined(sid string, entry kongproto.DeviceEntry) {
	h.a.subsystems.devices.NoteDeviceJoined(sid, entry)
}
func (h *gatewayHost) CloseAddDeviceLocked() { h.a.subsystems.devices.DropAddDeviceCode() }
func (h *gatewayHost) AdoptServerIrohRelaysIfPrefsEmpty(s kongproto.ServerSettings) {
	h.a.subsystems.devices.AdoptServerIrohRelaysIfPrefsEmpty(s)
}
func (h *gatewayHost) SyncTailscaleStatus(st kongproto.ServerStatus, busy bool) {
	h.a.subsystems.devices.SyncTailscaleStatus(st, busy)
	h.a.subsystems.devices.Tailscale.TagsInputErr = ""
}
func (h *gatewayHost) SyncPersonalIrohRelaysToServer() {
	h.a.subsystems.devices.SyncPersonalIrohRelaysToServer()
}
func (h *gatewayHost) IsTailscaleBusy() bool { return h.a.subsystems.devices.IsTailscaleBusy() }
func (h *gatewayHost) SSHAskpassHandler(sid, label string) sshaskpass.PromptHandler {
	return h.a.subsystems.devices.SSHPrompts.HandlerForHost(sid, label)
}

func (h *gatewayHost) ResetLiveActivitySyncState() { h.a.mobileRuntime().ResetLiveActivitySyncState() }
func (h *gatewayHost) SyncLiveActivityTokensToAllServers() {
	h.a.mobileRuntime().SyncLiveActivityTokensToAllServers()
}
func (h *gatewayHost) SyncKeepAlive() { h.a.mobileRuntime().SyncKeepAlive() }
func (h *gatewayHost) FetchCloudMeshPeerHosts(ctx context.Context) []applecloud.CloudNodeEntry {
	return h.a.cloudMesh().FetchPeerHosts(ctx)
}
func (h *gatewayHost) SystemDeviceNameLookup() func(context.Context) string {
	if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
		return nil
	}
	cloud := h.a.cloudMesh()
	return func(ctx context.Context) string {
		if service := cloud.EnsureService(); service != nil {
			if name, err := service.DeviceName(ctx); err == nil {
				return name
			}
		}
		return ""
	}
}
func (h *gatewayHost) JoinPendingMobileLinkIfAny() {
	if pending := h.a.subsystems.pendingOpenURL; pending != "" {
		h.a.subsystems.pendingOpenURL = ""
		h.a.subsystems.devices.JoinWithLink(pending)
	}
}
func (h *gatewayHost) HandleScheduledTasksServerEvent(sid string, data json.RawMessage) bool {
	return h.a.scheduledTasks().HandleServerEvent(sid, data)
}
func (h *gatewayHost) HandleBotsServerEvent(sid, event string, data json.RawMessage) bool {
	return h.a.bots().HandleServerEvent(sid, event, data)
}
func (h *gatewayHost) HandleRoomServerEvent(sid string, data json.RawMessage) bool {
	return h.a.rooms().HandleServerEvent(sid, data)
}
func (h *gatewayHost) HandleIssueServerEvent(sid string, data json.RawMessage) bool {
	return h.a.issues().HandleServerEvent(sid, data)
}
func (h *gatewayHost) HandleFlowServerEvent(sid, event string, data json.RawMessage) bool {
	return h.a.flows().HandleServerEvent(sid, event, data)
}
func (h *gatewayHost) ApplyCachedIssues(sid string, all []agentproto.IssueSummary) {
	h.a.issues().ApplyCached(sid, all)
}
func (h *gatewayHost) SetWorktreeSetupSnapshot(qsid string, snap *agentproto.WorktreeSetupSnapshot) {
	h.a.worktreeUI().SetSetupSnapshot(qsid, snap)
}
func (h *gatewayHost) InvalidateThumbFreshnessForServer(sid string) {
	h.a.toolCards().InvalidateThumbFreshnessForServer(sid)
}

func (h *gatewayHost) HandleServerOverlayUpdatedRaw(sid string, raw json.RawMessage) {
	h.a.handleServerOverlayUpdatedEvent(sid, raw)
}

func (h *gatewayHost) ToggleSidebar() bool {
	h.a.wsCtrl().ToggleSidebar()
	return h.a.collapsed
}

func (h *gatewayHost) ClearMachineFilter(keep map[string]bool, hasRemote bool) {
	if !hasRemote {
		clear(h.a.chatCtrl().State.SidebarSearch.MachineFilterIDs)
		h.a.chatCtrl().State.SidebarSearch.MachineFilterPicking = false
		return
	}
	for sid := range h.a.chatCtrl().State.SidebarSearch.MachineFilterIDs {
		if sid != localServerID && !keep[sid] {
			delete(h.a.chatCtrl().State.SidebarSearch.MachineFilterIDs, sid)
		}
	}
}

func (h *gatewayHost) OnRemoteProjectAdded(projectID, bindBlockID string) {
	delete(h.a.chatCtrl().State.CollapsedProjects, projectID)
	h.a.chatCtrl().State.SidebarSearch.SelectedProjectID = projectID
	h.a.chatCtrl().State.SidebarSearch.SelectedProjectAuto = false
	if bindBlockID != "" {
		h.a.chatCtrl().AgentSelectProjectForPane(bindBlockID, projectID)
	} else if _, blk := h.a.chatCtrl().EnsureChatTargetInActiveWindow(); blk != nil {
		h.a.chatCtrl().AgentSelectProjectForPane(blk.ID, projectID)
		h.a.chatCtrl().SwitchChatBlockToDraft(blk, projectID)
	}
}

func (h *gatewayHost) ResetServerSessionsForDisconnect(sid string) {
	if r := h.a.settingsCtrl().RemoteDeviceSettings(sid); r != nil {
		r.ClaudeForm.StatusQuery = nil
	}
	delete(h.a.chatCtrl().State.PrefetchActive, sid)
	for id := range h.a.chatCtrl().State.Attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			delete(h.a.chatCtrl().State.Attached, id)
		}
	}
	for pid := range h.a.chatCtrl().State.StatCaches.SkillsLoading {
		if ownerSID, _ := splitServerEntityID(pid); ownerSID == sid {
			delete(h.a.chatCtrl().State.StatCaches.SkillsLoading, pid)
		}
	}
	for id, sv := range h.a.chatCtrl().State.Sessions {
		if sv == nil {
			continue
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			sv.StopDetachTimer()
			sv.Hydration.AttachOp++
			sv.Hydration.AttachInFlight = false
			sv.Hydration.Hydrating = false
			if sv.Hydration.Hydrated {
				sv.Hydration.NeedsHydrate = true
			}
		}
	}
}

func (h *gatewayHost) ResetServerSessionsForReattach(sid string, sameEpoch bool) {
	delete(h.a.chatCtrl().State.PrefetchActive, sid)
	for id := range h.a.chatCtrl().State.Attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			delete(h.a.chatCtrl().State.Attached, id)
		}
	}
	for id, view := range h.a.chatCtrl().State.Sessions {
		if view == nil {
			continue
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			view.StopDetachTimer()
			view.Hydration.AttachOp++
			view.Hydration.AttachInFlight = false
			view.Hydration.Hydrating = false
			if sameEpoch && view.Hydration.Hydrated {
				view.Hydration.NeedsHydrate = view.NeedsFullHydrateOnSameEpochReconnect()
			} else {
				view.LastSeq = 0
				if view.Hydration.Hydrated {
					view.Hydration.NeedsHydrate = true
				}
			}
		}
	}
}

func (h *gatewayHost) IsAgentIndexLoaded() bool   { return h.a.chatCtrl().State.IndexLoaded }
func (h *gatewayHost) SetAgentIndexLoaded(v bool) { h.a.chatCtrl().State.IndexLoaded = v }
func (h *gatewayHost) IndexSessions() []agentproto.Session {
	return h.a.chatCtrl().State.Index.Sessions
}
func (h *gatewayHost) AttachedSessionIDs() []string {
	if len(h.a.chatCtrl().State.Attached) == 0 {
		return nil
	}
	out := make([]string, 0, len(h.a.chatCtrl().State.Attached))
	for id := range h.a.chatCtrl().State.Attached {
		out = append(out, id)
	}
	return out
}
func (h *gatewayHost) LookupSessionCore(id string) *agentchat.SessionCore {
	if sv := h.a.chatCtrl().State.Sessions[id]; sv != nil {
		return &sv.SessionCore
	}
	return nil
}
func (h *gatewayHost) EnsureSessionCore(id string) *agentchat.SessionCore {
	return &h.a.chatCtrl().State.EnsureSessionView(id).SessionCore
}
func (h *gatewayHost) FindSession(id string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSession(id)
}
func (h *gatewayHost) FindProject(id string) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentFindProject(id)
}
func (h *gatewayHost) ApplyAgentIndex(snap agentproto.IndexSnapshot) {
	h.a.chatCtrl().ApplyAgentIndex(snap)
}
func (h *gatewayHost) ApplyAgentSessionEvent(ev agentproto.SessionEvent) {
	h.a.chatCtrl().ApplyAgentSessionEvent(ev)
}
func (h *gatewayHost) ApplyAgentReplayedEvents(evs []agentproto.SessionEvent) (bool, bool) {
	return h.a.chatCtrl().ApplyAgentReplayedEvents(evs)
}
func (h *gatewayHost) ApplyAgentHydrateResultWithOptions(res agentproto.HydrateResult, force, fromDiskCache bool) {
	h.a.chatCtrl().ApplyAgentHydrateResultWithOptions(res, force, fromDiskCache)
}
func (h *gatewayHost) HandleAgentServerEvent(evType string, raw json.RawMessage) bool {
	return h.a.chatCtrl().HandleAgentServerEvent(evType, raw)
}
func (h *gatewayHost) HandleAgentTitleEvent(ev agentproto.TitleEvent) {
	h.a.chatCtrl().HandleAgentTitleEvent(ev)
}
func (h *gatewayHost) SessionEventRedrawsNow(ev agentproto.SessionEvent) bool {
	return h.a.chatCtrl().SessionEventRedrawsNow(ev)
}
func (h *gatewayHost) AttachSession(sessionID string, hydrate bool) {
	h.a.chatCtrl().AgentAttachSession(sessionID, hydrate)
}
func (h *gatewayHost) SyncAgentAttachments()    { h.a.chatCtrl().SyncAgentAttachments() }
func (h *gatewayHost) PruneStaleBlockSessions() { h.a.chatCtrl().PruneStaleBlockSessions() }
func (h *gatewayHost) HandleServerDraftChangedEvent(nid string, raw json.RawMessage) {
	h.a.chatCtrl().HandleServerDraftChangedEvent(nid, raw)
}
func (h *gatewayHost) ComposerDraftsState() *agentchat.ComposerDraftsState {
	return &h.a.chatCtrl().State.ComposerDrafts
}
func (h *gatewayHost) ApplyProviderStatusSnapshot(sid string, snap agentproto.ProviderStatusSnapshot) bool {
	return h.a.chatCtrl().ApplyProviderStatusSnapshot(sid, snap)
}
func (h *gatewayHost) EnsureModelCatalogsForServerAsync(sid string) {
	h.a.chatCtrl().EnsureModelCatalogsForServerAsync(sid)
}
func (h *gatewayHost) HasOpenPaneForServer(sid string) bool {
	return h.a.chatCtrl().HasOpenPaneForServer(sid)
}
func (h *gatewayHost) OnAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch bool) {
	h.a.chatCtrl().OnAgentServerConnected(bootIndex, sameEpoch)
}
func (h *gatewayHost) OnAgentServerDisconnected() { h.a.chatCtrl().OnAgentServerDisconnected() }
func (h *gatewayHost) ReconcileAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch, refreshRuntimes bool) {
	h.a.chatCtrl().ReconcileAgentServerConnected(bootIndex, sameEpoch, refreshRuntimes)
}
func (h *gatewayHost) ApplyServerMeshProfileLive(mp kongproto.MeshProfile) {
	h.a.applyServerMeshProfileLive(mp)
}
func (h *gatewayHost) HandleRemoteDeviceSettingsEvent(sid string, ev kongrpc.SequencedEvent) bool {
	return h.a.settingsCtrl().HandleRemoteDeviceSettingsEvent(sid, ev)
}
func (h *gatewayHost) SetRemoteProfiles(sid string, profiles []agentproto.ExecutionProfile) {
	if st := h.a.settingsCtrl().RemoteDevices[sid]; st != nil {
		st.Profiles = profiles
		st.ProfilesLoaded = true
	}
}
func (h *gatewayHost) GetKongCLIState(serverID string) (gateway.KongCLIState, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return gateway.KongCLIState{
			State:       h.a.chatCtrl().State.KongCLI,
			Loaded:      h.a.chatCtrl().State.KongCLILoaded,
			Loading:     h.a.chatCtrl().State.KongCLILoading,
			ReqBusy:     h.a.chatCtrl().State.KongCLIReqBusy,
			ErrFallback: h.a.chatCtrl().State.KongCLIErrFallback,
		}, true
	}
	if r := h.a.settingsCtrl().RemoteDeviceSettings(sid); r != nil {
		return gateway.KongCLIState{
			State:       r.ExtKongBins.KongCLI,
			Loaded:      r.ExtKongBins.KongCLILoaded,
			Loading:     r.ExtKongBins.KongCLILoading,
			ReqBusy:     r.ExtKongBins.KongCLIReqBusy,
			ErrFallback: r.ExtKongBins.KongCLIErrFallback,
		}, true
	}
	return gateway.KongCLIState{}, false
}
func (h *gatewayHost) SetKongCLIState(serverID string, st gateway.KongCLIState) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		h.a.chatCtrl().State.KongCLI = st.State
		h.a.chatCtrl().State.KongCLILoaded = st.Loaded
		h.a.chatCtrl().State.KongCLILoading = st.Loading
		h.a.chatCtrl().State.KongCLIReqBusy = st.ReqBusy
		h.a.chatCtrl().State.KongCLIErrFallback = st.ErrFallback
		return
	}
	if r := h.a.settingsCtrl().RemoteDeviceSettings(sid); r != nil {
		r.ExtKongBins.KongCLI = st.State
		r.ExtKongBins.KongCLILoaded = st.Loaded
		r.ExtKongBins.KongCLILoading = st.Loading
		r.ExtKongBins.KongCLIReqBusy = st.ReqBusy
		r.ExtKongBins.KongCLIErrFallback = st.ErrFallback
	}
}
func (h *gatewayHost) ApplyCodexBinaryState(st agentproto.ProviderBinaryState) {
	h.a.settingsCtrl().ApplyCodexBinaryState(st)
}
func (h *gatewayHost) CurrentCodexBinaryState() agentproto.ProviderBinaryState {
	return h.a.settingsCtrl().CurrentCodexBinaryState()
}
func (h *gatewayHost) SetCodexBinaryReqBusy(busy bool) {
	h.a.chatCtrl().State.BinCodex.BinaryReqBusy = busy
}
func (h *gatewayHost) ApplyAntigravityBinaryState(st agentproto.ProviderBinaryState) {
	h.a.settingsCtrl().ApplyAntigravityBinaryState(st)
}
func (h *gatewayHost) CurrentAntigravityBinaryState() agentproto.ProviderBinaryState {
	return h.a.settingsCtrl().CurrentAntigravityBinaryState()
}
func (h *gatewayHost) SetAntigravityBinaryReqBusy(busy bool) {
	h.a.chatCtrl().State.BinExtA.AgyBinaryReqBusy = busy
}
func (h *gatewayHost) SetExtBinaryLoading(busy bool) {
	h.a.chatCtrl().State.BinExtA.ExtBinaryLoading = busy
}
func (h *gatewayHost) RunAntigravityBinaryRPC(method string, payload any, timeout time.Duration) {
	h.a.settingsCtrl().RunAntigravityBinaryRPC(method, payload, timeout)
}
func (h *gatewayHost) RunOnCodexBinaryMain(fn func()) { h.a.settingsCtrl().RunOnCodexBinaryMain(fn) }
func (h *gatewayHost) MirrorRemoteExternalCLIBinary(sid string, bin agentproto.ProviderBinaryState) {
	h.a.settingsCtrl().MirrorRemoteExternalCLIBinary(sid, bin)
}
func (h *gatewayHost) ProfileSync() *gateway.ProfileSync { return h.a.profileSync() }

// ResetForGatewaySwitch drops what is kept per computer: another entry computer
// names the user's computers differently.
func (h *gatewayHost) ResetForGatewaySwitch() {
	h.a.usage.ResetForGatewaySwitch()
	h.a.bots().ForgetServers()
	h.a.rooms().ForgetServers()
	h.a.issues().ForgetServers()
	h.a.flows().ForgetServers()
	h.a.scheduledTasks().ForgetServers()
}

func (h *gatewayHost) OnGatewayConnectedFlush() {
	h.a.chatCtrl().FlushComposerDraftsAsync()
	h.a.outbox().DrainForAllConnected()
	h.a.drainPendingOpenFiles()
	h.a.explorer().RetryAllDisconnectedExplorers()
	h.a.scheduledTasks().Reconnected(localServerID)
	// The phone's reports that could not be delivered go out now.
	h.a.subsystems.healthReports.LinkUp()
}
func (h *gatewayHost) OnRemoteServerOnlineFlush(serverID string) {
	h.a.chatCtrl().FlushPendingComposerDraftsForServer(serverID)
	h.a.outbox().DrainForServer(serverID)
	h.a.explorer().RetryDisconnectedExplorers(serverID)
	h.a.scheduledTasks().Reconnected(serverID)
}

func (a *app) handleServerOverlayUpdatedEvent(sid string, raw json.RawMessage) {
	if a == nil || len(raw) == 0 {
		return
	}
	var ev kongrpc.SessionOverlayUpdatedEvent
	if err := json.Unmarshal(raw, &ev); err != nil || ev.SessionID == "" {
		return
	}
	if ev.ItemID == "" && ev.Overlay.Kind != "user_translation" {
		return
	}
	sessID := ev.SessionID
	if target := normalizeServerID(sid); target != localServerID {
		sessID = qualifyServerEntityID(target, sessID)
	}
	if ev.Overlay.Kind == "user_translation" {
		sentClean := citation.RestoreInPrompt(ev.Overlay.Translated)
		origCopy := ev.Overlay
		origCopy.OriginalText = citation.RestoreInPrompt(origCopy.OriginalText)
		a.translation().RecordPendingUser(sessID, "", sentClean, &origCopy, "")
	}
	sv := a.chatCtrl().State.Sessions[sessID]
	if sv == nil {
		return
	}
	beforeSeq := sv.ContentSeq
	a.translation().ApplyExtensionOverlayEvent(chat.NewSessionOverlayTarget(sv, sessID), agentproto.SessionEvent{
		SessionID: sessID,
		ItemID:    ev.ItemID,
		Type:      agentproto.SessionEventExtensionOverlay,
		Overlay:   ev.Overlay.Clone(),
	})
	if sv.ContentSeq != beforeSeq {
		a.invalidateAllWindows()
	}
}

func (h *gatewayHost) HostBrowserPage(req kongproto.BrowserHostRequest) (kongproto.BrowserHostPageState, error) {
	return h.a.hostBrowserPage(req)
}
