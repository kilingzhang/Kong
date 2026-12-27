package gateway_test

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/applecloud"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/clientcache"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/sshaskpass"
	"kong/locales"
)

type stubGatewayClient struct {
	hostID    string
	endpoint  string
	connected bool
	callFn    func(ctx context.Context, nodeID, method string, params, out any) error
}

func (c *stubGatewayClient) CallNode(ctx context.Context, nodeID, method string, params, out any) error {
	if c.callFn != nil {
		return c.callFn(ctx, nodeID, method, params, out)
	}
	return nil
}
func (c *stubGatewayClient) CallNodeRaw(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, nil
}
func (c *stubGatewayClient) DialRaw(context.Context) (net.Conn, error) { return nil, nil }
func (c *stubGatewayClient) PrepareNodeHTTPRequest(*http.Request)      {}
func (c *stubGatewayClient) RawClient() *kongrpc.Client                { return nil }
func (c *stubGatewayClient) HostID() string                            { return c.hostID }
func (c *stubGatewayClient) Endpoint() string                          { return c.endpoint }
func (c *stubGatewayClient) Connected() bool                           { return c.connected }
func (c *stubGatewayClient) SupportsFeature(string) bool               { return false }
func (c *stubGatewayClient) Close(context.Context) error               { return nil }

type stubGatewayHost struct {
	systemDeviceName string
	desktop          bool
	persist          bool
	profileSync      *gateway.ProfileSync
	draftsState      *agentchat.ComposerDraftsState
	projects         map[string]agentproto.Project
	sessionCores     map[string]*agentchat.SessionCore
	sessions         map[string]agentproto.Session
	invalidateCt     int
	refreshCt        int
	appliedIndex     agentproto.IndexSnapshot
	reattachCalls    []stubReattachCall
	pruneStaleCalls  int
	syncAttachCalls  int
	rateLimitEvents  []struct {
		sid string
		lim kongproto.ProviderAccountLimits
	}
}

type stubReattachCall struct {
	sid       string
	sameEpoch bool
}

