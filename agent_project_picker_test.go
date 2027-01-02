//go:build !ios && !android

package main

import (
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func saveProjectPickerTestPNG(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func setupMultiHostProjectPickerTestApp(t *testing.T, lang string) (*app, *agentsvc.Service) {
	t.Helper()
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = lang
	a.setLanguage(lang)
	a.motion = int(kit.MotionOff)
	a.server.Connected = true
	a.server.Status.HostLabel = "dev"
	a.setTestAgentService(svc)

	localProjects := []agentproto.Project{
		{ID: "local-kong", Name: "Kong", RootPath: "/Users/dev/Kong"},
		{ID: "local-creation", Name: agentproto.CreationProjectName, RootPath: "/Users/dev/Kong", Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation}},
		{ID: "local-keelkit", Name: "keelkit", RootPath: "/Users/dev/keelkit"},
		{ID: "local-lab", Name: "07", RootPath: "/Users/dev/07"},
		{ID: "local-mygo", Name: "mygo-kong", RootPath: "/Users/dev/mygo-kong"},
	}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{Projects: localProjects})

	hosts := []kongproto.HostRecord{
		{ID: "build-pc", Label: "build-pc"},
		{ID: "dev-remote", Label: "dev-remote"},
		{ID: "game", Label: "game"},
	}
	a.gw.Mu.Lock()
	a.gw.Hosts = hosts
	for _, h := range hosts {
		a.gw.Nodes[h.ID] = &meshNodeState{ServerConnState: serverConnState{Record: h, Connected: true}}
	}
	a.gw.Mu.Unlock()

	a.gwMgr().RecordServerAgentIndex("build-pc", agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "magic-comfy", Name: "ComfyUI-aki", RootPath: "/srv/ComfyUI-aki"},
			{ID: "magic-lab", Name: "07", RootPath: "/srv/07"},
			{ID: "magic-deepface", Name: "DeepFace", RootPath: "/srv/DeepFace"},
		},
	})
	a.gwMgr().RecordServerAgentIndex("dev-remote", agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "dr-lab", Name: "07", RootPath: "/srv/dev-remote/07"},
			{ID: "dr-game", Name: "Game", RootPath: "/srv/dev-remote/Game"},
		},
	})
	a.gwMgr().RecordServerAgentIndex("game", agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "game-sampledata", Name: "sampledata", RootPath: "/srv/game/sampledata"},
			{ID: "game-mini", Name: "mini-app-shell", RootPath: "/srv/game/mini-app-shell"},
			{ID: "game-utility-x", Name: "utility-x-cli", RootPath: "/srv/game/utility-x-cli"},
			{ID: "game-releasetools", Name: "codesandbox-releasetools", RootPath: "/srv/game/codesandbox-releasetools"},
			{ID: "game-lab", Name: "07", RootPath: "/srv/game/07"},
			{ID: "game-rs", Name: "sampledata-rs", RootPath: "/srv/game/sampledata-rs"},
			{ID: "game-dune", Name: "dune", RootPath: "/srv/game/dune"},
		},
	})

	for _, id := range []string{"local-keelkit", qualifyServerEntityID("dev-remote", "dr-game"), "local-kong", qualifyServerEntityID("game", "game-dune")} {
		a.prefs.Composer.NoteProjectUsed(id, time.Now().Add(-time.Hour))
	}
	activeID := qualifyServerEntityID("build-pc", "magic-deepface")
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	a.chatCtrl().AgentSelectProjectForPane(blk.ID, activeID)
	return a, svc
}

func sameAccessPlacement(a, b ui.AccessInfo) bool {
	const tolerance float32 = 0.5
	near := func(x, y float32) bool {
		if x > y {
			return x-y <= tolerance
		}
		return y-x <= tolerance
	}
	return a.Role == b.Role && a.Name == b.Name &&
		near(a.Bounds.X, b.Bounds.X) && near(a.Bounds.Y, b.Bounds.Y) &&
		near(a.Bounds.W, b.Bounds.W) && near(a.Bounds.H, b.Bounds.H)
}

func isBackgroundAccess(info ui.AccessInfo, background []ui.AccessInfo) bool {
	for _, previous := range background {
		if sameAccessPlacement(info, previous) {
			return true
		}
	}
	return false
}

