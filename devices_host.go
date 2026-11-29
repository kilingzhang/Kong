package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/client/previewfs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/mobilekeepalive"
	"kong/internal/transport/p2p"
	devicesui "kong/internal/ui/devices"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
)

type devicesHost struct {
	a *app
}

func (h *devicesHost) Prefs() *prefs.Preferences { return &h.a.prefs }
func (h *devicesHost) PreferencesChanged()       { h.a.preferencesChanged() }
func (h *devicesHost) IsDesktopPlatform() bool   { return h.a.isDesktopPlatform() }
func (h *devicesHost) EffectiveLocale(c *ui.Context) string {
	return h.a.effectiveLocale(c)
}
func (h *devicesHost) Msg() locales.Messages               { return h.a.msg() }
func (h *devicesHost) Tx(c *ui.Context) locales.Messages   { return h.a.tx(c) }
func (h *devicesHost) MotionMode() kit.MotionMode          { return kit.MotionMode(h.a.motion) }
func (h *devicesHost) MotionDisabled(c *ui.Context) bool   { return h.a.agentMotionDisabled(c) }
func (h *devicesHost) DisclosureAnim(c *ui.Context) ui.Animation {
	return h.a.agentDisclosureAnim()
}
func (h *devicesHost) MonoFontFamily() string { return h.a.monoFontFamily() }
func (h *devicesHost) TouchControlSize(c *ui.Context, base float32) float32 {
	return h.a.touchControlSize(c, base)
}
func (h *devicesHost) TouchHapticSelection(c *ui.Context) { h.a.touchHapticSelection(c) }
func (h *devicesHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32) {
	return h.a.configureAdaptiveDialog(c, backdrop, panel, maxW)
}
func (h *devicesHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	h.a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{
		sheet:         opts.Sheet,
		borderColor:   opts.BorderColor,
		desktopRadius: opts.DesktopRadius,
		topPad:        opts.TopPad,
		horizPad:      opts.HorizPad,
		bottomPad:     opts.BottomPad,
	})
}
func (h *devicesHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool {
	return h.a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{
		key:         opts.Key,
		sheet:       opts.Sheet,
		open:        opts.Open,
		onDismiss:   opts.OnDismiss,
		baseAlpha:   opts.BaseAlpha,
		borderColor: opts.BorderColor,
	})
}
func (h *devicesHost) InvalidateAllWindows()          { h.a.invalidateAllWindows() }
func (h *devicesHost) RunHubUIUpdate(fn func())       { h.a.runHubUIUpdate(fn) }
func (h *devicesHost) RunServerMain(fn func())        { h.a.runServerMain(fn) }
func (h *devicesHost) RuntimeReady() bool             { return h.a.winLifecycle.runtimeReady }
func (h *devicesHost) FormatAppError(err error) string { return h.a.formatAppError(err) }
func (h *devicesHost) QueueErrorToast(err error)      { h.a.shell().QueueErrorToast(err) }
func (h *devicesHost) ActionBlockedToast(title, body string) {
	h.a.shell().ActionBlockedToast(title, body)
}
func (h *devicesHost) SetPendingOpenURL(raw string) { h.a.subsystems.pendingOpenURL = raw }

