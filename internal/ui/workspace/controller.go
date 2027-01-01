package workspace

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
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

	MainWindowMinWidth    = 360
	SidebarWidthRatioMax  = 0.30
	SidebarWidthFloor     = 200
	DefaultTitleBarHeight = 36
	MainTrafficLightX     = 12
	MainTrafficLightY     = 14
)

// CompactPhoneState is which parts of the window show where it is narrow, or a
// phone's.
type CompactPhoneState struct {
	PhoneWorkspace     bool
	PhoneOnSessionList bool
	CompactWorkspace   bool
	CompactSidebarOpen bool
}

// NewMobileTaskDraft holds transient form inputs for the phone New Cross-Device Task sheet.
type NewMobileTaskDraft struct {
	ProjectID   string
	Branch      string
	UseWorktree bool
}

// NewMobileTaskBranchState holds transient branch metadata and picker state for the New Cross-Device Task sheet.
type NewMobileTaskBranchState struct {
	ProjectID    string
	Branches     []kongrpc.FSGitBranchItem
	Current      string
	IsRepo       bool
	Loading      bool
	Err          string
	Loaded       bool
	Expanded     bool
	FilterActive bool
	LastPicked   string
	ReqGen       uint64
}

// ResetForProject clears cached branch list and picker state when switching target projects.
func (b *NewMobileTaskBranchState) ResetForProject(projectID string) {
	*b = NewMobileTaskBranchState{ProjectID: projectID, ReqGen: b.ReqGen + 1}
}

// PhoneShellState is where the phone's shell stands: the tab of its home, the
// screens over it, and the sheet that is open.
type PhoneShellState struct {
	Tab                    kit.PhoneRootTab
	ActiveModal            kit.PhoneModalKind
	BotsScroll             ui.ScrollState
	TasksScroll            ui.ScrollState
	FlowsScroll            ui.ScrollState
	NewTask                NewMobileTaskDraft
	NewTaskBranches        NewMobileTaskBranchState
	NewTaskProjectExpanded bool
	// WorkflowsPage has the Tasks tab show its second page: the runs and the
	// Workflows.
	WorkflowsPage bool
	// Way are the screens that led to the one in front, which going back
	// leads to. Leading is set while one leads to the next, and slide is the
	// screen the last change came from, until it is drawn.
	Way     []PhoneStep
	Leading bool
	slide   PhoneScreen
	// leftPanel is the workspace the user went back from, by its block.
	leftPanel string
	after     afterSheet
	rename    phoneRename
}

