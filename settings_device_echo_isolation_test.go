package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/testpreview"
)

func seedTwoMachineSettingsApp(t *testing.T) (*app, *remoteDeviceSettingsState) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.prefs.Interface.FavoriteModels = []string{
		"codex:local-codex-model",
		"claude:local-claude-model",
	}
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.BaseURL = "https://local-translate.example/v1"
	a.prefs.Translation.Model = "local-translate-model"

	a.server.connected = true
	a.server.status = kongd.ServerStatus{
		Running:     true,
		Version:     "0.1.0-local",
		APIRevision: kongd.APIRevision,
	}

	a.agent.daemonLoaded = true
	a.agent.daemon = agentsvc.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex-local",
		Models: []agentsvc.ModelOption{
			{
				Model:                  "local-codex-model",
				DisplayName:            "Local Codex Model",
				IsDefault:              true,
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	}
	a.applyClaudeStatus(localServerID, agentsvc.ClaudeStatus{
		Installed:  true,
		AuthStatus: agentsvc.ClaudeAuthStatusAuthenticated,
		Probed:     true,
		Models: []agentsvc.ModelOption{
			{
				Model:                  "local-claude-model",
				DisplayName:            "Local Claude Model",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	})
	a.agent.binaryLoaded = true
	a.agent.binary = agentsvc.CodexBinaryState{
		Driver:           agentsvc.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.100.0", // intentionally older than 0.165.0 to expose local footnote leak
		Phase:            agentsvc.BinaryPhaseIdle,
	}

	// Local projects & scheduled tasks
	localIdx := agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{
			{ID: "proj-local", Name: "LocalRepo", RootPath: "/tmp/local-repo"},
		},
	}
	a.recordServerAgentIndex(localServerID, localIdx)
	a.applyScheduledTasksList(localServerID, agentsvc.ScheduledTaskListResult{
		TimeZone: "UTC",
		Tasks: []agentsvc.ScheduledTask{
			{
				ID:        "task-local",
				Title:     "Local Morning Sync",
				Prompt:    "Sync local repo",
				Enabled:   true,
				ProjectID: "proj-local",
				Engine:    agentsvc.EngineCodex,
				Schedule:  agentsvc.ScheduledTaskSchedule{Type: agentsvc.ScheduleTypeFixedTime, TimeOfDay: "09:00"},
			},
		},
	})

	// Remote "dev" host
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{
		{ID: "dev-host", Label: "dev", Endpoints: []string{"https://10.0.0.2:8421"}},
	}
	a.hub.conns["dev-host"] = &serverConnState{
		record:        a.hub.hosts[0],
		connected:     true,
		transportKind: "lan",
		status: kongd.ServerStatus{
			Running: true,
			Version: "0.9.9-dev",
		},
		claudeStatus: agentsvc.ClaudeStatus{
			Installed:  true,
			AuthStatus: agentsvc.ClaudeAuthStatusAuthenticated,
			Probed:     true,
			Models: []agentsvc.ModelOption{
				{
					Model:                  "dev-claude-model",
					DisplayName:            "Dev Claude Model",
					IsDefault:              true,
					DefaultReasoningEffort: "high",
					SupportedEfforts:       []string{"low", "medium", "high"},
				},
			},
		},
		claudeLoaded: true,
	}
	a.hub.mu.Unlock()

	remoteIdx := agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{
			{ID: "proj-dev", Name: "DevRepo", RootPath: "/srv/dev-repo"},
		},
	}
	a.recordServerAgentIndex("dev-host", remoteIdx)
	a.applyScheduledTasksList("dev-host", agentsvc.ScheduledTaskListResult{
		TimeZone: "UTC",
		Tasks: []agentsvc.ScheduledTask{
			{
				ID:        "task-dev",
				Title:     "Dev Issue Triage",
				Prompt:    "Triage dev issues",
				Enabled:   true,
				ProjectID: "proj-dev",
				Engine:    agentsvc.EngineCodex,
				Schedule:  agentsvc.ScheduledTaskSchedule{Type: agentsvc.ScheduleTypeFixedTime, TimeOfDay: "10:00"},
			},
		},
	})

	devSt := a.remoteDeviceSettings("dev-host")
	devSt.statusLoaded = true
	devSt.draftReady = true
	devSt.status = kongd.ServerStatus{Running: true, Version: "0.9.9-dev"}
	devSt.prefsLoaded = true
	devPrefs := defaultPreferences()
	devPrefs.Interface.FavoriteModels = []string{"claude:dev-claude-model"}
	devPrefs.Translation.Enabled = true
	devPrefs.Translation.BaseURL = "https://dev-translate.example/v1"
	devPrefs.Translation.Model = "dev-translate-model"
	devSt.prefs = devPrefs
	devSt.codexBinaryLoaded = true
	devSt.codexBinary = agentsvc.CodexBinaryState{
		Driver:           agentsvc.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.200.0", // newer than 0.165.0
		Phase:            agentsvc.BinaryPhaseIdle,
	}
	devSt.experimentalLoaded = true
	devSt.experimental = agentsvc.ExperimentalState{
		Config: agentsvc.ExperimentalConfig{PromptSuggestions: true},
	}
	return a, devSt
}

