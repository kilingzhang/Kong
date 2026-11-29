package main

import (
	"encoding/json"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/cosmos"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

func findMenuItemByID(items []*mygo.MenuItem, id string) *mygo.MenuItem {
	for _, item := range items {
		if item == nil {
			continue
		}
		if item.ID == id {
			return item
		}
		if sub := findMenuItemByID(item.Submenu, id); sub != nil {
			return sub
		}
	}
	return nil
}

func activeScreensaverPellets(a *app) int {
	n := 0
	for i := range a.shell().Screensaver.Aquarium.Pellets {
		if a.shell().Screensaver.Aquarium.Pellets[i].Active {
			n++
		}
	}
	return n
}

func TestScreensaverEntryPointsAndPreferences(t *testing.T) {
	def := prefs.Default()
	if def.Interface.ScreensaverIdle != "Off" {
		t.Fatalf("expected default ScreensaverIdle Off, got %q", def.Interface.ScreensaverIdle)
	}
	if !def.Interface.ScreensaverShowHUD {
		t.Fatal("expected default ScreensaverShowHUD true")
	}

	for _, tc := range []struct {
		in   string
		want string
		dur  time.Duration
	}{
		{"", "Off", 0},
		{"Off", "Off", 0},
		{"  5m ", "5m", 5 * time.Minute},
		{"10m", "10m", 10 * time.Minute},
		{"15m", "15m", 15 * time.Minute},
		{"30m", "30m", 30 * time.Minute},
		{"99m", "Off", 0},
	} {
		if got := prefs.NormalizeScreensaverIdle(tc.in); got != tc.want {
			t.Fatalf("prefs.NormalizeScreensaverIdle(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := shellui.ScreensaverIdleDuration(tc.in); got != tc.dur {
			t.Fatalf("shellui.ScreensaverIdleDuration(%q) = %v, want %v", tc.in, got, tc.dur)
		}
	}

	// preferences.json round-trip + invalid idle normalization.
	prefPath := filepath.Join(t.TempDir(), "preferences.json")
	saved := prefs.Default()
	saved.Interface.ScreensaverIdle = "15m"
	saved.Interface.ScreensaverShowHUD = false
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prefPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readPreferences(prefPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Interface.ScreensaverIdle != "15m" || loaded.Interface.ScreensaverShowHUD {
		t.Fatalf("unexpected loaded screensaver prefs: %+v", loaded.Interface)
	}
	saved.Interface.ScreensaverIdle = "invalid"
	data, _ = json.Marshal(saved)
	_ = os.WriteFile(prefPath, data, 0o600)
	loaded, err = readPreferences(prefPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Interface.ScreensaverIdle != "Off" {
		t.Fatalf("expected invalid ScreensaverIdle to normalize to Off, got %q", loaded.Interface.ScreensaverIdle)
	}

	// App menu & Tray menu entries in English and Simplified Chinese.
	a := newEmptyFluidTestApp("en", 1, false, kit.MotionOff)
	appItem := findMenuItemByID(a.applicationMenu().Items(), "screensaver")
	if appItem == nil {
		t.Fatal("missing screensaver item in applicationMenu")
	}
	if appItem.Label != "ScreenSaver" {
		t.Fatalf("unexpected en app menu label %q", appItem.Label)
	}
	if appItem.Accelerator != "Ctrl+CmdOrCtrl+S" {
		t.Fatalf("unexpected screensaver accelerator %q", appItem.Accelerator)
	}
	a.shortcuts().SetRecording("client.sidebar.toggle")
	if appItem.Accelerator != "" {
		t.Fatalf("expected app menu accelerator suspended while recording, got %q", appItem.Accelerator)
	}
	a.shortcuts().SetRecording("")
	if appItem.Accelerator != "Ctrl+CmdOrCtrl+S" {
		t.Fatalf("expected app menu accelerator restored after recording, got %q", appItem.Accelerator)
	}
	appItem.Click(appItem, nil)
	if !a.shell().Screensaver.Open {
		t.Fatal("applicationMenu screensaver Click did not open screensaver")
	}
	appItem.Click(appItem, nil)
	if a.shell().Screensaver.Open {
		t.Fatal("applicationMenu screensaver second Click did not toggle screensaver off")
	}

	trayItem := findMenuItemByID(a.shell().TrayMenu().Items(), "tray-screensaver")
	if trayItem == nil || trayItem.Label != "ScreenSaver" {
		t.Fatalf("unexpected en tray screensaver item: %+v", trayItem)
	}
	if trayItem.Accelerator != "Ctrl+CmdOrCtrl+S" {
		t.Fatalf("unexpected en tray screensaver accelerator: %q", trayItem.Accelerator)
	}
	trayItem.Click(trayItem, nil)
	if !a.shell().Screensaver.Open {
		t.Fatal("trayMenu screensaver Click did not open screensaver")
	}
	a.shell().StopScreensaver(time.Time{})

	aZh := newEmptyFluidTestApp("zh-Hans", 1, false, kit.MotionOff)
	if item := findMenuItemByID(aZh.applicationMenu().Items(), "screensaver"); item == nil || item.Label != "屏幕保护" {
		t.Fatalf("unexpected zh-Hans app menu item: %+v", item)
	}
	if item := findMenuItemByID(aZh.shell().TrayMenu().Items(), "tray-screensaver"); item == nil || item.Label != "屏幕保护" || item.Accelerator != "Ctrl+CmdOrCtrl+S" {
		t.Fatalf("unexpected zh-Hans tray menu item: %+v", item)
	}

	// Custom macOS tray flyout panel (en & zh-Hans) exposes ScreenSaver / 屏幕保护, click & shortcut.
	trayEnTT := testpreview.NewTester(t, a.shell().TrayPanelView, shellui.TrayPanelWidth, shellui.TrayPanelRootHeight)
	if !trayEnTT.HasText("ScreenSaver") || !trayEnTT.HasText("⌃⌘S") {
		t.Fatalf("missing ScreenSaver entry or shortcut in en trayPanelView: %v", trayEnTT.Texts())
	}
	click(t, trayEnTT, "ScreenSaver")
	if !a.shell().Screensaver.Open {
		t.Fatal("clicking ScreenSaver in trayPanelView did not start screensaver")
	}
	a.shell().StopScreensaver(time.Time{})
	trayEnTT.Key(ui.Ctrl|ui.Super, ui.KeyS)
	trayEnTT.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("Ctrl+Cmd+S inside trayPanelView did not start screensaver")
	}
	a.shell().StopScreensaver(time.Time{})

	trayZhTT := testpreview.NewTester(t, aZh.shell().TrayPanelView, shellui.TrayPanelWidth, shellui.TrayPanelRootHeight)
	if !trayZhTT.HasText("屏幕保护") || !trayZhTT.HasText("⌃⌘S") {
		t.Fatalf("missing 屏幕保护 entry or shortcut in zh-Hans trayPanelView: %v", trayZhTT.Texts())
	}
	click(t, trayZhTT, "屏幕保护")
	if !aZh.shell().Screensaver.Open {
		t.Fatal("clicking 屏幕保护 in trayPanelView did not start screensaver")
	}
	aZh.shell().StopScreensaver(time.Time{})

	// Shortcut (Ctrl+Cmd+S) and Quick Switcher in main tester.
	tt := newTester(t, a)
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Super, ui.KeyS)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("Ctrl+Cmd+S shortcut did not activate screensaver")
	}
	tt.Key(ui.Ctrl|ui.Super, ui.KeyS)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("Ctrl+Cmd+S did not exit the screensaver")
	}
	tt.Key(ui.Ctrl|ui.Super, ui.KeyS)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("Ctrl+Cmd+S did not reopen the screensaver")
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("Space unexpectedly exited the screensaver")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("Esc did not exit the screensaver")
	}

	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	tt.Type("Start ScreenSaver")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("Quick Switcher command did not activate screensaver")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Bilingual Settings search + ScreenSaver idle selector in General -> Advanced.
	aSettings := newEmptyFluidTestApp("en", 1, false, kit.MotionOff)
	st := testpreview.NewTester(t, aSettings.settingsView, 900, 620)
	st.Frame()
	aSettings.settings.Nav.Query = "屏保"
	st.Frame()
	if !st.HasText("General") {
		t.Fatal("expected Chinese keyword 屏保 to match General settings in English UI")
	}
	click(t, st, "General")
	aSettings.settings.Nav.Query = ""
	aSettings.settings.NavigateSubpage("general_advanced")
	st.Frame()
	st.Scroll(650, 300, 0, 2400)
	st.Frame()
	if !st.HasText("Start when idle") {
		t.Fatalf("missing screensaver idle control in General settings: %v", st.Texts())
	}

	aSettingsZh := newEmptyFluidTestApp("zh-Hans", 1, false, kit.MotionOff)
	stZh := testpreview.NewTester(t, aSettingsZh.settingsView, 900, 620)
	stZh.Frame()
	aSettingsZh.settings.Nav.Query = "screensaver"
	stZh.Frame()
	if !stZh.HasText("通用") {
		t.Fatal("expected English keyword screensaver to match 通用 in zh-Hans UI")
	}
	click(t, stZh, "通用")
	aSettingsZh.settings.Nav.Query = ""
	aSettingsZh.settings.NavigateSubpage("general_advanced")
	stZh.Frame()
	stZh.Scroll(650, 300, 0, 2400)
	stZh.Frame()
	if !stZh.HasText(aSettingsZh.msg().ScreensaverIdleLabel()) {
		t.Fatalf("missing zh-Hans screensaver idle control: %v", stZh.Texts())
	}
}

