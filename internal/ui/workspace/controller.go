package workspace

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	CompactDrawerDragIdle uint8 = iota
	CompactDrawerDragOpen
	CompactDrawerDragClose
)

const (
	MaxClosedRightPanelTabs = 10

	RPKindBrowser       = "preview"
	RPKindTerminal      = "terminal"
	RPKindFiles         = "files"
	RPKindFile          = "file"
	RPKindDiff          = "diff"
	RPKindPR            = "pull-request"
	RPKindPRs           = "pull-requests"
	RPKindDevice        = "device"
	RPKindRemoteDesktop = "remote-desktop"
	RPKindSideChat      = "side-chat"
	RPKindWire          = "wire-inspector"

	MainWindowMinWidth        = 360
	MainWindowAutoResizeFloor = 900
	SidebarWidthRatioMax      = 0.30
	SidebarWidthFloor         = 200
	DefaultTitleBarHeight     = 36
	MainTrafficLightX         = 12
	MainTrafficLightY         = 14
)

// CompactPhoneState holds compact/mobile shell navigation visibility and edge-drag flags.
type CompactPhoneState struct {
	PhoneWorkspace            bool
	PhoneOnSessionList        bool
	PhoneRootSkipAnim         bool
	CompactWorkspace          bool
	CompactSidebarOpen        bool
	CompactTogglePane         string
	CompactDrawerDragMode     uint8
	CompactDrawerDragProgress float32
}

// NewMobileTaskDraft holds transient form inputs for the phone New Cross-Device Task sheet.
type NewMobileTaskDraft struct {
	ProjectID   string
	Branch      string
	Engine      string
	Prompt      string
	UseWorktree bool
}

// PhoneShellState holds the phone root tab, modal sheet, and scroll states.
type PhoneShellState struct {
	Tab                    kit.PhoneRootTab
	ActiveModal            kit.PhoneModalKind
	PulseScroll            ui.ScrollState
	NodesScroll            ui.ScrollState
	NewTask                NewMobileTaskDraft
	TabAutoSeeded          bool
	EnteredFromPulse       bool
	NavAnimating           bool
	NewTaskProjectExpanded bool
}

// CompactOffsetsState holds active gesture drag offsets and slide-over inspector tracking state.
type CompactOffsetsState struct {
	CompactSwipePopping       bool
	CompactDrawerOpenOffset   ui.Point
	CompactDrawerCloseOffset  ui.Point
	PhoneRootPopOffset        ui.Point
	CompactPanePopOffset      ui.Point
	CompactSlideOverOffset    ui.Point
	CompactHeaderSwipeOffset  ui.Point
	TouchInputActive          bool
	PlatformDesktopOverride   *bool
	HwSafeBottom              float32
	CompactInspectorDismissed map[string]bool
	CompactInspectorLastFocus map[string]string
	CompactInspectorLastCount map[string]int
}

// SidebarDragState tracks interactive desktop sidebar resize drag and auto-resize memory.
type SidebarDragState struct {
	SidebarHandle       ui.Handle
	SidebarDragBase     float32
	SidebarStartX       float32
	SidebarLastPtrX     float32
	SidebarDragging     bool
	SidebarTouchDrag    bool
	SidebarWindowResize int
}

// WorkspaceResizeState tracks the active desktop split or sidebar drag-resize session.
type WorkspaceResizeState struct {
	Active     bool
	Moving     bool
	NodeID     string
	Axis       kit.WorkspaceResizeAxis
	GrabOffset float32
	LastPtrPos float32
	LastMoveAt time.Time
}

// RightPanelSurface represents one tab inside a RightPanelPane.
// Sibling UI states (Page, DevView, DevMenus) are stored opaquely via Host helpers.
type RightPanelSurface struct {
	ID         string
	Kind       string
	Title      string
	SubBlockID string
	FilePath   string
	RelPath    string
	PRNumber   int
	Page       any
	DevView    any
	DevMenus   any
}

// RightPanelPane owns tabs, launcher highlight state, and cached Git PR state for a right panel block.
type RightPanelPane struct {
	Surfaces            []*RightPanelSurface
	ActiveSurfaceID     string
	RevealSurfaceID     string
	AddMenuOpen         bool
	AddMenuHighlightIdx int
	BrowserMenuOpen     bool
	HighlightIdx        int
	NextSurfSeq         int
	TabScroll           ui.ScrollState

	PRServerID  string
	PRRootPath  string
	PRLoading   bool
	PRLoaded    bool
	PRFetchedAt time.Time
	PROut       kongrpc.FSGitPullRequestsOutput
	PRScroll    ui.ScrollState
}

