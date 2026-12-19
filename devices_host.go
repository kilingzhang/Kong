package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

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
	shellui "kong/internal/ui/shell"
	"kong/internal/ui/workspace"
	"kong/locales"
)

type devicesHost struct {
	a *app
}

func (h *devicesHost) Prefs() *prefs.Preferences { return &h.a.prefs }
func (h *devicesHost) PreferencesChanged()       { h.a.preferencesChanged() }
func (h *devicesHost) IsDesktopPlatform() bool   { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *devicesHost) EffectiveLocale(c *ui.Context) string {
	return h.a.effectiveLocale(c)
}
func (h *devicesHost) Msg() locales.Messages             { return h.a.msg() }
func (h *devicesHost) Tx(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *devicesHost) MotionMode() kit.MotionMode        { return kit.MotionMode(h.a.motion) }
func (h *devicesHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *devicesHost) DisclosureAnim(c *ui.Context) ui.Animation {
	return h.a.agentDisclosureAnim()
}
func (h *devicesHost) MonoFontFamily() string { return h.a.monoFontFamily() }
func (h *devicesHost) TouchControlSize(c *ui.Context, base float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, base)
}
func (h *devicesHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *devicesHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxW)
}
func (h *devicesHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
		Sheet:         opts.Sheet,
		BorderColor:   opts.BorderColor,
		DesktopRadius: opts.DesktopRadius,
		TopPad:        opts.TopPad,
		HorizPad:      opts.HorizPad,
		BottomPad:     opts.BottomPad,
	})
}
func (h *devicesHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, opts)
}
func (h *devicesHost) InvalidateAllWindows()           { h.a.invalidateAllWindows() }
func (h *devicesHost) RunHubUIUpdate(fn func())        { h.a.gwMgr().RunHubUIUpdate(fn) }
func (h *devicesHost) RunServerMain(fn func())         { h.a.gwMgr().RunServerMain(fn) }
func (h *devicesHost) RuntimeReady() bool              { return h.a.winLifecycle.runtimeReady }
func (h *devicesHost) FormatAppError(err error) string { return h.a.gwMgr().FormatAppError(err) }
func (h *devicesHost) QueueErrorToast(err error)       { h.a.shell().QueueErrorToast(err) }
func (h *devicesHost) ActionBlockedToast(title, body string) {
	h.a.shell().ActionBlockedToast(title, body)
}
func (h *devicesHost) SetPendingOpenURL(raw string) { h.a.subsystems.pendingOpenURL = raw }

// NotifyDevicesQuestion tells the person a device asks to be added. Kong in
// front shows the question itself; in the background a system notification
// says it, and clicking it brings Kong and the question forward.
func (h *devicesHost) NotifyDevicesQuestion(id, title, body string) {
	if h.a.win != nil && !h.a.win.IsDestroyed() && h.a.win.IsFocused() {
		return
	}
	h.a.shell().ClearActivityIfPresent(id)
	h.a.shell().HandleActivity(shellui.ActivityEvent{
		ID: id, Title: title, Body: body, Status: "blocked",
		ActionLabel: h.a.msg().DevicesJoinedShow(), OnAction: (&settingsHost{a: h.a}).ShowMainWindow,
	})
}

func (h *devicesHost) ShowDevicesNotice(id, title, body, actionLabel string, onAction func()) {
	h.a.shell().HandleActivity(shellui.ActivityEvent{ID: id, Title: title, Body: body, Status: "info", ActionLabel: actionLabel, OnAction: onAction})
}

func (h *devicesHost) ClearDevicesNotice(id string) { h.a.shell().ClearActivityIfPresent(id) }

