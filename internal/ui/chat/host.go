package chat

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	mobileclient "kong/internal/client/mobile"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	approvalsui "kong/internal/ui/chat/approvals"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/chat/gitpanel"
	markdownui "kong/internal/ui/chat/markdown"
	mediaui "kong/internal/ui/chat/media"
	outboxui "kong/internal/ui/chat/outbox"
	sidebarui "kong/internal/ui/chat/sidebar"
	toolcards "kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/chat/wireinspector"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host bridges internal/ui/chat to the root shell, peer UI subsystems, and platform APIs.
type Host interface {
	SubsystemHost
	WorkspaceHost
	SettingsHost
	ThreadDetailsPort
	BrowserTranslationPort
	ExplorerPort
	DevicesPort
	ShellAlertsPort

	Material() int
	Motion() int
	Density() int
	SidebarCollapsed() bool
	Viewport() kit.ViewportProfile
	IsBackgrounded() bool
	WindowMinimized() bool
	WindowUnfocused() bool
	// NobodyHere reports that this desktop is locked or has had no input for
	// a while, so nobody sees what its window shows.
	NobodyHere() bool
	RuntimeReady() bool
	MainWindow() *mygo.Window

	ServerConnected() bool
	ServerGen() uint64
	ServerStateDir() string
	ServerStartedAt() time.Time

	CurrentLocale() string
	EffectiveLocale(c *ui.Context) string
	Msg() locales.Messages
	Tx(c *ui.Context) locales.Messages

	InvalidateAllWindows()
	PreferencesChanged()
	// ProjectUsed records that the user picked a project or sent a message in
	// it, for the project picker's Recent list.
	ProjectUsed(projectID string)
	AgentRunOnMain(fn func())
	PostHubUIUpdate(fn func())

	CanApplyAgentRPCResult(sid, sessionID string, sv *SessionView, gen uint64, err error) bool
	BlockWorkspaceServerID(blk *kit.UIBlock) string
	BlockWorkspaceServerIDByID(blockID string) string
	ShortcutDisplayFor(id string) string
	CloseTerminalsForSession(sessionID string)

	ThemePalette(dark bool, p kit.Palette) kit.Palette
	MainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected ui.Color)
	AgentCardColors(t *ui.Theme, p kit.Palette, tones kit.AgentTones) kit.CardPalette
	AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	AgentMotionDisabled(c *ui.Context) bool
	AgentProgress(el ui.Element, key string, open bool, c *ui.Context) float32
	AgentScrollGlideAnim() ui.Animation
	HD2DEnergyScale(c *ui.Context) float32
	IsOverdriveMotion(c *ui.Context) bool
	UIFontFamily() string
	MonoFontFamily() string
	ContentFontSize() float32
	ProseLineHeight() float32
	AgentChatColumnMaxWidth(paneW float32) float32
	AgentNewSessionMaxWidth(paneW float32) float32
	AgentUserBubbleMaxWidth(paneW float32) float32
	ScaledDocFont(base float32) float32
	ScaledCardMonoFont(base float32) float32
	PixelFluidEnv(c *ui.Context, disableMotion bool) kit.PixelFluidEnv
	IsMainSurfaceHidden(c *ui.Context) bool

	OpenMobileQRScanner()
	AgentPickImages(blockID string, camera bool)
	BindPlatformAttachmentPicker(c *ui.Context, p kit.Palette, btn ui.Element, blockID string)
	VoiceHostOwnerKey(blockID string) string
	PreviewMedia(blockID, projectRoot string, m agentproto.MediaInput, label string)
	PreviewMediaAt(location UserMessageLocation, m agentproto.MediaInput, label string)
	// PreviewImagesAt previews images[index] of the images of one message.
	PreviewImagesAt(location UserMessageLocation, images []agentproto.MediaInput, labels []string, index int)
	PreviewComposerMedia(blockID, projectRoot string, mediaIdx int, m agentproto.MediaInput, label string, attached []agentproto.MediaInput)
	// NewMarkdownImageLoader loads the pictures of a text; web lets it load
	// those at web addresses.
	NewMarkdownImageLoader(serverIDs []string, baseDir string, remoteFS, web bool) func(string) (ui.ImageSource, error)
}

