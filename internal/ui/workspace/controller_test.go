package workspace

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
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
	threadDetailsCalls []string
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
func (h *fakeWorkspaceHost) PaneTargetProjectID(blockID string) string { return "" }
func (h *fakeWorkspaceHost) FindSession(id string) (agentproto.Session, bool) {
	s, ok := h.sessions[id]
	return s, ok
}
func (h *fakeWorkspaceHost) FindProject(id string) (agentproto.Project, bool) {
	p, ok := h.projects[id]
	return p, ok
}
func (h *fakeWorkspaceHost) PaneProject(blk *kit.UIBlock) (agentproto.Project, bool) {
	if blk != nil && blk.ProjectID != "" {
		return h.FindProject(blk.ProjectID)
	}
	return agentproto.Project{}, false
}
func (h *fakeWorkspaceHost) BlockWorkspaceServerID(blk *kit.UIBlock) string { return kit.LocalServerID }
func (h *fakeWorkspaceHost) TerminalBlockCwd(blk *kit.UIBlock) string       { return "" }
func (h *fakeWorkspaceHost) PrimaryChatBlockInWindow(win *kit.WorkspaceWindow) *kit.UIBlock {
	if win == nil || h.layout == nil {
		return nil
	}
	for _, id := range kit.LeafBlockIDsInWindow(win) {
		if b := h.layout.Blocks[id]; b != nil && b.Kind == kit.BlockKindAgentChat && !b.Companion {
			return b
		}
	}
	return nil
}
func (h *fakeWorkspaceHost) InitTerminalBlockDefaults(dst, src *kit.UIBlock) {
	if dst != nil {
		h.terminalInited = append(h.terminalInited, dst.ID)
	}
}
func (h *fakeWorkspaceHost) TerminalMarkPendingFocus(blockID string, userInitiated bool) {
	h.terminalFocused = append(h.terminalFocused, blockID)
}
func (h *fakeWorkspaceHost) RootCompanionParentID(sessionID string) string { return "" }
func (h *fakeWorkspaceHost) MobilePendingApprovalItems(locales.Messages) []kit.MobileApprovalCardItem {
	return nil
}
func (h *fakeWorkspaceHost) MobileTotalPendingCount() int { return 0 }
func (h *fakeWorkspaceHost) MobileRespondApproval(string, string, agentproto.RequestDecision) {}
func (h *fakeWorkspaceHost) MobileHostCards(locales.Messages) []kit.MobileHostCardItem {
	return nil
}
func (h *fakeWorkspaceHost) MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo { return nil }
func (h *fakeWorkspaceHost) MobileOpenRemoteDesktopHost(string, string)               {}
func (h *fakeWorkspaceHost) MobileToggleRemoteDesktopPiP(string)                      {}
func (h *fakeWorkspaceHost) MobileDisconnectRemoteDesktop(string)                     {}
func (h *fakeWorkspaceHost) MobileOpenPairHostEntry()                                 {}
func (h *fakeWorkspaceHost) MobileUserProjects() []agentproto.Project { return h.projectsList }
func (h *fakeWorkspaceHost) MobileVisibleSessions() []agentproto.Session              { return nil }
func (h *fakeWorkspaceHost) MobileServerLabel(serverID string) string                 { return serverID }
func (h *fakeWorkspaceHost) MobileEngineDisplayLabel(_ locales.Messages, engine string) string {
	return engine
}
func (h *fakeWorkspaceHost) MobileAvailableEngines(locales.Messages, string) []kit.MobileEngineOption {
	return []kit.MobileEngineOption{{ID: "codex", Label: "Codex", Installed: true}}
}
func (h *fakeWorkspaceHost) MobileEnsureEnginesForProject(projectID string) {
	h.ensuredEngineProj = append(h.ensuredEngineProj, projectID)
}
func (h *fakeWorkspaceHost) MobileOpenSessionInThread(string) {}
func (h *fakeWorkspaceHost) MobileCreateCrossDeviceSession(string, string, string, string, bool) string {
	return ""
}
func (h *fakeWorkspaceHost) MobileSideChatsFor(string) []agentproto.Session { return nil }
func (h *fakeWorkspaceHost) MobileToggleAppearance(*ui.Context) {}
func (h *fakeWorkspaceHost) MobileRenderUsageTab(*ui.Context, *ui.Theme, kit.Palette, kit.UIMetrics, float32) {
}
func (h *fakeWorkspaceHost) MobileActivateUsageTab()                {}
func (h *fakeWorkspaceHost) MobileDeactivateUsageTab()              {}
func (h *fakeWorkspaceHost) MobileScrollUsageTabToTop(bool)         {}
func (h *fakeWorkspaceHost) SessionPinned(string) bool { return false }
func (h *fakeWorkspaceHost) ToggleSessionPin(string)                    {}
func (h *fakeWorkspaceHost) SessionCopyID(string) string                { return "" }
func (h *fakeWorkspaceHost) RenameSession(string, string)               {}
func (h *fakeWorkspaceHost) RegenerateSessionTitle(string)              {}
func (h *fakeWorkspaceHost) RuntimeReady() bool                        { return false }
func (h *fakeWorkspaceHost) RequestArchiveWithCheck(string)             {}
func (h *fakeWorkspaceHost) Motion() int                                { return int(kit.MotionOff) }
func (h *fakeWorkspaceHost) Tx(*ui.Context) locales.Messages            { return locales.In("en") }
func (h *fakeWorkspaceHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(0, t, p)
}
func (h *fakeWorkspaceHost) UseGlassMaterial() bool                            { return false }
func (h *fakeWorkspaceHost) CreationModeEnabled() bool                         { return false }
func (h *fakeWorkspaceHost) BlurChatInputs(*ui.Context) bool                   { return false }
func (h *fakeWorkspaceHost) TerminalBlurAllViews(*ui.Context) bool             { return false }
func (h *fakeWorkspaceHost) ExtMatchesSidebarAction(any, string, string) bool { return false }
func (h *fakeWorkspaceHost) ThreadDetailsOpenWorkspacePopover(_ *ui.Context, blockID, _ string) {
	h.threadDetailsCalls = append(h.threadDetailsCalls, blockID)
}
func (h *fakeWorkspaceHost) ExtEnabledSidebarActions(string) []RightPanelExtensionAction {
	return nil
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

	ctrl.syncNewTaskDraftDefaults(&ctrl.PhoneShell.NewTask, projects, locales.In("en"))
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
	ctrl := New(host)
	wl := ctrl.EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := host.PrimaryChatBlockInWindow(win)
	chatBlk.SessionID = "sess-bound-1"

	tt := ui.NewTesterWith(func(c *ui.Context) {
		ui.Row(c).Fill().Center().Children(func() {
			ctrl.renderPhoneThreadNavTitleButton(c, kit.Colors(false), locales.In("en"), wl, win, phoneThreadNavMeta{
				menuBlk:   chatBlk,
				sessTitle: "Optimize 120Hz",
				subtitle:  "Mac Studio · main · Codex",
			}, true)
		})
	}, 402, 64, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	tt.Frame()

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