func (h *devicesHost) SettingsSubpage() string            { return h.a.settings.Nav.Subpage }
func (h *devicesHost) NavigateSettingsSubpage(sub string) { h.a.settings.NavigateSubpage(sub) }
func (h *devicesHost) ShowDevicesSettings()               { h.a.showDevicesSettings() }
func (h *devicesHost) OpenDeviceSettingsForHost(serverID, categoryID string) {
	h.a.settingsCtrl().OpenDeviceSettingsForHost(serverID, categoryID)
}
func (h *devicesHost) EffectiveSettingsTarget() string {
	return h.a.settingsCtrl().EffectiveSettingsTarget()
}
func (h *devicesHost) TargetSupportsRemoteDesktop(serverID string) bool {
	return h.a.gwMgr().TargetSupportsRemoteDesktop(serverID)
}
func (h *devicesHost) TargetSupportsSSHOutbound(serverID string) bool {
	return h.a.gwMgr().TargetSupportsSSHOutbound(serverID)
}
func (h *devicesHost) TargetSupportsTailscale(serverID string) bool {
	return h.a.gwMgr().TargetSupportsTailscale(serverID)
}
func (h *devicesHost) CanOpenInLocalHostShell(serverID string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(serverID)
}
func (h *devicesHost) CanAddDevice() bool { return h.a.canAddDevice() }
func (h *devicesHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *devicesHost) HasIngressGatewayTarget() bool      { return h.a.gwMgr().HasIngressGatewayTarget() }
func (h *devicesHost) ServerLabel(serverID string) string { return h.a.gwMgr().ServerLabel(serverID) }
func (h *devicesHost) LocalDeviceName() string            { return h.a.gwMgr().LocalDeviceName() }
func (h *devicesHost) RemoteClientLabelLookup() func(context.Context) string {
	return h.a.gwMgr().RemoteClientLabelLookup()
}
func (h *devicesHost) ServerGenFor(serverID string) uint64 { return h.a.gwMgr().ServerGenFor(serverID) }

func (h *devicesHost) LocalServerSnapshot() devicesui.LocalServerSnapshot {
	s := &h.a.server
	if !s.PrefsSync.ClientSyncedKnown {
		s.PrefsSync.ClientSynced = h.a.prefs.Server
		s.PrefsSync.ClientSyncedKnown = true
	}
	return devicesui.LocalServerSnapshot{
		Gen: s.Gen,
		Ops: devicesui.LocalServerOpsFlags{
			HasClient:     s.Client != nil,
			Connected:     s.Connected,
			Connecting:    s.Connecting,
			Stopping:      s.Ops.Stopping,
			Busy:          s.Ops.Busy,
			UpdatePending: h.a.shell().ServerUpdate.UpdatePending,
		},
		Status:       s.Status,
		Draft:        s.PrefsSync.Draft,
		DraftReady:   s.PrefsSync.DraftReady,
		LastErr:      s.LastErr,
		LastErrScope: s.LastErrScope,
		SettingsBusy: s.Ops.Busy,
	}
}

func (h *devicesHost) SetLocalServerDraft(next kongproto.ServerSettings, dirty bool) {
	h.a.server.PrefsSync.Draft = next
	if dirty {
		h.a.server.PrefsSync.SettingsDirty = true
	}
}
func (h *devicesHost) UpdateLocalServerDraft(fn func(*kongproto.ServerSettings)) {
	if fn != nil {
		fn(&h.a.server.PrefsSync.Draft)
	}
}
func (h *devicesHost) MarkLocalServerSettingsDirty() {
	h.a.server.PrefsSync.SettingsDirty = true
}
func (h *devicesHost) ClearLocalServerSettingsQueue() {
	h.a.server.PrefsSync.SettingsDirty = false
	h.a.server.PrefsSync.SettingsQueued = false
}
func (h *devicesHost) ClearLocalServerErr() { h.a.server.LastErr = "" }
func (h *devicesHost) SetLocalServerErr(scope, msg string) {
	h.a.server.LastErrScope = scope
	h.a.server.LastErr = msg
}
func (h *devicesHost) SetLocalServerOpsBusy(busy bool) { h.a.server.Ops.Busy = busy }
func (h *devicesHost) BumpLocalServerStatusSeq()       { h.a.server.StatusSeq++ }
func (h *devicesHost) ApplyLocalP2PProbeResult(res p2p.ProbeResult) {
	netSt := &h.a.server.Status.Network
	if res.IrohEndpointID != "" {
		netSt.IrohEndpointID = res.IrohEndpointID
	}
	if len(res.Relays) > 0 {
		netSt.IrohRelays = append([]kongproto.IrohRelayStatus(nil), res.Relays...)
	}
	netSt.IrohDirectAddrs = append([]string(nil), res.DirectAddrs...)
	netSt.IrohHasPublicAddr = res.HasPublicAddr
	netSt.IrohFakeIPTUN = res.FakeIPTUNDetected
}
func (h *devicesHost) AcceptServerStatus(st kongproto.ServerStatus) {
	h.a.gwMgr().AcceptServerStatus(st)
}

