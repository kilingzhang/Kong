package settings

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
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
	Key         string
	Sheet       bool
	Open        *bool
	OnDismiss   func()
	BaseAlpha   float32
	BorderColor ui.Color
}

// ProjectMonogramOpts renders a project avatar monogram badge.
type ProjectMonogramOpts struct {
	Dark     bool
	Palette  kit.Palette
	Name     string
	Size     float32
	Radius   float32
	FontSize float32
}

// Host bridges the Settings feature package to root application state,
// gateway/server RPCs, and external Wave 3.3 settings categories/overlays.
type Host interface {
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
	Tx(c *ui.Context) locales.Messages
	PaletteFor(dark bool) kit.Palette
	ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics)

	RegisterShortcuts(c *ui.Context)
	ShortcutSettingsDidNavigate()
	CancelShortcutRecording()
	ShortcutConfigurationMenu(c *ui.Context)

	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (sheet bool, pad float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts AdaptiveSheetGestureOpts) bool

	InvalidateAllWindows()
	RefreshMain()
	MarkVisibleActiveSessionRead()
	CloseSettingsWindow()
	ShowMainWindow()
	BindActivePaneToSession(sessionID string)
	BackOffset() *ui.Point

	RenderSettingsOverlaysExtra(c *ui.Context, p kit.Palette, inWindow bool)
	RenderStandaloneChromeOverlays(c *ui.Context, t *ui.Theme, p kit.Palette)
	SettingsErrorText(tx locales.Messages) string
	ClearSettingsError()

	EffectiveSettingsTarget() string
	SettingsPreviewServerID() string
	RefreshActiveSettingsTargetData(force bool)
	RenderSettingsTargetHeaderPill(c *ui.Context, p kit.Palette, tx locales.Messages)
	RenderSettingsTargetBanner(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages)
	HasRemoteHosts() bool
	HasIngressGatewayTarget() bool
	LocalServerConnStatus() (connected, connecting bool)
	RemoteConnStatus(serverID string) (known, connected, connecting bool)
	AutoCheckCLIRuntimesForServerAsync(serverID string)
	CategoryScrollState(catID string) *ui.ScrollState
	TargetSupportsResourceProtection(serverID string) bool
	TargetSupportsCreationMode(serverID string) bool
	NumDeviceTargets(tx locales.Messages) int

	// Delegated Wave 3.3 & domain section renderers
	RenderScheduledTasksCategory(c *ui.Context, p kit.Palette, card ui.Color)
	RenderDevicesCategory(c *ui.Context, p kit.Palette, card ui.Color)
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
	RenderThemesSingleStripSection(c *ui.Context, p kit.Palette, card ui.Color)
	RenderCustomThemesAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color)
	RenderCLIRuntimesMainSection(c *ui.Context, p kit.Palette, card ui.Color)
	RenderCLIRuntimeSingleSubpage(c *ui.Context, p kit.Palette, card ui.Color, engine string)
	RenderCLIRuntimesUpdatePolicyRow(c *ui.Context, p kit.Palette)
	RenderClaudeAccountMainSection(c *ui.Context, p kit.Palette, card ui.Color)
	RenderClaudeAccountAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color)
	RenderAntigravityAccountSettingsSection(c *ui.Context, p kit.Palette, card ui.Color)
	RenderExecutionProfilesSettingsSection(c *ui.Context, p kit.Palette, card ui.Color, first bool)
	RefreshRemoteDeviceIntegrationsAsync(serverID string, force bool)
	RenderArtideckPluginSubpage(c *ui.Context, p kit.Palette, card ui.Color)
	RenderTranslationSettingsMainCard(c *ui.Context, p kit.Palette, card ui.Color)
	RenderTranslationSettingsAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color)
	EnsureTranslationSettingsDrafts(target string, prefsDoc *prefs.Preferences)
	RenderExtensionBundlesSummaryRows(c *ui.Context, p kit.Palette)
	RenderMobileDevicesMainSection(c *ui.Context, p kit.Palette, card ui.Color, first bool)
	RenderMobileDeviceSourcesSection(c *ui.Context, p kit.Palette, card ui.Color, first bool)
	RenderMobileDevicesSummaryRow(c *ui.Context, p kit.Palette)
	RenderTranslationSummaryRow(c *ui.Context, p kit.Palette)
	RenderKongCLISettingsRow(c *ui.Context, p kit.Palette) bool
	RenderTerminalMainSection(c *ui.Context, p kit.Palette, card ui.Color, first bool)
	RenderTerminalAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color, first bool)
	TerminalSummaryText(tx locales.Messages) string

	// Typography, language, icon & advanced reset
	SetLanguage(lang string)
	UpdateAppIcon()
	ContentFontSizeFloat() float32
	ResolvedUIZoom() float32
	ContentMaxWidthSetting() float64
	ContentMaxWidthBounds() (minW, maxW, stepW float64)
	ContentWidthDisplay(tx locales.Messages) string
	HasCustomTypography() bool
	ResetTypography()
	ResetAllSettingsForTarget(target string, now time.Time)
	CodexBinaryStateForTarget(target string) agentproto.ProviderBinaryState
	SyncAgentExperimentalSettings()
	SyncAgentArchivePolicySettings()

	// Notifications
	NotificationPermission() (state, problem string, err error)
	RunNotificationPermissionAction(c *ui.Context)
	NotificationPreferencesChanged()
	PreviewNotificationSound(c *ui.Context, n *prefs.NotificationPreferences, name string)
	SetNotificationPositionPreview(pos int, previewTitle, label string)
	RenderNotificationStatusGlyph(c *ui.Context, p kit.Palette, statusName string)

	// Archive
	EnsureArchivedSessionsLoadedAsync(serverID string)
	ArchivedSessionsIndex() (rev uint64, archived []agentproto.Session, projCount int)
	FindProject(projectID string) (agentproto.Project, bool)
	FindSessionAny(sessionID string) (agentproto.Session, bool)
	ProjectDisplayName(tx locales.Messages, proj agentproto.Project) string
	ServerLabel(serverID string) string
	SessionCopyID(sess agentproto.Session) string
	AttachContextMenuLazy(c *ui.Context, p kit.Palette, target ui.Element, key, title string, build func() []ContextActionItem)
	RenderProjectMonogram(c *ui.Context, opts ProjectMonogramOpts)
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
