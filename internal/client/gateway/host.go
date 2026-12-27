package gateway

import (
	"context"
	"encoding/json"
	"runtime"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/applecloud"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshjournal"
	"kong/internal/transport/sshaskpass"
	"kong/locales"
)

// KongCLIState holds cached Kong CLI installation status and request flags for one server.
type KongCLIState struct {
	State       agentproto.KongCLICommandState
	Loaded      bool
	Loading     bool
	ReqBusy     bool
	ErrFallback string
}

// ExtCLIBinState holds cached external CLI driver binary and model catalogs per server.
type ExtCLIBinState struct {
	ExtBinaries               map[string]agentproto.ProviderBinaryState
	ExtBinaryLoaded           map[string]bool
	ExtBinaryReqBusy          map[string]bool
	ExtBinariesByServer       map[string]map[string]agentproto.ProviderBinaryState
	ExtBinariesServerLoaded   map[string]bool
	ExtBinariesServerLoading  map[string]bool
	ExtBinariesServerFailedAt map[string]time.Time
	ExtModels                 map[string][]agentproto.ModelOption
	ExtModelsLoaded           map[string]bool
	ExtModelsLoading          map[string]bool
	ExtModelsFailedAt         map[string]time.Time
}

// NewExtCLIBinState initializes all maps on ExtCLIBinState.
func NewExtCLIBinState() ExtCLIBinState {
	return ExtCLIBinState{
		ExtBinaries:               make(map[string]agentproto.ProviderBinaryState),
		ExtBinaryLoaded:           make(map[string]bool),
		ExtBinaryReqBusy:          make(map[string]bool),
		ExtBinariesByServer:       make(map[string]map[string]agentproto.ProviderBinaryState),
		ExtBinariesServerLoaded:   make(map[string]bool),
		ExtBinariesServerLoading:  make(map[string]bool),
		ExtBinariesServerFailedAt: make(map[string]time.Time),
		ExtModels:                 make(map[string][]agentproto.ModelOption),
		ExtModelsLoaded:           make(map[string]bool),
		ExtModelsLoading:          make(map[string]bool),
		ExtModelsFailedAt:         make(map[string]time.Time),
	}
}

// FSCacheState holds client-side file stat and remote code-link caches.
type FSCacheState struct {
	CodeLinkStatCache       map[string]pathfmt.PathKind
	RemoteCodeLinkStatCache map[string]*agentchat.RemoteStatEntry
}

