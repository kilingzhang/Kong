package workspace

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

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
	refreshControl     ui.RefreshState
	refreshTriggered   int
}

func newFakeWorkspaceHost() *fakeWorkspaceHost {
	return &fakeWorkspaceHost{
		layout:   kit.NewWorkspaceLayout(),
		sessions: make(map[string]agentproto.Session),
		projects: make(map[string]agentproto.Project),
	}
}

func (h *fakeWorkspaceHost) Viewport() kit.ViewportProfile     { return h.viewport }
func (h *fakeWorkspaceHost) Layout() *kit.WorkspaceLayout      { return h.layout }
func (h *fakeWorkspaceHost) SetLayout(wl *kit.WorkspaceLayout) { h.layout = wl }
func (h *fakeWorkspaceHost) Msg() locales.Messages             { return locales.In("en") }
func (h *fakeWorkspaceHost) SyncAgentAttachments()             { h.syncedAttach++ }
func (h *fakeWorkspaceHost) RecordWorkspaceNav()               { h.navRecorded++ }
func (h *fakeWorkspaceHost) InvalidateAllWindows()             { h.invalidated++ }
func (h *fakeWorkspaceHost) SelectedProjectID() string         { return h.selectedProjID }
func (h *fakeWorkspaceHost) DefaultProject() (agentproto.Project, bool) {
	return agentproto.Project{}, false
}
func (h *fakeWorkspaceHost) PaneTargetProjectID(blockID string) string               { return "" }
func (h *fakeWorkspaceHost) BindWorkspaceSession(sessionID, preferredBlockID string) {}
func (h *fakeWorkspaceHost) RenderWorkbenchSessionSwitcher(*ui.Context, ui.Element, WorkbenchSessionSwitcherOpts) {
}
func (h *fakeWorkspaceHost) BrowserFocusAddress(any)                    {}
func (h *fakeWorkspaceHost) BrowserReloadPage(any)                      {}
func (h *fakeWorkspaceHost) BrowserHandleFindShortcut(any, string) bool { return false }
func (h *fakeWorkspaceHost) BrowserFindOpen(any) bool                   { return false }
func (h *fakeWorkspaceHost) FindSession(id string) (agentproto.Session, bool) {
	s, ok := h.sessions[id]
	return s, ok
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
func (h *fakeWorkspaceHost) SessionActivity(string) (bool, bool) { return false, false }
func (h *fakeWorkspaceHost) RoomTitle(string) string             { return "" }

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
func (h *fakeWorkspaceHost) BlockFilesServerID(blk *kit.UIBlock) string { return kit.LocalServerID }
func (h *fakeWorkspaceHost) TerminalBlockCwd(blk *kit.UIBlock) string   { return "" }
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
func (h *fakeWorkspaceHost) RDCanOpenHost(string) bool { return false }
func (h *fakeWorkspaceHost) InitTerminalBlockDefaults(dst, src *kit.UIBlock) {
	if dst != nil {
		h.terminalInited = append(h.terminalInited, dst.ID)
	}
}
func (h *fakeWorkspaceHost) InitTerminalBlockOn(blk *kit.UIBlock, serverID string) {
	blk.ServerID, blk.ProjectID = serverID, ""
}
func (h *fakeWorkspaceHost) TerminalMarkPendingFocus(blockID string, userInitiated bool) {
	h.terminalFocused = append(h.terminalFocused, blockID)
}
func (h *fakeWorkspaceHost) RootCompanionParentID(sessionID string) string { return "" }
func (h *fakeWorkspaceHost) MobilePendingApprovalItems(locales.Messages) []kit.MobileApprovalCardItem {
	return nil
}
func (h *fakeWorkspaceHost) MobileTotalPendingCount() int                                     { return 0 }
func (h *fakeWorkspaceHost) MobileRespondApproval(string, string, agentproto.RequestDecision) {}
func (h *fakeWorkspaceHost) MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo         { return nil }
func (h *fakeWorkspaceHost) MobileOpenRemoteDesktopHost(string)                               {}
func (h *fakeWorkspaceHost) MobileToggleRemoteDesktopPiP(string)                              {}
func (h *fakeWorkspaceHost) MobileDisconnectRemoteDesktop(string)                             {}
func (h *fakeWorkspaceHost) MobileUserProjects() []agentproto.Project                         { return h.projectsList }
func (h *fakeWorkspaceHost) MobileVisibleSessions() []agentproto.Session                      { return nil }
func (h *fakeWorkspaceHost) MobileRefreshControl() *ui.RefreshState                           { return &h.refreshControl }
func (h *fakeWorkspaceHost) MobileTriggerRefresh()                                            { h.refreshTriggered++ }
func (h *fakeWorkspaceHost) MobileServerLabel(serverID string) string                         { return serverID }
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
func (h *fakeWorkspaceHost) InterfacePrefs() prefs.InterfacePreferences {
	return prefs.InterfacePreferences{}
}
func (h *fakeWorkspaceHost) SetSideColumnHidden(bool)                                           {}
func (h *fakeWorkspaceHost) ShowSide(string)                                                    {}
func (h *fakeWorkspaceHost) RenderSideUtilities(*ui.Context, *ui.Theme, kit.Palette)            {}
func (h *fakeWorkspaceHost) RenderTasksPane(*ui.Context, *ui.Theme, kit.Palette, TasksPaneArgs) {}
func (h *fakeWorkspaceHost) RenderTaskTab(*ui.Context, *ui.Theme, kit.Palette, TaskTabArgs)     {}
func (h *fakeWorkspaceHost) RenderLinkTasks(*ui.Context, *ui.Theme, kit.Palette, TaskTabArgs)   {}
func (h *fakeWorkspaceHost) RenderTaskChip(*ui.Context, *ui.Theme, kit.Palette, *kit.UIBlock, float32, float32) {
}
func (h *fakeWorkspaceHost) TaskName(string) string                                          { return "" }
func (h *fakeWorkspaceHost) BotsWaiting() bool                                               { return false }
func (h *fakeWorkspaceHost) RenderBotPane(*ui.Context, kit.Palette, BotPaneArgs)             {}
func (h *fakeWorkspaceHost) RenderBotPhoneHeader(*ui.Context, kit.Palette, string)           {}
func (h *fakeWorkspaceHost) MobileRenderBots(*ui.Context, kit.Palette)                       {}
func (h *fakeWorkspaceHost) MobileMeetBot()                                                  {}
func (h *fakeWorkspaceHost) MobileNewTask()                                                  {}
func (h *fakeWorkspaceHost) RenderSchedulesPane(*ui.Context, kit.Palette, SchedulesPaneArgs) {}
func (h *fakeWorkspaceHost) MobileRenderTasks(*ui.Context, *ui.Theme, kit.Palette, PhoneTasksArgs) {
}
func (h *fakeWorkspaceHost) RenderTaskPhoneBar(*ui.Context, *ui.Theme, kit.Palette) {}
func (h *fakeWorkspaceHost) MobileRenderWorkflows(*ui.Context, *ui.Theme, kit.Palette, PhoneTasksArgs) {
}
func (h *fakeWorkspaceHost) MobileStartWorkflow()                             {}
func (h *fakeWorkspaceHost) PhoneScreen() PhoneScreen                         { return PhoneScreen{} }
func (h *fakeWorkspaceHost) KeepsPhoneScreen(PhoneScreen) bool                { return false }
func (h *fakeWorkspaceHost) MobileWaitingBots() (int, int)                    { return 0, 0 }
func (h *fakeWorkspaceHost) MobileRenderWaitingBots(*ui.Context, kit.Palette) {}
func (h *fakeWorkspaceHost) MobileCreateCrossDeviceSession(string, string, bool) string {
	return ""
}
func (h *fakeWorkspaceHost) MobileSideChatsFor(string) []agentproto.Session { return nil }
func (h *fakeWorkspaceHost) MobileToggleAppearance(*ui.Context)             {}
func (h *fakeWorkspaceHost) MobileRenderUsageTab(*ui.Context, *ui.Theme, kit.Palette, kit.UIMetrics, float32) {
}
func (h *fakeWorkspaceHost) MobileActivateUsageTab()         {}
func (h *fakeWorkspaceHost) MobileDeactivateUsageTab()       {}
func (h *fakeWorkspaceHost) MobileScrollUsageTabToTop(bool)  {}
func (h *fakeWorkspaceHost) SessionPinned(string) bool       { return false }
func (h *fakeWorkspaceHost) ToggleSessionPin(string)         {}
func (h *fakeWorkspaceHost) SessionCopyID(string) string     { return "" }
func (h *fakeWorkspaceHost) RenameSession(string, string)    {}
func (h *fakeWorkspaceHost) RegenerateSessionTitle(string)   {}
func (h *fakeWorkspaceHost) RuntimeReady() bool              { return false }
func (h *fakeWorkspaceHost) RequestArchiveWithCheck(string)  {}
func (h *fakeWorkspaceHost) Motion() int                     { return int(kit.MotionOff) }
func (h *fakeWorkspaceHost) Tx(*ui.Context) locales.Messages { return locales.In("en") }
func (h *fakeWorkspaceHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(0, t, p)
}
func (h *fakeWorkspaceHost) UseGlassMaterial() bool                { return false }
func (h *fakeWorkspaceHost) CreationModeEnabled() bool             { return false }
func (h *fakeWorkspaceHost) BlurChatInputs(*ui.Context) bool       { return false }
func (h *fakeWorkspaceHost) TerminalBlurAllViews(*ui.Context) bool { return false }
func (h *fakeWorkspaceHost) ThreadDetailsOpenWorkspacePopover(_ *ui.Context, blockID, _ string) {
	h.threadDetailsCalls = append(h.threadDetailsCalls, blockID)
}

func TestToggleWorkspaceTerminalSplitOpensAndClosesOwnedTerminal(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	wl := ctrl.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		t.Fatal("expected active workspace window")
	}
	chatBlk := host.PrimaryChatBlockInWindow(win)
	if chatBlk == nil {
		t.Fatal("expected initial primary chat block")
	}
	chatBlk.SessionID = "sess-main"

	if !ctrl.ToggleWorkspaceTerminalSplit(chatBlk.ID) {
		t.Fatal("expected ToggleWorkspaceTerminalSplit to open a terminal split")
	}
	termBlk := ctrl.FindOwnedTerminalBlock(win, chatBlk)
	if termBlk == nil {
		t.Fatal("expected FindOwnedTerminalBlock to locate newly split terminal")
	}
	if len(host.terminalInited) != 1 || host.terminalInited[0] != termBlk.ID {
		t.Fatalf("expected InitTerminalBlockDefaults called for %q, got %v", termBlk.ID, host.terminalInited)
	}
	if len(host.terminalFocused) != 1 || host.terminalFocused[0] != termBlk.ID {
		t.Fatalf("expected TerminalMarkPendingFocus called for %q, got %v", termBlk.ID, host.terminalFocused)
	}

	// Second toggle closes the owned terminal and returns focus to the chat block.
	if !ctrl.ToggleWorkspaceTerminalSplit(chatBlk.ID) {
		t.Fatal("expected second ToggleWorkspaceTerminalSplit to close terminal split")
	}
	if ctrl.FindOwnedTerminalBlock(win, chatBlk) != nil {
		t.Fatal("expected terminal split closed")
	}
	if win.FocusedBlockID != chatBlk.ID {
		t.Fatalf("expected focus returned to chat block %q, got %q", chatBlk.ID, win.FocusedBlockID)
	}
}