func TestSettingsScheduledTasksScopedToSelectedDevice(t *testing.T) {
	a, devSt := seedTwoMachineSettingsApp(t)
	a.selectSettingsTargetDevice("dev-host")
	a.settings.navigate(settingsCategoryIndex("scheduled_tasks"))

	tt := testpreview.NewTester(t, a.settingsView, 920, 640)
	tt.Frame()

	// 1. Task list must show ONLY dev-host tasks, NOT local tasks.
	if !tt.HasText("Dev Issue Triage") {
		t.Fatalf("expected dev task on Scheduled tasks page, texts=%v", tt.Texts())
	}
	if tt.HasText("Local Morning Sync") {
		t.Fatalf("local task leaked into dev-host Scheduled tasks page, texts=%v", tt.Texts())
	}

	// 2. Clicking "New task" must default draft.serverID to dev-host, NOT local.
	click(t, tt, "New task")
	tt.Frame()
	if got := a.settings.schedTasks.draft.serverID; got != "dev-host" {
		t.Fatalf("New task draft.serverID = %q, want %q", got, "dev-host")
	}
	a.settings.schedTasks.editorOpen = false
	tt.Frame()

	// 3. Editing dev-host task and opening Model picker:
	//    - Codex catalog must NOT leak local Mac's Codex models ("Local Codex Model").
	//    - Once dev-host's Codex status arrives, it must echo "Dev Codex Model" without leaking local.
	//    - Favorites must echo dev-host's favorites ("Dev Claude Model"), NOT local's ("Local Codex Model"/"Local Claude Model").
	a.openEditScheduledTaskEditor("dev-host", a.scheduledTasksStateForServer("dev-host").tasks[0])
	a.settings.schedTasks.pickerOpen = true
	a.settings.schedTasks.pickerListOpen = true
	a.settings.schedTasks.pickerScope = agentsvc.EngineCodex
	tt.Frame()
	if tt.HasText("Local Codex Model") {
		t.Fatalf("local Codex model leaked into dev-host scheduled task model picker, texts=%v", tt.Texts())
	}

	a.applyCodexStatus("dev-host", agentsvc.DaemonStatus{
		Running:   true,
		CodexPath: "/srv/bin/codex-dev",
		Models: []agentsvc.ModelOption{
			{
				Model:                  "dev-codex-model",
				DisplayName:            "Dev Codex Model",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	})
	tt.Frame()
	if !tt.HasText("Dev Codex Model") {
		t.Fatalf("expected dev-host Codex model in picker after applyCodexStatus, texts=%v", tt.Texts())
	}
	if tt.HasText("Local Codex Model") {
		t.Fatalf("local Codex model leaked after remote applyCodexStatus, texts=%v", tt.Texts())
	}
	if len(a.agent.daemon.Models) != 1 || a.agent.daemon.Models[0].Model != "local-codex-model" {
		t.Fatalf("remote applyCodexStatus clobbered local daemon models: %+v", a.agent.daemon.Models)
	}

	a.settings.schedTasks.pickerScope = composerScopeFavorites
	a.settings.schedTasks.pickerFavOnly = true
	tt.Frame()
	if !tt.HasText("Dev Claude Model") {
		t.Fatalf("expected dev-host favorite model in picker, texts=%v", tt.Texts())
	}
	if tt.HasText("Local Codex Model") || tt.HasText("Local Claude Model") {
		t.Fatalf("local favorites leaked into dev-host scheduled task model picker, texts=%v", tt.Texts())
	}

	// Toggling a favorite in dev-host's editor must mutate devSt.prefs, NOT local a.prefs.
	a.settings.schedTasks.pickerScope = agentsvc.EngineClaude
	a.settings.schedTasks.pickerFavOnly = false
	tt.Frame()
	if star, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentModelFavoriteRemove()); ok {
		tt.ClickAt(star.Bounds.X+star.Bounds.W/2, star.Bounds.Y+star.Bounds.H/2)
		tt.Frame()
		if len(devSt.prefs.Interface.FavoriteModels) != 0 {
			t.Fatalf("expected dev-host favorite to be removed, got %v", devSt.prefs.Interface.FavoriteModels)
		}
		if len(a.prefs.Interface.FavoriteModels) != 2 {
			t.Fatalf("toggling dev-host favorite mutated local favorites: %v", a.prefs.Interface.FavoriteModels)
		}
	}
}

func TestSettingsIntegrationsHistoryImportAndTranslationScopedToDevice(t *testing.T) {
	a, devSt := seedTwoMachineSettingsApp(t)
	a.applyCodexStatus("dev-host", agentsvc.DaemonStatus{
		Running: true,
		Models: []agentsvc.ModelOption{
			{
				Model:                  "dev-codex-model",
				DisplayName:            "Dev Codex Model",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	})
	a.agent.profiles = []agentsvc.ExecutionProfile{
		{
			ID:                 agentsvc.ProfileSlotExecutor,
			ProviderInstanceID: "codex:default",
			Driver:             agentsvc.DriverCodex,
			Model:              "local-codex-model",
			Effort:             "medium",
		},
	}
	devSt.profilesLoaded = true
	devSt.profiles = []agentsvc.ExecutionProfile{
		{
			ID:                 agentsvc.ProfileSlotExecutor,
			ProviderInstanceID: "codex:default",
			Driver:             agentsvc.DriverCodex,
			Model:              "dev-codex-model",
			Effort:             "high",
		},
	}
	a.selectSettingsTargetDevice("dev-host")
	a.settings.navigate(settingsCategoryIndex("integrations"))

	// Execution Profiles display name must resolve from dev-host's Codex catalog, not local.
	if got := a.profileModelDisplayName(a.msg(), agentsvc.DriverCodex, "codex:default", "dev-codex-model"); got != "Dev Codex Model" {
		t.Fatalf("dev-host profileModelDisplayName = %q, want %q", got, "Dev Codex Model")
	}
	if got := a.profileModelDisplayName(a.msg(), agentsvc.DriverCodex, "codex:default", "local-codex-model"); got == "Local Codex Model" {
		t.Fatalf("dev-host profileModelDisplayName leaked local Codex catalog: %q", got)
	}

	// History Import project options must ONLY list dev-host projects.
	opts := a.historyImportProjectOptions(a.msg())
	for _, opt := range opts {
		if strings.Contains(opt.Label, "LocalRepo") || opt.Value == "proj-local" {
			t.Fatalf("local project leaked into dev-host History Import options: %+v", opts)
		}
	}
	if len(opts) != 1 || opts[0].Value != "@dev-host/proj-dev" {
		t.Fatalf("unexpected dev-host History Import options: %+v", opts)
	}

	// Translation card must echo dev-host's BaseURL and Model, and mutations must target devSt.prefs only.
	tt := testpreview.NewTester(t, a.settingsView, 920, 900)
	tt.Frame()
	if a.translation.baseURLDraft != "https://dev-translate.example/v1" {
		t.Fatalf("translation baseURLDraft = %q, want dev-host URL", a.translation.baseURLDraft)
	}
	if a.translation.modelDraft != "dev-translate-model" {
		t.Fatalf("translation modelDraft = %q, want dev-host model", a.translation.modelDraft)
	}
	a.withTargetSettingsAction("dev-host", func() {
		a.prefs.Translation.Enabled = false
		a.preferencesChanged()
	})
	if devSt.prefs.Translation.Enabled {
		t.Fatalf("expected dev-host translation Enabled=false after targeted toggle")
	}
	if !a.prefs.Translation.Enabled {
		t.Fatalf("toggling dev-host translation mutated local Translation.Enabled")
	}

	// Switching back to local must immediately re-echo local's BaseURL and Model.
	a.selectSettingsTargetDevice(localServerID)
	tt.Frame()
	if a.translation.baseURLDraft != "https://local-translate.example/v1" {
		t.Fatalf("translation baseURLDraft after switching back to local = %q, want local URL", a.translation.baseURLDraft)
	}
	if devSt.prefs.Translation.BaseURL != "https://dev-translate.example/v1" {
		t.Fatalf("dev-host translation prefs mutated: %q", devSt.prefs.Translation.BaseURL)
	}
}

func TestSettingsAdvancedGeneralNotificationsScopedToDevice(t *testing.T) {
	a, devSt := seedTwoMachineSettingsApp(t)
	a.notices.permission = "denied"
	a.updater.phase = updatePhaseAvailable
	a.updater.availableVersion = "9.9.9-local-only"
	a.prefs.Updates.Channel = "stable"
	a.prefs.Notifications.System = true
	a.prefs.Interface.FontSize = 15
	devSt.prefs.Updates.Channel = "beta"
	devSt.prefs.Notifications.System = false
	devSt.prefs.Interface.FontSize = 18
	a.selectSettingsTargetDevice("dev-host")

	tt := testpreview.NewTester(t, a.settingsView, 920, 760)

	// 1. General -> Updates must NOT echo local Mac's pending update version/action for dev-host.
	a.settings.navigate(settingsCategoryIndex("general"))
	tt.Frame()
	if tt.HasText("9.9.9-local-only") {
		t.Fatalf("local updater availableVersion leaked into dev-host General -> Updates, texts=%v", tt.Texts())
	}

	// 2. Notifications must NOT echo local Mac's denied macOS system notification permission.
	a.settings.navigate(settingsCategoryIndex("notifications"))
	tt.Frame()
	if tt.HasText(a.msg().NotifSystemPermission()) {
		t.Fatalf("local macOS notification permission row leaked into dev-host Notifications, texts=%v", tt.Texts())
	}

	// 3. Advanced & Developer must NOT echo local Creation Mode, local Codex <0.165 footnote, or local Logs storage,
	//    and Labs Prompt Suggestions must echo devSt.experimental.Config.PromptSuggestions (true, while local is false).
	a.settings.navigate(settingsCategoryIndex("advanced"))
	tt.Frame()
	if tt.HasText(a.msg().CreationDevCardTitle()) {
		t.Fatalf("local Creation Mode section leaked into dev-host Advanced settings, texts=%v", tt.Texts())
	}
	if tt.HasText(a.msg().LogsStorageTitle()) {
		t.Fatalf("local Logs storage section leaked into dev-host Advanced settings, texts=%v", tt.Texts())
	}
	if tt.HasText("0.100.0") {
		t.Fatalf("local Codex version 0.100.0 leaked into dev-host Labs footnote, texts=%v", tt.Texts())
	}
	if sw, ok := tt.AccessByRole(ui.RoleSwitch, a.msg().ExperimentalPromptSuggestionsTitle()); !ok || !sw.Checked {
		t.Fatalf("dev-host Prompt Suggestions switch ok=%v checked=%v, want true", ok, sw.Checked)
	}

	// 4. Remote updateChannelChanged, notificationPreferencesChanged, and resetAllSettings must NOT mutate local state.
	a.withTargetSettingsAction("dev-host", func() {
		a.prefs.Updates.Channel = "stable"
		a.updateChannelChanged()
		a.prefs.Notifications.System = true
		a.notificationPreferencesChanged()
		a.resetAllSettings(tt.Now())
	})
	if a.updater.phase != updatePhaseAvailable || a.updater.availableVersion != "9.9.9-local-only" {
		t.Fatalf("remote updateChannelChanged mutated local updater: phase=%v ver=%q", a.updater.phase, a.updater.availableVersion)
	}
	if a.prefs.Interface.FontSize != 15 {
		t.Fatalf("remote resetAllSettings mutated local FontSize: got %v, want 15", a.prefs.Interface.FontSize)
	}
	if devSt.prefs.Interface.FontSize == 18 {
		t.Fatalf("remote resetAllSettings did not reset devSt.prefs.Interface.FontSize")
	}
	// Reset completion banner must be scoped to dev-host and NOT echo on local.
	a.selectSettingsTargetDevice(localServerID)
	tt.Frame()
	if tt.HasText(a.msg().AdvancedResetDone()) {
		t.Fatalf("dev-host reset-done footnote leaked onto local Advanced settings")
	}
}

func TestSettingsAllTabsCrossMachineEchoIsolation(t *testing.T) {
	a, devSt := seedTwoMachineSettingsApp(t)
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2 // Local is Dark
	a.prefs.Interface.ShellTheme = "Use theme"
	a.server.draft.IrohRelays = []kongd.CustomIrohRelay{
		{ID: "r-local", Name: "Local Relay", URL: "https://local-relay.example", Enabled: true},
	}
	localCustom := newImportedTheme("Local Custom Dark")
	localCustom.ID = "custom-local"
	localCustom.Appearance = "dark"
	a.prefs.Themes.Custom = []AppTheme{localCustom}

	devSt.draft.IrohRelays = []kongd.CustomIrohRelay{
		{ID: "r-dev", Name: "Dev Relay", URL: "https://dev-relay.example", Enabled: true},
	}
	devSt.prefs.Interface.Language = "" // Follow System on dev
	devSt.prefs.Interface.Scheme = 1    // Remote is Light
	devSt.prefs.Interface.ShellTheme = "Use theme"
	devSt.prefs.Interface.Material = 0
	devSt.prefs.Interface.Density = 0
	devSt.prefs.Interface.Motion = int(motionOverdrive)
	devSt.prefs.Interface.SidebarWidth = 310
	devCustom := newImportedTheme("Dev Custom Dark")
	devCustom.ID = "custom-dev"
	devCustom.Appearance = "dark"
	devSt.prefs.Themes.Custom = []AppTheme{devCustom}
	// Simulate stale r.mirrors (zeros/defaults) before an action runs.
	devSt.mirrors = settingsUIMirrors{material: 1, density: 1, motion: int(motionOff), sidebarWidth: 200}

	// 1. withTargetSettingsAction must sync mirrors from devSt.prefs first (not clobber them),
	//    and currentLocale() must stay on local "en" even if dev has "zh-Hans".
	devSt.prefs.Interface.Language = "zh-Hans"
	a.withTargetSettingsAction("dev-host", func() {
		if got := a.currentLocale(); got != "en" {
			t.Fatalf("currentLocale() inside remote action = %q, want local %q", got, "en")
		}
		a.prefs.Interface.FontSize = 17
		a.preferencesChanged()
	})
	if devSt.prefs.Interface.Material != 0 || devSt.prefs.Interface.Motion != int(motionOverdrive) || devSt.prefs.Interface.SidebarWidth != 310 {
		t.Fatalf("stale r.mirrors clobbered remote prefs: mat=%d motion=%d sw=%v",
			devSt.prefs.Interface.Material, devSt.prefs.Interface.Motion, devSt.prefs.Interface.SidebarWidth)
	}
	devSt.prefs.Interface.Language = ""

	// 2. Global settingsError must be scoped to its originating device.
	a.setSettingsErrorForServer("dev-host", "dev-only-error")
	a.selectSettingsTargetDevice(localServerID)
	if got := a.settingsErrorText(a.msg()); got != "" {
		t.Fatalf("dev-host settingsError leaked to local: %q", got)
	}
	a.selectSettingsTargetDevice("dev-host")
	if got := a.settingsErrorText(a.msg()); got != "dev-only-error" {
		t.Fatalf("expected dev-host settingsError on dev-host, got %q", got)
	}
	a.clearSettingsError()

	// 3. Devices: personalIrohRelaysSnapshot under dev-host must NOT echo local a.server.draft.IrohRelays.
	a.withTargetSettingsPrefs(func() {
		relays, _ := a.personalIrohRelaysSnapshot()
		if len(relays) != 1 || relays[0].Name != "Dev Relay" {
			t.Fatalf("remote personalIrohRelaysSnapshot = %+v, want Dev Relay only", relays)
		}
	})

	// 4. General: Follow System must not echo local autonym, and local-only Onboarding/Screensaver Start are hidden.
	tt := testpreview.NewTester(t, a.settingsView, 920, 900)
	a.settings.navigate(settingsCategoryIndex("general"))
	tt.Frame()
	if tt.HasText(a.msg().LanguageFollowSystemDesc(a.msg().LanguageAutonymEn())) {
		t.Fatalf("remote General language description leaked local Mac autonym")
	}
	if tt.HasText(a.msg().OnboardingSettingsOpen()) {
		t.Fatalf("local-only Onboarding Open button leaked onto dev-host General page")
	}
	if tt.HasText(a.msg().ScreensaverSettingsStart()) {
		t.Fatalf("local-only Screensaver Start button leaked onto dev-host General page")
	}

	// 5. Appearance: custom themes with equal count (1 vs 1) must NOT collide across devices!
	//    Warm local cache first, then inspect dev-host.
	a.selectSettingsTargetDevice(localServerID)
	a.settings.navigate(settingsCategoryIndex("appearance"))
	tt.Frame()
	if !tt.HasText("Local Custom Dark") {
		t.Fatalf("expected local custom theme on local Appearance page")
	}
	a.selectSettingsTargetDevice("dev-host")
	tt.Frame()
	if !tt.HasText("Dev Custom Dark") {
		t.Fatalf("expected Dev Custom Dark on dev-host Appearance page, texts=%v", tt.Texts())
	}
	if tt.HasText("Local Custom Dark") {
		t.Fatalf("Local Custom Dark leaked into dev-host Appearance page via sortedThemes cache")
	}

	// 6. Workspace -> Panes: local-only Apply Golden Ratio button must be hidden on dev-host.
	a.settings.navigate(settingsCategoryIndex("workspace"))
	a.settings.navigateSubpage("panes")
	tt.Frame()
	if tt.HasText(a.msg().PanesApplyGoldenBtn()) {
		t.Fatalf("local-only Apply Golden Ratio button leaked onto dev-host Workspace -> Panes")
	}

	// 7. Integrations: agentModelDisplayLabelForEngine must resolve remote Codex model,
	//    Translation drafts must resync when devSt.prefsLoaded transitions false -> true,
	//    and History Import / Profile status errors must be isolated per device.
	a.applyCodexStatus("dev-host", agentsvc.DaemonStatus{
		Running: true,
		Models: []agentsvc.ModelOption{
			{Model: "dev-codex-model", DisplayName: "Dev Codex Model", IsDefault: true},
		},
	})
	if got := a.agentModelDisplayLabelForEngine(a.msg(), "dev-host", agentsvc.EngineCodex, "dev-codex-model"); got != "Dev Codex Model" {
		t.Fatalf("agentModelDisplayLabelForEngine(dev-host, codex) = %q, want Dev Codex Model", got)
	}
	if got := a.agentModelDisplayLabelForEngine(a.msg(), "dev-host", agentsvc.EngineCodex, ""); got != "Dev Codex Model" {
		t.Fatalf("agentModelDisplayLabelForEngine(dev-host, codex, default) = %q, want Dev Codex Model", got)
	}

	// Simulate async Translation prefs load transition (false -> true):
	devSt.prefsLoaded = false
	devSt.prefs.Translation.BaseURL = ""
	devSt.prefs.Translation.Model = ""
	a.translation.draftsInitialized = false
	a.ensureTranslationSettingsDrafts("dev-host", &devSt.prefs)
	devSt.prefsLoaded = true
	devSt.prefs.Translation.BaseURL = "https://dev-async.example/v1"
	devSt.prefs.Translation.Model = "dev-async-model"
	a.ensureTranslationSettingsDrafts("dev-host", &devSt.prefs)
	if a.translation.baseURLDraft != "https://dev-async.example/v1" || a.translation.modelDraft != "dev-async-model" {
		t.Fatalf("translation drafts stayed stale after async remote prefs load: base=%q model=%q",
			a.translation.baseURLDraft, a.translation.modelDraft)
	}

	// History import state & profile error isolation:
	a.historyImportStateFor("dev-host").errText = "dev-import-fail"
	a.setProfileStatusError("dev-host", "dev-profile-fail")
	if a.historyImportStateFor(localServerID).errText != "" {
		t.Fatalf("dev-host history import error leaked to local")
	}
	if a.profileStatusErrorFor(localServerID) != "" {
		t.Fatalf("dev-host profile error leaked to local")
	}

	// 8. Terminal: preview card must reflect remote Scheme=1 (Light), NOT local Dark.
	a.settings.navigate(settingsCategoryIndex("terminal"))
	tt.Frame()
	if !tt.HasText(a.msg().SchemeLight()) {
		t.Fatalf("expected Light terminal preview badge for dev-host (Scheme=1), texts=%v", tt.Texts())
	}

	// 9. Shortcuts: navigating from shortcuts -> integrations must cancel recording.
	a.settings.navigate(settingsCategoryIndex("shortcuts"))
	a.shortcuts.recording = "client.font.increase"
	a.settings.navigate(settingsCategoryIndex("integrations"))
	a.shortcutSettingsDidNavigate()
	if a.shortcuts.recording != "" {
		t.Fatalf("expected shortcutSettingsDidNavigate() to cancel recording on navigating to integrations")
	}

	// 10. Archive & transient dialogs: switching device clears transient dialogs/queries, and disconnect invalidates remote *Loaded caches.
	a.settings.archiveQuery = "dev-only-query"
	a.settings.archiveDeleteOpen = true
	a.agent.binaryConfirmOpen = true
	a.settings.resetConfirmOpen = true
	a.selectSettingsTargetDevice(localServerID)
	if a.settings.archiveQuery != "" || a.settings.archiveDeleteOpen || a.agent.binaryConfirmOpen || a.settings.resetConfirmOpen {
		t.Fatalf("selectSettingsTargetDevice left stale transient modal/query state")
	}
	a.invalidateRemoteDeviceSettingsCache("dev-host")
	if devSt.prefsLoaded || devSt.statusLoaded || devSt.codexBinaryLoaded || devSt.experimentalLoaded {
		t.Fatalf("invalidateRemoteDeviceSettingsCache did not clear *Loaded flags")
	}
}

func TestModelPickerSWRFavoritesAndLoadingState(t *testing.T) {
	a, _ := seedTwoMachineSettingsApp(t)
	a.applyCodexStatus("dev-host", agentsvc.DaemonStatus{
		Running:   true,
		CodexPath: "/srv/bin/codex-dev",
		Models: []agentsvc.ModelOption{
			{Model: "dev-codex-model", DisplayName: "Dev Codex Model", IsDefault: true},
		},
	})
	a.applyAntigravityStatus("dev-host", agentsvc.AntigravityStatus{
		Installed: false,
	})

	// 1. Favorites on dev-host must filter out Mac-only ghost models (codex:local-codex-model,
	//    antigravity:mac-only-agy) while keeping models that actually exist on dev-host.
	a.prefs.Interface.FavoriteModels = []string{
		"codex:local-codex-model",
		"codex:dev-codex-model",
		"claude:dev-claude-model",
		"antigravity:mac-only-agy",
	}
	favs := a.favoriteComposerModelRows(a.msg(), "dev-host", true, agentsvc.EngineCodex)
	if len(favs) != 2 {
		t.Fatalf("dev-host favorites = %+v, want 2 valid dev-host models only", favs)
	}
	for _, fr := range favs {
		if fr.Value == "local-codex-model" || fr.Value == "mac-only-agy" {
			t.Fatalf("ghost Mac-only model leaked into dev-host favorites: %+v", fr)
		}
	}

	// 2. Model picker renders calm Loading indicator when engine catalog is actively fetching.
	a.hub.mu.Lock()
	a.hub.conns["dev-host"].daemonStatus = agentsvc.DaemonStatus{}
	a.hub.conns["dev-host"].daemonLoaded = false
	a.hub.conns["dev-host"].daemonLoading = true
	a.hub.mu.Unlock()

	if !a.modelCatalogLoadingForEngine("dev-host", agentsvc.EngineCodex) {
		t.Fatal("expected modelCatalogLoadingForEngine(dev-host, codex) == true while daemonLoading")
	}
	a.selectSettingsTargetDevice("dev-host")
	a.settings.navigate(settingsCategoryIndex("scheduled_tasks"))
	a.openEditScheduledTaskEditor("dev-host", a.scheduledTasksStateForServer("dev-host").tasks[0])
	a.settings.schedTasks.pickerOpen = true
	a.settings.schedTasks.pickerListOpen = true
	a.settings.schedTasks.pickerScope = agentsvc.EngineCodex
	a.settings.schedTasks.pickerFavOnly = false
	tt := testpreview.NewTester(t, a.settingsView, 920, 640)
	tt.Frame()
	if !tt.HasText(a.msg().ExplorerLoading()) {
		t.Fatalf("expected Loading indicator while dev-host Codex catalog is fetching, texts=%v", tt.Texts())
	}

	// 3. External CLI model cache failure must NOT permanently lock extModelsLoaded=true,
	//    and clearExternalEngineModelsCacheForServer must clear retry cooldown for that server only.
	a.ensureExtCLIMaps()
	devKey := a.externalEngineModelsKey("dev-host", agentsvc.EngineCursor)
	localKey := a.externalEngineModelsKey(localServerID, agentsvc.EngineCursor)
	a.agent.extModelsLoaded[localKey] = true
	a.agent.extModelsFailedAt[devKey] = tt.Now()
	if a.agent.extModelsLoaded[devKey] {
		t.Fatal("failed ext CLI fetch must not mark extModelsLoaded=true")
	}
	a.clearExternalEngineModelsCacheForServer("dev-host")
	if _, ok := a.agent.extModelsFailedAt[devKey]; ok {
		t.Fatal("clearExternalEngineModelsCacheForServer did not clear dev-host failedAt")
	}
	if !a.agent.extModelsLoaded[localKey] {
		t.Fatal("clearExternalEngineModelsCacheForServer cleared local server cache")
	}

	// 4. Remote codex_status_changed push must update dev-host without touching local.
	a.handleRemoteHostEvent("dev-host", a.serverGenFor("dev-host"), kongd.SequencedEvent{
		Type: "codex_status_changed",
		Data: []byte(`{"running":true,"codex_path":"/srv/bin/codex-v2","models":[{"model":"dev-codex-v2","display_name":"Dev Codex V2","is_default":true}]}`),
	})
	if st, ok := a.codexStatusForServer("dev-host"); !ok || len(st.Models) != 1 || st.Models[0].Model != "dev-codex-v2" {
		t.Fatalf("remote codex_status_changed did not update dev-host status: ok=%v st=%+v", ok, st)
	}
	if len(a.agent.daemon.Models) != 1 || a.agent.daemon.Models[0].Model != "local-codex-model" {
		t.Fatalf("remote codex_status_changed clobbered local Codex models: %+v", a.agent.daemon.Models)
	}
}