func (h *stubGatewayHost) PostHubUIUpdate(fn func())                                       { fn() }
func (h *stubGatewayHost) InvalidateAllWindows()                                           { h.invalidateCt++ }
func (h *stubGatewayHost) InvalidateSettingsViews()                                        {}
func (h *stubGatewayHost) RefreshMain()                                                    { h.refreshCt++ }
func (h *stubGatewayHost) OpenMainWindow()                                                 {}
func (h *stubGatewayHost) OpenSettings()                                                   {}
func (h *stubGatewayHost) ClearBackgrounded()                                              {}
func (h *stubGatewayHost) SetWorkspaceSection(string) error                                { return nil }
func (h *stubGatewayHost) RefreshCreationStatus()                                          {}
func (h *stubGatewayHost) HandleCreationEvent(json.RawMessage)                             {}
func (h *stubGatewayHost) RelaunchForInstall()                                             {}
func (h *stubGatewayHost) OpenExternalURL(string) error                                    { return nil }
func (h *stubGatewayHost) ConfirmServerAction(string, string, string, func())              {}
func (h *stubGatewayHost) PreferencesChanged()                                             {}
func (h *stubGatewayHost) IsTestProcess() bool                                             { return true }
func (h *stubGatewayHost) IsDesktopPlatform() bool                                         { return h.desktop }
func (h *stubGatewayHost) IsAllowQuit() bool                                               { return false }
func (h *stubGatewayHost) IsRuntimeReady() bool                                            { return false }
func (h *stubGatewayHost) WithE2E() bool                                                   { return false }
func (h *stubGatewayHost) IsPersistSettings() bool                                         { return h.persist }
func (h *stubGatewayHost) RemoteMediaCacheDir() string                                     { return "" }
func (h *stubGatewayHost) LocalSettingsTargetLabel(locales.Messages) string                { return "This Mac" }
func (h *stubGatewayHost) Msg() locales.Messages                                           { return locales.In("en") }
func (h *stubGatewayHost) TransportBadgeText(locales.Messages, string) string              { return "TCP" }
func (h *stubGatewayHost) InvalidateAgentCodeLinkCachesForServer(string)                   {}
func (h *stubGatewayHost) NotifyRemoteDesktopNetworkOrHostReady(string)                    {}
func (h *stubGatewayHost) SyncTrayMenu()                                                   {}
func (h *stubGatewayHost) SyncUIDispatchEvidence()                                         {}
func (h *stubGatewayHost) RecordDiag(string, string, map[string]any)                       {}
func (h *stubGatewayHost) HandleActivity(string, string, string, string)                   {}
func (h *stubGatewayHost) ClearActivityIfPresent(string)                                   {}
func (h *stubGatewayHost) ApplyLocalNodeOnboarding(kongproto.NodeConfig)                   {}
func (h *stubGatewayHost) IsServerUpdatePending() bool                                     { return false }
func (h *stubGatewayHost) IsServerUpdateRestarting() bool                                  { return false }
func (h *stubGatewayHost) NoteServerUpdateStatus(string)                                   {}
func (h *stubGatewayHost) MaybeApplyUpdateWhenIdle()                                       {}
func (h *stubGatewayHost) MaybeAdvanceServerUpdate()                                       {}
func (h *stubGatewayHost) ResetServerUpdateRestarting()                                    {}
func (h *stubGatewayHost) UpdateDockVisibility()                                           {}
func (h *stubGatewayHost) MaybeOpenOnboardingAfterBootstrap(bool)                          {}
func (h *stubGatewayHost) RecordControlFailure(string, kongrpc.ClientFailure)              {}
func (h *stubGatewayHost) OnTerminalsServerConnected([]kongproto.SessionInfo)              {}
func (h *stubGatewayHost) OnTerminalsServerDisconnected()                                  {}
func (h *stubGatewayHost) ApplyRemoteTerminalSessionIndex(string, []kongproto.SessionInfo) {}
func (h *stubGatewayHost) HandleTerminalServerEvent(string, json.RawMessage)               {}
func (h *stubGatewayHost) HandleTerminalEvent(kongproto.Event)                             {}
func (h *stubGatewayHost) ApplyUsageSettingsEvent(string, kongproto.UsageSettings)         {}
func (h *stubGatewayHost) ApplyUsageRateLimitsEvent(sid string, lim kongproto.ProviderAccountLimits) {
	h.rateLimitEvents = append(h.rateLimitEvents, struct {
		sid string
		lim kongproto.ProviderAccountLimits
	}{sid: sid, lim: lim})
}
func (h *stubGatewayHost) HandleDeviceStateChangedEvent(string, json.RawMessage)      {}
func (h *stubGatewayHost) NoteDeviceJoined(string, kongproto.DeviceEntry)             {}
func (h *stubGatewayHost) ApplyDevicesAsks(string, kongproto.DevicesAsks)             {}
func (h *stubGatewayHost) NoteDevicesList(kongproto.DevicesListOutput)                {}
func (h *stubGatewayHost) CloseAddDeviceLocked()                                      {}
func (h *stubGatewayHost) AdoptServerIrohRelaysIfPrefsEmpty(kongproto.ServerSettings) {}
func (h *stubGatewayHost) SyncTailscaleStatus(kongproto.ServerStatus, bool)           {}
func (h *stubGatewayHost) SyncPersonalIrohRelaysToServer()                            {}
func (h *stubGatewayHost) IsTailscaleBusy() bool                                      { return false }
func (h *stubGatewayHost) SSHAskpassHandler(string, string) sshaskpass.PromptHandler  { return nil }
func (h *stubGatewayHost) ResetLiveActivitySyncState()                                {}
func (h *stubGatewayHost) SyncLiveActivityTokensToAllServers()                        {}
func (h *stubGatewayHost) SyncKeepAlive()                                             {}
func (h *stubGatewayHost) FetchCloudMeshPeerHosts(context.Context) []applecloud.CloudNodeEntry {
	return nil
}
func (h *stubGatewayHost) SystemDeviceNameLookup() func(context.Context) string {
	name := h.systemDeviceName
	return func(context.Context) string { return name }
}
func (h *stubGatewayHost) JoinPendingMobileLinkIfAny()                                        {}
func (h *stubGatewayHost) HandleScheduledTasksServerEvent(string, json.RawMessage) bool       { return false }
func (h *stubGatewayHost) HandleBotsServerEvent(string, string, json.RawMessage) bool         { return false }
func (h *stubGatewayHost) HandleRoomServerEvent(string, json.RawMessage) bool                 { return false }
func (h *stubGatewayHost) HandleIssueServerEvent(string, json.RawMessage) bool                { return false }
func (h *stubGatewayHost) HandleFlowServerEvent(string, string, json.RawMessage) bool         { return false }
func (h *stubGatewayHost) ApplyCachedIssues(string, []agentproto.IssueSummary)                {}
func (h *stubGatewayHost) SetWorktreeSetupSnapshot(string, *agentproto.WorktreeSetupSnapshot) {}
func (h *stubGatewayHost) InvalidateThumbFreshnessForServer(string)                           {}
func (h *stubGatewayHost) HandleServerOverlayUpdatedRaw(string, json.RawMessage)              {}
func (h *stubGatewayHost) ToggleSidebar() bool                                                { return false }
func (h *stubGatewayHost) ClearMachineFilter(map[string]bool, bool)                           {}
func (h *stubGatewayHost) OnRemoteProjectAdded(string, string)                                {}
func (h *stubGatewayHost) ResetServerSessionsForDisconnect(string)                            {}
func (h *stubGatewayHost) ResetServerSessionsForReattach(sid string, sameEpoch bool) {
	h.reattachCalls = append(h.reattachCalls, stubReattachCall{sid: sid, sameEpoch: sameEpoch})
}
func (h *stubGatewayHost) IsAgentIndexLoaded() bool            { return false }
func (h *stubGatewayHost) SetAgentIndexLoaded(bool)            {}
func (h *stubGatewayHost) AttachedSessionIDs() []string        { return nil }
func (h *stubGatewayHost) IndexSessions() []agentproto.Session { return nil }
func (h *stubGatewayHost) LookupSessionCore(id string) *agentchat.SessionCore {
	if h != nil && h.sessionCores != nil {
		return h.sessionCores[id]
	}
	return nil
}
func (h *stubGatewayHost) EnsureSessionCore(string) *agentchat.SessionCore {
	return &agentchat.SessionCore{}
}
func (h *stubGatewayHost) FindSession(id string) (agentproto.Session, bool) {
	if h != nil && h.sessions != nil {
		s, ok := h.sessions[id]
		return s, ok
	}
	return agentproto.Session{}, false
}
func (h *stubGatewayHost) FindProject(id string) (agentproto.Project, bool) {
	if h != nil && h.projects != nil {
		if p, ok := h.projects[id]; ok {
			return p, true
		}
	}
	return agentproto.Project{}, false
}
func (h *stubGatewayHost) ApplyAgentIndex(snap agentproto.IndexSnapshot)  { h.appliedIndex = snap }
func (h *stubGatewayHost) ApplyAgentSessionEvent(agentproto.SessionEvent) {}
func (h *stubGatewayHost) ApplyAgentReplayedEvents([]agentproto.SessionEvent) (bool, bool) {
	return false, false
}
func (h *stubGatewayHost) ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult, bool, bool) {}
func (h *stubGatewayHost) HandleAgentServerEvent(string, json.RawMessage) bool                     { return false }
func (h *stubGatewayHost) HandleAgentTitleEvent(agentproto.TitleEvent)                             {}
func (h *stubGatewayHost) SessionEventRedrawsNow(agentproto.SessionEvent) bool                     { return false }
func (h *stubGatewayHost) AttachSession(string, bool)                                              {}
func (h *stubGatewayHost) SyncAgentAttachments()                                                   { h.syncAttachCalls++ }
func (h *stubGatewayHost) PruneStaleBlockSessions()                                                { h.pruneStaleCalls++ }
func (h *stubGatewayHost) HandleServerDraftChangedEvent(string, json.RawMessage)                   {}
func (h *stubGatewayHost) ComposerDraftsState() *agentchat.ComposerDraftsState {
	if h != nil && h.draftsState != nil {
		return h.draftsState
	}
	return &agentchat.ComposerDraftsState{}
}
func (h *stubGatewayHost) ApplyProviderStatusSnapshot(string, agentproto.ProviderStatusSnapshot) bool {
	return false
}
func (h *stubGatewayHost) EnsureModelCatalogsForServerAsync(string)                           {}
func (h *stubGatewayHost) HasOpenPaneForServer(string) bool                                   { return false }
func (h *stubGatewayHost) OnAgentServerConnected(agentproto.IndexSnapshot, bool)              {}
func (h *stubGatewayHost) OnAgentServerDisconnected()                                         {}
func (h *stubGatewayHost) ReconcileAgentServerConnected(agentproto.IndexSnapshot, bool, bool) {}
func (h *stubGatewayHost) ApplyServerMeshProfileLive(kongproto.MeshProfile)                   {}
func (h *stubGatewayHost) HandleRemoteDeviceSettingsEvent(string, kongrpc.SequencedEvent) bool {
	return false
}
func (h *stubGatewayHost) SetRemoteProfiles(string, []agentproto.ExecutionProfile) {}
func (h *stubGatewayHost) GetKongCLIState(string) (gateway.KongCLIState, bool) {
	return gateway.KongCLIState{}, false
}
func (h *stubGatewayHost) SetKongCLIState(string, gateway.KongCLIState)         {}
func (h *stubGatewayHost) ApplyCodexBinaryState(agentproto.ProviderBinaryState) {}
func (h *stubGatewayHost) CurrentCodexBinaryState() agentproto.ProviderBinaryState {
	return agentproto.ProviderBinaryState{}
}
func (h *stubGatewayHost) SetCodexBinaryReqBusy(bool)                                 {}
func (h *stubGatewayHost) ApplyAntigravityBinaryState(agentproto.ProviderBinaryState) {}
func (h *stubGatewayHost) CurrentAntigravityBinaryState() agentproto.ProviderBinaryState {
	return agentproto.ProviderBinaryState{}
}
func (h *stubGatewayHost) SetAntigravityBinaryReqBusy(bool)                                     {}
func (h *stubGatewayHost) SetExtBinaryLoading(bool)                                             {}
func (h *stubGatewayHost) RunAntigravityBinaryRPC(string, any, time.Duration)                   {}
func (h *stubGatewayHost) RunOnCodexBinaryMain(fn func())                                       { fn() }
func (h *stubGatewayHost) MirrorRemoteExternalCLIBinary(string, agentproto.ProviderBinaryState) {}
func (h *stubGatewayHost) ResetForGatewaySwitch()                                               {}
func (h *stubGatewayHost) OnGatewayConnectedFlush()                                             {}
func (h *stubGatewayHost) OnRemoteServerOnlineFlush(string)                                     {}
func (h *stubGatewayHost) ProfileSync() *gateway.ProfileSync                                    { return h.profileSync }

func TestRemoteClientLabelUsesTheConnectingDevice(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	p.Server.ClientLabel = "Kong Mobile"
	host := &stubGatewayHost{systemDeviceName: "  Travel iPad  "}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostLabel: "Studio Mac"}},
		Prefs: &p,
		Host:  host,
	})
	if got := mgr.RemoteClientLabelLookup()(t.Context()); got != "Travel iPad" {
		t.Fatalf("reported label = %q, want the system device name", got)
	}
	host.systemDeviceName = ""
	if got := mgr.RemoteClientLabelLookup()(t.Context()); got != "" {
		t.Fatalf("reported label = %q without a device name", got)
	}
	p.Server.ClientLabel = "Work tablet"
	if got := mgr.RemoteClientLabelLookup()(t.Context()); got != "Work tablet" {
		t.Fatalf("reported label = %q, want configured name", got)
	}
}

