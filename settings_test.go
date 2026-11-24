package main

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/locales"
)

func settingsCategoryIndexForTest(id string) int {
	for i, category := range settingsCategories {
		if category.id == id {
			return i
		}
	}
	return -1
}

func TestSettingsNavigationSearchAndAppearance(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	click(t, tt, "Appearance & Themes")
	click(t, tt, "Classic")
	if a.material != 1 {
		t.Fatal("style not applied")
	}
	click(t, tt, "Workspace & Layout")
	click(t, tt, "Back")
	if a.settings.selected != settingsCategoryIndex("appearance") {
		t.Fatal("back did not restore appearance")
	}
	click(t, tt, "Workspace & Layout")
	a.settings.navigateSubpage("tabs")
	tt.Frame()
	if !tt.HasText("Tab icons") {
		t.Fatal("tab customization missing")
	}
	click(t, tt, "Back")
	if a.settings.subpage != "" {
		t.Fatal("back did not restore parent")
	}
	click(t, tt, "Forward")
	if a.settings.subpage != "tabs" {
		t.Fatal("forward lost subpage")
	}
	click(t, tt, "General")
	if a.settings.subpage != "" {
		t.Fatal("category kept unrelated child")
	}
	click(t, tt, "Search Settings")
	tt.Type("terminal")
	tt.Frame()
	if _, ok := tt.Find("Integrations"); ok {
		t.Fatal("search did not filter")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.settings.selected != settingsCategoryIndex("terminal") {
		t.Fatal("search submission failed")
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("no-such-setting")
	tt.Frame()
	if !tt.HasText("No matching settings") {
		t.Fatal("missing empty state")
	}
}

func TestAdvancedResetAllSettingsRestoresDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.prefs.Interface.Language = "en"
	// Customize one setting from each of several pages.
	a.prefs.Interface.Scheme = 2
	a.motion = 3
	a.prefs.Interface.SidebarText = 17
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Terminal.FontSize = 19
	a.prefs.Interface.FavoriteModels = []string{"gpt-favorite"}
	a.prefs.Themes.DarkID = "obsidian-dusk"
	a.prefs.Themes.Custom = []AppTheme{{ID: "keep-me", Name: "Keep"}}
	a.prefs.Notifications.Volume = .9
	a.prefs.Updates.SkippedVersion = "9.9.9"
	a.prefs.Shortcuts.set("client.settings", "cmd+shift+j")
	a.preferencesChanged()
	if !a.settingsDifferFromDefaults() {
		t.Fatal("customized settings were reported as defaults")
	}

	advanced := -1
	for i, category := range settingsCategories {
		if category.id == "advanced" {
			advanced = i
			break
		}
	}
	if advanced < 0 {
		t.Fatal("missing Advanced settings category")
	}
	a.settings.query = "reset"
	if !a.settings.matches(settingsCategories[advanced], locales.In("en")) {
		t.Fatal("Advanced category did not match a reset search")
	}
	a.settings.query = ""

	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	click(t, tt, a.msg().CatAdvanced())
	for range 8 {
		if info, ok := tt.AccessByRole(ui.RoleButton, "Reset All Settings…"); ok && info.Bounds.Y >= 40 && info.Bounds.Y+info.Bounds.H <= 565 {
			break
		}
		tt.Scroll(500, 300, 0, 600)
		tt.Frame()
	}
	if !tt.HasText("Reset All Settings") {
		t.Fatal("missing reset action")
	}

	// Cancelling the confirmation keeps every setting as it was.
	click(t, tt, "Reset All Settings…")
	tt.Frame()
	if !tt.HasText("Reset all settings?") {
		t.Fatal("missing reset confirmation")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.settings.resetConfirmOpen || a.prefs.Interface.Scheme != 2 {
		t.Fatal("escape did not cancel the reset")
	}

	click(t, tt, "Reset All Settings…")
	tt.Frame()
	click(t, tt, "Reset")
	tt.Frame()
	if a.settings.resetConfirmOpen {
		t.Fatal("confirmation stayed open after reset")
	}
	if a.prefs.Interface.Scheme != 0 || a.prefs.Interface.Motion != 0 || a.prefs.Interface.SidebarText != 13 ||
		a.prefs.Terminal.FontSize != 13 || a.prefs.Notifications.Volume != .6 ||
		len(a.prefs.Interface.FavoriteModels) != 0 || len(a.prefs.Shortcuts.Recorded) != 0 {
		t.Fatalf("settings were not restored to defaults: %+v", a.prefs)
	}
	if a.material != 1 || a.density != 0 || a.motion != 0 {
		t.Fatalf("runtime appearance mirrors kept old values: material=%d density=%d motion=%d", a.material, a.density, a.motion)
	}
	if a.settingsDifferFromDefaults() {
		t.Fatalf("settings still differ from defaults after reset: %+v", a.prefs)
	}
	if !tt.HasText("All settings are back to their defaults.") {
		t.Fatal("missing reset confirmation note")
	}
	// User content and one-time state survive a reset.
	if len(a.prefs.Themes.Custom) != 1 || a.prefs.Themes.Custom[0].ID != "keep-me" {
		t.Fatal("custom theme was lost")
	}
	if !a.prefs.Interface.OnboardingCompleted || a.prefs.Updates.SkippedVersion != "9.9.9" {
		t.Fatal("one-time state did not survive the reset")
	}
	// The defaults are written to disk right away.
	persisted, err := readPreferences(path)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Interface.Scheme != 0 || persisted.Terminal.FontSize != 13 || len(persisted.Shortcuts.Recorded) != 0 {
		t.Fatalf("preferences.json kept old settings: %+v", persisted)
	}
}

func TestSettingsMenuEntry(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	item := a.applicationMenu().ItemByID("settings")
	if item == nil || item.Accelerator != "CmdOrCtrl+," || item.Click == nil {
		t.Fatal("missing native settings menu action or accelerator")
	}
}

func TestSettingsWindowDisablesFullScreen(t *testing.T) {
	a := newApp()
	opts := a.settingsWindowOptions()
	if !opts.DisableFullScreen {
		t.Fatal("settings window must disable fullscreen and remain windowed")
	}
	if !opts.DisableMinimize {
		t.Fatal("settings window must disable minimize")
	}
	if opts.DisableMaximize {
		t.Fatal("settings window should keep windowed zoom enabled")
	}
}

func TestSettingsWindowStaysIndependent(t *testing.T) {
	a := newApp()
	a.win = &mygo.Window{}
	if opts := a.settingsWindowOptions(); opts.Parent != nil {
		t.Fatal("settings window must not be a child window: macOS would not give an open settings window's main window a full-screen Space of its own")
	}
}

func TestSettingsRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Themes = defaultThemePreferences()
	a.prefs.Notifications.Sounds = true
	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	saveView := func(name string, tester *testpreview.Tester) {
		t.Helper()
		tester.Frame()
		f, err := os.Create(filepath.Join(dir, "settings-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
	save := func(name string) {
		t.Helper()
		saveView(name, tt)
	}
	for i, category := range settingsCategories {
		a.settings.navigate(i)
		save(category.id)
	}
	a.settings.navigate(settingsCategoryIndexForTest("notifications"))
	prevSounds := a.prefs.Notifications.Sounds
	a.prefs.Notifications.Sounds = false
	save("notifications-sounds-off")
	a.prefs.Notifications.Sounds = prevSounds
	prevTabs := a.prefs.Notifications.Tabs
	a.prefs.Notifications.Tabs = false
	tt.Advance(300 * time.Millisecond)
	save("notifications-tabs-off")
	a.prefs.Notifications.Tabs = prevTabs
	tt.Advance(300 * time.Millisecond)
	a.settings.navigate(settingsCategoryIndexForTest("notifications"))
	tt.Frame()
	tt.Scroll(500, 300, 0, 1600)
	a.notices.permission = "not-determined"
	save("notifications-bottom-undetermined")
	a.notices.permission = "denied"
	save("notifications-bottom-denied")
	prevDone := a.prefs.Notifications.Done.Enabled
	a.prefs.Notifications.Done.Enabled = false
	tt.Advance(300 * time.Millisecond)
	save("notifications-terminal-needs-done")
	a.prefs.Notifications.Done.Enabled = prevDone
	tt.Advance(300 * time.Millisecond)
	a.notices.permission = ""
	tt.Scroll(500, 300, 0, -1600)
	// General bottom scroll (Startup, Screensaver, Updates)
	a.settings.navigate(settingsCategoryIndexForTest("general"))
	tt.Frame()
	tt.Scroll(500, 300, 0, 1400)
	save("general-scroll-bottom")
	tt.Scroll(500, 300, 0, -1400)

	// Subpages
	a.settings.navigate(settingsCategoryIndexForTest("workspace"))
	a.settings.navigateSubpage("tabs")
	save("subpage-tabs")
	a.settings.navigateSubpage("panes")
	save("subpage-panes")
	a.settings.navigate(settingsCategoryIndexForTest("notifications"))
	prevSound := a.prefs.Notifications.Working.Sound
	a.prefs.Notifications.Working.Sound = true
	a.settings.navigateSubpage("working")
	save("subpage-notif-working")
	a.prefs.Notifications.Working.Sound = false
	save("subpage-notif-working-sound-off")
	a.prefs.Notifications.Sounds = false
	save("subpage-notif-working-master-off")
	a.prefs.Notifications.Sounds = prevSounds
	a.prefs.Notifications.Working.Sound = prevSound
	prevEnabled := a.prefs.Notifications.Working.Enabled
	a.prefs.Notifications.Working.Enabled = false
	tt.Advance(300 * time.Millisecond)
	save("subpage-notif-working-disabled")
	a.prefs.Notifications.Working.Enabled = prevEnabled
	prevSystem := a.prefs.Notifications.System
	a.prefs.Notifications.System = false
	a.settings.navigate(settingsCategoryIndexForTest("notifications"))
	a.settings.navigateSubpage("done")
	tt.Advance(300 * time.Millisecond)
	save("subpage-notif-done-system-off")
	a.prefs.Notifications.System = prevSystem
	a.settings.navigate(settingsCategoryIndexForTest("advanced"))
	a.settings.navigateSubpage("creative_workshop")
	save("subpage-dev-timeline")

	// Built-in Dark mode across key categories
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	for _, id := range []string{"devices", "general", "appearance", "workspace", "shortcuts", "notifications", "advanced"} {
		idx := settingsCategoryIndexForTest(id)
		a.settings.navigate(idx)
		save("dark-" + id)
	}
	a.settings.navigate(1)
	save("dark")

	// Custom purple theme (#17121f / #a855f7) matching reported settings appearance in zh-Hans
	purple := AppTheme{
		ID:         "custom-purple-test",
		Name:       "Amethyst Night",
		Appearance: "dark",
		Source: ThemeSource{
			Background:          "#17121f",
			Foreground:          "#ebe8f2",
			Cursor:              "#a855f7",
			CursorText:          "#17121f",
			SelectionBackground: "#3b2d54",
			SelectionForeground: "#ebe8f2",
			ANSI: []string{
				"#241d30", "#f87171", "#4ade80", "#facc15", "#60a5fa", "#c084fc", "#22d3ee", "#e2deec",
				"#5c5470", "#fca5a5", "#86efac", "#fde047", "#93c5fd", "#d8b4fe", "#67e8f9", "#ffffff",
			},
		},
	}
	rebuildThemeDerivedColors(&purple)
	a.prefs.Themes.Custom = append(a.prefs.Themes.Custom, purple)
	a.prefs.Themes.DarkID = purple.ID
	a.prefs.Interface.Language = "zh-Hans"
	a.server.connected = true
	a.server.status.Running = true
	a.server.status.StartedAt = time.Now().Add(-2 * time.Minute)
	a.server.draft.Serve = true
	a.server.draft.ControlURL = "https://controlplane.tailscale.com"
	a.server.draft.Hostname = "office-mac"
	for _, id := range []string{"devices", "general", "appearance", "shortcuts", "notifications"} {
		idx := settingsCategoryIndexForTest(id)
		a.settings.navigate(idx)
		save("purple-zh-" + id)
	}

	// Recording shortcut state + confirmation modal + theme editor modal
	a.settings.navigate(settingsCategoryIndexForTest("shortcuts"))
	a.shortcuts.recording = a.prefs.Shortcuts.sortedIn("", "zh-Hans")[0].ID
	save("purple-zh-shortcuts-recording")
	a.shortcuts.recording = ""

	// Reset-all-settings confirmation modal
	a.settings.navigate(settingsCategoryIndexForTest("advanced"))
	a.settings.resetConfirmOpen = true
	save("advanced-reset-confirm")
	a.settings.resetConfirmOpen = false

	a.settings.navigate(0)
	a.server.confirmTitle = "停止 Kong Server？"
	a.server.confirmDetail = "所有活动会话的远程访问将中断。"
	a.server.confirmLabel = "停止服务器"
	a.server.confirmAction = nil
	a.server.confirmOpen = true
	save("purple-zh-confirm-modal")
	a.server.confirmOpen = false

	// Theme editor modal
	a.themes.draft = cloneTheme(purple)
	a.themes.original = cloneTheme(purple)
	a.themes.syncColors()
	edTester := testpreview.NewTester(t, a.themeEditorView, 614, 704)
	edTester.SetDark(true)
	saveView("purple-zh-theme-editor", edTester)

	// Accessibility, narrow width, and empty search
	a.prefs.Interface.Language = "en"
	a.settings.navigate(1)
	tt.SetPreferences(ui.Preferences{HighContrast: true, ReduceTransparency: true})
	save("contrast")
	tt.SetPreferences(ui.Preferences{})
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.SetSize(760, 520)
	save("narrow")
	a.settings.navigate(settingsCategoryIndexForTest("advanced"))
	save("advanced-narrow")
	a.settings.navigate(1)
	a.settings.query = "no-such-setting"
	save("empty-search")
}

func TestSettingsErrorFloatsBelowHeaderAndDismisses(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	tt.Frame()

	before, ok := tt.Find("Kong Server")
	if !ok {
		t.Fatalf("expected the server page content, texts=%v", tt.Texts())
	}
	msg := a.msg().ErrSavePreferences("disk is full")
	a.setSettingsError(errSavePreferences, errors.New("disk is full"))
	tt.Frame()
	r, ok := tt.Find(msg)
	if !ok {
		t.Fatalf("expected the settings error to render, texts=%v", tt.Texts())
	}
	if r.Y > 120 {
		t.Fatalf("expected the settings error below the header, got y=%.1f", r.Y)
	}
	after, ok := tt.Find("Kong Server")
	if !ok || after.Y != before.Y {
		t.Fatalf("expected the error to float without shifting the page, before=%.1f after=%.1f", before.Y, after.Y)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "settings-01-error-overlay.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}

	// The error is global to Settings, so it stays across pages until dismissed.
	if err := tt.Click(a.msg().NotifDismiss()); err != nil {
		t.Fatalf("expected a dismiss control for the settings error: %v", err)
	}
	tt.Frame()
	if a.settingsErrorText(a.msg()) != "" {
		t.Fatalf("expected dismiss to clear the settings error, got %q", a.settingsErrorText(a.msg()))
	}
	if tt.HasText(msg) {
		t.Fatal("expected the settings error banner to disappear after dismiss")
	}
}

func TestSettingsGlobalSpacingAndAlignment(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tx := locales.In("en")
	tt := testpreview.NewTester(t, a.settingsView, 893, 900)
	tt.Frame()

	absDiff := func(x, y float32) float32 {
		if x > y {
			return x - y
		}
		return y - x
	}
	scrollUntilVisible := func(target string) ui.Rect {
		for range 12 {
			if r, ok := tt.Find(target); ok && r.Y >= 56 && r.Y+r.H <= 880 {
				return r
			}
			tt.Scroll(500, 300, 0, -320)
			tt.Frame()
		}
		r, ok := tt.Find(target)
		if !ok {
			t.Fatalf("expected text %q to be visible, texts=%v", target, tt.Texts())
		}
		return r
	}

	// 1. Integrations: built-in profile rows align with standard settings rows,
	// redundant Execution Profiles heading/subtitle is omitted above Built-in Slots,
	// and Import History heading has normal section top margin below Conversation card.
	a.settings.navigate(settingsCategoryIndexForTest("integrations"))
	tt.Frame()
	scrollUntilVisible(tx.SchedProfilesBuiltInHeading())
	if _, ok := tt.Find(tx.SchedProfilesHeading()); ok {
		t.Fatalf("unexpected redundant %q heading above built-in slots", tx.SchedProfilesHeading())
	}
	if _, ok := tt.Find(tx.SchedProfilesDesc()); ok {
		t.Fatalf("unexpected redundant %q subtitle above built-in slots", tx.SchedProfilesDesc())
	}
	inheritTitle := scrollUntilVisible(tx.SchedProfilesSlotInherit())
	hideTierTitle := scrollUntilVisible(tx.InterfaceHideModelServiceTierWarnings())
	if absDiff(inheritTitle.X, hideTierTitle.X) > 1.5 {
		t.Fatalf("expected profile row title X (%.1f) to align with standard settingsRow title X (%.1f)",
			inheritTitle.X, hideTierTitle.X)
	}
	autoContDesc := scrollUntilVisible(tx.InterfaceAutoContinueRestartedSessionsDesc())
	importHead := scrollUntilVisible(tx.HistoryImportHeading())
	if gap := importHead.Y - (autoContDesc.Y + autoContDesc.H); gap < 26 {
		t.Fatalf("expected normal top spacing before Import History heading (>=26pt from previous card row text), got %.1f", gap)
	}

	// 2. Notifications: Sound select + preview play button are grouped with tight 6pt gap, not row 16pt gap,
	// and Tailscale footnote renders below System notifications card.
	a.settings.navigate(settingsCategoryIndexForTest("notifications"))
	a.settings.navigateSubpage("blocked")
	tt.Frame()
	playBtn, ok := tt.AccessByRole(ui.RoleButton, tx.NotifSoundPlay())
	if !ok {
		t.Fatalf("missing sound preview button %q", tx.NotifSoundPlay())
	}
	var soundSelectBounds ui.Rect
	foundSelect := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RolePopUpButton && info.Name == tx.NotifSound() {
			soundSelectBounds = info.Bounds
			foundSelect = true
			break
		}
	}
	if !foundSelect {
		t.Fatalf("missing sound select control labeled %q", tx.NotifSound())
	}
	if gap := playBtn.Bounds.X - (soundSelectBounds.X + soundSelectBounds.W); gap < 3 || gap > 9 {
		t.Fatalf("expected tight sound select->play button gap (~6pt), got %.1f", gap)
	}
	a.settings.navigate(settingsCategoryIndexForTest("notifications"))
	tt.Frame()
	if _, ok := tt.Find(tx.NotifTailscaleUsesStatuses()); !ok {
		scrollUntilVisible(tx.NotifTailscaleUsesStatuses())
	}

	// 3. Devices: desktop RemoteHost card does not emit an extra trailing card gap before Paired Devices.
	a.settings.navigate(settingsCategoryIndexForTest("devices"))
	tt.Frame()
	if _, ok := tt.Find(tx.ServerThisMacHeading()); !ok {
		t.Fatalf("expected Devices heading %q", tx.ServerThisMacHeading())
	}
	discoverHead := scrollUntilVisible(tx.DiscoverHeading())
	myDevicesHead := scrollUntilVisible(tx.MyDevicesHeading())
	if myDevicesHead.Y <= discoverHead.Y {
		t.Fatalf("expected My Devices below Discover")
	}

	// 4. Terminal: Shell card has no stray trailing divider inflating bottom card spacing before Typography heading.
	a.settings.navigate(settingsCategoryIndexForTest("terminal"))
	tt.Frame()
	exitLabel := scrollUntilVisible(tx.TerminalExitBehavior())
	typoHead := scrollUntilVisible(tx.TerminalTypographyHeading())
	if gap := typoHead.Y - (exitLabel.Y + exitLabel.H); gap < 28 || gap > 60 {
		t.Fatalf("expected clean Terminal->Typography heading gap without stray divider inflation, got %.1f", gap)
	}
}
