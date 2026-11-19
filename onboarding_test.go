package main

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/locales"
)

func imageDiffCount(a, b image.Image) int {
	if a == nil || b == nil {
		return -1
	}
	ab, bb := a.Bounds(), b.Bounds()
	if ab != bb {
		return -1
	}
	if ar, ok := a.(*image.RGBA); ok {
		if br, ok := b.(*image.RGBA); ok && len(ar.Pix) == len(br.Pix) {
			diffs := 0
			for i := 0; i < len(ar.Pix); i += 4 {
				if ar.Pix[i] != br.Pix[i] || ar.Pix[i+1] != br.Pix[i+1] || ar.Pix[i+2] != br.Pix[i+2] || ar.Pix[i+3] != br.Pix[i+3] {
					diffs++
				}
			}
			return diffs
		}
	}
	diffs := 0
	for y := ab.Min.Y; y < ab.Max.Y; y++ {
		for x := ab.Min.X; x < ab.Max.X; x++ {
			r1, g1, b1, a1 := a.At(x, y).RGBA()
			r2, g2, b2, a2 := b.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				diffs++
			}
		}
	}
	return diffs
}

func TestOnboardingFirstLaunchAndPersistence(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)
	t.Setenv("KONG_SKIP_ONBOARDING", "")
	t.Setenv("KONG_OPEN_ONBOARDING", "")
	t.Setenv("KONG_ONBOARDING_STEP", "")

	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	if a.prefs.Interface.OnboardingCompleted {
		t.Fatal("fresh app unexpectedly marked onboarding completed")
	}
	if a.shouldShowOnboardingOnLaunch(false) {
		t.Fatal("test build opened onboarding by default")
	}
	if !a.shouldShowOnboardingOnLaunch(true) {
		t.Fatal("release build did not open onboarding on first launch")
	}

	t.Run("skip env overrides first launch", func(t *testing.T) {
		t.Setenv("KONG_SKIP_ONBOARDING", "1")
		if a.shouldShowOnboardingOnLaunch(true) {
			t.Fatal("KONG_SKIP_ONBOARDING=1 should suppress launch onboarding")
		}
	})

	t.Setenv("KONG_OPEN_ONBOARDING", "1")
	if !a.shouldShowOnboardingOnLaunch(false) {
		t.Fatal("KONG_OPEN_ONBOARDING=1 should open onboarding in a test build")
	}
	t.Setenv("KONG_OPEN_ONBOARDING", "")

	a.prefs.Interface.Language = "en"
	a.startOnboarding(false)
	tt := newTester(t, a)

	if !tt.HasText("Meet") || !tt.HasText("Kong") {
		t.Fatal("expected Step 1 hero headline")
	}
	if !tt.HasText("Get Started") {
		t.Fatal("expected Step 1 CTA")
	}

	click(t, tt, "Get Started")
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.onboarding.step != onboardStepAppearance || !tt.HasText("Shape your surface") {
		t.Fatalf("expected Step 2 Appearance, got step=%d", a.onboarding.step)
	}

	click(t, tt, "Continue")
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.onboarding.step != onboardStepReady || !tt.HasText("Ready to build") {
		t.Fatalf("expected Step 3 Ready, got step=%d", a.onboarding.step)
	}
	if !tt.HasText("Choose Folder…") || !tt.HasText("⌘K") || !tt.HasText("⌘/") {
		t.Fatal("expected Step 3 project folder action and keyboard shortcut chips")
	}

	click(t, tt, "Enter Kong")
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if a.onboarding.open {
		t.Fatal("onboarding still open after clicking Enter Kong")
	}
	if !a.prefs.Interface.OnboardingCompleted {
		t.Fatal("onboardingCompleted preference was not set")
	}

	// Reload preferences from disk and confirm onboarding does not auto-open again.
	b := newApp()
	if err := b.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	if !b.prefs.Interface.OnboardingCompleted {
		t.Fatal("onboardingCompleted did not persist to disk")
	}
	if b.shouldShowOnboardingOnLaunch(true) {
		t.Fatal("completed onboarding should not auto-open on subsequent launch")
	}

	t.Setenv("KONG_OPEN_ONBOARDING", "1")
	if !b.shouldShowOnboardingOnLaunch(false) {
		t.Fatal("KONG_OPEN_ONBOARDING=1 should force launch onboarding")
	}
}

