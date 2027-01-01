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
	// RPKindChat is a chat beside the Tasks page, RPKindTask a task beside a
	// chat, and RPKindLinkTasks what Kong found of the tasks a chat works on.
	RPKindChat      = "chat"
	RPKindTask      = "task"
	RPKindLinkTasks = "link-tasks"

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
	UseWorktree bool
}

// NewMobileTaskBranchState holds transient branch metadata and picker state for the New Cross-Device Task sheet.
type NewMobileTaskBranchState struct {
	ProjectID       string
	Branches        []kongrpc.FSGitBranchItem
	Current         string
	IsRepo          bool
	Loading         bool
	Err             string
	Loaded          bool
	Expanded        bool
	FilterActive    bool
	LastPicked      string
	InputWasFocused bool
	ReqGen          uint64
}

// ResetForProject clears cached branch list and picker state when switching target projects.
func (s *NewMobileTaskBranchState) ResetForProject(projectID string) {
	s.ReqGen++
	s.ProjectID = projectID
	s.Branches = nil
	s.Current = ""
	s.IsRepo = false
	s.Loading = false
	s.Err = ""
	s.Loaded = false
	s.Expanded = false
	s.FilterActive = false
	s.LastPicked = ""
	s.InputWasFocused = false
}

// PhoneShellState holds the phone root tab, modal sheet, and scroll states.
type PhoneShellState struct {
	Tab                    kit.PhoneRootTab
	ActiveModal            kit.PhoneModalKind
	BotsScroll             ui.ScrollState
	TasksScroll            ui.ScrollState
	FlowsScroll            ui.ScrollState
	NewTask                NewMobileTaskDraft
	NewTaskBranches        NewMobileTaskBranchState
	NavAnimating           bool
	leftPanel              string // the workspace the user went back from, by its block
	NewTaskProjectExpanded bool
	// WorkflowsPage has the Tasks tab show its second page: the runs and the
	// Workflows.
	WorkflowsPage bool
	// Way are the screens that led to the one in front, which going back
	// leads to, and slide the change from one to another while it moves.
	// Leading is set while one leads to the next.
	Way     []PhoneStep
	Leading bool
	slide   phoneSlide
	onward  phoneOnward
	after   afterSheet
}

// CompactOffsetsState holds active gesture drag offsets and slide-over inspector tracking state.
type CompactOffsetsState struct {
	CompactSwipePopping       bool
	CompactDrawerOpenOffset   ui.Point
	CompactDrawerCloseOffset  ui.Point
	PhoneRootPopOffset        ui.Point
	CompactPanePopOffset      ui.Point
	PanePop                   PanePopDrag
	CompactSlideOverOffset    ui.Point
	CompactHeaderSwipeOffset  ui.Point
	TouchInputActive          bool
	PlatformDesktopOverride   *bool
	HwSafeBottom              float32
	CompactInspectorDismissed map[string]bool
	CompactInspectorLastFocus map[string]string
	CompactInspectorLastCount map[string]int
}

// SidebarDragState tracks interactive desktop sidebar resize drag.
type SidebarDragState struct {
	SidebarHandle    ui.Handle
	SidebarDragBase  float32
	SidebarStartX    float32
	SidebarLastPtrX  float32
	SidebarDragging  bool
	SidebarTouchDrag bool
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
	PRNumber   int
	// IssueID is the task a task's tab shows.
	IssueID string
	// Follows says that the tab is the chat about what the Workflow page shows,
	// and turns to another with it.
	Follows  bool
	Page     any
	DevView  any
	DevMenus any
}

// PanePopDrag is the swipe back from a pane opened over another on the phone,
// as it is in this frame: how far it has gone, and whether the pane has left.
type PanePopDrag struct {
	X    float32
	Left bool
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
	Draft          string
	Attachments    []string
	Media          []agentproto.MediaInput
	SelectedSkills []agentproto.SkillInput
	Mentions       []agentproto.MentionInput
	// The composer's own picks, agent included.
	EngineOverride           string
	ModelOverride            string
	EffortOverride           string
	ServiceTierOverride      string
	SandboxOverride          string
	ContextWindowOverride    string
	AlwaysThinkingOverride   *bool
	UltracodeOverride        *bool
	ProviderInstanceOverride string
}

