package settings

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestThemeDerivedTokensAndEditorHelpers(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	base := prefs.AppTheme{
		ID:         "sample-light",
		Name:       "Sample Light",
		Appearance: "light",
		Source: prefs.ThemeSource{
			Background:          "#f6f7fb",
			Foreground:          "#171926",
			Cursor:              "#cc5f43",
			CursorText:          "#ffffff",
			SelectionBackground: "#cc5f43",
			SelectionForeground: "#ffffff",
			ANSI: []string{
				"#171926", "#cc4b56", "#2f855a", "#b07822", "#3178c6", "#7c4dff", "#1f8a9c", "#dfe2ee",
				"#686d85", "#de626d", "#429e6d", "#c78e36", "#488fdb", "#946bff", "#33a3b5", "#f6f7fb",
			},
			PaletteGenerate:   true,
			PaletteHarmonious: true,
			PaletteBase:       map[string]json.RawMessage{},
			PaletteOverrides:  map[string]json.RawMessage{},
		},
	}
	host.themes = []prefs.AppTheme{base}
	s := New(host)
	s.ThemeEditor.Draft = prefs.CloneTheme(base)
	s.ThemeEditor.Original = prefs.CloneTheme(base)
	s.ThemeEditor.SyncColors()
	for index, hex := range map[int]string{0: "#112233", 1: "#ddeeff", 2: "#445566", 4: "#123456", 6: "#ff0000"} {
		s.ThemeEditor.ColorText[index] = hex
		s.ThemeColorChanged(index)
	}
	draft := s.ThemeEditor.Draft
	for _, token := range themeDerivedTokens {
		if _, ok := draft.Semantic[token.semantic]; !ok {
			t.Fatalf("missing semantic token %q", token.semantic)
		}
		if draft.DisplayP3Variables[token.css] == "" {
			t.Fatalf("missing display-p3 CSS var %q", token.css)
		}
	}
	id1, id2 := newThemeID(), newThemeID()
	if id1 == id2 || len(id1) <= len("custom-") {
		t.Fatalf("unexpected custom theme IDs: %q, %q", id1, id2)
	}
}

func TestTerminalSettingsRenderAndSummary(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	host.nodeConfigs = map[string]kongproto.NodeConfig{
		kit.LocalServerID: {
			Terminal: kongproto.NodeTerminalConfig{ShellMode: "zsh"},
		},
	}
	s := New(host)
	tx := locales.In("en")
	if got := s.terminalSummaryText(tx); got == "" {
		t.Fatal("expected non-empty terminal summary")
	}
	if got := terminalFontChoiceValueFor("JetBrains Mono"); got != "JetBrains Mono" {
		t.Fatalf("expected JetBrains Mono, got %q", got)
	}

	host.nodeOS = "windows"
	s.Navigate(CategoryIndex("tools"))
	s.NavigateSubpage("terminal")
	tt := ui.NewTester(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
	}, 900, 620)
	tt.Frame()
	if !tt.HasText(tx.TerminalDefaultShell()) {
		t.Fatalf("expected terminal section heading/label in %v", tt.Texts())
	}
}

func TestExecutionProfilesApplyModelSelectionAndRender(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	s := New(host)
	tx := locales.In("en")
	s.applyProfileModelSelectionFor(tx, kit.LocalServerID, agentproto.ExecutionProfile{
		ID:            agentproto.ProfileSlotPlanner,
		Driver:        agentproto.DriverClaude,
		Model:         "claude-opus-4-6",
		ContextWindow: "1m",
		Ultracode:     true,
	}, agentproto.DriverCodex, "codex:default", "gpt-5.3-codex")
	if len(host.upsertedProf) != 1 {
		t.Fatalf("expected 1 upserted profile, got %d", len(host.upsertedProf))
	}
	got := host.upsertedProf[0]
	if got.ContextWindow != "" || got.Ultracode || got.AlwaysThinking != nil {
		t.Fatalf("expected Claude-only extras cleared on Codex switch: %+v", got)
	}

	s.Navigate(CategoryIndex("integrations"))
	s.Nav.Subpage = "agent_profiles"
	tt := ui.NewTester(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
	}, 920, 640)
	tt.Frame()
	if !tt.HasText(tx.SchedProfilesSlotPlanner()) {
		t.Fatalf("expected Planner slot in profiles subpage, texts=%v", tt.Texts())
	}
}