func assertPopupContainsAllChildren(t *testing.T, a *app, tt *testpreview.Tester, winW, winH float32, trigger ui.AccessInfo, background []ui.AccessInfo) ui.Rect {
	t.Helper()
	var popup ui.AccessInfo
	found := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RolePopup {
			popup = info
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected open RolePopup, texts=%v", tt.Texts())
	}
	pb := popup.Bounds
	if pb.W <= 0 || pb.H <= 0 {
		t.Fatalf("invalid popup bounds: %+v", pb)
	}
	if pb.X < 7.5 || pb.Y < 7.5 || pb.X+pb.W > winW-7.5 || pb.Y+pb.H > winH-7.5 {
		t.Fatalf("popup %+v escaped window %.0fx%.0f", pb, winW, winH)
	}
	tb := trigger.Bounds
	overlapsX := pb.X < tb.X+tb.W && pb.X+pb.W > tb.X
	overlapsY := pb.Y < tb.Y+tb.H && pb.Y+pb.H > tb.Y
	if overlapsX && overlapsY {
		t.Fatalf("popup %+v overlaps trigger %+v", pb, tb)
	}

	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField {
			// Only inspect the popup's own search field, not background inputs behind the overlay.
			if info.Name != a.tx().SidebarProjectSearchPlaceholder() && info.Name != a.tx().ProjectPickerSearchAllDevices() {
				continue
			}
		} else if info.Role != ui.RoleListItem && info.Role != ui.RoleButton {
			continue
		}
		b := info.Bounds
		if b.W <= 0 || b.H <= 0 {
			continue
		}
		// Controls behind the popup stay in the accessibility tree. Only
		// inspect elements that appeared with the popup, not background
		// controls the overlay covers.
		if isBackgroundAccess(info, background) {
			continue
		}
		cx := b.X + b.W/2
		cy := b.Y + b.H/2
		if cx >= pb.X && cx <= pb.X+pb.W && cy >= pb.Y && cy <= pb.Y+pb.H {
			if b.Y < pb.Y-1 || b.Y+b.H > pb.Y+pb.H+1 || b.X < pb.X-1 || b.X+b.W > pb.X+pb.W+1 {
				t.Fatalf("child %q (%v) %+v overflows popup %+v", info.Name, info.Role, b, pb)
			}
		}
	}
	return pb
}

