package main

import (
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func stubMetalHUDLoaded(t *testing.T, loaded bool) {
	t.Helper()
	previous := metalHUDLoadedHook
	metalHUDLoadedHook = func() bool { return loaded }
	t.Cleanup(func() { metalHUDLoadedHook = previous })
}

func stubMetalHUDSupported(t *testing.T, supported bool) {
	t.Helper()
	previous := metalHUDSupportedHook
	metalHUDSupportedHook = func() bool { return supported }
	t.Cleanup(func() { metalHUDSupportedHook = previous })
}

func TestMetalHUDDefaultsOffAndConfigMeta(t *testing.T) {
	if prefs.Default().Developer.MetalHUD {
		t.Fatal("the Metal performance HUD must default off")
	}
	meta, ok := prefs.DefaultConfigMetaRegistry.Describe("developer.metalHUD")
	if !ok {
		t.Fatal("developer.metalHUD has no metadata")
	}
	if meta.Category != "labs" {
		t.Fatalf("developer.metalHUD category = %q, want labs", meta.Category)
	}
	if !meta.Explicit {
		t.Fatal("developer.metalHUD should have explicit metadata")
	}
	for _, query := range []string{"fps", "frame rate", "帧率", "性能浮层"} {
		found := false
		for _, result := range prefs.DefaultConfigMetaRegistry.Search(query, 10) {
			if result.Key == "developer.metalHUD" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("searching %q does not find developer.metalHUD", query)
		}
	}
}

func TestMetalHUDWantedStates(t *testing.T) {
	stubMetalHUDSupported(t, true)
	a := newApp()
	stubMetalHUDLoaded(t, false)
	if a.metalHUDWanted() {
		t.Fatal("no window state asks for the HUD while it is off and unattached")
	}
	a.prefs.Developer.MetalHUD = true
	if !a.metalHUDWanted() {
		t.Fatal("the HUD preference should enable Kong's performance overlay")
	}
	a.prefs.Developer.MetalHUD = false
	stubMetalHUDLoaded(t, true)
	if !a.metalHUDWanted() {
		t.Fatal("an externally attached system HUD must be suppressed on windows")
	}
	if !a.metalHUDActiveInProcess() {
		t.Fatal("an attached system HUD should be detected in the process")
	}
}

func TestMetalHUDWorksOnParavirtualGPUAndNeverInjectsSystemHUD(t *testing.T) {
	for _, model := range []string{"VirtualMac2,1", "MacBookPro18,3", "Macmini9,1", ""} {
		if !metalHUDSupportsModel(model) {
			t.Fatalf("metalHUDSupportsModel(%q) = false, want true for self-rendered HUD", model)
		}
	}

	if metalHUDLaunchEnabled(true) {
		t.Fatal("Kong must never enable Apple's libMTLHud launch environment")
	}
	env := withMetalHUDLaunchEnv([]string{"MTL_HUD_ENABLED=1"}, true)
	for _, entry := range env {
		if entry == "MTL_HUD_ENABLED=1" {
			t.Fatalf("launch environment enabled system Metal HUD: %v", env)
		}
	}
}

func TestMetalHUDLaunchEnvAlwaysDisablesSystemHUD(t *testing.T) {
	a := newApp()
	t.Setenv("MTL_HUD_ENABLED", "1")
	if a.metalHUDMainWindowWanted() {
		t.Fatal("an inherited environment must not override the off setting")
	}
	a.prefs.Developer.MetalHUD = true
	if !a.metalHUDMainWindowWanted() {
		t.Fatal("the setting should place the HUD on the main window")
	}

	for _, enabled := range []bool{false, true} {
		env := withMetalHUDLaunchEnv(
			[]string{
				"A=1",
				"MTL_HUD_ENABLED=1",
				"MTL_HUD_DISABLE_MENU_BAR=0",
				"MTL_HUD_ELEMENTS=fps",
				"MTL_HUD_SCALE=0.5",
				"MTL_HUD_OPACITY=0.5",
				"B=2",
			},
			enabled,
		)
		hudValues := 0
		menuValues := 0
		for _, entry := range env {
			if strings.HasPrefix(entry, "MTL_HUD_ENABLED=") {
				hudValues++
				if entry != "MTL_HUD_ENABLED=0" {
					t.Fatalf("HUD launch value = %q, want MTL_HUD_ENABLED=0: %v", entry, env)
				}
			}
			if strings.HasPrefix(entry, "MTL_HUD_DISABLE_MENU_BAR=") {
				menuValues++
				if entry != "MTL_HUD_DISABLE_MENU_BAR=1" {
					t.Fatalf("HUD menu bar value = %q: %v", entry, env)
				}
			}
			if strings.HasPrefix(entry, "MTL_HUD_ELEMENTS=") ||
				strings.HasPrefix(entry, "MTL_HUD_SCALE=") ||
				strings.HasPrefix(entry, "MTL_HUD_OPACITY=") {
				t.Fatalf("launch environment leaked libMTLHud variables: %v", env)
			}
		}
		if hudValues != 1 || menuValues != 1 {
			t.Fatalf("HUD launch environment should contain one of each flag: %v", env)
		}
	}
}

func TestMetalHUDLaunchEnvironmentIsNotForcedIntoEveryBundle(t *testing.T) {
	script, err := os.ReadFile("script/build-creation-bundle.sh")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(script), `environment["MTL_HUD_ENABLED"]`) {
		t.Fatal("the bundle must not enable the Metal HUD for every launch")
	}
	host, err := os.ReadFile("cmd/kong-host/src/main.m")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(host), "applyMetalHUDLaunchEnvironment(!isCLI") {
		t.Fatal("kong-host must not inject MTL_HUD_ENABLED=1 now that Kong draws its own overlay")
	}
	if !strings.Contains(string(host), "applyMetalHUDLaunchEnvironment(NO)") {
		t.Fatal("kong-host must explicitly clear MTL_HUD_ENABLED")
	}
}