func TestScheduledTasksDraftConversionDeliveriesAndRender(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	host.projects = []agentproto.Project{{ID: "proj-1", Name: "Demo"}}
	s := New(host)
	tx := locales.In("en")

	task := agentproto.ScheduledTask{
		ID:        "task-1",
		Title:     "Morning Sync",
		Prompt:    "Check repo status",
		Enabled:   true,
		ProjectID: "proj-1",
		Schedule: agentproto.ScheduledTaskSchedule{
			Type:      agentproto.ScheduleTypeFixedTime,
			TimeOfDay: "08:30",
			Weekdays:  []int{1, 3, 5},
		},
		Engine:      agentproto.EngineCodex,
		RuntimeMode: agentproto.RuntimeModeAuto,
	}
	draft := scheduledTaskToDraft(kit.LocalServerID, task)
	if draft.Title != "Morning Sync" || !draft.Weekdays[3] || draft.Weekdays[2] {
		t.Fatalf("unexpected converted draft: %+v", draft)
	}

	deliveries := []agentproto.ScheduledTaskWebhookDeliverySummary{
		{ID: "d1", Method: "POST", Outcome: agentproto.WebhookOutcomeAccepted},
		{ID: "d2", Method: "GET", Outcome: agentproto.WebhookOutcomeRejectedSignature},
	}
	s.SchedTasks.DelivUI.DeliveriesFilterMethod = "GET"
	if !s.SchedTasks.DeliveriesFilterActive() {
		t.Fatal("expected DeliveriesFilterActive() == true")
	}
	filtered, _, queryMatches := filterWebhookDeliveries(deliveries, "GET", agentproto.WebhookOutcomeRejectedSignature, "", tx)
	if len(filtered) != 1 || filtered[0].ID != "d2" || queryMatches != 1 {
		t.Fatalf("unexpected filtered deliveries: len=%d matches=%d", len(filtered), queryMatches)
	}

	host.schedTasks = map[string]ScheduledTasksServerSnapshot{
		kit.LocalServerID: {Loaded: true, TimeZone: "UTC", Tasks: []agentproto.ScheduledTask{task}},
	}
	s.Navigate(CategoryIndex("scheduled_tasks"))
	s.OpenNewScheduledTaskEditor(kit.LocalServerID)
	tt := ui.NewTester(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
		s.scheduledTasksOverlays(c, p)
	}, 900, 620)
	tt.Frame()
	if !tt.HasText("Morning Sync") || !tt.HasText(tx.SchedTaskCreateAction()) {
		t.Fatalf("expected task row and create button, texts=%v", tt.Texts())
	}
}

