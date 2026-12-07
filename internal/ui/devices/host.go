package devices

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/applecloud"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/mobilekeepalive"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/p2p"
	"kong/internal/transport/sshagent"
	"kong/internal/transport/sshaskpass"
	"kong/internal/transport/sshconfig"
	"kong/internal/ui/kit"
	"kong/locales"
)

const localServerID = kit.LocalServerID

// RemoteHostStore abstracts put/list/remove/pair/discover RPCs on a connected node.
type RemoteHostStore interface {
	PutHost(context.Context, kongproto.HostRecord) (kongproto.HostsPutOutput, error)
	ListHosts(context.Context) (kongproto.HostsListOutput, error)
	RemoveHost(context.Context, string, string) (kongproto.HostsRemoveOutput, error)
	PairHost(context.Context, kongproto.HostsPairInput) (kongproto.HostsPutOutput, error)
	DiscoverHosts(context.Context) (kongproto.HostsDiscoverOutput, error)
}

// LocalServerOpsFlags captures lifecycle flags owned by the local server runtime.
type LocalServerOpsFlags struct {
	HasClient     bool
	Connected     bool
	Connecting    bool
	Stopping      bool
	Busy          bool
	UpdatePending bool
}

// LocalServerSnapshot is the read-only local server snapshot rendered by Devices UI.
type LocalServerSnapshot struct {
	Gen          uint64
	Ops          LocalServerOpsFlags
	Status       kongproto.ServerStatus
	Draft        kongproto.ServerSettings
	DraftReady   bool
	LastErr      string
	LastErrScope string
	SettingsBusy bool
}

// RemoteDeviceSnapshot is the read-only snapshot of one remote node's settings state.
type RemoteDeviceSnapshot struct {
	ServerID       string
	Status         kongproto.ServerStatus
	Draft          kongproto.ServerSettings
	PairedClients  []kongproto.PairedClientSummary
	LastErr        string
	LastErrScope   string
	Busy           bool
	SigningIn      bool
	SigningOut     bool
	PendingAuthURL string
	P2PProbing     bool
	P2PProbe       p2p.ProbeResult
}

// PresenceView mirrors node presence summary fields.
type PresenceView struct {
	State      kongproto.NodePresenceState
	Reason     string
	LastSeenMs int64
	Dormant    bool
}

// RouteEndpointState mirrors one candidate transport route on a peer host.
type RouteEndpointState struct {
	Endpoint      string
	Transport     string
	SubnetRouted  bool
	IrohPathKind  string
	Active        bool
	Probing       bool
	RTTMs         int64
	LastErr       string
	SkippedReason string
	CheckedAt     time.Time
}

// RemoteConnInfo mirrors one peer node's live connection state.
type RemoteConnInfo struct {
	Record               kongproto.HostRecord
	StatusFlags          RemoteConnStatusFlags
	Connecting           bool
	Connected            bool
	Installing           bool
	AuthFailed           bool
	Pinging              bool
	AuthErr              string
	ActiveEndpoint       string
	TransportKind        string
	IrohPathKind         string
	TailscaleRelay       string
	TailscaleDirectAddr  string
	RTTMs                int64
	PingErr              string
	Presence             PresenceView
	ChannelStatuses      []meshconn.ChannelStatus
	Routes               []RouteEndpointState
	LastErr              string
	DisconnectCount      int
	LastDisconnectReason string
}

// RemoteConnStatusFlags carries auxiliary capability flags for RemoteConnInfo.
type RemoteConnStatusFlags struct {
	HasCapabilities bool
}

// OfflineStripOpts carries the chat pane styling needed to render the host offline banner.
type OfflineStripOpts struct {
	Palette       kit.Palette
	Tx            locales.Messages
	CardBorder    ui.Color
	TextSecondary ui.Color
	BlockID       string
	ServerID      string
	SidePad       float32
	InsetStart    float32
	InsetEnd      float32
	ColMaxW       float32
}

// IngressGatewayOption describes one selectable ingress gateway option on mobile.
type IngressGatewayOption struct {
	ID       string
	Label    string
	Subtitle string
	IsLocal  bool
	Active   bool
}