func TestCloseBlockInWindowRespawnsDefaultChatOnLastTiledBlock(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	wl := ctrl.EnsureLayout()
	win := wl.ActiveWindow()
	origID := win.FocusedBlockID
	win.ZoomedBlockID = origID

	var deleted []string
	wl.OnDeleteBlock = func(id string) { deleted = append(deleted, id) }

	ctrl.CloseBlockInWindow(win, origID)

	if len(deleted) != 1 || deleted[0] != origID {
		t.Fatalf("expected OnDeleteBlock(%q), got %v", origID, deleted)
	}
	if win.ZoomedBlockID != "" {
		t.Fatalf("expected ZoomedBlockID cleared, got %q", win.ZoomedBlockID)
	}
	if win.FocusedBlockID == "" || win.FocusedBlockID == origID {
		t.Fatalf("expected replacement chat block focused, got %q", win.FocusedBlockID)
	}
	if repl := wl.Blocks[win.FocusedBlockID]; repl == nil || repl.Kind != kit.BlockKindAgentChat {
		t.Fatalf("expected respawned AgentChat block, got %+v", repl)
	}
}

func TestCompanionClassificationAndHiddenBlockLookup(t *testing.T) {
	host := newFakeWorkspaceHost()
	host.sessions["sess-sub"] = agentproto.Session{
		ID:      "sess-sub",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: "sess-main"},
	}
	ctrl := New(host)
	wl := ctrl.EnsureLayout()

	mainBlk := host.PrimaryChatBlockInWindow(wl.ActiveWindow())
	if ctrl.IsCompanionBlock(mainBlk) {
		t.Fatal("primary chat block must not be classified as companion")
	}
	if !ctrl.IsCompanionBlock(&kit.UIBlock{Kind: kit.BlockKindAgentChat, Companion: true}) {
		t.Fatal("explicit Companion chat block must be classified as companion")
	}
	if !ctrl.IsCompanionBlock(&kit.UIBlock{Kind: kit.BlockKindAgentChat, SideChatTabs: []string{"s1"}}) {
		t.Fatal("chat block with SideChatTabs must be classified as companion")
	}
	if !ctrl.IsCompanionBlock(&kit.UIBlock{Kind: kit.BlockKindAgentChat, SessionID: "sess-sub"}) {
		t.Fatal("chat block bound to hidden subagent session must be classified as companion")
	}

	hiddenRP := &kit.UIBlock{ID: "rp-hidden", Kind: kit.BlockKindRightPanel}
	hiddenSub := &kit.UIBlock{ID: "sub-hidden", Kind: kit.BlockKindTerminal}
	ctrl.HiddenRightPanels["owner-1"] = &HiddenRightPanel{
		Block:     hiddenRP,
		SubBlocks: map[string]*kit.UIBlock{"sub-hidden": hiddenSub},
	}
	stashedBlk := &kit.UIBlock{ID: "stashed-1", Kind: kit.BlockKindFilePreview}
	ctrl.SessionLayouts["owner-2"] = &kit.SessionPaneLayout{
		Blocks: map[string]*kit.UIBlock{"stashed-1": stashedBlk},
	}

	if got := ctrl.FindBlockIncludingHidden("rp-hidden"); got != hiddenRP {
		t.Fatalf("expected hidden right panel block, got %+v", got)
	}
	if got := ctrl.FindBlockIncludingHidden("sub-hidden"); got != hiddenSub {
		t.Fatalf("expected hidden right panel sub-block, got %+v", got)
	}
	if got := ctrl.FindBlockIncludingHidden("stashed-1"); got != stashedBlk {
		t.Fatalf("expected stashed session block, got %+v", got)
	}
}

