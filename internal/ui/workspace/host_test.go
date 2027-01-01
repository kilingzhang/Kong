package workspace

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// fakeWorkspaceHost is the app around the frame of the window. What it draws in
// a pane is a colored box with a name.
type fakeWorkspaceHost struct {
	Host

	viewport           kit.ViewportProfile
	layout             *kit.WorkspaceLayout
	sessions           map[string]agentproto.Session
	projects           map[string]agentproto.Project
	projectsList       []agentproto.Project
	selectedProjID     string
	syncedAttach       int
	navRecorded        int
	invalidated        int
	terminalInited     []string
	terminalFocused    []string
	ensuredEngineProj  []string
	projectBranches    map[string]kongrpc.FSGitBranchesOutput
	branchFetchCalls   []string
	threadDetailsCalls []string
	refreshing         bool
	refreshTriggered   int

	material         int
	collapsed        bool
	sidebarWidth     float32
	sideHidden       bool
	creationMode     bool
	overlay          bool // something lies over the window
	waiting          int
	sides            []string
	screen           PhoneScreen
	approvals        []kit.MobileApprovalCardItem
	remoteDesktops   []kit.MobileResidentRDInfo
	botProfile       bool
	pulledProfile    []float32
	streams, finding bool // a page in the browser takes the finger, or has its search open
	composerFocused  bool
	deleted          []string
	blurred          int
	guides           []string
	browserOps       []string
	created          []string
	renamed          []string
	web              map[string]ui.NativeWebView // what a chat shows a page of
	// made counts how often what the app draws in the frame was made anew.
	made map[string]int
}

func newFakeWorkspaceHost() *fakeWorkspaceHost {
	return &fakeWorkspaceHost{
		layout:       kit.NewWorkspaceLayout(),
		sessions:     make(map[string]agentproto.Session),
		projects:     make(map[string]agentproto.Project),
		sidebarWidth: 280,
		material:     1,
		made:         make(map[string]int),
	}
}

// draw stands in for a part of the app.
func (h *fakeWorkspaceHost) draw(name string, color s.Color) ui.Element {
	h.made[name]++
	return ui.Box().Key(name).Label(name).Style(filled, s.Background(color)).Children(func() {
		ui.Text(name).Style(s.Padding(8), s.FontSize(12), s.TextColor(kit.Colors(kit.IsDark()).Text))
	})
}

func (h *fakeWorkspaceHost) Viewport() kit.ViewportProfile      { return h.viewport }
func (h *fakeWorkspaceHost) SetViewport(vp kit.ViewportProfile) { h.viewport = vp }
func (h *fakeWorkspaceHost) Layout() *kit.WorkspaceLayout       { return h.layout }
func (h *fakeWorkspaceHost) SetLayout(wl *kit.WorkspaceLayout)  { h.layout = wl }
func (h *fakeWorkspaceHost) Tx() locales.Messages               { return locales.In("en") }
func (h *fakeWorkspaceHost) SyncAgentAttachments()              { h.syncedAttach++ }
func (h *fakeWorkspaceHost) RecordWorkspaceNav()                { h.navRecorded++ }
func (h *fakeWorkspaceHost) InvalidateAllWindows()              { h.invalidated++ }
func (h *fakeWorkspaceHost) RefreshMain()                       {}
func (h *fakeWorkspaceHost) MarkVisibleActiveSessionRead()      {}
func (h *fakeWorkspaceHost) DeletePaneBlock(id string)          { h.deleted = append(h.deleted, id) }
func (h *fakeWorkspaceHost) Material() int                      { return h.material }
func (h *fakeWorkspaceHost) Density() int                       { return 1 }
func (h *fakeWorkspaceHost) Window() *mygo.Window               { return nil }
func (h *fakeWorkspaceHost) Collapsed() bool                    { return h.collapsed }
func (h *fakeWorkspaceHost) SetCollapsed(on bool)               { h.collapsed = on }
func (h *fakeWorkspaceHost) SidebarWidth() float32              { return h.sidebarWidth }
func (h *fakeWorkspaceHost) SetSidebarWidth(w float32)          { h.sidebarWidth = w }
func (h *fakeWorkspaceHost) PreferencesChanged()                {}
func (h *fakeWorkspaceHost) MonoFontFamily() string             { return "" }
func (h *fakeWorkspaceHost) InterfacePrefs() prefs.InterfacePreferences {
	return prefs.InterfacePreferences{SideColumnHidden: h.sideHidden}
}
func (h *fakeWorkspaceHost) SetSideColumnHidden(on bool) { h.sideHidden = on }
func (h *fakeWorkspaceHost) MainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected s.Color) {
	return kit.MainSurfaces(h.material, true, t, p)
}
func (h *fakeWorkspaceHost) SidebarEdgeColor(dark bool, p kit.Palette) (s.Color, float32) {
	return kit.SidebarEdgeColor(h.material, dark, p)
}
func (h *fakeWorkspaceHost) SplitDividerColor(dark bool, p kit.Palette) s.Color {
	return kit.SplitDividerColor(h.material, dark, p)
}
func (h *fakeWorkspaceHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(h.material, t, p)
}
func (h *fakeWorkspaceHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentTones{Secondary: p.Muted, Tertiary: p.Muted.Alpha(0.7)}
}

