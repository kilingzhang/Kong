package main

import (
	"image"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/locales"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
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

func checkOnboardingLaunch(a *app, showByDefault bool) bool {
	s := a.shell()
	s.Onboarding.Open = false
	s.Onboarding.PromptChecked = false
	s.MaybeOpenOnboardingAfterBootstrap(showByDefault)
	return s.Onboarding.Open
}

func TestOnboardingFirstLaunchAndPersistence(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)
	t.Setenv("KONG_SKIP_ONBOARDING", "")
	t.Setenv("KONG_OPEN_ONBOARDING", "")
	t.Setenv("KONG_ONBOARDING_STEP", "")

	gw := newFakeGateway("host:onboarding-persist")
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setTestGateway(gw)
	if a.prefs.Interface.OnboardingCompleted {
		t.Fatal("fresh app unexpectedly marked onboarding completed")
	}
	if checkOnboardingLaunch(a, false) {
		t.Fatal("test build opened onboarding by default")
	}
	if !checkOnboardingLaunch(a, true) {
		t.Fatal("release build did not open onboarding on first launch")
	}

	t.Run("skip env overrides first launch", func(t *testing.T) {
		t.Setenv("KONG_SKIP_ONBOARDING", "1")
		if checkOnboardingLaunch(a, true) {
			t.Fatal("KONG_SKIP_ONBOARDING=1 should suppress launch onboarding")
		}
	})

	t.Setenv("KONG_OPEN_ONBOARDING", "1")
	if !checkOnboardingLaunch(a, false) {
		t.Fatal("KONG_OPEN_ONBOARDING=1 should open onboarding in a test build")
	}
	t.Setenv("KONG_OPEN_ONBOARDING", "")
	a.shell().Onboarding.Open = false
	a.shell().Onboarding.PromptChecked = false

	a.prefs.Interface.Language = "en"
	a.shell().StartOnboarding(false)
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
	if a.shell().Onboarding.Step != shellui.OnboardStepAppearance || !tt.HasText("Shape your surface") {
		t.Fatalf("expected Step 2 Appearance, got step=%d", a.shell().Onboarding.Step)
	}

	click(t, tt, "Continue")
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Step != shellui.OnboardStepReady || !tt.HasText("Ready to build") {
		t.Fatalf("expected Step 3 Ready, got step=%d", a.shell().Onboarding.Step)
	}
	if !tt.HasText("Choose Folder…") || !tt.HasText("⌘K") || !tt.HasText("⌘/") {
		t.Fatal("expected Step 3 project folder action and keyboard shortcut chips")
	}

	click(t, tt, "Enter Kong")
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Open {
		t.Fatal("onboarding still open after clicking Enter Kong")
	}
	if !a.prefs.Interface.OnboardingCompleted {
		t.Fatal("onboardingCompleted preference was not set")
	}
	if gw.CallCount("config.node.set") == 0 {
		t.Fatal("desktop onboarding completion must persist via local NodeConfig (config.node.set)")
	}
	if gw.bootstrap.NodeConfig == nil || !gw.bootstrap.NodeConfig.OnboardingCompleted {
		t.Fatalf("expected local NodeConfig.OnboardingCompleted=true, got %+v", gw.bootstrap.NodeConfig)
	}
	if gw.bootstrap.MeshProfile != nil && gw.bootstrap.MeshProfile.Interface.OnboardingCompleted {
		t.Fatal("onboardingCompleted must not replicate into MeshProfile")
	}
	if _, err := os.Stat(prefsPath); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}

	// Reload preferences from server NodeConfig and confirm onboarding does not auto-open again,
	// even after a higher-revision MeshProfile arrives from another peer.
	b := newApp()
	if err := b.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	b.setTestGateway(gw)
	if !b.prefs.Interface.OnboardingCompleted {
		t.Fatal("onboardingCompleted did not persist via local NodeConfig")
	}
	if checkOnboardingLaunch(b, true) {
		t.Fatal("completed onboarding should not auto-open on subsequent launch")
	}

	remoteMP := kongproto.DefaultMeshProfile()
	remoteMP.Revision = 999
	remoteMP.OriginHostID = "host:remote-peer"
	remoteMP.Interface.SidebarWidth = 312
	remoteMP.Interface.OnboardingCompleted = false
	b.applyServerMeshProfileLive(remoteMP)
	if !b.prefs.Interface.OnboardingCompleted {
		t.Fatal("incoming peer MeshProfile unexpectedly cleared local OnboardingCompleted")
	}
	if checkOnboardingLaunch(b, true) {
		t.Fatal("local device must stay onboarded after peer MeshProfile sync")
	}

	t.Setenv("KONG_OPEN_ONBOARDING", "1")
	if !checkOnboardingLaunch(b, false) {
		t.Fatal("KONG_OPEN_ONBOARDING=1 should force launch onboarding")
	}
}

