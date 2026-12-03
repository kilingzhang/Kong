package gateway_test

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/applecloud"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/sshaskpass"
	"kong/locales"
)

type stubGatewayClient struct {
	hostID    string
	endpoint  string
	connected bool
	callFn    func(ctx context.Context, nodeID, method string, params, out any) (uint64, error)
}

func (c *stubGatewayClient) CallNode(ctx context.Context, nodeID, method string, params, out any) (uint64, error) {
	if c.callFn != nil {
		return c.callFn(ctx, nodeID, method, params, out)
	}
	return 0, nil
}
func (c *stubGatewayClient) CallNodeRaw(context.Context, string, string, any) (json.RawMessage, uint64, error) {
	return nil, 0, nil
}
func (c *stubGatewayClient) Bootstrap(context.Context) (kongrpc.BootstrapOutput, error) {
	return kongrpc.BootstrapOutput{}, nil
}
func (c *stubGatewayClient) DialRaw(context.Context) (net.Conn, error) { return nil, nil }
func (c *stubGatewayClient) PrepareExtensionHTTPRequest(*http.Request) {}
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
	invalidateCt     int
	refreshCt        int
	reattachCalls    []stubReattachCall
	pruneStaleCalls  int
	syncAttachCalls  int
}

type stubReattachCall struct {
	sid       string
	sameEpoch bool
}