// Host provides the root shell, UI, and subsystem callbacks required by gateway.Manager.
type Host interface {
	PostHubUIUpdate(fn func())
	InvalidateAllWindows()
	InvalidateSettingsViews()
	RefreshMain()
	OpenMainWindow()
	OpenSettings()
	ClearBackgrounded()
	SetWorkspaceSection(section string) error
	RefreshCreationStatus()
	HandleCreationEvent(data json.RawMessage)
	RelaunchForInstall()
	HostBrowserPage(kongproto.BrowserHostRequest) (kongproto.BrowserHostPageState, error)
	OpenExternalURL(rawURL string) error
	ConfirmServerAction(title, detail, confirm string, onConfirm func())
	PreferencesChanged()

	IsTestProcess() bool
	IsDesktopPlatform() bool
	IsAllowQuit() bool
	IsRuntimeReady() bool
	WithE2E() bool
	IsPersistSettings() bool
	RemoteMediaCacheDir() string
	LocalSettingsTargetLabel(tx locales.Messages) string
	Msg() locales.Messages
	TransportBadgeText(tx locales.Messages, kind string) string
	InvalidateAgentCodeLinkCachesForServer(serverID string)
	NotifyRemoteDesktopNetworkOrHostReady(hostID string)

	SyncTrayMenu()
	SyncUIDispatchEvidence()
	RecordDiag(category, msg string, attrs map[string]any)
	HandleActivity(id, title, body, status string)
	ClearActivityIfPresent(id string)
	ApplyLocalNodeOnboarding(nc kongproto.NodeConfig)
	IsServerUpdatePending() bool
	IsServerUpdateRestarting() bool
	NoteServerUpdateStatus(runningDomain string)
	MaybeApplyUpdateWhenIdle()
	MaybeAdvanceServerUpdate()
	ResetServerUpdateRestarting()
	UpdateDockVisibility()
	MaybeOpenOnboardingAfterBootstrap(markShown bool)
	RecordControlFailure(serverID string, f kongrpc.ClientFailure)

	OnTerminalsServerConnected(terminals []kongproto.SessionInfo)
	OnTerminalsServerDisconnected()
	ApplyRemoteTerminalSessionIndex(sid string, list []kongproto.SessionInfo)
	HandleTerminalServerEvent(evType string, data json.RawMessage)
	HandleTerminalEvent(ev kongproto.Event)

	ApplyUsageSettingsEvent(sid string, st kongproto.UsageSettings)
	ApplyUsageRateLimitsEvent(sid string, lim kongproto.ProviderAccountLimits)
	HandleDeviceStateChangedEvent(sid string, data json.RawMessage)
	// NoteDeviceJoined tells the app a device joined the user's devices
	// with a code serverID showed.
	NoteDeviceJoined(serverID string, entry kongproto.DeviceEntry)
	// NoteDevicesList tells the app the connected server's devices list
	// changed, so it shows one notice for a device that joined.
	NoteDevicesList(out kongproto.DevicesListOutput)
	// ApplyDevicesAsks shows the questions on this device and the asks it
	// sent (docs/specs/devices.md 2.3).
	ApplyDevicesAsks(serverID string, asks kongproto.DevicesAsks)
	// CloseAddDeviceLocked closes the Add device sheet when the server whose
	// code it shows goes away.
	CloseAddDeviceLocked()
	AdoptServerIrohRelaysIfPrefsEmpty(s kongproto.ServerSettings)
	SyncTailscaleStatus(st kongproto.ServerStatus, busy bool)
	SyncPersonalIrohRelaysToServer()
	IsTailscaleBusy() bool
	SSHAskpassHandler(sid, label string) sshaskpass.PromptHandler
	JoinPendingMobileLinkIfAny()

	ResetLiveActivitySyncState()
	SyncLiveActivityTokensToAllServers()
	SyncKeepAlive()
	FetchCloudMeshPeerHosts(ctx context.Context) []applecloud.CloudNodeEntry
	SystemDeviceNameLookup() func(context.Context) string
	HandleScheduledTasksServerEvent(sid string, data json.RawMessage) bool
	HandleBotsServerEvent(sid, event string, data json.RawMessage) bool
	HandleRoomServerEvent(sid string, data json.RawMessage) bool
	HandleIssueServerEvent(sid string, data json.RawMessage) bool
	HandleFlowServerEvent(sid, event string, data json.RawMessage) bool
	// ApplyCachedIssues shows a computer's tasks as they were last seen, until
	// the computer answers.
	ApplyCachedIssues(sid string, all []agentproto.IssueSummary)
	SetWorktreeSetupSnapshot(qualifiedSessionID string, snap *agentproto.WorktreeSetupSnapshot)
	InvalidateThumbFreshnessForServer(sid string)
	HandleServerOverlayUpdatedRaw(sid string, raw json.RawMessage)

	ToggleSidebar() bool
	ClearMachineFilter(keepIDs map[string]bool, hasRemote bool)
	OnRemoteProjectAdded(projectID, bindBlockID string)
	ResetServerSessionsForDisconnect(sid string)
	ResetServerSessionsForReattach(sid string, sameEpoch bool)

	IsAgentIndexLoaded() bool
	SetAgentIndexLoaded(v bool)
	AttachedSessionIDs() []string
	IndexSessions() []agentproto.Session
	LookupSessionCore(id string) *agentchat.SessionCore
	EnsureSessionCore(id string) *agentchat.SessionCore
	FindSession(id string) (agentproto.Session, bool)
	FindProject(id string) (agentproto.Project, bool)
	ApplyAgentIndex(snap agentproto.IndexSnapshot)
	ApplyAgentSessionEvent(ev agentproto.SessionEvent)
	ApplyAgentReplayedEvents(events []agentproto.SessionEvent) (bool, bool)
	ApplyAgentHydrateResultWithOptions(res agentproto.HydrateResult, force, fromDiskCache bool)
	HandleAgentServerEvent(evType string, raw json.RawMessage) bool
	HandleAgentTitleEvent(ev agentproto.TitleEvent)
	SessionEventRedrawsNow(ev agentproto.SessionEvent) bool
	AttachSession(sessionID string, hydrate bool)
	SyncAgentAttachments()
	PruneStaleBlockSessions()
	HandleServerDraftChangedEvent(nodeID string, raw json.RawMessage)
	ComposerDraftsState() *agentchat.ComposerDraftsState
	ApplyProviderStatusSnapshot(sid string, snap agentproto.ProviderStatusSnapshot) bool
	EnsureModelCatalogsForServerAsync(sid string)
	HasOpenPaneForServer(sid string) bool
	OnAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch bool)
	OnAgentServerDisconnected()
	ReconcileAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch, refreshRuntimes bool)

	ApplyServerMeshProfileLive(mp kongproto.MeshProfile)
	HandleRemoteDeviceSettingsEvent(sid string, ev kongrpc.SequencedEvent) bool
	SetRemoteProfiles(sid string, profiles []agentproto.ExecutionProfile)
	GetKongCLIState(serverID string) (KongCLIState, bool)
	SetKongCLIState(serverID string, st KongCLIState)
	ApplyCodexBinaryState(st agentproto.ProviderBinaryState)
	CurrentCodexBinaryState() agentproto.ProviderBinaryState
	SetCodexBinaryReqBusy(busy bool)
	ApplyAntigravityBinaryState(st agentproto.ProviderBinaryState)
	CurrentAntigravityBinaryState() agentproto.ProviderBinaryState
	SetAntigravityBinaryReqBusy(busy bool)
	SetExtBinaryLoading(busy bool)
	RunAntigravityBinaryRPC(method string, payload any, timeout time.Duration)
	RunOnCodexBinaryMain(fn func())
	MirrorRemoteExternalCLIBinary(sid string, bin agentproto.ProviderBinaryState)
	ProfileSync() *ProfileSync
	ResetForGatewaySwitch()
	OnGatewayConnectedFlush()
	OnRemoteServerOnlineFlush(serverID string)
}