func (h *fakeWorkspaceHost) OverlaysBlockingShortcuts() (paletteOpen, anyBlocking bool) {
	return false, h.overlay
}
func (h *fakeWorkspaceHost) OverlaysBlockingNavigation() bool { return h.overlay }
func (h *fakeWorkspaceHost) SidebarToggleShortcut() (ui.Modifiers, ui.Key, bool) {
	return 0, 0, false
}
func (h *fakeWorkspaceHost) ShortcutDisplayFor(string) string                { return "" }
func (h *fakeWorkspaceHost) SidebarListScrollY() float32                     { return 0 }
func (h *fakeWorkspaceHost) ScrollSidebarListToTop()                         {}
func (h *fakeWorkspaceHost) CanNavigateHistory(int) bool                     { return false }
func (h *fakeWorkspaceHost) HandleContentHistoryGesture(ui.ScrollEvent) bool { return false }
func (h *fakeWorkspaceHost) HistorySwipeOverlay(kit.Palette)                 {}
func (h *fakeWorkspaceHost) TrackLayoutGuide(label func() string, _ ui.Element) {
	h.guides = append(h.guides, label())
}
func (h *fakeWorkspaceHost) RenderSidebarBody(kit.Palette, func() float32) {
	h.draw("session list", s.RGB(120, 160, 220))
}
func (h *fakeWorkspaceHost) RenderSideUtilities(kit.Palette) {}
func (h *fakeWorkspaceHost) ShowSide(side string) {
	h.sides = append(h.sides, side)
	h.layout.ShowSessions()
}
func (h *fakeWorkspaceHost) SelectedProjectID() string  { return h.selectedProjID }
func (h *fakeWorkspaceHost) AnySessionRunning() bool    { return false }
func (h *fakeWorkspaceHost) OpenQuickPalette(bool)      {}
func (h *fakeWorkspaceHost) OpenSettings()              {}
func (h *fakeWorkspaceHost) TriggerShortcutNewSession() {}
func (h *fakeWorkspaceHost) RenderProjectPickerPopover(ui.Element, ProjectPickerPopoverOpts) {
}
func (h *fakeWorkspaceHost) RenderWorkbenchSessionSwitcher(ui.Element, WorkbenchSessionSwitcherOpts) {
}

