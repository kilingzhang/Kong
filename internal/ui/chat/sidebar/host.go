package sidebar

import (
	"iter"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	HeaderHeight float32 = 30
	RowHeight    float32 = 26
)

// RemoteHostInfo describes a configured remote server host and its live connectivity.
type RemoteHostInfo struct {
	ID               string
	Label            string
	Disabled         bool
	Connected        bool
	Connecting       bool
	PresenceState    kongproto.NodePresenceState
	ConfirmedOffline bool
}

// TerminalEntry describes one live or stashed workspace terminal available to the quick palette.
type TerminalEntry struct {
	WindowID         string
	BlockID          string
	TerminalID       string
	AgentSessionID   string
	ProjectID        string
	DraftChatBlockID string
	StashKey         string
	Title            string
	LiveCwd          string
	Exited           bool
	Active           bool
}

// PaletteChatBlockInfo captures the resolved active chat block actions available in the palette.
type PaletteChatBlockInfo struct {
	BlockID           string
	SessionID         string
	HasProjectRoot    bool
	RemoteDesktopHost string
	CanStartSideChat  bool
}

// PaletteWorkspaceState holds read-only layout/block context needed to build the quick palette.
type PaletteWorkspaceState struct {
	WindowCount      int
	BlockCount       int
	ActiveWindowID   string
	ActiveBlockID    string
	HasActiveSession bool
	ActiveSession    agentproto.Session
	ActiveTerminalID string
	ActiveTermBlkID  string
	ActiveChat       *PaletteChatBlockInfo
	Terminals        []TerminalEntry
}

// SessionViewInfo summarizes per-session client view state needed by sidebar shelves/rows.
type SessionViewInfo struct {
	PendingRequests  int
	PendingApprovals int
	Goal             *agentproto.GoalState
}

// ConnectionsIndicator summarizes connection link health for the sidebar monitor button.
type ConnectionsIndicator struct {
	Visible   bool
	AnyRelay  bool
	AnyOnline bool
}

// RetryModelOption represents an alternate engine/model option offered in Decision Deck.
type RetryModelOption struct {
	Engine string
	Model  string
	Label  string
}

// QuickRespondRequest carries an inline approval or denial response submitted from Hover Card, Decision Deck, or Tray.
type QuickRespondRequest struct {
	SessionID          string
	RequestID          string
	Action             string
	RememberForProject bool
	RulePattern        string
	SteerNote          string
}

// SessionSelectionDisplay describes the effective agent/model/effort shown for a session
// in sidebar surfaces, reflecting persisted selection and any staged composer overrides.
type SessionSelectionDisplay struct {
	Engine     string
	ModelLabel string
	Effort     string
}

// SessionPreview summarizes in-memory live progress or latest reply for the sidebar hover card and Decision Deck.
type SessionPreview struct {
	StatusKind  string // "pending" | "stalled" | "running" | "error" | "plan_ready" | "idle"
	StatusTitle string
	Snippet     string
	// SnippetMarkdown is the Markdown source behind Snippet when Snippet is a
	// reply, for surfaces that render it as the transcript does. It is empty
	// for a command, an error, or other plain text, which those surfaces show
	// as text.
	SnippetMarkdown    string
	ChangedFiles       int
	AddedLines         int
	DeletedLines       int
	TestStatus         string // "" | "passed" | "failed"
	RiskLevel          agentproto.ApprovalRiskLevel
	RiskReason         string
	PendingRequestID   string
	PendingRulePattern string
	CanQuickApprove    bool
	CanRememberRule    bool
	CanRetry           bool
	CanSettle          bool
}

// SessionTitleMarkdownOpts describes one agent-authored session title.
type SessionTitleMarkdownOpts struct {
	Theme      *ui.Theme
	Session    agentproto.Session
	Source     string
	FontSize   float32
	FontWeight int
	MaxLines   int
	TextColor  ui.Color
}

// BotSourceInfo describes the Bot that started a work session shown in the Sessions sidebar.
type BotSourceInfo struct {
	Name string
	Face kit.BotFace
}