func TestScreensaverFluidInteractionAndExit(t *testing.T) {
	a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	a.shell().Onboarding.SeedOverride = 42
	a.shell().Screensaver.ClockOverride = "23:45"

	tt := newTester(t, a)
	tt.SetSize(1120, 720)
	tt.Frame()

	// Locate an underlying interactive sidebar button to assert clicks are consumed.
	var hideSidebarBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Bounds.W > 0 && info.Name == "Hide Sidebar" {
			hideSidebarBtn = info
			break
		}
	}
	if hideSidebarBtn.Bounds.W == 0 {
		t.Fatal("missing Hide Sidebar button in workspace")
	}
	clickX := hideSidebarBtn.Bounds.X + hideSidebarBtn.Bounds.W*0.5
	clickY := hideSidebarBtn.Bounds.Y + hideSidebarBtn.Bounds.H*0.5

	a.shell().StartScreensaver()
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("screensaver did not open")
	}

	// Pointer moves should emit fluid ripples and keep screensaver open.
	tt.Move(220, 220)
	tt.Advance(110 * time.Millisecond)
	tt.Move(340, 290)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("pointer move unexpectedly exited screensaver")
	}
	if !a.shell().Screensaver.Fluid.PointerOver || !a.shell().Screensaver.Fluid.HasActiveWaves(tt.Now()) {
		t.Fatal("pointer move did not activate fluid warmth / ripple wave")
	}
	f1 := tt.Image()
	tt.Advance(45 * time.Millisecond)
	tt.Frame()
	f2 := tt.Image()
	if diff := imageDiffCount(f1, f2); diff < 50 {
		t.Fatalf("expected fluid screensaver animation across frames, got %d changed pixels", diff)
	}

	// A click over the underlying Hide sidebar button feeds the fish, is consumed,
	// and leaves the screensaver running.
	wasCollapsed := a.collapsed
	pelletsBefore := activeScreensaverPellets(a)
	tt.ClickAt(clickX, clickY)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("click unexpectedly exited screensaver")
	}
	if a.collapsed != wasCollapsed {
		t.Fatal("click leaked through to underlying Hide sidebar button")
	}
	if got := activeScreensaverPellets(a); got <= pelletsBefore {
		t.Fatalf("click did not drop food: pellets %d -> %d", pelletsBefore, got)
	}

	// Keys other than Esc are swallowed rather than waking the app.
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("Cmd+K unexpectedly exited screensaver")
	}
	if a.chatCtrl().State.PaletteNav.PaletteOpen {
		t.Fatal("key leaked through and opened Quick Switcher")
	}
	tt.Type("hello")
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("typed text unexpectedly exited screensaver")
	}

	// Esc is the exit.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("Esc did not exit screensaver")
	}
	if a.chatCtrl().State.PaletteNav.PaletteOpen {
		t.Fatal("Esc leaked through and opened Quick Switcher")
	}
}