func (h *fakeWorkspaceHost) DefaultProject() (agentproto.Project, bool) {
	return agentproto.Project{}, false
}
func (h *fakeWorkspaceHost) PaneTargetProjectID(string) string   { return "" }
func (h *fakeWorkspaceHost) BindWorkspaceSession(string, string) {}
func (h *fakeWorkspaceHost) FindSession(id string) (agentproto.Session, bool) {
	sess, ok := h.sessions[id]
	return sess, ok
}
func (h *fakeWorkspaceHost) FindProject(id string) (agentproto.Project, bool) {
	p, ok := h.projects[id]
	return p, ok
}
func (h *fakeWorkspaceHost) MatchProjectByRoot(serverID, rootPath string) (agentproto.Project, bool) {
	sid := kit.NormalizeServerID(serverID)
	clean := kit.CleanWorkbenchRoot(sid, rootPath)
	for _, p := range h.projects {
		pSID, _ := kit.SplitServerEntityID(p.ID)
		if kit.NormalizeServerID(pSID) == sid && kit.CleanWorkbenchRoot(sid, p.RootPath) == clean {
			return p, true
		}
	}
	return agentproto.Project{}, false
}
func (h *fakeWorkspaceHost) SessionActivity(string) (bool, bool)             { return false, false }
func (h *fakeWorkspaceHost) RoomTitle(string) string                         { return "" }
func (h *fakeWorkspaceHost) RoomPhoneStatus(locales.Messages, string) string { return "" }
func (h *fakeWorkspaceHost) RoomPhoneActions(locales.Messages, string, string) (items, last []kit.ActionSheetItem) {
	return nil, nil
}
func (h *fakeWorkspaceHost) RoomShowDetails(string, string) {}
func (h *fakeWorkspaceHost) PaneProject(blk *kit.UIBlock) (agentproto.Project, bool) {
	if blk != nil && blk.ProjectID != "" {
		return h.FindProject(blk.ProjectID)
	}
	return agentproto.Project{}, false
}
func (h *fakeWorkspaceHost) BlockFilesServerID(*kit.UIBlock) string { return kit.LocalServerID }
func (h *fakeWorkspaceHost) HasChatPane(string) bool                { return false }
func (h *fakeWorkspaceHost) ChatPaneDraftState(string) (ClosedSideChatDraftSnapshot, bool) {
	return ClosedSideChatDraftSnapshot{}, false
}
func (h *fakeWorkspaceHost) ChatPaneUIState(string) (composerFocused, wsPopoverOpen, tdBlocking, rpOverlayBlocking bool, creationPopoverOpen *bool) {
	return h.composerFocused, false, false, false, nil
}
func (h *fakeWorkspaceHost) SessionTurnDiffNonEmpty(string) bool { return false }
func (h *fakeWorkspaceHost) FocusChatComposer(string)            {}
func (h *fakeWorkspaceHost) BlurChatInputs() bool                { h.blurred++; return false }
func (h *fakeWorkspaceHost) TerminalBlurAllViews() bool          { return false }
func (h *fakeWorkspaceHost) ParkAndSavePaneDraft(*kit.UIBlock)   {}
func (h *fakeWorkspaceHost) RenderAgentChatBlock(_ *ui.Theme, _ kit.Palette, _ kit.UIMetrics, blk *kit.UIBlock, _ func() float32) {
	live.From(func() string { return "chat " + blk.SessionID }, func(name string) {
		el := h.draw(name, s.RGB(220, 190, 120))
		if page := h.web[blk.SessionID]; page != nil {
			el.Children(func() {
				kit.RenderResizeSmoothWebView("web", page, kit.ResizeSmoothWebViewOpts{}).Style(s.Position(s.Absolute), s.Insets(0))
			})
		}
	})
}
func (h *fakeWorkspaceHost) PrimaryChatBlockInWindow(win *kit.WorkspaceWindow) *kit.UIBlock {
	if win == nil || h.layout == nil {
		return nil
	}
	for _, id := range kit.LeafBlockIDsInWindow(win) {
		if b := h.layout.Blocks[id]; b != nil && b.Kind == kit.BlockKindAgentChat && !b.Companion && !kit.IsWorkbenchDockedChatBlock(b) {
			return b
		}
	}
	return nil
}
func (h *fakeWorkspaceHost) ChatBlockForSessionInWindow(win *kit.WorkspaceWindow, sessionID string) *kit.UIBlock {
	for _, id := range kit.LeafBlockIDsInWindow(win) {
		if b := h.layout.Blocks[id]; b != nil && b.SessionID == sessionID {
			return b
		}
	}
	return nil
}