func (h *devicesHost) SettingsSubpage() string           { return h.a.settings.Nav.Subpage }
func (h *devicesHost) NavigateSettingsSubpage(sub string) { h.a.settings.NavigateSubpage(sub) }
func (h *devicesHost) ShowDevicesSettings()              { h.a.showDevicesSettings() }
func (h *devicesHost) OpenDeviceSettingsForHost(serverID, categoryID string) {
	h.a.openDeviceSettingsForHost(serverID, categoryID)
}
func (h *devicesHost) RenderAdvancedSubpageRow(c *ui.Context, p kit.Palette, card ui.Color, categoryID, subpageID, summary string) {
	h.a.settings.RenderAdvancedSubpageRow(c, p, card, categoryID, subpageID, summary)
}
func (h *devicesHost) EffectiveSettingsTarget() string { return h.a.effectiveSettingsTarget() }
func (h *devicesHost) IsCurrentSettingsDevice(rec kongproto.HostRecord) bool {
	return h.a.isCurrentSettingsDevice(rec)
}
func (h *devicesHost) TargetSupportsRemoteDesktop(serverID string) bool {
	return h.a.targetSupportsRemoteDesktop(serverID)
}
func (h *devicesHost) TargetSupportsSSHOutbound(serverID string) bool {
	return h.a.targetSupportsSSHOutbound(serverID)
}
func (h *devicesHost) TargetSupportsTailscale(serverID string) bool {
	return h.a.targetSupportsTailscale(serverID)
}
func (h *devicesHost) CanOpenInLocalHostShell(serverID string) bool {
	return h.a.canOpenInLocalHostShell(serverID)
}
func (h *devicesHost) CanPairServer() bool                     { return h.a.canPairServer() }
func (h *devicesHost) HasControlBackendFor(serverID string) bool { return h.a.hasControlBackendFor(serverID) }
func (h *devicesHost) HasIngressGatewayTarget() bool            { return h.a.hasIngressGatewayTarget() }
func (h *devicesHost) ServerLabel(serverID string) string       { return h.a.serverLabel(serverID) }
func (h *devicesHost) LocalDeviceName() string                  { return h.a.localDeviceName() }
func (h *devicesHost) RemoteClientLabel() string                { return h.a.remoteClientLabel() }
func (h *devicesHost) ServerGenFor(serverID string) uint64      { return h.a.serverGenFor(serverID) }

func (h *devicesHost) LocalServerSnapshot() devicesui.LocalServerSnapshot {
	s := &h.a.server
	if !s.prefsSync.clientSyncedKnown {
		s.prefsSync.clientSynced = h.a.prefs.Server
		s.prefsSync.clientSyncedKnown = true
	}
	return devicesui.LocalServerSnapshot{
		Gen: s.gen,
		Ops: devicesui.LocalServerOpsFlags{
			HasClient:     s.client != nil,
			Connected:     s.connected,
			Connecting:    s.connecting,
			Stopping:      s.ops.stopping,
			Busy:          s.ops.busy,
			UpdatePending: h.a.shell().ServerUpdate.UpdatePending,
		},
		Status:       s.status,
		Draft:        s.prefsSync.draft,
		DraftReady:   s.prefsSync.draftReady,
		LastErr:      s.lastErr,
		LastErrScope: s.lastErrScope,
		SettingsBusy: s.ops.busy,
	}
}

