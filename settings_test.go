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
	tt := testpreview.NewTester(t, a.settingsView, 893, 900)
	click(t, tt, "Appearance")
	a.settings.navigateSubpage("appearance_advanced")
	tt.Frame()
	click(t, tt, "Classic")
	if a.material != 1 {
		t.Fatal("style not applied")
	}
	click(t, tt, "Sessions")
	click(t, tt, "Back")
	if a.settings.selected != settingsCategoryIndex("appearance") {
		t.Fatal("back did not restore appearance")
	}
	click(t, tt, "Sessions")
	a.settings.navigateSubpage("archive")
	tt.Frame()
	if !tt.HasText(a.msg().ArchiveNoThreads()) {
		t.Fatalf("archive subpage missing empty state, texts=%v", tt.Texts())
	}
	click(t, tt, "Back")
	if a.settings.subpage != "" {
		t.Fatal("back did not restore parent")
	}
	click(t, tt, "Forward")
	if a.settings.subpage != "archive" {
		t.Fatal("forward lost subpage")
	}
	click(t, tt, "General")
	if a.settings.subpage != "" {
		t.Fatal("category kept unrelated child")
	}
	click(t, tt, "Search Settings")
	tt.Type("terminal")
	tt.Frame()
	if _, ok := tt.Find("Appearance"); ok {
		t.Fatal("search did not filter")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.settings.selected != settingsCategoryIndex("tools") {
		t.Fatalf("search submission navigated to %d, want tools (%d)", a.settings.selected, settingsCategoryIndex("tools"))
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
	a.prefs.Server.ClientLabel = "Studio Workstation"
	a.prefs.Server.RemoteControl = true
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
	if a.settings.resetConfirm.resetConfirmOpen || a.prefs.Interface.Scheme != 2 {
		t.Fatal("escape did not cancel the reset")
	}

	click(t, tt, "Reset All Settings…")
	tt.Frame()
	click(t, tt, "Reset")
	tt.Frame()
	if a.settings.resetConfirm.resetConfirmOpen {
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
	if a.prefs.Server.ClientLabel != "Studio Workstation" || !a.prefs.Server.RemoteControl {
		t.Fatalf("local server identity did not survive reset: %+v", a.prefs.Server)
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
	// Render key A+C drill-down subpages (Light EN)
	subpageShots := []struct {
		cat, sub, name string
	}{
		{"general", "notifications", "subpage-notifications"},
		{"general", "shortcuts", "subpage-shortcuts"},
		{"general", "updates", "subpage-updates"},
		{"general", "general_advanced", "subpage-general-advanced"},
		{"appearance", "appearance_advanced", "subpage-appearance-advanced"},
		{"agents", "agent_claude", "subpage-agent-claude"},
		{"agents", "agent_profiles", "subpage-agent-profiles"},
		{"sessions", "archive", "subpage-archive"},
		{"sessions", "import_history", "subpage-import-history"},
		{"sessions", "worktrees", "subpage-worktrees"},
		{"sessions", "sessions_advanced", "subpage-sessions-advanced"},
		{"tools", "plugin_ryugi", "subpage-plugin-ryugi"},
		{"tools", "plugin_translation", "subpage-plugin-translation"},
		{"tools", "mobile_devices", "subpage-mobile-devices"},
		{"tools", "terminal", "subpage-terminal"},
		{"devices", "shared_desktop", "subpage-shared-desktop"},
		{"devices", "network_advanced", "subpage-network-advanced"},
		{"advanced", "creative_workshop", "subpage-dev-timeline"},
		{"advanced", "system_advanced", "subpage-system-advanced"},
	}
	for _, sc := range subpageShots {
		a.settings.navigate(settingsCategoryIndexForTest(sc.cat))
		a.settings.navigateSubpage(sc.sub)
		save(sc.name)
	}

	// Built-in Dark mode across all 8 categories
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	for _, category := range settingsCategories {
		a.settings.navigate(settingsCategoryIndexForTest(category.id))
		save("dark-" + category.id)
	}
	a.settings.navigate(settingsCategoryIndexForTest("appearance"))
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
	a.server.prefsSync.draft.Serve = true
	a.server.prefsSync.draft.ControlURL = "https://controlplane.tailscale.com"
	a.server.prefsSync.draft.Hostname = "office-mac"
	for _, category := range settingsCategories {
		a.settings.navigate(settingsCategoryIndexForTest(category.id))
		save("purple-zh-" + category.id)
	}
	for _, sc := range []struct {
		cat, sub, name string
	}{
		{"general", "notifications", "purple-zh-subpage-notifications"},
		{"general", "working", "purple-zh-subpage-notif-working"},
		{"appearance", "appearance_advanced", "purple-zh-subpage-appearance-advanced"},
		{"agents", "agent_claude", "purple-zh-subpage-agent-claude"},
		{"tools", "terminal", "purple-zh-subpage-terminal"},
		{"devices", "network_advanced", "purple-zh-subpage-network-advanced"},
	} {
		a.settings.navigate(settingsCategoryIndexForTest(sc.cat))
		a.settings.navigateSubpage(sc.sub)
		save(sc.name)
	}

	// Recording shortcut state + confirmation modal + theme editor modal
	a.settings.navigate(settingsCategoryIndexForTest("general"))
	a.settings.navigateSubpage("shortcuts")
	a.subsystems.shortcuts.recording = "client.sidebar.toggle"
	save("purple-zh-shortcuts-recording")
	a.subsystems.shortcuts.recording = ""

	// Reset-all-settings confirmation modal
	a.settings.navigate(settingsCategoryIndexForTest("advanced"))
	a.settings.resetConfirm.resetConfirmOpen = true
	save("advanced-reset-confirm")
	a.settings.resetConfirm.resetConfirmOpen = false

	a.settings.navigate(settingsCategoryIndexForTest("devices"))
	a.server.confirmModal.confirmTitle = "停止 Kong Server？"
	a.server.confirmModal.confirmDetail = "所有活动会话的远程访问将中断。"
	a.server.confirmModal.confirmLabel = "停止服务器"
	a.server.confirmModal.confirmAction = nil
	a.server.confirmModal.confirmOpen = true
	save("purple-zh-confirm-modal")
	a.server.confirmModal.confirmOpen = false

	// Theme editor modal
	a.subsystems.themes.draft = cloneTheme(purple)
	a.subsystems.themes.original = cloneTheme(purple)
	a.subsystems.themes.syncColors()
	edTester := testpreview.NewTester(t, a.themeEditorView, 614, 704)
	edTester.SetDark(true)
	saveView("purple-zh-theme-editor", edTester)

	// Accessibility, narrow width, and empty search
	a.prefs.Interface.Language = "en"
	a.settings.navigate(settingsCategoryIndexForTest("appearance"))
	tt.SetPreferences(ui.Preferences{HighContrast: true, ReduceTransparency: true})
	save("contrast")
	tt.SetPreferences(ui.Preferences{})
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.SetSize(760, 520)
	save("narrow")
	a.settings.navigate(settingsCategoryIndexForTest("advanced"))
	save("advanced-narrow")
	a.settings.navigate(settingsCategoryIndexForTest("general"))
	a.settings.query = "no-such-setting"
	save("empty-search")
}

func TestSettingsErrorFloatsBelowHeaderAndDismisses(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	tt.Frame()

	before, ok := tt.Find(a.msg().LanguageLabel())
	if !ok {
		t.Fatalf("expected the default General page content, texts=%v", tt.Texts())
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
	after, ok := tt.Find(a.msg().LanguageLabel())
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

	// 1. Agents: Automatic updates on main screen aligns with built-in profile rows on agent_profiles subpage,
	// and redundant Execution Profiles heading/subtitle and read-only Inherit row are omitted.
	a.settings.navigate(settingsCategoryIndexForTest("agents"))
	tt.Frame()
	autoUpdateTitle := scrollUntilVisible(tx.CliRuntimesAutoLabel())
	a.settings.navigateSubpage("agent_profiles")
	tt.Frame()
	scrollUntilVisible(tx.SchedProfilesBuiltInHeading())
	if _, ok := tt.Find(tx.SchedProfilesHeading()); ok {
		t.Fatalf("unexpected redundant %q heading above built-in slots", tx.SchedProfilesHeading())
	}
	if _, ok := tt.Find(tx.SchedProfilesDesc()); ok {
		t.Fatalf("unexpected redundant %q subtitle above built-in slots", tx.SchedProfilesDesc())
	}
	if _, ok := tt.Find(tx.SchedProfilesSlotInherit()); ok {
		t.Fatalf("unexpected read-only %q slot row in Execution Profiles", tx.SchedProfilesSlotInherit())
	}
	plannerTitle := scrollUntilVisible(tx.SchedProfilesSlotPlanner())
	if absDiff(plannerTitle.X, autoUpdateTitle.X) > 1.5 {
		t.Fatalf("expected profile row title X (%.1f) to align with standard settingsRow title X (%.1f)",
			plannerTitle.X, autoUpdateTitle.X)
	}

	// 2. Sessions: Workspace & Behavior heading has normal section top margin below Archive card.
	a.settings.navigate(settingsCategoryIndexForTest("sessions"))
	tt.Frame()
	importDesc := scrollUntilVisible(tx.SessionsImportHistoryDesc())
	wsHead := scrollUntilVisible(tx.SessionsWorkspaceAdvancedHeading())
	if gap := wsHead.Y - (importDesc.Y + importDesc.H); gap < 26 {
		t.Fatalf("expected normal top spacing before Workspace & Behavior heading (>=26pt from previous card row text), got %.1f", gap)
	}

	// 3. Devices: This Mac sits above My Devices, and Network & Sharing sits below My Devices.
	a.settings.navigate(settingsCategoryIndexForTest("devices"))
	tt.Frame()
	thisMac := scrollUntilVisible(tx.ServerThisMacHeading())
	myDevicesHead := scrollUntilVisible(tx.MyDevicesHeading())
	moreHead := scrollUntilVisible(tx.DevicesMoreHeading())
	if myDevicesHead.Y <= thisMac.Y || moreHead.Y <= myDevicesHead.Y {
		t.Fatalf("unexpected Devices section order: thisMac=%.1f myDevices=%.1f more=%.1f", thisMac.Y, myDevicesHead.Y, moreHead.Y)
	}

	// 4. Plugins & Tools -> Terminal subpage: Terminal section has clean vertical spacing.
	a.settings.navigate(settingsCategoryIndexForTest("tools"))
	a.settings.navigateSubpage("terminal")
	tt.Frame()
	previewLabel := scrollUntilVisible(tx.TerminalPreviewTitle())
	copyOnSelect := scrollUntilVisible(tx.TerminalCopyOnSelect())
	if copyOnSelect.Y <= previewLabel.Y {
		t.Fatalf("expected Terminal Copy on Select row below Terminal Preview")
	}
}

func TestSettingsReorganizedEightTabIAAndUnifiedAdvanced(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	tx := locales.In("en")

	// 1. Exact 8 categories in 3 logical groups.
	wantIDs := []string{"general", "appearance", "agents", "sessions", "scheduled_tasks", "tools", "devices", "advanced"}
	if len(settingsCategories) != len(wantIDs) {
		t.Fatalf("expected %d settings categories, got %d", len(wantIDs), len(settingsCategories))
	}
	for i, id := range wantIDs {
		if settingsCategories[i].id != id {
			t.Fatalf("settingsCategories[%d].id = %q, want %q", i, settingsCategories[i].id, id)
		}
	}
	if !settingsCategories[2].gapBefore || !settingsCategories[6].gapBefore {
		t.Fatalf("expected 3 sidebar groups breaking at agents (2) and devices (6)")
	}

	// 2. Bilingual search finds relocated settings in their new tabs.
	searchCases := []struct {
		query  string
		wantID string
		lang   string
	}{
		{"notifications", "general", "en"},
		{"快捷键", "general", "zh-Hans"},
		{"typography", "appearance", "en"},
		{"字体", "appearance", "zh-Hans"},
		{"codex", "agents", "en"},
		{"worktree", "sessions", "en"},
		{"资源保护", "sessions", "zh-Hans"},
		{"自动归档", "sessions", "zh-Hans"},
		{"terminal", "tools", "en"},
		{"翻译", "tools", "zh-Hans"},
		{"tailscale", "devices", "en"},
		{"重置", "advanced", "zh-Hans"},
	}
	for _, tc := range searchCases {
		a.settings.query = tc.query
		idx := settingsCategoryIndexForTest(tc.wantID)
		if !a.settings.matches(settingsCategories[idx], locales.In(tc.lang)) {
			t.Fatalf("search %q (%s) did not match category %q", tc.query, tc.lang, tc.wantID)
		}
	}
	a.settings.query = ""

	// 3. General main page keeps detailed notification position, sounds & triggers in a clean drill-down subpage.
	tt := testpreview.NewTester(t, a.settingsView, 900, 1200)
	a.settings.navigate(settingsCategoryIndexForTest("general"))
	tt.Frame()
	if tt.HasText(tx.NotifTailscaleAlerts()) {
		t.Fatal("expected detailed notification triggers to stay inside the notifications subpage")
	}
	click(t, tt, tx.GeneralNotifTriggersTitle())
	tt.Frame()
	if a.settings.subpage != "notifications" || !tt.HasText(tx.NotifPosition()) || !tt.HasText(tx.NotifTailscaleAlerts()) {
		t.Fatalf("clicking Notification row did not navigate to notifications subpage with position grid, subpage=%q texts=%v", a.settings.subpage, tt.Texts())
	}

	// Notification position 6-grid updates preferences and live preview.
	click(t, tt, tx.NotifPosTopLeft())
	tt.Frame()
	if a.prefs.Notifications.Position != 0 {
		t.Fatalf("clicking top-left position did not update Position, got %d", a.prefs.Notifications.Position)
	}
	click(t, tt, tx.NotifPosBottomRight())
	tt.Frame()
	if a.prefs.Notifications.Position != 5 {
		t.Fatalf("clicking bottom-right position did not restore Position, got %d", a.prefs.Notifications.Position)
	}

	// 4. Merged Tailscale alerts toggle updates all 3 Tailscale notification flags together.
	a.prefs.Notifications.TailscaleSignIn = true
	a.prefs.Notifications.TailscaleApproval = true
	a.prefs.Notifications.TailscaleFailures = true
	tt.Frame()
	sw, ok := tt.AccessByRole(ui.RoleSwitch, tx.NotifTailscaleAlerts())
	if !ok || !sw.Checked {
		t.Fatalf("expected merged Tailscale alerts switch checked, ok=%v checked=%v", ok, sw.Checked)
	}
	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	if a.prefs.Notifications.TailscaleSignIn || a.prefs.Notifications.TailscaleApproval || a.prefs.Notifications.TailscaleFailures {
		t.Fatalf("disabling merged Tailscale alerts left flags enabled: signIn=%v approval=%v failures=%v",
			a.prefs.Notifications.TailscaleSignIn, a.prefs.Notifications.TailscaleApproval, a.prefs.Notifications.TailscaleFailures)
	}
	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	if !a.prefs.Notifications.TailscaleSignIn || !a.prefs.Notifications.TailscaleApproval || !a.prefs.Notifications.TailscaleFailures {
		t.Fatalf("re-enabling merged Tailscale alerts did not enable all 3 flags")
	}

	// Per-status drill-down renders independent controls and 3-level breadcrumb, and Back unwinds cleanly.
	click(t, tt, tx.NotifStatusWorking())
	tt.Frame()
	if a.settings.subpage != "working" || !tt.HasText(tx.NotifEnableStatus()) {
		t.Fatalf("clicking Working status did not open status subpage, subpage=%q", a.settings.subpage)
	}
	click(t, tt, tx.SettingsBack())
	tt.Frame()
	if a.settings.subpage != "notifications" {
		t.Fatalf("Back from status subpage did not return to notifications, subpage=%q", a.settings.subpage)
	}
	click(t, tt, tx.SettingsBack())
	tt.Frame()
	if a.settings.subpage != "" || tt.HasText(tx.NotifTailscaleAlerts()) {
		t.Fatalf("Back button did not return to General main screen, subpage=%q", a.settings.subpage)
	}

	// 5. Legacy category IDs map cleanly via settingsCategoryIndex.
	legacyMap := map[string]string{
		"integrations":  "agents",
		"workspace":     "sessions",
		"worktrees":     "sessions",
		"archive":       "sessions",
		"terminal":      "tools",
		"notifications": "general",
		"shortcuts":     "general",
		"logs":          "advanced",
		"labs":          "advanced",
	}
	for oldID, newID := range legacyMap {
		if got := settingsCategoryIndex(oldID); got != settingsCategoryIndexForTest(newID) {
			t.Fatalf("settingsCategoryIndex(%q) = %d, want %d (%q)", oldID, got, settingsCategoryIndexForTest(newID), newID)
		}
	}
}

func TestSettingsDisclosureHoverBoundsAndToolsAlignment(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.agent.kongCLILoaded = true
	a.agent.kongCLI.Supported = true
	a.agent.kongCLI.InstalledPath = "/Users/dev/.local/bin/kong"
	a.agent.kongCLI.OnPath = true
	tx := locales.In("zh-Hans")

	tt := testpreview.NewTester(t, a.settingsView, 1180, 620)
	a.settings.navigate(settingsCategoryIndexForTest("tools"))
	tt.Frame()

	cliTitle, ok := tt.Find(tx.KongCliTitle())
	if !ok {
		t.Fatalf("expected Kong CLI title, texts=%v", tt.Texts())
	}
	termTitle, ok := tt.Find(tx.CatTerminal())
	if !ok {
		t.Fatalf("expected Terminal row title, texts=%v", tt.Texts())
	}
	termBtn, ok := tt.AccessByRole(ui.RoleButton, tx.CatTerminal())
	if !ok {
		t.Fatalf("expected Terminal disclosure button")
	}
	removeBtn, ok := tt.AccessByRole(ui.RoleButton, tx.KongCliRemoveAction())
	if !ok {
		t.Fatalf("expected Kong CLI remove button")
	}

	absDiff := func(x, y float32) float32 {
		if x > y {
			return x - y
		}
		return y - x
	}

	// Hover pill must expand symmetrically around card content:
	// -10pt past the left text edge (aligned to cliTitle.X) and
	// +10pt past the right control edge (aligned to removeBtn right edge),
	// while inner padding (10pt) keeps the row label aligned with cliTitle.X.
	leftOutset := cliTitle.X - termBtn.Bounds.X
	rightOutset := (termBtn.Bounds.X + termBtn.Bounds.W) - (removeBtn.Bounds.X + removeBtn.Bounds.W)
	if leftOutset < 8 || leftOutset > 12 {
		t.Fatalf("expected ~10pt left hover expansion past standard row title X, got %.1f (btnX=%.1f cliTitleX=%.1f)",
			leftOutset, termBtn.Bounds.X, cliTitle.X)
	}
	if rightOutset < 8 || rightOutset > 12 {
		t.Fatalf("expected ~10pt symmetric right hover expansion past right-aligned controls, got %.1f (btnRight=%.1f removeRight=%.1f)",
			rightOutset, termBtn.Bounds.X+termBtn.Bounds.W, removeBtn.Bounds.X+removeBtn.Bounds.W)
	}
	if absDiff(leftOutset, rightOutset) > 1.5 {
		t.Fatalf("expected symmetric hover pill outsets, got left=%.1f right=%.1f", leftOutset, rightOutset)
	}
	_ = termTitle

	// Hover over the Terminal row and optionally save a snapshot for visual review.
	tt.Move(termBtn.Bounds.X+termBtn.Bounds.W/2, termBtn.Bounds.Y+termBtn.Bounds.H/2)
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "settings-tools-hover-zh.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
			// Also capture Agents with hover over "Show more CLIs"
			a.settings.navigate(settingsCategoryIndexForTest("agents"))
			tt.Frame()
			if moreBtn, ok := tt.AccessByRole(ui.RoleButton, tx.CliRuntimesMoreShowFmt(5)); ok {
				tt.Move(moreBtn.Bounds.X+moreBtn.Bounds.W/2, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)
				tt.Frame()
			}
			if f, err := os.Create(filepath.Join(dir, "settings-agents-hover-zh.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
			// Also capture General with hover over Advanced
			a.settings.navigate(settingsCategoryIndexForTest("general"))
			tt.Frame()
			if advBtn, ok := tt.AccessByRole(ui.RoleButton, tx.SettingsAdvancedOptions()); ok {
				tt.Move(advBtn.Bounds.X+advBtn.Bounds.W/2, advBtn.Bounds.Y+advBtn.Bounds.H/2)
				tt.Frame()
			}
			if f, err := os.Create(filepath.Join(dir, "settings-general-hover-zh.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
}

// settingsColors follows the measured the reference app surface ladder: the sidebar holds
// the theme background, content steps away from it, and cards step further.
func settingsColors(dark bool) (canvas, sidebar, card ui.Color) {
	p := uiColors(dark)
	sidebar, content, card, _, _, _, _, _ := appSettingsSurfaces(dark, p)
	return content, sidebar, card
}
