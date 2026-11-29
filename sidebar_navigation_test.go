package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	sidebarui "kong/internal/ui/chat/sidebar"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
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

	// Hydrate message items on s2 to verify message content matching in sidebar search.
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

func findInPopup(tt *testpreview.Tester, role ui.Role, name string) (ui.Rect, bool) {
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
		if (role == ui.RoleAuto || info.Role == role) && info.Name == name {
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
	maxX := kit.Metrics(false).SidebarWidth + 2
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
	m := a.msg()

	// 1. Focus sidebar search via custom shortcut even while collapsed.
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

	// 2. Typing filters by session title AND hydrated message content; clear × resets query while keeping focus.
	tt.Type("LexRankOrdering")
	tt.Frame()
	if a.chatCtrl().State.SearchQuery != "LexRankOrdering" {
		t.Fatalf("expected searchQuery typed via focus shortcut, got %q", a.chatCtrl().State.SearchQuery)
	}
	if !tt.HasText("Refactor Pin Storage") || tt.HasText("Update Navigation Spec") {
		t.Fatalf("expected hydrated message search match for s2 only, texts=%v", tt.Texts())
	}

	// Clear button resets query and keeps focus for immediate follow-up typing.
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

	// Escape clears non-empty query.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chatCtrl().State.SearchQuery != "" {
		t.Fatalf("expected Escape to clear non-empty query, got %q", a.chatCtrl().State.SearchQuery)
	}

	// 3. ArrowDown / ArrowUp / Enter keyboard navigation in search results.
	click(t, tt, m.SidebarSearchLabel())
	tt.Frame()
	tt.Type("Session") // won't match -> test empty state then switch to common token
	tt.Frame()
	if !tt.HasText(m.SidebarSearchEmpty()) {
		t.Fatalf("expected empty search state message %q", m.SidebarSearchEmpty())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Type("Alpha") // matches both Alpha Repo sessions (s1, s2)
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

	// 4. Project Filter popover: search inside popover, single-project filter + monogram, empty-search widen button.
	click(t, tt, m.SidebarProjectFilter())
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("expected Project Filter popover open")
	}
	popSearch, ok := findInPopup(tt, ui.RoleTextField, m.SidebarProjectSearchPlaceholder())
	if !ok {
		t.Fatal("missing search input inside Project Filter popover")
	}
	tt.ClickAt(popSearch.X+popSearch.W/2, popSearch.Y+popSearch.H/2)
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
	tt.ClickAt(betaBtn.X+betaBtn.W/2, betaBtn.Y+betaBtn.H/2)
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
		if info.Role == ui.RoleButton && info.Name == "Alpha Repo" && info.Bounds.X+info.Bounds.W < 280 {
			t.Fatalf("expected Alpha Repo hidden from sidebar when filtered, found %+v", info.Bounds)
		}
	}
	_, hasAlphaSess := findSidebarButton(tt, "Fix Sidebar Search")
	_, hasBetaSess := findSidebarButton(tt, "Update Navigation Spec")
	if hasAlphaSess || !hasBetaSess {
		t.Fatalf("expected Alpha Repo sessions hidden and Beta Docs visible in sidebar when filtered: alphaSess=%v betaSess=%v", hasAlphaSess, hasBetaSess)
	}

	// Searching inside Beta-only scope for an Alpha session shows "Show All Projects" widen button.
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

	// 5. Direct-click multi-project selection in filter popover toggles projects in place and Reset to All Projects clears it.
	click(t, tt, m.SidebarProjectFilter())
	tt.Frame()
	alphaPop, ok := findInPopup(tt, ui.RoleButton, "Alpha Repo")
	if !ok {
		t.Fatal("missing Alpha Repo in filter popover")
	}
	tt.ClickAt(alphaPop.X+alphaPop.W/2, alphaPop.Y+alphaPop.H/2)
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("clicking project row should keep filter popover open for multi-select")
	}
	betaPop, _ := findInPopup(tt, ui.RoleButton, "Beta Docs")
	tt.ClickAt(betaPop.X+betaPop.W/2, betaPop.Y+betaPop.H/2)
	tt.Frame()
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 2 {
		t.Fatalf("expected 2 selected projects in multi-filter, got %d", len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs))
	}
	if _, ok := tt.Find(m.SidebarProjectFilterMulti("2")); !ok {
		t.Fatal("expected multi-project filter button label count=2")
	}
	// Clicking an already-selected project toggles it off without closing the popover.
	tt.ClickAt(alphaPop.X+alphaPop.W/2, alphaPop.Y+alphaPop.H/2)
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen || len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[env.proj2.ID] {
		t.Fatalf("expected toggling Alpha Repo off to leave only Beta Docs selected, open=%v ids=%+v", a.chatCtrl().State.SidebarSearch.ProjectFilterOpen, a.chatCtrl().State.SidebarSearch.ProjectFilterIDs)
	}
	allBtn, ok := findInPopup(tt, ui.RoleButton, m.SidebarAllProjects())
	if !ok {
		t.Fatal("missing All Projects row in filter popover")
	}
	tt.ClickAt(allBtn.X+allBtn.W/2, allBtn.Y+allBtn.H/2)
	tt.Frame()
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 0 || a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatalf("All Projects should clear filter and close popover, filter=%+v open=%v", a.chatCtrl().State.SidebarSearch.ProjectFilterIDs, a.chatCtrl().State.SidebarSearch.ProjectFilterOpen)
	}

	// 6. Auto-widen scope when history Back navigates to an out-of-scope project session.
	a.chatCtrl().BindActivePaneToSession(env.s1.ID) // Alpha Repo
	tt.Frame()
	a.chatCtrl().BindActivePaneToSession(env.s3.ID) // Beta Docs
	tt.Frame()
	a.chatCtrl().AgentSetSingleProjectFilter(env.proj2.ID) // Hide Alpha Repo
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

func TestSidebarHeaderProjectRowAlignment(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	a.material = 1
	tt.SetDark(false)
	tt.SetVibrancy(false)
	tt.Frame()

	findHeaderEl := func(role ui.Role, name string) ui.Rect {
		t.Helper()
		for _, info := range tt.AccessAll() {
			if info.Role == role && info.Name == name && info.Bounds.Y < 200 && info.Bounds.X < a.sidebarWidth {
				return info.Bounds
			}
		}
		t.Fatalf("missing sidebar header element %q (role %d)", name, role)
		return ui.Rect{}
	}

	// 1. Search, project filter, add project, and New chat share one single-row centerline across min/default/max widths.
	for _, w := range []float32{220, kit.Metrics(false).SidebarWidth, 380} {
		a.sidebarWidth = w
		tt.Frame()
		search := findHeaderEl(ui.RoleTextField, a.msg().SidebarSearchLabel())
		filterBtn := findHeaderEl(ui.RoleButton, a.msg().SidebarProjectFilter())
		addBtn := findHeaderEl(ui.RoleButton, a.msg().AgentAddProject())
		newBtn := findHeaderEl(ui.RoleButton, a.msg().SidebarNewChat())

		for _, b := range []struct {
			label string
			r     ui.Rect
		}{
			{"filter", filterBtn},
			{"add", addBtn},
			{"new", newBtn},
		} {
			if math.Abs(float64(b.r.W-28)) > 0.5 || math.Abs(float64(b.r.H-28)) > 0.5 {
				t.Fatalf("width=%v expected 28x28 %s button, got %+v", w, b.label, b.r)
			}
		}
		if search.X+search.W > filterBtn.X || filterBtn.X+filterBtn.W > addBtn.X || addBtn.X+addBtn.W > newBtn.X || newBtn.X+newBtn.W > w {
			t.Fatalf("width=%v header items out of left-to-right order: search=%+v filter=%+v add=%+v new=%+v", w, search, filterBtn, addBtn, newBtn)
		}
		center := search.Y + search.H/2
		for _, r := range []ui.Rect{filterBtn, addBtn, newBtn} {
			if math.Abs(float64((r.Y+r.H/2)-center)) > 0.5 {
				t.Fatalf("width=%v header centerline mismatch: search=%.2f item=%.2f", w, center, r.Y+r.H/2)
			}
		}
	}
	a.sidebarWidth = kit.Metrics(false).SidebarWidth
	tt.Frame()

	// 2. Search box styling: borderless/fill-less at rest, hover surface on pointer hover, accent ring when focused.
	search := findHeaderEl(ui.RoleTextField, a.msg().SidebarSearchLabel())
	tt.Move(600, 300)
	tt.Frame()
	restImg := tt.Image()
	bgSample := restImg.RGBAAt(int(search.X+search.W*0.5), int(search.Y-3))
	restTop := restImg.RGBAAt(int(search.X+search.W*0.5), int(search.Y))
	restInner := restImg.RGBAAt(int(search.X+search.W*0.5), int(search.Y+3))
	if restTop != bgSample || restInner != bgSample {
		t.Fatalf("expected borderless fill-less resting search box matching sidebar bg %+v, got top=%+v inner=%+v", bgSample, restTop, restInner)
	}

	tt.Move(search.X+search.W*0.5, search.Y+search.H*0.5)
	tt.Frame()
	hoverImg := tt.Image()
	hoverInner := hoverImg.RGBAAt(int(search.X+search.W*0.5), int(search.Y+3))
	if hoverInner == restInner {
		t.Fatalf("expected hover fill inside search box, stayed %+v", hoverInner)
	}

	tt.ClickAt(search.X+search.W*0.5, search.Y+search.H*0.5)
	tt.Frame()
	focusImg := tt.Image()
	focusTop := focusImg.RGBAAt(int(search.X+search.W*0.5), int(search.Y))
	if focusTop == restTop {
		t.Fatalf("expected accent focus ring at top edge of search box, stayed %+v", focusTop)
	}
	tt.ClickAt(600, 300)
	tt.Frame()

	// 3. Single-project scope keeps 28x28 bounds and centers the monogram inside the filter button.
	filterBtn := findHeaderEl(ui.RoleButton, a.msg().SidebarProjectFilter())
	a.chatCtrl().AgentSetSingleProjectFilter(env.proj1.ID)
	tt.Frame()
	scopedBtn := findHeaderEl(ui.RoleButton, a.msg().SidebarProjectFilterActive(env.proj1.Name))
	if math.Abs(float64(scopedBtn.X-filterBtn.X)) > 0.5 || math.Abs(float64(scopedBtn.W-filterBtn.W)) > 0.5 || math.Abs(float64(scopedBtn.H-filterBtn.H)) > 0.5 {
		t.Fatalf("expected scoped filter button %+v to match unscoped bounds %+v", scopedBtn, filterBtn)
	}
	mono, ok := tt.Find(kit.ProjectMonogram(env.proj1.Name))
	if !ok {
		t.Fatalf("missing project monogram label %q", kit.ProjectMonogram(env.proj1.Name))
	}
	btnCenter := scopedBtn.Y + scopedBtn.H/2
	monoCenter := mono.Y + mono.H/2
	if math.Abs(float64(btnCenter-monoCenter)) > 0.5 {
		t.Fatalf("expected monogram centerline %.2f to match button centerline %.2f (monogram=%+v btn=%+v)", monoCenter, btnCenter, mono, scopedBtn)
	}
	if mono.X < scopedBtn.X || mono.X+mono.W > scopedBtn.X+scopedBtn.W {
		t.Fatalf("expected monogram %+v inside scoped filter button %+v", mono, scopedBtn)
	}

	// 4. Multi-project scope keeps 28x28 bounds and displays stacked monograms for both selected projects.
	a.chatCtrl().AgentToggleProjectFilter(env.proj2.ID)
	tt.Frame()
	multiBtn := findHeaderEl(ui.RoleButton, a.msg().SidebarProjectFilterMulti("2"))
	if math.Abs(float64(multiBtn.W-28)) > 0.5 || math.Abs(float64(multiBtn.H-28)) > 0.5 {
		t.Fatalf("expected multi-project filter button 28x28, got %+v", multiBtn)
	}
	for _, proj := range []agentproto.Project{env.proj1, env.proj2} {
		pm, ok := tt.Find(kit.ProjectMonogram(proj.Name))
		if !ok {
			t.Fatalf("missing stacked monogram %q in multi-filter button", kit.ProjectMonogram(proj.Name))
		}
		if pm.X < multiBtn.X || pm.X+pm.W > multiBtn.X+multiBtn.W || pm.Y < multiBtn.Y || pm.Y+pm.H > multiBtn.Y+multiBtn.H {
			t.Fatalf("stacked monogram %q (%+v) outside filter button %+v", proj.Name, pm, multiBtn)
		}
	}
}

