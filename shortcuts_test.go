package main

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
)

func TestShortcutInventoryAndResolution(t *testing.T) {
	if len(shortcutActions) != 127 {
		t.Fatalf("expected 127 observed actions, got %d", len(shortcutActions))
	}
	p := defaultShortcutPreferences()
	p.FileBindings = []shortcutBinding{{Action: "client.settings", Key: "cmd+k"}}
	p.set("client.sidebar.toggle", "Command+Shift+K")
	p.set("client.settings", "shift+cmd+k")
	if p.winner("cmd+shift+k") != "client.settings" {
		t.Fatal("last recorded shortcut must win")
	}
	got := p.sorted("command+shift+k")
	if len(got) != 2 || got[0].ID != "client.settings" {
		t.Fatalf("key search precedence: %#v", got)
	}
	p.set("client.settings", "")
	if p.key("client.settings") != "" || p.winner("cmd+shift+k") != "client.sidebar.toggle" {
		t.Fatal("explicit removal fell back to default or blocked another action")
	}
	if len(p.sorted("create workspace window")) == 0 {
		t.Fatal("description search omitted the action keywords")
	}
	wantSupportedPane := map[string]bool{
		"pane.split.left":            true,
		"pane.split.right":           true,
		"pane.split.up":              true,
		"pane.split.down":            true,
		"pane.split.auto":            true,
		"pane.focus.left":            true,
		"pane.focus.right":           true,
		"pane.focus.up":              true,
		"pane.focus.down":            true,
		"pane.float":                 true,
		"pane.new_floating":          true,
		"pane.minimize_floating":     true,
		"pane.minimize_all_floating": true,
		"pane.zoom":                  true,
		"pane.toggle_terminal":       true,
		"pane.toggle_changes":        true,
		"pane.close":                 true,
		"pane.close_others":          true,
		"pane.balance":               true,
		"pane.golden_ratio":          true,
		"pane.copy_id":               true,
		"pane.paste":                 true,
		"pane.copy":                  true,
		"pane.select_all":            true,
	}
	for _, a := range shortcutActions {
		if strings.HasPrefix(a.ID, "pane.") && shortcutSupported(a.ID) != wantSupportedPane[a.ID] {
			t.Fatalf("unexpected support state for %s: got %v want %v", a.ID, shortcutSupported(a.ID), wantSupportedPane[a.ID])
		}
	}
	for _, id := range []string{"client.tab.new", "client.tab.close", "client.tab.close_others", "client.tab.next", "client.tab.previous", "client.find.open", "client.find.next", "client.find.previous", "client.font.increase", "client.font.decrease", "client.font.reset"} {
		if !shortcutSupported(id) {
			t.Fatalf("expected %s to be supported", id)
		}
	}
	if got := p.executableWinner("shift+cmd+g"); got != "client.find.previous" {
		t.Fatalf("executableWinner(shift+cmd+g) = %q, want client.find.previous", got)
	}
	if got := p.executableWinner("cmd+]"); got != "client.navigation.forward" {
		t.Fatalf("executableWinner(cmd+]) = %q, want client.navigation.forward", got)
	}
	if got := p.executableWinner("cmd+["); got != "client.navigation.back" {
		t.Fatalf("executableWinner(cmd+[) = %q, want client.navigation.back", got)
	}
	wantCreation := runtime.GOOS == "darwin"
	if shortcutSupported("client.creation.open") != wantCreation || shortcutSupported("client.creation.workshop") != wantCreation {
		t.Fatalf("unexpected creation shortcut support on %s", runtime.GOOS)
	}
}
func TestShortcutSerializationAndLua(t *testing.T) {
	p := defaultShortcutPreferences()
	p.set("client.settings", "cmd+k")
	p.set("client.window.new", "")
	p.set("client.sidebar.toggle", "cmd+k")
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var restored shortcutPreferences
	if err = json.Unmarshal(b, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.winner("cmd+k") != "client.sidebar.toggle" || restored.key("client.window.new") != "" {
		t.Fatal("roundtrip lost precedence or removal")
	}
}
func TestShortcutKeys(t *testing.T) {
	for _, key := range []string{"Command+Shift+K", "ctrl+alt+left", "cmd+,", "cmd+shift+=", "f12"} {
		if _, _, ok := parseShortcut(key); !ok {
			t.Fatalf("unsupported recording key %s", key)
		}
	}
	if normalizeShortcut("Command+Shift+K") != "cmd+shift+k" {
		t.Fatal("modifier canonicalization")
	}
	if normalizeShortcut("opt+meta+k") != "alt+cmd+k" {
		t.Fatal("modifier aliases")
	}
}
func TestShortcutRecordingCancelRemoveAndDispatch(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	gw := newFakeGateway("host:shortcuts")
	a := newApp()
	a.setTestGateway(gw)
	a.persistSettings = true
	view := func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.registerShortcuts(c)
		ui.Column(c).Fill().Padding(20).Children(func() { a.shortcutSettings(c, p, p.Pane) })
	}
	tt := testpreview.NewTester(t, view, 900, 580)
	if err := tt.Click("Filter Shortcuts"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Toggle Sidebar")
	tt.Frame()
	if err := tt.Click("Change the shortcut for Toggle Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.subsystems.shortcuts.recording != "client.sidebar.toggle" {
		t.Fatal("recorder did not start")
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyK)
	tt.Frame()
	if a.prefs.Shortcuts.key("client.sidebar.toggle") != "cmd+shift+k" || a.subsystems.shortcuts.recording != "" {
		t.Fatal("recording did not persist key")
	}
	if gw.bootstrap.MeshProfile == nil || gw.bootstrap.MeshProfile.Shortcuts.Recorded["client.sidebar.toggle"] != "cmd+shift+k" {
		t.Fatalf("recording did not persist to MeshProfile: %+v", gw.bootstrap.MeshProfile)
	}
	if _, err := os.Stat(preferencesPath()); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyK)
	tt.Frame()
	if !a.collapsed {
		t.Fatal("recorded binding did not execute actual sidebar action")
	}
	if err := tt.Click("Change the shortcut for Toggle Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.subsystems.shortcuts.recording != "" || a.prefs.Shortcuts.key("client.sidebar.toggle") != "cmd+shift+k" {
		t.Fatal("cancel changed binding")
	}
	if err := tt.Click("Change the shortcut for Toggle Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Remove shortcut from Toggle Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.prefs.Shortcuts.key("client.sidebar.toggle") != "" {
		t.Fatal("remove did not disable binding")
	}
	// Rebuild through disappearing rows to exercise persistent widget identity.
	a.subsystems.shortcuts.query = ""
	tt.Frame()
	a.subsystems.shortcuts.query = "Toggle Sidebar"
	tt.Frame()
}

func TestShortcutRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.settings.navigate(settingsCategoryIndex("general"))
	a.settings.navigateSubpage("shortcuts")
	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	for _, name := range []string{"shortcuts", "shortcuts-recording"} {
		if name == "shortcuts-recording" {
			a.subsystems.shortcuts.query = "Toggle Sidebar"
			a.setShortcutRecording("client.sidebar.toggle")
		}
		tt.Frame()
		file, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		err = png.Encode(file, tt.Image())
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestShortcutConfigurationMenu(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.persistSettings = true
	a.prefs.Shortcuts.set("client.settings", "cmd+k")
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.shortcutConfigurationMenu(c) }, 500, 300)
	if err := tt.Click("Configuration"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Copy Recorded Shortcuts as Lua"); err == nil {
		t.Fatal("removed Lua export item should not appear in shortcut configuration menu")
	}
	if err := tt.ChooseMenuItem("Reset Recorded Shortcuts"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.prefs.Shortcuts.Recorded) != 0 || a.prefs.Shortcuts.key("client.settings") != "cmd+," {
		t.Fatal("reset did not restore defaults")
	}
	p, err := readPreferences(preferencesPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shortcuts.Recorded) != 0 {
		t.Fatal("reset was not persisted")
	}
}

func TestShortcutNativeMenuTracksRecordingAndConflicts(t *testing.T) {
	a := newApp()
	item := a.settingsMenuItem()
	if item.Accelerator != "CmdOrCtrl+," {
		t.Fatalf("missing default menu accelerator: %s", item.Accelerator)
	}
	a.setShortcutRecording("client.sidebar.toggle")
	if item.Accelerator != "" {
		t.Fatal("native settings menu intercepts recording")
	}
	a.prefs.Shortcuts.set("client.settings", "cmd+shift+k")
	a.setShortcutRecording("")
	if item.Accelerator != "CmdOrCtrl+Shift+K" {
		t.Fatalf("menu did not restore edited shortcut: %s", item.Accelerator)
	}
	a.prefs.Shortcuts.set("client.sidebar.toggle", "cmd+shift+k")
	a.syncShortcutMenu()
	if item.Accelerator != "" {
		t.Fatal("native menu ignored recorded conflict priority")
	}
	a.prefs.Shortcuts.Recorded = map[string]string{}
	a.prefs.Shortcuts.Order = nil
	a.syncShortcutMenu()
	if item.Accelerator != "CmdOrCtrl+," {
		t.Fatal("native menu did not restore default after reset")
	}
	old := a.prefs.Interface.Layout
	if !a.executeShortcut("client.tab_style.toggle") || a.prefs.Interface.Layout != (old+1)%3 {
		t.Fatal("toolbar layout did not change")
	}
}

