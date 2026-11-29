//go:build !ios && !android

package main

import (
	"kong/internal/ui/workspace"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/simdevices"
)

func seedDeviceUIState(a *app, state kongproto.ServiceState) *simdevices.ServerClientState {
	raw, _ := json.Marshal(state)
	a.subsystems.simDevices.HandleStateChangedEvent(localServerID, raw)
	return a.subsystems.simDevices.Servers[localServerID]
}

func TestDevicePanelSetupWizardFlow(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.setLanguage("en")
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := wl.CreateBlock(blockKindAgentChat)
	win.Layers[0].Layout = &SplitNode{BlockID: chatBlk.ID}
	win.FocusedBlockID = chatBlk.ID

	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatBlk.ID)
	rpBlk := wl.Blocks[rpID]
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindDevice, "")

	st := seedDeviceUIState(a, kongproto.ServiceState{
		HostStatus:          kongproto.HostStatusReady,
		OnboardingCompleted: false,
		Hosts: []kongproto.HostSummary{
			{
				ID:    kongproto.LocalHostID,
				Label: "This machine",
				Kind:  kongproto.HostKindLocal,
				Platforms: []kongproto.PlatformAvailability{
					{Platform: kongproto.PlatformIOS, Available: true},
					{Platform: kongproto.PlatformAndroid, Available: false, Reason: "Android SDK not found"},
				},
			},
		},
		HostStatuses: map[string]kongproto.HostStatusEntry{
			kongproto.LocalHostID: {Status: kongproto.HostStatusReady},
		},
	})

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		a.wsCtrl().RenderRightPanelBlock(c, rpBlk, workspace.RightPanelBlockOpts{Theme: c.Theme(), Pal: p, Met: kit.Metrics(false), ContentPaneW: 520})
	}, 520, 680)
	tt.Frame()

	tx := a.msg()
	// Step 0: Device Hub ready
	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, tx.DevSetupHubTitle()) || !strings.Contains(texts, tx.DevStatusReady()) {
		t.Fatalf("expected Step 0 Hub setup + Ready status, got texts=%s", texts)
	}

	// Click Continue -> Step 1: Simulators
	contBtn, ok := tt.AccessByRole(ui.RoleButton, tx.DevContinue())
	if !ok {
		t.Fatalf("Continue button not found on Step 0, access=%v", tt.AccessAll())
	}
	tt.ClickAt(contBtn.Bounds.X+contBtn.Bounds.W/2, contBtn.Bounds.Y+contBtn.Bounds.H/2)
	tt.Frame()
	if st.WizardStep != 1 {
		t.Fatalf("expected WizardStep=1 after Continue, got %d", st.WizardStep)
	}
	texts = strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, tx.DevSetupSimulatorsTitle()) || !strings.Contains(texts, "Android SDK not found") {
		t.Fatalf("expected Step 1 platform cards with Android reason, got texts=%s", texts)
	}

	// Click Continue -> Step 2: Agent Access
	contBtn, ok = tt.AccessByRole(ui.RoleButton, tx.DevContinue())
	if !ok {
		t.Fatal("Continue button not found on Step 1")
	}
	tt.ClickAt(contBtn.Bounds.X+contBtn.Bounds.W/2, contBtn.Bounds.Y+contBtn.Bounds.H/2)
	tt.Frame()
	if st.WizardStep != 2 {
		t.Fatalf("expected WizardStep=2 after Continue, got %d", st.WizardStep)
	}
	texts = strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, tx.DevSetupAgentTitle()) || !strings.Contains(texts, tx.DevFinish()) {
		t.Fatalf("expected Step 2 Agent access + Done button, got texts=%s", texts)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "device-wizard.png", tt)
	}
}