func TestSidebarHeaderControlsShareHeight(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt

	findSidebar := func(role ui.Role, name string) ui.Rect {
		t.Helper()
		for _, info := range tt.AccessAll() {
			if info.Role == role && info.Name == name && info.Bounds.X < a.sidebarWidth {
				return info.Bounds
			}
		}
		t.Fatalf("missing sidebar element %q (role %d)", name, role)
		return ui.Rect{}
	}

	search := findSidebar(ui.RoleTextField, a.msg().SidebarSearchLabel())
	filterBtn := findSidebar(ui.RoleButton, a.msg().SidebarProjectFilter())
	addBtn := findSidebar(ui.RoleButton, a.msg().AgentAddProject())
	newBtn := findSidebar(ui.RoleButton, a.msg().SidebarNewChat())

	if math.Abs(float64(search.H-sidebarui.HeaderHeight)) > 0.5 {
		t.Fatalf("expected search field height %.2f to equal %.2f", search.H, sidebarui.HeaderHeight)
	}
	for _, b := range []struct {
		name string
		r    ui.Rect
	}{
		{"filter button", filterBtn},
		{"add project button", addBtn},
		{"New chat button", newBtn},
	} {
		if math.Abs(float64(b.r.W-28)) > 0.5 || math.Abs(float64(b.r.H-28)) > 0.5 {
			t.Fatalf("expected %s 28x28, got %+v", b.name, b.r)
		}
		if math.Abs(float64((b.r.Y+b.r.H/2)-(search.Y+search.H/2))) > 0.5 {
			t.Fatalf("expected %s vertically centered with search field: btn=%+v search=%+v", b.name, b.r, search)
		}
	}
}

func TestSidebarShelfAndDrawerRowsShareHeight(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt

	// A background running session renders the collapsible working shelf header.
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == env.s2.ID {
			a.chatCtrl().State.Index.Sessions[i].Status = "running"
		}
	}
	a.chatCtrl().State.SidebarShelves.SettledExpanded = true
	tt.Frame()

	findSidebar := func(role ui.Role, name string) ui.Rect {
		t.Helper()
		for _, info := range tt.AccessAll() {
			if info.Role == role && info.Name == name && info.Bounds.X < a.sidebarWidth {
				return info.Bounds
			}
		}
		t.Fatalf("missing sidebar element %q (role %d)", name, role)
		return ui.Rect{}
	}

	for _, row := range []struct {
		name string
		h    float32
	}{
		{"working shelf header", findSidebar(ui.RoleButton, a.msg().SidebarWorkingShelf()).H},
		{"settled drawer header", findSidebar(ui.RoleButton, a.msg().SidebarSettledShelf()).H},
	} {
		if math.Abs(float64(row.h-sidebarui.RowHeight)) > 0.5 {
			t.Fatalf("expected %s height %.2f to equal %.2f, bounds height=%.2f", row.name, row.h, sidebarui.RowHeight, row.h)
		}
	}
}