func TestComposerProjectPickerMultiHostLayoutAndNoOverflow(t *testing.T) {
	a, _ := setupMultiHostProjectPickerTestApp(t, "zh-Hans")
	tt := testpreview.NewTester(t, a.inWindow(), 1360, 840)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.SetDark(false)
	tt.Frame()

	tx := a.tx()
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, "build-pc › DeepFace")
	if !ok {
		t.Fatalf("missing composer project trigger, texts=%v", tt.Texts())
	}
	background := tt.AccessAll()
	tt.ClickAt(ui.Point{X: trigger.Bounds.X + trigger.Bounds.W/2, Y: trigger.Bounds.Y + trigger.Bounds.H/2})
	tt.Frame()

	pb := assertPopupContainsAllChildren(t, a, tt, 1360, 840, trigger, background)
	// Footer stays pinned inside the card without stacking N remote open-folder rows.
	footerBounds, ok := findInPopup(tt, ui.RoleButton, tx.ChatOpenFolder())
	if !ok {
		t.Fatalf("missing pinned %q footer inside popup %+v, texts=%v", tx.ChatOpenFolder(), pb, tt.Texts())
	}
	if footerBounds.Y+footerBounds.H > pb.Y+pb.H+0.5 {
		t.Fatalf("footer %+v overflowed popup %+v", footerBounds, pb)
	}
	for _, hostName := range []string{"build-pc", "dev-remote", "game"} {
		if b, ok := findInPopup(tt, ui.RoleButton, tx.RemoteOpenFolderOnHost(hostName)); ok && b.W > 32 {
			t.Fatalf("Recent should not stack full-width %q row at bottom of popup (bounds=%+v)", tx.RemoteOpenFolderOnHost(hostName), b)
		}
	}
	if _, ok := findInPopup(tt, ui.RoleButton, tx.ProjectPickerRecent()); !ok {
		t.Fatalf("expected left rail %q button in multi-host mode", tx.ProjectPickerRecent())
	}
	// It opens on the projects in use: the current one, then the last used.
	currentRow, ok := findInPopup(tt, ui.RoleListItem, "DeepFace")
	if !ok {
		t.Fatalf("Recent should list the current project, texts=%v", tt.Texts())
	}
	for _, name := range []string{"dune", "keelkit"} {
		row, ok := findInPopup(tt, ui.RoleListItem, name)
		if !ok || row.Y <= currentRow.Y {
			t.Fatalf("Recent should list %s under the current project, ok=%v bounds=%+v", name, ok, row)
		}
	}
	if _, ok := findInPopup(tt, ui.RoleListItem, "ComfyUI-aki"); ok {
		t.Fatal("Recent should leave out a project that was never used")
	}
	saveProjectPickerTestPNG(t, tt, "project-picker-multihost-zh-light.png")

	// Dark theme check + snapshot.
	tt.SetDark(true)
	tt.Frame()
	assertPopupContainsAllChildren(t, a, tt, 1360, 840, trigger, background)
	saveProjectPickerTestPNG(t, tt, "project-picker-multihost-zh-dark.png")
	tt.SetDark(false)
	tt.Frame()

	// Scoped host rail switches projects cleanly and updates the single pinned footer.
	magicRail, ok := findInPopup(tt, ui.RoleButton, "build-pc")
	if !ok {
		t.Fatalf("missing build-pc host rail button inside popup")
	}
	tt.ClickAt(ui.Point{X: magicRail.X + magicRail.W/2, Y: magicRail.Y + magicRail.H/2})
	tt.Frame()
	pbScoped := assertPopupContainsAllChildren(t, a, tt, 1360, 840, trigger, background)
	if pbScoped != pb {
		t.Fatalf("picking a device moved the picker from %+v to %+v", pb, pbScoped)
	}
	if !tt.HasText(tx.RemoteOpenFolderOnHost("build-pc")) {
		t.Fatalf("expected scoped footer %q, texts=%v", tx.RemoteOpenFolderOnHost("build-pc"), tt.Texts())
	}
	if _, ok := findInPopup(tt, ui.RoleListItem, "ComfyUI-aki"); !ok {
		t.Fatalf("expected ComfyUI-aki option in build-pc scope, texts=%v", tt.Texts())
	}
	if _, ok := findInPopup(tt, ui.RoleListItem, "dune"); ok {
		t.Fatalf("unexpected game project dune inside build-pc scope")
	}
	if fBounds, ok := findInPopup(tt, ui.RoleButton, tx.RemoteOpenFolderOnHost("build-pc")); !ok || fBounds.Y+fBounds.H > pbScoped.Y+pbScoped.H+0.5 {
		t.Fatalf("scoped footer %+v invalid inside %+v", fBounds, pbScoped)
	}
	saveProjectPickerTestPNG(t, tt, "project-picker-multihost-scoped-zh-light.png")

	// Clicking an option selects the project and closes the popup.
	comfyRow, _ := findInPopup(tt, ui.RoleListItem, "ComfyUI-aki")
	tt.ClickAt(ui.Point{X: comfyRow.X + comfyRow.W/2, Y: comfyRow.Y + comfyRow.H/2})
	tt.Frame()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopup, tx.PaletteSectionProjects()); ok {
		t.Fatal("expected popup to close after selecting project")
	}
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != qualifyServerEntityID("build-pc", "magic-comfy") {
		t.Fatalf("expected pane project switched to ComfyUI-aki, got ok=%v proj=%+v", ok, proj)
	}

	// Reopen on tight window, verify wheel scroll + search + keyboard Enter + MotionOff.
	a.prefs.Interface.Language = "en"
	a.setLanguage("en")
	tt.Resize(980, 560)
	tt.Frame()
	trigger, ok = tt.AccessByRole(ui.RolePopUpButton, "build-pc › ComfyUI-aki")
	if !ok {
		t.Fatalf("missing updated project trigger, texts=%v", tt.Texts())
	}
	background = tt.AccessAll()
	tt.ClickAt(ui.Point{X: trigger.Bounds.X + trigger.Bounds.W/2, Y: trigger.Bounds.Y + trigger.Bounds.H/2})
	tt.Frame()
	pbTight := assertPopupContainsAllChildren(t, a, tt, 980, 560, trigger, background)
	// Wheel scroll inside a device's list must stay scrolled (no ScrollIntoView fight).
	gameRail, ok := findInPopup(tt, ui.RoleButton, "game")
	if !ok {
		t.Fatal("missing game host rail button")
	}
	tt.ClickAt(ui.Point{X: gameRail.X + gameRail.W/2, Y: gameRail.Y + gameRail.H/2})
	tt.Frame()
	if r, ok := findInPopup(tt, ui.RoleListItem, "dune"); ok && r.H > 20 {
		t.Fatalf("expected dune to start offscreen in tight window, got bounds=%+v", r)
	}
	tt.Scroll(ui.Point{X: pbTight.X + pbTight.W - 40, Y: pbTight.Y + pbTight.H/2}, 0, 800)
	tt.Frame()
	tt.Frame()
	assertPopupContainsAllChildren(t, a, tt, 980, 560, trigger, background)
	if r, ok := findInPopup(tt, ui.RoleListItem, "dune"); !ok || r.H < 20 {
		t.Fatalf("expected dune visible after wheel scrolling project list, ok=%v bounds=%+v", ok, r)
	}

	// Search filters across all hosts and Enter picks the first match.
	tt.Type("dune")
	tt.Frame()
	if _, ok := findInPopup(tt, ui.RoleListItem, "dune"); !ok {
		t.Fatalf("expected dune after search, texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != qualifyServerEntityID("game", "game-dune") {
		t.Fatalf("expected Enter to pick dune, got ok=%v proj=%+v", ok, proj)
	}

	// Escape closes the desktop popup cleanly and reopening starts with an empty query.
	trigger, _ = tt.AccessByRole(ui.RolePopUpButton, "game › dune")
	tt.ClickAt(ui.Point{X: trigger.Bounds.X + trigger.Bounds.W/2, Y: trigger.Bounds.Y + trigger.Bounds.H/2})
	tt.Frame()
	tt.Type("keel")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopup, a.tx().PaletteSectionProjects()); ok {
		t.Fatal("Escape should close desktop project picker popup")
	}
	tt.ClickAt(ui.Point{X: trigger.Bounds.X + trigger.Bounds.W/2, Y: trigger.Bounds.Y + trigger.Bounds.H/2})
	tt.Frame()
	if _, ok := findInPopup(tt, ui.RoleListItem, "ComfyUI-aki"); !ok {
		t.Fatal("reopening project picker should reset query and show the recent projects")
	}
	// Nothing but the current project stands out, so Return alone picks nothing.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != qualifyServerEntityID("game", "game-dune") {
		t.Fatalf("Return with no row chosen should keep the project, got ok=%v proj=%+v", ok, proj)
	}
	for _, mark := range []string{"↵", "✓"} {
		if tt.HasText(mark) {
			t.Fatalf("the picker should show no %s", mark)
		}
	}
	// The arrow keys still reach the one used before it, right below.
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != qualifyServerEntityID("build-pc", "magic-comfy") {
		t.Fatalf("arrow keys and Return should pick the row below, got ok=%v proj=%+v", ok, proj)
	}
}