func TestPhoneSessionRootNavigationState(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	nonDesktop := false
	ctrl.NavB.PlatformDesktopOverride = &nonDesktop
	host.viewport.PhoneLayout = true
	ctrl.NavA.PhoneOnSessionList = true
	ctrl.NavA.CompactSidebarOpen = true

	if ctrl.IsDesktopPlatform() {
		t.Fatal("expected IsDesktopPlatform override false")
	}
	if !ctrl.UsesPhoneSessionRoot() {
		t.Fatal("expected UsesPhoneSessionRoot true on non-desktop phone viewport")
	}

	ctrl.EnterPhoneThreadView()
	if ctrl.NavA.PhoneOnSessionList || ctrl.NavA.CompactSidebarOpen {
		t.Fatalf("EnterPhoneThreadView did not transition to thread view: %+v", ctrl.NavA)
	}

	ctrl.ReturnToPhoneSessionList(nil)
	if !ctrl.NavA.PhoneOnSessionList || host.invalidated != 1 {
		t.Fatalf("ReturnToPhoneSessionList did not pop back to session list: onList=%v inv=%d", ctrl.NavA.PhoneOnSessionList, host.invalidated)
	}
}

func TestPhoneNewTaskSheetEnsuresRemoteEngineCatalogs(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	projects := []agentproto.Project{
		{ID: "@mac-studio/proj-1", Name: "Studio"},
		{ID: "proj-local", Name: "Local"},
	}

	ctrl.syncNewTaskDraftDefaults(&ctrl.PhoneShell.NewTask, projects)
	if ctrl.PhoneShell.NewTask.ProjectID != "@mac-studio/proj-1" {
		t.Fatalf("expected default project @mac-studio/proj-1, got %q", ctrl.PhoneShell.NewTask.ProjectID)
	}
	if len(host.ensuredEngineProj) != 1 || host.ensuredEngineProj[0] != "@mac-studio/proj-1" {
		t.Fatalf("expected MobileEnsureEnginesForProject called for @mac-studio/proj-1, got %v", host.ensuredEngineProj)
	}
}

func saveWorkspaceTestSnapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestPhoneNewTaskSheetCollapsibleProjectPicker(t *testing.T) {
	host := newFakeWorkspaceHost()
	host.viewport.PhoneLayout = true
	host.projectsList = []agentproto.Project{
		{ID: "@mac-studio/proj-1", Name: "Kong", RootPath: "/Users/dev/Kong"},
		{ID: "@mac-studio/proj-2", Name: "SecondaryRepo", RootPath: "/Users/dev/SecondaryRepo"},
		{ID: "@mac-studio/proj-3", Name: "ThirdRepo", RootPath: "/Users/dev/ThirdRepo"},
	}
	ctrl := New(host)
	nonDesktop := false
	ctrl.NavB.PlatformDesktopOverride = &nonDesktop
	ctrl.PhoneShell.ActiveModal = kit.PhoneModalNewTask

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ctrl.RenderPhoneNewTaskSheet(c, c.Theme(), kit.Colors(false), kit.Metrics(true))
	}, 402, 874, ui.TesterOptions{Preferences: coarsePrefs, Dark: false})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	if ctrl.PhoneShell.NewTaskProjectExpanded {
		t.Fatal("expected NewTaskProjectExpanded false on initial open")
	}
	if !tt.HasText("Kong") {
		t.Fatalf("expected selected project Kong in collapsed card; texts=%v", tt.Texts())
	}
	if tt.HasText("SecondaryRepo") {
		t.Fatalf("expected non-selected projects collapsed initially; texts=%v", tt.Texts())
	}
	saveWorkspaceTestSnapshot(t, tt, "new-task-collapsed-402")

	sumBtn, ok := tt.AccessByRole(ui.RoleButton, "Kong")
	if !ok {
		t.Fatalf("missing collapsible project card button Kong; texts=%v", tt.Texts())
	}
	tt.ClickAt(sumBtn.Bounds.X+sumBtn.Bounds.W/2, sumBtn.Bounds.Y+sumBtn.Bounds.H/2)
	tt.Frame()

	if !ctrl.PhoneShell.NewTaskProjectExpanded {
		t.Fatal("expected clicking collapsed project card to expand picker list")
	}
	if !tt.HasText("SecondaryRepo") || !tt.HasText("ThirdRepo") {
		t.Fatalf("expected project list visible after expanding; texts=%v", tt.Texts())
	}
	saveWorkspaceTestSnapshot(t, tt, "new-task-expanded-402")
}