func TestOnboardingStepFlowLiveControlsAndI18n(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.startOnboarding(false)
	tt := newTester(t, a)

	// Menu action check in English & Simplified Chinese.
	enMenu := a.applicationMenu().ItemByID("welcome-guide")
	if enMenu == nil || enMenu.Click == nil || enMenu.Label != locales.In("en").MenuWelcomeGuide() {
		t.Fatalf("unexpected en welcome-guide menu item: %+v", enMenu)
	}

	a.setLanguage("zh-Hans")
	tt.Frame()
	zh := locales.In("zh-Hans")
	if !tt.HasText(zh.OnboardingHeroPrefix()) || !tt.HasText(zh.OnboardingGetStarted()) || !tt.HasText(zh.OnboardingStepProgress(1, 3)) {
		t.Fatal("expected live Simplified Chinese onboarding translation")
	}
	zhMenu := a.applicationMenu().ItemByID("welcome-guide")
	if zhMenu == nil || zhMenu.Label != zh.MenuWelcomeGuide() {
		t.Fatalf("expected localized zh-Hans menu item %q, got %+v", zh.MenuWelcomeGuide(), zhMenu)
	}

	// Switch back to English and test keyboard navigation before focusing segmented controls.
	a.setLanguage("en")
	tt.Frame()
	tt.Key(0, ui.KeyRight)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.onboarding.step != onboardStepAppearance {
		t.Fatalf("KeyRight failed to advance to step 1, got %d", a.onboarding.step)
	}
	tt.Key(0, ui.KeyLeft)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.onboarding.step != onboardStepWelcome {
		t.Fatalf("KeyLeft failed to return to step 0, got %d", a.onboarding.step)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.onboarding.step != onboardStepAppearance {
		t.Fatalf("KeyEnter failed to advance to step 1, got %d", a.onboarding.step)
	}

	// Exercise live Scheme, Material, and Motion controls on Step 2.
	click(t, tt, "Light")
	if a.prefs.Interface.Scheme != 1 {
		t.Fatalf("Scheme Light not applied, got %d", a.prefs.Interface.Scheme)
	}
	click(t, tt, "Dark")
	if a.prefs.Interface.Scheme != 2 {
		t.Fatalf("Scheme Dark not applied, got %d", a.prefs.Interface.Scheme)
	}
	click(t, tt, "Classic")
	if a.material != 1 {
		t.Fatalf("Material Classic not applied, got %d", a.material)
	}
	click(t, tt, "Glass")
	if a.material != 0 {
		t.Fatalf("Material Glass not applied, got %d", a.material)
	}
	click(t, tt, "Natural")
	if motionMode(a.motion) != motionNatural {
		t.Fatalf("Motion Natural not applied, got %d", a.motion)
	}
	click(t, tt, "Snappy")
	if motionMode(a.motion) != motionSnappy {
		t.Fatalf("Motion Snappy not applied, got %d", a.motion)
	}
	a.motion = int(motionOff)

	// Back button and step dot jump.
	click(t, tt, "Back")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.onboarding.step != onboardStepWelcome {
		t.Fatalf("Back button failed to return to step 0, got %d", a.onboarding.step)
	}
	click(t, tt, "Step 3 of 3")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.onboarding.step != onboardStepReady {
		t.Fatalf("Step dot click failed to jump to step 2, got %d", a.onboarding.step)
	}

	// Project folder state and compact layout check in both languages.
	a.agent.daemonLoaded = true
	a.agent.daemon.CodexPath = "/usr/local/bin/codex"
	a.agent.daemon.Account.SignedIn = true
	a.server.connected = true
	a.agent.index.Projects = []agentsvc.Project{{
		ID:       "proj-demo",
		Name:     "DemoProject",
		RootPath: "/Users/example/DemoProject",
	}}
	a.agent.selectedProjectID = "proj-demo"
	tt.SetSize(720, 480)
	tt.Frame()
	if !tt.HasText("DemoProject") || !tt.HasText("Add Folder…") || !tt.HasText("Codex CLI ready") {
		t.Fatal("missing linked project or environment readiness text in compact layout")
	}
	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText(zh.OnboardingProjectAddAnother()) || !tt.HasText(zh.OnboardingCodexReady()) {
		t.Fatal("missing zh-Hans text in compact Step 3 layout")
	}
	a.setLanguage("en")
	tt.SetSize(1100, 760)
	tt.Frame()

	// Skip exits onboarding completely.
	click(t, tt, "Skip")
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if a.onboarding.open {
		t.Fatal("expected Skip to close onboarding")
	}

	// Entry point 1: Quick Switcher (Cmd+K) -> Open Welcome Guide.
	tt.Key(ui.Super, ui.KeyK)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	tt.Type("Welcome")
	tt.Frame()
	click(t, tt, "Open Welcome Guide")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if !a.onboarding.open || !a.onboarding.replay {
		t.Fatalf("expected Quick Switcher to reopen onboarding in replay mode, open=%v replay=%v", a.onboarding.open, a.onboarding.replay)
	}
	if !tt.HasText("Close") {
		t.Fatal("expected replay mode top action label to be Close")
	}

	// Escape closes replay onboarding cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.onboarding.open {
		t.Fatal("Escape should close replay onboarding")
	}

	// Entry point 2: Settings -> Interface -> Open Welcome guide.
	st := testpreview.NewTester(t, a.settingsView, 893, 572)
	click(t, st, "Interface")
	st.Scroll(750, 300, 0, 1600)
	st.Frame()
	click(t, st, "Open")
	if !a.onboarding.open || !a.onboarding.replay {
		t.Fatal("Settings -> Interface -> Open did not reopen onboarding")
	}

	// KONG_ONBOARDING_STEP env override.
	t.Setenv("KONG_ONBOARDING_STEP", "1")
	a.startOnboarding(false)
	if a.onboarding.step != onboardStepAppearance {
		t.Fatalf("expected KONG_ONBOARDING_STEP=1 to select step 1, got %d", a.onboarding.step)
	}
}