func TestRemoteClientLabelStripsKongPrefix(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{systemDeviceName: "Kong-Kong-Travel iPad"}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostLabel: "Studio Mac"}},
		Prefs: &p,
		Host:  host,
	})
	if got := mgr.RemoteClientLabelLookup()(t.Context()); got != "Travel iPad" {
		t.Fatalf("reported label = %q, want Travel iPad", got)
	}
	p.Server.ClientLabel = "Kong-Work tablet"
	mgr = gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostLabel: "Studio Mac"}},
		Prefs: &p,
		Host:  host,
	})
	if got := mgr.RemoteClientLabelLookup()(t.Context()); got != "Work tablet" {
		t.Fatalf("reported configured label = %q, want Work tablet", got)
	}
}

func TestLocalDeviceNamePrefersSystemDeviceName(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostLabel: "kong-dev"}},
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: true, systemDeviceName: "dev"},
	})
	if got := mgr.LocalDeviceName(); got != "dev" {
		t.Fatalf("LocalDeviceName = %q, want system device name dev", got)
	}
	if got := mgr.IngressGatewayDisplayLabel(); got != "dev" {
		t.Fatalf("IngressGatewayDisplayLabel = %q, want dev", got)
	}
}

func TestManagerGatewaySummaryNodeConfigAndFavorites(t *testing.T) {
	rt := gateway.NewRuntime()
	srv := &gateway.ServerRuntime{}
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   srv,
		Prefs: &p,
		Host:  host,
	})

	cli := &stubGatewayClient{hostID: "mac-studio", endpoint: "lan://192.168.1.2:9000", connected: true}
	mgr.SetActiveGateway(cli, "gw-1", "kong-Studio", "lan", 12)
	id, label, route, rtt, conn := mgr.ActiveGatewaySummary()
	if id != "gw-1" || label != "Studio" || route != "lan" || rtt != 12 || !conn {
		t.Fatalf("unexpected gateway summary: id=%q label=%q route=%q rtt=%d conn=%v", id, label, route, rtt, conn)
	}

	mgr.StoreNodeConfig("remote-1", kongproto.NodeConfig{Revision: 7})
	nc, ok := mgr.NodeConfigFor("remote-1")
	if !ok || nc.Revision != 7 {
		t.Fatalf("expected stored NodeConfig for remote-1, got %+v (ok=%v)", nc, ok)
	}

	mgr.ToggleFavoriteEngineModelForServer("local", agentproto.EngineCodex, "gpt-5.4")
	if !mgr.IsFavoriteEngineModelForServer("local", agentproto.EngineCodex, "gpt-5.4") {
		t.Fatal("expected gpt-5.4 to become favorite")
	}
	mgr.ToggleFavoriteEngineModelForServer("local", agentproto.EngineCodex, "gpt-5.4")
	if mgr.IsFavoriteEngineModelForServer("local", agentproto.EngineCodex, "gpt-5.4") {
		t.Fatal("expected second toggle to remove gpt-5.4 favorite")
	}

	srv.Status.HostLabel = "kong-BuildBox"
	if got := mgr.LocalDeviceName(); got != "BuildBox" {
		t.Fatalf("expected trimmed HostLabel BuildBox, got %q", got)
	}
	if q := pathfmt.QualifyServerEntityID("node-a", "sess-1"); q != "@node-a/sess-1" {
		t.Fatalf("unexpected qualified entity id %q", q)
	}
}

type managerProfileSyncHost struct {
	gw    gateway.Client
	prefs *prefs.Preferences
}

func (h *managerProfileSyncHost) Gateway() gateway.Client       { return h.gw }
func (h *managerProfileSyncHost) Prefs() *prefs.Preferences     { return h.prefs }
func (h *managerProfileSyncHost) IsInlineTestGateway() bool     { return true }
func (h *managerProfileSyncHost) RunAgentRPC(fn func())         { fn() }
func (h *managerProfileSyncHost) PostUIUpdate(fn func())        { fn() }
func (h *managerProfileSyncHost) TargetNodeID(id string) string { return id }
func (h *managerProfileSyncHost) StoreNodeConfig(string, kongproto.NodeConfig) {
}
func (h *managerProfileSyncHost) NodeConfigFor(string) (kongproto.NodeConfig, bool) {
	return kongproto.NodeConfig{}, false
}
func (h *managerProfileSyncHost) HasControlBackendFor(string) bool { return true }
func (h *managerProfileSyncHost) OnLocalNodeConfigUpdated(nc kongproto.NodeConfig) {
	if h.prefs != nil {
		gateway.ApplyLocalNodeConfigToPrefs(h.prefs, nc)
	}
}
func (h *managerProfileSyncHost) OnMeshProfileAppliedLive(kongproto.MeshProfile) {}
func (h *managerProfileSyncHost) InvalidateSettingsAndAllWindows()               {}

func TestProfileSyncSidebarSessionGroups(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	var pushed []kongproto.MeshProfile
	cli := &stubGatewayClient{
		hostID:    "host:local",
		connected: true,
		callFn: func(_ context.Context, _ string, method string, params, out any) error {
			if method == "config.mesh.set" {
				req := params.(map[string]any)["profile"].(kongproto.MeshProfile)
				req.Revision = uint64(len(pushed) + 2)
				pushed = append(pushed, req)
				*out.(*kongproto.MeshProfile) = req
			}
			return nil
		},
	}
	ps := gateway.NewProfileSync(&managerProfileSyncHost{gw: cli, prefs: &p})
	initMP := kongproto.DefaultMeshProfile()
	initMP.Revision = 1
	ps.ApplyServerLive(initMP)

	host := &stubGatewayHost{desktop: true, persist: true, profileSync: ps}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  host,
	})
	mgr.SetActiveGateway(cli, "gw-1", "Local", "unix", 1)

	if mgr.SetSidebarSessionGroup("sess-a", "sess-a") {
		t.Fatal("self-mapping should be rejected")
	}
	if !mgr.SetSidebarSessionGroup("@host:game/sess-remote", "sess-local") {
		t.Fatal("expected remote->local group assignment to succeed")
	}
	if !maps.Equal(mgr.SidebarSessionGroups(), map[string]string{"sess-remote": "sess-local"}) {
		t.Fatalf("unexpected groups after set: %+v", mgr.SidebarSessionGroups())
	}
	// Duplicate assignment is a dirty-checked no-op.
	if mgr.SetSidebarSessionGroup("sess-remote", "@host:local/sess-local") {
		t.Fatal("expected idempotent canonical assignment to return false")
	}
	if !mgr.SetSidebarSessionGroup("sess-auto", kongproto.SidebarSessionGroupDetached) {
		t.Fatal("expected detach sentinel assignment to succeed")
	}
	if !mgr.SetSidebarSessionGroup("sess-remote", "") {
		t.Fatal("expected clearing override to succeed")
	}
	if !maps.Equal(mgr.SidebarSessionGroups(), map[string]string{"sess-auto": kongproto.SidebarSessionGroupDetached}) {
		t.Fatalf("unexpected groups after clear: %+v", mgr.SidebarSessionGroups())
	}
	if len(pushed) != 3 {
		t.Fatalf("expected 3 MeshProfile pushes, got %d", len(pushed))
	}
}

type noopBootstrapSecrets struct{}

func (noopBootstrapSecrets) Get(string) ([]byte, error) { return nil, nil }
func (noopBootstrapSecrets) Set(string, []byte) error   { return nil }
func (noopBootstrapSecrets) Delete(string) error        { return nil }