func (h *fakeWorkspaceHost) RootCompanionParentID(string) string { return "" }
func (h *fakeWorkspaceHost) PruneSideChatTabs(string) bool       { return false }
func (h *fakeWorkspaceHost) SideChatDisabledReason(locales.Messages, string) string {
	return ""
}
func (h *fakeWorkspaceHost) SideChatAttentionKind(string) string { return "" }
func (h *fakeWorkspaceHost) DraftSideChatPreviewSession(string) (agentproto.Session, bool) {
	return agentproto.Session{}, false
}
func (h *fakeWorkspaceHost) CreationModeEnabled() bool        { return h.creationMode }
func (h *fakeWorkspaceHost) CreationVirtualProjectID() string { return "creation" }
func (h *fakeWorkspaceHost) CreationHeaderState(float32, bool, bool) kit.CreationHeader {
	return kit.CreationHeader{}
}

func (h *fakeWorkspaceHost) RenderFilePreviewBlock(*ui.Theme, kit.Palette, kit.UIMetrics, string, func() float32) {
	h.draw("file", s.RGB(160, 200, 160))
}
func (h *fakeWorkspaceHost) RenderExplorerBlock(*ui.Theme, kit.Palette, kit.UIMetrics, string, func() float32) {
	h.draw("files", s.RGB(150, 210, 190))
}
func (h *fakeWorkspaceHost) GitPanelRenderBlock(*ui.Theme, kit.Palette, string, func() float32) {
	h.draw("changes", s.RGB(210, 150, 150))
}
func (h *fakeWorkspaceHost) GitPanelRefreshPane(string, bool) {}
func (h *fakeWorkspaceHost) GitPanelSoftWrap(string) bool     { return false }
func (h *fakeWorkspaceHost) GitPanelToggleSoftWrap(string)    {}
func (h *fakeWorkspaceHost) GitSummary(string, string, string, bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	return kongrpc.FSGitSummaryOutput{}, false, ""
}
func (h *fakeWorkspaceHost) LastGitSummary(string, string, string) kongrpc.FSGitSummaryOutput {
	return kongrpc.FSGitSummaryOutput{}
}
func (h *fakeWorkspaceHost) DestroyPanelSelection(string)                                      {}
func (h *fakeWorkspaceHost) AttachPanelSelectable(string, kit.TextSelectionSource, ui.Element) {}
func (h *fakeWorkspaceHost) RenderPanelSelectionOverlay(ui.Element, PanelSelectionOverlayOpts) {}
func (h *fakeWorkspaceHost) WireSupportsEngine(string) bool                                    { return false }
func (h *fakeWorkspaceHost) CloseWireInspectorBlock(*kit.UIBlock)                              {}
func (h *fakeWorkspaceHost) HasControlBackendFor(string) bool                                  { return true }
func (h *fakeWorkspaceHost) CallServerNode(context.Context, string, string, any, any) error {
	return nil
}