// Host supplies application services, stores, and cross-subsystem actions to the sidebar and palette package.
type Host interface {
	PulseHost
	Tx(c *ui.Context) locales.Messages
	EffectiveLocale(c *ui.Context) string
	IsDesktopPlatform() bool
	UseTouchUI(c *ui.Context) bool
	UsesPhoneSessionRoot() bool
	PhoneBottomDockActive() bool
	PhoneWorkspace() bool
	TouchControlSize(c *ui.Context, desktop float32) float32
	TouchHapticLight(c *ui.Context)
	TouchHapticSelection(c *ui.Context)
	Material() int
	SetMaterial(material int)
	Motion() int
	Viewport() kit.ViewportProfile
	EffectiveSidebarWidth(winW float32) float32
	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	RuntimeReady() bool
	CompactSidebarOpen() bool
	SetCompactSidebarOpen(open bool)
	SetPreferencesScheme(scheme int)
	PreferencesChanged()

	IndexRevision() uint64
	IndexMutationSeq() uint64
	GatewayStateRev() uint64
	PendingRequestsRev() uint64
	IndexProjects() []agentproto.Project
	IndexSessions() []agentproto.Session
	IndexArchivedSessions() []agentproto.Session
	// SessionRows says which chats have a row, and in whose row the others are.
	SessionRows() *agentproto.SessionRows
	SessionViewInfo(sessionID string) SessionViewInfo
	SessionPreviewInfo(sessionID string) SessionPreview
	// RenderSessionPreviewMarkdown renders the Markdown source of a session's
	// latest reply as the chat transcript renders replies, in textColor and cut
	// to maxLines of its text.
	RenderSessionPreviewMarkdown(c *ui.Context, t *ui.Theme, sess agentproto.Session, src string, maxLines int, textColor ui.Color) ui.Element
	// RenderSessionTitleMarkdown renders a session title through the transcript
	// Markdown pipeline at the title's own size and weight.
	RenderSessionTitleMarkdown(c *ui.Context, opts SessionTitleMarkdownOpts) ui.Element
	ConfirmedOfflineRemoteHostsHash() uint64
	FindProject(id string) (agentproto.Project, bool)
	FindSession(id string) (agentproto.Session, bool)
	UserProjects() []agentproto.Project
	CreationModeEnabled() bool
	FilteredProjects(query string) []agentproto.Project
	ScopedFilterProjects() []agentproto.Project
	MatchingSessions(query string) []agentproto.Session
	SessionMatchesQuery(sess agentproto.Session, proj agentproto.Project, q string) bool
	SessionSearchScope() agentproto.SessionSearchScope
	CycleSessionSearchScope(query string, composing bool) agentproto.SessionSearchScope
	// SessionSearchOpenedBy says whose chats the search is for, and
	// SearchedSessions are those it looks at, or the ones in the archive.
	SessionSearchOpenedBy() string
	CycleSessionSearchOpenedBy(query string) string
	SearchedSessions(archived bool) iter.Seq[*agentproto.Session]
	// SessionOwnerName names what a chat works for, empty for the user's own.
	SessionOwnerName(tx locales.Messages, sess agentproto.Session) string
	SessionSearchSemanticEnabled() bool
	SessionSearchSemanticAvailable() bool
	ToggleSessionSearchSemantic(query string) bool
	SessionSearchQueryChanged(query string, composing bool)
	SessionSearchWarmUp()
	SessionSearchHit(query, sessionID string) (agentproto.SessionSearchHit, bool)
	SessionSearchSessions(query string) []agentproto.Session
	SessionSearchRev() uint64
	// PaletteTasks lists the tasks that a search finds, and TasksRev changes when
	// it may find others.
	PaletteTasks(query string, limit int) []PaletteTask
	TasksRev() uint64
	OpenTask(id string)
	SessionSearchBusy() bool
	SessionSearchNotice() string
	IsMachineInScope(serverID string) bool
	IsSessionInScope(sess agentproto.Session) bool
	SingleMachineFilterID() string
	ClearMachineFilter()
	ToggleMachineFilter(serverID string)
	ClearProjectFilter()
	ToggleProjectFilter(projectID string)
	SetSingleProjectFilter(projectID string)
	ClearSidebarFilters()
	PinnedSessionMoveBounds(sessionID string) (canUp, canDown bool)
	CachedGitBranchForProject(proj agentproto.Project) (string, bool)
	ActiveGitBranchForProject(proj agentproto.Project) (string, bool)
	GitBranchCacheRev() uint64
	SyncPending(c *ui.Context, projectID string) bool
	EngineDisplayLabel(tx locales.Messages, engine string) string
	EffectiveSessionEngine(sess agentproto.Session) string
	SessionSelectionDisplay(tx locales.Messages, sess agentproto.Session) SessionSelectionDisplay
	SessionTitleText(title string) string
	TitleRegenBlockedReason(tx locales.Messages, sess agentproto.Session) string
	IsUntouchedEmptySession(sess agentproto.Session) bool
	SessionCopyID(sess agentproto.Session) string
	FormatTurnStallText(tx locales.Messages, now time.Time, stall *agentproto.SessionStallState) string
	BuildSessionReference(sess agentproto.Session, projectName string) any
	ResolveSessionDragTarget(rawID, serverOrHostID string) string
	SidebarSessionGroups() map[string]string
	// SidebarRooms lists the rooms to show, each with its members' sessions.
	SidebarRooms() []RoomRow
	// RoomsRev changes whenever a room changes.
	RoomsRev() uint64
	OpenRoom(roomKey string)
	// DeleteRoom and EndRoom open a room and ask whether to delete or end it.
	DeleteRoom(roomKey string)
	EndRoom(roomKey string)
	SetSidebarSessionGroup(childSessionID, parentSessionID string)

	HasRemoteHosts() bool
	HasIngressGatewayTarget() bool
	IngressPresenceState() kongproto.NodePresenceState
	LocalServerConnected() bool
	LocalServerConnecting() bool
	ServerLabel(serverID string) string
	SessionDevices(tx locales.Messages, sess agentproto.Session) kit.SessionDevices
	RemoteHosts() []RemoteHostInfo
	IsRemoteHostConfirmedOffline(serverID string) bool
	// DeviceSummary is one of the user's devices by the server ID requests
	// go to; false when it is not one of them.
	DeviceSummary(tx locales.Messages, p kit.Palette, serverID string) (kit.DeviceSummary, bool)

	ActiveSidebarSessionID() string
	PaletteCacheKey() (windowCount, blockCount int, activeWinID, activeBlkID, activeSessID string)
	PaletteWorkspaceState() PaletteWorkspaceState
	SplitFocusedBlock(blockID, direction string)
	SwapWithNextBlock(blockID string)
	FocusTerminalBlock(entry TerminalEntry)
	OpenTerminal(mode, direction string)
	TerminalFind(blockID string)
	TerminalClear(blockID, termID string)
	TerminalRestart(blockID string)
	OpenExplorerPath(rootPath string)
	CreateSession(projectID, targetBlockID string)
	SelectProjectForPane(blockID, projectID string)
	OpenProjectPicker(targetBlockID string)
	OpenRemoteProjectPicker(serverID, targetBlockID string)
	RemoveProject(projectID string)
	ToggleProjectPin(projectID string)
	SetRememberedNewSessionProjectID(projectID string)
	// ProjectUsedAt is when the user last picked each project or sent a
	// message in it on this device, in Unix milliseconds. Read only.
	ProjectUsedAt() map[string]int64
	BindActivePaneToSession(sessionID string)
	OpenSessionFromSearch(sessionID string)
	EnterPhoneThreadView()
	RenameSession(sessionID, title string)
	RegenerateSessionTitle(sessionID string)
	ForkSession(sessionID, title string)
	RequestArchiveWithCheck(sessionID string)
	MovePinnedSession(sessionID string, delta int)
	SetSessionPinned(sessionID string, pinned bool)
	ToggleSessionPin(sessionID string)
	BotSourceForSession(sess agentproto.Session) (BotSourceInfo, bool)
	SetSessionShowInSessions(sessionID string, show bool)
	SetSessionSettled(sessionID string, settled bool)
	ToggleSessionSettled(sessionID string)
	BatchSettleSessions(sessionIDs []string)
	SetSessionUnread(sessionID string, unread bool)
	ToggleSessionUnread(sessionID string)
	RespondPendingQuick(req QuickRespondRequest)
	RetrySessionQuick(sessionID, engine, model, prompt string)
	SendQuickReply(sessionID, prompt string)
	AlternateModelsForSession(sess agentproto.Session) []RetryModelOption
	RemoveProjectApprovalRule(projectID, ruleID string)
	TriggerShortcutNewSession()
	TriggerSidebarPullRefresh()
	CanOpenInLocalHostShell(serverID string) bool

	ToggleSidebar()
	ToggleWorkspaceRightPanel(blockID string)
	ToggleWorkspaceTerminalSplit(blockID string)
	StepContentWidth(delta float64)
	ExecuteShortcut(id string) bool
	ShortcutDisplayFor(id string) string
	OpenSettings()
	OpenAppearanceTypographySettings()
	OpenUsageModal()
	UsageOpen() bool
	ConnectionsMonitorIndicator() ConnectionsIndicator
	// RenderDevicesStatusPopover is the status button's list of the
	// user's devices.
	RenderDevicesStatusPopover(c *ui.Context, p kit.Palette, anchor ui.Element, open *bool)
	OpenScheduledTasks()
	OpenCreationSession(forceNew bool)
	OpenCreationWorkshop()
	DrainCreationMain()
	OpenRemoteDesktop(chatID string)
	ResidentRemoteDesktops() []ResidentRemoteDesktopItem
	FocusRemoteDesktopSession(key string)
	ToggleRemoteDesktopPiP(key string)
	DisconnectRemoteDesktopSession(key string)
	OpenWorkbenches() []WorkbenchEntry
	FocusWorkbench(key string)
	CloseWorkbench(key string)
	OpenDirWorkbench(serverID, rootPath, initialKind string)
	OpenHostWorkbench(serverID, initialKind string)
	OpenFolderForWorkbench(serverID string)
	ConnectedRemoteHostsForWorkbench() []WorkbenchHostChoice
	OpenWorkspaceGitAction(c *ui.Context, chatID, action string)
	OpenWorkspaceBranchPopover(c *ui.Context, chatID string)
	StartSideChat(chatID string)
	ShowActionBlockedToast(title, reason string)
	QueueToast(kind, title, detail string)
	ReopenOnboarding()
	StartScreensaver()
	RenderSidebarUpdateButton(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages)
	OpenFeedbackDialog(hasPendingCrash bool)
	FeedbackState() (open bool, hasPendingCrash bool)
	AttachAdaptiveContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items []kit.ActionSheetItem)
	AttachAdaptiveContextMenuLazy(c *ui.Context, p kit.Palette, el ui.Element, key, title string, build func() []kit.ActionSheetItem)
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool

	// OpenBotApps opens the apps Bots use.
	OpenBotApps()
}

// Controller manages the sidebar session list, project filter, project picker, and quick palette.
type Controller struct {
	h                 Host
	search            *SearchState
	shelves           *ShelfState
	palette           *PaletteState
	searchQuery       *string
	settleReadConfirm SettleReadConfirmState
	// rooms are the rooms the sidebar shows this frame, by key.
	rooms          map[string]RoomRow
	recentProjects recentProjectOrder
}

// New constructs a Controller sharing search, shelf, and palette state owned by the app.
func New(h Host, search *SearchState, shelves *ShelfState, palette *PaletteState, searchQuery *string) *Controller {
	return &Controller{
		h:           h,
		search:      search,
		shelves:     shelves,
		palette:     palette,
		searchQuery: searchQuery,
	}
}