func TestDevicePanelPickerGroupedAndWarnings(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.setLanguage("zh-Hans")
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := wl.CreateBlock(blockKindAgentChat)
	win.Layers[0].Layout = &SplitNode{BlockID: chatBlk.ID}
	win.FocusedBlockID = chatBlk.ID

	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatBlk.ID)
	rpBlk := wl.Blocks[rpID]
	a.wsCtrl().OpenRightPanelSurface(chatBlk.ID, rpKindDevice, "")

	seedDeviceUIState(a, kongproto.ServiceState{
		HostStatus:          kongproto.HostStatusReady,
		OnboardingCompleted: true,
		Hosts: []kongproto.HostSummary{
			{
				ID:    kongproto.LocalHostID,
				Label: "This machine",
				Kind:  kongproto.HostKindLocal,
				Platforms: []kongproto.PlatformAvailability{
					{Platform: kongproto.PlatformIOS, Available: true},
					{Platform: kongproto.PlatformAndroid, Available: true},
				},
			},
		},
		HostStatuses: map[string]kongproto.HostStatusEntry{
			kongproto.LocalHostID: {
				Status:              kongproto.HostStatusReady,
				Detail:              "adb timeout probing emulator",
				IncompletePlatforms: []kongproto.Platform{kongproto.PlatformAndroid},
			},
		},
		Devices: []kongproto.DeviceSummary{
			{HostID: kongproto.LocalHostID, ID: "IOS-SHUT", Platform: kongproto.PlatformIOS, Name: "iPhone 18", Version: "iOS 27.0", Booted: false},
			{HostID: kongproto.LocalHostID, ID: "IOS-RUN", Platform: kongproto.PlatformIOS, Name: "iPhone 18 Pro", Version: "iOS 27.0", Booted: true},
			{HostID: kongproto.LocalHostID, ID: "AND-1", Platform: kongproto.PlatformAndroid, Name: "Pixel 9 Pro", Version: "Android 15", Booted: false},
		},
	})

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		a.wsCtrl().RenderRightPanelBlock(c, rpBlk, workspace.RightPanelBlockOpts{Theme: c.Theme(), Pal: p, Met: kit.Metrics(false), ContentPaneW: 500})
	}, 500, 680)
	tt.Frame()

	tx := a.msg()
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{tx.DevGroupIOS(), tx.DevGroupAndroid(), "iPhone 18 Pro", "iPhone 18", "Pixel 9 Pro", tx.DevWarningDetails()} {
		if !strings.Contains(texts, want) {
			t.Fatalf("expected picker text %q, got %s", want, texts)
		}
	}

	// Click Details -> reveals incomplete discovery detail
	detBtn, ok := tt.AccessByRole(ui.RoleButton, tx.DevWarningDetails())
	if !ok {
		t.Fatal("Details button not found on discovery warning banner")
	}
	tt.ClickAt(detBtn.Bounds.X+detBtn.Bounds.W/2, detBtn.Bounds.Y+detBtn.Bounds.H/2)
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), " | "), "adb timeout probing emulator") {
		t.Fatalf("expected warning detail to expand after clicking Details")
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "device-picker-zh.png", tt)
	}
}