func (h *fakeWorkspaceHost) TerminalRenderBlock(kit.Palette, *kit.UIBlock) {
	h.draw("terminal", s.RGB(90, 90, 110))
}
func (h *fakeWorkspaceHost) TerminalBlockTitle(locales.Messages, *kit.UIBlock) string {
	return "Terminal"
}
func (h *fakeWorkspaceHost) TerminalLiveCwd(*kit.UIBlock) string     { return "" }
func (h *fakeWorkspaceHost) TerminalHasUnreadBell(string) bool       { return false }
func (h *fakeWorkspaceHost) TerminalClearIcon() kit.IconRef          { return kit.TerminalIcon }
func (h *fakeWorkspaceHost) TerminalBlockCwd(*kit.UIBlock) string    { return "" }
func (h *fakeWorkspaceHost) TerminalClearBlock(string, string)       {}
func (h *fakeWorkspaceHost) TerminalDetachView(string)               {}
func (h *fakeWorkspaceHost) DetachPreviewMedia(string)               {}
func (h *fakeWorkspaceHost) OpenExplorerInWorkspace(string, string)  {}
func (h *fakeWorkspaceHost) StartSideChat(string, string)            {}
func (h *fakeWorkspaceHost) CachedLocalDevServerPorts(string) []int  { return nil }
func (h *fakeWorkspaceHost) ForceRefreshSession(string)              {}
func (h *fakeWorkspaceHost) QueueToast(string, string, string)       {}
func (h *fakeWorkspaceHost) ShowActionBlockedToast(string, string)   {}
func (h *fakeWorkspaceHost) RenderSideChatHeader(SideChatHeaderOpts) {}
func (h *fakeWorkspaceHost) SubagentProviderIcon(agentproto.Session) kit.IconRef {
	return kit.TerminalIcon
}
func (h *fakeWorkspaceHost) FormatSubagentSessionTitle(sess agentproto.Session) string {
	return sess.ID
}
func (h *fakeWorkspaceHost) InitTerminalBlockDefaults(dst, src *kit.UIBlock) {
	if dst != nil {
		h.terminalInited = append(h.terminalInited, dst.ID)
	}
}
func (h *fakeWorkspaceHost) InitTerminalBlockOn(blk *kit.UIBlock, serverID string) {
	blk.ServerID, blk.ProjectID = serverID, ""
}
func (h *fakeWorkspaceHost) TerminalMarkPendingFocus(blockID string, _ bool) {
	h.terminalFocused = append(h.terminalFocused, blockID)
}
func (h *fakeWorkspaceHost) ThreadDetailsRenderHeaderActions(TDHeaderActionsOpts) {}
func (h *fakeWorkspaceHost) ThreadDetailsRenderPopoverSheet(*ui.Theme, kit.Palette, locales.Messages, *kit.UIBlock, ui.Element) {
}
func (h *fakeWorkspaceHost) ThreadDetailsOpenWorkspacePopover(blockID, _ string) {
	h.threadDetailsCalls = append(h.threadDetailsCalls, blockID)
}

func (h *fakeWorkspaceHost) BrowserNewPage(_, url, _ string) any { return "page " + url }
func (h *fakeWorkspaceHost) BrowserDestroyPage(any)              {}
func (h *fakeWorkspaceHost) BrowserPageTitle(page any) string {
	name, _ := page.(string)
	return name
}
func (h *fakeWorkspaceHost) BrowserPageURL(any) string   { return "" }
func (h *fakeWorkspaceHost) BrowserPageStreams(any) bool { return h.streams }
func (h *fakeWorkspaceHost) BrowserRenderPanel(page *any, _ BrowserRenderOpts) {
	h.draw("browser", s.RGB(180, 170, 230))
}
func (h *fakeWorkspaceHost) BrowserFocusAddress(any) {
	h.browserOps = append(h.browserOps, "address")
}
func (h *fakeWorkspaceHost) BrowserReloadPage(any) {
	h.browserOps = append(h.browserOps, "reload")
}
func (h *fakeWorkspaceHost) BrowserHandleFindShortcut(_ any, op string) bool {
	h.browserOps = append(h.browserOps, "find "+op)
	return h.finding
}
func (h *fakeWorkspaceHost) BrowserFindOpen(any) bool { return h.finding }

func (h *fakeWorkspaceHost) SimDevDetachView(*any)                              {}
func (h *fakeWorkspaceHost) SimDevEnsureLoaded(string)                          {}
func (h *fakeWorkspaceHost) SimDevPauseOtherViews([]*RightPanelSurface, string) {}
func (h *fakeWorkspaceHost) SimDevPauseView(any)                                {}
func (h *fakeWorkspaceHost) SimDevTargetKey(any) (string, bool)                 { return "", false }
func (h *fakeWorkspaceHost) SimDevInitUnassignedView(*any, string)              {}
func (h *fakeWorkspaceHost) RDCanOpenHost(string) bool                          { return false }
func (h *fakeWorkspaceHost) RDCanQuickOpen(string) bool                         { return false }
func (h *fakeWorkspaceHost) RDTooltipForBlock(locales.Messages, string) string  { return "" }
func (h *fakeWorkspaceHost) RDIsActiveForBlock(string) bool                     { return false }
func (h *fakeWorkspaceHost) RDEmbeddedTitle(string, string) (string, bool)      { return "", false }
func (h *fakeWorkspaceHost) RDIsEmbeddedAt(string, string) bool                 { return false }
func (h *fakeWorkspaceHost) RDOnTabActivated(string, string)                    {}
func (h *fakeWorkspaceHost) RDOnTabDeactivated(string, string)                  {}
func (h *fakeWorkspaceHost) RDEmbeddedHostArg(string, string) string            { return "" }
func (h *fakeWorkspaceHost) RDPauseIfEmbedded(string, string)                   {}
func (h *fakeWorkspaceHost) RDCloseIfEmbedded(string, string, bool)             {}

