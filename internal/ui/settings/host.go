package settings

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ContextActionItem describes a lazy context menu or action sheet item
// triggered from a settings row (such as Archive thread actions).
type ContextActionItem struct {
	Label       string
	Icon        *kit.IconRef
	Destructive bool
	Separator   bool
	Checked     bool
	Disabled    bool
	Run         func()
}

// AdaptiveDialogPanelOpts configures adaptive confirmation dialogs and sheets.
type AdaptiveDialogPanelOpts struct {
	Sheet         bool
	BorderColor   ui.Color
	DesktopRadius float32
	TopPad        float32
	HorizPad      float32
	BottomPad     float32
}

// AdaptiveSheetGestureOpts binds swipe-to-dismiss gestures on adaptive sheets.
type AdaptiveSheetGestureOpts struct {
	Key              string
	Sheet            bool
	Open             *bool
	OnDismiss        func()
	BaseAlpha        float32
	BorderColor      ui.Color
	DragHeaderHeight float32
	TrackUnderlay    bool
}

// ProjectMonogramOpts renders a project avatar monogram badge.
type ProjectMonogramOpts struct {
	Dark    bool
	Palette kit.Palette
	Name    string
	Size    float32
	Radius  float32
}

// ScheduleIssueField is the task of a schedule being edited. ProjectID is the
// one the app uses.
type ScheduleIssueField struct {
	Issue     *agentproto.ScheduledIssue
	ProjectID string
	Disabled  bool
	Set       func(*agentproto.ScheduledIssue)
}

// ScheduleFlowField is the Workflow of a schedule being edited. KeptOn is the
// computer that keeps the schedule, and ProjectID its project as the app names
// it, whose computer keeps the runs.
type ScheduleFlowField struct {
	Flow              *agentproto.ScheduledFlow
	KeptOn, ProjectID string
	Disabled          bool
	Set               func(*agentproto.ScheduledFlow)
}

// ScheduleFlowRun is where a run of a Workflow that a schedule started stands:
// how it goes, and the node it is at or the end it came to.
type ScheduleFlowRun struct {
	State, At string
	Tone      ui.Color
	Mark      func()
}

// TerminalPreviewTheme carries resolved terminal colors and font metrics
// needed by the terminal settings live preview card.
type TerminalPreviewTheme struct {
	Background  ui.Color
	Foreground  ui.Color
	Cursor      ui.Color
	Palette     [16]ui.Color
	Transparent bool
	ShellDark   bool
	FontFamily  string
	FontSize    float32
	LineHeight  float32
}

// ModelEffortPickerState points to caller-owned popover state shared with
// the host's Model·Effort·Agent popover renderer.
type ModelEffortPickerState struct {
	Open           *bool
	ListOpen       *bool
	Query          *string
	Scope          *string
	FavOnly        *bool
	Expanded       *bool
	OpenedAt       *time.Time
	StageChangedAt *time.Time
}

// ModelEffortPopoverOpts configures a shared Model·Effort popover hosted by the app.
type ModelEffortPopoverOpts struct {
	KeyID                    string
	AttachFrom               ui.Anchor
	AttachTo                 ui.Anchor
	ServerID                 string
	Engine                   string
	CanSwitchEngine          bool
	Model                    string
	ShownEffort              string
	FastMode                 bool
	ContextWindow            string
	AlwaysThinking           *bool
	Ultracode                bool
	ProviderInstanceID       string
	HasOverride              bool
	State                    ModelEffortPickerState
	EffortOptionsFn          func(engine, model string) []kit.SelectOption
	RecEffortFn              func(engine, model string) string
	SupportsFastFn           func(engine, model string) bool
	ModelDisplayFn           func(engine, model string) string
	OnSelectModel            func(engine, model string, closePopover bool)
	OnSelectEffort           func(effort string)
	OnToggleFast             func(nextFast bool)
	OnToggleContextWindow    func(next string)
	OnToggleAlwaysThinking   func(next *bool)
	OnToggleUltracode        func(next bool)
	OnSelectProviderInstance func(instID string)
	OnReset                  func()
}

// SandboxSelectOpts configures an inline runtime-mode selector.
type SandboxSelectOpts struct {
	ServerID  string
	Engine    string
	Cwd       string
	Selected  *string
	Effective string
}