func (h *stubGatewayHost) PostHubUIUpdate(fn func())                                         { fn() }
func (h *stubGatewayHost) InvalidateAllWindows()                                             { h.invalidateCt++ }
func (h *stubGatewayHost) InvalidateSettingsViews()                                          {}
func (h *stubGatewayHost) RefreshMain()                                                      { h.refreshCt++ }
func (h *stubGatewayHost) OpenMainWindow()                                                   {}
func (h *stubGatewayHost) OpenSettings()                                                     {}
func (h *stubGatewayHost) ClearBackgrounded()                                                {}
func (h *stubGatewayHost) SetWorkspaceSection(string) error                                  { return nil }
func (h *stubGatewayHost) RefreshCreationStatus()                                            {}
func (h *stubGatewayHost) HandleCreationEvent(json.RawMessage)                               {}
func (h *stubGatewayHost) RelaunchForInstall()                                               {}
func (h *stubGatewayHost) OpenExternalURL(string) error                                      { return nil }
func (h *stubGatewayHost) ConfirmServerAction(string, string, string, func())                {}
func (h *stubGatewayHost) PreferencesChanged()                                               {}
func (h *stubGatewayHost) IsTestProcess() bool                                               { return true }
func (h *stubGatewayHost) IsDesktopPlatform() bool                                           { return h.desktop }
func (h *stubGatewayHost) IsAllowQuit() bool                                                 { return false }
func (h *stubGatewayHost) IsRuntimeReady() bool                                              { return false }
func (h *stubGatewayHost) WithE2E() bool                                                     { return false }
func (h *stubGatewayHost) IsPersistSettings() bool                                           { return h.persist }
func (h *stubGatewayHost) RemoteMediaCacheDir() string                                       { return "" }
func (h *stubGatewayHost) LocalSettingsTargetLabel(locales.Messages) string                  { return "This Mac" }
func (h *stubGatewayHost) Msg() locales.Messages                                             { return locales.In("en") }
func (h *stubGatewayHost) TransportBadgeText(locales.Messages, string) string                { return "TCP" }
func (h *stubGatewayHost) InvalidateAgentCodeLinkCachesForServer(string)                     {}
func (h *stubGatewayHost) NotifyRemoteDesktopNetworkOrHostReady(string)                      {}
func (h *stubGatewayHost) SyncTrayMenu()                                                     {}
func (h *stubGatewayHost) SyncUIDispatchEvidence()                                           {}
func (h *stubGatewayHost) RecordDiag(string, string, map[string]any)                         {}
func (h *stubGatewayHost) HandleActivity(string, string, string, string)                     {}
func (h *stubGatewayHost) ClearActivityIfPresent(string)                                     {}
func (h *stubGatewayHost) ApplyLocalNodeOnboarding(kongproto.NodeConfig)                     {}
func (h *stubGatewayHost) IsServerUpdatePending() bool                                       { return false }
func (h *stubGatewayHost) IsServerUpdateRestarting() bool                                    { return false }
func (h *stubGatewayHost) NoteServerUpdateStatus(string)                                     {}
func (h *stubGatewayHost) MaybeApplyUpdateWhenIdle()                                         {}
func (h *stubGatewayHost) MaybeAdvanceServerUpdate()                                         {}
func (h *stubGatewayHost) ResetServerUpdateRestarting()                                      {}
func (h *stubGatewayHost) UpdateDockVisibility()                                             {}
func (h *stubGatewayHost) MaybeOpenOnboardingAfterBootstrap(bool)                            {}
func (h *stubGatewayHost) RecordControlFailure(string, kongrpc.ClientFailure)                {}
func (h *stubGatewayHost) OnTerminalsServerConnected([]kongproto.SessionInfo)                {}
func (h *stubGatewayHost) OnTerminalsServerDisconnected()                                    {}
func (h *stubGatewayHost) ApplyRemoteTerminalSessionIndex(string, []kongproto.SessionInfo)   {}
func (h *stubGatewayHost) HandleTerminalServerEvent(string, json.RawMessage)                 {}
func (h *stubGatewayHost) HandleTerminalEvent(kongproto.Event)                               {}
func (h *stubGatewayHost) ApplyUsageSettingsEvent(string, kongproto.UsageSettings)           {}
func (h *stubGatewayHost) ApplyUsageRateLimitsEvent(string, kongproto.ProviderAccountLimits) {}
func (h *stubGatewayHost) ApplyExtensionsSnapshot([]kongrpc.ExtensionStatusInfo, []kongrpc.OfficialCatalogEntry) {
}
func (h *stubGatewayHost) HandleExtensionsChangedEvent(json.RawMessage)               {}
func (h *stubGatewayHost) HandleDeviceStateChangedEvent(string, json.RawMessage)      {}
func (h *stubGatewayHost) NotePairedClientConnected(string, string)                   {}
func (h *stubGatewayHost) StopPairCountdownLocked()                                   {}
func (h *stubGatewayHost) AdoptServerIrohRelaysIfPrefsEmpty(kongproto.ServerSettings) {}
func (h *stubGatewayHost) SyncTailscaleStatus(kongproto.ServerStatus, bool)           {}
func (h *stubGatewayHost) SyncPersonalIrohRelaysToServer()                            {}
func (h *stubGatewayHost) IsTailscaleBusy() bool                                      { return false }
func (h *stubGatewayHost) SSHAskpassHandler(string, string) sshaskpass.PromptHandler  { return nil }
func (h *stubGatewayHost) ResetLiveActivitySyncState()                                {}
func (h *stubGatewayHost) SyncLiveActivityTokensToAllServers()                        {}
func (h *stubGatewayHost) SyncKeepAlive()                                             {}
func (h *stubGatewayHost) EnsureCloudMeshNetSnapshot(context.Context) (meshconn.LocalNetSnapshot, bool) {
	return meshconn.LocalNetSnapshot{}, false
}
func (h *stubGatewayHost) FetchCloudMeshPeerHosts(context.Context) []applecloud.CloudNodeEntry {
	return nil
}
func (h *stubGatewayHost) SystemDeviceNameLookup() func(context.Context) string {
	name := h.systemDeviceName
	return func(context.Context) string { return name }
}
func (h *stubGatewayHost) PairPendingMobileURLIfAny()                                         {}
func (h *stubGatewayHost) SyncRelaySelectionIfNeeded()                                        {}
func (h *stubGatewayHost) HandleScheduledTasksServerEvent(string, json.RawMessage) bool       { return false }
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
func (h *stubGatewayHost) IsAgentIndexLoaded() bool                                           { return false }
func (h *stubGatewayHost) SetAgentIndexLoaded(bool)                                           {}
func (h *stubGatewayHost) AttachedSessionIDs() []string                                       { return nil }
func (h *stubGatewayHost) IndexSessions() []agentproto.Session                                { return nil }
func (h *stubGatewayHost) LookupSessionCore(string) *agentchat.SessionCore                    { return nil }
func (h *stubGatewayHost) EnsureSessionCore(string) *agentchat.SessionCore {
	return &agentchat.SessionCore{}
}
func (h *stubGatewayHost) FindSession(string) (agentproto.Session, bool) {
	return agentproto.Session{}, false
}
func (h *stubGatewayHost) FindProject(string) (agentproto.Project, bool) {
	return agentproto.Project{}, false
}
func (h *stubGatewayHost) ApplyAgentIndex(agentproto.IndexSnapshot)       {}
func (h *stubGatewayHost) ApplyAgentSessionEvent(agentproto.SessionEvent) {}
func (h *stubGatewayHost) ApplyAgentReplayedEvents([]agentproto.SessionEvent) (bool, bool) {
	return false, false
}
func (h *stubGatewayHost) ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult, bool, bool) {}
func (h *stubGatewayHost) HandleAgentServerEvent(string, json.RawMessage) bool                     { return false }
func (h *stubGatewayHost) HandleAgentTitleEvent(agentproto.TitleEvent)                             {}
func (h *stubGatewayHost) ApplyAgentSwarmBoardDelta(string, agentproto.SwarmBoardDelta)            {}
func (h *stubGatewayHost) AgentSessionEventRequiresRedraw(agentproto.SessionEvent) bool            { return false }
func (h *stubGatewayHost) AttachSession(string, bool)                                              {}
func (h *stubGatewayHost) SyncAgentAttachments()                                                   { h.syncAttachCalls++ }
func (h *stubGatewayHost) PruneStaleBlockSessions()                                                { h.pruneStaleCalls++ }
func (h *stubGatewayHost) InvalidateAgentSkillsForServer(string)                                   {}
func (h *stubGatewayHost) HandleServerDraftChangedEvent(string, json.RawMessage)                   {}
func (h *stubGatewayHost) ComposerDraftsState() *agentchat.ComposerDraftsState {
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

func (h *managerProfileSyncHost) Gateway() gateway.Client          { return h.gw }
func (h *managerProfileSyncHost) Prefs() *prefs.Preferences        { return h.prefs }
func (h *managerProfileSyncHost) IsInlineTestGateway() bool        { return true }
func (h *managerProfileSyncHost) RunAgentRPC(fn func())            { fn() }
func (h *managerProfileSyncHost) PostUIUpdate(fn func())           { fn() }
func (h *managerProfileSyncHost) TargetNodeID(id string) string    { return id }
func (h *managerProfileSyncHost) StoreNodeConfig(string, kongproto.NodeConfig) {
}
func (h *managerProfileSyncHost) NodeConfigFor(string) (kongproto.NodeConfig, bool) {
	return kongproto.NodeConfig{}, false
}
func (h *managerProfileSyncHost) HasControlBackendFor(string) bool                  { return true }
func (h *managerProfileSyncHost) OnFavoriteModelsUpdated([]string)                  {}
func (h *managerProfileSyncHost) OnMeshProfileAppliedLive(kongproto.MeshProfile)    {}
func (h *managerProfileSyncHost) InvalidateSettingsAndAllWindows()                  {}

func TestProfileSyncSidebarSessionGroups(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	var pushed []kongproto.MeshProfile
	cli := &stubGatewayClient{
		hostID:    "host:local",
		connected: true,
		callFn: func(_ context.Context, _ string, method string, params, out any) (uint64, error) {
			if method == "config.mesh.set" {
				req := params.(map[string]any)["profile"].(kongproto.MeshProfile)
				req.Revision = uint64(len(pushed) + 2)
				pushed = append(pushed, req)
				*out.(*kongproto.MeshProfile) = req
			}
			return 1, nil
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

func (noopBootstrapSecrets) Get(string) ([]byte, error)   { return nil, nil }
func (noopBootstrapSecrets) Set(string, []byte) error     { return nil }
func (noopBootstrapSecrets) Delete(string) error          { return nil }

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
	if snap, ok := mgr.RemoteConnSnapshot(gateway.LocalServerID); !ok || snap.Record.Label == "Local" || snap.TransportKind == "local" {
		t.Fatalf("empty mobile RemoteConnSnapshot(local) = (%+v, ok=%v), must not fall back to Local", snap.Record, ok)
	}

	// With a persisted selected gateway and zero live connection, mobile displays the saved gateway label.
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:studio",
		HostID:    "studio",
		Label:     "kong-Studio Mac",
		Endpoints: []string{"https://192.168.1.50:8421"},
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
	if snap, ok := mgr.RemoteConnSnapshot(gateway.LocalServerID); !ok || snap.Record.Label != "Studio Mac" || snap.Record.HostID != "studio" || snap.TransportKind == "local" {
		t.Fatalf("selected mobile RemoteConnSnapshot(local) = (%+v, route=%q, ok=%v)", snap.Record, snap.TransportKind, ok)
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
