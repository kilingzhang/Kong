package devices

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	"github.com/egoist/mygo/ui"

	"kong/internal/applecloud"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/mobilekeepalive"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	client            *kongrpc.Client
	toasts            []string
	mu                sync.Mutex
	prefs             *prefs.Preferences
	desktop           bool
	locale            string
	motion            kit.MotionMode
	subpage           string
	target            string
	hasControl        bool
	hasIngress        bool
	canAddDevice      bool
	localSnap         LocalServerSnapshot
	remoteHosts       []kongproto.HostRecord
	remoteConns       map[string]RemoteConnInfo
	remoteDevices     map[string]RemoteDeviceSnapshot
	cloudSnap         AppleCloudSnapshot
	cloudDiscovered   []kongproto.DiscoveredHost
	meshNodes         []kongrpc.MeshNodeSummary
	ingressPresence   PresenceView
	devices           kongproto.DevicesListOutput
	devicesRefreshes  int
	ingressSwitching  bool
	ingressSwitchErr  string
	keepAliveStatus   mobilekeepalive.Status
	hostStore         RemoteHostStore
	bootstrapStore    *gateway.BootstrapGatewayStore
	meshProfileLoaded bool
	gatewayID         string
	gatewayLabel      string
	gatewayRoute      string
	switchGatewayIDs  []string
	pinnedGatewayID   string
	ingressCandidates []IngressGatewayOption
	mobileRetryCount  int
	wakeable          map[string]bool
	woken             []string
	wakeState         gateway.WakeState

	fetchICloudFn       func(context.Context)
	callNodeRawFn       func(context.Context, string, string, any) (json.RawMessage, error)
	callServerNodeFn    func(context.Context, string, string, any, any) error
	openExternalURLFn   func(string) error
	applySettingsCount  int
	connectCount        int
	refreshCount        int
	invalidateCount     int
	preferencesSaved    int
	pendingOpenURL      string
	openedDesktopHosts  []string
	sharesDesktop       bool
	openedSettingsHosts []string
	openedProjects      [][2]string
	lastToastTitle      string
	notices             []string
	lastToastBody       string
	lastErrToast        error
	nodeConfigs         map[string]kongproto.NodeConfig
	savedProxies        []kongproto.NodeProxyConfig
	ingressLinkStats    *kongrpc.MeshLinkStats
	mediaLinks          []MediaLinkInfo
	gw                  gateway.Client
	localShell          bool
	chats               map[string][]DeviceChat
	openedChats         []string
	shownDeviceChats    []string
}

func newFakeHost() *fakeHost {
	p := prefs.Default()
	return &fakeHost{
		prefs:         &p,
		desktop:       true,
		locale:        "en",
		motion:        kit.MotionOff,
		target:        localServerID,
		hasControl:    true,
		canAddDevice:  true,
		remoteConns:   make(map[string]RemoteConnInfo),
		remoteDevices: make(map[string]RemoteDeviceSnapshot),
		cloudSnap:     AppleCloudSnapshot{Status: applecloud.AccountStatus{State: "available"}},
		localSnap:     LocalServerSnapshot{Ops: LocalServerOpsFlags{Connected: true}, DraftReady: true},
	}
}