func TestShortcutNativeMenuAllowsRecorderAndOverrides(t *testing.T) {
	a := newApp()
	closeItem := &mygo.MenuItem{Role: mygo.RoleClose}
	quitItem := &mygo.MenuItem{Role: mygo.RoleQuit}
	menu := mygo.NewMenu([]*mygo.MenuItem{a.settingsMenuItem(), closeItem, quitItem})
	a.attachShortcutMenu(menu)
	closeDefault, quitDefault := closeItem.Accelerator, quitItem.Accelerator
	a.setShortcutRecording("client.sidebar.toggle")
	if closeItem.Accelerator != "" || quitItem.Accelerator != "" {
		t.Fatal("native menu still intercepts recorded keys")
	}
	a.setShortcutRecording("")
	if closeItem.Accelerator != closeDefault || quitItem.Accelerator != quitDefault {
		t.Fatal("native accelerators were not restored")
	}
	a.prefs.Shortcuts.set("client.sidebar.toggle", "cmd+q")
	a.syncShortcutMenu()
	if quitItem.Accelerator != "" {
		t.Fatal("native Quit masked the recorded binding")
	}
	a.prefs.Shortcuts.set("client.close", "cmd+shift+x")
	a.syncShortcutMenu()
	if closeItem.Accelerator != "CmdOrCtrl+Shift+X" {
		t.Fatal("native Close did not follow the new binding")
	}
}

func TestShortcutUnavailableActionsAreDisabled(t *testing.T) {
	a := newApp()
	a.subsystems.shortcuts.query = "New Window"
	view := func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.registerShortcuts(c)
		ui.Column(c).Fill().Children(func() { a.shortcutSettings(c, p, p.Pane) })
	}
	tt := testpreview.NewTester(t, view, 900, 580)
	if _, ok := tt.Find("Change the shortcut for New Window"); ok {
		t.Fatal("unavailable New Window placeholder should be hidden from Shortcuts UI")
	}
	if tt.HasText("New Window") {
		t.Fatalf("unavailable New Window should not appear in Shortcuts UI, texts=%v", tt.Texts())
	}
	a.setShortcutRecording("client.window.new")
	if a.subsystems.shortcuts.recording != "" {
		t.Fatal("programmatic recording bypassed unsupported guard")
	}
	a.subsystems.shortcuts.query = "Toggle Sidebar"
	tt.Frame()
	if err := tt.Click("Change the shortcut for Toggle Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.subsystems.shortcuts.recording != "client.sidebar.toggle" {
		t.Fatal("available sidebar action cannot be recorded")
	}
	if err := tt.Click("Filter Shortcuts"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("settings")
	tt.Frame()
	if a.subsystems.shortcuts.recording != "" {
		t.Fatal("filtering left native accelerators suspended")
	}
}
func TestShortcutRecordingLifecycleRestoresNativeMenu(t *testing.T) {
	a := newApp()
	item := a.settingsMenuItem()
	a.settings.navigate(settingsCategoryIndex("general"))
	a.settings.navigateSubpage("shortcuts")
	a.setShortcutRecording("client.sidebar.toggle")
	a.settings.navigate(settingsCategoryIndex("appearance"))
	a.shortcutSettingsDidNavigate()
	if a.subsystems.shortcuts.recording != "" || item.Accelerator != "CmdOrCtrl+," {
		t.Fatal("leaving Shortcuts did not restore native accelerator")
	}
	a.settings.navigate(settingsCategoryIndex("general"))
	a.settings.navigateSubpage("shortcuts")
	a.setShortcutRecording("client.sidebar.toggle")
	a.cancelShortcutRecording()
	a.cancelShortcutRecording()
	if a.subsystems.shortcuts.recording != "" || item.Accelerator != "CmdOrCtrl+," {
		t.Fatal("closing Settings did not restore native accelerator")
	}
}