// SubsystemHost provides access to child chat/* and client-layer controllers.
type SubsystemHost interface {
	Approvals() *approvalsui.Controller
	Companion() *companionui.Controller
	GitPanel() *gitpanel.Controller
	Markdown() *markdownui.Controller
	Media() *mediaui.Controller
	Outbox() *outboxui.Controller
	SidebarUI() *sidebarui.Controller
	ToolCards() *toolcards.Controller
	Translation() *translationui.Controller
	Voice() *voiceui.Controller
	WireInspector() *wireinspector.Controller
	WorktreeUI() *worktreeui.Controller
	MobileRuntime() *mobileclient.Controller
	ProfileSync() *gateway.ProfileSync
	ScheduledTasks() *agentchat.ScheduledTasksController
	Bots() *agentchat.BotsController
	Rooms() *agentchat.RoomsController
	Issues() *agentchat.IssuesController
	// Flows is the store of the Workflows and runs of every computer.
	Flows() *agentchat.FlowsController
	// ShownIssue is the task the Tasks page shows in place of its list, and
	// ShowTasksPage turns to the page with a task, or with the list for "".
	ShownIssue() string
	ShowTasksPage(issueID string)
	// ShowSchedulesPage turns to the page of the scheduled tasks.
	ShowSchedulesPage()
	// ShownFlow names what the Workflow page shows, and ShowWorkflowsPage turns
	// to the page with it, or as the page was for "".
	ShownFlow() string
	ShowWorkflowsPage(place string)
	// TasksCalled are at most limit tasks that a word after a # or an @ can
	// mean, those of the project before others of its kind. No word means every
	// open task.
	TasksCalled(word, projectID string, limit int) []TaskOffer
	// TaskNamed is the address of the task that text names in full, as in
	// "T-128 · dev-remote", and TaskAt the task at such an address, when it is
	// there. OpenTask shows it beside the chat of a block, or says that it cannot.
	TaskNamed(text string) (address string, ok bool)
	TaskAt(address string) (task TaskOffer, ok bool)
	OpenTask(blockID, address string)
	// TaskStepActs are what a chat offers next to a step in which its agent
	// changed a task: to open the task, and to take the change back.
	TaskStepActs(sessionID string, step TaskStep) (open, undo func())
	// RenderDraftTask draws the task a new chat is for below its message box,
	// where no header shows it.
	RenderDraftTask(c *ui.Context, t *ui.Theme, p kit.Palette, blk *kit.UIBlock, height float32)
	// RenderFlowLine draws the Workflow run that a chat started as a line over
	// its message box, and nothing for a chat with no run under way.
	RenderFlowLine(c *ui.Context, t *ui.Theme, p kit.Palette, blk *kit.UIBlock, sess agentproto.Session, width float32)
	// FlowTalkNow is what the words of a chat about talk change now: nothing once
	// that run is over, and a run of an ordinary chat while its canvas stands
	// beside it.
	FlowTalkNow(blk *kit.UIBlock, talk agentproto.FlowTalk) agentproto.FlowTalk
	// FlowTalkName is what a new chat about a Workflow or a run is called.
	FlowTalkName(tx locales.Messages, talk agentproto.FlowTalk) string
	// FlowTries draws a few sentences to begin a Workflow with; nil where an
	// empty canvas beside the chat says them.
	FlowTries(c *ui.Context, p kit.Palette, blk *kit.UIBlock, talk agentproto.FlowTalk) func()
	// FlowStart is what a message box knows of the Workflows; nil without them.
	FlowStart() FlowStart
	// RenderRoomPane draws the room a chat block shows.
	RenderRoomPane(c *ui.Context, opts RoomPaneOpts)
	// RenderRoomMemberLine names the room a session is a member of, if any.
	RenderRoomMemberLine(c *ui.Context, opts RoomMemberLineOpts)
	// RoomMemberName is the name a session has in its room, or empty.
	RoomMemberName(sessionID string) string
	// RenderRoomWakeRow shows who woke a room member and why.
	RenderRoomWakeRow(c *ui.Context, opts RoomWakeRowOpts)
	// RenderBotRoomCard draws a room a bot opened as a card in its chat.
	RenderBotRoomCard(c *ui.Context, opts BotRoomCardOpts)
	// HiveStart is the hive being put together in a message box; nil without one.
	HiveStart() HiveStart
	OpenRoom(roomKey string)
	// ConnectBotApp signs in to an app of a computer's bots, or opens its page
	// when the user has to enter something first. OpenBotApp opens that page.
	ConnectBotApp(serverID, appID, accountID string)
	OpenBotApp(serverID, appID string)
	// OpenBotScreen lets the user work in the page a bot has open.
	OpenBotScreen(chatSessionID, screenSessionID string)
	// BotFace is how a bot looks now, and ShowBotProfile opens the side with
	// its screen, its routines, and its settings.
	BotFace(c *ui.Context, e agentchat.BotEntry) kit.BotFace
	ShowBotProfile()
	Gateway() gateway.Client
	ActiveKongdClient() *kongrpc.Client
}