func TestMetalHUDLayoutPreferenceAndMapping(t *testing.T) {
	if got := prefs.Default().Developer.MetalHUDLayout; got != prefs.MetalHUDLayoutStandard {
		t.Fatalf("default Metal HUD layout = %q, want standard", got)
	}
	cases := map[string]string{
		"":         prefs.MetalHUDLayoutStandard,
		"standard": prefs.MetalHUDLayoutStandard,
		"FPS":      prefs.MetalHUDLayoutFPS,
		" fps ":    prefs.MetalHUDLayoutFPS,
		"rich":     prefs.MetalHUDLayoutStandard,
	}
	for input, want := range cases {
		if got := prefs.NormalizeMetalHUDLayout(input); got != want {
			t.Fatalf("prefs.NormalizeMetalHUDLayout(%q) = %q, want %q", input, got, want)
		}
	}
	if metalHUDLayoutSegment(prefs.MetalHUDLayoutFPS) != 0 || metalHUDLayoutSegment(prefs.MetalHUDLayoutStandard) != 1 {
		t.Fatal("the settings control should list the FPS-only layout first")
	}
	if metalHUDLayoutFromSegment(0) != prefs.MetalHUDLayoutFPS || metalHUDLayoutFromSegment(1) != prefs.MetalHUDLayoutStandard {
		t.Fatal("segment mapping does not round-trip the layout")
	}

	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	p := prefs.Default()
	p.Developer.MetalHUDLayout = "FPS"
	p.Developer.MetalHUDScale = 42
	if err := writePreferences(prefsPath, p); err != nil {
		t.Fatal(err)
	}
	loaded, err := readPreferences(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Developer.MetalHUDLayout != prefs.MetalHUDLayoutFPS {
		t.Fatalf("persisted layout = %q, want fps", loaded.Developer.MetalHUDLayout)
	}
	if loaded.Developer.MetalHUDScale != 42 {
		t.Fatalf("persisted scale = %d, want 42", loaded.Developer.MetalHUDScale)
	}
}

func TestMetalHUDLabsSwitchAppliesLiveWithoutRestart(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)
	stubMetalHUDSupported(t, true)
	stubMetalHUDLoaded(t, false)

	var relaunches int
	previousRelaunch := clientRelaunchHook
	clientRelaunchHook = func(clientRelaunchPlan) error {
		relaunches++
		return nil
	}
	t.Cleanup(func() { clientRelaunchHook = previousRelaunch })

	gw := newFakeGateway("host:metal-hud")
	a := newApp()
	a.agent.stateDir = t.TempDir()
	a.setTestGateway(gw)
	a.persistSettings = true
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.material = 1
	a.motion = int(kit.MotionOff)

	tt := testpreview.NewTester(t, a.settingsView, 900, 1200)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	click(t, tt, "System & Creation")
	a.settings.NavigateSubpage("system_advanced")
	tt.Frame()

	if !tt.HasText("Metal performance HUD") {
		t.Fatalf("the Labs page does not offer the Metal performance HUD: %q", tt.Texts())
	}
	sw, ok := tt.AccessByRole(ui.RoleSwitch, "Metal performance HUD")
	if !ok || sw.Checked {
		t.Fatalf("Metal performance HUD switch should default off, got ok=%v checked=%v", ok, sw.Checked)
	}

	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	if !a.prefs.Developer.MetalHUD {
		t.Fatal("clicking the switch did not turn the Metal HUD on")
	}
	if !a.metalPerf.metalHUDMainEnabled || a.metalPerf.metalHUDAppliedLayout != prefs.MetalHUDLayoutStandard {
		t.Fatalf("the HUD state did not attach the default layout: enabled=%v layout=%q", a.metalPerf.metalHUDMainEnabled, a.metalPerf.metalHUDAppliedLayout)
	}
	if relaunches != 0 {
		t.Fatalf("Kong's self-rendered HUD must apply live without relaunch, got %d", relaunches)
	}
	if gw.bootstrap.MeshProfile == nil || !gw.bootstrap.MeshProfile.Developer.MetalHUD {
		t.Fatalf("the Metal HUD preference did not persist to MeshProfile: %+v", gw.bootstrap.MeshProfile)
	}
	if _, err := os.Stat(prefsPath); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}
	if !tt.HasText("Overlay content") || !tt.HasText("FPS only") || !tt.HasText("Full") {
		t.Fatalf("the Labs page does not offer the HUD content choice: %q", tt.Texts())
	}

	click(t, tt, "FPS only")
	tt.Frame()
	if got := a.prefs.Developer.MetalHUDLayout; got != prefs.MetalHUDLayoutFPS {
		t.Fatalf("choosing FPS only left the layout at %q", got)
	}
	if a.metalPerf.metalHUDAppliedLayout != prefs.MetalHUDLayoutFPS {
		t.Fatalf("FPS only should apply immediately, got layout %q", a.metalPerf.metalHUDAppliedLayout)
	}
	if a.metalHUDLayoutRestartPending() {
		t.Fatal("switching from Full to FPS only should not require a relaunch")
	}
	if tt.HasText("Restart to apply this layout") || tt.HasText("Relaunch now") {
		t.Fatalf("unexpected relaunch prompt for live HUD: %q", tt.Texts())
	}
	if gw.bootstrap.MeshProfile == nil || gw.bootstrap.MeshProfile.Developer.MetalHUDLayout != prefs.MetalHUDLayoutFPS {
		t.Fatalf("the HUD layout did not persist to MeshProfile: %+v", gw.bootstrap.MeshProfile)
	}

	a.prefs.Interface.Language = "zh-Hans"
	a.preferencesChanged()
	tt.Frame()
	if !tt.HasText("浮层内容") || !tt.HasText("仅 FPS") || !tt.HasText("完整") {
		t.Fatalf("the Chinese HUD content choice is missing: %q", tt.Texts())
	}
	if tt.HasText("切换布局需要重启客户端") || tt.HasText("立即重启") {
		t.Fatalf("unexpected Chinese relaunch prompt for live HUD: %q", tt.Texts())
	}
}

