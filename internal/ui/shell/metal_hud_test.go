package shell

import (
	"strings"
	"testing"

	"kong/internal/client/prefs"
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

func TestMetalHUDWantedStatesAndUnsupportedHost(t *testing.T) {
	stubMetalHUDSupported(t, true)
	stubMetalHUDLoaded(t, false)
	h := newFakeHost()
	ctrl := New(h)

	if ctrl.MetalHUDWanted() {
		t.Fatal("no window state asks for the HUD while it is off and unattached")
	}
	h.prefs.Developer.MetalHUD = true
	if !ctrl.MetalHUDWanted() {
		t.Fatal("the HUD preference should enable Kong's performance overlay")
	}
	h.prefs.Developer.MetalHUD = false
	stubMetalHUDLoaded(t, true)
	if !ctrl.MetalHUDWanted() {
		t.Fatal("an externally attached system HUD must be suppressed on windows")
	}
	if !ctrl.MetalHUDActiveInProcess() {
		t.Fatal("an attached system HUD should be detected in the process")
	}

	stubMetalHUDSupported(t, false)
	stubMetalHUDLoaded(t, false)
	h.prefs.Developer.MetalHUD = true
	if ctrl.MetalHUDWanted() {
		t.Fatal("unsupported host without injected libMTLHud must not want HUD")
	}
}

func TestMetalHUDLaunchEnvAlwaysDisablesSystemHUD(t *testing.T) {
	h := newFakeHost()
	ctrl := New(h)
	t.Setenv("MTL_HUD_ENABLED", "1")
	if ctrl.MetalHUDMainWindowWanted() {
		t.Fatal("an inherited environment must not override the off setting")
	}
	h.prefs.Developer.MetalHUD = true
	if !ctrl.MetalHUDMainWindowWanted() {
		t.Fatal("the setting should place the HUD on the main window")
	}

	for _, enabled := range []bool{false, true} {
		env := WithMetalHUDLaunchEnv(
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
		hudValues, menuValues := 0, 0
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

func TestMetalHUDLayoutMappingAndMainState(t *testing.T) {
	if MetalHUDLayoutSegment(prefs.MetalHUDLayoutFPS) != 0 || MetalHUDLayoutSegment(prefs.MetalHUDLayoutStandard) != 1 {
		t.Fatal("the settings control should list the FPS-only layout first")
	}
	if MetalHUDLayoutFromSegment(0) != prefs.MetalHUDLayoutFPS || MetalHUDLayoutFromSegment(1) != prefs.MetalHUDLayoutStandard {
		t.Fatal("segment mapping does not round-trip the layout")
	}

	h := newFakeHost()
	ctrl := New(h)
	ctrl.resolveMetalHUDMainState()
	if ctrl.MetalHUD.MainEnabled || ctrl.MetalHUD.AppliedLayout != prefs.MetalHUDLayoutStandard {
		t.Fatalf("unexpected initial state: enabled=%v layout=%q", ctrl.MetalHUD.MainEnabled, ctrl.MetalHUD.AppliedLayout)
	}

	h.prefs.Developer.MetalHUD = true
	h.prefs.Developer.MetalHUDLayout = "fps"
	ctrl.resolveMetalHUDMainState()
	if !ctrl.MetalHUD.MainEnabled || ctrl.MetalHUD.AppliedLayout != prefs.MetalHUDLayoutFPS {
		t.Fatalf("expected enabled fps state, got enabled=%v layout=%q", ctrl.MetalHUD.MainEnabled, ctrl.MetalHUD.AppliedLayout)
	}
}
