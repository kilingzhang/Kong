package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	chat "kong/internal/ui/chat"

	"kong/internal/agentproto"

	"os"
	"path/filepath"

	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

type sidebarTestEnv struct {
	a     *app
	tt    *testpreview.Tester
	svc   *agentsvc.Service
	dir   string
	proj1 agentproto.Project
	proj2 agentproto.Project
	s1    agentproto.Session
	s2    agentproto.Session
	s3    agentproto.Session
}

func setupSidebarTestWorkspace(t *testing.T, lang string) *sidebarTestEnv {
	t.Helper()
	tmp := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: filepath.Join(tmp, "state")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	dir1 := filepath.Join(tmp, "alpha-repo")
	dir2 := filepath.Join(tmp, "beta-docs")
	for _, d := range []string{dir1, dir2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p1, _, err := svc.AddProject("Alpha Repo", dir1)
	if err != nil {
		t.Fatal(err)
	}
	p2, _, err := svc.AddProject("Beta Docs", dir2)
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := svc.CreateSession(p1.ID, "Fix Sidebar Search", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, _, err := svc.CreateSession(p1.ID, "Refactor Pin Storage", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s3, snap, err := svc.CreateSession(p2.ID, "Update Navigation Spec", "", "")
	if err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = lang
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(svc)
	a.chatCtrl().ApplyAgentIndex(snap)

	sv2 := a.chatCtrl().State.EnsureSessionView(s2.ID)
	sv2.Hydration.Hydrated = true
	sv2.Items = append(sv2.Items, &chat.AgentRenderItem{
		ID:   "msg-hydrated-1",
		Kind: "assistant",
		Text: "Fractional LexRankOrdering key persists cleanly.",
	})

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	return &sidebarTestEnv{
		a: a, tt: tt, svc: svc, dir: tmp,
		proj1: p1, proj2: p2,
		s1: s1, s2: s2, s3: s3,
	}
}

func findInPopup(tt *testpreview.Tester, role ui.AccessRole, name string) (ui.Rect, bool) {
	all := tt.AccessAll()
	var popupRect ui.Rect
	foundPopup := false
	for _, info := range all {
		if info.Role == ui.RolePopup {
			popupRect = info.Bounds
			foundPopup = true
			break
		}
	}
	if !foundPopup {
		return ui.Rect{}, false
	}
	for _, info := range all {
		if (info.Role == role) && info.Name == name {
			cx := info.Bounds.X + info.Bounds.W/2
			cy := info.Bounds.Y + info.Bounds.H/2
			if cx >= popupRect.X && cx <= popupRect.X+popupRect.W && cy >= popupRect.Y && cy <= popupRect.Y+popupRect.H {
				return info.Bounds, true
			}
		}
	}
	return ui.Rect{}, false
}

func findSidebarButton(tt *testpreview.Tester, name string) (ui.Rect, bool) {
	maxX := workspace.SideColumnWidth + kit.Metrics(false).SidebarWidth + 2
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == name && info.Bounds.X+info.Bounds.W <= maxX && info.Bounds.Y >= 36 {
			return info.Bounds, true
		}
	}
	return ui.Rect{}, false
}

func TestSidebarSearchKeyboardAndFilterScope(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.tx()

	a.prefs.Shortcuts.Set("client.sidebar.filter.focus", "cmd+shift+f")
	click(t, tt, m.HideSidebar())
	tt.Frame()
	if !a.collapsed {
		t.Fatal("expected sidebar collapsed")
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyF)
	tt.Frame()
	if a.collapsed {
		t.Fatal("expected client.sidebar.filter.focus to expand collapsed sidebar")
	}

	tt.Type("LexRankOrdering")
	tt.Frame()
	if a.chatCtrl().State.SearchQuery != "LexRankOrdering" {
		t.Fatalf("expected searchQuery typed via focus shortcut, got %q", a.chatCtrl().State.SearchQuery)
	}
	if !tt.HasText("Refactor Pin Storage") || tt.HasText("Update Navigation Spec") {
		t.Fatalf("expected hydrated message search match for s2 only, texts=%v", tt.Texts())
	}

	click(t, tt, m.SidebarSearchClear())
	tt.Frame()
	if a.chatCtrl().State.SearchQuery != "" || !tt.HasText("Update Navigation Spec") {
		t.Fatalf("expected search clear to restore full list, query=%q", a.chatCtrl().State.SearchQuery)
	}
	tt.Type("a")
	tt.Frame()
	if a.chatCtrl().State.SearchQuery != "a" {
		t.Fatalf("expected search input to retain focus after clicking clear, query=%q", a.chatCtrl().State.SearchQuery)
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chatCtrl().State.SearchQuery != "" {
		t.Fatalf("expected Escape to clear non-empty query, got %q", a.chatCtrl().State.SearchQuery)
	}

	click(t, tt, m.SidebarSearchLabel())
	tt.Frame()
	tt.Type("Session")
	tt.Frame()
	if !tt.HasText(m.SidebarSearchEmpty()) {
		t.Fatalf("expected empty search state message %q", m.SidebarSearchEmpty())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Type("Alpha")
	tt.Frame()
	matches := a.chatCtrl().AgentMatchingSessions(a.chatCtrl().State.SearchQuery)
	if len(matches) != 2 {
		t.Fatalf("expected 2 matches for 'Alpha', got %d", len(matches))
	}
	if a.chatCtrl().State.SidebarSearch.SearchHighlightIdx != 0 {
		t.Fatalf("expected initial searchHighlightIdx=0, got %d", a.chatCtrl().State.SidebarSearch.SearchHighlightIdx)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if a.chatCtrl().State.SidebarSearch.SearchHighlightIdx != 1 {
		t.Fatalf("expected searchHighlightIdx=1 after ArrowDown, got %d", a.chatCtrl().State.SidebarSearch.SearchHighlightIdx)
	}
	expectedTarget := matches[1].ID
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID; a.wsCtrl().EnsureLayout().Blocks[got].SessionID != expectedTarget {
		t.Fatalf("expected Enter to bind highlighted session %s, got %s", expectedTarget, a.wsCtrl().EnsureLayout().Blocks[got].SessionID)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	click(t, tt, m.SidebarProjectFilter())
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("expected Project Filter popover open")
	}
	popSearch, ok := findInPopup(tt, ui.RoleTextField, m.SidebarProjectSearchPlaceholder())
	if !ok {
		t.Fatal("missing search input inside Project Filter popover")
	}
	tt.ClickAt(ui.Point{X: popSearch.X + popSearch.W/2, Y: popSearch.Y + popSearch.H/2})
	tt.Frame()
	tt.Type("Beta")
	tt.Frame()
	if _, ok := findInPopup(tt, ui.RoleButton, "Beta Docs"); !ok {
		t.Fatal("expected Beta Docs in filtered project list")
	}
	if _, ok := findInPopup(tt, ui.RoleButton, "Alpha Repo"); ok {
		t.Fatal("did not expect Alpha Repo after filtering popover by 'Beta'")
	}

	betaBtn, _ := findInPopup(tt, ui.RoleButton, "Beta Docs")
	tt.ClickAt(ui.Point{X: betaBtn.X + betaBtn.W/2, Y: betaBtn.Y + betaBtn.H/2})
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("clicking a project in filter popover should keep popover open for multi-select")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("Escape should close filter popover")
	}
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[env.proj2.ID] {
		t.Fatalf("expected filter scoped to proj2, got %+v", a.chatCtrl().State.SidebarSearch.ProjectFilterIDs)
	}
	if _, ok := tt.Find(m.SidebarProjectFilterActive("Beta Docs")); !ok {
		t.Fatalf("expected active filter button tooltip/label for Beta Docs")
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Alpha Repo" && info.Bounds.X+info.Bounds.W < workspace.SideColumnWidth+280 {
			t.Fatalf("expected Alpha Repo hidden from sidebar when filtered, found %+v", info.Bounds)
		}
	}
	_, hasAlphaSess := findSidebarButton(tt, "Fix Sidebar Search")
	_, hasBetaSess := findSidebarButton(tt, "Update Navigation Spec")
	if hasAlphaSess || !hasBetaSess {
		t.Fatalf("expected Alpha Repo sessions hidden and Beta Docs visible in sidebar when filtered: alphaSess=%v betaSess=%v", hasAlphaSess, hasBetaSess)
	}

	click(t, tt, m.SidebarSearchLabel())
	tt.Frame()
	tt.Type("Refactor Pin")
	tt.Frame()
	if !tt.HasText(m.SidebarSearchEmpty()) || !tt.HasText(m.SidebarShowAllProjects()) {
		t.Fatal("expected scoped empty state with Show All Projects button")
	}
	click(t, tt, m.SidebarShowAllProjects())
	tt.Frame()
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 0 || !tt.HasText("Refactor Pin Storage") {
		t.Fatal("clicking Show All Projects should clear filter and immediately reveal matching sessions")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	click(t, tt, m.SidebarProjectFilter())
	tt.Frame()
	alphaPop, ok := findInPopup(tt, ui.RoleButton, "Alpha Repo")
	if !ok {
		t.Fatal("missing Alpha Repo in filter popover")
	}
	tt.ClickAt(ui.Point{X: alphaPop.X + alphaPop.W/2, Y: alphaPop.Y + alphaPop.H/2})
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("clicking project row should keep filter popover open for multi-select")
	}
	betaPop, _ := findInPopup(tt, ui.RoleButton, "Beta Docs")
	tt.ClickAt(ui.Point{X: betaPop.X + betaPop.W/2, Y: betaPop.Y + betaPop.H/2})
	tt.Frame()
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 2 {
		t.Fatalf("expected 2 selected projects in multi-filter, got %d", len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs))
	}
	if _, ok := tt.Find(m.SidebarProjectFilterMulti("2")); !ok {
		t.Fatal("expected multi-project filter button label count=2")
	}

	tt.ClickAt(ui.Point{X: alphaPop.X + alphaPop.W/2, Y: alphaPop.Y + alphaPop.H/2})
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen || len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[env.proj2.ID] {
		t.Fatalf("expected toggling Alpha Repo off to leave only Beta Docs selected, open=%v ids=%+v", a.chatCtrl().State.SidebarSearch.ProjectFilterOpen, a.chatCtrl().State.SidebarSearch.ProjectFilterIDs)
	}
	allBtn, ok := findInPopup(tt, ui.RoleButton, m.SidebarAllProjects())
	if !ok {
		t.Fatal("missing All Projects row in filter popover")
	}
	tt.ClickAt(ui.Point{X: allBtn.X + allBtn.W/2, Y: allBtn.Y + allBtn.H/2})
	tt.Frame()
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 0 || a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatalf("All Projects should clear filter and close popover, filter=%+v open=%v", a.chatCtrl().State.SidebarSearch.ProjectFilterIDs, a.chatCtrl().State.SidebarSearch.ProjectFilterOpen)
	}

	a.chatCtrl().BindActivePaneToSession(env.s1.ID)
	tt.Frame()
	a.chatCtrl().BindActivePaneToSession(env.s3.ID)
	tt.Frame()
	a.chatCtrl().AgentSetSingleProjectFilter(env.proj2.ID)
	tt.Frame()
	if tt.HasText("Fix Sidebar Search") {
		t.Fatal("expected Alpha Repo session filtered out before history back")
	}
	tt.Key(ui.Super, ui.KeyBracketLeft)
	tt.Frame()
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 0 || !tt.HasText("Fix Sidebar Search") {
		t.Fatal("navigating back to an out-of-scope session must widen/clear project filter so the destination is visible")
	}
}

func TestPinningSessionsProjectsAndPersistence(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.tx()

	if err := tt.RightClick("Refactor Pin Storage"); err != nil {
		t.Fatalf("RightClick s2 failed: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentPinSession()); err != nil {
		t.Fatalf("ChooseMenuItem Pin Session failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.SidebarPinnedShelf()) {
		t.Fatal("expected Pinned shelf header after pinning session")
	}

	tt.MoveTo(ui.Point{X: 650, Y: 320})
	a.chatCtrl().BindActivePaneToSession(env.s1.ID)
	tt.Frame()
	tt.Key(ui.Super|ui.Alt, ui.KeyP)
	tt.Frame()

	pinnedHdr, ok := tt.Find(m.SidebarPinnedShelf())
	recentsHdr, okRec := tt.Find(m.SidebarRecentsShelf())
	newChat, okNew := findSidebarButton(tt, m.SidebarNewChat())
	if !ok || !okRec || !okNew || newChat.Y+newChat.H > pinnedHdr.Y || pinnedHdr.Y >= recentsHdr.Y {
		t.Fatalf("expected Pinned between New chat and Recents: new=%+v pinned=%+v recents=%+v", newChat, pinnedHdr, recentsHdr)
	}

	pinned := a.chatCtrl().AgentPinnedSessions(localServerID)
	if len(pinned) != 2 {
		t.Fatalf("expected 2 pinned sessions, got %d", len(pinned))
	}
	firstTitle := pinned[0].Title
	secondTitle := pinned[1].Title
	firstPinnedRow, ok := findSidebarButton(tt, firstTitle)
	if !ok {
		t.Fatalf("missing top pinned row %q", firstTitle)
	}
	tt.RightClickAt(ui.Point{X: firstPinnedRow.X + firstPinnedRow.W/2, Y: firstPinnedRow.Y + firstPinnedRow.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMovePinUp()); err != nil {
		t.Fatalf("expected Move Up to stay clickable on the first pinned item, got %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(m.AgentPinMoveBlockedTop()) {
		t.Fatal("expected a toast explaining that the row is already first in pinned")
	}
	tt.RightClickAt(ui.Point{X: firstPinnedRow.X + firstPinnedRow.W/2, Y: firstPinnedRow.Y + firstPinnedRow.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMovePinDown()); err != nil {
		t.Fatalf("ChooseMenuItem Move Down failed: %v", err)
	}
	tt.Frame()
	pinnedAfterMove := a.chatCtrl().AgentPinnedSessions(localServerID)
	if pinnedAfterMove[0].Title != secondTitle || pinnedAfterMove[1].Title != firstTitle {
		t.Fatalf("Move Down did not swap pinned order: got [%s, %s]", pinnedAfterMove[0].Title, pinnedAfterMove[1].Title)
	}

	tt.RightClickAt(ui.Point{X: firstPinnedRow.X + firstPinnedRow.W/2, Y: firstPinnedRow.Y + firstPinnedRow.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentCopyPath()); err != nil {
		t.Fatalf("ChooseMenuItem Copy Path failed: %v", err)
	}
	tt.Frame()
	if tt.Clipboard() != env.proj1.RootPath {
		t.Fatalf("expected clipboard %q, got %q", env.proj1.RootPath, tt.Clipboard())
	}

	recentsHdr, okRec = tt.Find(m.SidebarRecentsShelf())
	if !okRec {
		t.Fatal("missing Recents shelf header")
	}
	maxX := workspace.SideColumnWidth + kit.Metrics(false).SidebarWidth + 2
	unpinBtns := make([]ui.AccessInfo, 0)
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.AgentUnpinSession() && info.Bounds.X+info.Bounds.W <= maxX && info.Bounds.Y < recentsHdr.Y {
			unpinBtns = append(unpinBtns, info)
		}
	}
	if len(unpinBtns) != 2 {
		t.Fatalf("expected 2 inline Unpin Session buttons in Pinned shelf, got %d", len(unpinBtns))
	}
	tt.ClickAt(ui.Point{X: unpinBtns[0].Bounds.X + unpinBtns[0].Bounds.W/2, Y: unpinBtns[0].Bounds.Y + unpinBtns[0].Bounds.H/2})
	tt.Frame()
	if got := len(a.chatCtrl().AgentPinnedSessions(localServerID)); got != 1 {
		t.Fatalf("expected 1 pinned session remaining after 1-click unpin, got %d", got)
	}

	remaining := a.chatCtrl().AgentPinnedSessions(localServerID)[0]
	a.chatCtrl().AgentArchiveSession(remaining.ID)
	tt.Frame()
	if len(a.chatCtrl().AgentPinnedSessions(localServerID)) != 0 || tt.HasText(m.SidebarPinnedShelf()) {
		t.Fatal("archiving last pinned session should remove Pinned shelf")
	}

	click(t, tt, m.SidebarProjectFilter())
	tt.Frame()
	betaBefore, okBeta := findInPopup(tt, ui.RoleButton, "Beta Docs")
	alphaBefore, okAlpha := findInPopup(tt, ui.RoleButton, "Alpha Repo")
	if !okBeta || !okAlpha || alphaBefore.Y >= betaBefore.Y {
		t.Fatalf("expected Alpha Repo above Beta Docs in Projects popover before pin: alpha=%+v(%v) beta=%+v(%v)", alphaBefore, okAlpha, betaBefore, okBeta)
	}
	tt.RightClickAt(ui.Point{X: betaBefore.X + betaBefore.W/2, Y: betaBefore.Y + betaBefore.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentPinProject()); err != nil {
		t.Fatalf("ChooseMenuItem Pin Project failed: %v", err)
	}
	tt.Frame()
	betaAfter, _ := findInPopup(tt, ui.RoleButton, "Beta Docs")
	alphaAfter, _ := findInPopup(tt, ui.RoleButton, "Alpha Repo")
	if betaAfter.Y >= alphaAfter.Y {
		t.Fatalf("pinned project Beta Docs should sort before Alpha Repo in Projects popover: beta=%+v alpha=%+v", betaAfter, alphaAfter)
	}

	click(t, tt, m.AgentUnpinProject())
	tt.Frame()
	if proj, _ := a.chatCtrl().AgentFindProject(env.proj2.ID); proj.PinnedAt != nil {
		t.Fatal("expected clicking inline Unpin Project button to clear project pin")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	a.chatCtrl().SetAgentSessionStatus(env.s3.ID, "running", "")
	tt.Frame()
	if !tt.HasText(m.SidebarWorkingShelf()) {
		t.Fatalf("expected Working shelf header when session is running, texts=%v", tt.Texts())
	}
	a.chatCtrl().SetAgentSessionStatus(env.s3.ID, "idle", "")
	tt.Frame()

	a.chatCtrl().AgentSetProjectPinned(env.proj2.ID, true)
	a.chatCtrl().AgentSetSessionPinned(env.s3.ID, true)
	reloaded, err := agentsvc.NewStore(filepath.Join(env.dir, "state", "agent_store.json"))
	if err != nil {
		t.Fatalf("NewStore reload failed: %v", err)
	}
	snap := reloaded.Snapshot()
	if len(snap.Projects) < 2 || snap.Projects[0].ID != env.proj2.ID || snap.Projects[0].PinnedAt == nil {
		t.Fatalf("reloaded store did not persist project pin/order: %+v", snap.Projects)
	}
	foundPinnedSess := false
	for _, s := range snap.Sessions {
		if s.ID == env.s3.ID && s.PinnedAt != nil && s.PinOrderKey != "" {
			foundPinnedSess = true
		}
	}
	if !foundPinnedSess {
		t.Fatal("reloaded store did not preserve session PinnedAt / PinOrderKey")
	}
}

func TestWorkspaceNavigationBackForwardSwipeAndModes(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.tx()

	a.chatCtrl().State.PaletteNav.NavHistory = nil
	a.chatCtrl().State.PaletteNav.NavIndex = -1
	a.chatCtrl().RecordWorkspaceNav()
	tt.Frame()

	if _, okBack := tt.AccessByRole(ui.RoleButton, m.NavBack()); okBack {
		t.Fatal("expected minimalist titlebar to omit NavBack button")
	}
	if _, okFwd := tt.AccessByRole(ui.RoleButton, m.NavForward()); okFwd {
		t.Fatal("expected minimalist titlebar to omit NavForward button")
	}

	click(t, tt, "Refactor Pin Storage")
	tt.Frame()
	previewFile := filepath.Join(env.proj1.RootPath, "README.md")
	if err := os.WriteFile(previewFile, []byte("# Kong Navigation Test\nline 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock("", env.proj1.RootPath, kit.FilePreviewTarget{Path: previewFile, Line: 2})
	tt.Frame()
	click(t, tt, "Update Navigation Spec")
	tt.Frame()

	tt.Key(ui.Super, ui.KeyBracketLeft)
	tt.Frame()
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if tab := a.wsCtrl().ActiveRightPanelSubBlock(blk); tab == nil || tab.FilePath != previewFile {
		t.Fatalf("Back #1 expected the Right Panel on %q, got kind=%q tab=%+v", previewFile, blk.Kind, tab)
	}

	tt.Key(0, ui.KeyBack)
	tt.Frame()
	blk = a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk.SessionID != env.s2.ID {
		t.Fatalf("KeyBack expected session %s, got %s", env.s2.ID, blk.SessionID)
	}

	tt.Key(ui.Super, ui.KeyBracketLeft)
	tt.Frame()
	blk = a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk.SessionID != env.s1.ID {
		t.Fatalf("⌘[ expected session %s, got %s", env.s1.ID, blk.SessionID)
	}

	tt.Key(ui.Super, ui.KeyBracketRight)
	tt.Frame()
	if blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk.SessionID != env.s2.ID {
		t.Fatalf("⌘] expected session %s, got %s", env.s2.ID, blk.SessionID)
	}

	tt.Scroll(ui.Point{X: 650, Y: 320}, 45, 0)
	tt.Frame()
	if a.swipe.dir != 1 {
		t.Fatalf("expected swipeDir=+1 during mid-forward swipe, got %d", a.swipe.dir)
	}
	tt.Scroll(ui.Point{X: 650, Y: 320}, 45, 0)
	tt.Frame()
	blk = a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if tab := a.wsCtrl().ActiveRightPanelSubBlock(blk); tab == nil || tab.Kind != blockKindFilePreview {
		t.Fatalf("swipe forward expected File Preview, got kind=%q sess=%s", blk.Kind, blk.SessionID)
	}

	tt.Scroll(ui.Point{X: 650, Y: 320}, -90, 0)
	tt.Frame()
	if blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk.SessionID != env.s2.ID {
		t.Fatalf("swipe back expected s2, got %s", blk.SessionID)
	}

	s4, snap, err := env.svc.CreateSession(env.proj2.ID, "Branched Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()
	click(t, tt, "Branched Thread")
	tt.Frame()
	if a.chatCtrl().State.PaletteNav.NavIndex != len(a.chatCtrl().State.PaletteNav.NavHistory)-1 {
		t.Fatalf("expected forward history truncated after branching: idx=%d len=%d", a.chatCtrl().State.PaletteNav.NavIndex, len(a.chatCtrl().State.PaletteNav.NavHistory))
	}

	tt.Key(ui.Super, ui.KeyBracketLeft)
	tt.Frame()
	tt.Key(ui.Super, ui.KeyBracketLeft)
	tt.Frame()
	if blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk.SessionID != env.s1.ID {
		t.Fatalf("expected ⌘[ back to s1, got %s", blk.SessionID)
	}

	a.chatCtrl().AgentArchiveSession(env.s2.ID)
	tt.Frame()
	for _, e := range a.chatCtrl().State.PaletteNav.NavHistory {
		if e.SessionID == env.s2.ID {
			t.Fatalf("archived session %s still in navHistory", env.s2.ID)
		}
	}

	for _, cfg := range []struct {
		lang     string
		dark     bool
		material int
		motion   kit.MotionMode
		reduce   bool
	}{
		{"en", false, 0, kit.MotionOff, false},
		{"zh-Hans", true, 0, kit.MotionSnappy, true},
		{"zh-Hans", false, 1, kit.MotionOff, false},
	} {
		a.setLanguage(cfg.lang)
		a.material = cfg.material
		a.motion = int(cfg.motion)
		if cfg.dark {
			a.prefs.Interface.Scheme = 2
		} else {
			a.prefs.Interface.Scheme = 1
		}
		tt.SetDark(cfg.dark)
		tt.SetPreferences(ui.Preferences{ReduceMotion: cfg.reduce})
		if !a.collapsed {
			click(t, tt, a.tx().HideSidebar())
		}
		tt.Frame()
		cm := a.tx()
		tg, okTg := tt.Find(cm.ShowSidebar())
		if !okTg {
			t.Fatalf("cfg=%+v missing collapsed sidebar toggle", cfg)
		}
		var badge ui.Rect
		okBadge := false
		for _, info := range tt.AccessAll() {
			if info.Name == cm.AgentHeaderProjectCrumb("Alpha Repo") && info.Bounds.W > 0 && info.Bounds.Y < 48 {
				badge = info.Bounds
				okBadge = true
				break
			}
		}
		if !okBadge || badge.X-(tg.X+tg.W) < 12 {
			t.Fatalf("cfg=%+v collapsed pane badge did not clear sidebar toggle: tg=%+v badge=%+v", cfg, tg, badge)
		}

		click(t, tt, cm.ShowSidebar())
		tt.Frame()
		if a.collapsed {
			t.Fatalf("cfg=%+v expected 1-frame expand under MotionOff/ReduceMotion", cfg)
		}
		if _, ok := tt.Find(s4.Title); !ok {
			t.Fatalf("cfg=%+v missing sidebar session after 1-frame expand", cfg)
		}
	}
}

func TestSidebarUnreadToggleAndLifecycle(t *testing.T) {
	var threadSeq atomic.Int64
	var turnSeq atomic.Int64
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			tid := fmt.Sprintf("thr-unread-%d", threadSeq.Add(1))
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               h.repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": tid, "projectId": nil, "sessionId": "sess-" + tid, "cliVersion": "1.0.0",
					"createdAt": 1700000000, "cwd": h.repoDir, "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
					"updatedAt": 1700000000, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			turnID := fmt.Sprintf("turn-unread-%d", turnSeq.Add(1))
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	})

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	tt := newTester(t, a)
	m := a.tx()

	proj1, _, err := h.svc.AddProject("Alpha Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	proj2Dir := filepath.Join(t.TempDir(), "beta-docs")
	if err := os.MkdirAll(proj2Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	proj2, _, err := h.svc.AddProject("Beta Docs", proj2Dir)
	if err != nil {
		t.Fatal(err)
	}

	runTurnAndComplete := func(projID, title, turnStatus string) agentproto.Session {
		t.Helper()
		sess, _, err := h.svc.CreateSession(projID, title, "gpt-5.4", "medium")
		if err != nil {
			t.Fatal(err)
		}
		_, turnID, err := h.svc.StartTurn(context.Background(), sess.ID, "run", "gpt-5.4", "medium")
		if err != nil {
			t.Fatal(err)
		}
		started, _, ok := h.svc.FindSession(sess.ID)
		if !ok || started.ActiveNativeThreadID() == "" {
			t.Fatalf("expected started session %q to own a thread, got %+v", title, started)
		}
		h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
			"threadId": started.ActiveNativeThreadID(),
			"turn":     map[string]any{"id": turnID, "status": turnStatus, "items": []any{}},
		})
		h.waitForEvent(t, a, tt, "turn_completed")
		doneSess, _, _ := h.svc.FindSession(sess.ID)
		return doneSess
	}

	autoErrSess := runTurnAndComplete(proj2.ID, "自动失败结果", "failed")
	time.Sleep(2 * time.Millisecond)
	autoUnreadSess := runTurnAndComplete(proj2.ID, "自动完成结果", "completed")
	time.Sleep(2 * time.Millisecond)
	interruptedSess := runTurnAndComplete(proj2.ID, "已中断会话", "interrupted")
	time.Sleep(2 * time.Millisecond)
	s1, _, err := h.svc.CreateSession(proj1.ID, "Fix Sidebar Search", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, _, err := h.svc.CreateSession(proj1.ID, "Refactor Pin Storage", "", "")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	s3, snap, err := h.svc.CreateSession(proj2.ID, "Update Navigation Spec", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	rowRect := func(title string) ui.Rect {
		t.Helper()
		r, ok := findSidebarButton(tt, title)
		if !ok || r.H == 0 {
			t.Fatalf("missing visible sidebar row %q, texts=%v", title, tt.Texts())
		}
		return r
	}
	titleLine := func(r ui.Rect) ui.Rect {
		r.Y += 4
		r.H = 18
		return r
	}
	assertRowHasColor := func(name string, bounds ui.Rect, want style.Color) {
		t.Helper()
		img := tt.Image()
		rgba := color.RGBA{R: want.R, G: want.G, B: want.B, A: want.A}
		for y := int(bounds.Y); y < int(bounds.Y+bounds.H); y++ {
			for x := int(bounds.X); x < int(bounds.X+bounds.W); x++ {
				if img.RGBAAt(x, y) == rgba {
					return
				}
			}
		}
		t.Fatalf("%s has no pixels with color %v in bounds %+v", name, rgba, bounds)
	}
	assertRowNoColor := func(name string, bounds ui.Rect, forbidden style.Color) {
		t.Helper()
		img := tt.Image()
		rgba := color.RGBA{R: forbidden.R, G: forbidden.G, B: forbidden.B, A: forbidden.A}
		for y := int(bounds.Y); y < int(bounds.Y+bounds.H); y++ {
			for x := int(bounds.X); x < int(bounds.X+bounds.W); x++ {
				if img.RGBAAt(x, y) == rgba {
					t.Fatalf("%s unexpectedly contains color %v at (%d,%d)", name, rgba, x, y)
				}
			}
		}
	}

	s2Rect := rowRect(s2.Title)
	tt.RightClickAt(ui.Point{X: s2Rect.X + s2Rect.W/2, Y: s2Rect.Y + s2Rect.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionUnread()); err != nil {
		t.Fatalf("choose Mark as Unread on s2: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)

	cur2, ok := a.chatCtrl().AgentFindSession(s2.ID)
	if !ok || !cur2.HasUnread {
		t.Fatalf("expected s2 unread, got ok=%v sess=%+v", ok, cur2)
	}
	s2After := rowRect(s2.Title)
	assertRowHasColor("s2 unread green light", titleLine(s2After), kit.SidebarSessionStatusColors(false).Completed)
	if !tt.HasText(m.SidebarUnreadResult()) {
		t.Fatalf("expected %q label for unread row", m.SidebarUnreadResult())
	}
	s3After := rowRect(s3.Title)
	autoUnreadAfter := rowRect(autoUnreadSess.Title)
	autoErrAfter := rowRect(autoErrSess.Title)
	if !(autoErrAfter.Y < s2After.Y && s2After.Y < autoUnreadAfter.Y && autoUnreadAfter.Y < s3After.Y) {
		t.Fatalf("unexpected unread sort order: err=%v s2=%v autoUnread=%v s3=%v", autoErrAfter, s2After, autoUnreadAfter, s3After)
	}

	saveSnapshot(t, tt, "sidebar-unread-light-zh")
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	assertRowHasColor("s2 unread green dark", titleLine(rowRect(s2.Title)), kit.SidebarSessionStatusColors(true).Completed)
	saveSnapshot(t, tt, "sidebar-unread-dark-zh")

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	a.setLanguage("en")
	tt.Frame()
	enM := a.tx()
	if !tt.HasText(enM.SidebarUnreadResult()) {
		t.Fatalf("expected English %q label", enM.SidebarUnreadResult())
	}
	saveSnapshot(t, tt, "sidebar-unread-light-en")
	a.setLanguage("zh-Hans")
	tt.Frame()
	m = a.tx()

	s2After = rowRect(s2.Title)
	tt.RightClickAt(ui.Point{X: s2After.X + s2After.W/2, Y: s2After.Y + s2After.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionRead()); err != nil {
		t.Fatalf("choose Mark as Read on s2: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s2.ID); !ok || cur.HasUnread {
		t.Fatalf("expected s2 unread cleared after Mark as Read, got %+v", cur)
	}
	assertRowNoColor("s2 read clears green", titleLine(rowRect(s2.Title)), kit.SidebarSessionStatusColors(false).Completed)

	intRect := rowRect(interruptedSess.Title)
	tt.RightClickAt(ui.Point{X: intRect.X + intRect.W/2, Y: intRect.Y + intRect.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionUnread()); err != nil {
		t.Fatalf("choose Mark as Unread on interrupted session: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if curInt, ok := a.chatCtrl().AgentFindSession(interruptedSess.ID); !ok || !curInt.HasUnread {
		t.Fatalf("expected interrupted session unread, got %+v", curInt)
	}
	assertRowHasColor("interrupted unread green", titleLine(rowRect(interruptedSess.Title)), kit.SidebarSessionStatusColors(false).Completed)
	intAfter := rowRect(interruptedSess.Title)
	tt.RightClickAt(ui.Point{X: intAfter.X + intAfter.W/2, Y: intAfter.Y + intAfter.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionRead()); err != nil {
		t.Fatalf("choose Mark as Read on interrupted session: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)

	s1Rect := rowRect(s1.Title)
	tt.RightClickAt(ui.Point{X: s1Rect.X + s1Rect.W/2, Y: s1Rect.Y + s1Rect.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionUnread()); err != nil {
		t.Fatalf("choose Mark as Unread on active s1: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if a.chatCtrl().ActiveSidebarSessionID(nil) != s1.ID {
		t.Fatalf("marking active session unread must keep pane bound to %q, got %q", s1.ID, a.chatCtrl().ActiveSidebarSessionID(nil))
	}
	assertRowHasColor("active unread s1 green", titleLine(rowRect(s1.Title)), kit.SidebarSessionStatusColors(false).Completed)

	a.chatCtrl().ApplyAgentIndex(h.svc.Index())
	tt.Frame()
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || !cur.HasUnread {
		t.Fatalf("expected applyAgentIndex not to auto-clear unread on active s1, got %+v", cur)
	}

	s1Rect = rowRect(s1.Title)
	tt.ClickAt(ui.Point{X: s1Rect.X + s1Rect.W/2, Y: s1Rect.Y + s1Rect.H/2})
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || cur.HasUnread {
		t.Fatalf("expected clicking active row to clear unread, got %+v", cur)
	}

	s1Rect = rowRect(s1.Title)
	tt.RightClickAt(ui.Point{X: s1Rect.X + s1Rect.W/2, Y: s1Rect.Y + s1Rect.H/2})
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionUnread()); err != nil {
		t.Fatalf("re-choose Mark as Unread on active s1: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	s3Click := rowRect(s3.Title)
	tt.ClickAt(ui.Point{X: s3Click.X + s3Click.W/2, Y: s3Click.Y + s3Click.H/2})
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || !cur.HasUnread {
		t.Fatalf("expected s1 to stay unread after switching to s3, got %+v", cur)
	}
	s1Reclick := rowRect(s1.Title)
	tt.ClickAt(ui.Point{X: s1Reclick.X + s1Reclick.W/2, Y: s1Reclick.Y + s1Reclick.H/2})
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || cur.HasUnread {
		t.Fatalf("expected clicking s1 to clear unread, got %+v", cur)
	}

	a.winLifecycle.windowMinimized = true
	a.chatCtrl().SetAgentSessionStatus(s1.ID, "running", "")
	a.chatCtrl().SetAgentSessionStatus(s1.ID, "idle", "")
	a.chatCtrl().MarkVisibleActiveSessionRead()
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || !cur.HasUnread {
		t.Fatalf("expected minimized window not to auto-clear unread on active s1, got %+v", cur)
	}
	a.winLifecycle.windowMinimized = false
	a.chatCtrl().MarkVisibleActiveSessionRead()
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || cur.HasUnread {
		t.Fatalf("expected restoring window to clear unread on active s1, got %+v", cur)
	}

	// A chat on a screen nobody sits at is read by nobody. It is read once
	// somebody returns.
	idle := 10 * time.Minute
	a.subsystems.botNotices.idleTime = func() time.Duration { return idle }
	a.chatCtrl().SetAgentSessionStatus(s1.ID, "running", "")
	a.chatCtrl().SetAgentSessionStatus(s1.ID, "idle", "")
	a.chatCtrl().MarkVisibleActiveSessionRead()
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || !cur.HasUnread {
		t.Fatalf("expected an empty screen not to clear unread on active s1, got %+v", cur)
	}
	if got := a.chatCtrl().VisibleChatID(); got != "" {
		t.Fatalf("with nobody at the computer the chat in front = %q", got)
	}
	idle = 0
	a.subsystems.botNotices.started = true
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	a.subsystems.botNotices.started, a.subsystems.botNotices.idleTime = false, nil
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || cur.HasUnread {
		t.Fatalf("expected coming back to the computer to clear unread on active s1, got %+v", cur)
	}

	clk := tt.Now().Add(-36 * time.Hour)
	svcOld, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(t.TempDir(), "state"),
		Now:      func() time.Time { return clk },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svcOld.Close() })
	projOld, _, err := svcOld.AddProject("Old Repo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	oldSess, _, err := svcOld.CreateSession(projOld.ID, "两天前的旧会话", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svcOld.CreateSession(projOld.ID, "两天前的留守会话", "", ""); err != nil {
		t.Fatal(err)
	}
	settledOld, _, err := svcOld.CreateSession(projOld.ID, "已完结待跟进", "", "")
	if err != nil {
		t.Fatal(err)
	}
	settledOld, _, err = svcOld.SetSessionSettled(settledOld.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	clk = tt.Now()
	recentOld, snapOld, err := svcOld.CreateSession(projOld.ID, "当前会话", "", "")
	if err != nil {
		t.Fatal(err)
	}

	aOld := newApp()
	aOld.prefs.Interface.Language = "zh-Hans"
	aOld.motion = int(kit.MotionOff)
	aOld.setTestAgentService(svcOld)
	aOld.chatCtrl().ApplyAgentIndex(snapOld)
	ttOld := newTester(t, aOld)
	aOld.chatCtrl().BindActivePaneToSession(recentOld.ID)
	ttOld.Frame()
	mOld := aOld.tx()

	if btn, ok := findSidebarButton(ttOld, oldSess.Title); ok && btn.H > 0 {
		t.Fatalf("expected >24h session hidden in collapsed Older drawer, got %+v", btn)
	}
	click(t, ttOld, mOld.SidebarOlderShelf())
	ttOld.Frame()
	oldRect, ok := findSidebarButton(ttOld, oldSess.Title)
	if !ok || oldRect.H == 0 {
		t.Fatalf("expected >24h session visible after expanding Older drawer")
	}
	oldUpdatedAt := oldSess.UpdatedAt
	ttOld.RightClickAt(ui.Point{X: oldRect.X + oldRect.W/2, Y: oldRect.Y + oldRect.H/2})
	ttOld.Frame()
	if err := ttOld.ChooseMenuItem(mOld.AgentMarkSessionUnread()); err != nil {
		t.Fatalf("choose Mark as Unread on >24h session: %v", err)
	}
	ttOld.Frame()

	click(t, ttOld, mOld.SidebarOlderShelf())
	ttOld.Frame()
	surfacedRect, ok := findSidebarButton(ttOld, oldSess.Title)
	if !ok || surfacedRect.H == 0 {
		t.Fatalf("expected unread >24h session surfaced in Recents, texts=%v", ttOld.Texts())
	}
	if gotOld, ok := aOld.chatCtrl().AgentFindSession(oldSess.ID); !ok || gotOld.UpdatedAt != oldUpdatedAt || !gotOld.HasUnread {
		t.Fatalf("expected UpdatedAt preserved (%d) and HasUnread=true, got %+v", oldUpdatedAt, gotOld)
	}

	ttOld.RightClickAt(ui.Point{X: surfacedRect.X + surfacedRect.W/2, Y: surfacedRect.Y + surfacedRect.H/2})
	ttOld.Frame()
	if err := ttOld.ChooseMenuItem(mOld.AgentMarkSessionRead()); err != nil {
		t.Fatalf("choose Mark as Read on surfaced >24h session: %v", err)
	}
	ttOld.Frame()
	if btn, ok := findSidebarButton(ttOld, oldSess.Title); ok && btn.H > 0 {
		t.Fatalf("expected >24h session to return to collapsed Older drawer after marking read, got %+v", btn)
	}

	click(t, ttOld, mOld.SidebarSettledShelf())
	ttOld.Frame()
	settledRect, ok := findSidebarButton(ttOld, settledOld.Title)
	if !ok || settledRect.H == 0 {
		t.Fatalf("expected settled session visible after expanding Settled drawer")
	}
	ttOld.RightClickAt(ui.Point{X: settledRect.X + settledRect.W/2, Y: settledRect.Y + settledRect.H/2})
	ttOld.Frame()
	if err := ttOld.ChooseMenuItem(mOld.AgentMarkSessionUnread()); err != nil {
		t.Fatalf("choose Mark as Unread on settled session: %v", err)
	}
	ttOld.Frame()
	if gotSettled, ok := aOld.chatCtrl().AgentFindSession(settledOld.ID); !ok || gotSettled.SettledAt != nil || !gotSettled.HasUnread {
		t.Fatalf("expected marking settled session unread to reopen it with HasUnread=true, got %+v", gotSettled)
	}
	if btn, ok := findSidebarButton(ttOld, settledOld.Title); !ok || btn.H == 0 {
		t.Fatalf("expected reopened unread session visible in Recents, texts=%v", ttOld.Texts())
	}
}

func TestSidebarAutoReadVisibilityGuards(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "zh-Hans")
	a, tt, svc := env.a, env.tt, env.svc
	s1, s2 := env.s1, env.s2
	cm := a.cloudMesh()
	cm.Mu.Lock()
	cm.Syncing = true
	cm.Mu.Unlock()
	t.Cleanup(func() {
		cm.Mu.Lock()
		cm.Syncing = false
		cm.Mu.Unlock()
	})

	markUnreadFromServer := func(id string) {
		t.Helper()
		_, snap, err := svc.SetSessionUnread(id, true)
		if err != nil {
			t.Fatalf("SetSessionUnread(%s, true): %v", id, err)
		}
		a.chatCtrl().ApplyAgentIndex(snap)
	}
	assertUnread := func(label, id string, want bool) {
		t.Helper()
		cur, ok := a.chatCtrl().AgentFindSession(id)
		if !ok || cur.HasUnread != want {
			t.Fatalf("%s: expected client %s HasUnread=%v, got ok=%v sess=%+v", label, id, want, ok, cur)
		}
		srvSess, _, sOK := svc.FindSession(id)
		if !sOK || srvSess.HasUnread != want {
			t.Fatalf("%s: expected server %s HasUnread=%v, got ok=%v sess=%+v", label, id, want, sOK, srvSess)
		}
	}
	assertLocalUnreadAfterTurn := func(label, id string, want bool) {
		t.Helper()
		a.chatCtrl().SetAgentSessionStatus(id, "running", "")
		a.chatCtrl().SetAgentSessionStatus(id, "idle", "")
		if cur, ok := a.chatCtrl().AgentFindSession(id); !ok || cur.HasUnread != want {
			t.Fatalf("%s: expected local %s HasUnread=%v after turn, got ok=%v sess=%+v", label, id, want, ok, cur)
		}
	}

	mobile := false
	desktop := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	tt.Resize(390, 844)
	tt.Frame()
	a.wsCtrl().EnterPhoneThreadView()
	a.mobileRuntime().OnPowerSuspend()
	assertLocalUnreadAfterTurn("mobile background turn", s1.ID, true)
	markUnreadFromServer(s1.ID)
	assertUnread("mobile background index", s1.ID, true)
	a.mobileRuntime().OnPowerResume()
	tt.Frame()
	assertUnread("mobile power resume", s1.ID, false)

	a.wsCtrl().ReturnToPhoneSessionList()
	tt.Frame()
	assertLocalUnreadAfterTurn("phone session list turn", s1.ID, true)
	markUnreadFromServer(s1.ID)
	assertUnread("phone session list index", s1.ID, true)
	a.wsCtrl().EnterPhoneThreadView()
	a.chatCtrl().BindActivePaneToSession(s2.ID)
	tt.Frame()
	assertUnread("opening s2 preserves s1 unread", s1.ID, true)
	a.wsCtrl().ReturnToPhoneSessionList()
	a.wsCtrl().EnterPhoneThreadView()
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	assertUnread("opening s1 clears unread", s1.ID, false)

	a.remoteDesktop().OpenHost(kongproto.HostRecord{ID: "host:overlay-test", Label: "Overlay"})
	assertLocalUnreadAfterTurn("mobile RD overlay turn", s1.ID, true)
	markUnreadFromServer(s1.ID)
	assertUnread("mobile RD overlay index", s1.ID, true)
	a.remoteDesktop().Close(false)
	assertUnread("closing RD clears unread", s1.ID, false)

	a.settings.Window.InWindowOpen = true
	markUnreadFromServer(s1.ID)
	assertUnread("in-window settings", s1.ID, true)
	a.settings.Window.InWindowOpen = false
	a.chatCtrl().MarkVisibleActiveSessionRead()
	assertUnread("closing settings clears unread", s1.ID, false)

	a.usage.OpenModal()
	markUnreadFromServer(s1.ID)
	assertUnread("usage overlay", s1.ID, true)
	a.usage.Close()
	assertUnread("closing usage clears unread", s1.ID, false)

	tt.Resize(760, 844)
	tt.Frame()
	a.wsCtrl().NavA.CompactSidebarOpen = true
	markUnreadFromServer(s1.ID)
	assertUnread("compact sidebar drawer open", s1.ID, true)
	a.wsCtrl().ToggleSidebar()
	assertUnread("closing compact sidebar clears unread", s1.ID, false)

	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	tt.Resize(1280, 840)
	tt.Frame()
	if anchorID := a.layout.ActiveWindow().FocusedBlockID; anchorID != "" {
		a.remoteDesktop().OpenHostEmbedded(kongproto.HostRecord{ID: "host:embed-test", Label: "Embed"}, anchorID)
	}
	markUnreadFromServer(s1.ID)
	assertUnread("embedded desktop RD allows auto-read", s1.ID, false)
	a.remoteDesktop().Close(false)

	a.winLifecycle.windowUnfocused = true
	assertLocalUnreadAfterTurn("desktop unfocused turn", s1.ID, true)
	markUnreadFromServer(s1.ID)
	assertUnread("desktop unfocused index", s1.ID, true)
	a.winLifecycle.windowUnfocused = false
	a.chatCtrl().MarkVisibleActiveSessionRead()
	assertUnread("desktop refocused clears unread", s1.ID, false)
}