func TestOnboardingFluidMotionAndReducedMotion(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.motion = int(motionSnappy)
	a.startOnboarding(false)
	tt := newTester(t, a)
	tt.SetDark(true)
	tt.Frame()

	// 1. Dynamic square-matrix nebula animates continuously under Snappy motion.
	img0 := tt.Image()
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	img1 := tt.Image()
	if diff := imageDiffCount(img0, img1); diff <= 100 {
		t.Fatalf("expected animated fluid canvas to evolve over 240ms, diff pixels=%d", diff)
	}

	// 2. Interactive pointer press ripple triggers wave disturbance cleanly.
	tt.Press(550, 380)
	tt.Release(550, 380)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if a.onboarding.fluid.waveHead == 0 {
		t.Fatal("expected pointer press to emit fluid wave")
	}

	// 3. Step change emits center wave + smooth transition animation, then settles.
	click(t, tt, "Get Started")
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.onboarding.step != onboardStepAppearance {
		t.Fatalf("expected step to settle at Appearance, got %d", a.onboarding.step)
	}

	// 4. Exit fade/scale overlay retargets cleanly, then reaches 0.
	click(t, tt, "Skip")
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	if a.onboarding.open {
		t.Fatal("onboarding remained open after Skip")
	}

	// 5. Animation Style: Off strictly freezes pixel matrix & uses instant Jump transitions.
	a.motion = int(motionOff)
	a.reopenOnboarding()
	tt.Frame()
	off0 := tt.Image()
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	off1 := tt.Image()
	if diff := imageDiffCount(off0, off1); diff != 0 {
		t.Fatalf("expected zero frame drift under Animation Style: Off, got %d changed pixels", diff)
	}
	click(t, tt, "Get Started")
	// No Advance() needed: Jump settles step immediately.
	if a.onboarding.step != onboardStepAppearance {
		t.Fatalf("expected instant transition under MotionOff, got step %d", a.onboarding.step)
	}

	// 6. OS ReduceMotion also freezes fluid matrix & uses instant Jump transitions.
	a.motion = int(motionSnappy)
	a.startOnboarding(false)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	red0 := tt.Image()
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	red1 := tt.Image()
	if diff := imageDiffCount(red0, red1); diff != 0 {
		t.Fatalf("expected zero frame drift under ReduceMotion, got %d changed pixels", diff)
	}
	// 7. Hidden window freezes onboarding fluid flowTime cleanly and resumes on show.
	a.motion = int(motionSnappy)
	a.startOnboarding(false)
	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	ftBeforeHide := a.onboarding.fluid.flowTime
	tt.SetWindowHidden(true)
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if a.onboarding.fluid.flowTime != ftBeforeHide {
		t.Fatalf("expected hidden onboarding window to pause flowTime at %v, got %v", ftBeforeHide, a.onboarding.fluid.flowTime)
	}
	tt.SetWindowHidden(false)
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if a.onboarding.fluid.flowTime <= ftBeforeHide {
		t.Fatalf("expected restored onboarding window to resume flowTime after %v, got %v", ftBeforeHide, a.onboarding.fluid.flowTime)
	}
}