func TestOnboardingStateIsolatedPerDevice(t *testing.T) {
	t.Setenv("KONG_SKIP_ONBOARDING", "")
	t.Setenv("KONG_OPEN_ONBOARDING", "")

	// Desktop A completes onboarding -> only Desktop A's NodeConfig records it.
	gwA := newFakeGateway("host:desktop-a")
	deskA := newApp()
	_ = deskA.loadPreferences()
	deskA.setTestGateway(gwA)
	deskA.shell().StartOnboarding(false)
	deskA.shell().CompleteOnboarding()
	if gwA.bootstrap.NodeConfig == nil || !gwA.bootstrap.NodeConfig.OnboardingCompleted {
		t.Fatalf("desktop A failed to persist NodeConfig.OnboardingCompleted")
	}

	// Desktop B shares the synced MeshProfile from Desktop A, but keeps its own NodeConfig.
	gwB := newFakeGateway("host:desktop-b")
	syncedMP := *gwA.bootstrap.MeshProfile
	gwB.bootstrap.MeshProfile = &syncedMP
	deskB := newApp()
	_ = deskB.loadPreferences()
	deskB.setTestGateway(gwB)
	if deskB.prefs.Interface.OnboardingCompleted {
		t.Fatal("desktop B unexpectedly inherited OnboardingCompleted from desktop A")
	}
	if !checkOnboardingLaunch(deskB, true) {
		t.Fatal("desktop B should still show onboarding independently")
	}

	// Remote node_config_changed event from desktop B must not affect desktop A.
	deskA.gwMgr().HandleGatewaySequencedEvent(deskA.server.Gen, kongrpc.SequencedEvent{
		Type:   "node_config_changed",
		NodeID: "host:desktop-b",
		Data:   []byte(`{"version":2,"onboarding_completed":false}`),
	})
	if !deskA.prefs.Interface.OnboardingCompleted {
		t.Fatal("remote node_config_changed cleared local desktop A onboarding state")
	}

	// Mobile device connecting to completed Desktop A keeps its own independent onboarding state,
	// and completing onboarding on mobile must NOT mutate Desktop B's NodeConfig.
	mobile := false
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), &memBootstrapSecrets{})
	mob := newApp()
	mob.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	mob.gw.Mu.Lock()
	mob.gw.BootstrapStore = store
	mob.gw.Mu.Unlock()
	mob.shell().MaybeOpenOnboardingAfterBootstrap(true)
	if !mob.shell().Onboarding.Open {
		t.Fatal("fresh mobile device should open its own onboarding")
	}
	mob.setTestGateway(gwA)
	if !mob.shell().Onboarding.Open {
		t.Fatal("connecting to an already-onboarded desktop must not dismiss mobile onboarding")
	}
	mob.setTestGateway(gwB)
	nodeSetBefore := gwB.CallCount("config.node.set")
	mob.shell().CompleteOnboarding()
	if !store.OnboardingDismissed() {
		t.Fatal("mobile completeOnboarding did not persist to local bootstrap_gateways.json")
	}
	if gwB.CallCount("config.node.set") != nodeSetBefore || gwB.bootstrap.NodeConfig.OnboardingCompleted {
		t.Fatal("mobile completeOnboarding must not modify connected desktop NodeConfig")
	}
}