// Every row pins and unpins its project at its end, and from its menu,
// with the picker staying open and the chat's project unchanged.
func TestComposerProjectPickerPinsAndUnpins(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	current, _, err := svc.AddProject("Alpha", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, snap, err := svc.AddProject("Beta", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(svc)
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.Frame()
	tx := a.tx()
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	a.chatCtrl().AgentSelectProjectForPane(blk.ID, current.ID)
	tt.Frame()

	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, current.Name)
	if !ok {
		t.Fatalf("missing project trigger, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: trigger.Bounds.X + trigger.Bounds.W/2, Y: trigger.Bounds.Y + trigger.Bounds.H/2})
	tt.Frame()

	hover := func(name string) ui.Rect {
		t.Helper()
		row, ok := findInPopup(tt, ui.RoleListItem, name)
		if !ok {
			t.Fatalf("missing row %s, texts=%v", name, tt.Texts())
		}
		tt.MoveTo(ui.Point{X: row.X + row.W/3, Y: row.Y + row.H/2})
		tt.Frame()
		return row
	}
	expect := func(when, projectID string, pinned bool) {
		t.Helper()
		tt.Frame()
		if proj, ok := a.chatCtrl().AgentFindProject(projectID); !ok || (proj.PinnedAt != nil) != pinned {
			t.Fatalf("%s: pinned = %v, want %v", when, proj.PinnedAt != nil, pinned)
		}
		if _, ok := findInPopup(tt, ui.RoleListItem, other.Name); !ok {
			t.Fatalf("%s: the picker should stay open with the project listed", when)
		}
		if proj, _ := a.chatCtrl().AgentPaneProject(blk); proj.ID != current.ID {
			t.Fatalf("%s: the chat moved to %s", when, proj.Name)
		}
	}
	press := func(row ui.Rect, label string) {
		t.Helper()
		btn, ok := findInPopup(tt, ui.RoleButton, label)
		if !ok || btn.Y < row.Y || btn.Y+btn.H > row.Y+row.H || btn.X+btn.W > row.X+row.W {
			t.Fatalf("%q should be inside the row %+v, ok=%v bounds=%+v", label, row, ok, btn)
		}
		tt.ClickAt(ui.Point{X: btn.X + btn.W/2, Y: btn.Y + btn.H/2})
	}

	for _, proj := range []agentproto.Project{other, current} {
		press(hover(proj.Name), tx.AgentPinProject())
		expect("pin button on "+proj.Name, proj.ID, true)
		press(hover(proj.Name), tx.AgentUnpinProject())
		expect("unpin button on "+proj.Name, proj.ID, false)
	}

	for _, step := range []struct {
		label  string
		pinned bool
	}{{tx.AgentPinProject(), true}, {tx.AgentUnpinProject(), false}} {
		row := hover(other.Name)
		tt.RightClickAt(ui.Point{X: row.X + row.W/3, Y: row.Y + row.H/2})
		tt.Frame()
		if err := tt.ChooseMenuItem(step.label); err != nil {
			t.Fatalf("menu item %q: %v", step.label, err)
		}
		expect("menu "+step.label, other.ID, step.pinned)
	}
}

func TestComposerProjectPickerSingleHostAndPhoneSheet(t *testing.T) {
	// 1. Single-host desktop: compact single-column popover, no machine rail.
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	p1, _, err := svc.AddProject("Alpha", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p2, snap, err := svc.AddProject("Beta", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(svc)
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Frame()
	tx := a.tx()
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, p1.Name)
	if !ok {
		t.Fatalf("missing single-host trigger %q, texts=%v", p1.Name, tt.Texts())
	}
	background := tt.AccessAll()
	tt.ClickAt(ui.Point{X: trigger.Bounds.X + trigger.Bounds.W/2, Y: trigger.Bounds.Y + trigger.Bounds.H/2})
	tt.Frame()
	assertPopupContainsAllChildren(t, a, tt, 1100, 760, trigger, background)
	if tt.HasText(tx.SidebarDevices()) {
		t.Fatal("single-host desktop picker should not show multi-host machine rail")
	}
	if _, ok := findInPopup(tt, ui.RoleButton, tx.ChatOpenFolder()); !ok {
		t.Fatalf("missing %q footer in single-host picker", tx.ChatOpenFolder())
	}
	saveProjectPickerTestPNG(t, tt, "project-picker-singlehost-en-light.png")

	betaRow, ok := findInPopup(tt, ui.RoleListItem, p2.Name)
	if !ok {
		t.Fatalf("missing %q option in single-host picker", p2.Name)
	}
	tt.ClickAt(ui.Point{X: betaRow.X + betaRow.W/2, Y: betaRow.Y + betaRow.H/2})
	tt.Frame()
	tt.Frame()
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != p2.ID {
		t.Fatalf("expected project switched to %s, got %+v", p2.ID, proj)
	}

	// 2. Mobile phone thread: bound threads omit the folder/branch pills from the
	// composer metadata strip; phone project and host selection happens in the
	// New Task sheet for new sessions instead of the bound-thread composer.
	ma, _, mp1, _, mblk, _ := newMobileAdaptiveTestApp(t, false)
	ma.prefs.Interface.Language = "zh-Hans"
	ma.setLanguage("zh-Hans")
	ma.motion = int(kit.MotionOff)
	mtx := ma.tx()

	mtt := ui.NewTesterWith(ma.view, 393, 852, ui.TesterOptions{
		Now:         time.Now(),
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
		Dark:        false,
	})
	t.Cleanup(mtt.Close)
	mtt.SetInsets(59, 0, 34, 0)
	mtt.Frame()

	// Focus composer first to reveal the bottom strip on phone.
	if err := mtt.Click(mtx.AgentComposerPlaceholder()); err != nil {
		t.Fatalf("focus phone composer: %v", err)
	}
	mtt.Frame()
	if _, ok := mtt.AccessByRole(ui.RolePopUpButton, ma.gwMgr().ServerLabel(localServerID)+" · "+mp1.Name); ok {
		t.Fatalf("bound phone thread must not show a project trigger in the composer strip, texts=%v", mtt.Texts())
	}
	mpv := ma.chatCtrl().State.EnsurePaneView(mblk.ID)
	if mpv.ComposerH <= 56 {
		t.Fatalf("expected phone composer to stay expanded, got composerH=%.1f", mpv.ComposerH)
	}
}