// CloudRegistryHost holds one discovered iCloud peer entry.
type CloudRegistryHost struct {
	HostID          string
	Label           string
	Endpoints       []string
	TLSFingerprint  string
	IrohRelayURL    string
	IrohDirectAddrs []string
	Token           string
	RelayURL        string
	Card            kongproto.NodeCard
}

// AppleCloudSnapshot summarizes iCloud CloudKit discovery status.
type AppleCloudSnapshot struct {
	Status  applecloud.AccountStatus
	Syncing bool
	LastAt  time.Time
	LastErr string
}

// Host supplies platform, navigation, gateway, and RPC bridges required by the Devices UI controller.
type Host interface {
	Prefs() *prefs.Preferences
	PreferencesChanged()
	IsDesktopPlatform() bool
	EffectiveLocale(c *ui.Context) string
	Msg() locales.Messages
	Tx(c *ui.Context) locales.Messages
	MotionMode() kit.MotionMode
	MotionDisabled(c *ui.Context) bool
	DisclosureAnim(c *ui.Context) ui.Animation
	MonoFontFamily() string
	TouchControlSize(c *ui.Context, base float32) float32
	TouchHapticSelection(c *ui.Context)
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool
	InvalidateAllWindows()
	RunHubUIUpdate(fn func())
	RunServerMain(fn func())
	RuntimeReady() bool
	FormatAppError(err error) string
	QueueErrorToast(err error)
	ActionBlockedToast(title, body string)
	SetPendingOpenURL(raw string)

	SettingsSubpage() string
	NavigateSettingsSubpage(sub string)
	ShowDevicesSettings()
	OpenDeviceSettingsForHost(serverID, categoryID string)
	RenderAdvancedSubpageRow(c *ui.Context, p kit.Palette, card ui.Color, categoryID, subpageID, summary string)
	EffectiveSettingsTarget() string
	IsCurrentSettingsDevice(rec kongproto.HostRecord) bool
	TargetSupportsRemoteDesktop(serverID string) bool
	TargetSupportsSSHOutbound(serverID string) bool
	TargetSupportsTailscale(serverID string) bool
	CanOpenInLocalHostShell(serverID string) bool
	CanPairServer() bool
	HasControlBackendFor(serverID string) bool
	HasIngressGatewayTarget() bool
	ServerLabel(serverID string) string
	LocalDeviceName() string
	RemoteClientLabelLookup() func(context.Context) string
	ServerGenFor(serverID string) uint64

	LocalServerSnapshot() LocalServerSnapshot
	SetLocalServerDraft(next kongproto.ServerSettings, dirty bool)
	UpdateLocalServerDraft(fn func(*kongproto.ServerSettings))
	MarkLocalServerSettingsDirty()
	ClearLocalServerSettingsQueue()
	ClearLocalServerErr()
	SetLocalServerErr(scope, msg string)
	SetLocalServerOpsBusy(busy bool)
	BumpLocalServerStatusSeq()
	ApplyLocalP2PProbeResult(res p2p.ProbeResult)
	AcceptServerStatus(st kongproto.ServerStatus)
	AcceptDeviceNodeCard(serverID string, card kongproto.NodeCard)
	ConnectServerAsync()
	ConfirmStopServer()
	ConfirmRestartServer()
	RefreshServerStatus()
	ApplyServerSettings()
	FlushServerEdits()
	OpenServerUpdatePrompt()
	RunServerOperation(work func(context.Context, *kongrpc.Client) error)
	ActiveKongdClient() *kongrpc.Client
	Gateway() gateway.Client
	CallNodeRaw(ctx context.Context, target, method string, params any) (json.RawMessage, error)
	CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error)
	ActiveGatewaySummary() (id, label, route string, rttMs int64, connected bool)
	IngressPresence() PresenceView
	IngressGatewayDisplayLabel() string
	IngressGatewayCandidates(tx locales.Messages) []IngressGatewayOption
	IngressPairedClients() []kongproto.PairedClientSummary
	SetIngressPairedClients(clients []kongproto.PairedClientSummary)
	IngressSwitchState() (menuOpen, switching bool, switchErr string)
	IngressSwitchMenuOpenPtr() *bool
	ToggleIngressSwitchMenuOpen()
	ClearIngressSwitchErr()
	SwitchIngressGatewayAsync(id string)
	FindAlternativeOnlineMobileGateway() (gateway.BootstrapGateway, bool)
	SyncTrayMenu()

	MeshNodesSnapshot() []kongrpc.MeshNodeSummary
	RemoteHostsSnapshot() []kongproto.HostRecord
	RemoteHostDiags() []string
	RemoteConnSnapshot(serverID string) (RemoteConnInfo, bool)
	ClearRemoteNodeErr(serverID string)
	HostTransportKind(rec kongproto.HostRecord, conn RemoteConnInfo) string
	HostTailnetSubnetRouted(rec kongproto.HostRecord, conn RemoteConnInfo) bool
	IsInsecureRemoteEndpoint(ep string) bool
	BuildInitialRouteStates(endpoints []string, localNet kongproto.NetworkStatus) []RouteEndpointState
	RemoteHostStore() RemoteHostStore
	BootstrapStore() *gateway.BootstrapGatewayStore
	MeshProfileLoaded() bool
	ApplyHostsListOutput(out kongproto.HostsListOutput)
	SyncRemoteHostsFromLocalServer()
	RetryRemoteHostAsync(serverID string)
	RemoveRemoteHostAsync(rec kongproto.HostRecord)
	ToggleRemoteHostDisabled(rec kongproto.HostRecord, disable bool)
	SaveRemoteHostPolicies(rec kongproto.HostRecord, route kongproto.HostRoutePolicy, p2p kongproto.HostP2PPolicy)
	PingRemoteHost(serverID string)
	PingAllEndpointsAsync(serverID string)
	PingSingleEndpointAsync(serverID string, idx int)
	MoveHostEndpoint(rec kongproto.HostRecord, idx, delta int)
	InstallRemoteServerOverSSH(serverID string, onDone func(error))
	StartOrUpdateMobileHostConnector(force bool)
	AppleCloudStatusSnapshot() AppleCloudSnapshot
	CloudRegistrySnapshot() []CloudRegistryHost
	CloudRegistryDiscoveredHosts() []kongproto.DiscoveredHost
	NormalizeCloudEndpoints(endpoints []string) []string
	FetchICloudPeerHosts(ctx context.Context)
	TriggerCloudMeshSync()
	TriggerCloudMeshSyncAndPublish()
	SyncLocalServerCloudMeshAsync()
	MobileKeepAliveSnapshot() mobilekeepalive.Status
	OpenMobileQRScanner()
	OpenServerExternalURL(rawURL string) error
	SSHTargetHintForHost(serverID string) string

	RemoteDeviceSnapshot(serverID string) (RemoteDeviceSnapshot, bool)
	ClearRemoteDeviceErr(serverID string)
	MarkRemoteDeviceSettingsDirty(serverID string, draft kongproto.ServerSettings)
	ApplyRemoteServerSettings(serverID string, next kongproto.ServerSettings, confirmed bool)
	RefreshRemoteDeviceStatusAsync(serverID string, force bool)
	RefreshRemoteDevicePairedClientsAsync(serverID string, force bool)
	RefreshRemoteDeviceHostStatusAsync(serverID string, force bool)
	RefreshIngressPairedClientsAsync()
	RemoteServerCreatePairing(serverID string)
	RemoteServerRevokePairedClient(serverID, pairedID string, confirmed bool)
	RemoteServerSubmitTailnetSignIn(serverID, normHost, normTags, normControl, authKey string)
	RemoteServerCancelTailscaleLogin(serverID string)
	RemoteServerLogoutTailscale(serverID string, confirmed bool)
	RemoteServerProbeP2P(serverID string)
	RemoteServerSetDevicePermissions(serverID, clientID string, view, control bool)
	OpenRemoteDesktopForHost(rec kongproto.HostRecord)
	RenderRemoteNodeSharedDesktopSubpage(c *ui.Context, p kit.Palette, card ui.Color, serverID string)
	AddRemoteProjectAndOpen(serverID, remotePath string)
	NodeConfigFor(serverID string) (kongproto.NodeConfig, bool)
	SaveNodeProxyConfig(serverID string, cfg kongproto.NodeProxyConfig, onError func(error))
	ActiveMediaLinks() []MediaLinkInfo
	ActiveIngressLinkStats() (kongrpc.LinkDirectionStats, bool)
}