func (h *devicesHost) SetLocalServerDraft(next kongproto.ServerSettings, dirty bool) {
	h.a.server.prefsSync.draft = next
	if dirty {
		h.a.server.prefsSync.settingsDirty = true
	}
}
func (h *devicesHost) UpdateLocalServerDraft(fn func(*kongproto.ServerSettings)) {
	if fn != nil {
		fn(&h.a.server.prefsSync.draft)
	}
}
func (h *devicesHost) MarkLocalServerSettingsDirty() {
	h.a.server.prefsSync.settingsDirty = true
}
func (h *devicesHost) ClearLocalServerSettingsQueue() {
	h.a.server.prefsSync.settingsDirty = false
	h.a.server.prefsSync.settingsQueued = false
}
func (h *devicesHost) ClearLocalServerErr() { h.a.server.lastErr = "" }
func (h *devicesHost) SetLocalServerErr(scope, msg string) {
	h.a.server.lastErrScope = scope
	h.a.server.lastErr = msg
}
func (h *devicesHost) SetLocalServerOpsBusy(busy bool) { h.a.server.ops.busy = busy }
func (h *devicesHost) BumpLocalServerStatusSeq()       { h.a.server.statusSeq++ }
func (h *devicesHost) ApplyLocalP2PProbeResult(res p2p.ProbeResult) {
	netSt := &h.a.server.status.Network
	if res.IrohEndpointID != "" {
		netSt.IrohEndpointID = res.IrohEndpointID
	}
	if res.IrohRelayURL != "" {
		netSt.IrohRelayURL = res.IrohRelayURL
	}
	netSt.IrohDirectAddrs = append([]string(nil), res.DirectAddrs...)
	netSt.IrohHasPublicAddr = res.HasPublicAddr
	netSt.IrohFakeIPTUN = res.FakeIPTUNDetected
	netSt.IrohRelayConnected = res.RelayConnected
	netSt.IrohRelayError = res.RelayError
}
func (h *devicesHost) AcceptServerStatus(st kongproto.ServerStatus) { h.a.acceptServerStatus(st) }
func (h *devicesHost) ConnectServerAsync()                           { h.a.connectServerAsync() }
func (h *devicesHost) ConfirmStopServer()                            { h.a.confirmStopServer() }
func (h *devicesHost) ConfirmRestartServer()                         { h.a.confirmRestartServer() }
func (h *devicesHost) RefreshServerStatus()                          { h.a.refreshServerStatus() }
func (h *devicesHost) ApplyServerSettings()                          { h.a.applyServerSettings() }
func (h *devicesHost) FlushServerEdits()                             { h.a.flushServerEdits() }
func (h *devicesHost) OpenServerUpdatePrompt()                       { h.a.shell().OpenServerUpdatePrompt() }
func (h *devicesHost) RunServerOperation(work func(context.Context, *kongrpc.Client) error) {
	h.a.runServerOperation(work)
}
func (h *devicesHost) ActiveKongdClient() *kongrpc.Client { return h.a.activeKongdClient() }
func (h *devicesHost) Gateway() gateway.Client            { return h.a.gateway() }
func (h *devicesHost) CallNodeRaw(ctx context.Context, target, method string, params any) (json.RawMessage, error) {
	raw, _, err := h.a.callNodeRaw(ctx, target, method, params)
	return raw, err
}
func (h *devicesHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	return h.a.callServerNode(ctx, serverID, method, params, out)
}
func (h *devicesHost) ActiveGatewaySummary() (id, label, route string, rttMs int64, connected bool) {
	return h.a.activeGatewaySummary()
}
func (h *devicesHost) IngressPresence() devicesui.PresenceView {
	h.a.gw.mu.RLock()
	p := h.a.gw.ingressPresence
	h.a.gw.mu.RUnlock()
	return devicesui.PresenceView{
		State:      p.state,
		Reason:     p.reason,
		LastSeenMs: p.lastSeenMs,
		Dormant:    p.dormant,
	}
}
func (h *devicesHost) IngressGatewayDisplayLabel() string { return h.a.ingressGatewayDisplayLabel() }
func (h *devicesHost) IngressGatewayCandidates(tx locales.Messages) []devicesui.IngressGatewayOption {
	raw := h.a.ingressGatewayCandidates(tx)
	out := make([]devicesui.IngressGatewayOption, len(raw))
	for i, item := range raw {
		out[i] = devicesui.IngressGatewayOption{
			ID:       item.ID,
			Label:    item.Label,
			Subtitle: item.Subtitle,
			IsLocal:  item.IsLocal,
			Active:   item.Active,
		}
	}
	return out
}
func (h *devicesHost) IngressPairedClients() []kongproto.PairedClientSummary {
	h.a.gw.mu.RLock()
	defer h.a.gw.mu.RUnlock()
	return append([]kongproto.PairedClientSummary(nil), h.a.gw.pairedClients...)
}
func (h *devicesHost) SetIngressPairedClients(clients []kongproto.PairedClientSummary) {
	h.a.gw.mu.Lock()
	h.a.gw.pairedClients = clients
	h.a.gw.mu.Unlock()
}
func (h *devicesHost) IngressSwitchState() (bool, bool, string) {
	h.a.gw.mu.RLock()
	defer h.a.gw.mu.RUnlock()
	return h.a.gw.switchMenuOpen, h.a.gw.switching, h.a.gw.switchErr
}
func (h *devicesHost) IngressSwitchMenuOpenPtr() *bool { return &h.a.gw.switchMenuOpen }
func (h *devicesHost) ToggleIngressSwitchMenuOpen() {
	h.a.gw.mu.Lock()
	h.a.gw.switchMenuOpen = !h.a.gw.switchMenuOpen
	h.a.gw.mu.Unlock()
}
func (h *devicesHost) ClearIngressSwitchErr() {
	h.a.gw.mu.Lock()
	h.a.gw.switchErr = ""
	h.a.gw.mu.Unlock()
}
func (h *devicesHost) SwitchIngressGatewayAsync(id string) { h.a.switchIngressGatewayAsync(id) }
func (h *devicesHost) FindAlternativeOnlineMobileGateway() (gateway.BootstrapGateway, bool) {
	return h.a.findAlternativeOnlineMobileGateway()
}
func (h *devicesHost) SyncTrayMenu() { h.a.shell().SyncTrayMenu() }