func TestPhoneThreadNavTitleOpensThreadDetails(t *testing.T) {
	host := newFakeWorkspaceHost()
	host.sessions["sess-bound-1"] = agentproto.Session{
		ID:            "sess-bound-1",
		ProjectID:     "@mac-studio/proj-1",
		Title:         "Optimize 120Hz",
		Branch:        "wt",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineAntigravity},
	}
	ctrl := New(host)
	wl := ctrl.EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := host.PrimaryChatBlockInWindow(win)
	chatBlk.SessionID = "sess-bound-1"
	chatBlk.ProjectID = "@mac-studio/proj-1"

	var renderedMeta phoneThreadNavMeta
	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderedMeta = ctrl.resolvePhoneThreadNavMeta(c, locales.In("en"), wl, win)
		ui.Row(c).Fill().Center().Padding(0, 12).Children(func() {
			ctrl.renderPhoneThreadNavTitleButton(c, kit.Colors(false), locales.In("en"), wl, win, renderedMeta, true)
		})
	}, 402, 64, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	tt.Frame()

	if renderedMeta.engine != agentproto.EngineAntigravity {
		t.Fatalf("expected meta.engine=%q, got %q", agentproto.EngineAntigravity, renderedMeta.engine)
	}
	if renderedMeta.devices.Files != "mac-studio" || renderedMeta.subtitle != "wt" {
		t.Fatalf("expected the computer in the capsule and the branch beside it, got %+v, %q", renderedMeta.devices, renderedMeta.subtitle)
	}
	if !tt.HasText("mac-studio") || !tt.HasText("wt") || tt.HasText("Antigravity ·") {
		t.Fatalf("expected the engine logo instead of the engine name; texts=%v", tt.Texts())
	}
	saveWorkspaceTestSnapshot(t, tt, "phone-thread-nav-title-402")

	titleBtn, ok := tt.AccessByRole(ui.RoleButton, "Optimize 120Hz")
	if !ok {
		t.Fatalf("missing phone thread title button; texts=%v", tt.Texts())
	}
	tt.ClickAt(titleBtn.Bounds.X+titleBtn.Bounds.W/2, titleBtn.Bounds.Y+titleBtn.Bounds.H/2)
	tt.Frame()

	if len(host.threadDetailsCalls) != 1 || host.threadDetailsCalls[0] != chatBlk.ID {
		t.Fatalf("expected ThreadDetailsOpenWorkspacePopover called for %q, got %v", chatBlk.ID, host.threadDetailsCalls)
	}
}

func TestRightPanelLauncherMarksOpenMultiInstanceAndDeviceSurfaces(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	rp := &RightPanelPane{
		Surfaces: []*RightPanelSurface{
			{ID: "s1", Kind: RPKindBrowser},
			{ID: "s2", Kind: RPKindBrowser},
			{ID: "s3", Kind: RPKindTerminal},
			{ID: "s4", Kind: RPKindDevice},
		},
	}
	opts := []rpLauncherOption{
		{kind: RPKindBrowser},
		{kind: RPKindTerminal},
		{kind: RPKindDevice},
		{kind: RPKindRemoteDesktop},
	}
	ctrl.populateRightPanelLauncherMeta(rp, kongrpc.FSGitSummaryOutput{}, opts)

	if !opts[0].alreadyOpen || opts[0].badge != "2" {
		t.Fatalf("expected Browser alreadyOpen with badge 2, got %+v", opts[0])
	}
	if !opts[1].alreadyOpen || !opts[2].alreadyOpen {
		t.Fatalf("expected Terminal and Device marked alreadyOpen, got term=%+v dev=%+v", opts[1], opts[2])
	}
	if opts[3].alreadyOpen {
		t.Fatalf("expected unopened RemoteDesktop alreadyOpen=false, got %+v", opts[3])
	}
}

func TestActiveRightPanelBrowserPageFollowsActiveTab(t *testing.T) {
	host := newFakeWorkspaceHost()
	ctrl := New(host)
	rpBlk := &kit.UIBlock{ID: "rp-1", Kind: kit.BlockKindRightPanel}
	browserPage := &struct{ name string }{name: "browser"}
	otherPage := &struct{ name string }{name: "other"}
	ctrl.RightPanels["rp-1"] = &RightPanelPane{
		ActiveSurfaceID: "s-browse",
		Surfaces: []*RightPanelSurface{
			{ID: "s-term", Kind: RPKindTerminal},
			{ID: "s-browse", Kind: RPKindBrowser, Page: browserPage},
			{ID: "s-browse-2", Kind: RPKindBrowser, Page: otherPage},
		},
	}

	if got := ctrl.ActiveRightPanelBrowserPage(rpBlk); got != browserPage {
		t.Fatalf("expected the active browser page, got %#v", got)
	}
	ctrl.RightPanels["rp-1"].ActiveSurfaceID = "s-term"
	if got := ctrl.ActiveRightPanelBrowserPage(rpBlk); got != nil {
		t.Fatalf("expected no browser page while a terminal tab is active, got %#v", got)
	}
	if got := ctrl.ActiveRightPanelBrowserPage(nil); got != nil {
		t.Fatalf("expected no browser page without a Right Panel, got %#v", got)
	}
}