// ConfirmDialogState holds generic destructive action confirmation modal state.
type ConfirmDialogState struct {
	ConfirmOpen   bool
	ConfirmTitle  string
	ConfirmDetail string
	ConfirmLabel  string
	ConfirmAction func()
	ConfirmCancel ui.Handle
}

// PairingModalState holds QR/PIN device pairing modal and local info popover state.
type PairingModalState struct {
	InfoOpen            bool
	PairOpen            bool
	PairTargetServerID  string
	Pairing             kongproto.PairingInfo
	QR                  *ui.Bitmap
	PairedConfirmClient string
	PairCopyTokenUntil  time.Time
	PairCopyPINUntil    time.Time
	PairTickStop        chan struct{}
	CopiedUntil         time.Time
	RelayCopiedUntil    time.Time
}

// P2PDiagState holds Iroh P2P diagnostics and personal relay editor state.
type P2PDiagState struct {
	P2PProbing           bool
	P2PProbe             p2p.ProbeResult
	P2PDiagOpen          bool
	OpenedInSettings     uint8
	P2PDiagCopiedUntil   time.Time
	P2PBypassCopiedUntil time.Time
	P2PDiagScroll        ui.ScrollState
	P2PDiagManageRelays  bool
	P2PRelayEditorOpen   bool
	P2PRelayEditID       string
	P2PRelayDraftName    string
	P2PRelayDraftURL     string
	P2PRelayDraftToken   string
	P2PRelayDraftErr     string
	P2PRelayTesting      bool
	P2PRelayTestResult   *p2p.RelayProbeResult
	P2PRelaysCopiedUntil time.Time
	RemoteP2PProbes      map[string]p2p.ProbeResult
	RemoteP2PProbing     map[string]bool
}