func TestDevicePanelWorkspaceControlsToolsAndFloatingMiniPlayer(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.setLanguage("en")
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := wl.CreateBlock(blockKindAgentChat)
	win.Layers[0].Layout = &SplitNode{BlockID: chatBlk.ID}
	win.FocusedBlockID = chatBlk.ID

	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatBlk.ID)
	rpBlk := wl.Blocks[rpID]
	rp := a.wsCtrl().EnsureRightPanelPane(rpID)

	st := seedDeviceUIState(a, kongproto.ServiceState{
		HostStatus:          kongproto.HostStatusReady,
		OnboardingCompleted: true,
		Devices: []kongproto.DeviceSummary{
			{HostID: kongproto.LocalHostID, ID: "IOS-RUN", Platform: kongproto.PlatformIOS, Name: "iPhone 18 Pro", Version: "iOS 27.0", Booted: true},
		},
	})
	devKey := kongproto.LocalHostID + "\x00IOS-RUN"
	st.Details[devKey] = &kongproto.DeviceDetail{
		HostID:        kongproto.LocalHostID,
		DeviceID:      "IOS-RUN",
		Settings:      kongproto.DeviceSettings{Appearance: "light", TextSize: "default", LiquidGlass: "clear"},
		ForegroundApp: &kongproto.ForegroundApp{ID: "com.example.demo", Name: "Demo App"},
	}

	target := simdevices.TargetRef{
		ServerID: localServerID,
		HostID:   kongproto.LocalHostID,
		DeviceID: "IOS-RUN",
		Platform: kongproto.PlatformIOS,
		Name:     "iPhone 18 Pro",
	}
	surfID := a.wsCtrl().OpenRightPanelDeviceTarget(chatBlk.ID, target)
	var devSurf *rightPanelSurface
	for _, s := range rp.Surfaces {
		if s.ID == surfID {
			devSurf = s
			break
		}
	}
	if devSurf == nil {
		t.Fatal("expected device surface created")
	}

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		a.wsCtrl().RenderRightPanelBlock(c, rpBlk, workspace.RightPanelBlockOpts{Theme: c.Theme(), Pal: p, Met: kit.Metrics(false), ContentPaneW: 760})
		a.subsystems.simDevices.RenderFloatingMiniPlayer(c, c.Theme(), p)
	}, 760, 720)
	tt.Frame()

	tx := a.msg()
	// 1. Toggle Flat view from Controls Rail
	flatBtn, ok := tt.AccessByRole(ui.RoleButton, tx.DevViewFlat())
	if !ok {
		t.Fatalf("Flat view button missing on Controls Rail, access=%v", tt.AccessAll())
	}
	tt.ClickAt(flatBtn.Bounds.X+flatBtn.Bounds.W/2, flatBtn.Bounds.Y+flatBtn.Bounds.H/2)
	tt.Frame()
	dv, _ := devSurf.DevView.(*simdevices.SurfaceViewerState)
	if dv == nil || dv.DevicePresentation != "flat" {
		t.Fatalf("expected DevicePresentation=flat, got %+v", dv)
	}

	// 2. Open Device Tools Drawer
	toolsBtn, ok := tt.AccessByRole(ui.RoleButton, tx.DevToolsTitle())
	if !ok {
		t.Fatal("Device tools button missing on Controls Rail")
	}
	tt.ClickAt(toolsBtn.Bounds.X+toolsBtn.Bounds.W/2, toolsBtn.Bounds.Y+toolsBtn.Bounds.H/2)
	tt.Frame()
	if !dv.DeviceToolsOpen {
		t.Fatal("expected DeviceToolsOpen=true after clicking tools button")
	}
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"Demo App", tx.DevAxOverlayLabel(), tx.DevLiquidGlassLabel(), tx.DevSectionEventLog()} {
		if !strings.Contains(texts, want) {
			t.Fatalf("expected drawer item %q, got texts=%s", want, texts)
		}
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "device-workspace-drawer.png", tt)
	}

	// 3. Open More menu -> click "Float device over chat" -> floating mini-player opens
	moreBtn, ok := tt.AccessByRole(ui.RoleButton, tx.DevActMore())
	if !ok {
		t.Fatal("More actions button missing on Controls Rail")
	}
	tt.ClickAt(moreBtn.Bounds.X+moreBtn.Bounds.W/2, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)
	tt.Frame()
	floatBtn, ok := tt.AccessByRole(ui.RoleButton, tx.DevFloatOverChat())
	if !ok {
		t.Fatalf("Float over chat menu item missing, access=%v", tt.AccessAll())
	}
	tt.ClickAt(floatBtn.Bounds.X+floatBtn.Bounds.W/2, floatBtn.Bounds.Y+floatBtn.Bounds.H/2)
	tt.Frame()
	if !a.subsystems.simDevices.Floating.Open {
		t.Fatal("expected floating device mini-player to open")
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "device-floating-miniplayer.png", tt)
	}

	// 4. Click "Open in right panel" on mini-player -> closes floating mini-player cleanly
	dockBtn, ok := tt.AccessByRole(ui.RoleButton, tx.DevOpenInRightPanel())
	if !ok {
		t.Fatalf("Open in right panel button missing on floating mini-player, access=%v", tt.AccessAll())
	}
	tt.ClickAt(dockBtn.Bounds.X+dockBtn.Bounds.W/2, dockBtn.Bounds.Y+dockBtn.Bounds.H/2)
	tt.Frame()
	if a.subsystems.simDevices.Floating.Open {
		t.Fatal("expected floating mini-player to close after docking back into right panel")
	}
}