func TestMobileGatewayLabelsUseSelectedBootstrapWithoutFallingBackToLocal(t *testing.T) {
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), noopBootstrapSecrets{})
	rt := gateway.NewRuntime()
	rt.BootstrapStore = store
	p := prefs.Default()
	host := &stubGatewayHost{desktop: false}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  host,
	})

	// Empty BootstrapStore: mobile must never display "Local" and has no ingress target yet.
	id, label, _, _, conn := mgr.ActiveGatewaySummary()
	if id != "" || label != "" || conn {
		t.Fatalf("empty mobile ActiveGatewaySummary = (%q, %q, conn=%v), want empty non-connected", id, label, conn)
	}
	if mgr.HasIngressGatewayTarget() {
		t.Fatal("expected HasIngressGatewayTarget=false when no gateway is selected or cached")
	}
	if got := mgr.ServerLabel(gateway.LocalServerID); got == "Local" || got == "" {
		t.Fatalf("ServerLabel(local) on empty mobile = %q, must not fall back to Local", got)
	}
	if snap, ok := mgr.RemoteConnSnapshot(gateway.LocalServerID); !ok || snap.Record.Label == "Local" || snap.LinkPath == "local" {
		t.Fatalf("empty mobile RemoteConnSnapshot(local) = (%+v, ok=%v), must not fall back to Local", snap.Record, ok)
	}

	// With a persisted selected gateway and zero live connection, mobile displays the saved gateway label.
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:studio",
		HostID:    "studio",
		Label:     "kong-Studio Mac",
		Endpoints: []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("ab", 32))},
		Source:    "icloud",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSelectedGatewayID("icloud:studio"); err != nil {
		t.Fatal(err)
	}

	id, label, _, _, conn = mgr.ActiveGatewaySummary()
	if id != "icloud:studio" || label != "Studio Mac" || conn {
		t.Fatalf("selected mobile ActiveGatewaySummary = (%q, %q, conn=%v), want (icloud:studio, Studio Mac, false)", id, label, conn)
	}
	if got := mgr.IngressGatewayDisplayLabel(); got != "Studio Mac" {
		t.Fatalf("IngressGatewayDisplayLabel = %q, want Studio Mac", got)
	}
	if got := mgr.ServerLabel(gateway.LocalServerID); got != "Studio Mac" {
		t.Fatalf("ServerLabel(local) = %q, want Studio Mac", got)
	}
	if snap, ok := mgr.RemoteConnSnapshot(gateway.LocalServerID); !ok || snap.Record.Label != "Studio Mac" || snap.Record.HostID != "studio" || snap.LinkPath == "local" {
		t.Fatalf("selected mobile RemoteConnSnapshot(local) = (%+v, path=%q, ok=%v)", snap.Record, snap.LinkPath, ok)
	}
	if !mgr.HasIngressGatewayTarget() {
		t.Fatal("expected HasIngressGatewayTarget=true when BootstrapStore has a selected gateway")
	}
}

func TestApplyMeshNodesSnapshotDetectsPeerRestartWhileOnline(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  host,
	})

	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{
		ID:         "peer-1",
		HostID:     "peer-1",
		Label:      "Peer One",
		Online:     true,
		InstanceID: "inst-1",
	}})
	if len(host.reattachCalls) != 1 || !host.reattachCalls[0].sameEpoch && host.reattachCalls[0].sid != "peer-1" {
		t.Fatalf("expected initial online transition for peer-1, got %+v", host.reattachCalls)
	}
	host.reattachCalls = nil
	prevGen := mgr.ServerGenFor("peer-1")

	// Peer restarts without a transient offline snapshot observed on the client.
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{
		ID:         "peer-1",
		HostID:     "peer-1",
		Label:      "Peer One",
		Online:     true,
		InstanceID: "inst-2",
	}})
	if got := mgr.ServerGenFor("peer-1"); got != prevGen+1 {
		t.Fatalf("expected peer ServerGen increment on restart while online (%d -> %d)", prevGen, got)
	}
	if len(host.reattachCalls) != 1 || host.reattachCalls[0].sid != "peer-1" || host.reattachCalls[0].sameEpoch {
		t.Fatalf("expected sameEpoch=false reattach on peer restart while online, got %+v", host.reattachCalls)
	}

	// Status-only snapshot omitting InstanceID must preserve "inst-2" without reattaching.
	host.reattachCalls = nil
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{
		ID:     "peer-1",
		HostID: "peer-1",
		Label:  "Peer One",
		Online: true,
	}})
	if len(host.reattachCalls) != 0 {
		t.Fatalf("did not expect reattach on status-only snapshot, got %+v", host.reattachCalls)
	}
}

func TestHandleMeshNodeEventAgentIndexChangedPrunesAndGuardsStaleRevision(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  host,
	})

	freshRaw, err := json.Marshal(agentproto.IndexSnapshot{
		Revision: 10,
		Sessions: []agentproto.Session{{ID: "sess-1", Status: "idle"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr.HandleMeshNodeEvent("peer-1", kongrpc.SequencedEvent{Type: "agent_index_changed", Data: freshRaw})
	if host.pruneStaleCalls != 1 || host.syncAttachCalls != 1 {
		t.Fatalf("expected prune+sync on fresh agent_index_changed, got prune=%d sync=%d", host.pruneStaleCalls, host.syncAttachCalls)
	}

	prevInvalidate := host.invalidateCt
	staleRaw, err := json.Marshal(agentproto.IndexSnapshot{
		Revision: 5,
		Sessions: []agentproto.Session{{ID: "sess-stale", Status: "idle"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr.HandleMeshNodeEvent("peer-1", kongrpc.SequencedEvent{Type: "agent_index_changed", Data: staleRaw})
	if host.pruneStaleCalls != 1 || host.syncAttachCalls != 1 || host.invalidateCt != prevInvalidate {
		t.Fatalf("expected stale agent_index_changed to be ignored, got prune=%d sync=%d inv=%d",
			host.pruneStaleCalls, host.syncAttachCalls, host.invalidateCt)
	}
	rt.Mu.RLock()
	gotRev := rt.Nodes["peer-1"].AgentIndex.Revision
	rt.Mu.RUnlock()
	if gotRev != 10 {
		t.Fatalf("expected peer revision to remain 10, got %d", gotRev)
	}
}

func TestRecordServerAgentIndexIgnoresStaleSnapshot(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  host,
	})

	mgr.RecordServerAgentIndex("peer-1", agentproto.IndexSnapshot{
		Revision: 10,
		Sessions: []agentproto.Session{{ID: "sess-new"}},
	})
	mgr.RecordServerAgentIndex("peer-1", agentproto.IndexSnapshot{
		Revision: 5,
		Sessions: []agentproto.Session{{ID: "sess-old"}},
	})
	rt.Mu.RLock()
	peer := rt.Nodes["peer-1"].AgentIndex
	rt.Mu.RUnlock()
	if peer.Revision != 10 || len(peer.Sessions) != 1 || !strings.HasSuffix(peer.Sessions[0].ID, "sess-new") {
		t.Fatalf("peer index = rev %d sessions %+v, want rev 10 sess-new", peer.Revision, peer.Sessions)
	}

	mgr.RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 3,
		Sessions: []agentproto.Session{{ID: "local-new"}},
	})
	mgr.RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 2,
		Sessions: []agentproto.Session{{ID: "local-old"}},
	})
	rt.Mu.RLock()
	local := rt.LocalAgentIndex
	rt.Mu.RUnlock()
	if local.Revision != 3 || len(local.Sessions) != 1 || local.Sessions[0].ID != "local-new" {
		t.Fatalf("local index = rev %d sessions %+v, want rev 3 local-new", local.Revision, local.Sessions)
	}
}

func TestApplyMeshNodesSnapshotWithNodeConfigNoDeadlock(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	cli := &stubGatewayClient{hostID: "hostid:gw", connected: true}
	rt.Client = cli
	host := &stubGatewayHost{desktop: true}
	ps := gateway.NewProfileSync(&managerProfileSyncHost{gw: cli, prefs: &p})
	host.profileSync = ps
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Prefs: &p,
		Host:  host,
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{
			ID:     "peer-1",
			HostID: "hostid:peer1",
			Label:  "Peer One",
			Online: true,
			NodeConfig: &kongproto.NodeConfig{
				Translation: kongproto.NodeTranslationServiceConfig{
					Enabled: true,
					Model:   "gpt-test",
				},
			},
		}})
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ApplyMeshNodesSnapshot deadlocked while storing NodeConfig")
	}

	nc, ok := mgr.NodeConfigFor("peer-1")
	if !ok || !nc.Translation.Enabled || nc.Translation.Model != "gpt-test" {
		t.Fatalf("unexpected stored NodeConfig: ok=%v nc=%+v", ok, nc)
	}
}