// TailscaleSignInState holds interactive Tailscale login sheet and tag draft state.
type TailscaleSignInState struct {
	TagsInput            string
	TagsInputErr         string
	RemoteTagsInput      map[string]string
	RemoteTagsInputErr   map[string]string
	SignInOpen           bool
	SignInTargetServerID string
	SignInHostname       string
	SignInTags           string
	SignInTagInput       string
	SignInControlURL     string
	SignInAuthKeyOpen    bool
	SignInAuthKey        string
	SignInErrKind        string
	SignInCancel         context.CancelFunc
	SigningIn            bool
	SigningOut           bool
	PendingAuthURL       string
	BrowserOpenFailed    bool
	OpenExternalURL      func(string) error
}

// RemoteHostUIState holds local macOS host TCC permissions & unlock settings state.
type RemoteHostUIState struct {
	Loaded          bool
	Loading         bool
	Status          kongproto.RemoteHostStatus
	LastErr         string
	BusyPerm        string
	UnlockBusy      bool
	UnlockEditing   bool
	UnlockPassDraft string
}

// RemoteHostsUIState holds remote peer management, SSH import, and discovery modal state.
type RemoteHostsUIState struct {
	Scroll           ui.ScrollState
	ProbeLoaded      bool
	ProbeLoading     bool
	ProbeServerID    string
	SSHCaps          sshconfig.ClientCapabilities
	Agents           []sshagent.AgentInfo
	PageErr          string
	EditorOpen       bool
	EditingID        string
	DraftLabel       string
	DraftEndpoints   []string
	DraftToken       string
	DraftAgentChoice string
	DraftCustomSock  string
	DraftDisabled    bool
	EditorSaving     bool
	EditorErr        string
	AppleShare       RemoteHostAppleShareDraft
	SSHImport        RemoteSSHImportModalState
	Disc             RemoteDiscoveryScanState
	PinCloud         RemotePinCloudModalState
	RoutePolicyOpen  map[string]*bool
}

