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
	"kong/internal/transport/p2p"
	"kong/internal/transport/sshagent"
	"kong/internal/transport/sshaskpass"
	"kong/internal/transport/sshconfig"
	"kong/internal/ui/kit"
	"kong/locales"
)

const localServerID = kit.LocalServerID

// RemoteHostStore abstracts put/list/remove/discover RPCs on a connected node.
type RemoteHostStore interface {
	PutHost(context.Context, kongproto.HostRecord) (kongproto.HostsPutOutput, error)
	ListHosts(context.Context) (kongproto.HostsListOutput, error)
	RemoveHost(context.Context, string, string) (kongproto.HostsRemoveOutput, error)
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
	LastErr        string
	LastErrScope   string
	Busy           bool
	SigningIn      bool
	SigningOut     bool
	PendingAuthURL string
}

// PresenceView mirrors node presence summary fields.
type PresenceView struct {
	State      kongproto.NodePresenceState
	Reason     string
	LastSeenMs int64
	Dormant    bool
}

// RemoteConnInfo mirrors one peer node's live connection state.
type RemoteConnInfo struct {
	Record      kongproto.HostRecord
	StatusFlags RemoteConnStatusFlags
	Connecting  bool
	Connected   bool
	Installing  bool
	// Refused is set while the computer does not count this device among
	// the user's devices.
	Refused bool
	Pinging bool
	// LinkState is the state of the link to the computer ("up",
	// "connecting", "restarting", "update_required", "down"); LinkPath is
	// the path its traffic takes ("lan", "direct", "tailnet", "relay", "ssh", or
	// "local"); LinkLossPermille is the loss on it.
	LinkState            string
	LinkPath             string
	LinkLossPermille     int64
	RTTMs                int64
	PingErr              string
	Presence             PresenceView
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
	ServerID      string // the computer the chat lives on
	FilesServerID string // the one with its files
	FilesWait     bool   // a message waits for that one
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
	IrohRelayURLs   []string
	IrohDirectAddrs []string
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
	QueueToast(kind, title, body string)
	ActionBlockedToast(title, body string)
	SetPendingOpenURL(raw string)
	// NotifyDevicesQuestion tells the person a device asks to be added,
	// with a system notification when Kong is not in front.
	NotifyDevicesQuestion(id, title, body string)
	// ShowDevicesNotice shows a notice in the app.
	ShowDevicesNotice(id, title, body, actionLabel string, onAction func())
	ClearDevicesNotice(id string)

	SettingsSubpage() string
	NavigateSettingsSubpage(sub string)
	ShowDevicesSettings()
	OpenDeviceSettingsForHost(serverID, categoryID string)
	// OpenScheduledTasks shows the scheduled tasks of a device.
	OpenScheduledTasks(serverID string)
	EffectiveSettingsTarget() string
	TargetSupportsRemoteDesktop(serverID string) bool
	TargetSupportsSSHOutbound(serverID string) bool
	TargetSupportsTailscale(serverID string) bool
	CanOpenInLocalHostShell(serverID string) bool
	CanAddDevice() bool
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
	ConfirmRestartServer()
	RefreshServerStatus()
	ApplyServerSettings()
	FlushServerEdits()
	OpenServerUpdatePrompt()
	RunServerOperation(work func(context.Context, *kongrpc.Client) error)
	ActiveKongdClient() *kongrpc.Client
	Gateway() gateway.Client
	CallNodeRaw(ctx context.Context, target, method string, params any) (json.RawMessage, error)
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error
	ActiveGatewaySummary() (id, label, route string, rttMs int64, connected bool)
	ActiveGatewayLossPermille() int64
	IngressPresence() PresenceView
	IngressGatewayDisplayLabel() string
	IngressGatewayCandidates(tx locales.Messages) []IngressGatewayOption
	// Devices is the connected server's copy of the user's devices list.
	Devices() kongproto.DevicesListOutput
	RefreshDevicesAsync()
	IngressSwitchState() (switching bool, switchErr string)
	ClearIngressSwitchErr()
	SwitchIngressGatewayAsync(id string)
	// IngressPinnedID is the computer the user pinned the phone to, or ""
	// when the phone picks one by itself; PinIngressGateway sets it.
	IngressPinnedID() string
	PinIngressGateway(id string)
	SyncTrayMenu()

	MeshNodesSnapshot() []kongrpc.MeshNodeSummary
	RemoteHostsSnapshot() []kongproto.HostRecord
	RemoteHostDiags() []string
	RemoteConnSnapshot(serverID string) (RemoteConnInfo, bool)
	ClearRemoteNodeErr(serverID string)
	RemoteHostStore() RemoteHostStore
	BootstrapStore() *gateway.BootstrapGatewayStore
	MeshProfileLoaded() bool
	ApplyHostsListOutput(out kongproto.HostsListOutput)
	SyncRemoteHostsFromLocalServer()
	RetryRemoteHostAsync(serverID string)
	// ServerClient is the connection to a computer, or nil without one.
	ServerClient(serverID string) *kongrpc.Client
	// CanWake reports whether another of the user's computers can wake this
	// one; WakeDevice does it, and WakeState tells how it goes.
	CanWake(serverID string) bool
	WakeDevice(serverID string)
	WakeState(serverID string) gateway.WakeState
	RemoveRemoteHostAsync(rec kongproto.HostRecord)
	ToggleRemoteHostDisabled(rec kongproto.HostRecord, disable bool)
	PingRemoteHost(serverID string)
	InstallRemoteServerOverSSH(serverID string, onDone func(error))
	StartMobileIngress(force bool)
	AppleCloudStatusSnapshot() AppleCloudSnapshot
	CloudRegistrySnapshot() []CloudRegistryHost
	CloudRegistryDiscoveredHosts() []kongproto.DiscoveredHost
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
	RefreshRemoteDeviceHostStatusAsync(serverID string, force bool)
	RemoteServerSubmitTailnetSignIn(serverID, normHost, normTags, normControl, authKey string)
	RemoteServerCancelTailscaleLogin(serverID string)
	RemoteServerLogoutTailscale(serverID string, confirmed bool)
	OpenRemoteDesktopForHost(rec kongproto.HostRecord)
	// OpenIngressRemoteDesktop opens the screen of the computer a phone goes
	// through.
	OpenIngressRemoteDesktop()
	RenderRemoteNodeSharedDesktopSubpage(c *ui.Context, p kit.Palette, card ui.Color, serverID string)
	// NewChatOnDevice asks for a folder on the device and opens a new chat
	// there.
	NewChatOnDevice(serverID string)
	// OpenDeviceFiles browses the device's files in the main window.
	OpenDeviceFiles(serverID string)
	// DeviceChats returns the latest chats whose project is on the device,
	// at most limit of them, and how many there are.
	DeviceChats(serverID string, limit int) (latest []DeviceChat, total int)
	// RunningChatsByDevice counts the running chats of every device by
	// server ID.
	RunningChatsByDevice() map[string]int
	// OpenChat shows a chat in the main window.
	OpenChat(sessionID string)
	// ShowDeviceChats filters the sidebar to the device's chats.
	ShowDeviceChats(serverID string)
	NodeConfigFor(serverID string) (kongproto.NodeConfig, bool)
	SaveNodeProxyConfig(serverID string, cfg kongproto.NodeProxyConfig, onError func(error))
	ActiveMediaLinks() []MediaLinkInfo
	ActiveIngressLinkStats() (kongrpc.MeshLinkStats, bool)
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

// P2PDiagState holds Check Network and the relay editor.
type P2PDiagState struct {
	P2PProbing bool
	P2PProbe   p2p.ProbeResult
	// CheckShown is set once Check Network ran, to show its checklist.
	CheckShown bool
	// Looking is set while the internet check and the proxy app lookup
	// run.
	Looking            bool
	Internet           netInternet
	ProxyApp           string
	ReportCopiedUntil  time.Time
	RulesCopiedUntil   time.Time
	P2PRelayEditorOpen bool
	P2PRelayEditID     string
	P2PRelayDraftName  string
	P2PRelayDraftURL   string
	P2PRelayDraftToken string
	P2PRelayDraftErr   string
	P2PRelayTesting    bool
	P2PRelayTestResult *p2p.RelayProbeResult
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
	Loaded   bool
	Loading  bool
	Status   kongproto.RemoteHostStatus
	LastErr  string
	BusyPerm string
	// FailedPerm is the permission whose last action did nothing, and PermErr
	// why.
	FailedPerm      string
	PermErr         string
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
	DraftAgentChoice string
	DraftCustomSock  string
	DraftDisabled    bool
	EditorSaving     bool
	EditorErr        string
	AppleShare       RemoteHostAppleShareDraft
	SSHImport        RemoteSSHImportModalState
	Disc             RemoteDiscoveryScanState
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

// Controller owns all Devices, Mesh, P2P, Tailscale, Remote Host, Folder Picker, and SSH Prompt UI state.
type Controller struct {
	host         Host
	ConfirmModal ConfirmDialogState
	AddDevice    AddDeviceState
	SendFiles    SendFilesState
	Ask          AskUIState
	DevicePage   DevicePageState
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