func (f *fakeHost) Prefs() *prefs.Preferences { return f.prefs }
func (f *fakeHost) PreferencesChanged()       { f.preferencesSaved++ }
func (f *fakeHost) IsDesktopPlatform() bool   { return f.desktop }
func (f *fakeHost) EffectiveLocale(*ui.Context) string {
	if f.prefs != nil && f.prefs.Interface.Language != "" {
		return f.prefs.Interface.Language
	}
	if f.locale != "" {
		return f.locale
	}
	return "en"
}
func (f *fakeHost) Msg() locales.Messages {
	return locales.In(f.EffectiveLocale(nil))
}
func (f *fakeHost) Tx(c *ui.Context) locales.Messages {
	return locales.In(f.EffectiveLocale(c))
}
func (f *fakeHost) MotionMode() kit.MotionMode                           { return f.motion }
func (f *fakeHost) MotionDisabled(*ui.Context) bool                      { return f.motion == kit.MotionOff }
func (f *fakeHost) DisclosureAnim(*ui.Context) ui.Animation              { return ui.Animation{} }
func (f *fakeHost) MonoFontFamily() string                               { return "" }
func (f *fakeHost) TouchControlSize(_ *ui.Context, base float32) float32 { return base }
func (f *fakeHost) TouchHapticSelection(*ui.Context)                     {}
func (f *fakeHost) ConfigureAdaptiveDialog(_ *ui.Context, _ ui.Element, panel ui.Element, maxW float32) (bool, float32) {
	panel.Width(maxW)
	return false, maxW
}
func (f *fakeHost) StyleAdaptiveDialogPanel(_ *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	panel.Radius(opts.DesktopRadius).Padding(opts.TopPad, opts.HorizPad, opts.BottomPad, opts.HorizPad)
}
func (f *fakeHost) BindAdaptiveSheetGesture(*ui.Context, ui.Element, ui.Element, kit.AdaptiveSheetGestureOpts) bool {
	return false
}
func (f *fakeHost) InvalidateAllWindows()               { f.invalidateCount++ }
func (f *fakeHost) RunHubUIUpdate(fn func())            { fn() }
func (f *fakeHost) RunServerMain(fn func())             { fn() }
func (f *fakeHost) RuntimeReady() bool                  { return false }
func (f *fakeHost) FormatAppError(err error) string     { return err.Error() }
func (f *fakeHost) QueueErrorToast(err error)           { f.lastErrToast = err }
func (f *fakeHost) QueueToast(_, title, _ string)       { f.toasts = append(f.toasts, title) }
func (f *fakeHost) ServerClient(string) *kongrpc.Client { return f.client }
func (f *fakeHost) ActionBlockedToast(t, b string)      { f.lastToastTitle, f.lastToastBody = t, b }
func (f *fakeHost) NotifyDevicesQuestion(id, title, body string) {
	f.notices = append(f.notices, "question:"+title+"|"+body)
}
func (f *fakeHost) ShowDevicesNotice(id, title, body, _ string, _ func()) {
	f.notices = append(f.notices, "notice:"+title)
}
func (f *fakeHost) ClearDevicesNotice(id string)       { f.notices = append(f.notices, "clear:"+id) }
func (f *fakeHost) SetPendingOpenURL(raw string)       { f.pendingOpenURL = raw }
func (f *fakeHost) SettingsSubpage() string            { return f.subpage }
func (f *fakeHost) NavigateSettingsSubpage(sub string) { f.subpage = sub }
func (f *fakeHost) ShowDevicesSettings()               {}
func (f *fakeHost) OpenScheduledTasks(string)          {}
func (f *fakeHost) OpenDeviceSettingsForHost(id, _ string) {
	f.openedSettingsHosts = append(f.openedSettingsHosts, id)
}
func (f *fakeHost) EffectiveSettingsTarget() string         { return f.target }
func (f *fakeHost) TargetSupportsRemoteDesktop(string) bool { return f.sharesDesktop }
func (f *fakeHost) TargetSupportsSSHOutbound(string) bool   { return true }
func (f *fakeHost) TargetSupportsTailscale(string) bool     { return true }
func (f *fakeHost) CanOpenInLocalHostShell(string) bool     { return f.localShell }
func (f *fakeHost) CanAddDevice() bool                      { return f.canAddDevice }
func (f *fakeHost) HasControlBackendFor(string) bool        { return f.hasControl }
func (f *fakeHost) HasIngressGatewayTarget() bool           { return f.hasIngress }
func (f *fakeHost) ServerLabel(serverID string) string {
	if (serverID == "" || serverID == localServerID) && f.gatewayLabel != "" {
		return f.gatewayLabel
	}
	for _, r := range f.remoteHosts {
		if r.ID == serverID {
			return r.Label
		}
	}
	return "Local Mac"
}
func (f *fakeHost) LocalDeviceName() string { return "Test Mac" }
func (f *fakeHost) RemoteClientLabelLookup() func(context.Context) string {
	return func(context.Context) string { return "Test Client" }
}
func (f *fakeHost) ServerGenFor(string) uint64               { return f.localSnap.Gen }
func (f *fakeHost) LocalServerSnapshot() LocalServerSnapshot { return f.localSnap }
func (f *fakeHost) SetLocalServerDraft(next kongproto.ServerSettings, _ bool) {
	f.localSnap.Draft = next
	f.localSnap.DraftReady = true
}
func (f *fakeHost) UpdateLocalServerDraft(fn func(*kongproto.ServerSettings)) {
	fn(&f.localSnap.Draft)
}
func (f *fakeHost) MarkLocalServerSettingsDirty()  {}
func (f *fakeHost) ClearLocalServerSettingsQueue() {}
func (f *fakeHost) ClearLocalServerErr()           { f.localSnap.LastErr, f.localSnap.LastErrScope = "", "" }
func (f *fakeHost) SetLocalServerErr(s, m string) {
	f.localSnap.LastErrScope, f.localSnap.LastErr = s, m
}
func (f *fakeHost) SetLocalServerOpsBusy(busy bool)          { f.localSnap.Ops.Busy = busy }
func (f *fakeHost) BumpLocalServerStatusSeq()                {}
func (f *fakeHost) ApplyLocalP2PProbeResult(p2p.ProbeResult) {}
func (f *fakeHost) AcceptServerStatus(st kongproto.ServerStatus) {
	f.localSnap.Status = st
}
func (f *fakeHost) ConnectServerAsync()                                             { f.connectCount++ }
func (f *fakeHost) ConfirmRestartServer()                                           {}
func (f *fakeHost) RefreshServerStatus()                                            { f.refreshCount++ }
func (f *fakeHost) ApplyServerSettings()                                            { f.applySettingsCount++ }
func (f *fakeHost) FlushServerEdits()                                               {}
func (f *fakeHost) OpenServerUpdatePrompt()                                         {}
func (f *fakeHost) RunServerOperation(func(context.Context, *kongrpc.Client) error) {}
func (f *fakeHost) ActiveKongdClient() *kongrpc.Client                              { return nil }
func (f *fakeHost) Gateway() gateway.Client                                         { return f.gw }
func (f *fakeHost) CallNodeRaw(ctx context.Context, target, method string, params any) (json.RawMessage, error) {
	if f.callNodeRawFn != nil {
		return f.callNodeRawFn(ctx, target, method, params)
	}
	return nil, nil
}
func (f *fakeHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	if f.callServerNodeFn != nil {
		return f.callServerNodeFn(ctx, serverID, method, params, out)
	}
	return nil
}