// ClosedRightPanelTab records closed right-panel tab metadata for Cmd+Shift+T reopen.
type ClosedRightPanelTab struct {
	Kind       string
	Title      string
	Arg        string
	FilePath   string
	PRNumber   int
	BrowserURL string
	Device     any
	DraftSide  *ClosedSideChatDraftSnapshot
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
	ReserveTitleBarLft  bool
	ReserveTitleBarRgt  bool
	ShowSidebarToggle   bool
	TitleRoom           float32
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
	SidesHost
	BotsHost
	TasksHost
	SchedulesHost
	WorkflowsHost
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
	CloseMobileBrowser()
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
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error

	FindProject(id string) (agentproto.Project, bool)
	MatchProjectByRoot(serverID, rootPath string) (agentproto.Project, bool)
	FindSession(id string) (agentproto.Session, bool)
	SessionActivity(sessionID string) (running, unread bool)
	DefaultProject() (agentproto.Project, bool)
	PaneProject(blk *kit.UIBlock) (agentproto.Project, bool)
	// RoomTitle is the title of the room a chat block shows.
	RoomTitle(roomKey string) string
	// RoomPhoneStatus, RoomPhoneActions and RoomShowDetails give the phone's
	// header what a room's own bar holds elsewhere.
	RoomPhoneStatus(tx locales.Messages, roomKey string) string
	RoomPhoneActions(tx locales.Messages, blockID, roomKey string) (items, last []kit.ActionSheetItem)
	RoomShowDetails(blockID, roomKey string)
	PaneTargetProjectID(blockID string) string
	// BlockFilesServerID returns the computer with the folder a pane is about.
	BlockFilesServerID(blk *kit.UIBlock) string
	HasChatPane(blockID string) bool
	ChatPaneDraftState(blockID string) (snap ClosedSideChatDraftSnapshot, creating bool)
	RestoreChatPaneDraftState(blockID string, snap ClosedSideChatDraftSnapshot)
	ChatPaneUIState(blockID string) (composerFocused, wsPopoverOpen, tdBlocking, rpOverlayBlocking bool, creationPopoverOpen *bool)
	SessionTurnDiffNonEmpty(sessionID string) bool
	FocusChatComposer(blockID string)
	BlurChatInputs(c *ui.Context) bool
	ParkAndSavePaneDraft(blk *kit.UIBlock)
	SwitchBlockSession(blk *kit.UIBlock, sessionID string)
	BindWorkspaceSession(sessionID, preferredBlockID string)
	RenderWorkbenchSessionSwitcher(c *ui.Context, anchor ui.Element, opts WorkbenchSessionSwitcherOpts)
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
	RenderAgentChatBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, fadeContent bool, paneW float32)

	RootCompanionParentID(sessionID string) string
	PruneSideChatTabs(blockID string) bool
	SideChatDisabledReason(tx locales.Messages, chatBlockID string) string
	SideChatAttentionKind(sessionID string) string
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
	RenderExplorerBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, fadeContent bool, paneW float32)
	ExplorerRoot(blockID string) string
	ExplorerServerID(blockID string) string
	RefreshExplorerPane(blockID string)
	OpenExplorerInWorkspace(blockID, rootPath string)
	OpenPreviewTarget(blockID string, target kit.FilePreviewTarget, projectRoot string)
	DetachPreviewMedia(blockID string)

	GitPanelRenderBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, fadeContent bool, paneW float32)
	GitPanelRefreshPane(blockID string, force bool)
	GitPanelInitDiff(blockID, sid, root, base string)
	GitPanelToggleSoftWrap(blockID string)
	GitPanelSoftWrap(blockID string) bool
	GitSummary(sid, root, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string)
	LastGitSummary(sid, root, baseRef string) kongrpc.FSGitSummaryOutput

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
	TerminalClearIcon() kit.IconRef
	InitTerminalBlockDefaults(dst, src *kit.UIBlock)
	// InitTerminalBlockOn starts the terminal in the home folder of a computer
	// other than the one with the project.
	InitTerminalBlockOn(blk *kit.UIBlock, serverID string)
	TerminalMarkPendingFocus(blockID string, userInitiated bool)
	TerminalOpenFind(blockID string)
	TerminalClearBlock(blockID, termID string)
	TerminalDetachView(blockID string)
	TerminalUpdateAgentSession(blockID, termID, sessionID string)
	TerminalBlurAllViews(c *ui.Context) bool
	TerminalBlockCwd(blk *kit.UIBlock) string
	TerminalStageInput(blockID, cmd string, autoRun, focus bool)

	ThreadDetailsRenderHeaderActions(c *ui.Context, opts TDHeaderActionsOpts)
	ThreadDetailsRenderPopoverSheet(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, anchor ui.Element)
	ThreadDetailsOpenWorkspacePopover(c *ui.Context, blockID, tab string)
	CachedLocalDevServerPorts(chatBlockID string) []int

	BrowserNewPage(title, url, nodeID string) any
	BrowserDestroyPage(page any)
	BrowserNavigate(page any, rawURL string)
	BrowserPageTitle(page any) string
	BrowserPageURL(page any) string
	// BrowserPageStreams reports whether page is a picture from another
	// computer, which takes the finger's drags.
	BrowserPageStreams(page any) bool
	BrowserRenderPanel(c *ui.Context, page any, opts BrowserRenderOpts) any
	BrowserFocusAddress(page any)
	BrowserReloadPage(page any)
	BrowserHandleFindShortcut(page any, op string) bool
	BrowserFindOpen(page any) bool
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
	RDCanOpenHost(hostID string) bool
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
	// MobileWaitingCount is how much waits for the user.
	MobileWaitingCount(c *ui.Context) int
	// MobileSessionsFilter and MobileTasksFilter are the filter buttons of their
	// tabs. MobileRenderSessionsScope names what the first one leaves.
	MobileSessionsFilter(c *ui.Context, t *ui.Theme, p kit.Palette) kit.PhoneTopBarUtilityItem
	MobileRenderSessionsScope(c *ui.Context, t *ui.Theme, p kit.Palette)
	MobileTasksFilter(c *ui.Context, t *ui.Theme, p kit.Palette) kit.PhoneTopBarUtilityItem
	MobileRespondApproval(sessionID, requestID string, decision agentproto.RequestDecision)
	MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo
	MobileOpenRemoteDesktopHost(hostID string)
	MobileToggleRemoteDesktopPiP(sessionKey string)
	MobileDisconnectRemoteDesktop(sessionKey string)
	MobileUserProjects() []agentproto.Project
	MobileRefreshControl() *ui.RefreshState
	MobileTriggerRefresh()
	MobileServerLabel(serverID string) string
	SessionDevices(tx locales.Messages, sess agentproto.Session) kit.SessionDevices
	MobileEngineDisplayLabel(tx locales.Messages, engine string) string
	MobileEnsureEnginesForProject(projectID string)
	MobileProjectBranch(proj agentproto.Project) (string, bool)
	MobileFetchProjectBranches(proj agentproto.Project, onDone func(kongrpc.FSGitBranchesOutput, error))
	MobileOpenSessionInThread(sessionID string)
	MobileCreateCrossDeviceSession(projectID, branch string, useWorktree bool) string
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
	SetSessionSettled(sessionID string, settled bool)
	SetSessionUnread(sessionID string, unread bool)
}