// RemoteHostAppleShareDraft holds editable Apple Screen Sharing preferences in the host modal.
type RemoteHostAppleShareDraft struct {
	Mode kongproto.RemoteDesktopMode
	Addr string
	User string
}

// RemoteSSHImportModalState holds ~/.ssh/config import dialog state.
type RemoteSSHImportModalState struct {
	ImportOpen     bool
	ImportLoading  bool
	ImportSaving   bool
	ImportFilter   string
	DiscoveredSSH  []sshconfig.DiscoveredHost
	ImportSelected map[string]bool
	ImportScroll   ui.ScrollState
	ImportErr      string
}

// RemoteDiscoveryScanState holds LAN/tailnet/iCloud discovery scan results.
type RemoteDiscoveryScanState struct {
	DiscoverLoading  bool
	DiscoverDone     bool
	DiscoverGen      uint64
	LocalDiscovered  []kongproto.DiscoveredHost
	Discovered       []kongproto.DiscoveredHost
	DiscoverErr      string
	DiscoverTimedOut bool
	RoutesExpanded   map[string]bool
}

// RemotePinCloudModalState holds PIN pairing and iCloud transport import dialog state.
type RemotePinCloudModalState struct {
	PinModalOpen          bool
	PinModalTarget        kongproto.DiscoveredHost
	PinModalInput         string
	PinModalSaving        bool
	PinModalErr           string
	CloudImportOpen       bool
	CloudImportTarget     kongproto.DiscoveredHost
	CloudImportChoices    []string
	CloudImportSelections map[string]bool
	CloudImportSaving     bool
	CloudImportErr        string
}

// RemoteFolderPickerState holds remote directory browser state.
type RemoteFolderPickerState struct {
	Open          bool
	ServerID      string
	CurrentPath   string
	ParentPath    string
	HomeDir       string
	PathInput     string
	FilterQuery   string
	ShowHidden    bool
	Loading       bool
	CreatingDir   bool
	NewFolderOpen bool
	NewFolderName string
	SelectedPath  string
	Entries       []kongrpc.FSEntry
	Truncated     bool
	ErrText       string
	Gen           uint64
	LastClickPath string
	LastClickAt   time.Time
	Scroll        ui.ScrollState
	OnSelect      func(serverID, chosenPath string)
}

// SSHPromptEntry tracks one pending SSH askpass challenge.
type SSHPromptEntry struct {
	id              string
	serverID        string
	hostLabel       string
	sshTargetHint   string
	prompt          sshaskpass.Prompt
	InputValue      string
	ErrText         string
	removingHostKey bool
	DialogOpen      bool
	replyCh         chan sshaskpass.Response
	doneOnce        sync.Once
}

// SSHPromptCenter coordinates asynchronous SSH host-key / passphrase prompts.
type SSHPromptCenter struct {
	mu       sync.Mutex
	queue    []*SSHPromptEntry
	notifyFn func()
	targetFn func(serverID string) string
}

// MediaLinkInfo mirrors an active Remote Desktop media stream without
// introducing a lateral dependency on internal/ui/remotedesktop.
type MediaLinkInfo struct {
	Key           string
	RecordID      string
	HostID        string
	Label         string
	TransportKind string
	PathKind      string
	RTTMs         int64
	BitrateBps    float64
	TxBytes       uint64
	RxBytes       uint64
	Codec         string
	FPS           int
	Width         int
	Height        int
	LossPct       float64
}

// Controller owns all Devices, Mesh, P2P, Pairing, Tailscale, Remote Host, Folder Picker, and SSH Prompt UI state.
type Controller struct {
	host         Host
	ConfirmModal ConfirmDialogState
	PairModal    PairingModalState
	P2PDiag      P2PDiagState
	ConnMonitor  ConnMonitorState
	Tailscale    TailscaleSignInState
	RemoteHost   RemoteHostUIState
	RemoteHosts  RemoteHostsUIState
	FolderPicker RemoteFolderPickerState
	SSHPrompts   SSHPromptCenter
}

// New constructs a Devices UI controller bound to host.
func New(host Host) *Controller {
	c := &Controller{host: host}
	c.SSHPrompts = newSSHPromptCenter(host)
	return c
}