func (h *fakeWorkspaceHost) MobilePendingApprovalItems(locales.Messages) []kit.MobileApprovalCardItem {
	return h.approvals
}
func (h *fakeWorkspaceHost) MobileWaitingCount() int { return h.waiting }
func (h *fakeWorkspaceHost) MobileSessionsFilter(*ui.Theme, kit.Palette) kit.PhoneTopBarUtilityItem {
	return kit.PhoneTopBarUtilityItem{Key: "filter", Label: func() string { return "Filter" }, Icon: kit.AgentSearchIcon}
}
func (h *fakeWorkspaceHost) MobileTasksFilter(*ui.Theme, kit.Palette) kit.PhoneTopBarUtilityItem {
	return kit.PhoneTopBarUtilityItem{Key: "filter", Label: func() string { return "Filter" }, Icon: kit.AgentSearchIcon}
}
func (h *fakeWorkspaceHost) MobileRenderSessionsScope(*ui.Theme, kit.Palette)                 {}
func (h *fakeWorkspaceHost) MobileRespondApproval(string, string, agentproto.RequestDecision) {}
func (h *fakeWorkspaceHost) MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo {
	return h.remoteDesktops
}
func (h *fakeWorkspaceHost) MobileOpenRemoteDesktopHost(string)       {}
func (h *fakeWorkspaceHost) MobileToggleRemoteDesktopPiP(string)      {}
func (h *fakeWorkspaceHost) MobileDisconnectRemoteDesktop(string)     {}
func (h *fakeWorkspaceHost) MobileUserProjects() []agentproto.Project { return h.projectsList }
func (h *fakeWorkspaceHost) MobileRefreshing() *bool                  { return &h.refreshing }
func (h *fakeWorkspaceHost) MobileTriggerRefresh()                    { h.refreshTriggered++ }
func (h *fakeWorkspaceHost) MobileServerLabel(serverID string) string { return serverID }
func (h *fakeWorkspaceHost) SessionDevices(_ locales.Messages, sess agentproto.Session) kit.SessionDevices {
	serverID := kit.AgentSessionServerID(sess)
	if serverID == kit.LocalServerID {
		return kit.SessionDevices{}
	}
	return kit.SessionDevices{Files: h.MobileServerLabel(serverID), Engine: sess.EffectiveEngine()}
}
func (h *fakeWorkspaceHost) MobileEngineDisplayLabel(_ locales.Messages, engine string) string {
	return engine
}
func (h *fakeWorkspaceHost) MobileEnsureEnginesForProject(projectID string) {
	h.ensuredEngineProj = append(h.ensuredEngineProj, projectID)
}
func (h *fakeWorkspaceHost) MobileProjectBranch(proj agentproto.Project) (string, bool) {
	if out, ok := h.projectBranches[proj.ID]; ok {
		return out.Current, out.IsRepo
	}
	return "", false
}
func (h *fakeWorkspaceHost) MobileFetchProjectBranches(proj agentproto.Project, onDone func(kongrpc.FSGitBranchesOutput, error)) {
	h.branchFetchCalls = append(h.branchFetchCalls, proj.ID)
	if onDone != nil {
		onDone(h.projectBranches[proj.ID], nil)
	}
}
func (h *fakeWorkspaceHost) MobileOpenSessionInThread(string) {}
func (h *fakeWorkspaceHost) MobileCreateCrossDeviceSession(projectID, branch string, worktree bool) string {
	name := projectID + " " + branch
	if worktree {
		name += " worktree"
	}
	h.created = append(h.created, name)
	return "new"
}
func (h *fakeWorkspaceHost) MobileSideChatsFor(string) []agentproto.Session { return nil }
func (h *fakeWorkspaceHost) MobileToggleAppearance()                        {}
func (h *fakeWorkspaceHost) MobileRenderUsageTab(*ui.Theme, kit.Palette, kit.UIMetrics, float32) {
	h.draw("usage", s.RGB(200, 160, 210))
}
func (h *fakeWorkspaceHost) MobileActivateUsageTab()        {}
func (h *fakeWorkspaceHost) MobileDeactivateUsageTab()      {}
func (h *fakeWorkspaceHost) MobileScrollUsageTabToTop()     {}
func (h *fakeWorkspaceHost) SessionPinned(string) bool      { return false }
func (h *fakeWorkspaceHost) ToggleSessionPin(string)        {}
func (h *fakeWorkspaceHost) SessionCopyID(id string) string { return id }
func (h *fakeWorkspaceHost) RenameSession(id, title string) {
	h.renamed = append(h.renamed, id+" "+title)
}
func (h *fakeWorkspaceHost) RegenerateSessionTitle(string)  {}
func (h *fakeWorkspaceHost) RequestArchiveWithCheck(string) {}
func (h *fakeWorkspaceHost) SetSessionSettled(string, bool) {}
func (h *fakeWorkspaceHost) SetSessionUnread(string, bool)  {}