func (h *devicesHost) MeshNodesSnapshot() []kongrpc.MeshNodeSummary { return h.a.meshNodesSnapshot() }
func (h *devicesHost) RemoteHostsSnapshot() []kongproto.HostRecord  { return h.a.remoteHostsSnapshot() }
func (h *devicesHost) RemoteHostDiags() []string {
	h.a.gw.mu.RLock()
	defer h.a.gw.mu.RUnlock()
	return slices.Clone(h.a.gw.hostsDiags)
}
func (h *devicesHost) RemoteConnSnapshot(serverID string) (devicesui.RemoteConnInfo, bool) {
	conn, ok := h.a.remoteConnSnapshot(serverID)
	if !ok {
		return devicesui.RemoteConnInfo{}, false
	}
	return toDevicesConnInfo(conn), true
}
func (h *devicesHost) ClearRemoteNodeErr(serverID string) {
	h.a.gw.mu.Lock()
	if cur := h.a.gw.nodes[serverID]; cur != nil {
		cur.lastErr = ""
	}
	h.a.gw.mu.Unlock()
}
func (h *devicesHost) HostTransportKind(rec kongproto.HostRecord, info devicesui.RemoteConnInfo) string {
	return h.a.hostTransportKind(rec, fromDevicesConnInfo(info))
}
func (h *devicesHost) IsInsecureRemoteEndpoint(ep string) bool { return isInsecureRemoteEndpoint(ep) }
func (h *devicesHost) BuildInitialRouteStates(endpoints []string, localNet kongproto.NetworkStatus) []devicesui.RouteEndpointState {
	raw := buildInitialRouteStates(endpoints, localNet)
	out := make([]devicesui.RouteEndpointState, len(raw))
	for i, r := range raw {
		out[i] = devicesui.RouteEndpointState{
			Endpoint:      r.Endpoint,
			Transport:     r.Transport,
			IrohPathKind:  r.IrohPathKind,
			Active:        r.Active,
			Probing:       r.Probing,
			RTTMs:         r.RTTMs,
			LastErr:       r.LastErr,
			SkippedReason: r.SkippedReason,
			CheckedAt:     r.CheckedAt,
		}
	}
	return out
}
func (h *devicesHost) RemoteHostStore() devicesui.RemoteHostStore { return h.a.remoteHostStore() }
func (h *devicesHost) BootstrapStore() *gateway.BootstrapGatewayStore {
	h.a.gw.mu.RLock()
	defer h.a.gw.mu.RUnlock()
	return h.a.gw.bootstrapStore
}
func (h *devicesHost) MeshProfileLoaded() bool {
	return h.a.profileSync().Loaded()
}
func (h *devicesHost) ApplyHostsListOutput(out kongproto.HostsListOutput) {
	h.a.applyHostsListOutput(out)
}
func (h *devicesHost) SyncRemoteHostsFromLocalServer() { h.a.syncRemoteHostsFromLocalServer() }
func (h *devicesHost) RetryRemoteHostAsync(serverID string) {
	h.a.retryRemoteHostAsync(serverID)
}
func (h *devicesHost) RemoveRemoteHostAsync(rec kongproto.HostRecord) {
	h.a.removeRemoteHostAsync(rec)
}
func (h *devicesHost) ToggleRemoteHostDisabled(rec kongproto.HostRecord, disable bool) {
	h.a.toggleRemoteHostDisabled(rec, disable)
}
func (h *devicesHost) PingRemoteHost(serverID string) { h.a.pingRemoteHost(serverID) }
func (h *devicesHost) PingAllEndpointsAsync(serverID string) {
	h.a.pingAllEndpointsAsync(serverID)
}
func (h *devicesHost) PingSingleEndpointAsync(serverID string, idx int) {
	h.a.pingSingleEndpointAsync(serverID, idx)
}
func (h *devicesHost) MoveHostEndpoint(rec kongproto.HostRecord, idx, delta int) {
	h.a.moveHostEndpoint(rec, idx, delta)
}
func (h *devicesHost) InstallRemoteServerOverSSH(serverID string, onDone func(error)) {
	h.a.installRemoteServerOverSSH(serverID, onDone)
}
func (h *devicesHost) StartOrUpdateMobileHostConnector(force bool) {
	h.a.startOrUpdateMobileHostConnector(force)
}
func (h *devicesHost) AppleCloudStatusSnapshot() devicesui.AppleCloudSnapshot {
	st, syncing, lastAt, lastErr := h.a.cloudMesh().StatusSnapshot()
	return devicesui.AppleCloudSnapshot{
		Status:  st,
		Syncing: syncing,
		LastAt:  lastAt,
		LastErr: lastErr,
	}
}
func (h *devicesHost) CloudRegistrySnapshot() []devicesui.CloudRegistryHost {
	raw := h.a.cloudMesh().RegistrySnapshot()
	out := make([]devicesui.CloudRegistryHost, len(raw))
	for i, item := range raw {
		out[i] = devicesui.CloudRegistryHost{
			HostID:          item.HostID,
			Label:           item.Label,
			Endpoints:       item.Endpoints,
			TLSFingerprint:  item.TLSFingerprint,
			IrohRelayURL:    item.IrohRelayURL,
			IrohDirectAddrs: item.IrohDirectAddrs,
			Token:           item.Token,
			RelayURL:        item.RelayURL,
			Card:            item.Card,
		}
	}
	return out
}
func (h *devicesHost) CloudRegistryDiscoveredHosts() []kongproto.DiscoveredHost {
	return h.a.cloudMesh().DiscoveredHosts()
}
func (h *devicesHost) NormalizeCloudEndpoints(endpoints []string) []string {
	return cloudmesh.NormalizeCloudEndpoints(endpoints)
}
func (h *devicesHost) FetchICloudPeerHosts(ctx context.Context) {
	_ = h.a.cloudMesh().FetchPeerHosts(ctx)
}
func (h *devicesHost) TriggerCloudMeshSync()           { h.a.cloudMesh().TriggerSync() }
func (h *devicesHost) TriggerCloudMeshSyncAndPublish() { h.a.cloudMesh().TriggerSyncAndPublish() }
func (h *devicesHost) SyncLocalServerCloudMeshAsync()  { h.a.cloudMesh().SyncLocalServerAsync() }
func (h *devicesHost) MobileKeepAliveSnapshot() mobilekeepalive.Status {
	return h.a.mobileRuntime().KeepAliveSnapshot()
}
func (h *devicesHost) OpenMobileQRScanner()                 { h.a.openMobileQRScanner() }
func (h *devicesHost) OpenServerExternalURL(url string) error { return h.a.openServerExternalURL(url) }
func (h *devicesHost) SSHTargetHintForHost(serverID string) string {
	h.a.gw.mu.RLock()
	defer h.a.gw.mu.RUnlock()
	if st := h.a.gw.nodes[serverID]; st != nil {
		for _, ep := range st.record.Endpoints {
			if strings.HasPrefix(strings.TrimSpace(ep), "ssh://") {
				return devicesui.ExtractKnownHostsTargetFromEndpoint(ep)
			}
		}
	}
	return ""
}