// CompactOffsetsState is what the narrow window's panes follow: the fingers on
// them, and which panes over others the user has put away.
type CompactOffsetsState struct {
	TouchInputActive          bool
	PlatformDesktopOverride   *bool
	HwSafeBottom              float32
	CompactInspectorDismissed map[string]bool
	CompactInspectorLastFocus map[string]string
	CompactInspectorLastCount map[string]int
	// paneAside is how much of a pane over another shows, while a finger moves
	// it, and paneSwept that the finger has taken it all the way.
	paneAside ui.Signal[float32]
	paneSwept bool
	swipe     trackpadSwipe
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

// RightPanelPane owns tabs, launcher highlight state, and cached Git PR state for a right panel block.
type RightPanelPane struct {
	Surfaces            []*RightPanelSurface
	ActiveSurfaceID     string
	RevealSurfaceID     string
	AddMenuOpen         bool
	AddMenuHighlightIdx int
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
	Material() int
	Density() int
	Collapsed() bool
	SetCollapsed(collapsed bool)
	SidebarWidth() float32
	SetSidebarWidth(width float32)
	PreferencesChanged()
	MonoFontFamily() string
	MainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected s.Color)
	AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	SidebarEdgeColor(dark bool, p kit.Palette) (s.Color, float32)
	SplitDividerColor(dark bool, p kit.Palette) s.Color

	Window() *mygo.Window
	SetWindow(w *mygo.Window)
	SetFullScreen(fs bool)
	SetWindowMinimized(min bool)
	SetWindowUnfocused(unfocused bool)
	SetBackgrounded(bg bool)
	AppliedVibrancy() mygo.Vibrancy
	SetAppliedVibrancy(v mygo.Vibrancy)
	ConfigureWindowChrome(w *mygo.Window, onExitFullScreen func()) error
	MainView()
	Tx() locales.Messages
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
	SidebarListScrollY() float32
	ScrollSidebarListToTop()

	RecordWorkspaceNav()
	CanNavigateHistory(dir int) bool
	// HandleContentHistoryGesture takes a swipe of two fingers over the content,
	// which goes back or forward.
	HandleContentHistoryGesture(ev ui.ScrollEvent) bool
	HistorySwipeOverlay(p kit.Palette)
	// TrackLayoutGuide has the layout guides show the edges of el under a name,
	// for as long as el shows.
	TrackLayoutGuide(label func() string, el ui.Element)
	SelectedProjectID() string
	AnySessionRunning() bool
	RenderSidebarBody(p kit.Palette, top func() float32)
	OpenQuickPalette(preferCommands bool)
	RenderProjectPickerPopover(anchor ui.Element, opts ProjectPickerPopoverOpts)
	OpenSettings()
	ShortcutDisplayFor(id string) string
	TriggerShortcutNewSession()
	ShowActionBlockedToast(title, reason string)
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
	BlurChatInputs() bool
	ParkAndSavePaneDraft(blk *kit.UIBlock)
	SwitchBlockSession(blk *kit.UIBlock, sessionID string)
	BindWorkspaceSession(sessionID, preferredBlockID string)
	RenderWorkbenchSessionSwitcher(anchor ui.Element, opts WorkbenchSessionSwitcherOpts)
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
	RenderAgentChatBlock(t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, paneW func() float32)

	RootCompanionParentID(sessionID string) string
	PruneSideChatTabs(blockID string) bool
	SideChatDisabledReason(tx locales.Messages, chatBlockID string) string
	SideChatAttentionKind(sessionID string) string
	StartSideChat(chatBlockID, arg string)
	DraftSideChatPreviewSession(blockID string) (agentproto.Session, bool)
	RenderSideChatHeader(opts SideChatHeaderOpts)
	FormatSubagentSessionTitle(sess agentproto.Session) string
	SubagentProviderIcon(sess agentproto.Session) kit.IconRef

	CreationModeEnabled() bool
	CreationVirtualProjectID() string
	CreationHeaderState(width float32, showActions, alone bool) kit.CreationHeader
	RenderCreationHeaderStatusPill(opts CreationHeaderStatusPillOpts)
	RenderCreationHeaderActions(t *ui.Theme, p kit.Palette, m kit.UIMetrics, tx locales.Messages, blockID string, layout kit.CreationHeader)
	OpenCreationSession()
	OpenCreationWorkshop()

	RenderFilePreviewBlock(t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, paneW func() float32)
	RenderExplorerBlock(t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, paneW func() float32)
	OpenExplorerInWorkspace(blockID, rootPath string)
	OpenPreviewTarget(blockID string, target kit.FilePreviewTarget, projectRoot string)
	DetachPreviewMedia(blockID string)

	GitPanelRenderBlock(t *ui.Theme, p kit.Palette, blockID string, paneW func() float32)
	GitPanelRefreshPane(blockID string, force bool)
	GitPanelInitDiff(blockID, sid, root, base string)
	GitPanelToggleSoftWrap(blockID string)
	GitPanelSoftWrap(blockID string) bool
	GitSummary(sid, root, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string)
	LastGitSummary(sid, root, baseRef string) kongrpc.FSGitSummaryOutput

	DestroyPanelSelection(blockID string)
	AttachPanelSelectable(rpID string, source kit.TextSelectionSource, col ui.Element)
	RenderPanelSelectionOverlay(host ui.Element, opts PanelSelectionOverlayOpts)

	WireSupportsEngine(engine string) bool
	WireFetchTrace(sessionID string, force bool)
	WireRenderBlock(t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, paneW func() float32)

	CloseWireInspectorBlock(blk *kit.UIBlock)

	TerminalRenderBlock(p kit.Palette, blk *kit.UIBlock)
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
	TerminalBlurAllViews() bool
	TerminalBlockCwd(blk *kit.UIBlock) string
	TerminalStageInput(blockID, cmd string, autoRun, focus bool)

	ThreadDetailsRenderHeaderActions(opts TDHeaderActionsOpts)
	ThreadDetailsRenderPopoverSheet(t *ui.Theme, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, anchor ui.Element)
	ThreadDetailsOpenWorkspacePopover(blockID, tab string)
	CachedLocalDevServerPorts(chatBlockID string) []int

	BrowserNewPage(title, url, nodeID string) any
	BrowserDestroyPage(page any)
	BrowserNavigate(page any, rawURL string)
	BrowserPageTitle(page any) string
	BrowserPageURL(page any) string
	// BrowserPageStreams reports whether page is a picture from another
	// computer, which takes the finger's drags.
	BrowserPageStreams(page any) bool
	// BrowserRenderPanel draws a page, which it makes when there is none.
	BrowserRenderPanel(page *any, opts BrowserRenderOpts)
	BrowserFocusAddress(page any)
	BrowserReloadPage(page any)
	BrowserHandleFindShortcut(page any, op string) bool
	BrowserFindOpen(page any) bool
	OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool

	SimDevDetachView(devView *any)
	SimDevEnsureLoaded(sid string)
	SimDevPauseOtherViews(surfs []*RightPanelSurface, activeID string)
	SimDevPauseView(devView any)
	SimDevRenderPanelSurface(opts SimDevPanelSurfaceOpts)
	SimDevTargetKey(devView any) (key string, has bool)
	SimDevCloneTarget(devView any) any
	SimDevInitUnassignedView(devView *any, presentation string)
	SimDevTargetKeyFromRef(target any) string
	SimDevTargetName(target any) string
	SimDevRefreshDetailAsync(target any, force bool)
	SimDevNewTargetView(target any, presentation string) any
	SimDevSetTarget(devView *any, target any, presentation string)

	RDOpenHostEmbedded(hostID string, ownerChat *kit.UIBlock, anchorBlockID string) string
	RDCanOpenHost(hostID string) bool
	RDCanQuickOpen(chatBlockID string) bool
	RDTooltipForBlock(tx locales.Messages, chatBlockID string) string
	RDIsActiveForBlock(chatBlockID string) bool
	RDOpenForBlock(chatBlockID string)
	RDRenderEmbeddedSurface(opts RDEmbeddedSurfaceOpts) bool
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
	MobileWaitingCount() int
	// MobileSessionsFilter and MobileTasksFilter are the filter buttons of their
	// tabs. MobileRenderSessionsScope names what the first one leaves.
	MobileSessionsFilter(t *ui.Theme, p kit.Palette) kit.PhoneTopBarUtilityItem
	MobileRenderSessionsScope(t *ui.Theme, p kit.Palette)
	MobileTasksFilter(t *ui.Theme, p kit.Palette) kit.PhoneTopBarUtilityItem
	MobileRespondApproval(sessionID, requestID string, decision agentproto.RequestDecision)
	MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo
	MobileOpenRemoteDesktopHost(hostID string)
	MobileToggleRemoteDesktopPiP(sessionKey string)
	MobileDisconnectRemoteDesktop(sessionKey string)
	MobileUserProjects() []agentproto.Project
	// MobileRefreshing is set while the list of chats is fetched anew.
	MobileRefreshing() *bool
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
	MobileToggleAppearance()
	MobileRenderUsageTab(t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32)
	MobileActivateUsageTab()
	MobileDeactivateUsageTab()
	MobileScrollUsageTabToTop()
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

	NavA                 CompactPhoneState
	NavB                 CompactOffsetsState
	PhoneShell           PhoneShellState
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
	Pal           kit.Palette
	BlockID       string
	Open          *ui.Signal[bool]
	CurrentProjID func() string
	// Pick is told what the user picked: a project's id, or one of the lines
	// that add one.
	Pick func(value string)
}

// WorkbenchChats says which folder's chats the switcher lists, and the one that
// shows.
type WorkbenchChats struct {
	ServerID string
	RootPath string
	ProjID   string
	SessID   string
}

type WorkbenchSessionSwitcherOpts struct {
	Theme   *ui.Theme
	Pal     kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
	Open    *ui.Signal[bool]
	Now     func() WorkbenchChats
}

type SideChatHeaderOpts struct {
	Theme      *ui.Theme
	Pal        kit.Palette
	Tx         locales.Messages
	Blk        *kit.UIBlock
	Sess       agentproto.Session
	LeafW      func() float32
	ActionTone s.Color
	ShowUnzoom func() bool
	ShowClose  bool
}

type CreationHeaderStatusPillOpts struct {
	Theme       *ui.Theme
	Pal         kit.Palette
	Tx          locales.Messages
	BlockID     string
	PopoverOpen *bool
	Layout      func() kit.CreationHeader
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
	ActionTone   s.Color
	ActionGap    func() float32
	CanClosePane func() bool
	LeafW        func() float32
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
	HostLabel     func() string
	DevPorts      func() []int
	MonoFont      func() string
	PaneWidth     func() float32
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
	ContentPaneW func() float32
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