func TestShortcutDisabledLegacyBindingDoesNotMaskWorkingAction(t *testing.T) {
	p := defaultShortcutPreferences()
	p.set("client.settings", "cmd+k")
	p.set("client.host.switch", "cmd+k")
	if p.winner("cmd+k") != "client.host.switch" {
		t.Fatal("search reference priority changed")
	}
	if p.executableWinner("cmd+k") != "client.settings" {
		t.Fatal("disabled backend action masked an available shortcut")
	}
	a := newApp()
	a.prefs.Shortcuts = p
	if a.settingsMenuAccelerator() != "CmdOrCtrl+K" {
		t.Fatal("disabled action removed the working native menu binding")
	}
}

func TestShortcutSettingsNavigationRestoresNativeMenu(t *testing.T) {
	a := newApp()
	a.settings.navigate(settingsCategoryIndex("general"))
	a.settings.navigateSubpage("shortcuts")
	a.subsystems.shortcuts.query = "Toggle Sidebar"
	item := a.settingsMenuItem()
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	if err := tt.Click("Change the shortcut for Toggle Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if item.Accelerator != "" {
		t.Fatal("recording did not suspend the settings accelerator")
	}
	if err := tt.Click("Appearance"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.subsystems.shortcuts.recording != "" || item.Accelerator != "CmdOrCtrl+," {
		t.Fatal("actual Settings navigation left native menu shortcuts suspended")
	}
}

type shortcutTestWindow struct {
	destroyed                                  bool
	closeCount, fullScreenCount, invalidations int
}

func (w *shortcutTestWindow) IsDestroyed() bool { return w.destroyed }
func (w *shortcutTestWindow) Close()            { w.closeCount++ }
func (w *shortcutTestWindow) ToggleFullScreen() { w.fullScreenCount++ }
func (w *shortcutTestWindow) Invalidate()       { w.invalidations++ }
func TestShortcutWindowActionsAffectOnlyTargetWindow(t *testing.T) {
	mainWindow, settingsWindow := &shortcutTestWindow{}, &shortcutTestWindow{}
	if !performShortcutWindowAction("client.close", settingsWindow) || settingsWindow.closeCount != 1 || mainWindow.closeCount != 0 {
		t.Fatal("Settings close affected another window")
	}
	if !performShortcutWindowAction("client.window.close", settingsWindow) || settingsWindow.closeCount != 2 {
		t.Fatal("Close Window ignored its focused target")
	}
	if !performShortcutWindowAction("client.window.fullscreen.toggle", settingsWindow) || settingsWindow.fullScreenCount != 1 || settingsWindow.invalidations != 1 || mainWindow.fullScreenCount != 0 {
		t.Fatal("fullscreen did not redraw the target window")
	}
	if performShortcutWindowAction("client.close", nil) {
		t.Fatal("window action used an implicit main-window fallback")
	}
	settingsWindow.destroyed = true
	if performShortcutWindowAction("client.close", settingsWindow) || settingsWindow.closeCount != 2 {
		t.Fatal("window action ran against a closed window")
	}
}

func TestClosePaneBeforeWindow(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	wl := a.ensureLayout()
	first := wl.activeWindow().FocusedBlockID
	second := wl.splitBlock(first, "horizontal", blockKindAgentChat)
	if len(wl.Blocks) != 2 {
		t.Fatalf("split made %d panes, want 2", len(wl.Blocks))
	}
	// The split focused the new pane: the first ⌘W takes it and stays.
	if !a.closeFocusedPane() {
		t.Fatal("⌘W did not close the focused pane of a split")
	}
	if _, ok := wl.Blocks[second]; ok {
		t.Fatal("⌘W left the focused pane open")
	}
	if len(wl.Blocks) != 1 {
		t.Fatalf("one ⌘W closed %d panes, want 1", 2-len(wl.Blocks))
	}
	if a.closeFocusedPane() {
		t.Fatal("the last pane of the only window must wait for the window to close")
	}
	if len(wl.Blocks) != 1 || len(wl.Windows) != 1 {
		t.Fatalf("last ⌘W changed the workspace: %d panes, %d windows", len(wl.Blocks), len(wl.Windows))
	}
}

func TestClosePaneClosesWorkspaceWindowWhenAnotherRemains(t *testing.T) {
	a := newApp()
	wl := a.ensureLayout()
	firstWindow := wl.activeWindow().ID
	wl.addWindow(blockKindAgentChat)
	if !a.closeFocusedPane() {
		t.Fatal("the last pane of a second workspace window must close the window")
	}
	if len(wl.Windows) != 1 || wl.Windows[0].ID != firstWindow {
		t.Fatalf("closing the second window's last pane left %d windows", len(wl.Windows))
	}
}

func TestClosePaneMenuItemFollowsBinding(t *testing.T) {
	a := newApp()
	menu := a.applicationMenu()
	item := menu.ItemByID(closePaneMenuItemID)
	if item == nil {
		t.Fatal("File menu lacks Close Pane")
	}
	if item.Accelerator != "CmdOrCtrl+W" {
		t.Fatalf("Close Pane accelerator = %q, want CmdOrCtrl+W", item.Accelerator)
	}
	a.prefs.Shortcuts.set("client.close", "cmd+shift+x")
	a.syncShortcutMenu()
	if item.Accelerator != "CmdOrCtrl+Shift+X" {
		t.Fatalf("Close Pane did not follow the binding: %q", item.Accelerator)
	}
	a.setShortcutRecording("client.sidebar.toggle")
	if item.Accelerator != "" {
		t.Fatal("Close Pane kept its accelerator while recording another action")
	}
	a.setShortcutRecording("")
	if item.Accelerator != "CmdOrCtrl+Shift+X" {
		t.Fatal("Close Pane did not restore its accelerator")
	}
}

func TestWindowSupportsFullScreen(t *testing.T) {
	a := newApp()
	a.win = &mygo.Window{}
	a.winLifecycle.settingsWin = &mygo.Window{}
	a.subsystems.themes.editor = &mygo.Window{}
	if !a.windowSupportsFullScreen(a.win) {
		t.Fatal("main window should support fullscreen")
	}
	if a.windowSupportsFullScreen(a.winLifecycle.settingsWin) {
		t.Fatal("settings window must not support fullscreen")
	}
	if a.windowSupportsFullScreen(a.subsystems.themes.editor) {
		t.Fatal("modal theme editor must not support fullscreen")
	}
	if a.windowSupportsFullScreen(nil) {
		t.Fatal("nil window must not support fullscreen")
	}
}

func TestCloseFocusedPaneClosesRightPanelTabsOneByOne(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	wl := a.ensureLayout()
	win := wl.activeWindow()
	chatID := win.FocusedBlockID
	chatBlk := wl.Blocks[chatID]

	browserID := a.openRightPanelSurface(chatID, rpKindBrowser, "")
	filesID := a.openRightPanelSurface(chatID, rpKindFiles, "")
	deviceID := a.openRightPanelSurface(chatID, rpKindDevice, "")

	rpBlk := a.findOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel to open")
	}
	rp := a.paneMaps.rightPanels[rpBlk.ID]
	if rp == nil || len(rp.surfaces) != 3 {
		t.Fatalf("expected 3 Right Panel tabs, got %+v", rp)
	}
	if win.FocusedBlockID != rpBlk.ID {
		t.Fatalf("expected Right Panel focused, got %q", win.FocusedBlockID)
	}

	// Activate middle tab (Files) and press ⌘W: closes Files only, keeping Browser + Device.
	rp.activeSurfaceID = filesID
	if !a.closeFocusedPane() {
		t.Fatal("first ⌘W did not close active Right Panel tab")
	}
	if a.findOwnedRightPanelBlock(win, chatBlk) == nil || win.FocusedBlockID != rpBlk.ID {
		t.Fatal("first ⌘W should keep Right Panel open and focused while tabs remain")
	}
	if len(rp.surfaces) != 2 || rp.activeSurfaceID != deviceID {
		t.Fatalf("expected [Browser, Device] with Device active, got len=%d active=%q", len(rp.surfaces), rp.activeSurfaceID)
	}

	// Second ⌘W: closes Device only, keeping Browser active.
	if !a.closeFocusedPane() {
		t.Fatal("second ⌘W did not close second Right Panel tab")
	}
	if a.findOwnedRightPanelBlock(win, chatBlk) == nil || win.FocusedBlockID != rpBlk.ID {
		t.Fatal("second ⌘W should keep Right Panel open while final tab remains")
	}
	if len(rp.surfaces) != 1 || rp.activeSurfaceID != browserID {
		t.Fatalf("expected [Browser] active, got len=%d active=%q", len(rp.surfaces), rp.activeSurfaceID)
	}

	// Third ⌘W: closes the last tab (Browser) and automatically closes the Right Panel sidebar.
	if !a.closeFocusedPane() {
		t.Fatal("third ⌘W did not close last Right Panel tab")
	}
	if a.findOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatal("closing the last Right Panel tab via ⌘W should auto-close the Right Panel")
	}
	if win.FocusedBlockID != chatID {
		t.Fatalf("expected focus to return to chat pane %q, got %q", chatID, win.FocusedBlockID)
	}

	// Fourth ⌘W on the only remaining chat pane defers to window close.
	if a.closeFocusedPane() {
		t.Fatal("⌘W on the sole remaining pane must wait for window close")
	}

	// Empty Right Panel (0 tabs) closes directly on ⌘W.
	emptyRPID := a.ensureWorkspaceRightPanelOpen(chatID)
	if emptyRPID == "" || win.FocusedBlockID != emptyRPID {
		t.Fatalf("expected empty Right Panel open and focused, id=%q focused=%q", emptyRPID, win.FocusedBlockID)
	}
	if !a.closeFocusedPane() {
		t.Fatal("⌘W did not close empty Right Panel")
	}
	if a.findOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatal("empty Right Panel remained open after ⌘W")
	}
}