func TestScreensaverIdleAutoStartAndSuppression(t *testing.T) {
	// Default "Off" must never auto-start (use motionOff so 45m Advance runs in single hops).
	aOff := newEmptyFluidTestApp("en", 1, true, kit.MotionOff)
	ttOff := newTester(t, aOff)
	ttOff.Frame()
	ttOff.Advance(45 * time.Minute)
	ttOff.Frame()
	if aOff.shell().Screensaver.Open {
		t.Fatal("screensaver auto-started while ScreensaverIdle == Off")
	}

	// Backgrounded suppression.
	aBg := newEmptyFluidTestApp("en", 1, true, kit.MotionOff)
	aBg.prefs.Interface.ScreensaverIdle = "5m"
	aBg.backgrounded = true
	ttBg := newTester(t, aBg)
	ttBg.Frame()
	ttBg.Advance(10 * time.Minute)
	ttBg.Frame()
	if aBg.shell().Screensaver.Open {
		t.Fatal("screensaver auto-started while app was backgrounded")
	}

	// Onboarding suppression.
	aOnboard := newEmptyFluidTestApp("en", 1, true, kit.MotionOff)
	aOnboard.prefs.Interface.ScreensaverIdle = "5m"
	aOnboard.shell().Onboarding.Open = true
	ttOnboard := newTester(t, aOnboard)
	ttOnboard.Frame()
	ttOnboard.Advance(10 * time.Minute)
	ttOnboard.Frame()
	if aOnboard.shell().Screensaver.Open {
		t.Fatal("screensaver auto-started over onboarding")
	}

	// "5m" resets on pointer move and triggers only after a full 5m quiet window.
	a := newEmptyFluidTestApp("en", 1, true, kit.MotionOff)
	a.prefs.Interface.ScreensaverIdle = "5m"
	tt := newTester(t, a)
	tt.Frame()

	tt.Advance(4 * time.Minute)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("screensaver triggered early at 4m")
	}

	// Pointer activity at 4m resets the 5m countdown.
	tt.Move(320, 260)
	tt.Advance(4 * time.Minute)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("pointer activity did not reset 5m idle timer (triggered at t=8m)")
	}

	tt.Advance(65 * time.Second)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("screensaver failed to auto-start after 5m idle")
	}

	// Esc wakes the idle-started screensaver without immediately re-triggering.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("Esc did not exit idle-started screensaver")
	}
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("screensaver immediately re-triggered right after wake")
	}
}