func TestWorkspaceAdaptiveSheetGesturePhoneDefaults(t *testing.T) {
	host := newFakeWorkspaceHost()
	host.viewport = kit.ViewportProfile{WindowW: 402, WindowH: 874, UsableW: 402, PhoneLayout: true, SinglePane: true}
	ctrl := New(host)
	open := true
	var underlayProg float32

	drag := func(tt *ui.Tester, x0, y0, x1, y1 float32) {
		tt.FingerDown(x0, y0)
		tt.Frame()
		for i := 1; i <= 8; i++ {
			u := float32(i) / 8
			tt.Advance(20 * time.Millisecond)
			tt.FingerMove(x0+(x1-x0)*u, y0+(y1-y0)*u)
			tt.Frame()
		}
		tt.FingerUp(x1, y1)
		for range 8 {
			tt.Advance(25 * time.Millisecond)
			tt.Frame()
		}
	}

	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.BeginPhoneModalUnderlayFrame(c)
		kit.SetWorkspacePresentation(c, true, false, false)
		backdrop := ui.Column(c.Key("ws-sheet-backdrop")).Fill().Justify(ui.End)
		backdrop.Children(func() {
			if !open {
				return
			}
			panel := ui.Column(c.Key("ws-sheet-panel")).FillWidth().Height(320).Children(func() {
				ui.ButtonBase(c.Key("ws-sheet-hdr-btn")).FillWidth().Height(44).Label("WS Sheet Header")
				ui.ButtonBase(c.Key("ws-sheet-body-btn")).FillWidth().Height(240).Label("WS Sheet Body")
			})
			ctrl.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
				Key:   "ws-default-gesture-sheet",
				Sheet: true,
				Open:  &open,
			})
		})
		underlayProg = kit.MaxPhoneModalUnderlayProgress(c)
	}, 402, 874, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})

	tt.Frame()
	tt.Frame()
	if underlayProg < 0.95 {
		t.Fatalf("expected BindAdaptiveSheetGesture on phone to default TrackUnderlay=true, got prog=%v", underlayProg)
	}

	bodyBtn, ok := tt.AccessByRole(ui.RoleButton, "WS Sheet Body")
	if !ok {
		t.Fatalf("missing WS Sheet Body button; texts=%v", tt.Texts())
	}
	drag(tt, bodyBtn.Bounds.X+bodyBtn.Bounds.W/2, bodyBtn.Bounds.Y+bodyBtn.Bounds.H/2,
		bodyBtn.Bounds.X+bodyBtn.Bounds.W/2, bodyBtn.Bounds.Y+bodyBtn.Bounds.H/2+200)
	if !open {
		t.Fatal("dragging inside workspace sheet body below default 56pt header unexpectedly dismissed sheet")
	}

	hdrBtn, ok := tt.AccessByRole(ui.RoleButton, "WS Sheet Header")
	if !ok {
		t.Fatalf("missing WS Sheet Header button; texts=%v", tt.Texts())
	}
	drag(tt, hdrBtn.Bounds.X+hdrBtn.Bounds.W/2, hdrBtn.Bounds.Y+hdrBtn.Bounds.H/2,
		hdrBtn.Bounds.X+hdrBtn.Bounds.W/2, hdrBtn.Bounds.Y+hdrBtn.Bounds.H/2+220)
	if open {
		t.Fatal("expected dragging inside workspace sheet header strip to dismiss sheet")
	}
}

