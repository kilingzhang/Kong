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
	mu                sync.Mutex
	prefs             *prefs.Preferences
	desktop           bool
	locale            string
	motion            kit.MotionMode
	subpage           string
	target            string
	hasControl        bool
	hasIngress        bool
	canPair           bool
	localSnap         LocalServerSnapshot
	remoteHosts       []kongproto.HostRecord
	remoteConns       map[string]RemoteConnInfo
	remoteDevices     map[string]RemoteDeviceSnapshot
	cloudSnap         AppleCloudSnapshot
	cloudDiscovered   []kongproto.DiscoveredHost
	meshNodes         []kongrpc.MeshNodeSummary
	ingressPresence   PresenceView
	ingressClients    []kongproto.PairedClientSummary
	ingressMenuOpen   bool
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
	mobileRetryCount  int

	fetchICloudFn      func(context.Context)
	callNodeRawFn      func(context.Context, string, string, any) (json.RawMessage, error)
	callServerNodeFn   func(context.Context, string, string, any, any) (uint64, error)
	openExternalURLFn  func(string) error
	applySettingsCount int
	connectCount       int
	refreshCount       int
	invalidateCount    int
	preferencesSaved   int
	pendingOpenURL     string
	openedDesktopHosts []string
	openedProjects     [][2]string
	lastToastTitle     string
	lastToastBody      string
	lastErrToast       error
	nodeConfigs        map[string]kongproto.NodeConfig
	savedProxies       []kongproto.NodeProxyConfig
	ingressLinkStats   *kongrpc.LinkDirectionStats
	mediaLinks         []MediaLinkInfo
	savedRoutePolicies []kongproto.HostRoutePolicy
	savedP2PPolicies   []kongproto.HostP2PPolicy
	gw                 gateway.Client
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
		canPair:       true,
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
func (f *fakeHost) InvalidateAllWindows()                    { f.invalidateCount++ }
func (f *fakeHost) RunHubUIUpdate(fn func())                 { fn() }
func (f *fakeHost) RunServerMain(fn func())                  { fn() }
func (f *fakeHost) RuntimeReady() bool                       { return false }
func (f *fakeHost) FormatAppError(err error) string          { return err.Error() }
func (f *fakeHost) QueueErrorToast(err error)                { f.lastErrToast = err }
func (f *fakeHost) ActionBlockedToast(t, b string)           { f.lastToastTitle, f.lastToastBody = t, b }
func (f *fakeHost) SetPendingOpenURL(raw string)             { f.pendingOpenURL = raw }
func (f *fakeHost) SettingsSubpage() string                  { return f.subpage }
func (f *fakeHost) NavigateSettingsSubpage(sub string)       { f.subpage = sub }
func (f *fakeHost) ShowDevicesSettings()                     {}
func (f *fakeHost) OpenDeviceSettingsForHost(string, string) {}
func (f *fakeHost) RenderAdvancedSubpageRow(*ui.Context, kit.Palette, ui.Color, string, string, string) {
}
func (f *fakeHost) EffectiveSettingsTarget() string { return f.target }
func (f *fakeHost) IsCurrentSettingsDevice(rec kongproto.HostRecord) bool {
	return rec.ID == f.target
}
func (f *fakeHost) TargetSupportsRemoteDesktop(string) bool { return false }
func (f *fakeHost) TargetSupportsSSHOutbound(string) bool   { return true }
func (f *fakeHost) TargetSupportsTailscale(string) bool     { return true }
func (f *fakeHost) CanOpenInLocalHostShell(string) bool     { return false }
func (f *fakeHost) CanPairServer() bool                     { return f.canPair }
func (f *fakeHost) HasControlBackendFor(string) bool        { return f.hasControl }
func (f *fakeHost) HasIngressGatewayTarget() bool           { return f.hasIngress }
func (f *fakeHost) ServerLabel(serverID string) string {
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
func (f *fakeHost) ConfirmStopServer()                                              {}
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
func (f *fakeHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	if f.callServerNodeFn != nil {
		return f.callServerNodeFn(ctx, serverID, method, params, out)
	}
	return 1, nil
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
func (f *fakeHost) IngressPresence() PresenceView { return f.ingressPresence }
func (f *fakeHost) IngressGatewayDisplayLabel() string {
	if f.gatewayLabel != "" {
		return f.gatewayLabel
	}
	return "Local Mac"
}
func (f *fakeHost) IngressGatewayCandidates(locales.Messages) []IngressGatewayOption { return nil }
func (f *fakeHost) IngressPairedClients() []kongproto.PairedClientSummary {
	return slices.Clone(f.ingressClients)
}
func (f *fakeHost) SetIngressPairedClients(clients []kongproto.PairedClientSummary) {
	f.ingressClients = slices.Clone(clients)
}
func (f *fakeHost) IngressSwitchState() (bool, bool, string) {
	return f.ingressMenuOpen, f.ingressSwitching, f.ingressSwitchErr
}
func (f *fakeHost) IngressSwitchMenuOpenPtr() *bool { return &f.ingressMenuOpen }
func (f *fakeHost) ToggleIngressSwitchMenuOpen()    { f.ingressMenuOpen = !f.ingressMenuOpen }
func (f *fakeHost) ClearIngressSwitchErr()          { f.ingressSwitchErr = "" }
func (f *fakeHost) SwitchIngressGatewayAsync(id string) {
	f.switchGatewayIDs = append(f.switchGatewayIDs, id)
}
func (f *fakeHost) FindAlternativeOnlineMobileGateway() (gateway.BootstrapGateway, bool) {
	return gateway.BootstrapGateway{}, false
}
func (f *fakeHost) SyncTrayMenu()                                {}
func (f *fakeHost) MeshNodesSnapshot() []kongrpc.MeshNodeSummary { return slices.Clone(f.meshNodes) }
func (f *fakeHost) RemoteHostsSnapshot() []kongproto.HostRecord  { return slices.Clone(f.remoteHosts) }
func (f *fakeHost) RemoteHostDiags() []string                    { return nil }
func (f *fakeHost) RemoteConnSnapshot(serverID string) (RemoteConnInfo, bool) {
	c, ok := f.remoteConns[serverID]
	return c, ok
}
func (f *fakeHost) ClearRemoteNodeErr(string) {}
func (f *fakeHost) HostTransportKind(rec kongproto.HostRecord, _ RemoteConnInfo) string {
	if len(rec.Endpoints) > 0 {
		return kongproto.TransportForEndpoint(rec.Endpoints[0])
	}
	return "lan"
}
func (f *fakeHost) HostTailnetSubnetRouted(kongproto.HostRecord, RemoteConnInfo) bool {
	return false
}
func (f *fakeHost) IsInsecureRemoteEndpoint(string) bool { return false }
func (f *fakeHost) BuildInitialRouteStates([]string, kongproto.NetworkStatus) []RouteEndpointState {
	return nil
}
func (f *fakeHost) RemoteHostStore() RemoteHostStore               { return f.hostStore }
func (f *fakeHost) BootstrapStore() *gateway.BootstrapGatewayStore { return f.bootstrapStore }
func (f *fakeHost) MeshProfileLoaded() bool                        { return f.meshProfileLoaded }
func (f *fakeHost) ApplyHostsListOutput(out kongproto.HostsListOutput) {
	f.remoteHosts = slices.Clone(out.Hosts)
}
func (f *fakeHost) SyncRemoteHostsFromLocalServer()                     {}
func (f *fakeHost) RetryRemoteHostAsync(string)                         {}
func (f *fakeHost) RemoveRemoteHostAsync(kongproto.HostRecord)          {}
func (f *fakeHost) ToggleRemoteHostDisabled(kongproto.HostRecord, bool) {}
func (f *fakeHost) SaveRemoteHostPolicies(rec kongproto.HostRecord, route kongproto.HostRoutePolicy, p2p kongproto.HostP2PPolicy) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedRoutePolicies = append(f.savedRoutePolicies, route)
	f.savedP2PPolicies = append(f.savedP2PPolicies, p2p)
	for i := range f.remoteHosts {
		if f.remoteHosts[i].ID == rec.ID {
			f.remoteHosts[i].RoutePolicy = route
			f.remoteHosts[i].P2PPolicy = p2p
		}
	}
}
func (f *fakeHost) PingRemoteHost(string)                           {}
func (f *fakeHost) PingAllEndpointsAsync(string)                    {}
func (f *fakeHost) PingSingleEndpointAsync(string, int)             {}
func (f *fakeHost) MoveHostEndpoint(kongproto.HostRecord, int, int) {}
func (f *fakeHost) InstallRemoteServerOverSSH(string, func(error))  {}
func (f *fakeHost) StartOrUpdateMobileHostConnector(bool)           { f.mobileRetryCount++ }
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
func (f *fakeHost) RefreshRemoteDevicePairedClientsAsync(string, bool)                     {}
func (f *fakeHost) RefreshRemoteDeviceHostStatusAsync(string, bool)                        {}
func (f *fakeHost) RefreshIngressPairedClientsAsync()                                      {}
func (f *fakeHost) RemoteServerCreatePairing(string)                                       {}
func (f *fakeHost) RemoteServerRevokePairedClient(string, string, bool)                    {}
func (f *fakeHost) RemoteServerSubmitTailnetSignIn(string, string, string, string, string) {}
func (f *fakeHost) RemoteServerCancelTailscaleLogin(string)                                {}
func (f *fakeHost) RemoteServerLogoutTailscale(string, bool)                               {}
func (f *fakeHost) RemoteServerProbeP2P(string)                                            {}
func (f *fakeHost) RemoteServerSetDevicePermissions(string, string, bool, bool)            {}
func (f *fakeHost) OpenRemoteDesktopForHost(rec kongproto.HostRecord) {
	f.openedDesktopHosts = append(f.openedDesktopHosts, rec.ID)
}
func (f *fakeHost) RenderRemoteNodeSharedDesktopSubpage(*ui.Context, kit.Palette, ui.Color, string) {}
func (f *fakeHost) AddRemoteProjectAndOpen(serverID, remotePath string) {
	f.openedProjects = append(f.openedProjects, [2]string{serverID, remotePath})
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

func (f *fakeHost) ActiveIngressLinkStats() (kongrpc.LinkDirectionStats, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ingressLinkStats == nil {
		return kongrpc.LinkDirectionStats{}, false
	}
	return *f.ingressLinkStats, true
}