// HiddenRightPanel stores a temporarily collapsed right panel and its split ratio.
type HiddenRightPanel struct {
	Block     *kit.UIBlock
	SubBlocks map[string]*kit.UIBlock
	SplitPct  float32
}

// ClosedSideChatDraftSnapshot preserves an unsent right-panel side-chat draft for Cmd+Shift+T reopen.
type ClosedSideChatDraftSnapshot struct {
	Draft           string
	Attachments     []string
	Media           []agentproto.MediaInput
	SelectedSkills  []agentproto.SkillInput
	Mentions        []agentproto.MentionInput
	ModelOverride   string
	EffortOverride  string
	SandboxOverride string
}

// ClosedRightPanelTab records closed right-panel tab metadata for Cmd+Shift+T reopen.
type ClosedRightPanelTab struct {
	Kind        string
	Title       string
	Arg         string
	FilePath    string
	PRNumber    int
	BrowserURL  string
	Device      any
	ExtPreview  any
	ExtPluginID string
	ExtActionID string
	DraftSide   *ClosedSideChatDraftSnapshot
}

// RightPanelExtensionAction describes an enabled extension sidebar action offered in the right-panel launcher.
type RightPanelExtensionAction struct {
	PluginID string
	ActionID string
	Label    string
	Icon     kit.IconRef
}

type rightPanelTabDrag struct {
	rpID   string
	surfID string
}

// FloatingLayerRenderArgs configures rendering a floating window layer.
type FloatingLayerRenderArgs struct {
	Theme  *ui.Theme
	Pal    kit.Palette
	Met    kit.UIMetrics
	Layout *kit.WorkspaceLayout
	Win    *kit.WorkspaceWindow
	Layer  *kit.WindowLayer
	Z      int
}

// PhoneRootNavArgs configures rendering the phone root Session List <-> Thread stack.
type PhoneRootNavArgs struct {
	Theme   *ui.Theme
	Pal     kit.Palette
	Met     kit.UIMetrics
	VP      kit.ViewportProfile
	WindowW float32
	H       float32
}

// RightPanelBlockOpts configures rendering a right-panel block container.
type RightPanelBlockOpts struct {
	Theme               *ui.Theme
	Pal                 kit.Palette
	Met                 kit.UIMetrics
	FadeContent         bool
	ContentPaneW        float32
	HeaderHeight        float32
	ReserveTitleBarRgt  bool
	TopSafeInset        float32
	SafeLeft            float32
	SafeRight           float32
	BottomPad           float32
	FullScreenPhonePage bool
}

// DesktopWorkspaceArgs configures rendering the desktop sidebar + workspace split shell.
type DesktopWorkspaceArgs struct {
	Theme   *ui.Theme
	Pal     kit.Palette
	Met     kit.UIMetrics
	WindowW float32
	H       float32
}

// AgentHeaderContextMenuArgs configures the leaf header context/action menu on a chat block.
type AgentHeaderContextMenuArgs struct {
	Pal             kit.Palette
	Tx              locales.Messages
	Layout          *kit.WorkspaceLayout
	Win             *kit.WorkspaceWindow
	Layer           *kit.WindowLayer
	Blk             *kit.UIBlock
	IsTiled         bool
	IsSingleInLayer bool
}