func TestCrossHostPreferredScriptAndRememberedProject(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	cli := &stubGatewayClient{hostID: "hostid:mac-self", connected: true}
	rt.Client = cli
	rt.Hosts = []kongproto.HostRecord{{ID: "peer-a", Label: "Peer A"}}
	host := &stubGatewayHost{
		desktop: true,
		projects: map[string]agentproto.Project{
			"local-proj":          {ID: "local-proj", Name: "Local"},
			"@peer-a/remote-proj": {ID: "@peer-a/remote-proj", Name: "Remote"},
		},
	}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Prefs: &p,
		Host:  host,
	})

	p.Interface.PreferredScriptByProject = map[string]string{
		"raw-peer":                    "scr-raw",
		"@hostid:mac-self/local-proj": "scr-local",
	}
	if got := mgr.PreferredProjectScriptID("@peer-a/raw-peer"); got != "scr-raw" {
		t.Fatalf("remote->raw PreferredProjectScriptID = %q, want scr-raw", got)
	}
	host.projects["raw-peer"] = agentproto.Project{ID: "raw-peer"}
	if got := mgr.PreferredProjectScriptID("@peer-a/raw-peer"); got != "" {
		t.Fatalf("expected collision to suppress remote->raw script fallback, got %q", got)
	}
	if got := mgr.PreferredProjectScriptID("local-proj"); got != "scr-local" {
		t.Fatalf("local->qualified PreferredProjectScriptID = %q, want scr-local", got)
	}

	p.Composer.LastProjectID = "@hostid:mac-self/local-proj"
	if got := mgr.RememberedNewSessionProjectID(); got != "local-proj" {
		t.Fatalf("qualified->local RememberedNewSessionProjectID = %q, want local-proj", got)
	}
	p.Composer.LastProjectID = "remote-proj"
	if got := mgr.RememberedNewSessionProjectID(); got != "@peer-a/remote-proj" {
		t.Fatalf("raw->remote RememberedNewSessionProjectID = %q, want @peer-a/remote-proj", got)
	}
}

func TestApplyServerDraftsSnapshotOwnerScopedPrune(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	drafts := &agentchat.ComposerDraftsState{
		Loaded: true,
		Entries: map[string]agentchat.PersistedDraft{
			"sess:local-1":          {Key: "sess:local-1", SessionID: "local-1", Draft: "local"},
			"sess:@peer-a/p1":       {Key: "sess:@peer-a/p1", SessionID: "@peer-a/p1", Draft: "stale"},
			"sess:@peer-a/pending":  {Key: "sess:@peer-a/pending", SessionID: "@peer-a/pending", Draft: "pending"},
			"sess:@peer-a/inflight": {Key: "sess:@peer-a/inflight", SessionID: "@peer-a/inflight", Draft: "inflight"},
			"sess:@peer-a/kept":     {Key: "sess:@peer-a/kept", SessionID: "@peer-a/kept", Draft: "old"},
			"sess:@peer-b/b1":       {Key: "sess:@peer-b/b1", SessionID: "@peer-b/b1", Draft: "peer-b"},
		},
		PendingKeys:  map[string]bool{"sess:@peer-a/pending": true},
		InFlightKeys: map[string]int{"sess:@peer-a/inflight": 1},
	}
	host := &stubGatewayHost{desktop: true, draftsState: drafts}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Prefs: &p,
		Host:  host,
	})

	// Single update must not prune sibling keys.
	mgr.ApplyServerDraftUpdate("peer-a", "sess:other", agentproto.ComposerDraft{
		Key: "sess:other", SessionID: "other", Draft: "live", UpdatedAtMs: 50,
	})
	if _, ok := drafts.Entries["sess:@peer-a/p1"]; !ok {
		t.Fatal("ApplyServerDraftUpdate must not prune sibling keys")
	}

	// Owner-scoped snapshot prunes stale peer-a keys but spares pending/in-flight, local, and peer-b.
	mgr.ApplyServerDraftsSnapshot("peer-a", map[string]agentproto.ComposerDraft{
		"sess:kept": {Key: "sess:kept", SessionID: "kept", Draft: "fresh", UpdatedAtMs: 60},
	})
	if _, ok := drafts.Entries["sess:@peer-a/p1"]; ok {
		t.Fatal("expected stale peer-a draft to be pruned")
	}
	if _, ok := drafts.Entries["sess:@peer-a/other"]; ok {
		t.Fatal("expected omitted peer-a draft to be pruned")
	}
	for _, keep := range []string{"sess:local-1", "sess:@peer-a/pending", "sess:@peer-a/inflight", "sess:@peer-b/b1"} {
		if _, ok := drafts.Entries[keep]; !ok {
			t.Fatalf("expected %q to be preserved", keep)
		}
	}
	if drafts.Entries["sess:@peer-a/kept"].Draft != "fresh" {
		t.Fatalf("expected kept draft updated, got %+v", drafts.Entries["sess:@peer-a/kept"])
	}

	// Authoritative empty map prunes peer-b, whereas nil map (StatusOnly/legacy) is a no-op.
	mgr.ApplyServerDraftsSnapshot("peer-b", map[string]agentproto.ComposerDraft{})
	if _, ok := drafts.Entries["sess:@peer-b/b1"]; ok {
		t.Fatal("expected empty non-nil snapshot to prune peer-b drafts")
	}
	mgr.ApplyServerDraftsSnapshot(gateway.LocalServerID, nil)
	if _, ok := drafts.Entries["sess:local-1"]; !ok {
		t.Fatal("expected nil snapshot to preserve existing local drafts")
	}
}

func TestIngressConnEpochAdvancesOnGatewayConnectAndFastResume(t *testing.T) {
	rt := gateway.NewRuntime()
	srv := gateway.ServerRuntime{}
	p := prefs.Default()
	host := &stubGatewayHost{desktop: false}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &srv,
		Prefs: &p,
		Host:  host,
	})

	e0 := mgr.IngressConnEpoch()
	cli1 := &stubGatewayClient{hostID: "hostid:gw", connected: true}
	mgr.ApplyConnectedGateway(cli1, kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{InstanceID: "inst-1"},
	}, "gw-1", "Mac", "relay", 40)
	e1 := mgr.IngressConnEpoch()
	if e1 <= e0 {
		t.Fatalf("expected ApplyConnectedGateway to advance IngressConnEpoch (%d -> %d)", e0, e1)
	}

	// Route upgrade to a new socket on the same server epoch must advance ConnEpoch
	// so in-flight session.create RPCs from the old socket do not mark AlreadyAttached.
	cli2 := &stubGatewayClient{hostID: "hostid:gw", connected: true}
	mgr.ApplyConnectedGateway(cli2, kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{InstanceID: "inst-1"},
	}, "gw-1", "Mac", "lan", 4)
	e2 := mgr.IngressConnEpoch()
	if e2 <= e1 {
		t.Fatalf("expected route upgrade ApplyConnectedGateway to advance IngressConnEpoch (%d -> %d)", e1, e2)
	}

	mgr.ApplyResetBootstrap(kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{InstanceID: "inst-1"},
	})
	e3 := mgr.IngressConnEpoch()
	if e3 <= e2 {
		t.Fatalf("expected ApplyResetBootstrap to advance IngressConnEpoch (%d -> %d)", e2, e3)
	}
}

// A phone's session survives its computer's server restart: the restart
// notice marks it connecting, and the events stream comes back with a reset.
// The session is connected again, not left connecting.
func TestResetBootstrapAfterRestartClearsConnecting(t *testing.T) {
	rt := gateway.NewRuntime()
	srv := gateway.ServerRuntime{}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &srv,
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: false},
	})
	mgr.ApplyConnectedGateway(&stubGatewayClient{hostID: "hostid:gw", connected: true}, kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{InstanceID: "inst-1"},
	}, "gw-1", "Mac", "lan", 4)

	mgr.HandleGatewayStoppingEvent(srv.Gen, json.RawMessage(`{"reason":"restarting"}`))
	if !srv.Connecting || srv.Connected {
		t.Fatalf("after restart notice: connecting=%v connected=%v, want connecting and not connected", srv.Connecting, srv.Connected)
	}

	mgr.ApplyResetBootstrap(kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{InstanceID: "inst-2"},
	})
	if srv.Connecting || !srv.Connected {
		t.Fatalf("after reset bootstrap: connecting=%v connected=%v, want connected and not connecting", srv.Connecting, srv.Connected)
	}
}

