package main

import (
	"encoding/json"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	settingsui "kong/internal/ui/settings"
	shortcutsui "kong/internal/ui/shortcuts"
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
	if len(shortcutsui.Actions) != 127 {
		t.Fatalf("expected 127 observed actions, got %d", len(shortcutsui.Actions))
	}
	p := prefs.DefaultShortcutPreferences()
	p.FileBindings = []prefs.ShortcutBinding{{Action: "client.settings", Key: "cmd+k"}}
	p.Set("client.sidebar.toggle", "Command+Shift+K")
	p.Set("client.settings", "shift+cmd+k")
	if shortcutsui.Winner(p, "cmd+shift+k") != "client.settings" {
		t.Fatal("last recorded shortcut must win")
	}
	got := shortcutsui.SortedIn(p, "command+shift+k", "en")
	if len(got) != 2 || got[0].ID != "client.settings" {
		t.Fatalf("key search precedence: %#v", got)
	}
	p.Set("client.settings", "")
	if shortcutsui.Key(p, "client.settings") != "" || shortcutsui.Winner(p, "cmd+shift+k") != "client.sidebar.toggle" {
		t.Fatal("explicit removal fell back to default or blocked another action")
	}
	if len(shortcutsui.SortedIn(p, "create workspace window", "en")) == 0 {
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
	for _, a := range shortcutsui.Actions {
		if strings.HasPrefix(a.ID, "pane.") && shortcutsui.Supported(a.ID) != wantSupportedPane[a.ID] {
			t.Fatalf("unexpected support state for %s: got %v want %v", a.ID, shortcutsui.Supported(a.ID), wantSupportedPane[a.ID])
		}
	}
	for _, id := range []string{"client.tab.new", "client.tab.close", "client.tab.close_others", "client.tab.next", "client.tab.previous", "client.find.open", "client.find.next", "client.find.previous", "client.font.increase", "client.font.decrease", "client.font.reset"} {
		if !shortcutsui.Supported(id) {
			t.Fatalf("expected %s to be supported", id)
		}
	}
	if got := shortcutsui.ExecutableWinner(p, "shift+cmd+g"); got != "client.find.previous" {
		t.Fatalf("executableWinner(shift+cmd+g) = %q, want client.find.previous", got)
	}
	if got := shortcutsui.ExecutableWinner(p, "cmd+]"); got != "client.navigation.forward" {
		t.Fatalf("executableWinner(cmd+]) = %q, want client.navigation.forward", got)
	}
	if got := shortcutsui.ExecutableWinner(p, "cmd+["); got != "client.navigation.back" {
		t.Fatalf("executableWinner(cmd+[) = %q, want client.navigation.back", got)
	}
	wantCreation := runtime.GOOS == "darwin"
	if shortcutsui.Supported("client.creation.open") != wantCreation || shortcutsui.Supported("client.creation.workshop") != wantCreation {
		t.Fatalf("unexpected creation shortcut support on %s", runtime.GOOS)
	}
}
func TestShortcutSerializationAndLua(t *testing.T) {
	p := prefs.DefaultShortcutPreferences()
	p.Set("client.settings", "cmd+k")
	p.Set("client.window.new", "")
	p.Set("client.sidebar.toggle", "cmd+k")
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var restored prefs.ShortcutPreferences
	if err = json.Unmarshal(b, &restored); err != nil {
		t.Fatal(err)
	}
	if shortcutsui.Winner(restored, "cmd+k") != "client.sidebar.toggle" || shortcutsui.Key(restored, "client.window.new") != "" {
		t.Fatal("roundtrip lost precedence or removal")
	}
}
func TestShortcutKeys(t *testing.T) {
	for _, key := range []string{"Command+Shift+K", "ctrl+alt+left", "cmd+,", "cmd+shift+=", "f12"} {
		if _, _, ok := shortcutsui.Parse(key); !ok {
			t.Fatalf("unsupported recording key %s", key)
		}
	}
	if prefs.NormalizeShortcut("Command+Shift+K") != "cmd+shift+k" {
		t.Fatal("modifier canonicalization")
	}
	if prefs.NormalizeShortcut("opt+meta+k") != "alt+cmd+k" {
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
		a.shortcuts().Register(c)
		ui.Column(c).Fill().Padding(20).Children(func() { a.shortcuts().RenderSettings(c, p, p.Pane) })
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
	if a.shortcuts().Recording != "client.sidebar.toggle" {
		t.Fatal("recorder did not start")
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyK)
	tt.Frame()
	if shortcutsui.Key(a.prefs.Shortcuts, "client.sidebar.toggle") != "cmd+shift+k" || a.shortcuts().Recording != "" {
		t.Fatal("recording did not persist key")
	}
	if d, ok := gateway.LoadDevicePreferences(); !ok || d.Shortcuts.Recorded["client.sidebar.toggle"] != "cmd+shift+k" {
		t.Fatalf("recording did not persist to device preferences: ok=%v prefs=%+v", ok, d.Shortcuts)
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
	if a.shortcuts().Recording != "" || shortcutsui.Key(a.prefs.Shortcuts, "client.sidebar.toggle") != "cmd+shift+k" {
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
	if shortcutsui.Key(a.prefs.Shortcuts, "client.sidebar.toggle") != "" {
		t.Fatal("remove did not disable binding")
	}
	// Rebuild through disappearing rows to exercise persistent widget identity.
	a.shortcuts().Query = ""
	tt.Frame()
	a.shortcuts().Query = "Toggle Sidebar"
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
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	a.settings.NavigateSubpage("shortcuts")
	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	for _, name := range []string{"shortcuts", "shortcuts-recording"} {
		if name == "shortcuts-recording" {
			a.shortcuts().Query = "Toggle Sidebar"
			a.shortcuts().SetRecording("client.sidebar.toggle")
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
	a.prefs.Shortcuts.Set("client.settings", "cmd+k")
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.shortcuts().ConfigurationMenu(c) }, 500, 300)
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
	if len(a.prefs.Shortcuts.Recorded) != 0 || shortcutsui.Key(a.prefs.Shortcuts, "client.settings") != "cmd+," {
		t.Fatal("reset did not restore defaults")
	}
	p, ok := gateway.LoadDevicePreferences()
	if !ok {
		t.Fatal("shortcut reset was not persisted")
	}
	if len(p.Shortcuts.Recorded) != 0 {
		t.Fatal("shortcut reset was not persisted")
	}
}

func TestShortcutNativeMenuTracksRecordingAndConflicts(t *testing.T) {
	a := newApp()
	item := a.shortcuts().SettingsMenuItem()
	if item.Accelerator != "CmdOrCtrl+," {
		t.Fatalf("missing default menu accelerator: %s", item.Accelerator)
	}
	a.shortcuts().SetRecording("client.sidebar.toggle")
	if item.Accelerator != "" {
		t.Fatal("native settings menu intercepts recording")
	}
	a.prefs.Shortcuts.Set("client.settings", "cmd+shift+k")
	a.shortcuts().SetRecording("")
	if item.Accelerator != "CmdOrCtrl+Shift+K" {
		t.Fatalf("menu did not restore edited shortcut: %s", item.Accelerator)
	}
	a.prefs.Shortcuts.Set("client.sidebar.toggle", "cmd+shift+k")
	a.shortcuts().SyncMenu()
	if item.Accelerator != "" {
		t.Fatal("native menu ignored recorded conflict priority")
	}
	a.prefs.Shortcuts.Recorded = map[string]string{}
	a.prefs.Shortcuts.Order = nil
	a.shortcuts().SyncMenu()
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
	menu := mygo.NewMenu([]*mygo.MenuItem{a.shortcuts().SettingsMenuItem(), closeItem, quitItem})
	a.shortcuts().AttachMenu(menu)
	closeDefault, quitDefault := closeItem.Accelerator, quitItem.Accelerator
	a.shortcuts().SetRecording("client.sidebar.toggle")
	if closeItem.Accelerator != "" || quitItem.Accelerator != "" {
		t.Fatal("native menu still intercepts recorded keys")
	}
	a.shortcuts().SetRecording("")
	if closeItem.Accelerator != closeDefault || quitItem.Accelerator != quitDefault {
		t.Fatal("native accelerators were not restored")
	}
	a.prefs.Shortcuts.Set("client.sidebar.toggle", "cmd+q")
	a.shortcuts().SyncMenu()
	if quitItem.Accelerator != "" {
		t.Fatal("native Quit masked the recorded binding")
	}
	a.prefs.Shortcuts.Set("client.close", "cmd+shift+x")
	a.shortcuts().SyncMenu()
	if closeItem.Accelerator != "CmdOrCtrl+Shift+X" {
		t.Fatal("native Close did not follow the new binding")
	}
}

func TestShortcutUnavailableActionsAreDisabled(t *testing.T) {
	a := newApp()
	a.shortcuts().Query = "New Window"
	view := func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.shortcuts().Register(c)
		ui.Column(c).Fill().Children(func() { a.shortcuts().RenderSettings(c, p, p.Pane) })
	}
	tt := testpreview.NewTester(t, view, 900, 580)
	if _, ok := tt.Find("Change the shortcut for New Window"); ok {
		t.Fatal("unavailable New Window placeholder should be hidden from Shortcuts UI")
	}
	if tt.HasText("New Window") {
		t.Fatalf("unavailable New Window should not appear in Shortcuts UI, texts=%v", tt.Texts())
	}
	a.shortcuts().SetRecording("client.window.new")
	if a.shortcuts().Recording != "" {
		t.Fatal("programmatic recording bypassed unsupported guard")
	}
	a.shortcuts().Query = "Toggle Sidebar"
	tt.Frame()
	if err := tt.Click("Change the shortcut for Toggle Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.shortcuts().Recording != "client.sidebar.toggle" {
		t.Fatal("available sidebar action cannot be recorded")
	}
	if err := tt.Click("Filter Shortcuts"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("settings")
	tt.Frame()
	if a.shortcuts().Recording != "" {
		t.Fatal("filtering left native accelerators suspended")
	}
}
func TestShortcutRecordingLifecycleRestoresNativeMenu(t *testing.T) {
	a := newApp()
	item := a.shortcuts().SettingsMenuItem()
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	a.settings.NavigateSubpage("shortcuts")
	a.shortcuts().SetRecording("client.sidebar.toggle")
	a.settings.Navigate(settingsui.CategoryIndex("appearance"))
	a.shortcutSettingsDidNavigate()
	if a.shortcuts().Recording != "" || item.Accelerator != "CmdOrCtrl+," {
		t.Fatal("leaving Shortcuts did not restore native accelerator")
	}
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	a.settings.NavigateSubpage("shortcuts")
	a.shortcuts().SetRecording("client.sidebar.toggle")
	a.shortcuts().CancelRecording()
	a.shortcuts().CancelRecording()
	if a.shortcuts().Recording != "" || item.Accelerator != "CmdOrCtrl+," {
		t.Fatal("closing Settings did not restore native accelerator")
	}
}

func TestShortcutDisabledLegacyBindingDoesNotMaskWorkingAction(t *testing.T) {
	p := prefs.DefaultShortcutPreferences()
	p.Set("client.settings", "cmd+k")
	p.Set("client.host.switch", "cmd+k")
	if shortcutsui.Winner(p, "cmd+k") != "client.host.switch" {
		t.Fatal("search reference priority changed")
	}
	if shortcutsui.ExecutableWinner(p, "cmd+k") != "client.settings" {
		t.Fatal("disabled backend action masked an available shortcut")
	}
	a := newApp()
	a.prefs.Shortcuts = p
	if a.shortcuts().SettingsMenuAccelerator() != "CmdOrCtrl+K" {
		t.Fatal("disabled action removed the working native menu binding")
	}
}

func TestShortcutSettingsNavigationRestoresNativeMenu(t *testing.T) {
	a := newApp()
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	a.settings.NavigateSubpage("shortcuts")
	a.shortcuts().Query = "Toggle Sidebar"
	item := a.shortcuts().SettingsMenuItem()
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
	if a.shortcuts().Recording != "" || item.Accelerator != "CmdOrCtrl+," {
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
	if !shortcutsui.PerformWindowAction("client.close", settingsWindow) || settingsWindow.closeCount != 1 || mainWindow.closeCount != 0 {
		t.Fatal("Settings close affected another window")
	}
	if !shortcutsui.PerformWindowAction("client.window.close", settingsWindow) || settingsWindow.closeCount != 2 {
		t.Fatal("Close Window ignored its focused target")
	}
	if !shortcutsui.PerformWindowAction("client.window.fullscreen.toggle", settingsWindow) || settingsWindow.fullScreenCount != 1 || settingsWindow.invalidations != 1 || mainWindow.fullScreenCount != 0 {
		t.Fatal("fullscreen did not redraw the target window")
	}
	if shortcutsui.PerformWindowAction("client.close", nil) {
		t.Fatal("window action used an implicit main-window fallback")
	}
	settingsWindow.destroyed = true
	if shortcutsui.PerformWindowAction("client.close", settingsWindow) || settingsWindow.closeCount != 2 {
		t.Fatal("window action ran against a closed window")
	}
}

func TestClosePaneBeforeWindow(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	wl := a.wsCtrl().EnsureLayout()
	first := wl.ActiveWindow().FocusedBlockID
	second := wl.SplitBlock(first, "horizontal", blockKindAgentChat)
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
	wl := a.wsCtrl().EnsureLayout()
	firstWindow := wl.ActiveWindow().ID
	wl.AddWindow(blockKindAgentChat)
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
	item := menu.ItemByID(shortcutsui.ClosePaneMenuItemID)
	if item == nil {
		t.Fatal("File menu lacks Close Pane")
	}
	if item.Accelerator != "CmdOrCtrl+W" {
		t.Fatalf("Close Pane accelerator = %q, want CmdOrCtrl+W", item.Accelerator)
	}
	a.prefs.Shortcuts.Set("client.close", "cmd+shift+x")
	a.shortcuts().SyncMenu()
	if item.Accelerator != "CmdOrCtrl+Shift+X" {
		t.Fatalf("Close Pane did not follow the binding: %q", item.Accelerator)
	}
	a.shortcuts().SetRecording("client.sidebar.toggle")
	if item.Accelerator != "" {
		t.Fatal("Close Pane kept its accelerator while recording another action")
	}
	a.shortcuts().SetRecording("")
	if item.Accelerator != "CmdOrCtrl+Shift+X" {
		t.Fatal("Close Pane did not restore its accelerator")
	}
}

func TestWindowSupportsFullScreen(t *testing.T) {
	a := newApp()
	a.win = &mygo.Window{}
	a.winLifecycle.settingsWin = &mygo.Window{}
	a.settings.ThemeEditor.Editor = &mygo.Window{}
	if !a.shortcuts().WindowSupportsFullScreen(a.win) {
		t.Fatal("main window should support fullscreen")
	}
	if a.shortcuts().WindowSupportsFullScreen(a.winLifecycle.settingsWin) {
		t.Fatal("settings window must not support fullscreen")
	}
	if a.shortcuts().WindowSupportsFullScreen(a.settings.ThemeEditor.Editor) {
		t.Fatal("modal theme editor must not support fullscreen")
	}
	if a.shortcuts().WindowSupportsFullScreen(nil) {
		t.Fatal("nil window must not support fullscreen")
	}
}

func TestCloseFocusedPaneClosesRightPanelTabsOneByOne(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatID := win.FocusedBlockID
	chatBlk := wl.Blocks[chatID]

	browserID := a.wsCtrl().OpenRightPanelSurface(chatID, rpKindBrowser, "")
	filesID := a.wsCtrl().OpenRightPanelSurface(chatID, rpKindFiles, "")
	deviceID := a.wsCtrl().OpenRightPanelSurface(chatID, rpKindDevice, "")

	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel to open")
	}
	rp := a.wsCtrl().RightPanels[rpBlk.ID]
	if rp == nil || len(rp.Surfaces) != 3 {
		t.Fatalf("expected 3 Right Panel tabs, got %+v", rp)
	}
	if win.FocusedBlockID != rpBlk.ID {
		t.Fatalf("expected Right Panel focused, got %q", win.FocusedBlockID)
	}

	// Activate middle tab (Files) and press ⌘W: closes Files only, keeping Browser + Device.
	rp.ActiveSurfaceID = filesID
	if !a.closeFocusedPane() {
		t.Fatal("first ⌘W did not close active Right Panel tab")
	}
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) == nil || win.FocusedBlockID != rpBlk.ID {
		t.Fatal("first ⌘W should keep Right Panel open and focused while tabs remain")
	}
	if len(rp.Surfaces) != 2 || rp.ActiveSurfaceID != deviceID {
		t.Fatalf("expected [Browser, Device] with Device active, got len=%d active=%q", len(rp.Surfaces), rp.ActiveSurfaceID)
	}

	// Second ⌘W: closes Device only, keeping Browser active.
	if !a.closeFocusedPane() {
		t.Fatal("second ⌘W did not close second Right Panel tab")
	}
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) == nil || win.FocusedBlockID != rpBlk.ID {
		t.Fatal("second ⌘W should keep Right Panel open while final tab remains")
	}
	if len(rp.Surfaces) != 1 || rp.ActiveSurfaceID != browserID {
		t.Fatalf("expected [Browser] active, got len=%d active=%q", len(rp.Surfaces), rp.ActiveSurfaceID)
	}

	// Third ⌘W: closes the last tab (Browser) and automatically closes the Right Panel sidebar.
	if !a.closeFocusedPane() {
		t.Fatal("third ⌘W did not close last Right Panel tab")
	}
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) != nil {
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
	emptyRPID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatID)
	if emptyRPID == "" || win.FocusedBlockID != emptyRPID {
		t.Fatalf("expected empty Right Panel open and focused, id=%q focused=%q", emptyRPID, win.FocusedBlockID)
	}
	if !a.closeFocusedPane() {
		t.Fatal("⌘W did not close empty Right Panel")
	}
	if a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatal("empty Right Panel remained open after ⌘W")
	}
}