func TestDeviceSettingsMobileDevicesAndSources(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.setLanguage("en")
	desktop := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	a.gwMgr().ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{
		{ID: "self", HostID: "hostid-local", Label: "Local Mac", IsIngress: true, IsLocalMachine: true, Online: true, Direct: true, ActiveRoute: "local"},
		{ID: "host:mac-mini", HostID: "hostid-mini", Label: "Mac Mini", Online: true, Direct: true, ActiveRoute: "ssh"},
	})
	seedDeviceUIState(a, kongproto.ServiceState{
		HostStatus:             kongproto.HostStatusReady,
		OnboardingCompleted:    true,
		AgentAccessEnabled:     true,
		SupportsToolInspection: true,
		SupportsToolUpdate:     true,
		Hosts: []kongproto.HostSummary{
			{
				ID:    kongproto.LocalHostID,
				Label: "This machine",
				Kind:  kongproto.HostKindLocal,
				Platforms: []kongproto.PlatformAvailability{
					{Platform: kongproto.PlatformIOS, Available: true},
				},
				Tools: &kongproto.ToolVersions{
					Hub:   kongproto.ToolVersion{RequiredVersion: "0.26.1", InstalledVersions: []string{"0.26.1"}, RunningVersion: "0.26.1"},
					Agent: kongproto.ToolVersion{RequiredVersion: "0.21.41", InstalledVersions: []string{"0.20.0"}},
				},
			},
		},
	})

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		_, _, card := settingsColors(false)
		ui.Column(c).Fill().Padding(16).Children(func() {
			a.subsystems.simDevices.RenderMainSection(c, p, card, true)
			a.subsystems.simDevices.RenderSourcesSection(c, p, card, false)
		})
	}, 640, 760)
	tt.Frame()

	tx := a.msg()
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{tx.DevSettingsHeading(), tx.DevSourcesHeading(), "Mac Mini", "expo-device-hub", "agent-device", tx.DevUpdateTool()} {
		if !strings.Contains(texts, want) {
			t.Fatalf("expected settings text %q, got %s", want, texts)
		}
	}

	// Clicking the remote mesh node row switches the settings target to that node.
	nodeBtn, ok := tt.AccessByRole(ui.RoleButton, "Mac Mini")
	if !ok {
		t.Fatal("Remote mesh node row missing in Device Sources")
	}
	tt.ClickAt(nodeBtn.Bounds.X+nodeBtn.Bounds.W/2, nodeBtn.Bounds.Y+nodeBtn.Bounds.H/2)
	tt.Frame()
	if got := a.settingsCtrl().EffectiveSettingsTarget(); got != "host:mac-mini" {
		t.Fatalf("expected effectiveSettingsTarget=host:mac-mini after clicking Mac Mini, got %q", got)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "device-settings.png", tt)
	}
}

