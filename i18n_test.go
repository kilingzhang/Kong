package main

import (
	"errors"
	"kong/internal/client/prefs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestLanguageDefaultsNormalizationAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)

	gw := newFakeGateway("host:i18n-lang")
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setTestGateway(gw)
	if a.prefs.Interface.Language != "" {
		t.Fatalf("expected default Follow System language (\"\"), got %q", a.prefs.Interface.Language)
	}

	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"system", ""},
		{"auto", ""},
		{"en", "en"},
		{"en-US", "en"},
		{"en_GB", "en"},
		{"zh", "zh-Hans"},
		{"zh-CN", "zh-Hans"},
		{"zh_CN", "zh-Hans"},
		{"zh-Hans", "zh-Hans"},
		{"zh-Hans-CN", "zh-Hans"},
		{"zh-SG", "zh-Hans"},
		{"fr", ""},
	}
	for _, tc := range cases {
		if got := prefs.NormalizeLanguagePreference(tc.in); got != tc.want {
			t.Fatalf("prefs.NormalizeLanguagePreference(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	enOpts := languageSelectOptions(locales.In("en"))
	if len(enOpts) != 3 || enOpts[0] != (kit.SelectOption{Value: "", Label: "Follow System"}) || enOpts[1] != (kit.SelectOption{Value: "en", Label: "English"}) || enOpts[2] != (kit.SelectOption{Value: "zh-Hans", Label: "简体中文"}) {
		t.Fatalf("unexpected en languageSelectOptions: %+v", enOpts)
	}
	zhOpts := languageSelectOptions(locales.In("zh-Hans"))
	if len(zhOpts) != 3 || zhOpts[0] != (kit.SelectOption{Value: "", Label: "跟随系统"}) || zhOpts[1] != (kit.SelectOption{Value: "en", Label: "English"}) || zhOpts[2] != (kit.SelectOption{Value: "zh-Hans", Label: "简体中文"}) {
		t.Fatalf("unexpected zh-Hans languageSelectOptions: %+v", zhOpts)
	}

	a.setLanguage("zh-CN")
	if a.prefs.Interface.Language != "zh-Hans" {
		t.Fatalf("setLanguage did not normalize: lang=%q", a.prefs.Interface.Language)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}

	b := newApp()
	if err := b.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	b.setTestGateway(gw)
	if b.prefs.Interface.Language != "zh-Hans" {
		t.Fatalf("persisted language not restored: lang=%q", b.prefs.Interface.Language)
	}

	b.setLanguage("")
	c := newApp()
	if err := c.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	c.setTestGateway(gw)
	if c.prefs.Interface.Language != "" {
		t.Fatalf("Follow System language not restored: lang=%q", c.prefs.Interface.Language)
	}
}

func TestFollowSystemLanguageRespectsSystemLocale(t *testing.T) {
	a := newApp()
	tt := newTester(t, a)
	if slices.Contains(tt.Texts(), "Agent Session") || !tt.HasText("Open a Project") {
		t.Fatal("expected English text when system locale is en")
	}

	tt.SetLocale("zh-Hans")
	tt.Frame()
	if slices.Contains(tt.Texts(), "智能体会话") || !tt.HasText("打开一个项目") {
		t.Fatal("expected Chinese text when Follow System matches zh-Hans system locale")
	}

	ttSettings := testpreview.NewTester(t, a.settingsView, 893, 572)
	ttSettings.SetLocale("zh-Hans")
	ttSettings.Frame()
	click(t, ttSettings, "通用")
	if !ttSettings.HasText("跟随系统语言（简体中文）。") {
		t.Fatal("expected Follow System description to show active system language in Chinese")
	}

	ttSettings.SetLocale("en")
	ttSettings.Frame()
	if !ttSettings.HasText("Follows system language (English).") {
		t.Fatal("expected Follow System description to show active system language in English")
	}
}

func selectLanguageOption(t *testing.T, tt *testpreview.Tester, triggerLabel, optionLabel string) {
	t.Helper()
	info, ok := tt.AccessByRole(ui.RolePopUpButton, triggerLabel)
	if !ok {
		t.Fatalf("missing language select popup button %q", triggerLabel)
	}
	tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	tt.Frame()
	click(t, tt, optionLabel)
	tt.Frame()
}

func TestLanguageSwitchUpdatesAllSurfacesAndPreservesCanonicalPrefs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)

	gw := newFakeGateway("host:i18n-canonical")
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setTestGateway(gw)
	ttMain := newTester(t, a)
	ttSettings := testpreview.NewTester(t, a.settingsView, 893, 572)

	click(t, ttSettings, "General")
	selectLanguageOption(t, ttSettings, "Display language", "简体中文")
	if a.prefs.Interface.Language != "zh-Hans" {
		t.Fatalf("selecting 简体中文 did not switch language: lang=%q", a.prefs.Interface.Language)
	}
	if !ttSettings.HasText("界面语言") || !ttSettings.HasText("更改将立即应用于所有窗口和菜单。") {
		t.Fatal("Settings view did not immediately update to Chinese")
	}
	ttMain.Frame()
	if slices.Contains(ttMain.Texts(), "智能体会话") || !ttMain.HasText("打开一个项目") {
		t.Fatal("Main view did not immediately update to Chinese")
	}

	if item := a.trayMenu().ItemByID("tray-open"); item == nil || item.Label != "打开 Kong" {
		t.Fatalf("tray menu did not localize to Chinese: %+v", item)
	}
	if item := a.applicationMenu().ItemByID("settings"); item == nil || item.Label != "设置…" {
		t.Fatalf("application menu did not localize to Chinese: %+v", item)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}
	mp := gw.bootstrap.MeshProfile
	if mp == nil ||
		mp.Interface.Language != "zh-Hans" ||
		mp.Interface.ToolbarBehavior != "Always show" ||
		mp.Interface.Gesture != "Swipe" ||
		mp.Interface.IconLocation != "Dock and menu bar" {
		t.Fatalf("MeshProfile missing canonical interface entries: %+v", mp)
	}

	// Switching explicitly to English overrides even a zh-Hans system locale.
	selectLanguageOption(t, ttSettings, "界面语言", "English")
	if a.prefs.Interface.Language != "en" {
		t.Fatalf("selecting English did not switch language: lang=%q", a.prefs.Interface.Language)
	}
	ttMain.SetLocale("zh-Hans")
	ttMain.Frame()
	if slices.Contains(ttMain.Texts(), "Agent Session") || !ttMain.HasText("Open a Project") {
		t.Fatal("explicit English selection did not override system zh-Hans locale")
	}
	if item := a.trayMenu().ItemByID("tray-open"); item == nil || item.Label != "Open Kong" {
		t.Fatalf("tray menu did not localize to English: %+v", item)
	}

	// Switching back to Follow System re-enables following the system locale.
	selectLanguageOption(t, ttSettings, "Display language", "Follow System")
	if a.prefs.Interface.Language != "" {
		t.Fatalf("selecting Follow System did not reset language preference: lang=%q", a.prefs.Interface.Language)
	}
	ttMain.Frame()
	if slices.Contains(ttMain.Texts(), "智能体会话") || !ttMain.HasText("打开一个项目") {
		t.Fatal("Follow System did not resume following zh-Hans system locale")
	}
}