// ManagerConfig binds shared client runtime structs to a gateway.Manager.
type ManagerConfig struct {
	RT         *Runtime
	Srv        *ServerRuntime
	ExtB       *ExtCLIBinState
	FSCache    *FSCacheState
	Prefs      *prefs.Preferences
	NodeBridge *nodebridge.Bridge
	Host       Host
}

// Manager coordinates the active ingress gateway, local/mesh server state, client cache,
// external CLI binaries, and synced client preferences.
type Manager struct {
	rt                 *Runtime
	srv                *ServerRuntime
	extB               *ExtCLIBinState
	fsCache            *FSCacheState
	pathAsks           pathAsks
	files              messageFiles
	prefs              *prefs.Preferences
	nodeBridge         *nodebridge.Bridge
	host               Host
	localNameMu        sync.Mutex
	localName          string
	localNameCheckedAt time.Time
	// journalOnce starts journal, the phone's link and request journal.
	journalOnce sync.Once
	journal     *meshjournal.Journal
	kept        keptFiles
}

// NewManager constructs a gateway Manager from cfg.
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.RT == nil {
		rt := NewRuntime()
		cfg.RT = &rt
	}
	if cfg.Srv == nil {
		cfg.Srv = &ServerRuntime{}
	}
	if cfg.ExtB == nil {
		b := NewExtCLIBinState()
		cfg.ExtB = &b
	}
	if cfg.FSCache == nil {
		cfg.FSCache = &FSCacheState{}
	}
	var files prefs.FilePreferences
	if cfg.Prefs != nil {
		files = cfg.Prefs.Files
	}
	files.Normalize()
	return &Manager{
		kept:       keptFiles{keep: keptLimits(files.KeepGB)},
		rt:         cfg.RT,
		srv:        cfg.Srv,
		extB:       cfg.ExtB,
		fsCache:    cfg.FSCache,
		prefs:      cfg.Prefs,
		nodeBridge: cfg.NodeBridge,
		host:       cfg.Host,
		files:      messageFiles{ahead: make(chan struct{}, filesAheadAtOnce)},
	}
}

func isDesktopOS() bool {
	return runtime.GOOS != "ios" && runtime.GOOS != "android"
}

func (g *Manager) profileSync() *ProfileSync {
	if g == nil || g.host == nil {
		return nil
	}
	return g.host.ProfileSync()
}