func TestCloseFocusedPaneNeverStrandsOrphanedRightPanel(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	wl := a.ensureLayout()
	win := wl.activeWindow()
	chatID := win.FocusedBlockID
	chatBlk := wl.Blocks[chatID]

	// 1. Sole draft chat + Right Panel (Browser, Files): focusing the draft chat and pressing ⌘W
	//    closes Right Panel tabs instead of deleting the draft chat and leaving an orphaned Right Panel.
	a.openRightPanelSurface(chatID, rpKindBrowser, "")
	a.openRightPanelSurface(chatID, rpKindFiles, "")
	rpBlk := a.findOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel open")
	}
	win.FocusedBlockID = chatID
	if !a.closeFocusedPane() {
		t.Fatal("first ⌘W on sole draft chat with Right Panel should close active Right Panel tab")
	}
	if wl.Blocks[chatID] == nil || len(a.paneMaps.rightPanels[rpBlk.ID].surfaces) != 1 {
		t.Fatalf("expected draft chat preserved and 1 Right Panel tab left, chat=%v rp=%+v", wl.Blocks[chatID], a.paneMaps.rightPanels[rpBlk.ID])
	}
	win.FocusedBlockID = chatID
	if !a.closeFocusedPane() {
		t.Fatal("second ⌘W should close final Right Panel tab and sidebar")
	}
	if wl.Blocks[chatID] == nil || a.findOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatalf("expected sole draft chat preserved and Right Panel closed, chat=%v rp=%v", wl.Blocks[chatID], a.findOwnedRightPanelBlock(win, chatBlk))
	}

	// 2. Sole live session chat + non-sidechat Right Panel (Browser): closing the focused chat
	//    parks the Right Panel with that session and replaces the chat with a fresh draft (never stranding an orphan).
	a.applyAgentIndex(agentsvc.IndexSnapshot{
		Sessions: []agentsvc.Session{{ID: "sess-1", Title: "Live thread"}},
	})
	a.bindActivePaneToSession("sess-1")
	chatBlk = a.primaryChatBlockInWindow(win)
	a.openRightPanelSurface(chatBlk.ID, rpKindBrowser, "http://localhost:8080")
	rpBlk = a.findOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel open for live session")
	}
	win.FocusedBlockID = chatBlk.ID
	if !a.closeFocusedPane() {
		t.Fatal("⌘W on live session chat should close it cleanly")
	}
	if a.findOwnedRightPanelBlock(win, nil) != nil {
		t.Fatal("closing sole live chat stranded an orphaned Right Panel")
	}
	nextChat := a.primaryChatBlockInWindow(win)
	if nextChat == nil || nextChat.SessionID != "" {
		t.Fatalf("expected fresh draft chat after closing live session, got %+v", nextChat)
	}
	// Re-selecting the session restores its parked Right Panel too.
	a.bindActivePaneToSession("sess-1")
	if restored := a.findOwnedRightPanelBlock(win, nextChat); restored == nil {
		t.Fatal("reopening session did not restore its parked Right Panel")
	}
}