func TestSettingsBilingualSearchAndShortcutLocalization(t *testing.T) {
	a := newApp()
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)

	// Search Chinese keyword while UI is in English.
	click(t, tt, "Search Settings")
	tt.Type("语言")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleTab, "General"); !ok {
		t.Fatal("Chinese search keyword '语言' did not match General in English UI")
	}
	if _, ok := tt.AccessByRole(ui.RoleTab, "Appearance"); ok {
		t.Fatal("Chinese search keyword '语言' unexpectedly matched Appearance")
	}

	// Switch to Chinese and search English keyword.
	tt.Key(ui.Super, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	click(t, tt, "General")
	selectLanguageOption(t, tt, "Display language", "简体中文")
	click(t, tt, "搜索设置")
	tt.Type("language")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleTab, "通用"); !ok {
		t.Fatal("English search keyword 'language' did not match 通用 in Chinese UI")
	}
	if _, ok := tt.AccessByRole(ui.RoleTab, "外观"); ok {
		t.Fatal("English search keyword 'language' unexpectedly matched 外观")
	}

	// Clear search, open Shortcuts (under General -> Advanced), and verify localized action search & catalog coverage.
	tt.Key(ui.Super, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	a.settings.navigate(settingsCategoryIndex("general"))
	a.settings.navigateSubpage("shortcuts")
	tt.Frame()
	if !tt.HasText("切换侧栏") {
		t.Fatal("expected Chinese shortcut title '切换侧栏' in Shortcuts settings")
	}

	matches := shortcutSortedIn(a.prefs.Shortcuts, "切换侧栏", "zh-Hans")
	found := false
	for _, action := range matches {
		if action.ID == "client.sidebar.toggle" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("sortedIn did not match localized Chinese shortcut title for client.sidebar.toggle")
	}

	// Every shortcut action must have both en and zh-Hans catalog entries.
	for _, action := range shortcutActions {
		key := "shortcutAction_" + strings.ReplaceAll(action.ID, ".", "_")
		for _, loc := range []string{"en", "zh-Hans"} {
			if _, _, ok := locales.Catalog.Message(loc, key); !ok {
				t.Fatalf("missing %s translation for shortcut action %q (%s)", loc, action.ID, key)
			}
		}
	}
}