func TestCLIRuntimesAndArtideckSubpageRender(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	host.kongCLI = map[string]KongCLIStatusSnapshot{
		kit.LocalServerID: {
			SupportedTarget: true,
			Loaded:          true,
			State:           agentproto.KongCLICommandState{Supported: true, InstalledPath: "/usr/local/bin/kong", OnPath: true},
		},
	}
	host.codexBin.Binary = agentproto.ProviderBinaryState{
		Driver:           agentproto.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.9.0",
		ManagedInstalled: true,
		ManagedVersion:   "0.9.0",
		Source:           agentproto.BinarySourceManaged,
		CanRemoveManaged: true,
		CanRemove:        true,
	}
	host.codexBin.BinaryLoaded = true
	host.extSnap = ExtensionCatalogSnapshot{
		PreviewSID: kit.LocalServerID,
		Catalog:    kongrpc.BuiltInExtensionCatalog(),
		Installed: []kongrpc.ExtensionStatusInfo{{
			Record: kongrpc.ExtensionRecord{
				ID:             "artideck",
				Enabled:        true,
				Source:         "official_catalog",
				CurrentVersion: "0.4.2",
			},
		}},
	}
	s := New(host)
	s.Navigate(CategoryIndex("integrations"))
	s.ConfirmCodexBinaryUninstall()
	if !s.CLIRuntimes.CodexConfirmOpen {
		t.Fatal("expected Codex uninstall confirm dialog to open")
	}

	tt := ui.NewTester(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
		s.renderOverlays(c, p)
	}, 920, 640)
	tt.Frame()
	tx := locales.In("en")
	if !tt.HasText(tx.CodexBinTitle()) || !tt.HasText(tx.CodexBinUninstallConfirmTitle()) {
		t.Fatalf("expected Codex CLI row and Codex uninstall dialog, texts=%v", tt.Texts())
	}

	s.CLIRuntimes.CodexConfirmOpen = false
	s.Navigate(CategoryIndex("tools"))
	tt.Frame()
	if !tt.HasText(tx.KongCliTitle()) {
		t.Fatalf("expected Kong CLI row in tools category, texts=%v", tt.Texts())
	}

	s.NavigateSubpage("plugin_artideck")
	tt.Frame()
	if !tt.HasText(tx.ExtWorkflowModeLabel()) {
		t.Fatalf("expected Artideck subpage controls, texts=%v", tt.Texts())
	}
	_ = time.Second
}

var artideckLANTestNetworks = []kongrpc.ArtideckLANNetwork{
	{ID: "wired", Interface: "en0", IP: "192.168.1.20", Subnet: "192.168.1.0/24"},
	{ID: "wireless", Interface: "en1", IP: "192.168.2.20", Subnet: "192.168.2.0/24"},
}

func newArtideckLANSettingsTester(lan *kongrpc.ArtideckLANStatus) (*ui.Tester, *Controller, *fakeHost) {
	host := newFakeHost()
	host.extSnap.Installed = []kongrpc.ExtensionStatusInfo{{
		Record:      kongrpc.ExtensionRecord{ID: agentproto.ArtideckPluginID, Enabled: true, Source: "official_catalog"},
		ArtideckLAN: lan,
	}}
	s := New(host)
	s.Navigate(CategoryIndex("tools"))
	s.NavigateSubpage("plugin_artideck")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
	}, 920, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	return tt, s, host
}

func artideckLANControl(t *testing.T, tt *ui.Tester, role ui.Role, name string) ui.AccessInfo {
	t.Helper()
	control, ok := tt.AccessByRole(role, name)
	if !ok || control.Bounds.W <= 0 || control.Bounds.H <= 0 {
		t.Fatalf("missing visible %s control: %v", name, tt.Texts())
	}
	return control
}

func clickArtideckLANControl(t *testing.T, tt *ui.Tester, role ui.Role, name string) {
	t.Helper()
	r := artideckLANControl(t, tt, role, name).Bounds
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
}