// Host supplies application services, persistence, and sibling UI renderers to Controller.
type Host interface {
	Layout() *kit.WorkspaceLayout
	SetLayout(wl *kit.WorkspaceLayout)
	Viewport() kit.ViewportProfile
	SetViewport(vp kit.ViewportProfile)
	InterfacePrefs() prefs.InterfacePreferences
	ShortcutsPrefs() prefs.ShortcutPreferences
	Material() int
	Density() int
	Motion() int
	Collapsed() bool
	SetCollapsed(collapsed bool)
	SidebarWidth() float32
	SetSidebarWidth(width float32)
	PreferencesChanged()
	ResolvedUIZoom() float32
	MonoFontFamily() string
	MainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected ui.Color)
	AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	SidebarEdgeColor(dark bool, p kit.Palette) (ui.Color, float32)
	SplitDividerColor(dark bool, p kit.Palette) ui.Color

	Window() *mygo.Window
	SetWindow(w *mygo.Window)
	RuntimeReady() bool
	FullScreen() bool
	SetFullScreen(fs bool)
	SetWindowMinimized(min bool)
	SetWindowUnfocused(unfocused bool)
	SetBackgrounded(bg bool)
	AppliedVibrancy() mygo.Vibrancy
	SetAppliedVibrancy(v mygo.Vibrancy)
	ConfigureWindowChrome(w *mygo.Window, onExitFullScreen func()) error
	MainView(c *ui.Context)
	CurrentLocale() string
	Tx(c *ui.Context) locales.Messages
	Msg() locales.Messages
	InvalidateAllWindows()
	RefreshMain()
	UpdateDockVisibility()
	SyncMetalHUD(w *mygo.Window)
	OnSettingsLeftFullScreen(entered bool)
	StopAllAudioAndRecording()
	CloseMobileAndInlinePreviews()
	SyncActionFullScreenSpaces()
	OverlaysBlockingShortcuts() (paletteOpen, anyBlocking bool)
	OverlaysBlockingNavigation() bool
	SidebarToggleShortcut() (mods ui.Modifiers, key ui.Key, valid bool)
	GestureTrackpadState() (x float32, t time.Time, ignored bool)
	SetGestureTrackpadState(x float32, t time.Time, ignored bool)
	SidebarListScrollY() float32
	ScrollSidebarListToTop(disableMotion bool)

	RecordWorkspaceNav()
	CanNavigateHistory(dir int) bool
	HandleContentHistoryGesture(c *ui.Context, ev ui.InputEvent) bool
	HistorySwipeOverlay(c *ui.Context, p kit.Palette)
	TrackLayoutGuide(label string, handle *ui.Handle)
	SidebarGuideHandle() *ui.Handle
	SelectedProjectID() string
	SetProjectFilterOpen(open bool)
	AnySessionRunning() bool
	RenderSidebarBody(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, topPad float32)
	OpenQuickPalette(preferCommands bool)
	ProjectPickerVal(blockID string) (val string, clearVal func())
	RenderProjectPickerPopover(c *ui.Context, anchor ui.Element, opts ProjectPickerPopoverOpts)
	OpenSettings()
	OpenSettingsCategory(cat string)
	ShortcutDisplayFor(id string) string
	TriggerShortcutNewSession()
	ShowActionBlockedToast(title, reason string)
	CanOpenInLocalHostShell(serverID string) bool
	HasControlBackendFor(serverID string) bool
	CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error)

	FindProject(id string) (agentproto.Project, bool)
	FindSession(id string) (agentproto.Session, bool)
	DefaultProject() (agentproto.Project, bool)
	PaneProject(blk *kit.UIBlock) (agentproto.Project, bool)
	PaneTargetProjectID(blockID string) string
	BlockWorkspaceServerID(blk *kit.UIBlock) string
	HasChatPane(blockID string) bool
	ChatPaneDraftState(blockID string) (draft string, attachments []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput, model, effort, sandbox string, creating bool)
	RestoreChatPaneDraftState(blockID string, snap ClosedSideChatDraftSnapshot)
	ChatPaneUIState(blockID string) (composerFocused, wsPopoverOpen, tdBlocking, rpOverlayBlocking bool, creationPopoverOpen *bool)
	SessionTurnDiffNonEmpty(sessionID string) bool
	ResolvePaneTurnOptions(blk *kit.UIBlock) (model, effort, sandbox string)
	FocusChatComposer(blockID string)
	BlurChatInputs(c *ui.Context) bool
	ParkAndSavePaneDraft(blk *kit.UIBlock)
	SwitchBlockSession(blk *kit.UIBlock, sessionID string)
	ChatBlockForSessionInWindow(win *kit.WorkspaceWindow, sessionID string) *kit.UIBlock
	PrimaryChatBlockInWindow(win *kit.WorkspaceWindow) *kit.UIBlock
	MarkVisibleActiveSessionRead()
	SyncAgentAttachments()
	QueueToast(kind, title, detail string)
	DeletePaneBlock(blockID string)
	OpenProjectPicker(blockID string)
	OpenRemoteProjectPicker(serverID, blockID string)
	SelectProjectForPane(blockID, projectID string)
	ForceRefreshSession(sessionID string)
	OpenTurnDiffPreview(blockID, sessionID string, tx locales.Messages)
	SessionHasSwarmBoard(sessionID string) bool
	EnsureSwarmBoardSplitOpen(blockID, sessionID string)
	CloseSwarmBoardBlock(blk *kit.UIBlock)
	CloseOrchestratorPaneBlock(blk *kit.UIBlock)
	RenderAgentChatBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, fadeContent bool, paneW float32)
	RenderSwarmBoardBlock(c *ui.Context, t *ui.Theme, p kit.Palette, blk *kit.UIBlock, fadeContent bool)
	RenderOrchestratorPaneBlock(c *ui.Context, t *ui.Theme, p kit.Palette, blk *kit.UIBlock)

	RootCompanionParentID(sessionID string) string
	PruneSideChatTabs(blockID string) bool
	SideChatDisabledReason(tx locales.Messages, chatBlockID string) string
	StartSideChat(chatBlockID, arg string)
	DraftSideChatPreviewSession(blockID string) (agentproto.Session, bool)
	RenderSideChatHeader(c *ui.Context, opts SideChatHeaderOpts)
	FormatSubagentSessionTitle(sess agentproto.Session) string
	SubagentProviderIcon(sess agentproto.Session) kit.IconRef

	CreationModeEnabled() bool
	CreationVirtualProjectID() string
	CreationHeaderState(creationW float32, showActions, isSingleInLayer bool) (layout any, showStatusPill bool)
	RenderCreationHeaderStatusPill(c *ui.Context, opts CreationHeaderStatusPillOpts)
	RenderCreationHeaderActions(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, tx locales.Messages, blockID string, layout any)
	OpenCreationSession()
	OpenCreationWorkshop()

	RenderFilePreviewBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, fadeContent bool, paneW float32)
	RenderExplorerBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, fadeContent bool)
	InitExplorerSplit(newBlockID, srcBlockID string)
	InitFilePreviewFloat(newBlockID, srcBlockID string)
	ExplorerRoot(blockID string) string
	ExplorerRootLabel(blockID string) string
	ExplorerServerID(blockID string) string
	ExplorerHeaderChromeVisible(blockID string) bool
	PreviewLineRange(blockID string) (start, end int)
	RefreshExplorerPane(blockID string)
	OpenExplorerInWorkspace(blockID, rootPath string)
	OpenPreviewTarget(blockID string, target kit.FilePreviewTarget, projectRoot string)
	DetachPreviewMedia(blockID string)
	IsMediaScrubberPreview(blockID string) bool

	GitPanelRenderBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, fadeContent bool, paneW float32)
	GitPanelRefreshPane(blockID string, force bool)
	GitPanelInitDiff(blockID, sid, root, base string)
	GitPanelToggleSoftWrap(blockID string)
	GitPanelSoftWrap(blockID string) bool
	GitSummary(sid, root, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string)

	DestroyPanelSelection(blockID string)
	AttachPanelSelectable(c *ui.Context, rpID string, source kit.TextSelectionSource, col ui.Element)
	RenderPanelSelectionOverlay(c *ui.Context, host ui.Element, opts PanelSelectionOverlayOpts)

	WireSupportsEngine(engine string) bool
	WireFetchTrace(sessionID string, force bool)
	WireRenderBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, fadeContent bool, paneW float32)
	CloseWireInspectorBlock(blk *kit.UIBlock)

	TerminalRenderBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, fadeContent bool)
	TerminalBlockTitle(tx locales.Messages, blk *kit.UIBlock) string
	TerminalLiveCwd(blk *kit.UIBlock) string
	TerminalHasUnreadBell(blockID string) bool
	TerminalResolvedShellDark(dark bool) bool
	TerminalClearIcon() kit.IconRef
	InitTerminalBlockDefaults(dst, src *kit.UIBlock)
	TerminalMarkPendingFocus(blockID string, userInitiated bool)
	TerminalOpenFind(blockID string)
	TerminalClearBlock(blockID, termID string)
	TerminalDetachView(blockID string)
	TerminalUpdateAgentSession(blockID, termID, sessionID string)
	TerminalBlurAllViews(c *ui.Context) bool
	TerminalBlockCwd(blk *kit.UIBlock) string
	OpenTerminalTab()
	TerminalStageInput(blockID, cmd string, autoRun, focus bool)

	ThreadDetailsRenderHeaderActions(c *ui.Context, opts TDHeaderActionsOpts)
	ThreadDetailsRenderPopoverSheet(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, anchor ui.Element)
	ThreadDetailsOpenWorkspacePopover(c *ui.Context, blockID, tab string)
	CachedLocalDevServerPorts(chatBlockID string) []int

	ExtDetachSurface(page any) bool
	ExtDestroyPageResources(page any)
	ExtNewPageFromPreview(title, url, browserNodeID string, extPreview any) (newPage any, relPath string)
	ExtNavigateBrowser(page any, rawURL string)
	ExtReloadBrowser(page any)
	ExtPageTitle(page any) string
	ExtResolvedTabTitle(page any, currentTitle string) string
	ExtSamePreview(page, extPreview any) bool
	ExtInlineArtideckRightPanelID(page any) string
	ExtUsesEmbeddedPageChrome(page any) bool
	ExtBrowserRefreshing(page any) bool
	ExtSetPreview(page, extPreview any)
	ExtExtractBrowserInfo(page any) (browserURL string, extPreview any)
	ExtSyncSurfaceTitle(s *RightPanelSurface)
	ExtRenderBrowserSurface(c *ui.Context, pageAny any, opts ExtBrowserRenderOpts) any
	ExtEnabledSidebarActions(serverID string) []RightPanelExtensionAction
	ExtMatchesSidebarAction(page any, pluginID, actionID string) bool
	ExtSidebarActionOf(page any) (pluginID, actionID string, ok bool)
	ExtCreateSidebarActionPage(anchorBlockID, pluginID, actionID string) any
	ExtSurfaceIcon(page any) (kit.IconRef, bool)
	OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool

	SimDevDetachView(devView *any)
	SimDevEnsureLoaded(sid string)
	SimDevPauseOtherViews(surfs []*RightPanelSurface, activeID string)
	SimDevPauseView(devView any)
	SimDevRenderPanelSurface(c *ui.Context, opts SimDevPanelSurfaceOpts)
	SimDevTargetKey(devView any) (key string, has bool)
	SimDevCloneTarget(devView any) any
	SimDevInitUnassignedView(devView *any, presentation string)
	SimDevTargetKeyFromRef(target any) string
	SimDevTargetName(target any) string
	SimDevRefreshDetailAsync(target any, force bool)
	SimDevRefreshDetailFromView(devView any, force bool)
	SimDevNewTargetView(target any, presentation string) any
	SimDevSetTarget(devView *any, target any, presentation string)

	RDOpenHostEmbedded(hostID string, ownerChat *kit.UIBlock, anchorBlockID string) string
	RDCanQuickOpen(chatBlockID string) bool
	RDTooltipForBlock(tx locales.Messages, chatBlockID string) string
	RDIsActiveForBlock(chatBlockID string) bool
	RDOpenForBlock(chatBlockID string)
	RDRenderEmbeddedSurface(c *ui.Context, opts RDEmbeddedSurfaceOpts) bool
	RDEmbeddedTitle(rpID, surfID string) (string, bool)
	RDIsEmbeddedAt(rpID, surfID string) bool
	RDPopOutToWindow()
	RDOnTabActivated(rpID, surfID string)
	RDOnTabDeactivated(rpID, surfID string)
	RDEmbeddedHostArg(rpID, surfID string) string
	RDPauseIfEmbedded(rpID, surfID string)
	RDCloseIfEmbedded(rpID, surfID string, release bool)

	MobilePendingApprovalItems(tx locales.Messages) []kit.MobileApprovalCardItem
	MobileTotalPendingCount() int
	MobileRespondApproval(sessionID, requestID string, decision agentproto.RequestDecision)
	MobileHostCards(tx locales.Messages) []kit.MobileHostCardItem
	MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo
	MobileOpenRemoteDesktopHost(hostID string, viewMode string)
	MobileToggleRemoteDesktopPiP(sessionKey string)
	MobileDisconnectRemoteDesktop(sessionKey string)
	MobileOpenPairHostEntry()
	MobileUserProjects() []agentproto.Project
	MobileVisibleSessions() []agentproto.Session
	MobileServerLabel(serverID string) string
	MobileEngineDisplayLabel(tx locales.Messages, engine string) string
	MobileAvailableEngines(tx locales.Messages, projectID string) []kit.MobileEngineOption
	MobileEnsureEnginesForProject(projectID string)
	MobileOpenSessionInThread(sessionID string)
	MobileCreateCrossDeviceSession(projectID, branch, engine, prompt string, useWorktree bool) string
	MobileSideChatsFor(parentSessionID string) []agentproto.Session
	MobileToggleAppearance(c *ui.Context)
	MobileRenderUsageTab(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32)
	MobileActivateUsageTab()
	MobileDeactivateUsageTab()
	MobileScrollUsageTabToTop(disableMotion bool)
	SessionPinned(sessionID string) bool
	ToggleSessionPin(sessionID string)
	SessionCopyID(sessionID string) string
	RenameSession(sessionID, title string)
	RegenerateSessionTitle(sessionID string)
	RequestArchiveWithCheck(sessionID string)
}

