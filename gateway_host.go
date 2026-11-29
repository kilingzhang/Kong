package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/applecloud"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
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
	if a.agent.statCaches.codeLinkStatCache == nil {
		a.agent.statCaches.codeLinkStatCache = make(map[string]bool)
	}
	if a.agent.statCaches.remoteCodeLinkStatCache == nil {
		a.agent.statCaches.remoteCodeLinkStatCache = make(map[string]*agentRemoteStatEntry)
	}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:   &a.gw,
		Srv:  &a.server,
		ExtB: &a.agent.binExtB,
		FSCache: &gateway.FSCacheState{
			CodeLinkStatCache:       a.agent.statCaches.codeLinkStatCache,
			RemoteCodeLinkStatCache: a.agent.statCaches.remoteCodeLinkStatCache,
		},
		Prefs:      &a.prefs,
		NodeBridge: &a.nodeBridge,
		Host:       &gatewayHost{a: a},
	})
	a.subsystems.gwMgr = mgr
	return mgr
}

func (a *app) gateway() gateway.Client {
	return a.gwMgr().Gateway()
}

func (a *app) activeKongdClient() *kongrpc.Client {
	return a.gwMgr().ActiveKongdClient()
}

func (a *app) canApplyAgentRPCResult(sid, sessionID string, sv *agentSessionView, gen uint64, err error) bool {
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

func serverIDForBlock(blk *UIBlock) string {
	if blk == nil {
		return localServerID
	}
	if sid := normalizeServerID(blk.ServerID); sid != localServerID {
		return sid
	}
	for _, candidate := range []string{blk.SessionID, blk.AgentSessionID, blk.ProjectID, blk.TerminalID} {
		if sid, _ := splitServerEntityID(candidate); sid != localServerID {
			return sid
		}
	}
	return localServerID
}

func (a *app) blockWorkspaceServerID(blk *UIBlock) string {
	if blk == nil {
		return localServerID
	}
	if blk.Kind == blockKindExplorer {
		return a.explorer().ExplorerServerID(blk.ID)
	}
	if blk.SessionID != "" {
		sid, _ := splitServerEntityID(blk.SessionID)
		return sid
	}
	if ownerSess := firstNonEmptyString(blk.OwnerSessionID, blk.AgentSessionID); ownerSess != "" {
		sid, _ := splitServerEntityID(ownerSess)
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
	return serverIDForBlock(blk)
}

func (a *app) blockWorkspaceServerIDByID(blockID string) string {
	if blockID == "" || a.layout == nil {
		return localServerID
	}
	return a.blockWorkspaceServerID(a.layout.Blocks[blockID])
}

func (a *app) cacheAgentCodeLink(pv *agentPaneView, code, url string, ok bool) {
	if pv == nil {
		return
	}
	if pv.mdLayout.codeLinkCache == nil {
		pv.mdLayout.codeLinkCache = make(map[string]agentCodeLinkCacheEntry, 64)
	}
	if len(pv.mdLayout.codeLinkCache) >= 2048 {
		clear(pv.mdLayout.codeLinkCache)
	}
	pv.mdLayout.codeLinkCache[code] = agentCodeLinkCacheEntry{url: url, ok: ok}
}

func (a *app) invalidateAgentCodeLinkCachesForServer(serverID string) {
	if a == nil || len(a.agent.panes) == 0 {
		return
	}
	sid := normalizeServerID(serverID)
	var blocks map[string]*UIBlock
	if a.layout != nil {
		blocks = a.layout.Blocks
	}
	for blockID, pv := range a.agent.panes {
		if pv == nil || len(pv.mdLayout.codeLinkCache) == 0 {
			continue
		}
		if pv.mdLayout.codeLinkCacheServerID != "" {
			if normalizeServerID(pv.mdLayout.codeLinkCacheServerID) == sid {
				clear(pv.mdLayout.codeLinkCache)
			}
			continue
		}
		if blocks != nil {
			if blk := blocks[blockID]; blk != nil && a.blockWorkspaceServerID(blk) == sid {
				clear(pv.mdLayout.codeLinkCache)
			}
		}
	}
}

type gatewayHost struct {
	a *app
}

func (h *gatewayHost) PostHubUIUpdate(fn func())             { h.a.postHubUIUpdate(fn) }
func (h *gatewayHost) InvalidateAllWindows()                 { h.a.invalidateAllWindows() }
func (h *gatewayHost) InvalidateSettingsViews()              { h.a.invalidateSettingsViews() }
func (h *gatewayHost) RefreshMain()                          { h.a.refreshMain() }
func (h *gatewayHost) OpenMainWindow()                       { h.a.openMainWindow() }
func (h *gatewayHost) OpenSettings()                         { h.a.openSettings() }
func (h *gatewayHost) ClearBackgrounded()                    { h.a.backgrounded = false }
func (h *gatewayHost) RelaunchForInstall()                   { h.a.shell().RelaunchForInstall() }
func (h *gatewayHost) PreferencesChanged()                   { h.a.preferencesChanged() }
func (h *gatewayHost) RefreshCreationStatus()                { h.a.creation.RefreshStatus() }
func (h *gatewayHost) HandleCreationEvent(d json.RawMessage) { h.a.creation.HandleEvent(d) }
func (h *gatewayHost) IsTestProcess() bool                   { return flag.Lookup("test.v") != nil }
func (h *gatewayHost) IsDesktopPlatform() bool               { return h.a.isDesktopPlatform() }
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
	h.a.invalidateAgentCodeLinkCachesForServer(sid)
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
func (h *gatewayHost) ApplyExtensionsSnapshot(exts []kongrpc.ExtensionStatusInfo, cat []kongrpc.OfficialCatalogEntry) {
	h.a.subsystems.extUI.ApplySnapshot(exts, cat)
}
func (h *gatewayHost) HandleExtensionsChangedEvent(data json.RawMessage) {
	h.a.subsystems.extUI.HandleExtensionsChangedEvent(data)
}
func (h *gatewayHost) HandleDeviceStateChangedEvent(sid string, data json.RawMessage) {
	h.a.subsystems.simDevices.HandleStateChangedEvent(sid, data)
}
func (h *gatewayHost) NotePairedClientConnected(sid, label string) {
	h.a.subsystems.devices.NotePairedClientConnected(sid, label)
}
func (h *gatewayHost) StopPairCountdownLocked() { h.a.subsystems.devices.StopPairCountdownLocked() }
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
func (h *gatewayHost) EnsureCloudMeshNetSnapshot(ctx context.Context) (meshconn.LocalNetSnapshot, bool) {
	if svc := h.a.cloudMesh().EnsureService(); svc != nil {
		if np, ok := svc.(cloudmesh.NetSnapshotProvider); ok {
			if st, err := np.CurrentNetwork(ctx); err == nil {
				return meshconn.LocalNetSnapshot{
					HasAnyNetwork:  st.HasAnyNetwork,
					HasLAN:         st.HasLAN,
					TailscaleReady: st.TailscaleReady,
					PathSignature:  st.PathSignature,
				}, true
			}
		}
	}
	return meshconn.LocalNetSnapshot{}, false
}
func (h *gatewayHost) FetchCloudMeshPeerHosts(ctx context.Context) []applecloud.CloudNodeEntry {
	return h.a.cloudMesh().FetchPeerHosts(ctx)
}
func (h *gatewayHost) PairPendingMobileURLIfAny() {
	if pending := h.a.subsystems.pendingOpenURL; pending != "" {
		h.a.subsystems.pendingOpenURL = ""
		h.a.subsystems.devices.PairRemoteHostFromInput(pending)
	}
}
func (h *gatewayHost) SyncRelaySelectionIfNeeded() { h.a.cloudMesh().SyncRelaySelectionIfNeeded() }
func (h *gatewayHost) HandleScheduledTasksServerEvent(sid string, data json.RawMessage) bool {
	return h.a.scheduledTasks().HandleServerEvent(sid, data)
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
	h.a.toggleSidebar()
	return h.a.collapsed
}

func (h *gatewayHost) ClearMachineFilter(keep map[string]bool, hasRemote bool) {
	if !hasRemote {
		clear(h.a.agent.sidebarSearch.MachineFilterIDs)
		h.a.agent.sidebarSearch.MachineFilterPicking = false
		return
	}
	for sid := range h.a.agent.sidebarSearch.MachineFilterIDs {
		if sid != localServerID && !keep[sid] {
			delete(h.a.agent.sidebarSearch.MachineFilterIDs, sid)
		}
	}
}

func (h *gatewayHost) OnRemoteProjectAdded(projectID, bindBlockID string) {
	delete(h.a.agent.collapsedProjects, projectID)
	h.a.agent.sidebarSearch.SelectedProjectID = projectID
	h.a.agent.sidebarSearch.SelectedProjectAuto = false
	if bindBlockID != "" {
		h.a.agentSelectProjectForPane(bindBlockID, projectID)
	} else if _, blk := h.a.ensureChatTargetInActiveWindow(); blk != nil {
		h.a.agentSelectProjectForPane(blk.ID, projectID)
		h.a.switchChatBlockToDraft(blk, projectID)
	}
}

func (h *gatewayHost) ResetServerSessionsForDisconnect(sid string) {
	if r := h.a.settingsCtrl().RemoteDeviceSettings(sid); r != nil {
		r.ClaudeForm.StatusQuery = nil
	}
	delete(h.a.agent.prefetchActive, sid)
	for id := range h.a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			delete(h.a.agent.attached, id)
		}
	}
	for pid := range h.a.agent.statCaches.skillsLoading {
		if ownerSID, _ := splitServerEntityID(pid); ownerSID == sid {
			delete(h.a.agent.statCaches.skillsLoading, pid)
		}
	}
	for id, sv := range h.a.agent.sessions {
		if sv == nil {
			continue
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			sv.stopDetachTimer()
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
	delete(h.a.agent.prefetchActive, sid)
	for id := range h.a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			delete(h.a.agent.attached, id)
		}
	}
	for id, view := range h.a.agent.sessions {
		if view == nil {
			continue
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			view.stopDetachTimer()
			view.Hydration.AttachOp++
			view.Hydration.AttachInFlight = false
			view.Hydration.Hydrating = false
			if sameEpoch && view.Hydration.Hydrated {
				view.Hydration.NeedsHydrate = false
			} else {
				view.LastSeq = 0
				if view.Hydration.Hydrated {
					view.Hydration.NeedsHydrate = true
				}
			}
		}
	}
}