func snapshotArtideckLANSettings(t *testing.T, tt *ui.Tester, state string) {
	t.Helper()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "settings-artideck-lan-"+state+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestArtideckLANSettingsSingleNetworkAndConfirmedLink(t *testing.T) {
	t.Parallel()
	tt, _, host := newArtideckLANSettingsTester(nil)
	tx := host.Msg()
	switchName, copyName := tx.ExtArtideckLANAccess(), tx.ExtArtideckLANCopyLink()
	if _, ok := tt.AccessByRole(ui.RoleSwitch, switchName); ok {
		t.Fatal("an older daemon without LAN status should not show the switch")
	}

	ext := &host.extSnap.Installed[0]
	ext.ArtideckLAN = &kongrpc.ArtideckLANStatus{State: kongrpc.ArtideckLANOff}
	tt.Frame()
	if !tt.HasText(tx.ExtArtideckLANDescription()) || !tt.HasText(tx.ExtArtideckLANNoNetwork()) {
		t.Fatalf("missing HTTP warning or zero-network explanation: %v", tt.Texts())
	}
	clickArtideckLANControl(t, tt, ui.RoleSwitch, switchName)
	if len(host.artideckLANEdits) != 0 || artideckLANControl(t, tt, ui.RoleSwitch, switchName).Checked {
		t.Fatalf("LAN Access enabled with no network: %v", host.artideckLANEdits)
	}

	network := artideckLANTestNetworks[0]
	ext.ArtideckLAN = &kongrpc.ArtideckLANStatus{State: kongrpc.ArtideckLANOff, Networks: []kongrpc.ArtideckLANNetwork{network}}
	tt.Frame()
	clickArtideckLANControl(t, tt, ui.RoleSwitch, switchName)
	if want := []kongrpc.ArtideckLANConfig{{Enabled: true, Network: network.ID}}; !slices.Equal(host.artideckLANEdits, want) {
		t.Fatalf("single network should enable automatically: got %v, want %v", host.artideckLANEdits, want)
	}
	host.artideckLANPending = true
	tt.Frame()
	if sw := artideckLANControl(t, tt, ui.RoleSwitch, switchName); sw.Checked || !sw.Busy || !sw.Disabled {
		t.Fatalf("switch changed before the daemon confirmed: %+v", sw)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, copyName); ok {
		t.Fatal("copy is visible before LAN access is ready")
	}

	const address = "http://192.168.1.20:3456"
	ext.ArtideckLAN = &kongrpc.ArtideckLANStatus{Enabled: true, Networks: []kongrpc.ArtideckLANNetwork{network}, Selection: network.ID, URL: address, State: kongrpc.ArtideckLANReady}
	host.artideckLANPending = false
	tt.Frame()
	if !artideckLANControl(t, tt, ui.RoleSwitch, switchName).Checked || !tt.HasText(address) {
		t.Fatalf("confirmed switch or URL is missing: %v", tt.Texts())
	}
	snapshotArtideckLANSettings(t, tt, "ready")
	clickArtideckLANControl(t, tt, ui.RoleButton, copyName)
	if host.artideckLANCopies != 1 {
		t.Fatalf("Copy LAN link did not request a fresh link: %d", host.artideckLANCopies)
	}
	clickArtideckLANControl(t, tt, ui.RoleSwitch, switchName)
	if want := []kongrpc.ArtideckLANConfig{{Enabled: true, Network: network.ID}, {}}; !slices.Equal(host.artideckLANEdits, want) {
		t.Fatalf("disable should send one update with no new network: got %v, want %v", host.artideckLANEdits, want)
	}
	if !artideckLANControl(t, tt, ui.RoleSwitch, switchName).Checked {
		t.Fatal("switch turned off before the daemon confirmed")
	}
}

func TestArtideckLANSettingsPickerAndTargetChange(t *testing.T) {
	t.Parallel()
	networks := artideckLANTestNetworks
	off := &kongrpc.ArtideckLANStatus{State: kongrpc.ArtideckLANOff, Networks: networks}
	tt, ctrl, host := newArtideckLANSettingsTester(off)
	tx := host.Msg()
	switchName, pickerName := tx.ExtArtideckLANAccess(), tx.ExtArtideckLANNetwork()
	label := func(n kongrpc.ArtideckLANNetwork) string {
		return tx.ExtArtideckLANNetworkOption(n.Interface, n.IP, n.Subnet)
	}
	open := func() {
		t.Helper()
		clickArtideckLANControl(t, tt, ui.RoleSwitch, switchName)
		if !artideckLANControl(t, tt, ui.RolePopUpButton, pickerName).Expanded || artideckLANControl(t, tt, ui.RoleSwitch, switchName).Checked {
			t.Fatal("enabling with multiple networks must open the picker without turning on the switch")
		}
		for _, n := range networks {
			artideckLANControl(t, tt, ui.RoleOption, label(n))
		}
		if len(host.artideckLANEdits) > 0 {
			t.Fatalf("configuration was sent before choosing a network: %v", host.artideckLANEdits)
		}
	}
	assertNoPicker := func() {
		t.Helper()
		if _, ok := tt.AccessByRole(ui.RolePopUpButton, pickerName); ok {
			t.Fatal("unconfirmed network picker is still visible")
		}
	}

	open()
	snapshotArtideckLANSettings(t, tt, "choose-network")
	tt.Key(0, ui.KeyEscape)
	assertNoPicker()
	open()
	remote := ctrl.RemoteDeviceSettings("remote-lan-test")
	remote.ExtCatalogState.Extensions = slices.Clone(host.extSnap.Installed)
	ctrl.SelectSettingsTargetDevice("remote-lan-test")
	tt.Frame()
	artideckLANControl(t, tt, ui.RoleSwitch, switchName)
	assertNoPicker()
	ctrl.SelectSettingsTargetDevice(kit.LocalServerID)
	tt.Frame()
	assertNoPicker()

	open()
	clickArtideckLANControl(t, tt, ui.RoleOption, label(networks[1]))
	if want := []kongrpc.ArtideckLANConfig{{Enabled: true, Network: networks[1].ID}}; !slices.Equal(host.artideckLANEdits, want) {
		t.Fatalf("the picker must set both fields in one update: got %v, want %v", host.artideckLANEdits, want)
	}
	assertNoPicker()
	if artideckLANControl(t, tt, ui.RoleSwitch, switchName).Checked {
		t.Fatal("network selection turned on the switch before confirmation")
	}

	host.extSnap.Installed[0].ArtideckLAN = &kongrpc.ArtideckLANStatus{
		Enabled: true, State: kongrpc.ArtideckLANReady, Networks: networks, Selection: networks[1].ID, URL: "http://192.168.2.20:3456",
	}
	tt.Frame()
	clickArtideckLANControl(t, tt, ui.RolePopUpButton, pickerName)
	clickArtideckLANControl(t, tt, ui.RoleOption, label(networks[0]))
	if want := []kongrpc.ArtideckLANConfig{{Enabled: true, Network: networks[1].ID}, {Enabled: true, Network: networks[0].ID}}; !slices.Equal(host.artideckLANEdits, want) {
		t.Fatalf("expected a network switch without disabling LAN Access: got %v, want %v", host.artideckLANEdits, want)
	}
	if got := artideckLANControl(t, tt, ui.RolePopUpButton, pickerName).Value; got != label(networks[1]) {
		t.Fatalf("network choice changed before the daemon confirmed: %q", got)
	}
}

func TestArtideckLANSettingsPhonePicker(t *testing.T) {
	t.Parallel()
	networks := artideckLANTestNetworks
	tt, _, host := newArtideckLANSettingsTester(&kongrpc.ArtideckLANStatus{State: kongrpc.ArtideckLANOff, Networks: networks})
	tt.SetSize(390, 800)
	tt.Frame()
	tx := host.Msg()
	clickArtideckLANControl(t, tt, ui.RoleSwitch, tx.ExtArtideckLANAccess())
	n := networks[0]
	option := tx.ExtArtideckLANNetworkOption(n.Interface, n.IP, n.Subnet)
	artideckLANControl(t, tt, ui.RoleOption, option)
	snapshotArtideckLANSettings(t, tt, "phone-picker")
	clickArtideckLANControl(t, tt, ui.RoleOption, option)
	if want := []kongrpc.ArtideckLANConfig{{Enabled: true, Network: n.ID}}; !slices.Equal(host.artideckLANEdits, want) {
		t.Fatalf("phone picker didn't configure the chosen network: got %v, want %v", host.artideckLANEdits, want)
	}
	if _, ok := tt.AccessByRole(ui.RoleOption, option); ok {
		t.Fatal("phone picker did not close after selection")
	}
}

func TestArtideckLANSettingsUnavailableStatesAndSearch(t *testing.T) {
	t.Parallel()
	tt, ctrl, host := newArtideckLANSettingsTester(nil)
	tx := host.Msg()
	for _, tc := range []struct {
		state kongrpc.ArtideckLANState
		text  string
	}{
		{kongrpc.ArtideckLANUnavailable, tx.ExtArtideckLANUnavailable()},
		{kongrpc.ArtideckLANNoNetwork, tx.ExtArtideckLANUnavailable()},
		{kongrpc.ArtideckLANBindFailed, tx.ExtArtideckLANBindFailed()},
		{kongrpc.ArtideckLANInactive, tx.ExtArtideckLANInactive()},
		{kongrpc.ArtideckLANSelectNetwork, tx.ExtArtideckLANChooseNetwork()},
	} {
		lan := &kongrpc.ArtideckLANStatus{Enabled: true, State: tc.state, Networks: artideckLANTestNetworks}
		if tc.state == kongrpc.ArtideckLANNoNetwork {
			lan.Networks = nil
			lan.Selection = artideckLANTestNetworks[0].ID
		}
		host.extSnap.Installed[0].ArtideckLAN = lan
		tt.Frame()
		if !tt.HasText(tc.text) || !artideckLANControl(t, tt, ui.RoleSwitch, tx.ExtArtideckLANAccess()).Checked {
			t.Fatalf("status %q must explain the failure without resetting the preference: %v", tc.state, tt.Texts())
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, tx.ExtArtideckLANCopyLink()); ok {
			t.Fatalf("copy is available when LAN status is %q", tc.state)
		}
	}
	for _, query := range []string{"Artideck LAN Access", "局域网访问"} {
		ctrl.Nav.Query = query
		if !ctrl.Matches(Categories[CategoryIndex("tools")], tx) {
			t.Errorf("Settings search missed Plugins & Tools for %q", query)
		}
	}
}

func TestArtideckLANQRPopoverAndUpdateProgressText(t *testing.T) {
	t.Parallel()
	network := artideckLANTestNetworks[0]
	ready := &kongrpc.ArtideckLANStatus{
		Enabled:   true,
		Networks:  []kongrpc.ArtideckLANNetwork{network},
		Selection: network.ID,
		URL:       "http://192.168.1.20:3456",
		State:     kongrpc.ArtideckLANReady,
	}
	tt, _, host := newArtideckLANSettingsTester(ready)
	tx := host.Msg()
	tt.Frame()
	if !tt.HasText(tx.ExtArtideckLANAddressHint()) {
		t.Fatalf("expected LAN address hint text to be visible: %v", tt.Texts())
	}
	clickArtideckLANControl(t, tt, ui.RoleButton, tx.ExtArtideckLANQRCode())
	if host.artideckLANCopies != 1 {
		t.Fatalf("expected QR Code button to issue a one-time LAN link, got %d", host.artideckLANCopies)
	}
	if !tt.HasText(tx.ExtArtideckLANQRHint()) {
		t.Fatalf("expected QR Code popover hint to render: %v", tt.Texts())
	}

	got := artideckApplyingStatusText(tx, kongrpc.ExtensionStatusInfo{
		UpdateState:         "applying",
		UpdatePhase:         "downloading_runtime",
		UpdateTargetVersion: "1.122.0",
		RuntimeVersion:      "1.121.1",
	})
	if want := tx.ExtArtideckUpdateDownloadingRuntime() + " (v1.121.1 → v1.122.0)"; got != want {
		t.Fatalf("artideckApplyingStatusText = %q, want %q", got, want)
	}
}