// Controller manages workspace layout chrome, panes, splits, right panel tabs, and responsive navigation.
type Controller struct {
	host Host

	NavA                 CompactPhoneState
	NavB                 CompactOffsetsState
	PhoneShell           PhoneShellState
	SidebarDrag          SidebarDragState
	SplitResize          WorkspaceResizeState
	RightPanels          map[string]*RightPanelPane
	HiddenRightPanels    map[string]*HiddenRightPanel
	ClosedRightPanelTabs map[string][]ClosedRightPanelTab
	RPSubBlockParents    map[string]string
	SessionLayouts       map[string]*kit.SessionPaneLayout
}

type ProjectPickerPopoverOpts struct {
	Theme         *ui.Theme
	Pal           kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	BlockID       string
	CurrentProjID string
	Open          *bool
}

type SideChatHeaderOpts struct {
	Theme      *ui.Theme
	Pal        kit.Palette
	Tx         locales.Messages
	Blk        *kit.UIBlock
	Sess       agentproto.Session
	LeafW      float32
	ActionTone ui.Color
	ShowUnzoom bool
	ShowClose  bool
}

type CreationHeaderStatusPillOpts struct {
	Theme       *ui.Theme
	Pal         kit.Palette
	Met         kit.UIMetrics
	Tx          locales.Messages
	BlockID     string
	PopoverOpen *bool
	Layout      any
}