// Controller manages workspace layout chrome, panes, splits, right panel tabs, and responsive navigation.
type Controller struct {
	host Host

	NavA        CompactPhoneState
	NavB        CompactOffsetsState
	PhoneShell  PhoneShellState
	SidebarDrag SidebarDragState
	SplitResize WorkspaceResizeState
	// sidePeek is whether the folded column shows for a moment, peekDone that a
	// side was picked in it, and peekSide the side it opened on.
	sidePeek, peekDone   bool
	peekSide             string
	RightPanels          map[string]*RightPanelPane
	HiddenRightPanels    map[string]*HiddenRightPanel
	ClosedRightPanelTabs map[string][]ClosedRightPanelTab
	RPSubBlockParents    map[string]string
	SessionLayouts       map[string]*kit.SessionPaneLayout
	Workbenches          map[string]*StandaloneWorkbenchState
	WorkbenchOrder       []string
	ActiveWorkbenchKey   map[string]string
	ParkedPrimaryChats   map[string]*parkedPrimaryWin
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

type WorkbenchSessionSwitcherOpts struct {
	Theme    *ui.Theme
	Pal      kit.Palette
	Tones    kit.AgentTones
	Tx       locales.Messages
	BlockID  string
	ServerID string
	RootPath string
	ProjID   string
	SessID   string
	Open     *bool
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

type BrowserRenderOpts struct {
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
	PaneWidth     float32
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
