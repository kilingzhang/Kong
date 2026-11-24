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
	lua := restored.lua()
	if !strings.Contains(lua, `kong.unbind("cmd+n", "client.window.new")`) || !strings.Contains(lua, `kong.bind("cmd+k", "client.settings")`) {
		t.Fatalf("invalid export: %s", lua)
	}
	if strings.Index(lua, `"client.settings")`) > strings.LastIndex(lua, `"client.sidebar.toggle")`) {
		t.Fatal("Lua export changed conflict priority")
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
	a := newApp()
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
	if a.shortcuts.recording != "client.sidebar.toggle" {
		t.Fatal("recorder did not start")
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyK)
	tt.Frame()
	if a.prefs.Shortcuts.key("client.sidebar.toggle") != "cmd+shift+k" || a.shortcuts.recording != "" {
		t.Fatal("recording did not persist key")
	}
	if _, err := os.Stat(preferencesPath()); err != nil {
		t.Fatal("recording did not persist preferences:", err)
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
	if a.shortcuts.recording != "" || a.prefs.Shortcuts.key("client.sidebar.toggle") != "cmd+shift+k" {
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
	a.shortcuts.query = ""
	tt.Frame()
	a.shortcuts.query = "Toggle Sidebar"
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
	a.settings.navigate(settingsCategoryIndex("shortcuts"))
	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	for _, name := range []string{"shortcuts", "shortcuts-recording"} {
		if name == "shortcuts-recording" {
			a.shortcuts.query = "Toggle Sidebar"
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
	choose := func(label string) {
		t.Helper()
		if err := tt.Click("Configuration"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.ChooseMenuItem(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	choose("Copy Configuration File Path")
	if tt.Clipboard() != preferencesPath() {
		t.Fatal("copied path differs from actual preferences")
	}
	choose("Copy Recorded Shortcuts as Lua")
	if !strings.Contains(tt.Clipboard(), `kong.bind("cmd+k", "client.settings")`) {
		t.Fatal("export did not reach clipboard")
	}
	choose("Reset Recorded Shortcuts")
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
	a.shortcuts.query = "New Window"
	view := func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.registerShortcuts(c)
		ui.Column(c).Fill().Children(func() { a.shortcutSettings(c, p, p.Pane) })
	}
	tt := testpreview.NewTester(t, view, 900, 580)
	if err := tt.Click("Change the shortcut for New Window"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.shortcuts.recording != "" {
		t.Fatal("unavailable New Window entered recording")
	}
	a.setShortcutRecording("client.window.new")
	if a.shortcuts.recording != "" {
		t.Fatal("programmatic recording bypassed unsupported guard")
	}
	a.shortcuts.query = "Toggle Sidebar"
	tt.Frame()
	if err := tt.Click("Change the shortcut for Toggle Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.shortcuts.recording != "client.sidebar.toggle" {
		t.Fatal("available sidebar action cannot be recorded")
	}
	if err := tt.Click("Filter Shortcuts"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("settings")
	tt.Frame()
	if a.shortcuts.recording != "" {
		t.Fatal("filtering left native accelerators suspended")
	}
}
func TestShortcutRecordingLifecycleRestoresNativeMenu(t *testing.T) {
	a := newApp()
	item := a.settingsMenuItem()
	a.settings.navigate(settingsCategoryIndex("shortcuts"))
	a.setShortcutRecording("client.sidebar.toggle")
	a.settings.navigate(1)
	a.shortcutSettingsDidNavigate()
	if a.shortcuts.recording != "" || item.Accelerator != "CmdOrCtrl+," {
		t.Fatal("leaving Shortcuts did not restore native accelerator")
	}
	a.settings.navigate(settingsCategoryIndex("shortcuts"))
	a.setShortcutRecording("client.sidebar.toggle")
	a.cancelShortcutRecording()
	a.cancelShortcutRecording()
	if a.shortcuts.recording != "" || item.Accelerator != "CmdOrCtrl+," {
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
	a.settings.navigate(settingsCategoryIndex("shortcuts"))
	a.shortcuts.query = "Toggle Sidebar"
	item := a.settingsMenuItem()
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	if err := tt.Click("Change the shortcut for Toggle Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if item.Accelerator != "" {
		t.Fatal("recording did not suspend the settings accelerator")
	}
	if err := tt.Click("Appearance & Themes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.shortcuts.recording != "" || item.Accelerator != "CmdOrCtrl+," {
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
	a.settingsWin = &mygo.Window{}
	a.themes.editor = &mygo.Window{}
	if !a.windowSupportsFullScreen(a.win) {
		t.Fatal("main window should support fullscreen")
	}
	if a.windowSupportsFullScreen(a.settingsWin) {
		t.Fatal("settings window must not support fullscreen")
	}
	if a.windowSupportsFullScreen(a.themes.editor) {
		t.Fatal("modal theme editor must not support fullscreen")
	}
	if a.windowSupportsFullScreen(nil) {
		t.Fatal("nil window must not support fullscreen")
	}
}