type PanelSelectionOverlayOpts struct {
	Theme      *ui.Theme
	Pal        kit.Palette
	Tones      kit.AgentTones
	Tx         locales.Messages
	Blk        *kit.UIBlock
	OwnerChat  *kit.UIBlock
	SurfaceKey string
}

type TDHeaderActionsOpts struct {
	Theme        *ui.Theme
	Pal          kit.Palette
	Tx           locales.Messages
	Layout       *kit.WorkspaceLayout
	Win          *kit.WorkspaceWindow
	Blk          *kit.UIBlock
	ActionTone   ui.Color
	ActionGap    float32
	CanClosePane bool
	LeafW        float32
}

type ExtBrowserRenderOpts struct {
	Theme         *ui.Theme
	Pal           kit.Palette
	Tones         kit.AgentTones
	Surf          kit.AgentSurfaceSpec
	Tx            locales.Messages
	SurfID        string
	ServerID      string
	AnchorBlockID string
	HostLabel     string
	DevPorts      []int
	MonoFont      string
	OnSync        func()
}

type SimDevPanelSurfaceOpts struct {
	Theme    *ui.Theme
	Pal      kit.Palette
	Tones    kit.AgentTones
	Surf     kit.AgentSurfaceSpec
	Tx       locales.Messages
	RPID     string
	SurfID   string
	Title    *string
	DevView  *any
	DevMenus *any
	ThreadID string
	AnchorID string
	ServerID string
}

type RDEmbeddedSurfaceOpts struct {
	Pal          kit.Palette
	Tx           locales.Messages
	RPID         string
	SurfID       string
	ContentPaneW float32
	SetTitle     func(string)
	OnClose      func()
}

// New constructs a workspace Controller backed by host.
func New(host Host) *Controller {
	return &Controller{
		host:                 host,
		RightPanels:          make(map[string]*RightPanelPane),
		HiddenRightPanels:    make(map[string]*HiddenRightPanel),
		ClosedRightPanelTabs: make(map[string][]ClosedRightPanelTab),
		RPSubBlockParents:    make(map[string]string),
		SessionLayouts:       make(map[string]*kit.SessionPaneLayout),
	}
}