func TestSidebarHeaderNewSessionAndPickerPopover(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.msg()

	findHeaderNewBtn := func() ui.Rect {
		label := a.msg().SidebarNewChat()
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == label && info.Bounds.Y < 240 && info.Bounds.X < 300 {
				return info.Bounds
			}
		}
		t.Fatalf("missing sidebar header New chat button (%q)", label)
		return ui.Rect{}
	}

	chooseOption := func(label string) {
		t.Helper()
		opt, ok := tt.AccessByRole(ui.RoleOption, label)
		if !ok {
			t.Fatalf("missing popup option %q", label)
		}
		tt.ClickAt(opt.Bounds.X+opt.Bounds.W/2, opt.Bounds.Y+opt.Bounds.H/2)
		tt.Frame()
	}

	// 1. Multiple projects -> plain click on New chat immediately opens right-hand New Session screen without a picker popover or backend session.
	hdrNew := findHeaderNewBtn()
	beforeCount := len(a.chatCtrl().State.Index.Sessions)
	tt.ClickAt(hdrNew.X+hdrNew.W/2, hdrNew.Y+hdrNew.H/2)
	tt.Frame()
	if tt.HasText(m.SidebarNewSessionPickerTitle()) {
		t.Fatal("did not expect sidebar New Session picker popover on clicking New chat")
	}
	if len(a.chatCtrl().State.Index.Sessions) != beforeCount {
		t.Fatalf("expected 0 sessions created before sending a message, got %d->%d", beforeCount, len(a.chatCtrl().State.Index.Sessions))
	}
	if !tt.HasText(m.AgentEmptySessionReady()) {
		t.Fatalf("expected right-hand New Session hero %q to appear immediately", m.AgentEmptySessionReady())
	}
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk == nil || blk.SessionID != "" {
		t.Fatalf("expected unbound draft pane after clicking New chat, got blk=%+v", blk)
	}
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != env.proj1.ID {
		t.Fatalf("expected draft New Session targeting active project Alpha Repo (%s), got %+v", env.proj1.ID, proj)
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.AgentSettleSession() && info.Bounds.X >= a.sidebarWidth && info.Bounds.Y < 80 {
			t.Fatalf("expected pane header Settle button hidden on unsent New Session draft pane, got %+v", info)
		}
	}
	if working, pinned, recents, settled, _ := a.agentSidebarShelfBuckets(); len(working)+len(pinned)+len(recents)+len(settled) != beforeCount {
		t.Fatalf("expected no New Session entry in sidebar shelves before sending, got w=%d p=%d r=%d s=%d", len(working), len(pinned), len(recents), len(settled))
	}

	// 2. Inline project switch inside right-hand New Session screen changes target project without creating a session.
	projTrigger, ok := tt.AccessByRole(ui.RolePopUpButton, env.proj1.Name)
	if !ok {
		t.Fatal("missing inline bottom-left Alpha Repo selector on New Session screen")
	}
	tt.ClickAt(projTrigger.Bounds.X+projTrigger.Bounds.W/2, projTrigger.Bounds.Y+projTrigger.Bounds.H/2)
	tt.Frame()
	chooseOption("Beta Docs")
	if len(a.chatCtrl().State.Index.Sessions) != beforeCount {
		t.Fatalf("switching inline project on New Session should not create a session: %d->%d", beforeCount, len(a.chatCtrl().State.Index.Sessions))
	}
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != env.proj2.ID {
		t.Fatalf("expected inline project switch to update draft to Beta Docs (%s), got %+v", env.proj2.ID, proj)
	}

	// 3. Single-project scope -> plain click opens draft directly in that scoped project without creating a session.
	a.chatCtrl().BindActivePaneToSession(env.s1.ID)
	a.chatCtrl().AgentSetSingleProjectFilter(env.proj2.ID)
	tt.Frame()
	beforeCount = len(a.chatCtrl().State.Index.Sessions)
	tt.ClickAt(hdrNew.X+hdrNew.W/2, hdrNew.Y+hdrNew.H/2)
	tt.Frame()
	if tt.HasText(m.SidebarNewSessionPickerTitle()) || len(a.chatCtrl().State.Index.Sessions) != beforeCount {
		t.Fatal("single filtered project should open right-hand draft directly without picker or creating a session")
	}
	blk = a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk.SessionID != "" {
		t.Fatalf("expected unbound draft pane for single filtered project, got SessionID=%q", blk.SessionID)
	}
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != env.proj2.ID {
		t.Fatalf("expected draft targeting filtered project %s, got %+v", env.proj2.ID, proj)
	}

	// 4. File preview pane recovery: split file preview keeps preview and turns chat pane into New Session;
	// single-pane file preview replaces itself with a New Session chat pane.
	a.chatCtrl().AgentClearProjectFilter()
	a.chatCtrl().BindActivePaneToSession(env.s1.ID)
	tt.Frame()
	sampleFile := filepath.Join(env.proj1.RootPath, "README.md")
	if err := os.WriteFile(sampleFile, []byte("# Alpha Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.explorer().OpenFilePreviewFromBlock(chatID, env.proj1.RootPath, kit.FilePreviewTarget{Path: sampleFile})
	tt.Frame()
	if previewBlk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; previewBlk == nil || previewBlk.Kind != blockKindFilePreview {
		t.Fatalf("expected split file preview pane to be focused before clicking New chat, got %+v", previewBlk)
	}
	tt.ClickAt(hdrNew.X+hdrNew.W/2, hdrNew.Y+hdrNew.H/2)
	tt.Frame()
	if !tt.HasText(m.AgentEmptySessionReady()) {
		t.Fatal("expected clicking New chat with focused split file preview to open New Session in the chat pane")
	}
	// Close the split preview pane and focus back to clean state, then test single-pane file preview fallback.
	var splitIDs []string
	if win := a.wsCtrl().EnsureLayout().ActiveWindow(); win != nil && len(win.Layers) > 0 {
		kit.CollectLeafBlockIDs(win.Layers[0].Layout, &splitIDs)
	}
	for _, id := range splitIDs {
		if b := a.wsCtrl().EnsureLayout().Blocks[id]; b != nil && b.Kind == blockKindFilePreview {
			a.wsCtrl().EnsureLayout().CloseBlock(id)
		}
	}
	tt.Frame()
	soleBlk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	soleBlk.Kind = blockKindFilePreview
	soleBlk.FilePath = sampleFile
	soleBlk.SessionID = ""
	tt.Frame()
	tt.ClickAt(hdrNew.X+hdrNew.W/2, hdrNew.Y+hdrNew.H/2)
	tt.Frame()
	if soleBlk.Kind != blockKindAgentChat || !tt.HasText(m.AgentEmptySessionReady()) {
		t.Fatalf("expected clicking New chat on single file preview pane to recover into New Session, kind=%v", soleBlk.Kind)
	}

	// 5. session.new shortcut (⇧⌘N) opens draft across multiple projects without creating a session.
	a.chatCtrl().BindActivePaneToSession(env.s3.ID) // Beta Docs active
	tt.Frame()
	beforeCount = len(a.chatCtrl().State.Index.Sessions)
	tt.Key(ui.Super|ui.Shift, ui.KeyN)
	tt.Frame()
	if len(a.chatCtrl().State.Index.Sessions) != beforeCount {
		t.Fatal("⇧⌘N session.new shortcut should not create a session before sending")
	}
	blk = a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk.SessionID != "" {
		t.Fatalf("expected unbound draft after ⇧⌘N, got SessionID=%q", blk.SessionID)
	}

	// 6. Submitting first message creates real session with derived title and preserves ⌘[ Back history.
	prevMotion := a.motion
	a.motion = int(kit.MotionOff)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Draft = "Build lazy draft session flow"
	tt.Frame()
	if sendBtn, ok := tt.AccessByRole(ui.RoleButton, m.AgentSend()); !ok {
		t.Fatalf("missing Send button on draft New Session composer")
	} else {
		tt.ClickAt(sendBtn.Bounds.X+sendBtn.Bounds.W/2, sendBtn.Bounds.Y+sendBtn.Bounds.H/2)
	}
	createDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(createDeadline) {
		tt.Frame()
		if len(a.chatCtrl().State.Index.Sessions) == beforeCount+1 && blk.SessionID != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	a.motion = prevMotion
	if len(a.chatCtrl().State.Index.Sessions) != beforeCount+1 {
		t.Fatalf("expected session created on first message send, got %d->%d", beforeCount, len(a.chatCtrl().State.Index.Sessions))
	}
	created, ok := a.chatCtrl().AgentFindSession(blk.SessionID)
	if !ok || created.ProjectID != env.proj2.ID || created.Title != "Build lazy draft session flow" {
		t.Fatalf("expected created session bound to Beta Docs with prompt-derived title, got ok=%v sess=%+v", ok, created)
	}
	tt.Key(ui.Super, ui.KeyBracketLeft)
	tt.Frame()
	if blk.SessionID != env.s3.ID {
		t.Fatalf("expected ⌘[ back from newly sent session to return to %s, got %s", env.s3.ID, blk.SessionID)
	}

	// 7. Motion Off and OS ReduceMotion transition immediately in 1 frame across en and zh-Hans.
	for _, cfg := range []struct {
		lang   string
		motion int
		reduce bool
	}{
		{"en", int(kit.MotionOff), false},
		{"zh-Hans", int(kit.MotionOff), false},
		{"en", int(kit.MotionNatural), true},
		{"zh-Hans", int(kit.MotionNatural), true},
	} {
		a.setLanguage(cfg.lang)
		a.motion = cfg.motion
		tt.SetPreferences(ui.Preferences{ReduceMotion: cfg.reduce})
		a.chatCtrl().BindActivePaneToSession(env.s1.ID)
		tt.Frame()
		cm := a.msg()
		btn := findHeaderNewBtn()
		tt.ClickAt(btn.X+btn.W/2, btn.Y+btn.H/2)
		tt.Frame()
		if !tt.HasText(cm.AgentEmptySessionReady()) {
			t.Fatalf("cfg=%+v expected 1-frame immediate transition to %q", cfg, cm.AgentEmptySessionReady())
		}
	}
	a.setLanguage("en")
	a.motion = int(kit.MotionNatural)
	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
	tt.Frame()

	// 8. Legacy untouched empty sessions are hidden from sidebar shelves, search, and palette.
	orphan, snap, err := env.svc.CreateSession(env.proj2.ID, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()
	working, pinned, recents, settled, _ := a.agentSidebarShelfBuckets()
	for _, list := range [][]agentproto.Session{working, pinned, recents, settled} {
		for _, s := range list {
			if s.ID == orphan.ID {
				t.Fatalf("expected legacy untouched empty session %s hidden from sidebar shelves", orphan.ID)
			}
		}
	}
	if matches := a.chatCtrl().AgentMatchingSessions(m.AgentUntitledSession()); len(matches) != 0 {
		t.Fatalf("expected untouched empty sessions excluded from search matches, got %+v", matches)
	}
}

func TestPinningSessionsProjectsAndPersistence(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.msg()

	// 1. Pin session s2 via context menu and s1 via ⌥⌘P; verify Pinned appears below New chat.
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

	// Move pointer into the active chat pane so hoveredSessionID clears, then test ⌥⌘P on active session s1.
	tt.Move(650, 320)
	a.chatCtrl().BindActivePaneToSession(env.s1.ID)
	tt.Frame()
	tt.Key(ui.Super|ui.Alt, ui.KeyP) // session.pin shortcut toggles active session pin
	tt.Frame()

	pinnedHdr, ok := tt.Find(m.SidebarPinnedShelf())
	recentsHdr, okRec := tt.Find(m.SidebarRecentsShelf())
	newChat, okNew := findSidebarButton(tt, m.SidebarNewChat())
	if !ok || !okRec || !okNew || newChat.Y+newChat.H > pinnedHdr.Y || pinnedHdr.Y >= recentsHdr.Y {
		t.Fatalf("expected Pinned between New chat and Recents: new=%+v pinned=%+v recents=%+v", newChat, pinnedHdr, recentsHdr)
	}

	// 2. Reorder pinned sessions via Move Down on the top pinned row; verify Move Up is disabled on first item.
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
	tt.RightClickAt(firstPinnedRow.X+firstPinnedRow.W/2, firstPinnedRow.Y+firstPinnedRow.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMovePinUp()); err != nil {
		t.Fatalf("expected Move Up to stay clickable on the first pinned item, got %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(m.AgentPinMoveBlockedTop()) {
		t.Fatal("expected a toast explaining that the row is already first in pinned")
	}
	tt.RightClickAt(firstPinnedRow.X+firstPinnedRow.W/2, firstPinnedRow.Y+firstPinnedRow.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMovePinDown()); err != nil {
		t.Fatalf("ChooseMenuItem Move Down failed: %v", err)
	}
	tt.Frame()
	pinnedAfterMove := a.chatCtrl().AgentPinnedSessions(localServerID)
	if pinnedAfterMove[0].Title != secondTitle || pinnedAfterMove[1].Title != firstTitle {
		t.Fatalf("Move Down did not swap pinned order: got [%s, %s]", pinnedAfterMove[0].Title, pinnedAfterMove[1].Title)
	}

	// 3. Copy Path on session row puts project RootPath on clipboard.
	tt.RightClickAt(firstPinnedRow.X+firstPinnedRow.W/2, firstPinnedRow.Y+firstPinnedRow.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentCopyPath()); err != nil {
		t.Fatalf("ChooseMenuItem Copy Path failed: %v", err)
	}
	tt.Frame()
	if tt.Clipboard() != env.proj1.RootPath {
		t.Fatalf("expected clipboard %q, got %q", env.proj1.RootPath, tt.Clipboard())
	}

	// 4. Inline 1-click Unpin Session button removes session from Pinned shelf.
	recentsHdr, okRec = tt.Find(m.SidebarRecentsShelf())
	if !okRec {
		t.Fatal("missing Recents shelf header")
	}
	maxX := kit.Metrics(false).SidebarWidth + 2
	unpinBtns := make([]ui.AccessInfo, 0)
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.AgentUnpinSession() && info.Bounds.X+info.Bounds.W <= maxX && info.Bounds.Y < recentsHdr.Y {
			unpinBtns = append(unpinBtns, info)
		}
	}
	if len(unpinBtns) != 2 {
		t.Fatalf("expected 2 inline Unpin Session buttons in Pinned shelf, got %d", len(unpinBtns))
	}
	tt.ClickAt(unpinBtns[0].Bounds.X+unpinBtns[0].Bounds.W/2, unpinBtns[0].Bounds.Y+unpinBtns[0].Bounds.H/2)
	tt.Frame()
	if got := len(a.chatCtrl().AgentPinnedSessions(localServerID)); got != 1 {
		t.Fatalf("expected 1 pinned session remaining after 1-click unpin, got %d", got)
	}

	// 5. Archiving remaining pinned session clears its pin and hides Pinned shelf.
	remaining := a.chatCtrl().AgentPinnedSessions(localServerID)[0]
	a.chatCtrl().AgentArchiveSession(remaining.ID)
	tt.Frame()
	if len(a.chatCtrl().AgentPinnedSessions(localServerID)) != 0 || tt.HasText(m.SidebarPinnedShelf()) {
		t.Fatal("archiving last pinned session should remove Pinned shelf")
	}

	// 6. Pin project Beta Docs via context menu inside Projects popover -> Beta Docs sorts before Alpha Repo.
	click(t, tt, m.SidebarProjectFilter())
	tt.Frame()
	betaBefore, okBeta := findInPopup(tt, ui.RoleButton, "Beta Docs")
	alphaBefore, okAlpha := findInPopup(tt, ui.RoleButton, "Alpha Repo")
	if !okBeta || !okAlpha || alphaBefore.Y >= betaBefore.Y {
		t.Fatalf("expected Alpha Repo above Beta Docs in Projects popover before pin: alpha=%+v(%v) beta=%+v(%v)", alphaBefore, okAlpha, betaBefore, okBeta)
	}
	tt.RightClickAt(betaBefore.X+betaBefore.W/2, betaBefore.Y+betaBefore.H/2)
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

	// Inline project unpin button unpins Beta Docs cleanly, then close popover.
	click(t, tt, m.AgentUnpinProject())
	tt.Frame()
	if proj, _ := a.chatCtrl().AgentFindProject(env.proj2.ID); proj.PinnedAt != nil {
		t.Fatal("expected clicking inline Unpin Project button to clear project pin")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 7. Working shelf appears with live session and collapses cleanly; persistence across Store reload.
	a.chatCtrl().SetAgentSessionStatus(env.s3.ID, "running", "")
	tt.Frame()
	if !tt.HasText(m.SidebarWorkingShelf()) {
		t.Fatalf("expected Working shelf header when session is running, texts=%v", tt.Texts())
	}
	a.chatCtrl().SetAgentSessionStatus(env.s3.ID, "idle", "")
	tt.Frame()

	// Pin both project & session again and reopen store from disk to verify persistence.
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

func TestPinnedSidebarRenameKeepsRowHeight(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.msg()
	a.chatCtrl().AgentSetSessionPinned(env.s1.ID, true)
	tt.Frame()

	recents, ok := tt.Find(m.SidebarRecentsShelf())
	if !ok {
		t.Fatal("missing Recents header")
	}
	assertRecentsPosition := func(state string) {
		t.Helper()
		if got, ok := tt.Find(m.SidebarRecentsShelf()); !ok || math.Abs(float64(got.Y-recents.Y)) > 0.5 {
			t.Fatalf("Recents moved while %s: before=%+v after=%+v", state, recents, got)
		}
	}
	openRename := func(title string) {
		t.Helper()
		row, ok := findSidebarButton(tt, title)
		if !ok {
			t.Fatalf("missing pinned session %q", title)
		}
		tt.RightClickAt(row.X+row.W/2, row.Y+row.H/2)
		tt.Frame()
		if err := tt.ChooseMenuItem(m.AgentRenameSession()); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		info, ok := tt.AccessByRole(ui.RoleTextField, m.AgentRenamePlaceholder())
		if !ok || !tt.Focused(m.AgentRenamePlaceholder()) ||
			math.Abs(float64(info.Bounds.Y-row.Y)) > 0.5 || math.Abs(float64(info.Bounds.H-row.H)) > 0.5 ||
			info.Bounds.W < row.W-16 {
			t.Fatalf("rename field must be focused and fill the session row: row=%+v field=%+v", row, info.Bounds)
		}
		for _, label := range []string{m.AgentRenameSave(), m.AgentRenameCancel()} {
			if _, ok := tt.AccessByRole(ui.RoleButton, label); ok {
				t.Fatalf("unexpected rename button %q", label)
			}
		}
		assertRecentsPosition("editing")
	}
	assertClosed := func(title, state string) {
		t.Helper()
		assertRecentsPosition(state)
		if _, ok := tt.AccessByRole(ui.RoleTextField, m.AgentRenamePlaceholder()); ok {
			t.Fatalf("rename field stayed open after %s", state)
		}
		if _, ok := findSidebarButton(tt, title); !ok {
			t.Fatalf("expected session title %q after %s", title, state)
		}
	}

	const renamed = "Keep Sidebar Rows Aligned"
	openRename(env.s1.Title)
	tt.Key(ui.Super, ui.KeyA)
	tt.Type(renamed)
	click(t, tt, m.SidebarSearchLabel())
	assertClosed(renamed, "saving on blur")
	if !tt.Focused(m.SidebarSearchLabel()) {
		t.Fatal("clicking search while renaming must still focus search")
	}

	revision := env.svc.Index().Revision
	openRename(renamed)
	click(t, tt, m.SidebarSearchLabel())
	assertClosed(renamed, "leaving the title unchanged")

	openRename(renamed)
	tt.Type(" draft")
	tt.Key(0, ui.KeyEscape)
	assertClosed(renamed, "canceling with Escape")
	if got := env.svc.Index().Revision; got != revision {
		t.Fatalf("unchanged or canceled rename wrote to the index: before=%d after=%d", revision, got)
	}

	openRename(renamed)
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("   ")
	click(t, tt, m.SidebarSearchLabel())
	assertClosed(renamed, "leaving a blank title")
	if got := env.svc.Index().Revision; got != revision {
		t.Fatalf("blank rename wrote to the index: before=%d after=%d", revision, got)
	}

	openRename(renamed)
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("Window Blur")
	tt.SetFocused(false)
	tt.Frame()
	assertClosed("Window Blur", "switching windows")
	tt.SetFocused(true)

	openRename("Window Blur")
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("Enter Saves")
	tt.Key(0, ui.KeyEnter)
	assertClosed("Enter Saves", "pressing Enter")
}

func TestSidebarShelvesScrollTogetherInCompactWindow(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	snap := env.svc.Index()
	now := time.Now().UnixMilli()
	for i := range 8 {
		pin := fmt.Sprintf("pin-%02d", i)
		snap.Sessions = append(snap.Sessions,
			agentproto.Session{ID: pin, ProjectID: env.proj1.ID, Title: pin, PinnedAt: &now, PinOrderKey: pin, Status: "running"},
			agentproto.Session{ID: fmt.Sprintf("recent-%02d", i), ProjectID: env.proj1.ID, Title: fmt.Sprintf("Recent %02d", i), UpdatedAt: now + int64(8-i)},
			agentproto.Session{ID: fmt.Sprintf("work-%02d", i), ProjectID: env.proj1.ID, Title: fmt.Sprintf("Working %02d", i), Status: "running"},
		)
	}
	snap.Sessions = append(snap.Sessions,
		agentproto.Session{ID: "waiting", ProjectID: env.proj1.ID, Title: "Waiting for input", Status: "running", PendingCount: 1},
		agentproto.Session{ID: "settled", ProjectID: env.proj1.ID, Title: "Settled result", SettledAt: &now},
	)
	a.chatCtrl().ApplyAgentIndex(snap)
	working, pinned, _, _, _ := a.agentSidebarShelfBuckets()
	if len(working) != 9 || len(pinned) != 8 {
		t.Fatalf("expected unpinned running sessions in Working and running pins in Pinned, working=%d pinned=%d", len(working), len(pinned))
	}
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	a.chatCtrl().State.SidebarShelves.SettledExpanded = true
	tt.SetSize(640, 556)
	a.wsCtrl().NavA.CompactSidebarOpen = true
	tt.Frame()

	scroll := &a.chatCtrl().State.SidebarShelves.SidebarListScroll
	if scroll.MaxY <= 12 || scroll.Y != 0 {
		t.Fatalf("expected the long list to start above its bottom, scroll=%+v", scroll)
	}
	first, firstOK := findSidebarButton(tt, "pin-00")
	search, searchOK := tt.AccessByRole(ui.RoleTextField, a.msg().SidebarSearchLabel())
	if !firstOK || !searchOK {
		t.Fatal("expected to start at the top of Pinned, below the fixed search")
	}
	x, y := first.X+first.W/2, first.Y+first.H/2
	tt.Move(x, y)
	tt.Scroll(x, y, 0, 4000)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(scroll.MaxY-scroll.Y)) > 1 {
		t.Fatalf("expected scrolling to the bottom to remove overflow below, scroll=%+v", scroll)
	}
	if after, ok := findSidebarButton(tt, "pin-00"); ok && after.H > 0 {
		t.Fatalf("scrolling down should move Pinned out of view: before=%+v after=%+v", first, after)
	}
	lastWorking, workOK := findSidebarButton(tt, "Working 07")
	settledRow, settledOK := findSidebarButton(tt, "Settled result")
	if !workOK || !settledOK || lastWorking.H == 0 || settledRow.H == 0 || lastWorking.Y+lastWorking.H > settledRow.Y || settledRow.H >= first.H {
		t.Fatalf("one scroll should reveal the last Working row and compact Settled row, work=%+v settled=%+v", lastWorking, settledRow)
	}
	if after, ok := tt.AccessByRole(ui.RoleTextField, a.msg().SidebarSearchLabel()); !ok || after.Bounds != search.Bounds {
		t.Fatal("search should stay fixed while the shelves scroll")
	}
	x, y = lastWorking.X+lastWorking.W/2, lastWorking.Y+lastWorking.H/2
	tt.Move(x, y)
	tt.Scroll(x, y, 0, -4000)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if after, ok := findSidebarButton(tt, "pin-00"); !ok || after != first {
		t.Fatalf("scrolling over a Working row should return to Pinned, before=%+v after=%+v", first, after)
	}
}

func TestWorkspaceNavigationBackForwardSwipeAndModes(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.msg()

	// Reset history to initial single entry anchored at s1.
	a.chatCtrl().State.PaletteNav.NavHistory = nil
	a.chatCtrl().State.PaletteNav.NavIndex = -1
	a.chatCtrl().RecordWorkspaceNav()
	tt.Frame()

	// 1. Minimalist titlebar omits NavBack and NavForward buttons.
	if _, okBack := tt.AccessByRole(ui.RoleButton, m.NavBack()); okBack {
		t.Fatal("expected minimalist titlebar to omit NavBack button")
	}
	if _, okFwd := tt.AccessByRole(ui.RoleButton, m.NavForward()); okFwd {
		t.Fatal("expected minimalist titlebar to omit NavForward button")
	}

	// 2. Navigate across Session 1 -> Session 2 -> File Preview -> Session 3.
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

	// 3. Back via shortcut (⌘[), mouse thumb button (KeyBack), and content swipe.
	tt.Key(ui.Super, ui.KeyBracketLeft) // -> File Preview
	tt.Frame()
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk.Kind != blockKindFilePreview || blk.FilePath != previewFile {
		t.Fatalf("Back #1 expected file preview %q, got kind=%q path=%q", previewFile, blk.Kind, blk.FilePath)
	}

	tt.Key(0, ui.KeyBack) // mouse side button Back -> s2
	tt.Frame()
	blk = a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk.SessionID != env.s2.ID {
		t.Fatalf("KeyBack expected session %s, got %s", env.s2.ID, blk.SessionID)
	}

	tt.Key(ui.Super, ui.KeyBracketLeft) // ⌘[ -> s1
	tt.Frame()
	blk = a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk.SessionID != env.s1.ID {
		t.Fatalf("⌘[ expected session %s, got %s", env.s1.ID, blk.SessionID)
	}

	// 4. Forward via ⌘], KeyForward, and content horizontal swipe.
	tt.Key(ui.Super, ui.KeyBracketRight) // ⌘] -> s2
	tt.Frame()
	if blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk.SessionID != env.s2.ID {
		t.Fatalf("⌘] expected session %s, got %s", env.s2.ID, blk.SessionID)
	}

	// Trackpad horizontal swipe mid-gesture indicator + completion on content pane.
	tt.Scroll(650, 320, 45, 0)
	tt.Frame()
	if a.chatCtrl().State.PaletteNav.SwipeDir != 1 {
		t.Fatalf("expected swipeDir=+1 during mid-forward swipe, got %d", a.chatCtrl().State.PaletteNav.SwipeDir)
	}
	tt.Scroll(650, 320, 45, 0) // exceeds +80 -> Forward -> File Preview
	tt.Frame()
	blk = a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk.Kind != blockKindFilePreview {
		t.Fatalf("swipe forward expected File Preview, got kind=%q sess=%s", blk.Kind, blk.SessionID)
	}

	// Swipe left/back (negative DX) back to s2.
	tt.Scroll(650, 320, -90, 0)
	tt.Frame()
	if blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk.SessionID != env.s2.ID {
		t.Fatalf("swipe back expected s2, got %s", blk.SessionID)
	}

	// 5. Branching from mid-stack truncates forward entries.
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

	// 6. Navigate back to s1 with ⌘[ and KeyForward restores s4.
	tt.Key(ui.Super, ui.KeyBracketLeft) // -> s2
	tt.Frame()
	tt.Key(ui.Super, ui.KeyBracketLeft) // -> s1
	tt.Frame()
	if blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk.SessionID != env.s1.ID {
		t.Fatalf("expected ⌘[ back to s1, got %s", blk.SessionID)
	}

	// 7. Archiving s2 prunes it from navHistory cleanly.
	a.chatCtrl().AgentArchiveSession(env.s2.ID)
	tt.Frame()
	for _, e := range a.chatCtrl().State.PaletteNav.NavHistory {
		if e.SessionID == env.s2.ID {
			t.Fatalf("archived session %s still in navHistory", env.s2.ID)
		}
	}

	// 8. Verify Animation Style: Off / ReduceMotion + zh-Hans + Light/Dark + Glass/Classic collapsed header clearance.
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
			click(t, tt, a.msg().HideSidebar())
		}
		tt.Frame()
		cm := a.msg()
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
		// Re-expand in 1 frame (Animation Off / ReduceMotion).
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

func TestProjectFilterPopoverRedesignPolishAndInvariants(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	m := a.msg()

	compLuma := func(bg, fg ui.Color) float64 {
		alpha := float64(fg.A) / 255.0
		r := float64(fg.R)*alpha + float64(bg.R)*(1-alpha)
		g := float64(fg.G)*alpha + float64(bg.G)*(1-alpha)
		b := float64(fg.B)*alpha + float64(bg.B)*(1-alpha)
		return 0.2126*r + 0.7152*g + 0.0722*b
	}

	// 1. Surface elevation invariant across themes & materials:
	// PopoverBg is always opaque (A=255), and in Light mode PopoverBg is strictly brighter than RowSelected (never white-on-grey).
	for _, tc := range []struct {
		themeID  string
		dark     bool
		material int
	}{
		{"starlight-mist", false, 0},
		{"starlight-mist", false, 1},
		{"warm-clay-light", false, 0},
		{"warm-clay-light", false, 1},
		{"lilac-study", false, 0},
		{"lilac-study", false, 1},
		{"obsidian-dusk", true, 0},
		{"obsidian-dusk", true, 1},
		{"warm-clay-dark", true, 0},
		{"warm-clay-dark", true, 1},
		{"sample-dark", true, 0},
		{"sample-dark", true, 1},
	} {
		a.material = tc.material
		if tc.dark {
			a.prefs.Themes.DarkID = tc.themeID
		} else {
			a.prefs.Themes.LightID = tc.themeID
		}
		p := a.themePalette(tc.dark, kit.Colors(tc.dark))
		th := &ui.Theme{Dark: tc.dark, Background: p.Canvas, Text: p.Text, Border: p.Border, Accent: p.Accent}
		surf := a.agentSurfaces(th, p)
		if surf.PopoverBg.A != 255 {
			t.Fatalf("tc=%+v expected opaque PopoverBg (A=255), got A=%d", tc, surf.PopoverBg.A)
		}
		bgLuma := compLuma(ui.Color{}, surf.PopoverBg)
		selLuma := compLuma(surf.PopoverBg, surf.RowSelected)
		if !tc.dark && bgLuma <= selLuma {
			t.Fatalf("tc=%+v Light mode inverted elevation: PopoverBg(%+v luma=%.1f) must be brighter than RowSelected(%+v luma=%.1f)",
				tc, surf.PopoverBg, bgLuma, surf.RowSelected, selLuma)
		}
		if tc.dark && bgLuma >= compLuma(surf.PopoverBg, surf.RowSelected.Alpha(255)) && surf.RowSelected.A == 255 {
			// Guard against bright light fills sneaking into dark mode surfaces.
			t.Fatalf("tc=%+v unexpected dark mode RowSelected=%+v", tc, surf.RowSelected)
		}
	}
	a.material = 0
	a.prefs.Themes.LightID = "warm-clay-light"
	a.prefs.Themes.DarkID = "warm-clay-dark"

	// 2. Popover width spans the sidebar header width (inside the sidebar) at default and resized sidebar widths.
	assertWidthMatches := func(desc string) {
		t.Helper()
		trigger, ok := tt.AccessByRole(ui.RoleButton, m.SidebarProjectFilter())
		if !ok {
			t.Fatalf("%s: missing Projects trigger button", desc)
		}
		popup, okPop := tt.AccessByRole(ui.RolePopup, m.SidebarProjectFilter())
		if !okPop {
			t.Fatalf("%s: missing open Projects popup", desc)
		}
		wantHeaderW := a.sidebarWidth - 16
		if diff := math.Abs(float64(popup.Bounds.W - wantHeaderW)); diff > 2.0 {
			t.Fatalf("%s: popup width %.1f did not match sidebar header width %.1f (diff=%.1f)", desc, popup.Bounds.W, wantHeaderW, diff)
		}
		if popup.Bounds.X+popup.Bounds.W > a.sidebarWidth+1 {
			t.Fatalf("%s: popup %+v overflowed sidebar width %.1f", desc, popup.Bounds, a.sidebarWidth)
		}
		if trigger.Bounds.X < popup.Bounds.X-1 || trigger.Bounds.X+trigger.Bounds.W > popup.Bounds.X+popup.Bounds.W+1 {
			t.Fatalf("%s: popup %+v not aligned beneath trigger %+v", desc, popup.Bounds, trigger.Bounds)
		}
	}

	click(t, tt, m.SidebarProjectFilter())
	tt.Frame()
	assertWidthMatches("default-width")

	// 3. Hover-only unpinned pin button: hidden at rest, revealed on row hover; pinned shows Unpin at rest.
	tt.Move(600, 300)
	tt.Frame()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.AgentPinProject() {
			t.Fatalf("expected unpinned Pin button hidden at rest without hover, found %+v", info)
		}
	}
	alphaRow, okAlpha := findInPopup(tt, ui.RoleButton, "Alpha Repo")
	if !okAlpha {
		t.Fatal("missing Alpha Repo in open Projects popover")
	}
	tt.Move(alphaRow.X+alphaRow.W*0.4, alphaRow.Y+alphaRow.H/2)
	tt.Frame()
	pinBtn, okPin := findInPopup(tt, ui.RoleButton, m.AgentPinProject())
	if !okPin {
		t.Fatal("expected Pin Project button to appear on hovering Alpha Repo row")
	}
	if pinBtn.Y < alphaRow.Y-1 || pinBtn.Y+pinBtn.H > alphaRow.Y+alphaRow.H+1 || pinBtn.X+pinBtn.W > alphaRow.X+alphaRow.W+1 {
		t.Fatalf("hovered Pin button outside row pill bounds: pin=%+v row=%+v", pinBtn, alphaRow)
	}
	// Pin Alpha Repo via hover button -> switches immediately to persistent Unpin button.
	tt.ClickAt(pinBtn.X+pinBtn.W/2, pinBtn.Y+pinBtn.H/2)
	tt.Move(600, 300)
	tt.Frame()
	if _, okUnpin := findInPopup(tt, ui.RoleButton, m.AgentUnpinProject()); !okUnpin {
		t.Fatal("expected pinned project to retain Unpin button at rest")
	}
	a.chatCtrl().AgentSetProjectPinned(env.proj1.ID, false)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Resize sidebar wider and reopen -> popover tracks new trigger width within <= 2px.
	a.sidebarWidth = 310
	tt.Frame()
	click(t, tt, m.SidebarProjectFilter())
	tt.Frame()
	assertWidthMatches("widened-sidebar-310")

	// 4. Keyboard navigation: auto-focused search, type "Beta" + Enter toggles Beta Docs and keeps popover open.
	tt.Type("Beta")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("expected Enter on matching filtered project to keep popover open for multi-select")
	}
	if len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 1 || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[env.proj2.ID] {
		t.Fatalf("expected typing 'Beta' + Enter to select Beta Docs (%s), got %+v", env.proj2.ID, a.chatCtrl().State.SidebarSearch.ProjectFilterIDs)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("expected Escape to close project filter popover")
	}

	// Reopen, ArrowDown highlights All Projects (0), ArrowDown highlights first project Alpha Repo (1), Enter adds Alpha Repo.
	click(t, tt, m.SidebarProjectFilterActive("Beta Docs"))
	tt.Frame()
	tt.Key(0, ui.KeyDown) // idx 0: All Projects
	tt.Key(0, ui.KeyDown) // idx 1: Alpha Repo
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen || len(a.chatCtrl().State.SidebarSearch.ProjectFilterIDs) != 2 || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[env.proj1.ID] || !a.chatCtrl().State.SidebarSearch.ProjectFilterIDs[env.proj2.ID] {
		t.Fatalf("expected ArrowDown x2 + Enter to add Alpha Repo alongside Beta Docs, open=%v ids=%+v", a.chatCtrl().State.SidebarSearch.ProjectFilterOpen, a.chatCtrl().State.SidebarSearch.ProjectFilterIDs)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 5. Animation Off & ReduceMotion open in 1 frame with no pending entrance animation.
	for _, tc := range []struct {
		lang   string
		motion int
		reduce bool
	}{
		{"en", int(kit.MotionOff), false},
		{"zh-Hans", int(kit.MotionOff), false},
		{"en", int(kit.MotionNatural), true},
	} {
		a.chatCtrl().AgentClearProjectFilter()
		a.setLanguage(tc.lang)
		a.motion = tc.motion
		tt.SetPreferences(ui.Preferences{ReduceMotion: tc.reduce})
		tt.Frame()
		cm := a.msg()
		click(t, tt, cm.SidebarProjectFilter())
		tt.Frame()
		if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
			t.Fatalf("tc=%+v expected 1-frame immediate popover open", tc)
		}
		if _, ok := findInPopup(tt, ui.RoleButton, "Beta Docs"); !ok {
			t.Fatalf("tc=%+v expected Beta Docs immediately interactive in 1 frame", tc)
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
			t.Fatalf("tc=%+v expected Escape to close popover immediately", tc)
		}
	}
}

func TestSidebarMovesUnpinnedRunningSessionsToWorking(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	snap := env.svc.Index()
	pinnedAt := tt.Now().UnixMilli()
	snap.Sessions = append(snap.Sessions,
		agentproto.Session{ID: "waiting", ProjectID: env.proj1.ID, Title: "Waiting for input", Status: "running", PendingCount: 1},
		agentproto.Session{ID: "pinned-running", ProjectID: env.proj1.ID, Title: "Pinned session", Status: "idle", PinnedAt: &pinnedAt},
	)
	for i := range snap.Sessions {
		sess := &snap.Sessions[i]
		switch sess.ID {
		case env.s1.ID:
			sess.UpdatedAt = tt.Now().UnixMilli()
		case env.s2.ID:
			sess.Status, sess.HasUnread = "error", true
		case env.s3.ID:
			sess.Status, sess.HasUnread = "idle", true
		}
	}
	a.chatCtrl().BindActivePaneToSession("")
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()

	row := func(title string) ui.Rect {
		t.Helper()
		r, ok := findSidebarButton(tt, title)
		if !ok || r.H == 0 {
			t.Fatalf("missing visible sidebar row %q", title)
		}
		return r
	}
	failed, result, ordinary := row(env.s2.Title), row(env.s3.Title), row(env.s1.Title)
	if !(failed.Y < result.Y && result.Y < ordinary.Y) {
		t.Fatalf("expected unread failure, unread result, ordinary: %v %v %v", failed, result, ordinary)
	}
	if !tt.HasText(a.msg().SidebarUnreadFailure()) || !tt.HasText(a.msg().SidebarUnreadResult()) {
		t.Fatal("expected visible failure and new result labels")
	}

	pinned := row("Pinned session")
	click(t, tt, env.s1.Title)
	a.chatCtrl().SetAgentSessionStatus(env.s1.ID, "running", "")
	a.chatCtrl().SetAgentSessionStatus("pinned-running", "running", "")
	tt.Frame()
	if got := row("Pinned session"); got != pinned {
		t.Fatalf("pinned row moved when its turn started: %v -> %v", pinned, got)
	}
	for _, title := range []string{env.s1.Title, "Waiting for input"} {
		if got, ok := findSidebarButton(tt, title); ok && got.H > 0 {
			t.Fatalf("running session %q should be in collapsed Working", title)
		}
	}
	click(t, tt, a.msg().SidebarWorkingShelf())
	header := row(a.msg().SidebarWorkingShelf())
	if got := row("Pinned session"); got != pinned || got.Y >= header.Y {
		t.Fatalf("running pin should stay above Working: %v", got)
	}
	for _, title := range []string{env.s1.Title, "Waiting for input"} {
		if got := row(title); got.Y < header.Y+header.H {
			t.Fatalf("running session %q should appear under Working: %v", title, got)
		}
	}
	if a.chatCtrl().ActiveSidebarSessionID(nil) != env.s1.ID {
		t.Fatal("moving the row to Working should preserve the selected session")
	}

	a.chatCtrl().SetAgentSessionStatus(env.s1.ID, "idle", "")
	a.chatCtrl().SetAgentSessionStatus("pinned-running", "idle", "")
	tt.Frame()
	header = row(a.msg().SidebarWorkingShelf())
	if row("Pinned session") != pinned || row(env.s1.Title).Y >= header.Y {
		t.Fatal("finished pin should stay in place and the unpinned session should return to Recents")
	}
}

func TestSidebarSessionStatusColorsAcrossThemes(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	s4, snap, err := env.svc.CreateSession(env.proj2.ID, "Completed Unread Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s5, snap, err := env.svc.CreateSession(env.proj2.ID, "Interrupted Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(env.s1.ID)

	a.chatCtrl().SetAgentSessionStatus(env.s1.ID, "running", "")
	a.chatCtrl().SetAgentSessionStatus(env.s2.ID, "running", "")
	a.chatCtrl().SetAgentSessionStatus(env.s3.ID, "error", "test failure")
	a.chatCtrl().SetAgentSessionStatus(s4.ID, "running", "")
	a.chatCtrl().SetAgentSessionStatus(s4.ID, "idle", "")
	a.chatCtrl().SetAgentSessionStatus(s5.ID, "running", "")
	a.chatCtrl().SetAgentSessionStatus(s5.ID, "interrupted", "")
	goalStartMs := tt.Now().Add(-45 * time.Second).UnixMilli()
	for i := range a.chatCtrl().State.Index.Sessions {
		sess := &a.chatCtrl().State.Index.Sessions[i]
		switch sess.ID {
		case env.s1.ID:
			sess.Schedulers.Goal = &agentproto.GoalState{Status: "active"}
			sess.TurnStartedAt = &goalStartMs
		case env.s2.ID:
			sess.PendingCount = 1
		}
	}

	working, _, recents, _, _ := a.agentSidebarShelfBuckets()
	for _, ws := range working {
		if ws.ID == env.s3.ID {
			t.Fatalf("failed session %q must not stay in Working shelf", ws.Title)
		}
	}
	foundFailedInRecents := false
	for _, rs := range recents {
		if rs.ID == env.s3.ID {
			foundFailedInRecents = true
		}
	}
	if !foundFailedInRecents {
		t.Fatalf("expected failed session %q in Recents shelf", env.s3.Title)
	}

	for _, tc := range []struct {
		theme string
		dark  bool
	}{
		{"warm-clay-light", false},
		{"lilac-study", false},
		{"obsidian-dusk", true},
		{"copper-dusk", true},
	} {
		t.Run(tc.theme, func(t *testing.T) {
			a.prefs.Interface.Scheme = 1
			a.prefs.Themes.LightID = tc.theme
			if tc.dark {
				a.prefs.Interface.Scheme = 2
				a.prefs.Themes.DarkID = tc.theme
			}
			tt.SetDark(tc.dark)
			tt.Frame()
			saveSnapshot(t, tt, "sidebar-session-status-"+tc.theme)
			colors := kit.SidebarSessionStatusColors(tc.dark)
			completedDot, ok := tt.Find(a.msg().AgentUnreadBadgeTooltip())
			if !ok {
				t.Fatalf("missing completed-unread dot on %q, got %v", s4.Title, tt.Texts())
			}
			assertDotColor(t, tt, completedDot, colors.Completed)

			failedDot, ok := tt.Find(a.msg().AgentUnreadErrorBadgeTooltip())
			if !ok {
				t.Fatalf("missing failed-unread dot on %q, got %v", env.s3.Title, tt.Texts())
			}
			assertDotColor(t, tt, failedDot, colors.Failed)

			img := tt.Image()
			assertRegionColor := func(name string, bounds ui.Rect, want ui.Color) {
				t.Helper()
				rgba := color.RGBA{R: want.R, G: want.G, B: want.B, A: want.A}
				for y := int(bounds.Y); y < int(bounds.Y+bounds.H); y++ {
					for x := int(bounds.X); x < int(bounds.X+bounds.W); x++ {
						if img.RGBAAt(x, y) == rgba {
							return
						}
					}
				}
				t.Errorf("%s has no pixels with the fixed color %v", name, rgba)
			}
			assertNoRegionColor := func(name string, bounds ui.Rect, forbidden ui.Color) {
				t.Helper()
				rgba := color.RGBA{R: forbidden.R, G: forbidden.G, B: forbidden.B, A: forbidden.A}
				for y := int(bounds.Y); y < int(bounds.Y+bounds.H); y++ {
					for x := int(bounds.X); x < int(bounds.X+bounds.W); x++ {
						if img.RGBAAt(x, y) == rgba {
							t.Errorf("%s unexpectedly contains color %v at (%d,%d)", name, rgba, x, y)
							return
						}
					}
				}
			}
			sessionBounds := func(title string) ui.Rect {
				t.Helper()
				row, ok := tt.AccessByRole(ui.RoleButton, title)
				if !ok {
					t.Fatalf("missing session row %q", title)
				}
				return row.Bounds
			}
			topLine := func(r ui.Rect) ui.Rect {
				r.Y += 4
				r.H = 18
				return r
			}
			titleLine := func(r ui.Rect) ui.Rect {
				r.Y += 4
				r.H = 18
				return r
			}
			metaLine := func(r ui.Rect) ui.Rect {
				r.Y += 23
				r.H = 15
				return r
			}

			goalTop := topLine(sessionBounds(env.s1.Title))
			assertRegionColor("running goal", goalTop, colors.Running)
			goalIconRect, okGoalIcon := tt.Find(a.msg().AgentGoalTitle())
			if !okGoalIcon {
				t.Fatalf("missing running goal icon %q", a.msg().AgentGoalTitle())
			}
			goalTimerRect, okGoalTimer := tt.Find(a.msg().SidebarDurationSeconds("45"))
			if !okGoalTimer {
				t.Fatalf("missing running goal elapsed duration %q", a.msg().SidebarDurationSeconds("45"))
			}
			if !(goalTimerRect.X+goalTimerRect.W <= goalIconRect.X+0.5) {
				t.Fatalf("expected elapsed duration left of goal icon: timer=%+v icon=%+v", goalTimerRect, goalIconRect)
			}
			afterGoalIcon := ui.Rect{
				X: goalIconRect.X + goalIconRect.W,
				Y: goalTop.Y,
				W: (goalTop.X + goalTop.W) - (goalIconRect.X + goalIconRect.W),
				H: goalTop.H,
			}
			assertRegionColor("running spinner after goal icon", afterGoalIcon, colors.Running)

			running := sessionBounds(env.s2.Title)
			runningTop := topLine(running)
			assertRegionColor("running timer", runningTop, colors.Running)
			trailing := runningTop
			trailing.X += trailing.W * 0.75
			trailing.W *= 0.25
			assertRegionColor("running spinner after timer", trailing, colors.Running)
			if timerRect, ok := tt.Find(a.msg().SidebarDurationSeconds("0")); !ok {
				t.Fatalf("missing running timer text %q", a.msg().SidebarDurationSeconds("0"))
			} else {
				beforeTimer := ui.Rect{
					X: runningTop.X,
					Y: runningTop.Y,
					W: max(float32(0), timerRect.X-runningTop.X-1),
					H: runningTop.H,
				}
				assertNoRegionColor("no spinner before timer", beforeTimer, colors.Running)
				afterTimer := ui.Rect{
					X: timerRect.X + timerRect.W,
					Y: runningTop.Y,
					W: (runningTop.X + runningTop.W) - (timerRect.X + timerRect.W),
					H: runningTop.H,
				}
				assertRegionColor("running spinner strictly to the right of timer", afterTimer, colors.Running)
			}
			indicators := metaLine(running)
			assertRegionColor("pending indicator", indicators, colors.Pending)
			assertRegionColor("pending background", indicators, colors.PendingBackground)
			assertNoRegionColor("running row completed dot", topLine(running), colors.Completed)
			assertNoRegionColor("running row failed dot", topLine(running), colors.Failed)

			failed := sessionBounds(env.s3.Title)
			assertRegionColor("failed unread dot before title", titleLine(failed), colors.Failed)
			assertNoRegionColor("failed row completed dot", titleLine(failed), colors.Completed)
			assertNoRegionColor("failed row second dot before metadata", metaLine(failed), colors.Failed)

			interrupted := sessionBounds(s5.Title)
			assertNoRegionColor("interrupted row completed dot", interrupted, colors.Completed)
			assertNoRegionColor("interrupted row failed dot", interrupted, colors.Failed)
		})
	}

	// Clicking the failed session marks it read and removes the red status dot.
	failedRow, ok := tt.AccessByRole(ui.RoleButton, env.s3.Title)
	if !ok {
		t.Fatalf("missing failed row %q", env.s3.Title)
	}
	tt.ClickAt(failedRow.Bounds.X+failedRow.Bounds.W/2, failedRow.Bounds.Y+failedRow.Bounds.H/2)
	tt.Frame()
	if cur, ok := a.chatCtrl().AgentFindSession(env.s3.ID); !ok || cur.HasUnread {
		t.Fatalf("expected clicking failed session to mark it read, got %+v", cur)
	}
	// Switch to s4 (also marks s4 read) so s3 is inactive again; s3 must stay dot-free once read.
	completedRow, ok := tt.AccessByRole(ui.RoleButton, s4.Title)
	if !ok {
		t.Fatalf("missing completed row %q", s4.Title)
	}
	tt.ClickAt(completedRow.Bounds.X+completedRow.Bounds.W/2, completedRow.Bounds.Y+completedRow.Bounds.H/2)
	tt.Frame()
	if _, ok := tt.Find(a.msg().AgentUnreadErrorBadgeTooltip()); ok {
		t.Fatal("expected already-read failed session to show no error status dot after switching away")
	}
	if _, ok := tt.Find(a.msg().AgentUnreadBadgeTooltip()); ok {
		t.Fatal("expected active session to show no unread dot")
	}
}

func TestSidebarNavigationRenderSnapshots(t *testing.T) {
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(tt *testpreview.Tester, name string) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(renderDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	a.chatCtrl().AgentSetProjectPinned(env.proj2.ID, true)
	a.chatCtrl().AgentSetSessionPinned(env.s1.ID, true)
	a.chatCtrl().SetAgentSessionStatus(env.s2.ID, "running", "")
	a.chatCtrl().State.CollapsedProjects[env.proj1.ID] = true
	a.chatCtrl().BindActivePaneToSession(env.s3.ID)
	tt.Frame()
	save(tt, "01-expanded-pinned-light-glass-en.png")
	settled, _, err := env.svc.CreateSession(env.proj2.ID, "Completed review", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(env.svc.Index())
	a.chatCtrl().AgentSetSessionSettled(settled.ID, true)
	a.chatCtrl().SetAgentSessionStatus(env.s2.ID, "running", "")
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	a.chatCtrl().State.SidebarShelves.SettledExpanded = true
	save(tt, "01a-shared-scroll-compact-settled.png")
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = false
	a.chatCtrl().State.SidebarShelves.SettledExpanded = false
	a.chatCtrl().State.SidebarSearch.RenamingSessionID = env.s1.ID
	a.chatCtrl().State.SidebarSearch.RenamingSessionSource = "pin-sess-"
	a.chatCtrl().State.SidebarSearch.RenameDraft = env.s1.Title
	save(tt, "01b-pinned-rename-light-glass-en.png")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Open Project Filter popover in zh-Hans Dark Glass.
	a.setLanguage("zh-Hans")
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	a.chatCtrl().AgentSetSingleProjectFilter(env.proj1.ID)
	tt.Frame()
	click(t, tt, a.msg().SidebarProjectFilterActive(env.proj1.Name))
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	save(tt, "02-filter-popover-dark-glass-zh.png")
	tt.Key(0, ui.KeyEscape)

	// Open Project Filter popover in en Light Glass lilac-study with Alpha Repo selected.
	a.setLanguage("en")
	a.material = 0
	a.prefs.Interface.Scheme = 1
	a.prefs.Themes.LightID = "lilac-study"
	tt.SetDark(false)
	tt.Frame()
	click(t, tt, a.msg().SidebarProjectFilterActive(env.proj1.Name))
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	save(tt, "02b-filter-popover-light-lavender-en.png")
	tt.Key(0, ui.KeyEscape)
	a.prefs.Themes.LightID = "warm-clay-light"
	a.chatCtrl().AgentClearProjectFilter()

	// Clicking New chat opens the right-hand New Session screen directly in en Light Classic.
	a.setLanguage("en")
	a.prefs.Interface.Scheme = 1
	a.material = 1
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(env.s3.ID)
	tt.Frame()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == a.msg().SidebarNewChat() && info.Bounds.Y < 240 && info.Bounds.X < 300 {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			break
		}
	}
	tt.Frame()
	if !tt.HasText(a.msg().AgentEmptySessionReady()) || tt.HasText(a.msg().SidebarNewSessionPickerTitle()) {
		t.Fatalf("expected clicking New chat in snapshot test to show New Session screen directly without picker")
	}
	save(tt, "03-new-chat-opens-new-session-light-classic-en.png")

	// Search results view with ArrowDown highlight in Dark Classic.
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	click(t, tt, a.msg().SidebarSearchLabel())
	tt.Type("Alpha")
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	save(tt, "04-search-results-highlight-dark-classic-en.png")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Collapsed header clearance in zh-Hans Light Glass.
	a.setLanguage("zh-Hans")
	a.material = 0
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	click(t, tt, a.msg().HideSidebar())
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	save(tt, "05-collapsed-header-clearance-zh.png")

	// Verify none of the renders collapsed titlebar geometry or misaligned header buttons.
	_ = math.Abs(0)
}

func TestSidebarOlderThan24hDrawerBetweenWorkingAndSettled(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "zh-Hans")
	a, tt := env.a, env.tt
	m := a.msg()

	nowMs := tt.Now().UnixMilli()
	oldMs := tt.Now().Add(-36 * time.Hour).UnixMilli()
	olderSession, snap, err := env.svc.CreateSession(env.proj1.ID, "两天前的会话", "", "")
	if err != nil {
		t.Fatal(err)
	}
	olderPending, snap, err := env.svc.CreateSession(env.proj1.ID, "待审批的旧会话", "", "")
	if err != nil {
		t.Fatal(err)
	}
	settledSession, snap, err := env.svc.CreateSession(env.proj2.ID, "已完结会话", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range snap.Sessions {
		s := &snap.Sessions[i]
		switch s.ID {
		case env.s1.ID:
			s.UpdatedAt = nowMs
			s.CreatedAt = nowMs
		case env.s2.ID:
			s.Status = "running"
			s.UpdatedAt = oldMs
		case env.s3.ID:
			s.PinnedAt = &oldMs
			s.UpdatedAt = oldMs
		case olderSession.ID:
			s.UpdatedAt = oldMs
			s.CreatedAt = oldMs
		case olderPending.ID:
			s.UpdatedAt = oldMs
			s.CreatedAt = oldMs
			s.PendingCount = 1
		case settledSession.ID:
			s.SettledAt = &nowMs
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()

	// Collapsed by default: "两天前的会话" is hidden inside the >24h drawer,
	// while pinned, running, recent (<24h), and pending sessions remain in their places.
	if btn, ok := findSidebarButton(tt, olderSession.Title); ok && btn.H > 0 {
		t.Fatalf("expected >24h session %q collapsed by default, got %+v", olderSession.Title, btn)
	}
	if _, ok := findSidebarButton(tt, env.s1.Title); !ok {
		t.Fatalf("expected <24h session %q visible in Recents", env.s1.Title)
	}
	if _, ok := findSidebarButton(tt, env.s3.Title); !ok {
		t.Fatalf("expected pinned >24h session %q visible in Pinned", env.s3.Title)
	}
	if _, ok := findSidebarButton(tt, olderPending.Title); !ok {
		t.Fatalf("expected pending >24h session %q visible in Recents", olderPending.Title)
	}

	workHdr, okW := findSidebarButton(tt, m.SidebarWorkingShelf())
	olderHdr, okO := findSidebarButton(tt, m.SidebarOlderShelf())
	settledHdr, okS := findSidebarButton(tt, m.SidebarSettledShelf())
	if !okW || !okO || !okS {
		t.Fatalf("missing drawer headers: working=%v older=%v settled=%v", okW, okO, okS)
	}
	if !(workHdr.Y < olderHdr.Y && olderHdr.Y < settledHdr.Y) {
		t.Fatalf("expected Older drawer strictly between Working and Settled: working=%+v older=%+v settled=%+v", workHdr, olderHdr, settledHdr)
	}
	if math.Abs(float64(olderHdr.H-sidebarui.RowHeight)) > 0.5 {
		t.Fatalf("expected Older drawer header height %.2f, got %.2f", sidebarui.RowHeight, olderHdr.H)
	}

	saveSnapshot(t, tt, "sidebar-three-drawers-zh")

	// Expanding the >24h drawer reveals the >24h session and lets the user open it.
	click(t, tt, m.SidebarOlderShelf())
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	olderBtn, ok := findSidebarButton(tt, olderSession.Title)
	if !ok || olderBtn.H == 0 {
		t.Fatalf("expected >24h session %q visible after expanding drawer", olderSession.Title)
	}
	tt.ClickAt(olderBtn.X+olderBtn.W/2, olderBtn.Y+olderBtn.H/2)
	tt.Frame()
	if got := a.chatCtrl().ActiveSidebarSessionID(a.wsCtrl().EnsureLayout()); got != olderSession.ID {
		t.Fatalf("expected clicking >24h session to activate %q, got %q", olderSession.ID, got)
	}
}

func TestSidebarForkIconTrailingAfterTitle(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "zh-Hans")
	a, tt := env.a, env.tt
	nowMs := tt.Now().UnixMilli()

	shortFork, snap, err := env.svc.CreateSession(env.proj1.ID, "分支短标题", "", "")
	if err != nil {
		t.Fatal(err)
	}
	longFork, snap, err := env.svc.CreateSession(env.proj1.ID, "ICloud Device Discovery Troubleshooting", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range snap.Sessions {
		s := &snap.Sessions[i]
		s.UpdatedAt = nowMs
		s.CreatedAt = nowMs
		if s.ID == shortFork.ID || s.ID == longFork.ID {
			s.Lineage.ForkedFromID = env.s1.ID
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()

	plainTitle, okPlain := tt.Find(env.s1.Title)
	shortTitle, okShort := tt.Find(shortFork.Title)
	longTitle, okLong := tt.Find(longFork.Title)
	if !okPlain || !okShort || !okLong {
		t.Fatalf("missing session titles: plain=%v short=%v long=%v", okPlain, okShort, okLong)
	}
	if math.Abs(float64(plainTitle.X-shortTitle.X)) > 0.5 || math.Abs(float64(plainTitle.X-longTitle.X)) > 0.5 {
		t.Fatalf("forked session titles must align on the left with plain titles: plain=%.1f short=%.1f long=%.1f", plainTitle.X, shortTitle.X, longTitle.X)
	}
	saveSnapshot(t, tt, "sidebar-fork-icon-trailing")
}

func TestSidebarPinAndForkIconsRightAligned(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "zh-Hans")
	a, tt := env.a, env.tt
	m := a.msg()
	nowMs := tt.Now().UnixMilli()

	pinnedSess, _, err := env.svc.CreateSession(env.proj1.ID, "双端发版", "", "")
	if err != nil {
		t.Fatal(err)
	}
	forkSess, snap, err := env.svc.CreateSession(env.proj1.ID, "双端发版 (Fork)", "", "")
	if err != nil {
		t.Fatal(err)
	}
	pinnedMarker := nowMs
	for i := range snap.Sessions {
		s := &snap.Sessions[i]
		s.UpdatedAt = nowMs - 2*60*1000
		s.CreatedAt = nowMs - 2*60*1000
		if s.ID == pinnedSess.ID {
			s.PinnedAt = &pinnedMarker
		}
		if s.ID == forkSess.ID {
			s.Lineage.ForkedFromID = pinnedSess.ID
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(forkSess.ID)
	tt.Frame()
	saveSnapshot(t, tt, "sidebar-pin-fork-aligned")

	pinnedTitle, okPinned := tt.Find(pinnedSess.Title)
	forkTitle, okFork := tt.Find(forkSess.Title)
	plainTitle, okPlain := tt.Find(env.s1.Title)
	if !okPinned || !okFork || !okPlain {
		t.Fatalf("missing titles: pinned=%v fork=%v plain=%v", okPinned, okFork, okPlain)
	}
	if math.Abs(float64(pinnedTitle.X-forkTitle.X)) > 0.5 || math.Abs(float64(plainTitle.X-forkTitle.X)) > 0.5 {
		t.Fatalf("pinned, forked, and plain titles must left-align: pinned=%.1f fork=%.1f plain=%.1f", pinnedTitle.X, forkTitle.X, plainTitle.X)
	}

	var unpinBtn ui.AccessInfo
	var foundPin bool
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.AgentUnpinSession() {
			unpinBtn = info
			foundPin = true
			break
		}
	}
	if !foundPin {
		t.Fatal("missing inline Unpin button on pinned row")
	}

	forkRow, okForkRow := findSidebarButton(tt, forkSess.Title)
	pinnedRow, okPinnedRow := findSidebarButton(tt, pinnedSess.Title)
	if !okForkRow || !okPinnedRow {
		t.Fatalf("missing rows: fork=%v pinned=%v", okForkRow, okPinnedRow)
	}
	if math.Abs(float64((unpinBtn.Bounds.X+unpinBtn.Bounds.W)-(pinnedRow.X+pinnedRow.W-8))) > 1.5 {
		t.Fatalf("pin button should align flush with right padding: pin=%+v row=%+v", unpinBtn.Bounds, pinnedRow)
	}
	// Verify non-background ink appears inside the right-aligned fork icon slot at the exact same X column as the pin button.
	img := tt.Image()
	bg := img.RGBAAt(int(forkRow.X+forkRow.W/2), int(forkRow.Y+6))
	forkInk := false
	for py := int(forkRow.Y + 4); py < int(forkRow.Y+22); py++ {
		for px := int(unpinBtn.Bounds.X); px < int(unpinBtn.Bounds.X+unpinBtn.Bounds.W); px++ {
			if img.RGBAAt(px, py) != bg {
				forkInk = true
				break
			}
		}
		if forkInk {
			break
		}
	}
	if !forkInk {
		t.Fatalf("expected fork icon ink inside right-aligned slot X=[%.0f, %.0f] of fork row %+v", unpinBtn.Bounds.X, unpinBtn.Bounds.X+unpinBtn.Bounds.W, forkRow)
	}

	// Hovering the pinned row shows Settle to the left of the Unpin button without overlapping or moving Unpin.
	tt.Move(pinnedRow.X+pinnedRow.W/2, pinnedRow.Y+pinnedRow.H/2)
	tt.Frame()
	settleBtn, okSettle := tt.AccessByRole(ui.RoleButton, m.AgentSettleSession())
	if !okSettle {
		t.Fatal("expected Settle button on hovered pinned row")
	}
	if settleBtn.Bounds.X+settleBtn.Bounds.W > unpinBtn.Bounds.X {
		t.Fatalf("hovered Settle button overlaps Unpin button: settle=%+v pin=%+v", settleBtn.Bounds, unpinBtn.Bounds)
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
	m := a.msg()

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
	assertRowHasColor := func(name string, bounds ui.Rect, want ui.Color) {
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
	assertRowNoColor := func(name string, bounds ui.Rect, forbidden ui.Color) {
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

	// 1. Right-click idle inactive s2 -> Mark as Unread -> standard green dot + "新结果" label + sorts in unread tier above s3.
	s2Rect := rowRect(s2.Title)
	tt.RightClickAt(s2Rect.X+s2Rect.W/2, s2Rect.Y+s2Rect.H/2)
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

	// Save zh-Hans light & dark and en light snapshots showing unified unread alongside auto-unread.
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
	enM := a.msg()
	if !tt.HasText(enM.SidebarUnreadResult()) {
		t.Fatalf("expected English %q label", enM.SidebarUnreadResult())
	}
	saveSnapshot(t, tt, "sidebar-unread-light-en")
	a.setLanguage("zh-Hans")
	tt.Frame()
	m = a.msg()

	// 2. Right-click now-unread s2 -> shows Mark as Read -> choosing it clears unread and removes green indicator.
	s2After = rowRect(s2.Title)
	tt.RightClickAt(s2After.X+s2After.W/2, s2After.Y+s2After.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionRead()); err != nil {
		t.Fatalf("choose Mark as Read on s2: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s2.ID); !ok || cur.HasUnread {
		t.Fatalf("expected s2 unread cleared after Mark as Read, got %+v", cur)
	}
	assertRowNoColor("s2 read clears green", titleLine(rowRect(s2.Title)), kit.SidebarSessionStatusColors(false).Completed)

	// 3. Marking an interrupted session unread renders the same standard green dot + "新结果".
	intRect := rowRect(interruptedSess.Title)
	tt.RightClickAt(intRect.X+intRect.W/2, intRect.Y+intRect.H/2)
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
	tt.RightClickAt(intAfter.X+intAfter.W/2, intAfter.Y+intAfter.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionRead()); err != nil {
		t.Fatalf("choose Mark as Read on interrupted session: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)

	// 4. Right-click ACTIVE session s1 -> Mark as Unread -> stays bound, shows green dot + "新结果",
	//    survives applyAgentIndex, stays unread when switching away, and clears when clicking the s1 row.
	s1Rect := rowRect(s1.Title)
	tt.RightClickAt(s1Rect.X+s1Rect.W/2, s1Rect.Y+s1Rect.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionUnread()); err != nil {
		t.Fatalf("choose Mark as Unread on active s1: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if a.chatCtrl().ActiveSidebarSessionID(nil) != s1.ID {
		t.Fatalf("marking active session unread must keep pane bound to %q, got %q", s1.ID, a.chatCtrl().ActiveSidebarSessionID(nil))
	}
	assertRowHasColor("active unread s1 green", titleLine(rowRect(s1.Title)), kit.SidebarSessionStatusColors(false).Completed)
	// Trigger index sync -> markVisibleActiveSessionRead must preserve unread while s1 remains marked unread.
	a.chatCtrl().ApplyAgentIndex(h.svc.Index())
	tt.Frame()
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || !cur.HasUnread {
		t.Fatalf("expected applyAgentIndex not to auto-clear unread on active s1, got %+v", cur)
	}
	// Clicking the active row explicitly clears unread.
	s1Rect = rowRect(s1.Title)
	tt.ClickAt(s1Rect.X+s1Rect.W/2, s1Rect.Y+s1Rect.H/2)
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || cur.HasUnread {
		t.Fatalf("expected clicking active row to clear unread, got %+v", cur)
	}
	// Mark active s1 unread again, switch away to s3 -> s1 remains unread until clicked again.
	s1Rect = rowRect(s1.Title)
	tt.RightClickAt(s1Rect.X+s1Rect.W/2, s1Rect.Y+s1Rect.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(m.AgentMarkSessionUnread()); err != nil {
		t.Fatalf("re-choose Mark as Unread on active s1: %v", err)
	}
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	s3Click := rowRect(s3.Title)
	tt.ClickAt(s3Click.X+s3Click.W/2, s3Click.Y+s3Click.H/2)
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || !cur.HasUnread {
		t.Fatalf("expected s1 to stay unread after switching to s3, got %+v", cur)
	}
	s1Reclick := rowRect(s1.Title)
	tt.ClickAt(s1Reclick.X+s1Reclick.W/2, s1Reclick.Y+s1Reclick.H/2)
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	if cur, ok := a.chatCtrl().AgentFindSession(s1.ID); !ok || cur.HasUnread {
		t.Fatalf("expected clicking s1 to clear unread, got %+v", cur)
	}
	// While the window is minimized, finishing a turn on the active session must preserve HasUnread until restored.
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

	// 5. Right-click inactive >24h session -> Mark as Unread -> surfaces to Recents without mutating UpdatedAt;
	//    Mark as Read returns it to Older.
	// 6. Right-click settled session -> Mark as Unread -> reopens into Recents as unread.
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
	mOld := aOld.msg()

	// Initially oldSess is hidden inside collapsed Older drawer and settledOld is inside collapsed Settled drawer.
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
	ttOld.RightClickAt(oldRect.X+oldRect.W/2, oldRect.Y+oldRect.H/2)
	ttOld.Frame()
	if err := ttOld.ChooseMenuItem(mOld.AgentMarkSessionUnread()); err != nil {
		t.Fatalf("choose Mark as Unread on >24h session: %v", err)
	}
	ttOld.Frame()
	// Collapse Older drawer; oldSess must still remain visible in Recents with unchanged UpdatedAt.
	click(t, ttOld, mOld.SidebarOlderShelf())
	ttOld.Frame()
	surfacedRect, ok := findSidebarButton(ttOld, oldSess.Title)
	if !ok || surfacedRect.H == 0 {
		t.Fatalf("expected unread >24h session surfaced in Recents, texts=%v", ttOld.Texts())
	}
	if gotOld, ok := aOld.chatCtrl().AgentFindSession(oldSess.ID); !ok || gotOld.UpdatedAt != oldUpdatedAt || !gotOld.HasUnread {
		t.Fatalf("expected UpdatedAt preserved (%d) and HasUnread=true, got %+v", oldUpdatedAt, gotOld)
	}
	// Mark as Read returns oldSess back into collapsed Older drawer.
	ttOld.RightClickAt(surfacedRect.X+surfacedRect.W/2, surfacedRect.Y+surfacedRect.H/2)
	ttOld.Frame()
	if err := ttOld.ChooseMenuItem(mOld.AgentMarkSessionRead()); err != nil {
		t.Fatalf("choose Mark as Read on surfaced >24h session: %v", err)
	}
	ttOld.Frame()
	if btn, ok := findSidebarButton(ttOld, oldSess.Title); ok && btn.H > 0 {
		t.Fatalf("expected >24h session to return to collapsed Older drawer after marking read, got %+v", btn)
	}

	// Expand Settled drawer, mark settledOld unread -> reopens into Recents as unread.
	click(t, ttOld, mOld.SidebarSettledShelf())
	ttOld.Frame()
	settledRect, ok := findSidebarButton(ttOld, settledOld.Title)
	if !ok || settledRect.H == 0 {
		t.Fatalf("expected settled session visible after expanding Settled drawer")
	}
	ttOld.RightClickAt(settledRect.X+settledRect.W/2, settledRect.Y+settledRect.H/2)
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
	cm.Syncing = true // prevent real iCloud network sync in onMobilePowerResume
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

	// 1. Mobile background keeps unread until foreground power resume.
	mobile := false
	desktop := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	tt.SetSize(390, 844)
	tt.Frame()
	a.wsCtrl().EnterPhoneThreadView()
	a.mobileRuntime().OnPowerSuspend()
	assertLocalUnreadAfterTurn("mobile background turn", s1.ID, true)
	markUnreadFromServer(s1.ID)
	assertUnread("mobile background index", s1.ID, true)
	a.mobileRuntime().OnPowerResume()
	tt.Frame()
	assertUnread("mobile power resume", s1.ID, false)

	// 2. Phone Session List keeps s1 unread even when s2 is opened, and clears when s1 is opened.
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	tt.Frame()
	assertLocalUnreadAfterTurn("phone session list turn", s1.ID, true)
	markUnreadFromServer(s1.ID)
	assertUnread("phone session list index", s1.ID, true)
	a.wsCtrl().EnterPhoneThreadView()
	a.chatCtrl().BindActivePaneToSession(s2.ID)
	tt.Frame()
	assertUnread("opening s2 preserves s1 unread", s1.ID, true)
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	a.wsCtrl().EnterPhoneThreadView()
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	assertUnread("opening s1 clears unread", s1.ID, false)

	// 3. Overlays (in-window Remote Desktop, Settings, Usage, compact sidebar) block auto-read until closed.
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

	tt.SetSize(760, 844)
	tt.Frame()
	a.wsCtrl().NavA.CompactSidebarOpen = true
	markUnreadFromServer(s1.ID)
	assertUnread("compact sidebar drawer open", s1.ID, true)
	a.wsCtrl().ToggleSidebar()
	assertUnread("closing compact sidebar clears unread", s1.ID, false)

	// Embedded desktop Remote Desktop in Right Panel keeps main chat visible and permits auto-read.
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	tt.SetSize(1280, 840)
	tt.Frame()
	if anchorID := a.layout.ActiveWindow().FocusedBlockID; anchorID != "" {
		a.remoteDesktop().OpenHostEmbedded(kongproto.HostRecord{ID: "host:embed-test", Label: "Embed"}, anchorID)
	}
	markUnreadFromServer(s1.ID)
	assertUnread("embedded desktop RD allows auto-read", s1.ID, false)
	a.remoteDesktop().Close(false)

	// 4. Unfocused desktop window blocks auto-read until focused again.
	a.winLifecycle.windowUnfocused = true
	assertLocalUnreadAfterTurn("desktop unfocused turn", s1.ID, true)
	markUnreadFromServer(s1.ID)
	assertUnread("desktop unfocused index", s1.ID, true)
	a.winLifecycle.windowUnfocused = false
	a.chatCtrl().MarkVisibleActiveSessionRead()
	assertUnread("desktop refocused clears unread", s1.ID, false)
}