func TestOnboardingDirectOpenFolderAndStart(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.startOnboarding(false)
	a.setOnboardingStep(onboardStepReady, time.Time{})
	tt := newTester(t, a)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	if !tt.HasText("Open Folder & Start…") {
		t.Fatalf("expected Open Folder & Start button on Step 3 when unlinked: %v", tt.Texts())
	}

	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText("打开文件夹并开始…") {
		t.Fatalf("expected zh-Hans 打开文件夹并开始… on Step 3: %v", tt.Texts())
	}
	a.setLanguage("en")
	tt.Frame()

	// Canceling folder picker stays on Step 3 cleanly.
	a.onboarding.pickDirOverride = func() (string, bool) { return "", false }
	click(t, tt, "Open Folder & Start…")
	tt.Frame()
	if !a.onboarding.open || len(a.agent.index.Projects) != 0 {
		t.Fatalf("canceled picker should leave onboarding open with 0 projects: open=%v projects=%d", a.onboarding.open, len(a.agent.index.Projects))
	}

	// Picking a real folder links the project, binds pane, and completes onboarding.
	projDir := t.TempDir()
	wantRoot, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		wantRoot = projDir
	}
	a.onboarding.pickDirOverride = func() (string, bool) { return projDir, true }
	click(t, tt, "Open Folder & Start…")
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.onboarding.open {
		t.Fatal("expected onboarding to complete after direct folder selection")
	}
	if !a.prefs.Interface.OnboardingCompleted {
		t.Fatal("expected OnboardingCompleted to persist after direct folder selection")
	}
	if len(a.agent.index.Projects) != 1 || a.agent.index.Projects[0].RootPath != wantRoot {
		t.Fatalf("expected chosen project %q to be linked, got %+v", wantRoot, a.agent.index.Projects)
	}

	// Reopening once a project is already linked omits Open Folder & Start….
	a.reopenOnboarding()
	a.setOnboardingStep(onboardStepReady, time.Time{})
	tt.Frame()
	if tt.HasText("Open Folder & Start…") {
		t.Fatal("expected Open Folder & Start… hidden once a project is already linked")
	}
}

func TestOnboardingRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.startOnboarding(false)

	tt := testpreview.NewTester(t, a.view, 1357, 862)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(220 * time.Millisecond)

	save := func(name string) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	save("onboarding-step1-dark-en")

	a.setLanguage("zh-Hans")
	save("onboarding-step1-dark-zh")

	a.setLanguage("en")
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	save("onboarding-step1-light-en")

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	a.setOnboardingStep(onboardStepAppearance, time.Time{})
	tt.Frame()
	tt.Advance(280 * time.Millisecond)
	save("onboarding-step2-appearance-dark")

	a.agent.daemonLoaded = true
	a.agent.daemon.CodexPath = "/usr/local/bin/codex"
	a.agent.daemon.Account.SignedIn = true
	a.server.connected = true
	a.agent.index.Projects = []agentsvc.Project{{
		ID:       "proj-kong",
		Name:     "Kong",
		RootPath: "/Users/example/Kong",
	}}
	a.agent.selectedProjectID = "proj-kong"
	a.setOnboardingStep(onboardStepReady, time.Time{})
	tt.Frame()
	tt.Advance(280 * time.Millisecond)
	save("onboarding-step3-ready-dark")

	a.setOnboardingStep(onboardStepWelcome, time.Time{})
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	save("onboarding-step1-reduced-motion-dark")

	a2 := newApp()
	a2.prefs.Interface.Language = "en"
	a2.prefs.Interface.Scheme = 1
	a2.startOnboarding(false)
	a2.setOnboardingStep(onboardStepReady, time.Time{})
	tt2 := testpreview.NewTester(t, a2.view, 1357, 862)
	tt2.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt2.SetDark(false)
	tt2.Frame()
	tt2.Advance(240 * time.Millisecond)
	tt2.Frame()
	f2, err := os.Create(filepath.Join(dir, "onboarding-step3-ready-light-en.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	if err := png.Encode(f2, tt2.Image()); err != nil {
		t.Fatal(err)
	}
}