// WorkspaceHost bridges chat panes and sidechats to internal/ui/workspace.
type WorkspaceHost interface {
	EnsureLayout() *kit.WorkspaceLayout
	WorkspaceLayout() *kit.WorkspaceLayout
	IsDesktopPlatform() bool
	UseTouchUI(c *ui.Context) bool
	UsesPhoneSessionRoot() bool
	CompactWorkspace() bool
	CompactSidebarOpen() bool
	SetCompactSidebarOpen(open bool)
	PhoneOnSessionList() bool
	EnterPhoneThreadView()
	ToggleSidebar()
	UpdateViewportProfile(c *ui.Context) kit.ViewportProfile
	TouchControlSize(c *ui.Context, standard float32) float32
	TouchHapticLight(c *ui.Context)
	TouchHapticMedium(c *ui.Context)
	TouchHapticSelection(c *ui.Context)
	TouchHapticSuccess(c *ui.Context)
	TouchHapticWarning(c *ui.Context)
	BlurFocusedInputs(c *ui.Context)

	AttachAdaptiveContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items []kit.ActionSheetItem)
	AttachAdaptiveContextMenuLazy(c *ui.Context, p kit.Palette, el ui.Element, key, title string, buildItems func() []kit.ActionSheetItem)
	AttachAdaptiveMenuButton(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, items []kit.ActionSheetItem)
	// PhoneChatMenu attaches the chat's menu to a button of the message box, or
	// is nil where the box does not carry it.
	PhoneChatMenu(blk *kit.UIBlock) func(c *ui.Context, p kit.Palette, btn ui.Element)
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool

	AgentBlockEffectiveServerAndRoot(blk *kit.UIBlock) (serverID, rootPath string, proj agentproto.Project, hasProj bool)
	ChatBlockOwnerKey(blk *kit.UIBlock, overrideSessionID, overrideDraftProjID string) string
	IsCompanionBlock(blk *kit.UIBlock) bool
	IsUntouchedDraftSideChat(subBlk *kit.UIBlock) bool
	OwningChatBlockInWindow(win *kit.WorkspaceWindow, blk *kit.UIBlock) *kit.UIBlock
	ActiveRightPanelSideChatBlock(rpBlk *kit.UIBlock) *kit.UIBlock
	ActiveRightPanelSubBlock(rpBlk *kit.UIBlock) *kit.UIBlock
	RightPanelOwningSubBlock(subBlockID string) string
	CloseRightPanelSubBlock(subBlockID string) bool
	FindParkedOrHiddenBlock(blockID, sessionOwnerKey string) *kit.UIBlock
	PromoteDraftPanesToSession(chatBlk *kit.UIBlock, newSessionID string)
	StashSessionPanesForChatBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, chatSessionID, ownerKey string)
	RestoreSessionPanesForChatBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, ownerKey string)
	SessionLayouts() map[string]*kit.SessionPaneLayout
	PruneParkedSideChatPanes(ownerKey string, stash *kit.SessionPaneLayout)
	PruneStaleRightPanelSideChats()
	ReconcilePaneProjectPicker(blk *kit.UIBlock)
	ParkActiveWorkbenchForSessionSwitch(win *kit.WorkspaceWindow) bool
	SyncWorkbenchProjectID(wbKey, projectID string)
	WorkbenchDockedChatForBlock(blockID string) *kit.UIBlock
	CanSummonWorkbenchChatForBlock(blockID string) bool
	SummonWorkbenchChatForBlock(blockID string) *kit.UIBlock
}