func (h *devicesHost) RemoteDeviceSnapshot(serverID string) (devicesui.RemoteDeviceSnapshot, bool) {
	st := h.a.remoteDeviceSettings(serverID)
	if st == nil {
		return devicesui.RemoteDeviceSnapshot{}, false
	}
	return devicesui.RemoteDeviceSnapshot{
		ServerID:       st.serverID,
		Status:         st.status,
		Draft:          st.formState.draft,
		PairedClients:  append([]kongproto.PairedClientSummary(nil), st.srvConn.pairedClients...),
		LastErr:        st.lastErr,
		LastErrScope:   st.formState.lastErrScope,
		Busy:           st.formState.busy,
		SigningIn:      st.formState.signingIn,
		SigningOut:     st.formState.signingOut,
		PendingAuthURL: st.formState.pendingAuthURL,
		P2PProbing:     st.p2pProbing,
		P2PProbe:       st.p2pProbe,
	}, true
}
func (h *devicesHost) ClearRemoteDeviceErr(serverID string) {
	if st := h.a.remoteDeviceSettings(serverID); st != nil {
		st.lastErr = ""
	}
}
func (h *devicesHost) MarkRemoteDeviceSettingsDirty(serverID string, draft kongproto.ServerSettings) {
	if st := h.a.remoteDeviceSettings(serverID); st != nil {
		st.formState.draft = draft
		st.formState.settingsDirty = true
	}
}
func (h *devicesHost) ApplyRemoteServerSettings(serverID string, next kongproto.ServerSettings, confirmed bool) {
	h.a.applyRemoteServerSettings(serverID, next, confirmed)
}
func (h *devicesHost) RefreshRemoteDeviceStatusAsync(serverID string, force bool) {
	h.a.refreshRemoteDeviceStatusAsync(serverID, force)
}
func (h *devicesHost) RefreshRemoteDevicePairedClientsAsync(serverID string, force bool) {
	h.a.refreshRemoteDevicePairedClientsAsync(serverID, force)
}
func (h *devicesHost) RefreshRemoteDeviceHostStatusAsync(serverID string, force bool) {
	h.a.refreshRemoteDeviceHostStatusAsync(serverID, force)
}
func (h *devicesHost) RefreshIngressPairedClientsAsync() { h.a.refreshIngressPairedClientsAsync() }
func (h *devicesHost) RemoteServerCreatePairing(serverID string) {
	h.a.remoteServerCreatePairing(serverID)
}
func (h *devicesHost) RemoteServerRevokePairedClient(serverID, pairedID string, confirmed bool) {
	h.a.remoteServerRevokePairedClient(serverID, pairedID, confirmed)
}
func (h *devicesHost) RemoteServerLoginTailscale(serverID string) {
	h.a.remoteServerLoginTailscale(serverID)
}
func (h *devicesHost) RemoteServerLogoutTailscale(serverID string, confirmed bool) {
	h.a.remoteServerLogoutTailscale(serverID, confirmed)
}
func (h *devicesHost) RemoteServerProbeP2P(serverID string) { h.a.remoteServerProbeP2P(serverID) }
func (h *devicesHost) RemoteServerSetDevicePermissions(serverID, clientID string, view, control bool) {
	h.a.remoteServerSetDevicePermissions(serverID, clientID, view, control)
}
func (h *devicesHost) OpenRemoteDesktopForHost(rec kongproto.HostRecord) {
	h.a.remoteDesktop().OpenHost(rec)
}
func (h *devicesHost) RenderRemoteNodeSharedDesktopSubpage(c *ui.Context, p kit.Palette, card ui.Color, serverID string) {
	h.a.renderRemoteNodeSharedDesktopSubpage(c, p, card, serverID)
}
func (h *devicesHost) AddRemoteProjectAndOpen(serverID, remotePath string) {
	h.a.addRemoteProjectAndOpen(serverID, remotePath)
}