func TestDevicePanelAXDisables3DToolsParityAndSessionClose(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.setLanguage("en")
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := wl.CreateBlock(blockKindAgentChat)
	chatBlk.SessionID = "thread-dev-1"
	win.Layers[0].Layout = &SplitNode{BlockID: chatBlk.ID}
	win.FocusedBlockID = chatBlk.ID

	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatBlk.ID)
	rpBlk := wl.Blocks[rpID]
	rp := a.wsCtrl().EnsureRightPanelPane(rpID)

	st := seedDeviceUIState(a, kongproto.ServiceState{
		HostStatus:          kongproto.HostStatusReady,
		SupportsHostRetry:   true,
		OnboardingCompleted: true,
		Hosts: []kongproto.HostSummary{
			{ID: kongproto.LocalHostID, Label: "This machine", Kind: kongproto.HostKindLocal},
		},
		HostStatuses: map[string]kongproto.HostStatusEntry{
			kongproto.LocalHostID: {Status: kongproto.HostStatusReady, Detail: "Xcode beta runtime notice"},
		},
		Devices: []kongproto.DeviceSummary{
			{HostID: kongproto.LocalHostID, ID: "IOS-1", Platform: kongproto.PlatformIOS, Name: "iPhone 18 Pro", Booted: true},
			{HostID: kongproto.LocalHostID, ID: "AND-1", Platform: kongproto.PlatformAndroid, Name: "Pixel 9", Booted: true},
		},
		Sessions: []kongproto.DeviceSession{
			{ThreadID: "thread-dev-1", HostID: kongproto.LocalHostID, DeviceID: "IOS-1", Platform: kongproto.PlatformIOS},
		},
		Revision: 2,
	})
	st.Details[kongproto.LocalHostID+"\x00IOS-1"] = &kongproto.DeviceDetail{
		HostID:   kongproto.LocalHostID,
		DeviceID: "IOS-1",
		Settings: kongproto.DeviceSettings{Appearance: "light"},
	}
	st.Details[kongproto.LocalHostID+"\x00AND-1"] = &kongproto.DeviceDetail{
		HostID:   kongproto.LocalHostID,
		DeviceID: "AND-1",
		Settings: kongproto.DeviceSettings{Appearance: "dark"},
	}

	// 1. iOS Workspace + Tools Drawer parity
	surfID := a.wsCtrl().OpenRightPanelDeviceTarget(chatBlk.ID, simdevices.TargetRef{
		ServerID: localServerID,
		HostID:   kongproto.LocalHostID,
		DeviceID: "IOS-1",
		Platform: kongproto.PlatformIOS,
		Name:     "iPhone 18 Pro",
	})
	var devSurf *rightPanelSurface
	for _, s := range rp.Surfaces {
		if s.ID == surfID {
			devSurf = s
			break
		}
	}
	dv, _ := devSurf.DevView.(*simdevices.SurfaceViewerState)
	if dv == nil {
		dv = &simdevices.SurfaceViewerState{}
		devSurf.DevView = dv
	}
	dv.DeviceToolsOpen = true
	dv.DeviceAxOverlay = true

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		a.wsCtrl().RenderRightPanelBlock(c, rpBlk, workspace.RightPanelBlockOpts{Theme: c.Theme(), Pal: p, Met: kit.Metrics(false), ContentPaneW: 760})
	}, 760, 1200)
	tt.Frame()

	tx := a.msg()
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{
		tx.DevSectionHostDiagnostics(),
		"Xcode beta runtime notice",
		tx.DevSectionSimulator(),
		tx.DevPermFaceID(),
		tx.DevPermReminders(),
		tx.DevPermMediaLibrary(),
		tx.DevPermReset(),
		tx.DevClearLocation(),
		tx.DevPushOpenAppFirst(),
	} {
		if !strings.Contains(texts, want) {
			t.Fatalf("expected iOS drawer item %q, got texts=%s", want, texts)
		}
	}

	// 3D view button must be disabled when AX overlay is active
	view3DBtn, ok := tt.AccessByRole(ui.RoleButton, tx.DevView3D())
	if !ok {
		t.Fatal("3D view button missing")
	}
	if !view3DBtn.Disabled {
		t.Fatal("expected 3D view button to be disabled when AX overlay is enabled")
	}

	// 2. Android Tools Drawer parity (Orientation shown; Clear location, Reset permission, Face ID, Push hidden)
	dv.DeviceTarget = &simdevices.TargetRef{
		ServerID: localServerID,
		HostID:   kongproto.LocalHostID,
		DeviceID: "AND-1",
		Platform: kongproto.PlatformAndroid,
		Name:     "Pixel 9",
	}
	dv.DeviceAxOverlay = false
	tt.Frame()

	andTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{
		tx.DevSectionEmulator(),
		tx.DevOrientationLabel(),
		tx.DevOrientLandscapeLeft(),
		tx.DevPermPhysicalActivity(),
	} {
		if !strings.Contains(andTexts, want) {
			t.Fatalf("expected Android drawer item %q, got texts=%s", want, andTexts)
		}
	}
	for _, forbid := range []string{
		tx.DevPermFaceID(),
		tx.DevPermReset(),
		tx.DevClearLocation(),
		tx.DevSectionPush(),
	} {
		if strings.Contains(andTexts, forbid) {
			t.Fatalf("expected iOS-only item %q to be hidden on Android drawer", forbid)
		}
	}

	// 3. External session close reconciles open workspace back to picker + renders failed host update banner
	dv.DeviceTarget = &simdevices.TargetRef{
		ServerID: localServerID,
		HostID:   kongproto.LocalHostID,
		DeviceID: "IOS-1",
		Platform: kongproto.PlatformIOS,
		Name:     "iPhone 18 Pro",
	}
	seedDeviceUIState(a, kongproto.ServiceState{
		HostStatus:          kongproto.HostStatusFailed,
		SupportsHostRetry:   true,
		OnboardingCompleted: true,
		Hosts: []kongproto.HostSummary{
			{ID: kongproto.LocalHostID, Label: "This machine", Kind: kongproto.HostKindLocal},
		},
		HostStatuses: map[string]kongproto.HostStatusEntry{
			kongproto.LocalHostID: {Status: kongproto.HostStatusFailed, Detail: "Node 22.12 required"},
		},
		Sessions: []kongproto.DeviceSession{},
		Revision: 3,
	})
	if dv.DeviceTarget != nil {
		t.Fatal("expected active workspace target to clear when its session ends externally")
	}
	tt.Frame()
	pickerTexts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(pickerTexts, "Node 22.12 required") || !strings.Contains(pickerTexts, tx.DevHostRetryHint()) {
		t.Fatalf("expected DeviceHostUpdates banner in picker, got texts=%s", pickerTexts)
	}
}