func (h *devicesHost) AcceptDeviceNodeCard(serverID string, card kongproto.NodeCard) {
	h.a.gwMgr().ApplyDeviceNodeCard(serverID, card)
	if device := h.a.settingsCtrl().RemoteDeviceSettings(serverID); device != nil {
		device.Status.NodeCard = &card
	}
}
func (h *devicesHost) ConnectServerAsync()     { h.a.gwMgr().ConnectServerAsync() }
func (h *devicesHost) ConfirmStopServer()      { h.a.gwMgr().ConfirmStopServer() }
func (h *devicesHost) ConfirmRestartServer()   { h.a.gwMgr().ConfirmRestartServer() }
func (h *devicesHost) RefreshServerStatus()    { h.a.gwMgr().RefreshServerStatus() }
func (h *devicesHost) ApplyServerSettings()    { h.a.gwMgr().ApplyServerSettings() }
func (h *devicesHost) FlushServerEdits()       { h.a.gwMgr().FlushServerEdits() }
func (h *devicesHost) OpenServerUpdatePrompt() { h.a.shell().OpenServerUpdatePrompt() }
func (h *devicesHost) RunServerOperation(work func(context.Context, *kongrpc.Client) error) {
	h.a.gwMgr().RunServerOperation(work)
}
func (h *devicesHost) ActiveKongdClient() *kongrpc.Client { return h.a.activeKongdClient() }
func (h *devicesHost) Gateway() gateway.Client            { return h.a.gateway() }
func (h *devicesHost) CallNodeRaw(ctx context.Context, target, method string, params any) (json.RawMessage, error) {
	raw, err := h.a.gwMgr().CallNodeRaw(ctx, target, method, params)
	return raw, err
}
func (h *devicesHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, params, out)
}
func (h *devicesHost) ActiveGatewaySummary() (id, label, route string, rttMs int64, connected bool) {
	return h.a.gwMgr().ActiveGatewaySummary()
}
func (h *devicesHost) ActiveGatewayLossPermille() int64 {
	return h.a.gwMgr().ActiveGatewayLossPermille()
}
func (h *devicesHost) IngressPresence() devicesui.PresenceView {
	h.a.gw.Mu.RLock()
	p := h.a.gw.IngressPresence
	h.a.gw.Mu.RUnlock()
	return devicesui.PresenceView{
		State:      p.State,
		Reason:     p.Reason,
		LastSeenMs: p.LastSeenMs,
		Dormant:    p.Dormant,
	}
}
func (h *devicesHost) IngressGatewayDisplayLabel() string {
	return h.a.gwMgr().IngressGatewayDisplayLabel()
}
func (h *devicesHost) IngressGatewayCandidates(tx locales.Messages) []devicesui.IngressGatewayOption {
	raw := h.a.gwMgr().IngressGatewayCandidates(tx)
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
func (h *devicesHost) Devices() kongproto.DevicesListOutput { return h.a.gwMgr().DevicesSnapshot() }
func (h *devicesHost) RefreshDevicesAsync()                 { h.a.gwMgr().RefreshDevicesAsync() }
func (h *devicesHost) IngressSwitchState() (bool, bool, string) {
	h.a.gw.Mu.RLock()
	defer h.a.gw.Mu.RUnlock()
	return h.a.gw.SwitchMenuOpen, h.a.gw.Switching, h.a.gw.SwitchErr
}
func (h *devicesHost) IngressSwitchMenuOpenPtr() *bool { return &h.a.gw.SwitchMenuOpen }
func (h *devicesHost) ToggleIngressSwitchMenuOpen() {
	h.a.gw.Mu.Lock()
	h.a.gw.SwitchMenuOpen = !h.a.gw.SwitchMenuOpen
	h.a.gw.Mu.Unlock()
}
func (h *devicesHost) ClearIngressSwitchErr() {
	h.a.gw.Mu.Lock()
	h.a.gw.SwitchErr = ""
	h.a.gw.Mu.Unlock()
}
func (h *devicesHost) SwitchIngressGatewayAsync(id string) { h.a.gwMgr().SwitchIngressGatewayAsync(id) }
func (h *devicesHost) FindAlternativeOnlineMobileGateway() (gateway.BootstrapGateway, bool) {
	return h.a.findAlternativeOnlineMobileGateway()
}
func (h *devicesHost) SyncTrayMenu() { h.a.shell().SyncTrayMenu() }

func (h *devicesHost) MeshNodesSnapshot() []kongrpc.MeshNodeSummary {
	return h.a.gwMgr().MeshNodesSnapshot()
}
func (h *devicesHost) RemoteHostsSnapshot() []kongproto.HostRecord {
	return h.a.gwMgr().RemoteHostsSnapshot()
}
func (h *devicesHost) RemoteHostDiags() []string {
	h.a.gw.Mu.RLock()
	defer h.a.gw.Mu.RUnlock()
	return slices.Clone(h.a.gw.HostsDiags)
}
func (h *devicesHost) RemoteConnSnapshot(serverID string) (devicesui.RemoteConnInfo, bool) {
	conn, ok := h.a.gwMgr().RemoteConnSnapshot(serverID)
	if !ok {
		return devicesui.RemoteConnInfo{}, false
	}
	return toDevicesConnInfo(conn), true
}
func (h *devicesHost) ClearRemoteNodeErr(serverID string) {
	h.a.gw.Mu.Lock()
	if cur := h.a.gw.Nodes[serverID]; cur != nil {
		cur.LastErr = ""
	}
	h.a.gw.Mu.Unlock()
}
func (h *devicesHost) RemoteHostStore() devicesui.RemoteHostStore {
	return h.a.gwMgr().RemoteHostStore()
}
func (h *devicesHost) BootstrapStore() *gateway.BootstrapGatewayStore {
	h.a.gw.Mu.RLock()
	defer h.a.gw.Mu.RUnlock()
	return h.a.gw.BootstrapStore
}
func (h *devicesHost) MeshProfileLoaded() bool {
	return h.a.profileSync().Loaded()
}
func (h *devicesHost) ApplyHostsListOutput(out kongproto.HostsListOutput) {
	h.a.gwMgr().ApplyHostsListOutput(out)
}
func (h *devicesHost) SyncRemoteHostsFromLocalServer() { h.a.gwMgr().SyncRemoteHostsFromLocalServer() }
func (h *devicesHost) RetryRemoteHostAsync(serverID string) {
	h.a.gwMgr().RetryRemoteHostAsync(serverID)
}
func (h *devicesHost) RemoveRemoteHostAsync(rec kongproto.HostRecord) {
	h.a.removeRemoteHostAsync(rec)
}
func (h *devicesHost) ToggleRemoteHostDisabled(rec kongproto.HostRecord, disable bool) {
	h.a.toggleRemoteHostDisabled(rec, disable)
}
func (h *devicesHost) PingRemoteHost(serverID string) { h.a.gwMgr().PingRemoteHost(serverID) }
func (h *devicesHost) InstallRemoteServerOverSSH(serverID string, onDone func(error)) {
	h.a.gwMgr().InstallRemoteServerOverSSH(serverID, onDone)
}
func (h *devicesHost) StartMobileIngress(force bool) {
	h.a.gwMgr().StartMobileIngress(force)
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
			Label:           kit.FirstDisplayHostLabel(item.Label),
			Endpoints:       item.Endpoints,
			IrohRelayURLs:   item.IrohRelayURLs,
			IrohDirectAddrs: item.IrohDirectAddrs,
			Card:            item.Card,
		}
	}
	return out
}
func (h *devicesHost) CloudRegistryDiscoveredHosts() []kongproto.DiscoveredHost {
	return h.a.cloudMesh().DiscoveredHosts()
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
func (h *devicesHost) OpenMobileQRScanner() { h.a.openMobileQRScanner() }
func (h *devicesHost) OpenServerExternalURL(url string) error {
	return h.a.gwMgr().OpenServerExternalURL(url)
}
func (h *devicesHost) SSHTargetHintForHost(serverID string) string {
	h.a.gw.Mu.RLock()
	defer h.a.gw.Mu.RUnlock()
	if st := h.a.gw.Nodes[serverID]; st != nil {
		for _, ep := range st.Record.Endpoints {
			if strings.HasPrefix(strings.TrimSpace(ep), "ssh://") {
				return devicesui.ExtractKnownHostsTargetFromEndpoint(ep)
			}
		}
	}
	return ""
}

func (h *devicesHost) RemoteDeviceSnapshot(serverID string) (devicesui.RemoteDeviceSnapshot, bool) {
	st := h.a.settingsCtrl().RemoteDeviceSettings(serverID)
	if st == nil {
		return devicesui.RemoteDeviceSnapshot{}, false
	}
	return devicesui.RemoteDeviceSnapshot{
		ServerID:       st.ServerID,
		Status:         st.Status,
		Draft:          st.FormState.Draft,
		LastErr:        st.LastErr,
		LastErrScope:   st.FormState.LastErrScope,
		Busy:           st.FormState.Busy,
		SigningIn:      st.FormState.SigningIn,
		SigningOut:     st.FormState.SigningOut,
		PendingAuthURL: st.FormState.PendingAuthURL,
		P2PProbing:     st.P2PProbing,
		P2PProbe:       st.P2PProbe,
	}, true
}
func (h *devicesHost) ClearRemoteDeviceErr(serverID string) {
	if st := h.a.settingsCtrl().RemoteDeviceSettings(serverID); st != nil {
		st.LastErr = ""
	}
}
func (h *devicesHost) MarkRemoteDeviceSettingsDirty(serverID string, draft kongproto.ServerSettings) {
	if st := h.a.settingsCtrl().RemoteDeviceSettings(serverID); st != nil {
		st.FormState.Draft = draft
		st.FormState.SettingsDirty = true
	}
}
func (h *devicesHost) ApplyRemoteServerSettings(serverID string, next kongproto.ServerSettings, confirmed bool) {
	h.a.settingsCtrl().ApplyRemoteServerSettings(serverID, next, confirmed)
}
func (h *devicesHost) RefreshRemoteDeviceStatusAsync(serverID string, force bool) {
	h.a.settingsCtrl().RefreshRemoteDeviceStatusAsync(serverID, force)
}
func (h *devicesHost) RefreshRemoteDeviceHostStatusAsync(serverID string, force bool) {
	h.a.settingsCtrl().RefreshRemoteDeviceHostStatusAsync(serverID, force)
}
func (h *devicesHost) RemoteServerSubmitTailnetSignIn(serverID, normHost, normTags, normControl, authKey string) {
	h.a.settingsCtrl().RemoteServerSubmitTailnetSignIn(serverID, normHost, normTags, normControl, authKey)
}
func (h *devicesHost) RemoteServerCancelTailscaleLogin(serverID string) {
	h.a.settingsCtrl().RemoteServerCancelTailscaleLogin(serverID)
}
func (h *devicesHost) RemoteServerLogoutTailscale(serverID string, confirmed bool) {
	h.a.settingsCtrl().RemoteServerLogoutTailscale(serverID, confirmed)
}
func (h *devicesHost) RemoteServerProbeP2P(serverID string) {
	h.a.settingsCtrl().RemoteServerProbeP2P(serverID)
}
func (h *devicesHost) OpenRemoteDesktopForHost(rec kongproto.HostRecord) {
	h.a.remoteDesktop().OpenHost(rec)
}
func (h *devicesHost) RenderRemoteNodeSharedDesktopSubpage(c *ui.Context, p kit.Palette, card ui.Color, serverID string) {
	h.a.settingsCtrl().RenderRemoteNodeSharedDesktopSubpage(c, p, card, serverID)
}

// NewChatOnDevice asks for a folder on the device and opens a new chat in
// it: the system's folder dialog for this computer, Kong's folder picker
// for another device.
func (h *devicesHost) NewChatOnDevice(serverID string) {
	a := h.a
	sid := normalizeServerID(serverID)
	if sid != localServerID || !a.wsCtrl().IsDesktopPlatform() {
		a.subsystems.devices.OpenRemoteFolderPicker(sid, func(chosenSID, chosenPath string) {
			a.leaveSettingsForMain()
			a.addRemoteProjectAndOpen(chosenSID, chosenPath)
		})
		return
	}
	tx := a.msg()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.winLifecycle.settingsWin,
			Title:             tx.DevicesNewChatHere(),
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		chosen := paths[0]
		mygo.RunOnMain(func() {
			a.leaveSettingsForMain()
			a.addRemoteProjectAndOpen(localServerID, chosen)
		})
	}()
}