func toDevicesConnInfo(c serverConnState) devicesui.RemoteConnInfo {
	routes := make([]devicesui.RouteEndpointState, len(c.routes))
	for i, r := range c.routes {
		routes[i] = devicesui.RouteEndpointState{
			Endpoint:      r.Endpoint,
			Transport:     r.Transport,
			IrohPathKind:  r.IrohPathKind,
			Active:        r.Active,
			Probing:       r.Probing,
			RTTMs:         r.RTTMs,
			LastErr:       r.LastErr,
			SkippedReason: r.SkippedReason,
			CheckedAt:     r.CheckedAt,
		}
	}
	return devicesui.RemoteConnInfo{
		Record:         c.record,
		StatusFlags:    devicesui.RemoteConnStatusFlags{HasCapabilities: c.status.Capabilities != nil},
		Connecting:     c.connecting,
		Connected:      c.connected,
		Installing:     c.installing,
		AuthFailed:     c.authFailed,
		Pinging:        c.pinging,
		AuthErr:        c.authErr,
		ActiveEndpoint: c.activeEndpoint,
		TransportKind:  c.transportKind,
		IrohPathKind:   c.irohPathKind,
		RTTMs:          c.rttMs,
		PingErr:        c.pingErr,
		Presence: devicesui.PresenceView{
			State:      c.presence.state,
			Reason:     c.presence.reason,
			LastSeenMs: c.presence.lastSeenMs,
			Dormant:    c.presence.dormant,
		},
		ChannelStatuses:      c.channelStatuses,
		Routes:               routes,
		LastErr:              c.lastErr,
		DisconnectCount:      c.disconnectCount,
		LastDisconnectReason: c.lastDisconnectReason,
	}
}