func (h *gatewayHost) IsAgentIndexLoaded() bool   { return h.a.agent.indexLoaded }
func (h *gatewayHost) SetAgentIndexLoaded(v bool) { h.a.agent.indexLoaded = v }
func (h *gatewayHost) IndexSessions() []agentproto.Session {
	return h.a.agent.index.Sessions
}
func (h *gatewayHost) AttachedSessionIDs() []string {
	if len(h.a.agent.attached) == 0 {
		return nil
	}
	out := make([]string, 0, len(h.a.agent.attached))
	for id := range h.a.agent.attached {
		out = append(out, id)
	}
	return out
}
func (h *gatewayHost) LookupSessionCore(id string) *agentchat.SessionCore {
	if sv := h.a.agent.sessions[id]; sv != nil {
		return &sv.SessionCore
	}
	return nil
}
func (h *gatewayHost) EnsureSessionCore(id string) *agentchat.SessionCore {
	return &h.a.agent.ensureSessionView(id).SessionCore
}
func (h *gatewayHost) FindSession(id string) (agentproto.Session, bool) {
	return h.a.agentFindSession(id)
}
func (h *gatewayHost) FindProject(id string) (agentproto.Project, bool) {
	return h.a.agentFindProject(id)
}
func (h *gatewayHost) ApplyAgentIndex(snap agentproto.IndexSnapshot) { h.a.applyAgentIndex(snap) }
func (h *gatewayHost) ApplyAgentSessionEvent(ev agentproto.SessionEvent) {
	h.a.applyAgentSessionEvent(ev)
}
func (h *gatewayHost) ApplyAgentReplayedEvents(evs []agentproto.SessionEvent) (bool, bool) {
	return h.a.applyAgentReplayedEvents(evs)
}
func (h *gatewayHost) ApplyAgentHydrateResultWithOptions(res agentproto.HydrateResult, force, fromDiskCache bool) {
	h.a.applyAgentHydrateResultWithOptions(res, force, fromDiskCache)
}
func (h *gatewayHost) HandleAgentServerEvent(evType string, raw json.RawMessage) bool {
	return h.a.handleAgentServerEvent(evType, raw)
}
func (h *gatewayHost) HandleAgentTitleEvent(ev agentproto.TitleEvent) {
	h.a.handleAgentTitleEvent(ev)
}
func (h *gatewayHost) ApplyAgentSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {
	h.a.applyAgentSwarmBoardDelta(sessionID, delta)
}
func (h *gatewayHost) AgentSessionEventRequiresRedraw(ev agentproto.SessionEvent) bool {
	return h.a.agentSessionEventRequiresRedraw(ev)
}
func (h *gatewayHost) AttachSession(sessionID string, hydrate bool) {
	h.a.agentAttachSession(sessionID, hydrate)
}
func (h *gatewayHost) SyncAgentAttachments()    { h.a.syncAgentAttachments() }
func (h *gatewayHost) PruneStaleBlockSessions() { h.a.pruneStaleBlockSessions() }
func (h *gatewayHost) InvalidateAgentSkillsForServer(sid string) {
	h.a.invalidateAgentSkillsForServer(sid)
}
func (h *gatewayHost) HandleServerDraftChangedEvent(nid string, raw json.RawMessage) {
	h.a.handleServerDraftChangedEvent(nid, raw)
}
func (h *gatewayHost) ComposerDraftsState() *agentchat.ComposerDraftsState {
	return &h.a.agent.composerDrafts
}
func (h *gatewayHost) ApplyProviderStatusSnapshot(sid string, snap agentproto.ProviderStatusSnapshot) bool {
	return h.a.applyProviderStatusSnapshot(sid, snap)
}
func (h *gatewayHost) EnsureModelCatalogsForServerAsync(sid string) {
	h.a.ensureModelCatalogsForServerAsync(sid)
}
func (h *gatewayHost) HasOpenPaneForServer(sid string) bool { return h.a.hasOpenPaneForServer(sid) }
func (h *gatewayHost) OnAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch bool) {
	h.a.onAgentServerConnected(bootIndex, sameEpoch)
}
func (h *gatewayHost) OnAgentServerDisconnected() { h.a.onAgentServerDisconnected() }
func (h *gatewayHost) ReconcileAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch, refreshRuntimes bool) {
	h.a.reconcileAgentServerConnected(bootIndex, sameEpoch, refreshRuntimes)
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
		st.ExtCatalogState.ProfilesLoaded = true
	}
}
func (h *gatewayHost) GetKongCLIState(serverID string) (gateway.KongCLIState, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return gateway.KongCLIState{
			State:       h.a.agent.kongCLI,
			Loaded:      h.a.agent.kongCLILoaded,
			Loading:     h.a.agent.kongCLILoading,
			ReqBusy:     h.a.agent.kongCLIReqBusy,
			ErrFallback: h.a.agent.kongCLIErrFallback,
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
		h.a.agent.kongCLI = st.State
		h.a.agent.kongCLILoaded = st.Loaded
		h.a.agent.kongCLILoading = st.Loading
		h.a.agent.kongCLIReqBusy = st.ReqBusy
		h.a.agent.kongCLIErrFallback = st.ErrFallback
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
func (h *gatewayHost) SetCodexBinaryReqBusy(busy bool) { h.a.agent.binCodex.BinaryReqBusy = busy }
func (h *gatewayHost) ApplyAntigravityBinaryState(st agentproto.ProviderBinaryState) {
	h.a.settingsCtrl().ApplyAntigravityBinaryState(st)
}
func (h *gatewayHost) CurrentAntigravityBinaryState() agentproto.ProviderBinaryState {
	return h.a.settingsCtrl().CurrentAntigravityBinaryState()
}
func (h *gatewayHost) SetAntigravityBinaryReqBusy(busy bool) {
	h.a.agent.binExtA.AgyBinaryReqBusy = busy
}
func (h *gatewayHost) SetExtBinaryLoading(busy bool) { h.a.agent.binExtA.ExtBinaryLoading = busy }
func (h *gatewayHost) RunAntigravityBinaryRPC(method string, payload any, timeout time.Duration) {
	h.a.settingsCtrl().RunAntigravityBinaryRPC(method, payload, timeout)
}
func (h *gatewayHost) RunOnCodexBinaryMain(fn func()) { h.a.settingsCtrl().RunOnCodexBinaryMain(fn) }
func (h *gatewayHost) MirrorRemoteExternalCLIBinary(sid string, bin agentproto.ProviderBinaryState) {
	h.a.settingsCtrl().MirrorRemoteExternalCLIBinary(sid, bin)
}
func (h *gatewayHost) ProfileSync() *gateway.ProfileSync { return h.a.profileSync() }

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
	sv := a.agent.sessions[sessID]
	if sv == nil {
		return
	}
	beforeSeq := sv.ContentSeq
	a.translation().ApplyExtensionOverlayEvent(&sessionOverlayTarget{sv: sv, sessID: sessID}, agentproto.SessionEvent{
		SessionID: sessID,
		ItemID:    ev.ItemID,
		Type:      agentproto.SessionEventExtensionOverlay,
		Overlay:   ev.Overlay.Clone(),
	})
	if sv.ContentSeq != beforeSeq {
		a.invalidateAllWindows()
	}
}