// OpenDeviceFiles browses the device's files in the main window.
func (h *devicesHost) OpenDeviceFiles(serverID string) {
	h.a.leaveSettingsForMain()
	h.a.wsCtrl().OpenHostWorkbench(serverID, workspace.RPKindFiles)
}

// DeviceChats returns the latest chats whose project is on the device.
func (h *devicesHost) DeviceChats(serverID string, limit int) ([]devicesui.DeviceChat, int) {
	sid := normalizeServerID(serverID)
	var out []devicesui.DeviceChat
	for _, sess := range h.a.chatCtrl().AgentVisibleSessions() {
		if normalizeServerID(kit.AgentSessionServerID(sess)) != sid {
			continue
		}
		out = append(out, devicesui.DeviceChat{
			ID: sess.ID, Title: sess.Title, Running: kit.SessionHasActiveWork(sess), UpdatedAtMs: sess.UpdatedAt,
		})
	}
	devicesui.SortDeviceChats(out)
	total := len(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, total
}

// RunningChatsByDevice counts the running chats of every device.
func (h *devicesHost) RunningChatsByDevice() map[string]int {
	out := make(map[string]int)
	for _, sess := range h.a.chatCtrl().AgentVisibleSessions() {
		if kit.SessionHasActiveWork(sess) {
			out[normalizeServerID(kit.AgentSessionServerID(sess))]++
		}
	}
	return out
}

// OpenChat shows a chat in the main window.
func (h *devicesHost) OpenChat(sessionID string) {
	h.a.leaveSettingsForMain()
	h.a.chatCtrl().AgentOpenSessionFromSearch(sessionID)
}

// ShowDeviceChats filters the sidebar to the device's chats.
func (h *devicesHost) ShowDeviceChats(serverID string) {
	h.a.leaveSettingsForMain()
	sid := normalizeServerID(serverID)
	if h.a.chatCtrl().AgentSingleMachineFilterID() != sid {
		h.a.chatCtrl().AgentClearMachineFilter()
		h.a.chatCtrl().AgentToggleMachineFilter(sid)
	}
	h.a.invalidateAllWindows()
}

func toDevicesConnInfo(c serverConnState) devicesui.RemoteConnInfo {
	return devicesui.RemoteConnInfo{
		Record:           c.Record,
		StatusFlags:      devicesui.RemoteConnStatusFlags{HasCapabilities: c.Status.Capabilities != nil},
		Connecting:       c.Connecting,
		Connected:        c.Connected,
		Installing:       c.Installing,
		Refused:          c.Refused,
		Pinging:          c.Pinging,
		LinkState:        c.LinkState,
		LinkPath:         c.LinkPath,
		LinkLossPermille: c.LinkLossPermille,
		RTTMs:            c.RttMs,
		PingErr:          c.PingErr,
		Presence: devicesui.PresenceView{
			State:      c.Presence.State,
			Reason:     c.Presence.Reason,
			LastSeenMs: c.Presence.LastSeenMs,
			Dormant:    c.Presence.Dormant,
		},
		LastErr:              c.LastErr,
		DisconnectCount:      c.DisconnectCount,
		LastDisconnectReason: c.LastDisconnectReason,
	}
}

func (a *app) renderGlobalRemoteModals(c *ui.Context, p kit.Palette, inSettingsWindow bool) {
	bothOpen := a.win != nil && !a.win.IsDestroyed() && a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed()
	a.remoteDesktop().RenderGlobalOverlays(c, p, bothOpen, inSettingsWindow)
	if !bothOpen || !inSettingsWindow {
		// The question and the link confirmation show over the main
		// window, or the settings window when it is the only one.
		a.subsystems.devices.RenderAskDialogs(c, p)
	}
	if !bothOpen || inSettingsWindow == (a.subsystems.devices.ConnMonitor.OpenedInSettings == 1) {
		a.subsystems.devices.RenderConnectionsMonitorDialog(c, p)
	}
	if !bothOpen || inSettingsWindow == (a.subsystems.devices.P2PDiag.OpenedInSettings == 1) {
		a.subsystems.devices.RenderP2PDiagnosticsDialog(c, p)
	}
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
	if p, ok := resolveExistingOpenPath(rawURL); ok && strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "file:") {
		a.handleOpenFile(p)
		return
	}
	if id, ok := timerCancelID(rawURL); ok {
		cancelTimer(id)
		return
	}
	if a.mobileRuntime().HandleSessionDeepLink(rawURL) {
		return
	}
	if _, err := kongproto.ParseJoinLink(rawURL); err != nil {
		return
	}
	if !a.winLifecycle.runtimeReady || (a.wsCtrl().IsDesktopPlatform() && a.gwMgr().RemoteHostStore() == nil) {
		a.subsystems.pendingOpenURL = rawURL
		return
	}
	a.subsystems.devices.JoinWithLink(rawURL)
}