func fromDevicesConnInfo(info devicesui.RemoteConnInfo) serverConnState {
	return serverConnState{
		record:               info.Record,
		connecting:           info.Connecting,
		connected:            info.Connected,
		installing:           info.Installing,
		authFailed:           info.AuthFailed,
		pinging:              info.Pinging,
		authErr:              info.AuthErr,
		activeEndpoint:       info.ActiveEndpoint,
		transportKind:        info.TransportKind,
		irohPathKind:         info.IrohPathKind,
		rttMs:                info.RTTMs,
		pingErr:              info.PingErr,
		lastErr:              info.LastErr,
		disconnectCount:      info.DisconnectCount,
		lastDisconnectReason: info.LastDisconnectReason,
	}
}

func (a *app) renderGlobalRemoteModals(c *ui.Context, p kit.Palette, inSettingsWindow bool) {
	bothOpen := a.win != nil && !a.win.IsDestroyed() && a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed()
	a.remoteDesktop().RenderGlobalOverlays(c, p, bothOpen, inSettingsWindow)
	if bothOpen {
		onRemoteSettings := a.settings.Nav.Selected >= 0 &&
			a.settings.Nav.Selected < len(settingsui.Categories) &&
			settingsui.Categories[a.settings.Nav.Selected].ID == "devices"
		if inSettingsWindow != onRemoteSettings {
			return
		}
	}
	a.subsystems.devices.RenderRemoteFolderPickerOverlay(c, p)
	a.subsystems.devices.RenderSSHPromptOverlay(c, p)
	a.subsystems.devices.RenderRemoteHostEditorDialog(c, p)
	a.renderPlatformQRScanner(c, p)
}

func (a *app) handleOpenURL(rawURL string) {
	if a.mobileRuntime().HandleSessionDeepLink(rawURL) {
		return
	}
	if _, err := kongrpc.ParsePairingCode(rawURL); err != nil {
		return
	}
	if !a.winLifecycle.runtimeReady || (a.isDesktopPlatform() && a.remoteHostStore() == nil) {
		a.subsystems.pendingOpenURL = rawURL
		return
	}
	a.subsystems.devices.PairRemoteHostFromInput(rawURL)
}

func (a *app) findAlternativeOnlineMobileGateway() (gateway.BootstrapGateway, bool) {
	if a == nil || a.isDesktopPlatform() {
		return gateway.BootstrapGateway{}, false
	}
	now := time.Now()
	a.gw.mu.RLock()
	activeID := strings.TrimSpace(a.gw.activeGatewayID)
	connID := strings.TrimSpace(a.gw.connectorGatewayID)
	store := a.gw.bootstrapStore
	a.gw.mu.RUnlock()

	isCurrent := func(id, hostID string) bool {
		if activeID != "" && (strings.EqualFold(id, activeID) || (hostID != "" && strings.EqualFold(hostID, activeID))) {
			return true
		}
		if connID != "" && (strings.EqualFold(id, connID) || (hostID != "" && strings.EqualFold(hostID, connID))) {
			return true
		}
		if store != nil {
			sel := strings.TrimSpace(store.SelectedGatewayID())
			if sel != "" && (strings.EqualFold(id, sel) || (hostID != "" && strings.EqualFold(hostID, sel))) {
				return true
			}
		}
		return false
	}

	var candidates []gateway.BootstrapGateway
	for _, h := range a.cloudMesh().RegistrySnapshot() {
		if strings.TrimSpace(h.Token) == "" || len(h.Endpoints) == 0 || isCurrent("icloud:"+h.HostID, h.HostID) {
			continue
		}
		effState, _, _ := h.Card.EffectivePresence(now)
		if effState != kongproto.NodePresenceOnline {
			continue
		}
		cardCopy := h.Card
		candidates = append(candidates, gateway.BootstrapGateway{
			ID:              "icloud:" + h.HostID,
			HostID:          h.HostID,
			Label:           h.Label,
			Endpoints:       append([]string(nil), h.Endpoints...),
			TLSFingerprint:  h.TLSFingerprint,
			IrohRelayURL:    h.IrohRelayURL,
			IrohDirectAddrs: append([]string(nil), h.IrohDirectAddrs...),
			RelayURL:        h.RelayURL,
			Card:            &cardCopy,
			Source:          "icloud",
			Token:           h.Token,
		})
	}
	if len(candidates) == 0 && store != nil {
		for _, g := range store.List() {
			if len(g.Endpoints) == 0 || g.Card == nil || isCurrent(g.ID, g.HostID) {
				continue
			}
			effState, _, _ := g.Card.EffectivePresence(now)
			if effState == kongproto.NodePresenceOnline {
				candidates = append(candidates, g)
			}
		}
	}
	if len(candidates) == 0 {
		return gateway.BootstrapGateway{}, false
	}
	return candidates[0], true
}