func TestWindowsShortcutDefaultsAvoidCtrlConflicts(t *testing.T) {
	fs, ok := shortcutActionByID("client.window.fullscreen.toggle")
	if !ok {
		t.Fatal("missing client.window.fullscreen.toggle action")
	}
	ss, ok := shortcutActionByID("client.screensaver")
	if !ok {
		t.Fatal("missing client.screensaver action")
	}
	ins, ok := shortcutActionByID("pane.insert_path")
	if !ok {
		t.Fatal("missing pane.insert_path action")
	}

	if got := shortcutDefaultKeyForOS(fs, "darwin"); got != "ctrl+cmd+f" {
		t.Fatalf("darwin fullscreen default = %q, want ctrl+cmd+f", got)
	}
	if got := shortcutDefaultKeyForOS(ss, "darwin"); got != "ctrl+cmd+s" {
		t.Fatalf("darwin screensaver default = %q, want ctrl+cmd+s", got)
	}

	winFS := shortcutDefaultKeyForOS(fs, "windows")
	winSS := shortcutDefaultKeyForOS(ss, "windows")
	winIns := shortcutDefaultKeyForOS(ins, "windows")
	if winFS != "f11" || winSS != "ctrl+alt+s" || winIns != "ctrl+alt+i" {
		t.Fatalf("unexpected windows defaults: fs=%q ss=%q ins=%q", winFS, winSS, winIns)
	}
	if disp := shortcutDisplayForOS(winFS, "windows"); disp != "F11" {
		t.Fatalf("windows fullscreen display = %q, want F11", disp)
	}
	if disp := shortcutDisplayForOS(winSS, "windows"); disp != "Ctrl+Alt+S" {
		t.Fatalf("windows screensaver display = %q, want Ctrl+Alt+S", disp)
	}
	for _, k := range []string{winFS, winSS, winIns} {
		if _, _, ok := parseShortcut(k); !ok {
			t.Fatalf("parseShortcut(%q) failed", k)
		}
	}

	// Ensure user Recorded overrides always supersede platform defaults.
	p := defaultShortcutPreferences()
	p.set("client.window.fullscreen.toggle", "ctrl+alt+f")
	if got := p.key("client.window.fullscreen.toggle"); got != "ctrl+alt+f" {
		t.Fatalf("recorded override lost: got %q", got)
	}
}