func (a *app) findAlternativeOnlineMobileGateway() (gateway.BootstrapGateway, bool) {
	if a == nil || a.wsCtrl().IsDesktopPlatform() {
		return gateway.BootstrapGateway{}, false
	}
	now := time.Now()
	a.gw.Mu.RLock()
	activeID := strings.TrimSpace(a.gw.ActiveGatewayID)
	connID := strings.TrimSpace(a.gw.IngressGatewayID)
	store := a.gw.BootstrapStore
	a.gw.Mu.RUnlock()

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
		if h.Card.DeviceKey() == "" || kongproto.IsPhoneDeviceKind(h.Card.Platform) || isCurrent("icloud:"+h.HostID, h.HostID) {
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
			Label:           kit.FirstDisplayHostLabel(h.Label),
			Endpoints:       append([]string(nil), h.Endpoints...),
			IrohRelayURLs:   append([]string(nil), h.IrohRelayURLs...),
			IrohDirectAddrs: append([]string(nil), h.IrohDirectAddrs...),
			Card:            &cardCopy,
			Source:          "icloud",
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
	store := a.gwMgr().RemoteHostStore()
	if store == nil {
		return
	}
	updated := rec
	updated.Disabled = disable
	gen := a.server.Gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, updated)
		apply := func() {
			if a.server.Gen != gen {
				return
			}
			if err != nil {
				a.subsystems.devices.RemoteHosts.PageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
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
	store := a.gwMgr().RemoteHostStore()
	if store == nil {
		return
	}
	gen := a.server.Gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.RemoveHost(ctx, rec.ID, rec.Label)
		apply := func() {
			if a.server.Gen != gen {
				return
			}
			if err != nil {
				a.subsystems.devices.RemoteHosts.PageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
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

func (a *app) openRemoteProjectPicker(serverID, bindBlockID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID && kit.PlatformDesktop {
		a.chatCtrl().AgentOpenProjectPicker(bindBlockID)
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
	if !a.gwMgr().HasControlBackendFor(sid) {
		return
	}
	baseName := previewfs.RemotePathBase(cleanPath)
	if baseName == "" || baseName == "." || baseName == "/" {
		baseName = cleanPath
	}
	gen := a.gwMgr().ServerGenFor(sid)
	go func() {
		ctx := context.Background()
		raw, err := a.gwMgr().CallNodeRaw(ctx, sid, "agent.project.add", map[string]any{
			"name":      baseName,
			"root_path": cleanPath,
		})
		apply := func() {
			if a.gwMgr().ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.subsystems.devices.RemoteHosts.PageErr = err.Error()
				a.shell().QueueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			qualified := gateway.QualifyAgentRawPayload(sid, raw)
			a.gwMgr().OnRemoteProjectAddedForBlock(sid, qualified, bindBlockID)
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (h *devicesHost) NodeConfigFor(serverID string) (kongproto.NodeConfig, bool) {
	return h.a.gwMgr().NodeConfigFor(serverID)
}

func (h *devicesHost) ActiveMediaLinks() []devicesui.MediaLinkInfo {
	raw := h.a.remoteDesktop().ActiveMediaLinks()
	if len(raw) == 0 {
		return nil
	}
	out := make([]devicesui.MediaLinkInfo, 0, len(raw))
	for _, m := range raw {
		out = append(out, devicesui.MediaLinkInfo{
			Key:           m.Key,
			RecordID:      m.RecordID,
			HostID:        m.HostID,
			Label:         m.Label,
			TransportKind: m.TransportKind,
			PathKind:      m.PathKind,
			RTTMs:         m.RTTMs,
			BitrateBps:    m.BitrateBps,
			TxBytes:       m.TxBytes,
			RxBytes:       m.RxBytes,
			Codec:         m.Codec,
			FPS:           m.FPS,
			Width:         m.Width,
			Height:        m.Height,
			LossPct:       m.LossPct,
		})
	}
	return out
}

func (h *devicesHost) ActiveIngressLinkStats() (kongrpc.MeshLinkStats, bool) {
	return h.a.gwMgr().ActiveIngressLinkStats()
}

func (h *devicesHost) SaveNodeProxyConfig(serverID string, cfg kongproto.NodeProxyConfig, onError func(error)) {
	sid := kit.NormalizeServerID(serverID)
	h.a.invalidateAllWindows()
	h.a.profileSync().MutateNodeConfigAsync(sid, func(nc *kongproto.NodeConfig) {
		nc.Proxy = cfg
	}, nil, false, func(saved kongproto.NodeConfig, err error) {
		apply := func() {
			if err != nil {
				if onError != nil {
					onError(err)
				} else {
					h.a.shell().QueueErrorToast(err)
				}
				h.a.invalidateAllWindows()
				return
			}
			h.a.gwMgr().StoreNodeConfig(sid, saved)
			if sid == localServerID {
				h.a.gwMgr().RefreshServerStatus()
			} else {
				h.a.settingsCtrl().RefreshRemoteDeviceStatusAsync(sid, true)
			}
			h.a.invalidateAllWindows()
		}
		if h.a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}