func TestOnboardingStepFlowLiveControlsAndI18n(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.shell().StartOnboarding(false)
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
	if a.shell().Onboarding.Step != shellui.OnboardStepAppearance {
		t.Fatalf("KeyRight failed to advance to step 1, got %d", a.shell().Onboarding.Step)
	}
	tt.Key(0, ui.KeyLeft)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Step != shellui.OnboardStepWelcome {
		t.Fatalf("KeyLeft failed to return to step 0, got %d", a.shell().Onboarding.Step)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Step != shellui.OnboardStepAppearance {
		t.Fatalf("KeyEnter failed to advance to step 1, got %d", a.shell().Onboarding.Step)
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
	if kit.MotionMode(a.motion) != kit.MotionNatural {
		t.Fatalf("Motion Natural not applied, got %d", a.motion)
	}
	click(t, tt, "Snappy")
	if kit.MotionMode(a.motion) != kit.MotionSnappy {
		t.Fatalf("Motion Snappy not applied, got %d", a.motion)
	}
	a.motion = int(kit.MotionOff)

	// Back button and step dot jump.
	click(t, tt, "Back")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Step != shellui.OnboardStepWelcome {
		t.Fatalf("Back button failed to return to step 0, got %d", a.shell().Onboarding.Step)
	}
	click(t, tt, "Step 3 of 3")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Step != shellui.OnboardStepReady {
		t.Fatalf("Step dot click failed to jump to step 2, got %d", a.shell().Onboarding.Step)
	}

	// Project folder state and compact layout check in both languages.
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon.CodexPath = "/usr/local/bin/codex"
	a.chatCtrl().State.ProviderStat.Daemon.Account.SignedIn = true
	a.server.Connected = true
	a.chatCtrl().State.Index.Projects = []agentproto.Project{{
		ID:       "proj-demo",
		Name:     "DemoProject",
		RootPath: "/Users/example/DemoProject",
	}}
	a.chatCtrl().State.SidebarSearch.SelectedProjectID = "proj-demo"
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
	if a.shell().Onboarding.Open {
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
	if !a.shell().Onboarding.Open || !a.shell().Onboarding.Replay {
		t.Fatalf("expected Quick Switcher to reopen onboarding in replay mode, open=%v replay=%v", a.shell().Onboarding.Open, a.shell().Onboarding.Replay)
	}
	if !tt.HasText("Close") {
		t.Fatal("expected replay mode top action label to be Close")
	}

	// Escape closes replay onboarding cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Open {
		t.Fatal("Escape should close replay onboarding")
	}

	// Entry point 2: Application menu -> Welcome Guide….
	welcomeItem := findMenuItemByID(a.applicationMenu().Items(), "welcome-guide")
	if welcomeItem == nil || welcomeItem.Click == nil {
		t.Fatal("missing Welcome Guide menu item")
	}
	welcomeItem.Click(welcomeItem, nil)
	if !a.shell().Onboarding.Open || !a.shell().Onboarding.Replay {
		t.Fatal("Application menu -> Welcome Guide did not reopen onboarding")
	}

	// KONG_ONBOARDING_STEP env override.
	t.Setenv("KONG_ONBOARDING_STEP", "1")
	a.shell().StartOnboarding(false)
	if a.shell().Onboarding.Step != shellui.OnboardStepAppearance {
		t.Fatalf("expected KONG_ONBOARDING_STEP=1 to select step 1, got %d", a.shell().Onboarding.Step)
	}
}

func TestOnboardingFluidMotionAndReducedMotion(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.motion = int(kit.MotionSnappy)
	a.shell().StartOnboarding(false)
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
	if a.shell().Onboarding.Fluid.WaveHead == 0 {
		t.Fatal("expected pointer press to emit fluid wave")
	}

	// 3. Step change emits center wave + smooth transition animation, then settles.
	click(t, tt, "Get Started")
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Step != shellui.OnboardStepAppearance {
		t.Fatalf("expected step to settle at Appearance, got %d", a.shell().Onboarding.Step)
	}

	// 4. Exit fade/scale overlay retargets cleanly, then reaches 0.
	click(t, tt, "Skip")
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Open {
		t.Fatal("onboarding remained open after Skip")
	}

	// 5. Animation Style: Off strictly freezes pixel matrix & uses instant Jump transitions.
	a.motion = int(kit.MotionOff)
	a.shell().ReopenOnboarding()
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
	if a.shell().Onboarding.Step != shellui.OnboardStepAppearance {
		t.Fatalf("expected instant transition under MotionOff, got step %d", a.shell().Onboarding.Step)
	}

	// 6. OS ReduceMotion also freezes fluid matrix & uses instant Jump transitions.
	a.motion = int(kit.MotionSnappy)
	a.shell().StartOnboarding(false)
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
	a.motion = int(kit.MotionSnappy)
	a.shell().StartOnboarding(false)
	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	ftBeforeHide := a.shell().Onboarding.Fluid.FlowTime
	tt.SetWindowHidden(true)
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Fluid.FlowTime != ftBeforeHide {
		t.Fatalf("expected hidden onboarding window to pause flowTime at %v, got %v", ftBeforeHide, a.shell().Onboarding.Fluid.FlowTime)
	}
	tt.SetWindowHidden(false)
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Fluid.FlowTime <= ftBeforeHide {
		t.Fatalf("expected restored onboarding window to resume flowTime after %v, got %v", ftBeforeHide, a.shell().Onboarding.Fluid.FlowTime)
	}
}

func TestOnboardingDirectOpenFolderAndStart(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(svc)
	a.shell().StartOnboarding(false)
	a.shell().SetOnboardingStep(shellui.OnboardStepReady, time.Time{})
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
	a.shell().Onboarding.PickDirOverride = func() (string, bool) { return "", false }
	click(t, tt, "Open Folder & Start…")
	tt.Frame()
	if !a.shell().Onboarding.Open || len(a.chatCtrl().State.Index.Projects) != 0 {
		t.Fatalf("canceled picker should leave onboarding open with 0 projects: open=%v projects=%d", a.shell().Onboarding.Open, len(a.chatCtrl().State.Index.Projects))
	}

	// Picking a real folder links the project, binds pane, and completes onboarding.
	projDir := t.TempDir()
	wantRoot, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		wantRoot = projDir
	}
	a.shell().Onboarding.PickDirOverride = func() (string, bool) { return projDir, true }
	click(t, tt, "Open Folder & Start…")
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.shell().Onboarding.Open {
		t.Fatal("expected onboarding to complete after direct folder selection")
	}
	if !a.prefs.Interface.OnboardingCompleted {
		t.Fatal("expected OnboardingCompleted to persist after direct folder selection")
	}
	if len(a.chatCtrl().State.Index.Projects) != 1 || a.chatCtrl().State.Index.Projects[0].RootPath != wantRoot {
		t.Fatalf("expected chosen project %q to be linked, got %+v", wantRoot, a.chatCtrl().State.Index.Projects)
	}

	// Reopening once a project is already linked omits Open Folder & Start….
	a.shell().ReopenOnboarding()
	a.shell().SetOnboardingStep(shellui.OnboardStepReady, time.Time{})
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
	a.shell().StartOnboarding(false)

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
	a.shell().SetOnboardingStep(shellui.OnboardStepAppearance, time.Time{})
	tt.Frame()
	tt.Advance(280 * time.Millisecond)
	save("onboarding-step2-appearance-dark")

	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon.CodexPath = "/usr/local/bin/codex"
	a.chatCtrl().State.ProviderStat.Daemon.Account.SignedIn = true
	a.server.Connected = true
	a.chatCtrl().State.Index.Projects = []agentproto.Project{{
		ID:       "proj-kong",
		Name:     "Kong",
		RootPath: "/Users/example/Kong",
	}}
	a.chatCtrl().State.SidebarSearch.SelectedProjectID = "proj-kong"
	a.shell().SetOnboardingStep(shellui.OnboardStepReady, time.Time{})
	tt.Frame()
	tt.Advance(280 * time.Millisecond)
	save("onboarding-step3-ready-dark")

	a.shell().SetOnboardingStep(shellui.OnboardStepWelcome, time.Time{})
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	save("onboarding-step1-reduced-motion-dark")

	a2 := newApp()
	a2.prefs.Interface.Language = "en"
	a2.prefs.Interface.Scheme = 1
	a2.shell().StartOnboarding(false)
	a2.shell().SetOnboardingStep(shellui.OnboardStepReady, time.Time{})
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

func TestMobileOnboardingDismissPersistsWithoutPairedServerAndSkipsWhenPaired(t *testing.T) {
	t.Setenv("KONG_SKIP_ONBOARDING", "")
	t.Setenv("KONG_OPEN_ONBOARDING", "")

	// 1. Fresh unpaired mobile opens onboarding once; clicking Skip persists onboarding_dismissed in bootstrap_gateways.json.
	dir := t.TempDir()
	storePath := filepath.Join(dir, gateway.BootstrapGatewaysFileName)
	secrets := &memBootstrapSecrets{}
	store := gateway.NewBootstrapGatewayStore(storePath, secrets)
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}

	mobile := false
	a := newApp()
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	a.gw.Mu.Lock()
	a.gw.BootstrapStore = store
	a.gw.Mu.Unlock()

	a.shell().MaybeOpenOnboardingAfterBootstrap(true)
	if !a.shell().Onboarding.Open {
		t.Fatal("expected fresh unpaired mobile to open onboarding once")
	}
	a.shell().CompleteOnboarding()
	if a.shell().Onboarding.Open {
		t.Fatal("expected completeOnboarding to close onboarding")
	}

	// Simulate app restart with NO connected server: onboarding must NOT open again.
	store2 := gateway.NewBootstrapGatewayStore(storePath, secrets)
	if err := store2.Load(); err != nil {
		t.Fatal(err)
	}
	if !store2.OnboardingDismissed() {
		t.Fatal("expected onboarding_dismissed=true to persist in bootstrap_gateways.json")
	}
	a2 := newApp()
	a2.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	a2.gw.Mu.Lock()
	a2.gw.BootstrapStore = store2
	a2.gw.Mu.Unlock()
	a2.shell().MaybeOpenOnboardingAfterBootstrap(true)
	if a2.shell().Onboarding.Open {
		t.Fatal("restarted mobile app must not reopen onboarding after user skipped/completed it")
	}

	// 2. Paired mobile (existing gateway in bootstrap_gateways.json) must NOT flash onboarding on cold start.
	pairedDir := t.TempDir()
	pairedStore := gateway.NewBootstrapGatewayStore(filepath.Join(pairedDir, gateway.BootstrapGatewaysFileName), &memBootstrapSecrets{})
	_ = pairedStore.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid-dev",
		HostID:    "hostid-dev",
		Label:     "dev",
		Endpoints: []string{"https://kong-dev.ts.net"},
		Token:     "tok-123",
	})
	a3 := newApp()
	a3.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	a3.gw.Mu.Lock()
	a3.gw.BootstrapStore = pairedStore
	a3.gw.Mu.Unlock()
	a3.shell().MaybeOpenOnboardingAfterBootstrap(true)
	if a3.shell().Onboarding.Open {
		t.Fatal("already-paired mobile must not flash onboarding on cold start")
	}
}