func TestCloseFocusedPaneNeverStrandsOrphanedRightPanel(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatID := win.FocusedBlockID
	chatBlk := wl.Blocks[chatID]

	// 1. Sole draft chat + Right Panel (Browser, Files): focusing the draft chat and pressing ⌘W
	//    closes Right Panel tabs instead of deleting the draft chat and leaving an orphaned Right Panel.
	a.wsCtrl().OpenRightPanelSurface(chatID, rpKindBrowser, "")
	a.wsCtrl().OpenRightPanelSurface(chatID, rpKindFiles, "")
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel open")
	}
	win.FocusedBlockID = chatID
	if !a.closeFocusedPane() {
		t.Fatal("first ⌘W on sole draft chat with Right Panel should close active Right Panel tab")
	}
	if wl.Blocks[chatID] == nil || len(a.wsCtrl().RightPanels[rpBlk.ID].Surfaces) != 1 {
		t.Fatalf("expected draft chat preserved and 1 Right Panel tab left, chat=%v rp=%+v", wl.Blocks[chatID], a.wsCtrl().RightPanels[rpBlk.ID])
	}
	win.FocusedBlockID = chatID
	if !a.closeFocusedPane() {
		t.Fatal("second ⌘W should close final Right Panel tab and sidebar")
	}
	if wl.Blocks[chatID] == nil || a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatalf("expected sole draft chat preserved and Right Panel closed, chat=%v rp=%v", wl.Blocks[chatID], a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk))
	}

	// 2. Sole live session chat + non-sidechat Right Panel (Browser): closing the focused chat
	//    parks the Right Panel with that session and replaces the chat with a fresh draft (never stranding an orphan).
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: "sess-1", Title: "Live thread"}},
	})
	a.chatCtrl().BindActivePaneToSession("sess-1")
	chatBlk = a.chatCtrl().PrimaryChatBlockInWindow(win)
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindBrowser, "http://localhost:8080")
	rpBlk = a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel open for live session")
	}
	win.FocusedBlockID = chatBlk.ID
	if !a.closeFocusedPane() {
		t.Fatal("⌘W on live session chat should close it cleanly")
	}
	if a.wsCtrl().FindOwnedRightPanelBlock(win, nil) != nil {
		t.Fatal("closing sole live chat stranded an orphaned Right Panel")
	}
	nextChat := a.chatCtrl().PrimaryChatBlockInWindow(win)
	if nextChat == nil || nextChat.SessionID != "" {
		t.Fatalf("expected fresh draft chat after closing live session, got %+v", nextChat)
	}
	// Re-selecting the session restores its parked Right Panel too.
	a.chatCtrl().BindActivePaneToSession("sess-1")
	if restored := a.wsCtrl().FindOwnedRightPanelBlock(win, nextChat); restored == nil {
		t.Fatal("reopening session did not restore its parked Right Panel")
	}
}