// SettingsHost bridges chat model/provider pickers to internal/ui/settings and usage.
type SettingsHost interface {
	ClaudePromptCacheTTL(st agentproto.ClaudeStatus) time.Duration
	FormatClaudeCompactTokenCount(n int64) string
	ClearRemoteAntigravityCallbackURL(serverID string)
	InvalidateArchiveCache()
	UsageLimitSnapshot(serverID string) (kongproto.LimitsSnapshot, bool)
	EnsureUsageLimitsForServer(serverID string)

	OpenSettingsCategory(catID string)
	OpenDeviceSettingsForHost(serverID, categoryID string)
	ProviderCapabilitiesForServer(serverID, engine string) agentproto.ProviderCapabilities
	EngineDisplayLabel(tx locales.Messages, engine string) string
	EngineInstalledStatusForServer(serverID, engine string) (installed bool, known bool)
	FakeAgentSandboxEnabledForServer(serverID string) bool
	SupportedRuntimeModesForServer(serverID, engine string) []string
	SupportsManualCompactionForServer(serverID, engine string) bool
	SupportsNativeReviewForServer(serverID, engine string) bool
	SupportsHooksForServer(serverID, engine string) bool

	ModelsForEngine(serverID, engine string) []agentproto.ModelOption
	ModelCatalogLoadingForEngine(serverID, engine string) bool
	ModelCatalogLoadedForEngine(serverID, engine string) bool
	ModelOptionForEngine(serverID, engine, modelID string) (agentproto.ModelOption, bool)
	ModelDisplayLabelForEngine(tx locales.Messages, serverID, engine, modelID string) string
	ModelSelectOptionsForEngine(tx locales.Messages, serverID, engine string) []kit.SelectOption
	ModelModalitiesForEngine(serverID, engine, modelID string) []string
	ModelSupportsFastForEngine(serverID, engine, modelID string) bool
	DefaultEffortForEngineModel(serverID, engine, modelID string) string
	EffortSelectOptionsForEngine(tx locales.Messages, serverID, engine, modelID string) []kit.SelectOption
	// ModelWords names a model with its effort, the usual ones for "".
	ModelWords(tx locales.Messages, serverID, engine, modelID, effort string) string
	// RenderAgentChoice picks an agent and its model in the card about it.
	RenderAgentChoice(c *ui.Context, p kit.Palette, tx locales.Messages, o kit.ModelRuntimeFieldsOpts)

	ClaudeStatusForServer(serverID string) (agentproto.ClaudeStatus, bool)
	ApplyClaudeStatus(serverID string, st agentproto.ClaudeStatus)
	ClaudeSlashCommandsForServer(serverID string) []string
	ClaudeSendBlockReason(tx locales.Messages, serverID, engine, modelID string) string
	RefreshClaudeStatusAsync()
	RefreshClaudeStatusForServerAsync(serverID string, force bool)
	RunClaudeRPCForServer(serverID, method string, payload any, timeout time.Duration)

	RunCodexAuthRPCForServer(serverID, method string, payload any, timeout time.Duration)

	AntigravitySlashCommandsForServer(serverID string) []string
	AntigravitySendBlockReason(tx locales.Messages, serverID, engine, modelID string) string
	RunAntigravityAuthRPCForServer(serverID, method string, payload any, timeout time.Duration)
	ApplyAntigravityBinaryState(st agentproto.ProviderBinaryState)
	CurrentAntigravityBinaryState() agentproto.ProviderBinaryState

	ApplyCodexBinaryState(st agentproto.ProviderBinaryState)
	CurrentCodexBinaryState() agentproto.ProviderBinaryState
	InstallCodexBinaryAsync(reinstall bool)
	CancelCodexBinaryInstallAsync()
	RunOnCodexBinaryMain(fn func())
	RefreshIntegrationsRuntimesAsync()
}