func (h *fakeWorkspaceHost) RenderTasksPane(args PageArgs) { h.page("tasks", args) }
func (h *fakeWorkspaceHost) RenderTaskTab(_ *ui.Theme, _ kit.Palette, args TaskTabArgs) {
	h.draw("task "+args.IssueID, s.RGB(170, 200, 220))
}
func (h *fakeWorkspaceHost) RenderLinkTasks(*ui.Theme, kit.Palette, TaskTabArgs) {
	h.draw("tasks of the chat", s.RGB(170, 200, 220))
}
func (h *fakeWorkspaceHost) RenderTaskChip(*ui.Theme, kit.Palette, *kit.UIBlock, func() float32, float32) {
}
func (h *fakeWorkspaceHost) TaskName(string) string { return "" }
func (h *fakeWorkspaceHost) MobileRenderTasks(*ui.Theme, kit.Palette, PhoneTasksArgs) {
	h.draw("task list", s.RGB(170, 200, 220))
}
func (h *fakeWorkspaceHost) MobileNewTask()                            {}
func (h *fakeWorkspaceHost) RenderTaskPhoneBar(*ui.Theme, kit.Palette) {}
func (h *fakeWorkspaceHost) RenderSchedulesPane(args PageArgs)         { h.page("schedules", args) }
func (h *fakeWorkspaceHost) RenderWorkflowsPane(args PageArgs)         { h.page("workflows", args) }
func (h *fakeWorkspaceHost) MobileRenderWorkflows(*ui.Theme, kit.Palette, PhoneTasksArgs) {
	h.draw("workflow list", s.RGB(200, 180, 210))
}
func (h *fakeWorkspaceHost) MobileStartWorkflow()                 {}
func (h *fakeWorkspaceHost) PhoneScreen() PhoneScreen             { return h.screen }
func (h *fakeWorkspaceHost) KeepsPhoneScreen(at PhoneScreen) bool { return at != PhoneScreen{} }
func (h *fakeWorkspaceHost) WorkflowTalkShut()                    {}
func (h *fakeWorkspaceHost) BotsWaiting() bool                    { return h.waiting > 0 }
func (h *fakeWorkspaceHost) RenderBotPane(args PageArgs)          { h.page("bot", args) }
func (h *fakeWorkspaceHost) RenderBotPhoneHeader(kit.Palette, func() string) {
}
func (h *fakeWorkspaceHost) MobileRenderBots(kit.Palette) {
	h.draw("bot list", s.RGB(220, 170, 190))
}
func (h *fakeWorkspaceHost) MobileMeetBot()            {}
func (h *fakeWorkspaceHost) MobileBotHasProfile() bool { return h.botProfile }
func (h *fakeWorkspaceHost) MobilePullBotProfile(x float32, there bool) {
	if h.pulledProfile = append(h.pulledProfile, x); there {
		h.botProfile = false
	}
}
func (h *fakeWorkspaceHost) MobileWaitingBots() (int, int)       { return 0, 0 }
func (h *fakeWorkspaceHost) MobileRenderWaitingBots(kit.Palette) {}