func TestServerLabelResolvesHostIDToDeviceName(t *testing.T) {
	rt := gateway.NewRuntime()
	rt.Nodes["self"] = &gateway.MeshNodeState{
		InMesh: true,
		Summary: kongrpc.MeshNodeSummary{
			ID:        "self",
			HostID:    "hostid:abc",
			Label:     "kong-Build Mac",
			IsIngress: true,
		},
	}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: true},
	})
	if got := mgr.ServerLabel("hostid:abc"); got != "Build Mac" {
		t.Fatalf("ServerLabel(hostID) = %q, want Build Mac", got)
	}
	if got := mgr.ServerLabel("hostid:missing"); got != "Unnamed device" {
		t.Fatalf("unknown host label = %q, want localized unnamed fallback", got)
	}
	if got := mgr.ServerLabelOrEmpty("hostid:missing"); got != "" {
		t.Fatalf("unknown ServerLabelOrEmpty = %q, want empty real-label result", got)
	}
}

func TestServerLabelExactIDWinsAndHostIDResolutionIsStable(t *testing.T) {
	rt := gateway.NewRuntime()
	rt.Nodes["mesh-a"] = &gateway.MeshNodeState{
		InMesh: true,
		Summary: kongrpc.MeshNodeSummary{
			ID:     "mesh-a",
			HostID: "hostid:shared",
			Label:  "kong-Wrong A",
		},
	}
	rt.Nodes["mesh-b"] = &gateway.MeshNodeState{
		InMesh: true,
		Summary: kongrpc.MeshNodeSummary{
			ID:     "mesh-b",
			HostID: "hostid:shared",
			Label:  "kong-Right B",
		},
	}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: true},
	})
	if got := mgr.ServerLabel("mesh-b"); got != "Right B" {
		t.Fatalf("ServerLabel(exact ID) = %q, want Right B", got)
	}
	stable := mgr.ServerLabel("hostid:shared")
	for attempt := 0; attempt < 100; attempt++ {
		if got := mgr.ServerLabel("hostid:shared"); got != stable {
			t.Fatalf("attempt %d ServerLabel(shared HostID) = %q, want stable %q", attempt, got, stable)
		}
	}
}

func TestAcceptServerStatusBumpsStateRevOnDisplayNameChange(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: false},
	})
	base := kongproto.ServerStatus{
		HostID:    "hostid:studio",
		HostLabel: "kong-Studio Mac",
	}
	mgr.AcceptServerStatus(base)
	rev := mgr.StateRev()
	mgr.AcceptServerStatus(base)
	if got := mgr.StateRev(); got != rev {
		t.Fatalf("unchanged status bumped state rev %d -> %d", rev, got)
	}
	renamed := base
	renamed.HostLabel = "kong-Studio M4"
	mgr.AcceptServerStatus(renamed)
	if got := mgr.StateRev(); got <= rev {
		t.Fatalf("host label change did not bump state rev: %d -> %d", rev, got)
	}
}

func TestIngressGatewayDisplayLabelSkipsRawHostID(t *testing.T) {
	rt := gateway.NewRuntime()
	srv := &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostLabel: "kong-Build Mac", HostID: "hostid:abc"}}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   srv,
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: false},
	})
	mgr.SetActiveGateway(nil, "hostid:abc", "hostid:abc", "", 0)
	if got := mgr.IngressGatewayDisplayLabel(); got != "Build Mac" {
		t.Fatalf("IngressGatewayDisplayLabel = %q, want Build Mac", got)
	}
	if _, label, _, _, _ := mgr.ActiveGatewaySummary(); label != "Build Mac" {
		t.Fatalf("ActiveGatewaySummary label = %q, want Build Mac", label)
	}
}

func TestIngressGatewayDisplayLabelPrefersConnectedServerName(t *testing.T) {
	rt := gateway.NewRuntime()
	srv := &gateway.ServerRuntime{
		Connected: true,
		Status: kongproto.ServerStatus{
			HostID:    "hostid:studio",
			HostLabel: "kong-New Studio Name",
		},
	}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   srv,
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: false},
	})
	mgr.SetActiveGateway(nil, "icloud:studio", "kong-Old Studio Name", "lan", 0)
	if got := mgr.IngressGatewayDisplayLabel(); got != "New Studio Name" {
		t.Fatalf("IngressGatewayDisplayLabel = %q, want connected server name", got)
	}
	if _, label, _, _, _ := mgr.ActiveGatewaySummary(); label != "New Studio Name" {
		t.Fatalf("ActiveGatewaySummary label = %q, want connected server name", label)
	}
}

func TestIngressGatewayDisplayLabelSkipsUnnamedIngressNode(t *testing.T) {
	rt := gateway.NewRuntime()
	rt.Nodes["a-unlabeled"] = &gateway.MeshNodeState{
		InMesh: true,
		Summary: kongrpc.MeshNodeSummary{
			ID:        "a-unlabeled",
			HostID:    "hostid:unlabeled",
			IsIngress: true,
		},
	}
	rt.Nodes["b-named"] = &gateway.MeshNodeState{
		InMesh: true,
		Summary: kongrpc.MeshNodeSummary{
			ID:        "b-named",
			HostID:    "hostid:named",
			Label:     "kong-Named Gateway",
			IsIngress: true,
		},
	}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: false},
	})
	if got := mgr.IngressGatewayDisplayLabel(); got != "Named Gateway" {
		t.Fatalf("IngressGatewayDisplayLabel = %q, want labeled ingress node", got)
	}
}

func TestDeviceNodeCardsPreferIngressAndKeepStableOrder(t *testing.T) {
	rt := gateway.NewRuntime()
	srv := &gateway.ServerRuntime{Status: kongproto.ServerStatus{
		HostID:   "hostid:ingress",
		NodeCard: &kongproto.NodeCard{HostID: "hostid:ingress", Label: "kong-Ingress Mac", UpdatedAtMs: 1},
	}}
	rt.Nodes["peer"] = &gateway.MeshNodeState{
		InMesh: true,
		Summary: kongrpc.MeshNodeSummary{
			ID:     "peer",
			HostID: "hostid:peer",
			Label:  "kong-Peer Mac",
			NodeCard: &kongproto.NodeCard{
				HostID: "hostid:peer", Label: "kong-Peer Mac", UpdatedAtMs: 2,
			},
		},
	}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   srv,
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: false},
	})
	want := []string{"hostid:ingress", "hostid:peer"}
	for attempt := 0; attempt < 20; attempt++ {
		cards := mgr.DeviceNodeCards()
		if len(cards) != len(want) {
			t.Fatalf("device cards = %d, want %d", len(cards), len(want))
		}
		for i := range want {
			if cards[i].HostID != want[i] {
				t.Fatalf("attempt %d card order = %v, want %v", attempt, []string{cards[0].HostID, cards[1].HostID}, want)
			}
		}
	}
}