// ScheduledTasksServerSnapshot is the client-side snapshot of scheduled tasks for one server.
type ScheduledTasksServerSnapshot struct {
	Tasks    []agentproto.ScheduledTask
	TimeZone string
	Loaded   bool
	Loading  bool
	Err      string
}

// KongCLIStatusSnapshot captures local or remote Kong CLI installation state.
type KongCLIStatusSnapshot struct {
	State           agentproto.KongCLICommandState
	SupportedTarget bool
	Loaded          bool
	Loading         bool
	ReqBusy         bool
	ErrFallback     string
}

// CLIRuntimeBinarySnapshot captures per-driver binary status and busy flags.
type CLIRuntimeBinarySnapshot struct {
	State   agentproto.ProviderBinaryState
	ReqBusy bool
	Loading bool
	Loaded  bool // the computer has said what is installed
}

// ProviderRuntime bundles pointers to client-owned provider, gateway, and binary
// state accessed by the Settings package without introducing circular imports.
type ProviderRuntime struct {
	GW              *gateway.Runtime
	Server          *gateway.ServerRuntime
	ProviderStat    *agentchat.ProviderStatusState
	Claude          *agentproto.ClaudeStatus
	CodexBin        *agentchat.CodexBinUIState
	AgyBinary       *agentproto.ProviderBinaryState
	AgyBin          *agentchat.AgyBinUIState
	ExtBin          *gateway.ExtCLIBinState
	SidebarWidth    *float32
	PersistSettings bool
	RuntimeReady    bool
}