func TestWindowsShortcutDefaultsAvoidCtrlConflicts(t *testing.T) {
	fs, ok := shortcutsui.ActionByID("client.window.fullscreen.toggle")
	if !ok {
		t.Fatal("missing client.window.fullscreen.toggle action")
	}
	ss, ok := shortcutsui.ActionByID("client.screensaver")
	if !ok {
		t.Fatal("missing client.screensaver action")
	}
	ins, ok := shortcutsui.ActionByID("pane.insert_path")
	if !ok {
		t.Fatal("missing pane.insert_path action")
	}

	if got := shortcutsui.DefaultKeyForOS(fs, "darwin"); got != "ctrl+cmd+f" {
		t.Fatalf("darwin fullscreen default = %q, want ctrl+cmd+f", got)
	}
	if got := shortcutsui.DefaultKeyForOS(ss, "darwin"); got != "ctrl+cmd+s" {
		t.Fatalf("darwin screensaver default = %q, want ctrl+cmd+s", got)
	}
	if got := shortcutsui.DefaultKeyForOS(fs, "ios"); got != "ctrl+cmd+f" {
		t.Fatalf("ios fullscreen default = %q, want ctrl+cmd+f", got)
	}
	if got := shortcutsui.DefaultKeyForOS(ss, "ios"); got != "ctrl+cmd+s" {
		t.Fatalf("ios screensaver default = %q, want ctrl+cmd+s", got)
	}
	if got := shortcutsui.DefaultKeyForOS(ins, "ios"); got != ins.Default {
		t.Fatalf("ios insert_path default = %q, want %q", got, ins.Default)
	}
	if disp := shortcutsui.DisplayForOS("cmd+k", "ios"); disp != "⌘K" {
		t.Fatalf("ios cmd+k display = %q, want ⌘K", disp)
	}
	if disp := shortcutsui.DisplayForOS("ctrl+cmd+f", "ios"); disp != "⌃⌘F" {
		t.Fatalf("ios ctrl+cmd+f display = %q, want ⌃⌘F", disp)
	}

	winFS := shortcutsui.DefaultKeyForOS(fs, "windows")
	winSS := shortcutsui.DefaultKeyForOS(ss, "windows")
	winIns := shortcutsui.DefaultKeyForOS(ins, "windows")
	if winFS != "f11" || winSS != "ctrl+alt+s" || winIns != "ctrl+alt+i" {
		t.Fatalf("unexpected windows defaults: fs=%q ss=%q ins=%q", winFS, winSS, winIns)
	}
	if disp := shortcutsui.DisplayForOS(winFS, "windows"); disp != "F11" {
		t.Fatalf("windows fullscreen display = %q, want F11", disp)
	}
	if disp := shortcutsui.DisplayForOS(winSS, "windows"); disp != "Ctrl+Alt+S" {
		t.Fatalf("windows screensaver display = %q, want Ctrl+Alt+S", disp)
	}
	for _, k := range []string{winFS, winSS, winIns} {
		if _, _, ok := shortcutsui.Parse(k); !ok {
			t.Fatalf("shortcutsui.Parse(%q) failed", k)
		}
	}

	// Ensure user Recorded overrides always supersede platform defaults.
	p := prefs.DefaultShortcutPreferences()
	p.Set("client.window.fullscreen.toggle", "ctrl+alt+f")
	if got := shortcutsui.Key(p, "client.window.fullscreen.toggle"); got != "ctrl+alt+f" {
		t.Fatalf("recorded override lost: got %q", got)
	}
}
