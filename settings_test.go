package main

import (
	"errors"
	"image/png"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
)

func (a *app) previewPalette(dark bool) kit.Palette {
	return a.themePalette(dark, kit.Colors(dark))
}

func TestSettingsNavigationSearchAndAppearance(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := testpreview.NewTester(t, a.settingsView, 893, 900)
	click(t, tt, "Appearance")
	a.settings.NavigateSubpage("appearance_advanced")
	tt.Frame()
	click(t, tt, "Classic")
	if a.material != 1 {
		t.Fatal("style not applied")
	}
	click(t, tt, "Sessions")
	click(t, tt, "Back")
	if a.settings.Nav.Selected != settingsui.CategoryIndex("appearance") {
		t.Fatal("back did not restore appearance")
	}
	click(t, tt, "Sessions")
	a.settings.NavigateSubpage("archive")
	tt.Frame()
	if !tt.HasText(a.msg().ArchiveNoThreads()) {
		t.Fatalf("archive subpage missing empty state, texts=%v", tt.Texts())
	}
	click(t, tt, "Back")
	if a.settings.Nav.Subpage != "" {
		t.Fatal("back did not restore parent")
	}
	click(t, tt, "Forward")
	if a.settings.Nav.Subpage != "archive" {
		t.Fatal("forward lost subpage")
	}
	click(t, tt, "General")
	if a.settings.Nav.Subpage != "" {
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
	if a.settings.Nav.Selected != settingsui.CategoryIndex("tools") {
		t.Fatalf("search submission navigated to %d, want tools (%d)", a.settings.Nav.Selected, settingsui.CategoryIndex("tools"))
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

	a.prefs.Interface.Scheme = 2
	a.motion = 3
	a.prefs.Interface.UIScale = 120
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Terminal.FontSize = 19
	a.prefs.Interface.FavoriteModels = []string{"gpt-favorite"}
	a.prefs.Themes.DarkID = "obsidian-dusk"
	a.prefs.Themes.Custom = []prefs.AppTheme{{ID: "keep-me", Name: "Keep"}}
	a.prefs.Notifications.Volume = .9
	a.prefs.Updates.SkippedVersion = "9.9.9"
	a.prefs.Shortcuts.Set("client.settings", "cmd+shift+j")
	a.prefs.Server.ClientLabel = "Studio Workstation"
	a.prefs.Server.RemoteControl = true
	a.preferencesChanged()
	if !prefs.DifferFromDefaults(a.prefs) {
		t.Fatal("customized settings were reported as defaults")
	}

	advanced := -1
	for i, category := range settingsui.Categories {
		if category.ID == "advanced" {
			advanced = i
			break
		}
	}
	if advanced < 0 {
		t.Fatal("missing Advanced settings category")
	}
	a.settings.Nav.Query = "reset"
	if !a.settings.Matches(settingsui.Categories[advanced], locales.In("en")) {
		t.Fatal("Advanced category did not match a reset search")
	}
	a.settings.Nav.Query = ""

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

	click(t, tt, "Reset All Settings…")
	tt.Frame()
	if !tt.HasText("Reset all settings?") {
		t.Fatal("missing reset confirmation")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.settings.ResetConfirm.Open || a.prefs.Interface.Scheme != 2 {
		t.Fatal("escape did not cancel the reset")
	}

	click(t, tt, "Reset All Settings…")
	tt.Frame()
	click(t, tt, "Reset")
	tt.Frame()
	if a.settings.ResetConfirm.Open {
		t.Fatal("confirmation stayed open after reset")
	}
	if a.prefs.Interface.Scheme != 0 || a.prefs.Interface.Motion != 0 || a.prefs.Interface.UIScale != 100 ||
		a.prefs.Terminal.FontSize != 13 || a.prefs.Notifications.Volume != .6 ||
		len(a.prefs.Interface.FavoriteModels) != 0 || len(a.prefs.Shortcuts.Recorded) != 0 {
		t.Fatalf("settings were not restored to defaults: %+v", a.prefs)
	}
	if a.material != 1 || a.density != 0 || a.motion != 0 {
		t.Fatalf("runtime appearance mirrors kept old values: material=%d density=%d motion=%d", a.material, a.density, a.motion)
	}
	if prefs.DifferFromDefaults(a.prefs) {
		t.Fatalf("settings still differ from defaults after reset: %+v", a.prefs)
	}
	if !tt.HasText("All settings are back to their defaults.") {
		t.Fatal("missing reset confirmation note")
	}

	if len(a.prefs.Themes.Custom) != 1 || a.prefs.Themes.Custom[0].ID != "keep-me" {
		t.Fatal("custom theme was lost")
	}
	if !a.prefs.Interface.OnboardingCompleted || a.prefs.Updates.SkippedVersion != "9.9.9" {
		t.Fatal("one-time state did not survive the reset")
	}
	if a.prefs.Server.ClientLabel != "Studio Workstation" || !a.prefs.Server.RemoteControl {
		t.Fatalf("local server identity did not survive reset: %+v", a.prefs.Server)
	}
	// Device defaults are written to this installation's own settings file
	// right away; the retired preferences.json stays untouched.
	persisted, ok := gateway.LoadDevicePreferences()
	if !ok {
		t.Fatal("device preferences were not persisted after reset")
	}
	if persisted.Notifications.Volume != .6 || len(persisted.Shortcuts.Recorded) != 0 ||
		persisted.Interface.UIScale != prefs.DefaultInterfacePreferences().UIScale {
		t.Fatalf("client-preferences.json kept old device settings: %+v", persisted)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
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

	a.settings.Navigate(settingsui.CategoryIndex("agents"))
	tt.Frame()
	autoUpdateTitle := scrollUntilVisible(tx.AgentsKeepUpdated())
	a.settings.NavigateSubpage("agent_profiles")
	tt.Frame()
	scrollUntilVisible(tx.SchedProfilesBuiltInHeading())
	if _, ok := tt.Find("Execution Profiles"); ok {
		t.Fatal("unexpected redundant \"Execution Profiles\" heading above built-in slots")
	}
	if _, ok := tt.Find("Map built-in role slots and custom profiles to a provider, model, reasoning effort, and failover chain. All slots inherit the parent session permission mode (Full Access by default)."); ok {
		t.Fatal("unexpected redundant Execution Profiles subtitle above built-in slots")
	}
	if _, ok := tt.Find(tx.SchedProfilesSlotInherit()); ok {
		t.Fatalf("unexpected read-only %q slot row in Execution Profiles", tx.SchedProfilesSlotInherit())
	}
	plannerTitle := scrollUntilVisible(tx.SchedProfilesSlotPlanner())
	if absDiff(plannerTitle.X, autoUpdateTitle.X) > 1.5 {
		t.Fatalf("expected profile row title X (%.1f) to align with standard settingsRow title X (%.1f)",
			plannerTitle.X, autoUpdateTitle.X)
	}

	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	tt.Frame()
	importDesc := scrollUntilVisible(tx.SessionsImportHistoryDesc())
	wsHead := scrollUntilVisible(tx.SessionsWorkspaceAdvancedHeading())
	if gap := wsHead.Y - (importDesc.Y + importDesc.H); gap < 26 {
		t.Fatalf("expected normal top spacing before Workspace & Behavior heading (>=26pt from previous card row text), got %.1f", gap)
	}

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()
	// A Mac with no other devices yet shows the Connect panel, then Network.
	nearbyHead := scrollUntilVisible(tx.DevicesNearbyHeading())
	networkDetail := scrollUntilVisible(tx.DevicesNetworkDetail())
	if networkDetail.Y <= nearbyHead.Y {
		t.Fatalf("unexpected Devices section order: nearby=%.1f network=%.1f", nearbyHead.Y, networkDetail.Y)
	}

	a.settings.Navigate(settingsui.CategoryIndex("tools"))
	a.settings.NavigateSubpage("terminal")
	tt.Frame()
	previewLabel := scrollUntilVisible(tx.TerminalPreviewTitle())
	copyOnSelect := scrollUntilVisible(tx.TerminalCopyOnSelect())
	if copyOnSelect.Y <= previewLabel.Y {
		t.Fatalf("expected Terminal Copy on Select row below Terminal Preview")
	}
}

func TestSettingsTabOrderSearchAndUnifiedAdvanced(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	tx := locales.In("en")

	wantIDs := []string{"general", "appearance", "bots", "agents", "sessions", "scheduled_tasks", "tools", "devices", "advanced"}
	if len(settingsui.Categories) != len(wantIDs) {
		t.Fatalf("expected %d settings categories, got %d", len(wantIDs), len(settingsui.Categories))
	}
	for i, id := range wantIDs {
		if settingsui.Categories[i].ID != id {
			t.Fatalf("settingsui.Categories[%d].ID = %q, want %q", i, settingsui.Categories[i].ID, id)
		}
	}
	var groups []string
	for _, category := range settingsui.Categories {
		if category.GapBefore {
			groups = append(groups, category.ID)
		}
	}
	if strings.Join(groups, " ") != "bots devices" {
		t.Fatalf("expected 3 sidebar groups breaking at bots and devices, got breaks at %v", groups)
	}

	searchCases := []struct {
		query  string
		wantID string
		lang   string
	}{
		{"notifications", "general", "en"},
		{"快捷键", "general", "zh-Hans"},
		{"typography", "appearance", "en"},
		{"字体", "appearance", "zh-Hans"},
		{"memory", "bots", "en"},
		{"记忆", "bots", "zh-Hans"},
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
		a.settings.Nav.Query = tc.query
		idx := settingsui.CategoryIndex(tc.wantID)
		if !a.settings.Matches(settingsui.Categories[idx], locales.In(tc.lang)) {
			t.Fatalf("search %q (%s) did not match category %q", tc.query, tc.lang, tc.wantID)
		}
	}
	// The scheduled tasks are a side of the app, and in Settings on a phone only.
	a.settings.Nav.Query = "scheduled"
	if scheduled := settingsui.Categories[settingsui.CategoryIndex("scheduled_tasks")]; a.settings.Matches(scheduled, tx) {
		t.Fatal("Settings of a computer still has the scheduled tasks")
	}
	a.settings.Nav.Query = ""

	tt := testpreview.NewTester(t, a.settingsView, 900, 1200)
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	tt.Frame()
	if tt.HasText(tx.NotifTailscaleAlerts()) {
		t.Fatal("expected detailed notification triggers to stay inside the notifications subpage")
	}
	click(t, tt, tx.GeneralNotifTriggersTitle())
	tt.Frame()
	if a.settings.Nav.Subpage != "notifications" || !tt.HasText(tx.NotifPosition()) || !tt.HasText(tx.NotifTailscaleAlerts()) {
		t.Fatalf("clicking Notification row did not navigate to notifications subpage with position grid, subpage=%q texts=%v", a.settings.Nav.Subpage, tt.Texts())
	}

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

	click(t, tt, tx.NotifStatusWorking())
	tt.Frame()
	if a.settings.Nav.Subpage != "working" || !tt.HasText(tx.NotifEnableStatus()) {
		t.Fatalf("clicking Working status did not open status subpage, subpage=%q", a.settings.Nav.Subpage)
	}
	click(t, tt, tx.SettingsBack())
	tt.Frame()
	if a.settings.Nav.Subpage != "notifications" {
		t.Fatalf("Back from status subpage did not return to notifications, subpage=%q", a.settings.Nav.Subpage)
	}
	click(t, tt, tx.SettingsBack())
	tt.Frame()
	if a.settings.Nav.Subpage != "" || tt.HasText(tx.NotifTailscaleAlerts()) {
		t.Fatalf("Back button did not return to General main screen, subpage=%q", a.settings.Nav.Subpage)
	}
}

func TestSettingsDisclosureHoverBoundsAndToolsAlignment(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.chatCtrl().State.KongCLILoaded = true
	a.chatCtrl().State.KongCLI.Supported = true
	a.chatCtrl().State.KongCLI.InstalledPath = "/Users/dev/.local/bin/kong"
	a.chatCtrl().State.KongCLI.OnPath = true
	tx := locales.In("zh-Hans")

	tt := testpreview.NewTester(t, a.settingsView, 1180, 620)
	a.settings.Navigate(settingsui.CategoryIndex("tools"))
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

	tt.Move(termBtn.Bounds.X+termBtn.Bounds.W/2, termBtn.Bounds.Y+termBtn.Bounds.H/2)
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "settings-tools-hover-zh.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}

			a.settings.Navigate(settingsui.CategoryIndex("agents"))
			tt.Frame()
			if moreBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentsAddTitle()); ok {
				tt.Move(moreBtn.Bounds.X+moreBtn.Bounds.W/2, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)
				tt.Frame()
			}
			if f, err := os.Create(filepath.Join(dir, "settings-agents-hover-zh.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}

			a.settings.Navigate(settingsui.CategoryIndex("general"))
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
	p := kit.Colors(dark)
	sidebar, content, card, _, _, _, _, _ := kit.AppSettingsSurfaces(dark, p)
	return content, sidebar, card
}