// Host bridges the Settings feature package to root application state,
// gateway/server RPCs, and remaining non-settings domain sections.
type Host interface {
	GWMgr() *gateway.Manager
	// KeptFilesUse is how many bytes of other computers' files are on this
	// device, once known.
	KeptFilesUse() (bytes int64, known bool)
	ClearKeptFiles()
	ProviderRuntime() ProviderRuntime

	Prefs() *prefs.Preferences
	AppearanceMirrors() (material, density, paneStyle, motion, motionSeg *int)
	PreferencesChanged()
	UpdatePreferencesChanged()
	FollowUpBehavior() string
	AppVersion() string
	PlatformDesktop() bool
	UsesTouchUI(c *ui.Context) bool
	Viewport() kit.ViewportProfile
	EnsureViewport(c *ui.Context) kit.ViewportProfile
	TouchControlSize(c *ui.Context, base float32) float32
	MotionDisabled(c *ui.Context) bool
	PillMotionDisabled(c *ui.Context) bool
	GestureNavAnim(c *ui.Context) ui.Animation
	ScrollGlideAnim() ui.Animation
	TouchHapticSelection(c *ui.Context)
	TouchHapticLight(c *ui.Context)
	EffectiveLocale(c *ui.Context) string
	Msg() locales.Messages
	Tx(c *ui.Context) locales.Messages
	PaletteFor(dark bool) kit.Palette
	ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics)

	RegisterShortcuts(c *ui.Context)
	ShortcutSettingsDidNavigate()
	CancelShortcutRecording()
	SyncShortcutsMenu()
	ShortcutConfigurationMenu(c *ui.Context)

	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (sheet bool, pad float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts AdaptiveSheetGestureOpts) bool

	InvalidateAllWindows()
	InvalidateSettingsWindow()
	PostHubUIUpdate(fn func())
	RefreshMain()
	MarkVisibleActiveSessionRead()
	OpenSettings()
	CloseSettingsWindow()
	ShowMainWindow()
	Bots() *agentchat.BotsController
	// SendToPrimaryBot sends text to the primary bot's chat as the user's
	// message and shows that chat. It reports whether it sent.
	SendToPrimaryBot(text string) bool
	// MeetBot opens the chat of a new bot, which the user names and dresses there.
	MeetBot()
	// BotAlerts says whether this is a phone bots can alert, and whether the
	// system keeps those alerts from it.
	BotAlerts() (shown, refused bool)
	// FormatBotError says in the user's language what went wrong with the Bots.
	FormatBotError(err error) string
	OpenBotAlertSettings()
	// SetBotAlertsOff stops or resumes the alerts of every bot on this phone.
	SetBotAlertsOff(off bool)
	BindActivePaneToSession(sessionID string)
	BackOffset() *ui.Point
	QueueToast(kind, title, body string)
	OpenInternalBrowserURL(serverID, rawURL string)

	RenderSettingsOverlaysExtra(c *ui.Context, p kit.Palette, inWindow bool)
	RenderStandaloneChromeOverlays(c *ui.Context, t *ui.Theme, p kit.Palette)
	SettingsErrorText(tx locales.Messages) string
	ClearSettingsError()

	HasRemoteHosts() bool
	HasIngressGatewayTarget() bool
	LocalServerConnStatus() (connected, connecting bool)
	RemoteConnStatus(serverID string) (known, connected, connecting bool)
	CategoryScrollState(catID string) *ui.ScrollState
	TargetSupportsResourceProtection(serverID string) bool
	TargetSupportsCreationMode(serverID string) bool

	// Remaining external domain section & integration hooks
	RenderDevicesCategory(c *ui.Context, p kit.Palette, card ui.Color)
	// DevicesPageTitle names a device's page or one of its pages.
	DevicesPageTitle(tx locales.Messages, subpage string) string
	// ReachableDevices lists the devices whose settings can be opened, this
	// device first.
	ReachableDevices(c *ui.Context, tx locales.Messages, p kit.Palette) []kit.DeviceSummary
	DiscoverRemoteHostsAsync()
	EnsureRemoteHostStatus(force bool)
	OpenDeviceConfirmModal(title, detail, confirm string, onConfirm func())
	ApplyServerMeshProfileLive(mp kongproto.MeshProfile)
	ApplyRemoteWorktreeSettings(serverID string, settings agentproto.WorktreeSettings)

	RenderCreationSettings(c *ui.Context, p kit.Palette, card ui.Color)
	RenderCreationWorkshopSubpage(c *ui.Context, p kit.Palette, card ui.Color)
	RenderSystemDebugAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color)
	RenderPendingCrashBanner(c *ui.Context, p kit.Palette)
	RenderLogsSummaryRows(c *ui.Context, p kit.Palette)
	RenderUpdatesSubpage(c *ui.Context, p kit.Palette, card ui.Color)
	RenderUpdatesSettingsCard(c *ui.Context, p kit.Palette, card ui.Color, first bool)
	UpdateStatusDetail(tx locales.Messages) string
	UpdatePhase() (isActive, isChecking bool)
	CheckForUpdatesInteractive()
	UpdateAutomationOptions(tx locales.Messages) []kit.SelectOption
	RenderShortcutSettings(c *ui.Context, p kit.Palette, card ui.Color)
	RenderTranslationSettingsMainCard(c *ui.Context, p kit.Palette, card ui.Color)
	RenderTranslationSettingsAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color)
	EnsureTranslationSettingsDrafts(target string)
	TranslationPluginEnabled(serverID string) bool
	RenderMobileDevicesMainSection(c *ui.Context, p kit.Palette, card ui.Color, first bool)
	RenderMobileDeviceSourcesSection(c *ui.Context, p kit.Palette, card ui.Color, first bool)
	RenderMobileDevicesSummaryRow(c *ui.Context, p kit.Palette)
	RenderTranslationSummaryRow(c *ui.Context, p kit.Palette)

	// Typography, language, sync & reset
	SetLanguage(lang string)
	UpdateAppIcon()
	ContentFontSizeFloat() float32
	ResolvedUIZoom() float32
	ContentMaxWidthSetting() float64
	ContentMaxWidthBounds() (minW, maxW, stepW float64)
	ContentWidthDisplay(tx locales.Messages) string
	HasCustomTypography() bool
	ResetTypography()
	SyncAgentExperimentalSettings()
	SyncAgentArchivePolicySettings()
	RefreshAgentArchivePolicyAsync()
	RefreshAgentExperimentalStatusAsync()
	EnsureNodeConfigLoadedAsync(serverID string, force bool)
	PushNodeConfigAsync(serverID string, nc kongproto.NodeConfig)
	MutateNodeConfigAsync(serverID string, mutate func(*kongproto.NodeConfig))
	MutateNodeConfigWithCallback(serverID string, mutate func(*kongproto.NodeConfig), onDone func(kongproto.NodeConfig, error))
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error

	// Codex & Antigravity server status
	CodexStatusForServer(serverID string) (agentproto.DaemonStatus, bool)
	CodexLoadingForServer(serverID string) bool
	RefreshCodexStatusForServerAsync(serverID string)
	ApplyCodexStatus(serverID string, st agentproto.DaemonStatus)
	AntigravityStatusForServer(serverID string) (agentproto.AntigravityStatus, bool)
	AntigravityLoadingForServer(serverID string) bool
	ApplyAntigravityStatus(serverID string, st agentproto.AntigravityStatus)
	RefreshAntigravityStatusForServerAsync(serverID string)
	ApplyUsageRateLimitsEvent(serverID string, lim kongproto.ProviderAccountLimits)

	// Terminal
	NodeConfigFor(serverID string) (kongproto.NodeConfig, bool)
	SaveTerminalNodeShell(serverID, shellMode, customShell string)
	TargetNodeOS(serverID string) string
	TerminalPreviewTheme(c *ui.Context, tp *prefs.TerminalPreferences, previewDark bool) TerminalPreviewTheme

	// Themes
	SortedThemesForAppearance(dark bool) []prefs.AppTheme
	FindTheme(id string) (prefs.AppTheme, bool)
	SelectTheme(t prefs.AppTheme)
	DeleteTheme(id string)
	ImportThemeFile() (prefs.AppTheme, bool)
	OpenThemeEditorWindow(view func(*ui.Context), onClosed func(w *mygo.Window)) *mygo.Window

	// Shared Model·Effort popover
	AgentChatTones(t *ui.Theme, p kit.Palette) (secondary, tertiary ui.Color)
	RenderModelEffortPopover(c *ui.Context, anchor ui.Element, opts ModelEffortPopoverOpts)
	RenderSandboxSelect(c *ui.Context, key string, opts SandboxSelectOpts) ui.Element
	EnsureScheduledTaskModelCatalogsAsync(serverID string)
	// LeaveSettings puts Settings away for what a link shows in the main window.
	LeaveSettings()

	// Scheduled Tasks
	ScheduledTasksSnapshot(serverID string) ScheduledTasksServerSnapshot
	ScheduledTasksServerIDs() []string
	// ScheduledTasksAway names the computers that are not connected now.
	ScheduledTasksAway() []string
	// ScheduledTasksPageShows reports whether the window shows their page.
	ScheduledTasksPageShows() bool
	// DestinationSessionsForProject lists the chats a task can go on in: the
	// user's own, and current.
	DestinationSessionsForProject(projectID, current string) []agentproto.Session
	ScheduledTaskEntityID(serverID, device, rawID string) string
	// ScheduledTaskRuns lists the chats a task opened, limit at most and the
	// newest first, and tells how many there are, the archive included.
	ScheduledTaskRuns(taskID string, limit int) ([]agentproto.Session, int)
	RefreshScheduledTasksAsync(serverID string)
	UpsertScheduledTaskAsync(serverID string, input agentproto.ScheduledTaskUpsertInput, onDone func(agentproto.ScheduledTask, error))
	SetScheduledTaskEnabledAsync(serverID, taskID string, enabled bool, onDone func(agentproto.ScheduledTask, error))
	DeleteScheduledTaskAsync(serverID, taskID string, onDone func(error))
	RunScheduledTaskNowAsync(serverID, taskID string, onDone func(agentproto.ScheduledTaskRunNowResult, error))
	RotateScheduledTaskWebhookTokenAsync(serverID, taskID string, onDone func(agentproto.ScheduledTask, error))
	ListScheduledTaskWebhookDeliveriesAsync(serverID, taskID string, onDone func(agentproto.ScheduledTaskListWebhookDeliveriesResult, error))
	GetScheduledTaskWebhookDeliveryAsync(serverID, taskID, deliveryID string, onDone func(agentproto.ScheduledTaskGetWebhookDeliveryResult, error))
	DeleteScheduledTaskWebhookDeliveriesAsync(serverID string, input agentproto.ScheduledTaskDeleteWebhookDeliveriesInput, onDone func(agentproto.ScheduledTaskDeleteWebhookDeliveriesResult, error))

	// The task that the runs of a schedule work on (docs/specs/tasks.md 8).
	RenderScheduleIssueField(c *ui.Context, t *ui.Theme, p kit.Palette, f ScheduleIssueField)
	RenderScheduleIssueTag(c *ui.Context, t *ui.Theme, p kit.Palette, ref agentproto.IssueRef)
	RenderScheduleFlowField(c *ui.Context, t *ui.Theme, p kit.Palette, f ScheduleFlowField)
	// RenderScheduleFlowTag draws the Workflow of a schedule of projectID.
	RenderScheduleFlowTag(c *ui.Context, t *ui.Theme, p kit.Palette, projectID string, f agentproto.ScheduledFlow)
	// ScheduleFlowRun tells where a run stands, if the app knows it.
	ScheduleFlowRun(c *ui.Context, t *ui.Theme, p kit.Palette, id string) (ScheduleFlowRun, bool)
	OpenFlowRun(id string)

	// CLI Runtimes & Kong CLI
	KongCLIStatusForServer(serverID string) KongCLIStatusSnapshot
	RefreshKongCLIStatusAsync(serverID string, force bool)
	RunKongCLIRPC(serverID, method string)

	// Notifications
	NotificationPermission() (state, problem string, err error)
	RunNotificationPermissionAction(c *ui.Context)
	NotificationPreferencesChanged()
	PreviewNotificationSound(c *ui.Context, n *prefs.NotificationPreferences, name string)
	SetNotificationPositionPreview(pos int, previewTitle, label string)
	RenderNotificationStatusGlyph(c *ui.Context, p kit.Palette, statusName string)

	// System Permissions
	SystemPermissionsForTarget(targetServerID string) SystemPermissionsSnapshot
	RefreshSystemPermissionsAsync(targetServerID string)
	TriggerSystemPermission(targetServerID, permID, action string)

	// Default File & Folder Opener
	InspectFileExtensionDefault(ext string) (FileAssociationStatus, error)
	SetKongDefaultForExtension(ext string) (FileAssociationStatus, error)

	// Archive
	EnsureArchivedSessionsLoadedAsync(serverID string)
	ArchivedSessionsIndex() (rev uint64, archived []agentproto.Session, projCount int)
	FindProject(projectID string) (agentproto.Project, bool)
	FindSessionAny(sessionID string) (agentproto.Session, bool)
	ProjectDisplayName(tx locales.Messages, proj agentproto.Project) string
	ServerLabel(serverID string) string
	SessionCopyID(sess agentproto.Session) string
	AttachContextMenuLazy(c *ui.Context, p kit.Palette, target ui.Element, key, title string, build func() []ContextActionItem)
	// AttachMenuButtonLazy has a button open such a menu.
	AttachMenuButtonLazy(c *ui.Context, p kit.Palette, button ui.Element, key, title string, build func() []ContextActionItem)
	RenderProjectMonogram(c *ui.Context, opts ProjectMonogramOpts)
	ActiveSessionsAndGroups() ([]agentproto.Session, map[string]string)
	UnarchiveSessions(ids []string)
	OpenArchivedSession(sessionID string, afterDone func())
	SessionNeedsOrphanWorktreeConfirm(sessionID string) bool
	RequestDeleteSessionWithWorktreeCheck(sessionID string)
	DeleteSessions(ids []string)

	// History Import
	HasControlBackendFor(serverID string) bool
	ServerGenFor(serverID string) uint64
	ProjectsOnServer(serverID string) []agentproto.Project
	SelectedProjectID() string
	ProviderListExternalThreads(agent, projectID string, onLoaded func([]agentproto.ExternalThreadCandidate, error))
	IsSyncExternalThreadsActive(projectID string) bool
	ProviderSyncExternalThreads(agent, projectID string, threadIDs []string, onDone func(int, error))

	// Resource Protection
	GatewayKey() any
	RunServerMain(fn func())
	CallResourceProtection(ctx context.Context, host, method string, params, result any) error
	AllSessionsIndex() (active, archived []agentproto.Session)

	// Worktrees
	MonoFontFamily() string
	AgentUserProjects() []agentproto.Project
	ResolvedWorktreeSettingsForProject(projectID string) agentproto.ResolvedWorktreeSettings
	CurrentWorktreeSettingsForServer(serverID string) agentproto.WorktreeSettings
	SaveWorktreeSettingsChangeForServer(serverID string, next agentproto.WorktreeSettings)
	FetchWorktreeSettingsForServer(serverID string)
	HasWorktreeSettingsSaveHook() bool
	RunWorktreeCleanupNow(serverID, projectID string, onReport func(agentproto.WorktreeCleanupReport))
}