func (a *app) toggleRemoteHostDisabled(rec kongproto.HostRecord, disable bool) {
	store := a.remoteHostStore()
	if store == nil {
		return
	}
	updated := rec
	updated.Disabled = disable
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, updated)
		apply := func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.subsystems.devices.RemoteHosts.PageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.applyHostsListOutput(kongproto.HostsListOutput{
				Hosts: out.Hosts,
				Hash:  out.Hash,
			})
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) removeRemoteHostAsync(rec kongproto.HostRecord) {
	store := a.remoteHostStore()
	if store == nil {
		return
	}
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.RemoveHost(ctx, rec.ID, rec.Label)
		apply := func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.subsystems.devices.RemoteHosts.PageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.applyHostsListOutput(kongproto.HostsListOutput{
				Hosts: out.Hosts,
				Hash:  out.Hash,
			})
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) moveHostEndpoint(rec kongproto.HostRecord, idx, delta int) {
	store := a.remoteHostStore()
	target := idx + delta
	if store == nil || rec.Source == "declarative" || idx < 0 || idx >= len(rec.Endpoints) || target < 0 || target >= len(rec.Endpoints) {
		return
	}
	updated := rec
	updated.Endpoints = slices.Clone(rec.Endpoints)
	updated.Endpoints[idx], updated.Endpoints[target] = updated.Endpoints[target], updated.Endpoints[idx]
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, updated)
		a.runHubUIUpdate(func() {
			if err != nil {
				a.subsystems.devices.RemoteHosts.PageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.applyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) openRemoteProjectPicker(serverID, bindBlockID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.agentOpenProjectPicker(bindBlockID)
		return
	}
	a.subsystems.devices.OpenRemoteFolderPicker(sid, func(chosenSID, chosenPath string) {
		a.addRemoteProjectForBlock(chosenSID, chosenPath, bindBlockID)
	})
}

func (a *app) addRemoteProjectAndOpen(serverID, remotePath string) {
	a.addRemoteProjectForBlock(serverID, remotePath, "")
}

func (a *app) addRemoteProjectForBlock(serverID, remotePath, bindBlockID string) {
	sid := normalizeServerID(serverID)
	cleanPath := strings.TrimSpace(remotePath)
	if cleanPath == "" {
		return
	}
	if !a.hasControlBackendFor(sid) {
		return
	}
	baseName := previewfs.RemotePathBase(cleanPath)
	if baseName == "" || baseName == "." || baseName == "/" {
		baseName = cleanPath
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		raw, _, err := a.callNodeRaw(ctx, sid, "agent.project.add", map[string]any{
			"name":      baseName,
			"root_path": cleanPath,
		})
		apply := func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.subsystems.devices.RemoteHosts.PageErr = err.Error()
				a.shell().QueueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			qualified := qualifyAgentRawPayload(sid, raw)
			a.onRemoteProjectAddedForBlock(sid, qualified, bindBlockID)
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}