func TestMetalDebugHUDOverlayRendersAlignedCard(t *testing.T) {
	stubMetalHUDSupported(t, true)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.material = 1
	a.motion = int(kit.MotionOff)

	tt := newTester(t, a)
	tt.Frame()
	if tt.HasText("GPU time") || tt.HasText("Slow / Dropped") {
		t.Fatalf("metal-debug-hud should be hidden when disabled, got texts=%v", tt.Texts())
	}

	// Enable Full layout -> 218pt aligned card with GPU/CPU/Frames metrics.
	a.prefs.Developer.MetalHUD = true
	a.prefs.Developer.MetalHUDLayout = prefs.MetalHUDLayoutStandard
	tt.Frame()
	tt.Frame()
	for _, want := range []string{"GPU time", "CPU time", "Frame interval", "Frames", "Slow / Dropped"} {
		if !tt.HasText(want) {
			t.Fatalf("standard metal-debug-hud missing %q: %v", want, tt.Texts())
		}
	}
	gpuLbl, ok := tt.Find("GPU time")
	if !ok || gpuLbl.W <= 0 {
		t.Fatalf("missing GPU time bounds: ok=%v rect=%+v", ok, gpuLbl)
	}
	backendLbl, ok := tt.Find("Software")
	if !ok || backendLbl.W <= 0 {
		t.Fatalf("missing Software backend bounds: ok=%v rect=%+v", ok, backendLbl)
	}
	if backendLbl.X < 850 {
		t.Fatalf("expected HUD card anchored near right edge, got backendLbl=%+v", backendLbl)
	}
	wantTop := metalHUDTopOffset(defaultTitleBarHeight, kit.Metrics(false).PaneHeaderHeight, false)
	if backendLbl.Y < wantTop {
		t.Fatalf("expected HUD card below top-right action bars (Y >= %.1f), got backendLbl=%+v", wantTop, backendLbl)
	}

	// Switch live to zh-Hans -> localized labels update immediately.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	for _, want := range []string{"GPU 耗时", "CPU 耗时", "帧间隔", "总帧数", "慢帧 / 丢帧"} {
		if !tt.HasText(want) {
			t.Fatalf("zh-Hans metal-debug-hud missing %q: %v", want, tt.Texts())
		}
	}
	saveHUDRender := func(name string) {
		if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
			if err := os.MkdirAll(dir, 0o755); err == nil {
				if f, err := os.Create(filepath.Join(dir, name)); err == nil {
					_ = png.Encode(f, tt.Image())
					_ = f.Close()
				}
			}
		}
	}
	saveHUDRender("metal-hud-full-zh.png")

	// Switch live to FPS only -> compact card without the detailed rows.
	a.prefs.Developer.MetalHUDLayout = prefs.MetalHUDLayoutFPS
	tt.Frame()
	if tt.HasText("GPU 耗时") || tt.HasText("总帧数") {
		t.Fatalf("FPS-only card should omit detailed rows: %v", tt.Texts())
	}
	if !tt.HasText("软件渲染") {
		t.Fatalf("FPS-only card missing backend label in zh-Hans: %v", tt.Texts())
	}
	saveHUDRender("metal-hud-fps-zh.png")
}