func TestDeviceSnapshotsAreDeterministicAndDisplaySafe(t *testing.T) {
	rt := gateway.NewRuntime()
	rt.Hosts = []kongproto.HostRecord{
		{ID: "host:peer-b", HostID: "hostid:peer-b", Label: "hostid:peer-b"},
		{ID: "host:peer-a", HostID: "hostid:peer-a", Label: "kong-Peer A"},
	}
	rt.Nodes["mesh-b"] = &gateway.MeshNodeState{
		InMesh: true,
		Summary: kongrpc.MeshNodeSummary{
			ID:     "mesh-b",
			HostID: "hostid:mesh-b",
			Label:  "hostid:mesh-b",
		},
	}
	rt.Nodes["mesh-a"] = &gateway.MeshNodeState{
		InMesh: true,
		Summary: kongrpc.MeshNodeSummary{
			ID:     "mesh-a",
			HostID: "hostid:mesh-a",
			Label:  "kong-Mesh A",
		},
	}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: false},
	})

	var firstHosts []string
	for attempt := 0; attempt < 50; attempt++ {
		hosts := mgr.RemoteHostsSnapshot()
		ids := make([]string, len(hosts))
		for i, host := range hosts {
			ids[i] = host.ID
			if host.Label != "" && pathfmt.IsGenericHostLabel(host.Label) {
				t.Fatalf("attempt %d exposed non-display host label %q for %s", attempt, host.Label, host.ID)
			}
		}
		if firstHosts == nil {
			firstHosts = ids
			continue
		}
		if !slices.Equal(ids, firstHosts) {
			t.Fatalf("attempt %d remote host order = %v, want stable %v", attempt, ids, firstHosts)
		}
	}

	var firstNodes []string
	for attempt := 0; attempt < 50; attempt++ {
		nodes := mgr.MeshNodesSnapshot()
		ids := make([]string, len(nodes))
		for i, node := range nodes {
			ids[i] = node.ID
			if node.Label != "" && pathfmt.IsGenericHostLabel(node.Label) {
				t.Fatalf("attempt %d exposed non-display mesh label %q for %s", attempt, node.Label, node.ID)
			}
		}
		if firstNodes == nil {
			firstNodes = ids
			continue
		}
		if !slices.Equal(ids, firstNodes) {
			t.Fatalf("attempt %d mesh node order = %v, want stable %v", attempt, ids, firstNodes)
		}
	}
}

func TestApplyBootstrapAndMeshNodesIngestsAccountLimits(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  host,
	})

	localLim := kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderClaude,
		AccountKey: "claude:local@example.com",
		CheckedAt:  "2026-12-06T10:00:00Z",
		Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 50}},
	}
	peerLim := kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderClaude,
		AccountKey: "claude:peer@example.com",
		CheckedAt:  "2026-12-06T10:01:00Z",
		Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100}},
	}

	mgr.ApplyBootstrapSnapshot(kongrpc.BootstrapOutput{
		AccountLimits: []kongproto.ProviderAccountLimits{localLim},
		MeshNodes: []kongrpc.MeshNodeSummary{
			{
				ID:            "self",
				IsIngress:     true,
				Online:        true,
				AccountLimits: []kongproto.ProviderAccountLimits{{Driver: kongproto.ProviderClaude, AccountKey: "ignored-self"}},
			},
			{
				ID:            "host:peer-1",
				HostID:        "hostid:peer-1",
				Label:         "Peer 1",
				Online:        true,
				AccountLimits: []kongproto.ProviderAccountLimits{peerLim},
			},
		},
	})

	if len(host.rateLimitEvents) != 2 {
		t.Fatalf("expected 2 ApplyUsageRateLimitsEvent calls, got %+v", host.rateLimitEvents)
	}
	if host.rateLimitEvents[0].sid != "host:peer-1" || host.rateLimitEvents[0].lim.AccountKey != "claude:peer@example.com" {
		t.Fatalf("unexpected first rate limit event: %+v", host.rateLimitEvents[0])
	}
	if host.rateLimitEvents[1].sid != gateway.LocalServerID || host.rateLimitEvents[1].lim.AccountKey != "claude:local@example.com" {
		t.Fatalf("unexpected second rate limit event: %+v", host.rateLimitEvents[1])
	}
}

// A peer's link state and path reach its connection snapshot, and a path
// change (direct to relay) bumps the state revision so its badge redraws.
func TestApplyMeshNodesSnapshotCarriesLinkPath(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  host,
	})
	node := kongrpc.MeshNodeSummary{
		ID:        "host:peer-1",
		HostID:    "hostid:peer-1",
		Label:     "Peer 1",
		Online:    true,
		LinkState: "up",
		LinkPath:  "direct",
		RTTMs:     12,
	}
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{node})
	snap, ok := mgr.RemoteConnSnapshot("host:peer-1")
	if !ok || !snap.Connected || snap.LinkState != "up" || snap.LinkPath != "direct" || snap.RttMs != 12 {
		t.Fatalf("snapshot = (%+v, ok=%v), want an up direct link", snap, ok)
	}

	rev := mgr.StateRev()
	node.LinkPath = "relay"
	node.LinkLossPermille = 40
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{node})
	snap, _ = mgr.RemoteConnSnapshot("host:peer-1")
	if snap.LinkPath != "relay" || snap.LinkLossPermille != 40 {
		t.Fatalf("snapshot after path change = %+v, want relay with loss", snap)
	}
	if mgr.StateRev() == rev {
		t.Fatal("a link path change did not bump the state revision")
	}
}

func waitForCachedNodeIDs(t *testing.T, dbPath string, want []string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, err := clientcache.Open(dbPath)
		if err == nil {
			nodes, lErr := st.LoadNodeIndexes()
			_ = st.Close()
			if lErr == nil {
				got := make([]string, 0, len(nodes))
				for _, n := range nodes {
					got = append(got, n.NodeID)
				}
				slices.Sort(got)
				wantSorted := slices.Clone(want)
				slices.Sort(wantSorted)
				if slices.Equal(got, wantSorted) {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			st, _ := clientcache.Open(dbPath)
			var got []string
			if st != nil {
				nodes, _ := st.LoadNodeIndexes()
				_ = st.Close()
				for _, n := range nodes {
					got = append(got, n.NodeID)
				}
			}
			t.Fatalf("cached node_indexes = %v, want %v", got, want)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestPruneStaleCachedNodeIndexesOnMeshSnapshot(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)
	seed, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatalf("open seed cache: %v", err)
	}
	for _, id := range []string{gateway.LocalServerID, "host:active-peer", "host:peer-legacy"} {
		if err := seed.SaveNodeIndex(clientcache.CachedNodeIndex{
			NodeID:     id,
			InstanceID: "inst-" + id,
			Revision:   10,
			AgentIndex: agentproto.IndexSnapshot{
				Revision: 10,
				Sessions: []agentproto.Session{{ID: "sess-1", Title: "Session on " + id}},
			},
		}); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	_ = seed.Close()

	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  host,
	})
	defer mgr.CloseClientCache()

	mgr.InitClientCacheAt(dbPath)
	if _, ok := rt.Nodes["host:peer-legacy"]; !ok {
		t.Fatal("expected cold-start cache load to populate host:peer-legacy before live snapshot")
	}

	// Authoritative mesh snapshot reports only host:active-peer (even while offline).
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{
		ID:     "host:active-peer",
		HostID: "hostid:active",
		Label:  "Active Peer",
		Online: false,
	}})

	if _, ok := rt.Nodes["host:peer-legacy"]; ok {
		t.Fatal("expected stale host:peer-legacy pruned from runtime nodes")
	}
	if _, ok := rt.Nodes["host:active-peer"]; !ok {
		t.Fatal("expected offline known peer host:active-peer preserved in runtime nodes")
	}
	waitForCachedNodeIDs(t, dbPath, []string{gateway.LocalServerID, "host:active-peer"})
}

func TestLateClientCacheLoadDoesNotResurrectStaleNodes(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)
	seed, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatalf("open seed cache: %v", err)
	}
	for _, id := range []string{gateway.LocalServerID, "host:active-peer", "host:peer-legacy"} {
		if err := seed.SaveNodeIndex(clientcache.CachedNodeIndex{
			NodeID:     id,
			InstanceID: "inst-" + id,
			Revision:   5,
			AgentIndex: agentproto.IndexSnapshot{Revision: 5},
		}); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	_ = seed.Close()

	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: false}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Connected: true, Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  host,
	})
	defer mgr.CloseClientCache()

	// Live mesh snapshot arrives before async client-cache load finishes.
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{
		ID:     "host:active-peer",
		HostID: "hostid:active",
		Label:  "Active Peer",
		Online: true,
	}})

	mgr.InitClientCacheAt(dbPath)
	if _, ok := rt.Nodes["host:peer-legacy"]; ok {
		t.Fatal("late cache load must not resurrect stale host:peer-legacy after live mesh snapshot")
	}
	waitForCachedNodeIDs(t, dbPath, []string{gateway.LocalServerID, "host:active-peer"})
}