func TestPhoneNewTaskSheetBranchPickerAndCurrentBranch(t *testing.T) {
	host := newFakeWorkspaceHost()
	host.viewport.PhoneLayout = true
	host.projectsList = []agentproto.Project{
		{ID: "@mac-studio/proj-1", Name: "Kong", RootPath: "/Users/dev/Kong"},
		{ID: "@mac-studio/proj-2", Name: "SecondRepo", RootPath: "/Users/dev/SecondRepo"},
	}
	host.projectBranches = map[string]kongrpc.FSGitBranchesOutput{
		"@mac-studio/proj-1": {
			IsRepo:  true,
			Current: "wt",
			Branches: []kongrpc.FSGitBranchItem{
				{Name: "wt", Current: true},
				{Name: "main"},
				{Name: "feat/mobile-branch-picker"},
				{Name: "origin/main", Remote: true},
			},
		},
		"@mac-studio/proj-2": {
			IsRepo:  true,
			Current: "develop",
			Branches: []kongrpc.FSGitBranchItem{
				{Name: "develop", Current: true},
				{Name: "main"},
			},
		},
	}

	ctrl := New(host)
	nonDesktop := false
	ctrl.NavB.PlatformDesktopOverride = &nonDesktop
	ctrl.PhoneShell.ActiveModal = kit.PhoneModalNewTask

	tx := locales.In("en")
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ctrl.RenderPhoneNewTaskSheet(c, c.Theme(), kit.Colors(false), kit.Metrics(true))
	}, 402, 874, ui.TesterOptions{Preferences: coarsePrefs, Dark: false})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	// When Worktree is OFF, current branch is shown and base-branch text field is hidden.
	if !tt.HasText(tx.MobileNewTaskCurrentBranch()) || !tt.HasText("wt") {
		t.Fatalf("expected current branch row showing wt when worktree is off; texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleTextField, tx.WtReposBaseInputPlaceholder()); ok {
		t.Fatal("did not expect base branch input when worktree switch is off")
	}
	saveWorkspaceTestSnapshot(t, tt, "new-task-branch-off-402")

	// Toggle Worktree ON -> base branch combobox appears with current branch in placeholder.
	swEl, ok := tt.AccessByRole(ui.RoleSwitch, tx.MobileNewTaskWorktree())
	if !ok {
		t.Fatalf("missing worktree switch; texts=%v", tt.Texts())
	}
	tt.ClickAt(swEl.Bounds.X+swEl.Bounds.W/2, swEl.Bounds.Y+swEl.Bounds.H/2)
	tt.Frame()

	if !ctrl.PhoneShell.NewTask.UseWorktree {
		t.Fatal("expected UseWorktree=true after clicking switch")
	}
	if !tt.HasText(tx.MobileNewTaskBaseBranchCurrentFmt("wt")) {
		t.Fatalf("expected placeholder showing current branch wt; texts=%v", tt.Texts())
	}

	// Open branch dropdown via chevron button -> shows current, local, and remote branches.
	dropBtn, ok := tt.AccessByRole(ui.RoleButton, tx.MobileNewTaskBranchPicker())
	if !ok {
		t.Fatalf("missing branch dropdown button; texts=%v", tt.Texts())
	}
	tt.ClickAt(dropBtn.Bounds.X+dropBtn.Bounds.W/2, dropBtn.Bounds.Y+dropBtn.Bounds.H/2)
	tt.Frame()

	for _, want := range []string{"wt", "main", "feat/mobile-branch-picker", "origin/main", tx.FilePreviewAgentContextCurrent(), tx.MobileNewTaskBranchRemoteTag()} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in expanded branch dropdown; texts=%v", want, tt.Texts())
		}
	}
	saveWorkspaceTestSnapshot(t, tt, "new-task-branch-dropdown-402")

	// Pick a branch from the dropdown -> fills draft.Branch and collapses dropdown.
	pickEl, ok := tt.AccessByRole(ui.RoleButton, "feat/mobile-branch-picker")
	if !ok {
		t.Fatalf("missing feat/mobile-branch-picker option; texts=%v", tt.Texts())
	}
	tt.ClickAt(pickEl.Bounds.X+pickEl.Bounds.W/2, pickEl.Bounds.Y+pickEl.Bounds.H/2)
	tt.Frame()

	if ctrl.PhoneShell.NewTask.Branch != "feat/mobile-branch-picker" {
		t.Fatalf("expected Branch=feat/mobile-branch-picker, got %q", ctrl.PhoneShell.NewTask.Branch)
	}
	if ctrl.PhoneShell.NewTaskBranches.Expanded {
		t.Fatal("expected branch dropdown to collapse after picking an option")
	}

	// Reopen dropdown via chevron -> all branches are still shown (not filtered down to LastPicked).
	dropBtn, ok = tt.AccessByRole(ui.RoleButton, tx.MobileNewTaskBranchPicker())
	if !ok {
		t.Fatalf("missing branch dropdown button on reopen; texts=%v", tt.Texts())
	}
	tt.ClickAt(dropBtn.Bounds.X+dropBtn.Bounds.W/2, dropBtn.Bounds.Y+dropBtn.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("origin/main") {
		t.Fatalf("expected full branch list when reopening dropdown via chevron; texts=%v", tt.Texts())
	}

	// Clear branch via clear button, then focus input and type to filter branches.
	clearBtn, ok := tt.AccessByRole(ui.RoleButton, tx.MobileNewTaskBranchClear())
	if !ok {
		t.Fatalf("missing clear branch button; texts=%v", tt.Texts())
	}
	tt.ClickAt(clearBtn.Bounds.X+clearBtn.Bounds.W/2, clearBtn.Bounds.Y+clearBtn.Bounds.H/2)
	tt.Frame()
	if ctrl.PhoneShell.NewTask.Branch != "" {
		t.Fatalf("expected cleared Branch, got %q", ctrl.PhoneShell.NewTask.Branch)
	}

	inEl, ok := tt.AccessByRole(ui.RoleTextField, tx.MobileNewTaskBaseBranchCurrentFmt("wt"))
	if !ok {
		t.Fatalf("missing base branch text input; texts=%v", tt.Texts())
	}
	tt.ClickAt(inEl.Bounds.X+inEl.Bounds.W/2, inEl.Bounds.Y+inEl.Bounds.H/2)
	tt.Type("main")
	tt.Frame()

	if !ctrl.PhoneShell.NewTaskBranches.Expanded {
		t.Fatal("expected typing in branch input to keep dropdown expanded")
	}
	if !tt.HasText("origin/main") || tt.HasText("feat/mobile-branch-picker") {
		t.Fatalf("expected typed query 'main' to filter branch dropdown; texts=%v", tt.Texts())
	}

	// Switching project resets Branch and refreshes current branch to the new project's branch.
	sumBtn, ok := tt.AccessByRole(ui.RoleButton, "Kong")
	if !ok {
		t.Fatalf("missing project summary button; texts=%v", tt.Texts())
	}
	tt.ClickAt(sumBtn.Bounds.X+sumBtn.Bounds.W/2, sumBtn.Bounds.Y+sumBtn.Bounds.H/2)
	tt.Frame()
	secProj, ok := tt.AccessByRole(ui.RoleButton, "SecondRepo")
	if !ok {
		t.Fatalf("missing SecondRepo option; texts=%v", tt.Texts())
	}
	tt.ClickAt(secProj.Bounds.X+secProj.Bounds.W/2, secProj.Bounds.Y+secProj.Bounds.H/2)
	tt.Frame()

	if ctrl.PhoneShell.NewTask.ProjectID != "@mac-studio/proj-2" {
		t.Fatalf("expected switched ProjectID=@mac-studio/proj-2, got %q", ctrl.PhoneShell.NewTask.ProjectID)
	}
	if ctrl.PhoneShell.NewTask.Branch != "" {
		t.Fatalf("expected Branch cleared after switching project, got %q", ctrl.PhoneShell.NewTask.Branch)
	}
	if !tt.HasText(tx.MobileNewTaskBaseBranchCurrentFmt("develop")) {
		t.Fatalf("expected new project current branch 'develop' in placeholder; texts=%v", tt.Texts())
	}
}

type pulseLayoutTestHost struct {
	*fakeWorkspaceHost
	visible     []agentproto.Session
	titleHandle ui.Handle
}