func TestMetalHUDClearsRightPanelSideChatActions(t *testing.T) {
	stubMetalHUDSupported(t, true)
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.prefs.Developer.MetalHUD = true
	a.prefs.Developer.MetalHUDLayout = prefs.MetalHUDLayoutFPS
	a.setTestAgentService(h.svc)

	proj, snap, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	parent, snap, err := h.svc.CreateSession(proj.ID, "主会话", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "侧聊"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == side.ID {
			snap.Sessions[i].EnsureSideChatState().CompletedTurnID = "done-1"
		}
	}
	a.applyAgentIndex(snap)

	wl := a.ensureLayout()
	parentBlock := wl.Blocks[wl.activeWindow().FocusedBlockID]
	parentBlock.SessionID = parent.ID
	if id := a.agentOpenSideChatPane(side.ID, parentBlock.ID); id == "" {
		t.Fatal("side chat did not open in Right Panel")
	}

	tt := testpreview.NewTester(t, a.view, 1200, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	tt.Frame()

	tx := a.msg()
	hudLbl, ok := tt.Find(tx.MetalHudSoftwareBackend())
	if !ok {
		t.Fatalf("missing Metal HUD pill: %v", tt.Texts())
	}
	for _, label := range []string{tx.AgentSideChatPromote(), tx.AgentSideChatBringBack(), tx.AgentSideChatDelete()} {
		btn, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("missing side chat action button %q", label)
		}
		if btn.Bounds.Y+btn.Bounds.H > hudLbl.Y-6 {
			t.Fatalf("Metal HUD overlaps side chat button %q: btn=%+v hud=%+v", label, btn.Bounds, hudLbl)
		}
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "side-chat-with-metal-hud.png", tt)
	}
}

func TestMetalHUDSlotSwitchNeverEnablesSystemHUD(t *testing.T) {
	stubMetalHUDLoaded(t, false)

	var plan *creationSwitchPlan
	previousHook := creationSlotSwitchHook
	creationSlotSwitchHook = func(p creationSwitchPlan) error {
		plan = &p
		return nil
	}
	t.Cleanup(func() { creationSlotSwitchHook = previousHook })

	a := newApp()
	a.agent.stateDir = t.TempDir()
	a.prefs.Developer.MetalHUD = true
	if err := a.switchCreationSlot(kongproto.SlotA, "build-hud", "test", false); err != nil {
		t.Fatal(err)
	}
	if plan == nil {
		t.Fatal("slot switch did not produce a respawn plan")
	}
	for _, entry := range plan.Env {
		if entry == "MTL_HUD_ENABLED=0" {
			return
		}
	}
	t.Fatalf("slot switch did not force MTL_HUD_ENABLED=0: %v", plan.Env)
}

// metalHUDSupportsModel reports whether a hardware model supports Kong's
// self-rendered Metal performance HUD (all desktop models).
func metalHUDSupportsModel(string) bool {
	return true
}

// metalHUDLaunchEnabled always returns false: Kong no longer injects Apple's
// MTL_HUD_ENABLED=1 system overlay library into launched processes.
func metalHUDLaunchEnabled(bool) bool {
	return false
}

// metalHUDLayoutRestartPending always returns false because layout transitions
// apply live in Kong's own overlay without relaunching.
func (a *app) metalHUDLayoutRestartPending() bool {
	return false
}