func TestScreensaverHUDPluralizationPureAndMotionOff(t *testing.T) {
	for _, lang := range []struct {
		code string
		zero string
		one  string
		two  string
		hint string
	}{
		{"en", "Workspace calm", "1 session running", "2 sessions running", "Move pointer for ripples · Click to feed · Esc to exit"},
		{"zh-Hans", "工作区静默待命", "1 个会话运行中", "2 个会话运行中", "移动鼠标激起波纹 · 点击投喂 · 按 Esc 退出"},
	} {
		a := newEmptyFluidTestApp(lang.code, 1, true, kit.MotionOff)
		a.shell().Onboarding.SeedOverride = 42
		a.shell().Screensaver.ClockOverride = "23:45"
		a.shell().StartScreensaver()

		tt := newTester(t, a)
		tt.SetSize(1120, 720)
		tt.Frame()
		if !tt.HasText("23:45") || !tt.HasText(lang.zero) || !tt.HasText(lang.hint) {
			t.Fatalf("%s 0-session HUD texts missing: %v", lang.code, tt.Texts())
		}

		// Count both regular and Creation Mode running sessions in screensaver HUD.
		a.chatCtrl().State.Index.Sessions = []agentproto.Session{
			{ID: "sess-1", Status: "running"},
		}
		tt.Frame()
		if !tt.HasText(lang.one) {
			t.Fatalf("%s 1-session HUD text missing: %v", lang.code, tt.Texts())
		}

		a.chatCtrl().State.Index.Sessions = append(a.chatCtrl().State.Index.Sessions, agentproto.Session{ID: "self-1", Status: "running", Lineage: agentproto.SessionLineage{Role: agentproto.SessionRoleCreation}})
		tt.Frame()
		if !tt.HasText(lang.two) {
			t.Fatalf("%s 2-session HUD text missing (including creation): %v", lang.code, tt.Texts())
		}
	}

	// Pure mode hides clock, status, and hint cleanly.
	aPure := newEmptyFluidTestApp("en", 1, true, kit.MotionOff)
	aPure.shell().Onboarding.SeedOverride = 42
	aPure.shell().Screensaver.ClockOverride = "23:45"
	aPure.prefs.Interface.ScreensaverShowHUD = false
	aPure.chatCtrl().State.Index.Sessions = []agentproto.Session{{ID: "s1", Status: "running"}}
	aPure.shell().StartScreensaver()
	ttPure := newTester(t, aPure)
	ttPure.SetSize(1120, 720)
	ttPure.Frame()
	if ttPure.HasText("23:45") || ttPure.HasText("session running") || ttPure.HasText("Move pointer") {
		t.Fatalf("pure mode leaked HUD text: %v", ttPure.Texts())
	}

	// Static pixels under MotionOff and OS ReduceMotion even with pointer moves & advance.
	for _, tc := range []struct {
		name         string
		motion       kit.MotionMode
		reduceMotion bool
	}{
		{"MotionOff", kit.MotionOff, false},
		{"ReduceMotion", kit.MotionSnappy, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newEmptyFluidTestApp("en", 1, true, tc.motion)
			a.shell().Onboarding.SeedOverride = 42
			a.shell().Screensaver.ClockOverride = "23:45"
			a.shell().StartScreensaver()
			tt := newTester(t, a)
			tt.SetSize(1120, 720)
			if tc.reduceMotion {
				tt.SetPreferences(ui.Preferences{ReduceMotion: true})
			}
			tt.Frame()
			f1 := tt.Image()
			tt.Move(360, 280)
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			f2 := tt.Image()
			if diff := imageDiffCount(f1, f2); diff != 0 {
				t.Fatalf("%s should render static pixels without drift or waves, got %d diff pixels", tc.name, diff)
			}
		})
	}
}

func TestScreensaverRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	save := func(name string, a *app, glass bool, dark bool, reduceMotion bool) {
		a.shell().Onboarding.SeedOverride = 42
		a.shell().StartScreensaver()
		tt := newTester(t, a)
		tt.SetSize(1120, 720)
		tt.SetDark(dark)
		tt.SetVibrancy(glass)
		if reduceMotion {
			tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		}
		tt.Frame()
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		file, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	aDark := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	aDark.shell().Screensaver.ClockOverride = "23:45"
	aDark.chatCtrl().State.Index.Sessions = []agentproto.Session{
		{ID: "s1", Status: "running"},
		{ID: "s2", Status: "running"},
		{ID: "self", Status: "running", Lineage: agentproto.SessionLineage{Role: agentproto.SessionRoleCreation}},
	}
	save("screensaver-dark-hud-en", aDark, false, true, false)

	aLight := newEmptyFluidTestApp("zh-Hans", 0, false, kit.MotionSnappy)
	aLight.shell().Screensaver.ClockOverride = "09:30"
	save("screensaver-glass-light-zh", aLight, true, false, false)

	aPure := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	aPure.prefs.Interface.ScreensaverShowHUD = false
	save("screensaver-pure-dark", aPure, false, true, false)

	aReduced := newEmptyFluidTestApp("en", 1, true, kit.MotionOff)
	aReduced.shell().Screensaver.ClockOverride = "23:45"
	save("screensaver-reduced-motion", aReduced, false, true, true)

	aApproval := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	aApproval.shell().Screensaver.ClockOverride = "23:48"
	aApproval.chatCtrl().State.Index.Sessions = []agentproto.Session{
		{ID: "s1", Status: "running", PendingCount: 2},
	}
	save("screensaver-en-approval", aApproval, false, true, false)

	aFed := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	aFed.shell().Onboarding.SeedOverride = 42
	aFed.shell().Screensaver.ClockOverride = "23:50"
	aFed.shell().StartScreensaver()
	ttFed := newTester(t, aFed)
	ttFed.SetSize(1120, 720)
	ttFed.SetDark(true)
	ttFed.Frame()
	ttFed.Advance(220 * time.Millisecond)
	ttFed.Frame()
	ttFed.ClickAt(560, 360)
	ttFed.Advance(180 * time.Millisecond)
	ttFed.Frame()
	fFed, err := os.Create(filepath.Join(dir, "screensaver-dark-fed.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer fFed.Close()
	if err := png.Encode(fFed, ttFed.Image()); err != nil {
		t.Fatal(err)
	}

	// Some well-fed fish for the growth stage of the ecosystem.
	for i := range aFed.shell().Screensaver.Aquarium.Fish {
		if i == 0 || i == 3 {
			aFed.shell().Screensaver.Aquarium.Fish[i].Eaten = 12
			aFed.shell().Screensaver.Aquarium.Fish[i].Growth = 1.54
			aFed.shell().Screensaver.Aquarium.Fish[i].GrowthTarget = 1.54
		}
	}
	ttFed.Advance(120 * time.Millisecond)
	ttFed.Frame()
	fGrown, err := os.Create(filepath.Join(dir, "screensaver-dark-grown.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer fGrown.Close()
	if err := png.Encode(fGrown, ttFed.Image()); err != nil {
		t.Fatal(err)
	}

	aCompleted := newEmptyFluidTestApp("zh-Hans", 1, false, kit.MotionSnappy)
	aCompleted.shell().Onboarding.SeedOverride = 42
	aCompleted.shell().Screensaver.ClockOverride = "09:42"
	aCompleted.chatCtrl().State.Index.Sessions = []agentproto.Session{{ID: "s1", Status: "running"}}
	aCompleted.shell().StartScreensaver()
	ttDone := newTester(t, aCompleted)
	ttDone.SetSize(1120, 720)
	ttDone.SetDark(false)
	ttDone.Frame()
	aCompleted.chatCtrl().State.Index.Sessions[0].Status = "idle"
	ttDone.Frame()
	ttDone.Advance(140 * time.Millisecond)
	ttDone.Frame()
	fDone, err := os.Create(filepath.Join(dir, "screensaver-zh-completed.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer fDone.Close()
	if err := png.Encode(fDone, ttDone.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestScreensaverAquariumFishAndFeeding(t *testing.T) {
	a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	a.shell().Onboarding.SeedOverride = 42
	a.shell().Screensaver.ClockOverride = "23:45"
	a.shell().StartScreensaver()

	tt := newTester(t, a)
	tt.SetSize(1120, 720)
	tt.Frame()

	aq := &a.shell().Screensaver.Aquarium
	if !aq.Initialized {
		t.Fatal("aquarium did not initialize")
	}
	speciesSeen := map[int]bool{}
	for i := range aq.Fish {
		f := &aq.Fish[i]
		if f.X < 0 || f.X > 1120 || f.Y < 0 || f.Y > 720 {
			t.Fatalf("fish %d spawned out of bounds: %.1f,%.1f", i, f.X, f.Y)
		}
		speciesSeen[f.Species] = true
	}
	if len(speciesSeen) < len(cosmos.AquariumFishSpeciesTable) {
		t.Fatalf("expected %d fish species, saw %d", len(cosmos.AquariumFishSpeciesTable), len(speciesSeen))
	}
	startX, startY := aq.Fish[0].X, aq.Fish[0].Y
	tt.Advance(1400 * time.Millisecond)
	tt.Frame()
	if aq.Fish[0].X == startX && aq.Fish[0].Y == startY {
		t.Fatal("fish did not swim")
	}

	// Wait out the anti-mistouch guard, then drop pellets beside a fish.
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	aq.Fish[0].X, aq.Fish[0].Y = 560, 360
	aq.Fish[0].Speed = 26
	tt.ClickAt(560, 360)
	tt.Frame()
	if got := activeScreensaverPellets(a); got == 0 {
		t.Fatal("click did not drop pellets")
	}
	pellets := activeScreensaverPellets(a)
	tt.Advance(2500 * time.Millisecond)
	tt.Frame()
	if got := activeScreensaverPellets(a); got >= pellets {
		t.Fatalf("fish did not eat any pellets: %d -> %d", pellets, got)
	}
	if aq.Fish[0].Eaten == 0 {
		t.Fatal("fish beside the food did not eat")
	}
	if aq.Fish[0].GrowthTarget <= 1 || aq.Fish[0].Growth <= 1 {
		t.Fatalf("fish did not grow after eating: eaten=%d growth=%.3f target=%.3f",
			aq.Fish[0].Eaten, aq.Fish[0].Growth, aq.Fish[0].GrowthTarget)
	}

	// Feeding again keeps growing the same fish.
	firstEaten := aq.Fish[0].Eaten
	aq.Fish[0].X, aq.Fish[0].Y = 560, 360
	aq.Fish[0].Speed = 26
	tt.ClickAt(560, 360)
	tt.Advance(1500 * time.Millisecond)
	tt.Frame()
	if aq.Fish[0].Eaten <= firstEaten {
		t.Fatalf("second feeding did not grow the fish further: %d -> %d", firstEaten, aq.Fish[0].Eaten)
	}
	if !a.shell().Screensaver.Open {
		t.Fatal("feeding unexpectedly exited screensaver")
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("Esc did not exit screensaver")
	}
}

func TestScreensaverAquariumFreezesWithReducedMotion(t *testing.T) {
	a := newEmptyFluidTestApp("en", 1, true, kit.MotionOff)
	a.shell().Onboarding.SeedOverride = 42
	a.shell().Screensaver.ClockOverride = "23:45"
	a.shell().StartScreensaver()

	tt := newTester(t, a)
	tt.SetSize(1120, 720)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	aq := &a.shell().Screensaver.Aquarium
	if !aq.Initialized {
		t.Fatal("aquarium did not initialize")
	}
	startX, startY := aq.Fish[0].X, aq.Fish[0].Y
	tt.Advance(1500 * time.Millisecond)
	tt.Frame()
	if aq.Fish[0].X != startX || aq.Fish[0].Y != startY {
		t.Fatal("fish swam under Reduce Motion")
	}
	tt.ClickAt(500, 360)
	tt.Frame()
	if got := activeScreensaverPellets(a); got != 0 {
		t.Fatalf("Reduce Motion click dropped %d pellets", got)
	}
	if !a.shell().Screensaver.Open {
		t.Fatal("Reduce Motion click exited screensaver")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("Esc did not exit screensaver")
	}
}

func TestScreensaverHiddenAndMinimizedStopsFrames(t *testing.T) {
	a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	a.shell().Onboarding.SeedOverride = 42
	a.shell().StartScreensaver()

	tt := newTester(t, a)
	tt.SetSize(1120, 720)
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	ftRunning := a.shell().Screensaver.Fluid.FlowTime
	if ftRunning <= 4.2 {
		t.Fatalf("expected active screensaver flowTime to advance, got %v", ftRunning)
	}

	tt.SetWindowHidden(true)
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if a.shell().Screensaver.Fluid.FlowTime != ftRunning {
		t.Fatalf("expected hidden window to freeze flowTime at %v, got %v", ftRunning, a.shell().Screensaver.Fluid.FlowTime)
	}

	tt.SetWindowHidden(false)
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if a.shell().Screensaver.Fluid.FlowTime <= ftRunning {
		t.Fatalf("expected visible window to resume flowTime after %v, got %v", ftRunning, a.shell().Screensaver.Fluid.FlowTime)
	}

	ftBeforeMin := a.shell().Screensaver.Fluid.FlowTime
	a.winLifecycle.windowMinimized = true
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.shell().Screensaver.Fluid.FlowTime != ftBeforeMin {
		t.Fatalf("expected minimized window to freeze flowTime at %v, got %v", ftBeforeMin, a.shell().Screensaver.Fluid.FlowTime)
	}
	a.winLifecycle.windowMinimized = false
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if a.shell().Screensaver.Fluid.FlowTime <= ftBeforeMin {
		t.Fatalf("expected restored window to resume flowTime after %v, got %v", ftBeforeMin, a.shell().Screensaver.Fluid.FlowTime)
	}
}

func TestScreensaverApprovalCompletionAndDynamicMenus(t *testing.T) {
	a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	a.shell().Onboarding.SeedOverride = 42
	a.shell().Screensaver.ClockOverride = "23:45"
	a.chatCtrl().State.Index.Projects = []agentproto.Project{{ID: "p1", Name: "Kong", RootPath: "/tmp/kong"}}
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{
		{ID: "sess-idle", ProjectID: "p1", Title: "Idle", Status: "idle"},
		{ID: "sess-need-approval", ProjectID: "p1", Title: "Needs Approval", Status: "running", PendingCount: 2},
	}
	a.chatCtrl().BindActivePaneToSession("sess-idle")

	a.shell().StartScreensaver()
	tt := newTester(t, a)
	tt.SetSize(1120, 720)
	tt.Frame()
	if !tt.HasText("2 approvals waiting — click to review") {
		t.Fatalf("expected pending approval status on HUD, got: %v", tt.Texts())
	}

	// App & tray menus reflect active screensaver state dynamically in en & zh-Hans.
	if item := findMenuItemByID(a.shell().TrayMenu().Items(), "tray-screensaver"); item == nil || !item.Checked || item.Label != "Exit ScreenSaver" {
		t.Fatalf("expected active en trayMenu item checked with Exit ScreenSaver, got: %+v", item)
	}
	trayEnTT := testpreview.NewTester(t, a.shell().TrayPanelView, shellui.TrayPanelWidth, shellui.TrayPanelRootHeight)
	if !trayEnTT.HasText("Exit ScreenSaver") {
		t.Fatalf("expected Exit ScreenSaver in active trayPanelView: %v", trayEnTT.Texts())
	}

	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText("2 项操作待确认 · 点击前往") {
		t.Fatalf("expected zh-Hans pending approval status on HUD, got: %v", tt.Texts())
	}
	if item := findMenuItemByID(a.shell().TrayMenu().Items(), "tray-screensaver"); item == nil || !item.Checked || item.Label != "退出屏幕保护" {
		t.Fatalf("expected active zh-Hans trayMenu item checked with 退出屏幕保护, got: %+v", item)
	}
	trayZhTT := testpreview.NewTester(t, a.shell().TrayPanelView, shellui.TrayPanelWidth, shellui.TrayPanelRootHeight)
	if !trayZhTT.HasText("退出屏幕保护") {
		t.Fatalf("expected 退出屏幕保护 in active zh-Hans trayPanelView: %v", trayZhTT.Texts())
	}
	click(t, trayZhTT, "退出屏幕保护")
	if a.shell().Screensaver.Open {
		t.Fatal("clicking 退出屏幕保护 in trayPanelView did not exit screensaver")
	}

	// Re-open, wait past 150ms guard, click approval card -> exit screensaver & focus pending session.
	a.setLanguage("en")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	a.shell().StartScreensaver()
	tt.Frame()
	tt.Advance(180 * time.Millisecond)
	tt.Frame()
	click(t, tt, "2 approvals waiting — click to review")
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("clicking approval card did not close screensaver")
	}
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	if blk == nil || blk.SessionID != "sess-need-approval" {
		t.Fatalf("clicking approval card did not switch to sess-need-approval: blk=%+v", blk)
	}

	// Completion ripple: running count transitions from 1 -> 0 while screensaver is open.
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{
		{ID: "sess-work", ProjectID: "p1", Title: "Working", Status: "running"},
	}
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	a.shell().StartScreensaver()
	tt.Frame()
	a.chatCtrl().State.Index.Sessions[0].Status = "idle"
	tt.Frame()
	if !tt.HasText("All sessions completed") {
		t.Fatalf("expected completion HUD label in en, got: %v", tt.Texts())
	}
	if !a.shell().Screensaver.Fluid.HasActiveWaves(tt.Now()) {
		t.Fatal("expected completion transition to emit wave ripple")
	}
	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText("后台会话已全部完成") {
		t.Fatalf("expected completion HUD label in zh-Hans, got: %v", tt.Texts())
	}
}

func TestScreensaverAntiMistouchDragbarAndFullscreen(t *testing.T) {
	a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	a.shell().Screensaver.ClockOverride = "23:45"
	tt := newTester(t, a)
	tt.SetSize(1120, 720)
	tt.Frame()

	a.shell().StartScreensaver()
	a.shell().Screensaver.OpenedAt = tt.Now()
	tt.Advance(40 * time.Millisecond)
	tt.Frame()

	// Click within 150ms grace period is absorbed without waking.
	tt.ClickAt(500, 400)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("click inside 150ms anti-mistouch guard unexpectedly exited screensaver")
	}

	// Bare modifier keys and early repeats do not exit.
	if !a.shell().HandleScreensaverInput(nil, false, ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeShiftLeft, Mods: ui.Shift, Time: tt.Now()}) || !a.shell().Screensaver.Open {
		t.Fatal("bare Shift key unexpectedly exited screensaver")
	}
	if !a.shell().HandleScreensaverInput(nil, false, ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeSuperLeft, Mods: ui.Super, Time: tt.Now()}) || !a.shell().Screensaver.Open {
		t.Fatal("bare Command key unexpectedly exited screensaver")
	}
	if !a.shell().HandleScreensaverInput(nil, false, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyS, Mods: ui.Ctrl | ui.Super, Repeat: true, Time: tt.Now()}) || !a.shell().Screensaver.Open {
		t.Fatal("early key repeat unexpectedly exited screensaver")
	}

	tt.Advance(180 * time.Millisecond)
	tt.Frame()

	// Top dragbar area allows window drag without exiting screensaver.
	tt.ClickAt(600, 18)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("clicking top dragbar region unexpectedly exited screensaver")
	}

	// Fullscreen shortcut toggles fullscreen while staying in screensaver.
	tt.Key(ui.Ctrl|ui.Super, ui.KeyF)
	tt.Frame()
	if !a.winLifecycle.fullScreen || !a.shell().Screensaver.Open {
		t.Fatalf("Ctrl+Cmd+F should toggle fullscreen inside screensaver: fullScreen=%v open=%v", a.winLifecycle.fullScreen, a.shell().Screensaver.Open)
	}
	tt.Key(ui.Ctrl|ui.Super, ui.KeyF)
	tt.Frame()
	if a.winLifecycle.fullScreen || !a.shell().Screensaver.Open {
		t.Fatalf("second Ctrl+Cmd+F should exit fullscreen while staying in screensaver: fullScreen=%v open=%v", a.winLifecycle.fullScreen, a.shell().Screensaver.Open)
	}

	// A deliberate backdrop click feeds the fish and keeps the screensaver open.
	before := activeScreensaverPellets(a)
	tt.ClickAt(500, 400)
	tt.Frame()
	if !a.shell().Screensaver.Open {
		t.Fatal("deliberate backdrop click exited screensaver")
	}
	if got := activeScreensaverPellets(a); got <= before {
		t.Fatalf("backdrop click did not drop food: pellets %d -> %d", before, got)
	}

	// Esc is the only key that leaves.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.shell().Screensaver.Open {
		t.Fatal("Esc did not exit screensaver")
	}
}