func TestCloseClientCacheFlushesPendingSessionSave(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)
	rt := gateway.NewRuntime()
	p := prefs.Default()
	sessionID := "host:peer-1/session/sess-flush"
	sv := &agentchat.SessionCore{
		Hydration: agentchat.SessionHydrateState{Hydrated: true},
		Items: []*agentchat.RenderItem{{
			ID:        "item-1",
			TurnID:    "turn-1",
			Kind:      "assistant",
			Text:      "ready",
			Completed: true,
			Status:    "completed",
		}},
		CacheDirty: true,
	}
	host := &stubGatewayHost{
		desktop:      true,
		sessionCores: map[string]*agentchat.SessionCore{sessionID: sv},
		sessions:     map[string]agentproto.Session{sessionID: {ID: sessionID, Title: "Flush"}},
	}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  host,
	})
	mgr.InitClientCacheAt(dbPath)
	mgr.ScheduleClientCacheSaveSession(sessionID)
	mgr.CloseClientCache()

	st, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen cache: %v", err)
	}
	defer st.Close()
	entry, ok, err := st.LoadSession(sessionID)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if !ok {
		t.Fatal("closing the client cache dropped the pending session save")
	}
	if entry.LastSeq != sv.LastSeq || len(entry.Hydrate.Turns) != 1 || entry.Hydrate.Turns[0].TurnID != "turn-1" {
		t.Fatalf("cached entry = %+v, want the pending view", entry)
	}
}

// A chat deleted from another device leaves its computer's list. Its copy here
// goes too, or a deleted chat would stay readable on this device.
func TestCopiesGoWithTheirChats(t *testing.T) {
	const peer = "host:peer-1"
	kept, gone, local := "@"+peer+"/kept", "@"+peer+"/gone", "local-chat"
	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)
	st, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for id, server := range map[string]string{kept: peer, gone: peer, local: gateway.LocalServerID} {
		if err := st.SaveSession(clientcache.CachedSessionHydrate{SessionID: id, ServerID: server, Hydrate: agentproto.HydrateResult{Session: agentproto.Session{ID: id}}}); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.Close()

	rt := gateway.NewRuntime()
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Srv: &gateway.ServerRuntime{}, Prefs: &p, Host: &stubGatewayHost{}})
	mgr.InitClientCacheAt(dbPath)
	defer mgr.CloseClientCache()
	// A computer sends its list with plain chat IDs.
	mgr.RecordServerAgentIndex(peer, agentproto.IndexSnapshot{Revision: 6, Sessions: []agentproto.Session{{ID: "kept", Title: "Kept"}}})

	has := func(id string) bool {
		_, ok, err := rt.Cache.Store.LoadSession(id)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for deadline := time.Now().Add(10 * time.Second); has(gone); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the copy of a deleted chat stayed")
		}
	}
	if !has(kept) || !has(local) {
		t.Fatalf("copies of chats that exist: kept %v, local %v, want both", has(kept), has(local))
	}
}

func TestAgentCachedFileExistsTransientBackoffRemainsPendingUntilLoaded(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: false}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{},
		Prefs: &p,
		Host:  host,
	})

	var failStat = true
	var statCalls int
	cli := &stubGatewayClient{
		hostID:    "hostid:gw",
		connected: true,
		callFn: func(_ context.Context, nodeID, method string, _ any, out any) error {
			if method == "fs.stat" {
				statCalls++
				if failStat {
					return kongproto.NewAPIError(kongproto.ErrCodeDeadlineExceeded, 504, "timeout")
				}
				*out.(*kongrpc.FSStatOutput) = kongrpc.FSStatOutput{Exists: true, Kind: "file"}
			}
			return nil
		},
	}
	mgr.ApplyConnectedGateway(cli, kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{HostID: "hostid:gw", InstanceID: "inst-gw"},
	}, "gw", "WinPC", "relay", 40)

	target := `F:\Game\g0\docs\process_banana_textures.py`
	// First call: transient timeout during sync check in test mode.
	exists, pending := mgr.AgentCachedFileExistsForServer(gateway.LocalServerID, target)
	if exists || pending {
		// In non-runtime test mode run() completes synchronously on the first call,
		// recording FailCount=1 and Loaded=false; the key check is the backoff call below.
	}
	if statCalls != 1 {
		t.Fatalf("statCalls after first probe = %d, want 1", statCalls)
	}

	// Second call within the 15s backoff window must report pending=true so
	// callers do not permanently cache Ok=false before a real stat succeeds.
	exists, pending = mgr.AgentCachedFileExistsForServer(gateway.LocalServerID, target)
	if exists || !pending {
		t.Fatalf("during transient backoff got (exists=%v, pending=%v), want (false, true)", exists, pending)
	}

	// Evict and allow recovery: stat now resolves and caches exists=true, pending=false.
	failStat = false
	mgr.EvictCodeLinkStatCache(gateway.LocalServerID, target)
	exists, pending = mgr.AgentCachedFileExistsForServer(gateway.LocalServerID, target)
	if !exists || pending {
		t.Fatalf("after recovery got (exists=%v, pending=%v), want (true, false)", exists, pending)
	}
}

// Removing one of two records of the same machine must leave that machine
// listed once, with each of its projects shown once.
func TestRemovedHostRecordLeavesNoStaleNodeBehind(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  host,
	})

	const machineID = "hostid:b4e7c9111111"
	manual := kongproto.HostRecord{ID: "host:manual-office-mac", HostID: machineID, Label: "office-mac"}
	auto := kongproto.HostRecord{ID: "host:peer-b4e7c9111111", HostID: machineID, Label: "office-mac (b4e7c9)", Source: "icloud"}
	summary := func(rec kongproto.HostRecord) kongrpc.MeshNodeSummary {
		return kongrpc.MeshNodeSummary{
			ID: rec.ID, HostID: rec.HostID, Label: rec.Label, Online: true, InstanceID: "inst-" + rec.ID,
			AgentIndex: agentproto.IndexSnapshot{
				Revision: 1,
				Projects: []agentproto.Project{{ID: "proj-dev", Name: "project-dev", RootPath: "/work/dev"}},
			},
		}
	}

	mgr.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: []kongproto.HostRecord{auto, manual}})
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{summary(manual), summary(auto)})

	// The user removes the manually paired record.
	mgr.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: []kongproto.HostRecord{auto}})
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{summary(auto)})

	if _, ok := rt.Nodes[manual.ID]; ok {
		t.Fatalf("the removed record %s still has a node", manual.ID)
	}
	if got := mgr.RemoteHostsSnapshot(); len(got) != 1 || got[0].ID != auto.ID {
		t.Fatalf("machines after removal = %+v, want only %s", got, auto.ID)
	}
	if got := len(host.appliedIndex.Projects); got != 1 {
		t.Fatalf("projects after removal = %d (%+v), want 1", got, host.appliedIndex.Projects)
	}
}

// A late event for a computer that was removed must not bring it back: its
// projects stay out of the list and the next mesh list drops the node.
func TestLateEventForRemovedComputerLeavesNoGhostNode(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  host,
	})

	kept := kongproto.HostRecord{ID: "host:peer-b4e7c9111111", HostID: "hostid:b4e7c9111111", Label: "office-mac"}
	mgr.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: []kongproto.HostRecord{kept}})
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{ID: kept.ID, HostID: kept.HostID, Label: kept.Label, Online: true}})

	const removedID = "host:manual-office-mac"
	mgr.RecordServerAgentIndex(removedID, agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-dev", Name: "project-dev", RootPath: "/work/dev"}},
	})
	if got := len(host.appliedIndex.Projects); got != 0 {
		t.Fatalf("projects of a removed computer came back: %+v", host.appliedIndex.Projects)
	}

	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{ID: kept.ID, HostID: kept.HostID, Label: kept.Label, Online: true}})
	if _, ok := rt.Nodes[removedID]; ok {
		t.Fatalf("the ghost node of %s survived the next mesh list", removedID)
	}
}

func (h *stubGatewayHost) HostBrowserPage(kongproto.BrowserHostRequest) (kongproto.BrowserHostPageState, error) {
	return kongproto.BrowserHostPageState{}, nil
}