func (h *pulseLayoutTestHost) Material() int { return 0 }

func (h *pulseLayoutTestHost) AnySessionRunning() bool { return len(h.visible) > 0 }

func (h *pulseLayoutTestHost) MobileVisibleSessions() []agentproto.Session {
	return h.visible
}

func (h *pulseLayoutTestHost) RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element {
	el := ui.RichText(c, ui.Span{Text: cleanAgentLabel(opts.Source), Size: opts.FontSize, Weight: opts.FontWeight, Color: opts.Tone}).
		FontSize(opts.FontSize).FontWeight(opts.FontWeight).TextColor(opts.Tone).
		SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	if opts.Source == "0-IMG_6670.png 第二行水平没对齐 发现了吗" {
		el.Bind(&h.titleHandle)
	}
	return el
}

func (h *pulseLayoutTestHost) MobileServerLabel(serverID string) string {
	return serverID
}

func (h *pulseLayoutTestHost) MobileProjectBranch(proj agentproto.Project) (string, bool) {
	if out, ok := h.projectBranches[proj.ID]; ok {
		return out.Current, out.IsRepo
	}
	return "", false
}

func TestPhonePulseRunningCardAlignmentAndLongTitle(t *testing.T) {
	now := time.Now()
	t32s := now.Add(-32 * time.Second).UnixMilli()
	t1m := now.Add(-65 * time.Second).UnixMilli()
	t3m := now.Add(-3 * time.Minute).UnixMilli()

	base := newFakeWorkspaceHost()
	base.viewport.PhoneLayout = true
	base.projects["proj-kong"] = agentproto.Project{ID: "proj-kong", Name: "Kong", RootPath: "/srv/kong"}
	base.projects["@game/proj-voice"] = agentproto.Project{ID: "@game/proj-voice", Name: "web-audio", RootPath: "/srv/web-audio"}
	base.projectBranches = map[string]kongrpc.FSGitBranchesOutput{
		"proj-kong":        {IsRepo: true, Current: "main"},
		"@game/proj-voice": {IsRepo: true, Current: "develop"},
	}

	host := &pulseLayoutTestHost{
		fakeWorkspaceHost: base,
		visible: []agentproto.Session{
			{
				ID:            "sess-1",
				ProjectID:     "proj-kong",
				Title:         "Optimize UI Display Layout",
				Status:        "running",
				Branch:        "main",
				TurnStartedAt: &t32s,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineAntigravity},
				UpdatedAt:     now.UnixMilli(),
			},
			{
				ID:            "sess-2",
				ProjectID:     "proj-kong",
				Title:         "0-IMG_6670.png 第二行水平没对齐 发现了吗",
				Status:        "running",
				Branch:        "main",
				TurnStartedAt: &t1m,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EnginePi},
				UpdatedAt:     now.UnixMilli() - 1000,
			},
			{
				ID:            "@game/sess-3",
				ProjectID:     "@game/proj-voice",
				Title:         "重构示例服务并核对其行为",
				Status:        "running",
				Branch:        "develop",
				TurnStartedAt: &t3m,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
				UpdatedAt:     now.UnixMilli() - 2000,
			},
		},
	}

	ctrl := New(host)
	nonDesktop := false
	ctrl.NavB.PlatformDesktopOverride = &nonDesktop

	var titleBounds ui.Rect
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Background(kit.PhonePageCanvas(false, p)).Children(func() {
			ctrl.RenderPhonePulseTab(c, c.Theme(), p, kit.PhoneTopBarRowHeight, 0)
		})
		titleBounds = host.titleHandle.Bounds(c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	saveWorkspaceTestSnapshot(t, tt, "phone-pulse-layout-390")

	dur1m, ok := tt.Find("1m")
	if !ok {
		t.Fatalf("missing 1m label; texts=%v", tt.Texts())
	}
	if titleBounds.W <= 0 || titleBounds.X+titleBounds.W > dur1m.X+0.5 {
		t.Fatalf("long title overlapped trailing duration: title=%+v dur=%+v", titleBounds, dur1m)
	}
	projVoice, ok := tt.Find("web-audio")
	if !ok {
		t.Fatalf("missing web-audio; texts=%v", tt.Texts())
	}
	branchDev, ok := tt.Find("develop")
	if !ok {
		t.Fatalf("missing develop; texts=%v", tt.Texts())
	}
	hostGame, ok := tt.Find("game")
	if !ok {
		t.Fatalf("missing game; texts=%v", tt.Texts())
	}
	centerY := func(r ui.Rect) float32 { return r.Y + r.H/2 }
	if diff := centerY(projVoice) - centerY(branchDev); diff < -1.0 || diff > 1.0 {
		t.Fatalf("project and branch centers misaligned: proj=%+v branch=%+v diff=%.2f", projVoice, branchDev, diff)
	}
	if diff := centerY(projVoice) - centerY(hostGame); diff < -1.0 || diff > 1.0 {
		t.Fatalf("project and host centers misaligned: proj=%+v host=%+v diff=%.2f", projVoice, hostGame, diff)
	}
	if !(hostGame.X < projVoice.X && projVoice.X < branchDev.X) {
		t.Fatalf("expected row 2 order device -> project -> branch, got host=%+v proj=%+v branch=%+v", hostGame, projVoice, branchDev)
	}
}