func (f *fakeHost) AcceptDeviceNodeCard(serverID string, card kongproto.NodeCard) {
	if serverID == localServerID {
		f.localSnap.Status.NodeCard = &card
	}
	for index := range f.meshNodes {
		if f.meshNodes[index].ID == serverID {
			f.meshNodes[index].NodeCard = &card
		}
	}
}
func (f *fakeHost) ActiveGatewaySummary() (string, string, string, int64, bool) {
	return f.gatewayID, f.gatewayLabel, f.gatewayRoute, 0, f.localSnap.Ops.Connected
}
func (f *fakeHost) ActiveGatewayLossPermille() int64 { return 0 }
func (f *fakeHost) IngressPresence() PresenceView    { return f.ingressPresence }
func (f *fakeHost) IngressGatewayDisplayLabel() string {
	if f.gatewayLabel != "" {
		return f.gatewayLabel
	}
	return "Local Mac"
}
func (f *fakeHost) IngressGatewayCandidates(locales.Messages) []IngressGatewayOption {
	return slices.Clone(f.ingressCandidates)
}
func (f *fakeHost) Devices() kongproto.DevicesListOutput { return f.devices }
func (f *fakeHost) RefreshDevicesAsync()                 { f.devicesRefreshes++ }
func (f *fakeHost) IngressSwitchState() (bool, string) {
	return f.ingressSwitching, f.ingressSwitchErr
}
func (f *fakeHost) ClearIngressSwitchErr() { f.ingressSwitchErr = "" }
func (f *fakeHost) SwitchIngressGatewayAsync(id string) {
	f.switchGatewayIDs = append(f.switchGatewayIDs, id)
}
func (f *fakeHost) IngressPinnedID() string                      { return f.pinnedGatewayID }
func (f *fakeHost) PinIngressGateway(id string)                  { f.pinnedGatewayID = id }
func (f *fakeHost) SyncTrayMenu()                                {}
func (f *fakeHost) MeshNodesSnapshot() []kongrpc.MeshNodeSummary { return slices.Clone(f.meshNodes) }
func (f *fakeHost) RemoteHostsSnapshot() []kongproto.HostRecord  { return slices.Clone(f.remoteHosts) }
func (f *fakeHost) RemoteHostDiags() []string                    { return nil }
func (f *fakeHost) RemoteConnSnapshot(serverID string) (RemoteConnInfo, bool) {
	c, ok := f.remoteConns[serverID]
	return c, ok
}
func (f *fakeHost) ClearRemoteNodeErr(string)                      {}
func (f *fakeHost) RemoteHostStore() RemoteHostStore               { return f.hostStore }
func (f *fakeHost) BootstrapStore() *gateway.BootstrapGatewayStore { return f.bootstrapStore }
func (f *fakeHost) MeshProfileLoaded() bool                        { return f.meshProfileLoaded }
func (f *fakeHost) ApplyHostsListOutput(out kongproto.HostsListOutput) {
	f.remoteHosts = slices.Clone(out.Hosts)
}
func (f *fakeHost) SyncRemoteHostsFromLocalServer()                     {}
func (f *fakeHost) RetryRemoteHostAsync(string)                         {}
func (f *fakeHost) CanWake(id string) bool                              { return f.wakeable[id] }
func (f *fakeHost) WakeDevice(id string)                                { f.woken = append(f.woken, id) }
func (f *fakeHost) WakeState(string) gateway.WakeState                  { return f.wakeState }
func (f *fakeHost) RemoveRemoteHostAsync(kongproto.HostRecord)          {}
func (f *fakeHost) ToggleRemoteHostDisabled(kongproto.HostRecord, bool) {}
func (f *fakeHost) PingRemoteHost(string)                               {}
func (f *fakeHost) InstallRemoteServerOverSSH(string, func(error))      {}
func (f *fakeHost) StartMobileIngress(bool)                             { f.mobileRetryCount++ }
func (f *fakeHost) AppleCloudStatusSnapshot() AppleCloudSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cloudSnap
}
func (f *fakeHost) CloudRegistrySnapshot() []CloudRegistryHost { return nil }
func (f *fakeHost) CloudRegistryDiscoveredHosts() []kongproto.DiscoveredHost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.cloudDiscovered)
}
func (f *fakeHost) NormalizeCloudEndpoints(endpoints []string) []string { return endpoints }
func (f *fakeHost) FetchICloudPeerHosts(ctx context.Context) {
	if f.fetchICloudFn != nil {
		f.fetchICloudFn(ctx)
	}
}
func (f *fakeHost) TriggerCloudMeshSync()                           {}
func (f *fakeHost) TriggerCloudMeshSyncAndPublish()                 {}
func (f *fakeHost) SyncLocalServerCloudMeshAsync()                  {}
func (f *fakeHost) MobileKeepAliveSnapshot() mobilekeepalive.Status { return f.keepAliveStatus }
func (f *fakeHost) OpenMobileQRScanner()                            {}
func (f *fakeHost) OpenServerExternalURL(rawURL string) error {
	if f.openExternalURLFn != nil {
		return f.openExternalURLFn(rawURL)
	}
	return nil
}
func (f *fakeHost) SSHTargetHintForHost(string) string { return "" }
func (f *fakeHost) RemoteDeviceSnapshot(serverID string) (RemoteDeviceSnapshot, bool) {
	s, ok := f.remoteDevices[serverID]
	return s, ok
}
func (f *fakeHost) ClearRemoteDeviceErr(string)                                            {}
func (f *fakeHost) MarkRemoteDeviceSettingsDirty(string, kongproto.ServerSettings)         {}
func (f *fakeHost) ApplyRemoteServerSettings(string, kongproto.ServerSettings, bool)       {}
func (f *fakeHost) RefreshRemoteDeviceStatusAsync(string, bool)                            {}
func (f *fakeHost) RefreshRemoteDeviceHostStatusAsync(string, bool)                        {}
func (f *fakeHost) RemoteServerSubmitTailnetSignIn(string, string, string, string, string) {}
func (f *fakeHost) RemoteServerCancelTailscaleLogin(string)                                {}
func (f *fakeHost) RemoteServerLogoutTailscale(string, bool)                               {}
func (f *fakeHost) OpenRemoteDesktopForHost(rec kongproto.HostRecord) {
	f.openedDesktopHosts = append(f.openedDesktopHosts, rec.ID)
}
func (f *fakeHost) OpenIngressRemoteDesktop() {
	f.openedDesktopHosts = append(f.openedDesktopHosts, localServerID)
}
func (f *fakeHost) RenderRemoteNodeSharedDesktopSubpage(*ui.Context, kit.Palette, ui.Color, string) {}
func (f *fakeHost) NewChatOnDevice(string)                                                          {}
func (f *fakeHost) OpenDeviceFiles(string)                                                          {}
func (f *fakeHost) DeviceChats(serverID string, limit int) ([]DeviceChat, int) {
	all := f.chats[serverID]
	if len(all) > limit {
		return all[:limit], len(all)
	}
	return all, len(all)
}
func (f *fakeHost) RunningChatsByDevice() map[string]int {
	out := map[string]int{}
	for sid, chats := range f.chats {
		for _, chat := range chats {
			if chat.Running {
				out[sid]++
			}
		}
	}
	return out
}
func (f *fakeHost) OpenChat(id string) { f.openedChats = append(f.openedChats, id) }
func (f *fakeHost) ShowDeviceChats(server string) {
	f.shownDeviceChats = append(f.shownDeviceChats, server)
}
func (f *fakeHost) NodeConfigFor(serverID string) (kongproto.NodeConfig, bool) {
	if f.nodeConfigs != nil {
		if nc, ok := f.nodeConfigs[serverID]; ok {
			return nc, true
		}
	}
	return kongproto.DefaultNodeConfig(kongproto.ServerSettings{}), false
}
func (f *fakeHost) SaveNodeProxyConfig(serverID string, cfg kongproto.NodeProxyConfig, _ func(error)) {
	if f.nodeConfigs == nil {
		f.nodeConfigs = make(map[string]kongproto.NodeConfig)
	}
	nc, _ := f.NodeConfigFor(serverID)
	nc.Proxy = cfg
	f.nodeConfigs[serverID] = nc
	f.savedProxies = append(f.savedProxies, cfg)
}

func (f *fakeHost) ActiveMediaLinks() []MediaLinkInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]MediaLinkInfo(nil), f.mediaLinks...)
}

func (f *fakeHost) ActiveIngressLinkStats() (kongrpc.MeshLinkStats, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ingressLinkStats == nil {
		return kongrpc.MeshLinkStats{}, false
	}
	return *f.ingressLinkStats, true
}
