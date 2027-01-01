package workspace

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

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

	ctrl.ReturnToPhoneSessionList()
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

	ctrl, tt := newTaskSheet(t, host)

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
	tt.ClickAt(middle(sumBtn.Bounds))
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

	var bar threadNav
	tt := ui.NewTesterWith(func() {
		bar = ctrl.threadNav(win)
		kit.InLook(func() {
			kit.SetWorkspacePresentation(true, false, false)
			kit.SetMotionContext(kit.MotionOff)
		}, func() {
			f := &phone{pen: ctrl.pen(kit.Theme(), kit.Colors(false), kit.Metrics(true)), barH: live.Just(float32(52))}
			ui.Row().Style(filled, s.Justify(s.Center), s.Padding(0, 12)).Children(func() {
				(&chatBar{phone: f, win: win, now: func() threadNav { return ctrl.threadNav(win) }}).renderTitle("sess-bound-1")
			})
		})
	}, 402, 64, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	t.Cleanup(tt.Close)
	tt.Frame()

	if bar.engine != agentproto.EngineAntigravity {
		t.Fatalf("expected the agent=%q, got %q", agentproto.EngineAntigravity, bar.engine)
	}
	if bar.devices.Files != "mac-studio" || bar.subtitle != "wt" {
		t.Fatalf("expected the computer in the capsule and the branch beside it, got %+v, %q", bar.devices, bar.subtitle)
	}
	if !tt.HasText("mac-studio") || !tt.HasText("wt") || tt.HasText("Antigravity ·") {
		t.Fatalf("expected the engine logo instead of the engine name; texts=%v", tt.Texts())
	}
	saveWorkspaceTestSnapshot(t, tt, "phone-thread-nav-title-402")

	titleBtn, ok := tt.AccessByRole(ui.RoleButton, "Optimize 120Hz")
	if !ok {
		t.Fatalf("missing phone thread title button; texts=%v", tt.Texts())
	}
	tt.ClickAt(middle(titleBtn.Bounds))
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

	tx := locales.In("en")
	ctrl, tt := newTaskSheet(t, host)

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
	tt.ClickAt(middle(swEl.Bounds))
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
	tt.ClickAt(middle(dropBtn.Bounds))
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
	tt.ClickAt(middle(pickEl.Bounds))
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
	tt.ClickAt(middle(dropBtn.Bounds))
	tt.Frame()
	if !tt.HasText("origin/main") {
		t.Fatalf("expected full branch list when reopening dropdown via chevron; texts=%v", tt.Texts())
	}

	// Clear branch via clear button, then focus input and type to filter branches.
	clearBtn, ok := tt.AccessByRole(ui.RoleButton, tx.MobileNewTaskBranchClear())
	if !ok {
		t.Fatalf("missing clear branch button; texts=%v", tt.Texts())
	}
	tt.ClickAt(middle(clearBtn.Bounds))
	tt.Frame()
	if ctrl.PhoneShell.NewTask.Branch != "" {
		t.Fatalf("expected cleared Branch, got %q", ctrl.PhoneShell.NewTask.Branch)
	}

	inEl, ok := tt.AccessByRole(ui.RoleTextField, tx.MobileNewTaskBaseBranchCurrentFmt("wt"))
	if !ok {
		t.Fatalf("missing base branch text input; texts=%v", tt.Texts())
	}
	tt.ClickAt(middle(inEl.Bounds))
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
	tt.ClickAt(middle(sumBtn.Bounds))
	tt.Frame()
	secProj, ok := tt.AccessByRole(ui.RoleButton, "SecondRepo")
	if !ok {
		t.Fatalf("missing SecondRepo option; texts=%v", tt.Texts())
	}
	tt.ClickAt(middle(secProj.Bounds))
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

// newTaskSheet shows the sheet of a new session over a phone's home.
func newTaskSheet(t *testing.T, host *fakeWorkspaceHost) (*Controller, *ui.Tester) {
	t.Helper()
	x := openWindow(t, host, 402, 874, true, func(x *window) {
		x.w.NavA.PhoneOnSessionList = true
		x.w.PhoneShell.ActiveModal = kit.PhoneModalNewTask
	})
	return x.w, x.Tester
}

func middle(r ui.Rect) ui.Point { return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2} }