// page stands in for a side that has the window as one page, with its header.
func (h *fakeWorkspaceHost) page(name string, a PageArgs) {
	ui.Column().Key(name + "-page").Style(filled).Children(func() {
		ui.Row().Key(name+"-bar").Label(name+" bar").Style(s.Height(a.HeaderH), s.NoShrink(true), s.PaddingLeft(a.Left), s.PaddingRight(a.Right)).Children(func() {
			if a.Lead != nil {
				a.Lead()
			}
			ui.Text(name).Style(s.FontSize(12), s.Grow(1))
			if a.Tail != nil {
				a.Tail()
			}
		})
		ui.Box().Style(s.Grow(1)).Children(func() { h.draw(name+" page", s.RGB(200, 200, 160)) })
	})
}

// window is the frame of the app in a tester, and what changed it.
type window struct {
	*ui.Tester
	t    *testing.T
	h    *fakeWorkspaceHost
	w    *Controller
	c    *ui.Context
	mode kit.MotionMode
}

// openWindow shows the frame in a window of a size. phone has it be one of a
// phone, and not of a computer.
func openWindow(t *testing.T, h *fakeWorkspaceHost, width, height float32, phone bool, setup ...func(*window)) *window {
	t.Helper()
	x := &window{t: t, h: h, w: New(h), mode: kit.MotionOff}
	desktop := !phone
	x.w.NavB.PlatformDesktopOverride = &desktop
	x.w.EnsureLayout()
	for _, f := range setup {
		f(x)
	}
	opts := ui.TesterOptions{}
	if phone {
		opts.Preferences = ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}
	}
	x.Tester = ui.NewTesterWith(func() {
		x.c = ui.Current()
		x.w.FollowViewport()
		kit.InLook(func() {
			x.w.UseLook()
			kit.SetMotionContext(x.mode)
		}, func() {
			root := ui.Box().Style(filled).Children(func() {
				x.w.RenderShell(kit.Theme(), kit.Colors(kit.IsDark()), kit.Metrics(true))
				kit.RenderWorkspaceResizeOverlay()
			})
			x.w.FollowPointer(root)
		})
	}, width, height, opts)
	t.Cleanup(x.Tester.Close)
	if phone {
		x.SetInsets(59, 0, 34, 0)
	}
	x.Frame()
	x.Frame()
	return x
}

// do changes state as a handler of the window would.
func (x *window) do(fn func()) {
	x.c.Do(fn)
	x.Frame()
}

// box is where something with a name shows.
func (x *window) box(name string) ui.Rect {
	x.t.Helper()
	at, ok := x.AccessNamed(name)
	if !ok {
		x.t.Fatalf("%q does not show; there is %s", name, strings.Join(x.names(), ", "))
	}
	return at.Bounds
}

func (x *window) shows(name string) bool { _, ok := x.AccessNamed(name); return ok }

func (x *window) names() []string {
	var out []string
	for _, a := range x.AccessAll() {
		if a.Name != "" && !slices.Contains(out, a.Name) {
			out = append(out, a.Name)
		}
	}
	return out
}

func (x *window) press(name string) {
	x.t.Helper()
	b := x.box(name)
	x.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
	x.Frame()
}

// titleBarMac is what the buttons of a Mac's window take of it.
var titleBarMac = ui.TitleBar{Height: 36, Left: 78, ControlsLeft: 12, ControlsRight: 66}