func TestLiveRetranslationOfPermissionErrorAndPreviewToast(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "Kong", "preferences.json"))
	a := newApp()
	a.subsystems.notices.permission = "authorized"
	a.setSettingsError(errImportTheme, errors.New("bad color"))

	ttMain := newTester(t, a)
	ttSettings := testpreview.NewTester(t, a.settingsView, 893, 572)

	// Structured settingsError renders in English first.
	if !ttSettings.HasText("Import theme failed: bad color") {
		t.Fatal("missing English structured settingsError")
	}

	// General displays macOS notification permission status directly, and preview toasts re-translate live.
	click(t, ttSettings, "General")
	ttSettings.Scroll(500, 300, 0, 200)
	ttSettings.Frame()
	if !ttSettings.HasText("Authorized") {
		t.Fatal("expected localized Authorized permission label")
	}
	a.prefs.Notifications.Position = 0
	a.subsystems.notices.mu.Lock()
	a.subsystems.notices.previewPos = 0
	a.subsystems.notices.toast = &ActivityEvent{ID: "notif-pos-preview", Title: a.msg().NotifPreviewTitle(), Body: notificationPositionLabel(a.msg(), 0), Status: "info"}
	a.subsystems.notices.until = time.Now().Add(4 * time.Second)
	a.subsystems.notices.mu.Unlock()
	ttMain.Frame()
	if !ttMain.HasText("Notification preview") || !ttMain.HasText("Top left") {
		t.Fatal("missing English preview toast in main window")
	}

	// Switch to Simplified Chinese and verify error, permission state, and live toast re-translate.
	a.setLanguage("zh-Hans")
	ttSettings.Frame()
	ttMain.Frame()
	if !ttSettings.HasText("导入主题失败：bad color") {
		t.Fatal("structured settingsError did not re-translate to Chinese")
	}
	if !ttSettings.HasText("已授权") {
		t.Fatal("notification permission status did not re-translate to Chinese")
	}
	if !ttMain.HasText("通知预览") || !ttMain.HasText("左上角") {
		t.Fatal("preview toast did not re-translate live to Chinese")
	}

	// Verify all permission status variants & check error formatting.
	txZh := locales.In("zh-Hans")
	if got := notifPermissionText(txZh, "denied", nil); got != "已拒绝" {
		t.Fatalf("denied=%q", got)
	}
	if got := notifPermissionText(txZh, "not-determined", nil); got != "尚未请求" {
		t.Fatalf("not-determined=%q", got)
	}
	if got := notifPermissionText(txZh, "unknown", nil); got != "未知" {
		t.Fatalf("unknown=%q", got)
	}
	if got := notifPermissionText(txZh, "", errors.New("boom")); got != "检查失败：boom" {
		t.Fatalf("check error=%q", got)
	}
}

func TestShortcutConflictShowsLocalizedActionTitle(t *testing.T) {
	a := newApp()
	a.prefs.Shortcuts.Set("client.settings", "cmd+shift+k")
	a.prefs.Shortcuts.Set("client.sidebar.toggle", "cmd+shift+k")
	a.subsystems.shortcuts.query = "cmd+shift+k"

	a.settings.navigate(settingsCategoryIndex("general"))
	a.settings.navigateSubpage("shortcuts")
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	if !tt.HasText("Conflicts with Toggle Sidebar; the higher priority binding takes precedence. Unavailable actions do not run.") {
		t.Fatal("expected conflict text with localized English action title 'Toggle Sidebar'")
	}

	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText("与 切换侧栏 冲突；优先级更高的绑定将生效。不可用的操作不会运行。") {
		t.Fatal("expected conflict text with localized Chinese action title '切换侧栏'")
	}

	// Cross-locale search from English UI must also match Chinese action title.
	matches := shortcutSortedIn(a.prefs.Shortcuts, "切换侧栏", "en")
	found := false
	for _, m := range matches {
		if m.ID == "client.sidebar.toggle" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("cross-locale shortcut search did not find client.sidebar.toggle")
	}
}

func TestMultiLanguageNarrowWindowLayout(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			a := newApp()
			a.setLanguage(lang)
			ttMain := newTester(t, a)
			ttMain.SetSize(720, 480)
			ttMain.Frame()

			ttSettings := testpreview.NewTester(t, a.settingsView, 760, 520)
			for _, id := range []string{"general", "appearance", "agents", "sessions", "scheduled_tasks", "tools", "devices", "advanced"} {
				a.settings.navigate(settingsCategoryIndex(id))
				ttSettings.Frame()
			}
			a.settings.navigate(settingsCategoryIndex("general"))
			ttSettings.Frame()
			tx := locales.In(lang)
			info, ok := ttSettings.AccessByRole(ui.RolePopUpButton, tx.LanguageLabel())
			if !ok || info.Bounds.W <= 0 || info.Bounds.H <= 0 || info.Bounds.X+info.Bounds.W > 760 {
				t.Fatalf("language select trigger %q clipped or missing in narrow window (%s): ok=%v bounds=%+v", tx.LanguageLabel(), lang, ok, info.Bounds)
			}
			ttSettings.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			ttSettings.Frame()
			for _, opt := range languageSelectOptions(tx) {
				rect, ok := ttSettings.Find(opt.Label)
				if !ok || rect.W <= 0 || rect.H <= 0 || rect.X+rect.W > 760 {
					t.Fatalf("language select option %q clipped or missing in narrow window (%s): ok=%v rect=%+v", opt.Label, lang, ok, rect)
				}
			}
		})
	}
}
