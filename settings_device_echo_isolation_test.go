package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func seedTwoMachineSettingsApp(t *testing.T) (*app, *settingsui.RemoteDeviceSettingsState) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.FavoriteModels = []string{
		"codex:local-codex-model",
		"claude:local-claude-model",
	}
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.BaseURL = "https://local-translate.example/v1"
	a.prefs.Translation.Model = "local-translate-model"
	a.gw.Mu.Lock()
	a.gw.NodeConfigs[localServerID] = kongproto.NodeConfig{
		Version: 2,
		Integrations: kongproto.NodeIntegrationsConfig{
			FavoriteModels: []string{
				"codex:local-codex-model",
				"claude:local-claude-model",
			},
		},
		Translation: kongproto.NodeTranslationServiceConfig{
			Enabled: true,
			BaseURL: "https://local-translate.example/v1",
			Model:   "local-translate-model",
		},
	}
	a.gw.NodeConfigs["dev-host"] = kongproto.NodeConfig{
		Version: 2,
		Integrations: kongproto.NodeIntegrationsConfig{
			FavoriteModels: []string{
				"claude:dev-claude-model",
			},
		},
		Translation: kongproto.NodeTranslationServiceConfig{
			Enabled: true,
			BaseURL: "https://dev-translate.example/v1",
			Model:   "dev-translate-model",
		},
	}
	a.gw.Mu.Unlock()

	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{
		Running:     true,
		Version:     "0.1.0-local",
		APIRevision: kongproto.APIRevision,
	}

	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex-local",
		Models: []agentproto.ModelOption{
			{
				Model:                  "local-codex-model",
				DisplayName:            "Local Codex Model",
				IsDefault:              true,
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	}
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed:  true,
		AuthStatus: agentproto.ClaudeAuthStatusAuthenticated,
		Probed:     true,
		Models: []agentproto.ModelOption{
			{
				Model:                  "local-claude-model",
				DisplayName:            "Local Claude Model",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	})
	a.chatCtrl().State.BinCodex.BinaryLoaded = true
	a.chatCtrl().State.BinCodex.Binary = agentproto.ProviderBinaryState{
		Driver:           agentproto.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.100.0", // intentionally older than 0.165.0 to expose local footnote leak
		Phase:            agentproto.BinaryPhaseIdle,
	}

	// Local projects & scheduled tasks
	localIdx := agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "proj-local", Name: "LocalRepo", RootPath: "/tmp/local-repo"},
		},
	}
	a.gwMgr().RecordServerAgentIndex(localServerID, localIdx)
	a.scheduledTasks().ApplyList(localServerID, agentproto.ScheduledTaskListResult{
		TimeZone: "UTC",
		Tasks: []agentproto.ScheduledTask{
			{
				ID:        "task-local",
				Title:     "Local Morning Sync",
				Prompt:    "Sync local repo",
				Enabled:   true,
				ProjectID: "proj-local",
				Engine:    agentproto.EngineCodex,
				Schedule:  agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "09:00"},
			},
		},
	})

	// Remote "dev" host
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{
		{ID: "dev-host", Label: "dev", Endpoints: []string{"https://10.0.0.2:8421"}},
	}
	a.gw.Nodes["dev-host"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        a.gw.Hosts[0],
		Connected:     true,
		TransportKind: "lan",
		Status: kongproto.ServerStatus{
			Running: true,
			Version: "0.9.9-dev",
		},
		Providers: meshNodeProviderSnapshots{
			ClaudeStatus: agentproto.ClaudeStatus{
				Installed:  true,
				AuthStatus: agentproto.ClaudeAuthStatusAuthenticated,
				Probed:     true,
				Models: []agentproto.ModelOption{
					{
						Model:                  "dev-claude-model",
						DisplayName:            "Dev Claude Model",
						IsDefault:              true,
						DefaultReasoningEffort: "high",
						SupportedEfforts:       []string{"low", "medium", "high"},
					},
				},
			},
			ClaudeLoaded: true,
		},
	}}
	a.gw.Mu.Unlock()

	remoteIdx := agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "proj-dev", Name: "DevRepo", RootPath: "/srv/dev-repo"},
		},
	}
	a.gwMgr().RecordServerAgentIndex("dev-host", remoteIdx)
	a.scheduledTasks().ApplyList("dev-host", agentproto.ScheduledTaskListResult{
		TimeZone: "UTC",
		Tasks: []agentproto.ScheduledTask{
			{
				ID:        "task-dev",
				Title:     "Dev Issue Triage",
				Prompt:    "Triage dev issues",
				Enabled:   true,
				ProjectID: "proj-dev",
				Engine:    agentproto.EngineCodex,
				Schedule:  agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "10:00"},
			},
		},
	})

	devSt := a.settingsCtrl().RemoteDeviceSettings("dev-host")
	devSt.SrvConn.StatusLoaded = true
	devSt.FormState.DraftReady = true
	devSt.Status = kongproto.ServerStatus{Running: true, Version: "0.9.9-dev"}
	devSt.CodexAgyBins.CodexBinaryLoaded = true
	devSt.CodexAgyBins.CodexBinary = agentproto.ProviderBinaryState{
		Driver:           agentproto.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.200.0", // newer than 0.165.0
		Phase:            agentproto.BinaryPhaseIdle,
	}
	return a, devSt
}

func TestSettingsScheduledTasksScopedToSelectedDevice(t *testing.T) {
	a, devSt := seedTwoMachineSettingsApp(t)
	a.settingsCtrl().SelectSettingsTargetDevice("dev-host")
	a.settings.Navigate(settingsui.CategoryIndex("scheduled_tasks"))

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
	if got := a.settings.SchedTasks.EditorUI.Draft.ServerID; got != "dev-host" {
		t.Fatalf("New task draft.serverID = %q, want %q", got, "dev-host")
	}
	a.settings.SchedTasks.EditorUI.EditorOpen = false
	tt.Frame()

	// 3. Editing dev-host task and opening Model picker:
	//    - Codex catalog must NOT leak local Mac's Codex models ("Local Codex Model").
	//    - Once dev-host's Codex status arrives, it must echo "Dev Codex Model" without leaking local.
	//    - Favorites must echo dev-host's favorites ("Dev Claude Model"), NOT local's ("Local Codex Model"/"Local Claude Model").
	a.settings.OpenEditScheduledTaskEditor("dev-host", a.scheduledTasks().StateForServer("dev-host").Tasks[0])
	a.settings.SchedTasks.EditorUI.PickerOpen = true
	a.settings.SchedTasks.EditorUI.PickerListOpen = true
	a.settings.SchedTasks.EditorUI.PickerScope = agentproto.EngineCodex
	tt.Frame()
	if tt.HasText("Local Codex Model") {
		t.Fatalf("local Codex model leaked into dev-host scheduled task model picker, texts=%v", tt.Texts())
	}

	a.chatCtrl().ApplyCodexStatus("dev-host", agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/srv/bin/codex-dev",
		Models: []agentproto.ModelOption{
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
	if len(a.chatCtrl().State.ProviderStat.Daemon.Models) != 1 || a.chatCtrl().State.ProviderStat.Daemon.Models[0].Model != "local-codex-model" {
		t.Fatalf("remote applyCodexStatus clobbered local daemon models: %+v", a.chatCtrl().State.ProviderStat.Daemon.Models)
	}

	a.settings.SchedTasks.EditorUI.PickerScope = chat.ComposerScopeFavorites
	a.settings.SchedTasks.EditorUI.PickerFavOnly = true
	tt.Frame()
	if !tt.HasText("Dev Claude Model") {
		t.Fatalf("expected dev-host favorite model in picker, texts=%v", tt.Texts())
	}
	if tt.HasText("Local Codex Model") || tt.HasText("Local Claude Model") {
		t.Fatalf("local favorites leaked into dev-host scheduled task model picker, texts=%v", tt.Texts())
	}

	// Toggling a favorite in dev-host's editor removes it from dev-host's per-node NodeConfig
	// without touching local's NodeConfig or leaking local models into dev-host's filtered view.
	a.settings.SchedTasks.EditorUI.PickerScope = agentproto.EngineClaude
	a.settings.SchedTasks.EditorUI.PickerFavOnly = false
	tt.Frame()
	if star, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentModelFavoriteRemove()); ok {
		tt.ClickAt(star.Bounds.X+star.Bounds.W/2, star.Bounds.Y+star.Bounds.H/2)
		tt.Frame()
		for _, fav := range a.gwMgr().FavoriteModelsForServer("dev-host") {
			if fav == "claude:dev-claude-model" {
				t.Fatalf("expected claude:dev-claude-model removed from dev-host favorites, got %v", a.gwMgr().FavoriteModelsForServer("dev-host"))
			}
		}
		if len(a.gwMgr().FavoriteModelsForServer(localServerID)) != 2 {
			t.Fatalf("toggling dev-host favorite mutated local favorites: %v", a.gwMgr().FavoriteModelsForServer(localServerID))
		}
	}
	_ = devSt
}

func TestSettingsIntegrationsHistoryImportAndTranslationScopedToDevice(t *testing.T) {
	a, devSt := seedTwoMachineSettingsApp(t)
	a.chatCtrl().ApplyCodexStatus("dev-host", agentproto.DaemonStatus{
		Running: true,
		Models: []agentproto.ModelOption{
			{
				Model:                  "dev-codex-model",
				DisplayName:            "Dev Codex Model",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	})
	a.chatCtrl().State.Profiles = []agentproto.ExecutionProfile{
		{
			ID:                 agentproto.ProfileSlotExecutor,
			ProviderInstanceID: "codex:default",
			Driver:             agentproto.DriverCodex,
			Model:              "local-codex-model",
			Effort:             "medium",
		},
	}
	devSt.ExtCatalogState.ProfilesLoaded = true
	devSt.Profiles = []agentproto.ExecutionProfile{
		{
			ID:                 agentproto.ProfileSlotExecutor,
			ProviderInstanceID: "codex:default",
			Driver:             agentproto.DriverCodex,
			Model:              "dev-codex-model",
			Effort:             "high",
		},
	}
	a.settingsCtrl().SelectSettingsTargetDevice("dev-host")
	a.settings.Navigate(settingsui.CategoryIndex("integrations"))

	// Execution Profiles display name must resolve from dev-host's Codex catalog, not local.
	if got := a.settings.ProfileModelDisplayName(a.msg(), agentproto.DriverCodex, "codex:default", "dev-codex-model"); got != "Dev Codex Model" {
		t.Fatalf("dev-host ProfileModelDisplayName = %q, want %q", got, "Dev Codex Model")
	}
	if got := a.settings.ProfileModelDisplayName(a.msg(), agentproto.DriverCodex, "codex:default", "local-codex-model"); got == "Local Codex Model" {
		t.Fatalf("dev-host ProfileModelDisplayName leaked local Codex catalog: %q", got)
	}

	// History Import project options must ONLY list dev-host projects.
	opts := a.settings.HistoryImportProjectOptions(a.msg())
	for _, opt := range opts {
		if strings.Contains(opt.Label, "LocalRepo") || opt.Value == "proj-local" {
			t.Fatalf("local project leaked into dev-host History Import options: %+v", opts)
		}
	}
	if len(opts) != 1 || opts[0].Value != "@dev-host/proj-dev" {
		t.Fatalf("unexpected dev-host History Import options: %+v", opts)
	}

	// Translation card (under Plugins & Tools -> plugin_translation) echoes dev-host's
	// machine-local NodeConfig BaseURL and Model without leaking local's gateway URL.
	a.settings.Navigate(settingsui.CategoryIndex("tools"))
	a.settings.NavigateSubpage("plugin_translation")
	tt := testpreview.NewTester(t, a.settingsView, 920, 900)
	tt.Frame()
	if a.translation().BaseURLDraft != "https://dev-translate.example/v1" {
		t.Fatalf("translation baseURLDraft = %q, want dev-host URL", a.translation().BaseURLDraft)
	}
	if a.translation().ModelDraft != "dev-translate-model" {
		t.Fatalf("translation modelDraft = %q, want dev-host model", a.translation().ModelDraft)
	}

	// Switching back to local immediately re-echoes local's NodeConfig BaseURL and Model.
	a.settingsCtrl().SelectSettingsTargetDevice(localServerID)
	tt.Frame()
	if a.translation().BaseURLDraft != "https://local-translate.example/v1" {
		t.Fatalf("translation baseURLDraft after switching back to local = %q, want local URL", a.translation().BaseURLDraft)
	}
	if nc, ok := a.gwMgr().NodeConfigFor("dev-host"); !ok || nc.Translation.BaseURL != "https://dev-translate.example/v1" {
		t.Fatalf("dev-host NodeConfig translation mutated: ok=%v nc=%+v", ok, nc.Translation)
	}
}

func TestSettingsAdvancedGeneralNotificationsScopedToDevice(t *testing.T) {
	a, devSt := seedTwoMachineSettingsApp(t)
	a.shell().Notices.Permission = "denied"
	a.shell().Updater.Phase = shellui.UpdatePhaseAvailable
	a.shell().Updater.AvailableVersion = "9.9.9-local-only"
	a.prefs.Updates.Channel = "stable"
	a.prefs.Notifications.System = true
	a.prefs.Interface.FontSize = 15
	a.settingsCtrl().SelectSettingsTargetDevice("dev-host")

	tt := testpreview.NewTester(t, a.settingsView, 920, 760)

	// 1. General is a global MeshProfile page (not node-scoped);
	//    node-scoped pages like System & Creation (advanced) isolate local-only surfaces.
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	if settingsui.IsNodeScopedPage("general", "") {
		t.Fatal("General must be mesh-global, not node-scoped")
	}
	if !settingsui.IsNodeScopedPage("advanced", "") {
		t.Fatal("Advanced must remain node-scoped")
	}

	// 2. Sessions -> Advanced must echo mesh-wide PromptSuggestions from a.prefs
	//    and must NOT echo local Codex <0.165 footnote when targeting dev-host.
	a.prefs.Developer.PromptSuggestions = true
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("sessions_advanced")
	tt.Frame()
	for range 6 {
		if sw, ok := tt.AccessByRole(ui.RoleSwitch, a.msg().ExperimentalPromptSuggestionsTitle()); ok && sw.Bounds.Y >= 40 && sw.Bounds.Y+sw.Bounds.H <= 750 {
			break
		}
		tt.Scroll(500, 400, 0, 400)
		tt.Frame()
	}
	if tt.HasText("0.100.0") {
		t.Fatalf("local Codex version 0.100.0 leaked into dev-host Sessions -> Advanced footnote, texts=%v", tt.Texts())
	}
	if sw, ok := tt.AccessByRole(ui.RoleSwitch, a.msg().ExperimentalPromptSuggestionsTitle()); !ok || !sw.Checked {
		t.Fatalf("dev-host Prompt Suggestions switch ok=%v checked=%v, want true", ok, sw.Checked)
	}

	// 3. System & Creation (advanced) is node-scoped and must NOT echo local Creation Mode or local Logs storage.
	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	tt.Frame()
	if tt.HasText(a.msg().CreationDevCardTitle()) {
		t.Fatalf("local Creation Mode section leaked into dev-host Advanced settings, texts=%v", tt.Texts())
	}
	if tt.HasText(a.msg().LogsStorageTitle()) {
		t.Fatalf("local Logs storage section leaked into dev-host Advanced settings, texts=%v", tt.Texts())
	}
	_ = devSt
}

func TestSettingsAllTabsCrossMachineEchoIsolation(t *testing.T) {
	a, devSt := seedTwoMachineSettingsApp(t)
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2 // Local is Dark
	a.prefs.Interface.ShellTheme = "Use theme"
	a.server.PrefsSync.Draft.IrohRelays = []kongproto.CustomIrohRelay{
		{ID: "r-local", Name: "Local Relay", URL: "https://local-relay.example", Enabled: true},
	}
	localCustom := settingsui.NewImportedTheme("Local Custom Dark")
	localCustom.ID = "custom-local"
	localCustom.Appearance = "dark"
	a.prefs.Themes.Custom = []prefs.AppTheme{localCustom}

	devSt.FormState.Draft.IrohRelays = []kongproto.CustomIrohRelay{
		{ID: "r-dev", Name: "Dev Relay", URL: "https://dev-relay.example", Enabled: true},
	}
	// 1. Navigate to a node-scoped category (Devices) and verify settingsError is scoped per device.
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	a.setSettingsErrorForServer("dev-host", "dev-only-error")
	a.settingsCtrl().SelectSettingsTargetDevice(localServerID)
	if got := a.settingsErrorText(a.msg()); got != "" {
		t.Fatalf("dev-host settingsError leaked to local: %q", got)
	}
	a.settingsCtrl().SelectSettingsTargetDevice("dev-host")
	if got := a.settingsErrorText(a.msg()); got != "dev-only-error" {
		t.Fatalf("expected dev-host settingsError on dev-host, got %q", got)
	}
	a.clearSettingsError()

	// 2. Devices: PersonalIrohRelaysSnapshot under dev-host must NOT echo local a.server.draft.IrohRelays.
	relays, _ := a.subsystems.devices.PersonalIrohRelaysSnapshot()
	if len(relays) != 1 || relays[0].Name != "Dev Relay" {
		t.Fatalf("remote personalIrohRelaysSnapshot = %+v, want Dev Relay only", relays)
	}

	// 3. Appearance & General are global MeshProfile tabs (consistent across mesh nodes).
	tt := testpreview.NewTester(t, a.settingsView, 920, 900)
	a.settings.Navigate(settingsui.CategoryIndex("appearance"))
	tt.Frame()
	if !tt.HasText("Local Custom Dark") {
		t.Fatalf("expected MeshProfile custom theme on Appearance page")
	}

	// 4. Integrations: agentModelDisplayLabelForEngine must resolve remote Codex model,
	//    Translation drafts must resync when dev-host NodeConfig arrives asynchronously,
	//    and History Import / Profile status errors must be isolated per device.
	a.chatCtrl().ApplyCodexStatus("dev-host", agentproto.DaemonStatus{
		Running: true,
		Models: []agentproto.ModelOption{
			{Model: "dev-codex-model", DisplayName: "Dev Codex Model", IsDefault: true},
		},
	})
	if got := a.settingsCtrl().ModelDisplayLabelForEngine(a.msg(), "dev-host", agentproto.EngineCodex, "dev-codex-model"); got != "Dev Codex Model" {
		t.Fatalf("agentModelDisplayLabelForEngine(dev-host, codex) = %q, want Dev Codex Model", got)
	}
	if got := a.settingsCtrl().ModelDisplayLabelForEngine(a.msg(), "dev-host", agentproto.EngineCodex, ""); got != "Dev Codex Model" {
		t.Fatalf("agentModelDisplayLabelForEngine(dev-host, codex, default) = %q, want Dev Codex Model", got)
	}

	// Simulate async NodeConfig translation load transition (not loaded -> loaded):
	a.gw.Mu.Lock()
	delete(a.gw.NodeConfigs, "dev-host")
	a.gw.Mu.Unlock()
	a.translation().DraftsInitialized = false
	a.translation().EnsureSettingsDrafts("dev-host", &a.prefs.Translation)
	a.gw.Mu.Lock()
	a.gw.NodeConfigs["dev-host"] = kongproto.NodeConfig{
		Version: 2,
		Translation: kongproto.NodeTranslationServiceConfig{
			Enabled: true,
			BaseURL: "https://dev-async.example/v1",
			Model:   "dev-async-model",
		},
	}
	a.gw.Mu.Unlock()
	a.translation().EnsureSettingsDrafts("dev-host", &a.prefs.Translation)
	if a.translation().BaseURLDraft != "https://dev-async.example/v1" || a.translation().ModelDraft != "dev-async-model" {
		t.Fatalf("translation drafts stayed stale after async NodeConfig load: base=%q model=%q",
			a.translation().BaseURLDraft, a.translation().ModelDraft)
	}

	// History import state & profile error isolation:
	a.settings.HistoryImportStateFor("dev-host").ErrText = "dev-import-fail"
	if a.settings.Profiles.StatusErrorByServer == nil {
		a.settings.Profiles.StatusErrorByServer = make(map[string]string)
	}
	a.settings.Profiles.StatusErrorByServer["dev-host"] = "dev-profile-fail"
	if a.settings.HistoryImportStateFor(localServerID).ErrText != "" {
		t.Fatalf("dev-host history import error leaked to local")
	}
	if a.settings.Profiles.StatusErrorByServer[localServerID] != "" {
		t.Fatalf("dev-host profile error leaked to local")
	}

	// 9. Shortcuts (under General -> shortcuts subpage): navigating away to agents must cancel recording.
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	a.settings.NavigateSubpage("shortcuts")
	a.shortcuts().Recording = "client.font.increase"
	a.settings.Navigate(settingsui.CategoryIndex("agents"))
	a.shortcutSettingsDidNavigate()
	if a.shortcuts().Recording != "" {
		t.Fatalf("expected shortcutSettingsDidNavigate() to cancel recording on navigating to agents")
	}

	// 10. Archive & transient dialogs: switching device clears transient dialogs/queries, and disconnect invalidates remote *Loaded caches.
	a.settings.ArchiveFilter.Query = "dev-only-query"
	a.settings.ArchiveFilter.DeleteOpen = true
	a.settings.CLIRuntimes.CodexConfirmOpen = true
	a.settings.ResetConfirm.Open = true
	a.settingsCtrl().SelectSettingsTargetDevice(localServerID)
	if a.settings.ArchiveFilter.Query != "" || a.settings.ArchiveFilter.DeleteOpen || a.settings.CLIRuntimes.CodexConfirmOpen || a.settings.ResetConfirm.Open {
		t.Fatalf("selectSettingsTargetDevice left stale transient modal/query state")
	}
	a.invalidateRemoteDeviceSettingsCache("dev-host")
	if devSt.SrvConn.StatusLoaded || devSt.CodexAgyBins.CodexBinaryLoaded {
		t.Fatalf("invalidateRemoteDeviceSettingsCache did not clear *Loaded flags")
	}
}

func TestModelPickerSWRFavoritesAndLoadingState(t *testing.T) {
	a, _ := seedTwoMachineSettingsApp(t)
	a.chatCtrl().ApplyCodexStatus("dev-host", agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/srv/bin/codex-dev",
		Models: []agentproto.ModelOption{
			{Model: "dev-codex-model", DisplayName: "Dev Codex Model", IsDefault: true},
		},
	})
	a.chatCtrl().ApplyAntigravityStatus("dev-host", agentproto.AntigravityStatus{
		Installed: false,
	})

	// 1. Favorites on dev-host read dev-host's per-node NodeConfig only, filtering out
	//    stale/Mac-only models while never showing local-only favorites.
	a.gw.Mu.Lock()
	localNC := a.gw.NodeConfigs[localServerID]
	localNC.Integrations.FavoriteModels = []string{
		"codex:local-codex-model",
		"codex:__default__",
		"claude:local-claude-model",
		"antigravity:mac-only-agy",
		"orchestration:orchestrator",
	}
	a.gw.NodeConfigs[localServerID] = localNC
	devNC := a.gw.NodeConfigs["dev-host"]
	devNC.Integrations.FavoriteModels = []string{
		"codex:dev-codex-model",
		"claude:dev-claude-model",
		"antigravity:mac-only-agy",
	}
	a.gw.NodeConfigs["dev-host"] = devNC
	a.gw.Mu.Unlock()
	favs := a.chatCtrl().FavoriteComposerModelRows(a.msg(), "dev-host", true, agentproto.EngineCodex)
	if len(favs) != 2 {
		t.Fatalf("dev-host favorites = %+v, want 2 valid dev-host models only", favs)
	}
	for _, fr := range favs {
		if fr.Value == "local-codex-model" || fr.Value == "mac-only-agy" || fr.Value == "" || fr.Value == "orchestrator" {
			t.Fatalf("ghost/local model leaked into dev-host favorites: %+v", fr)
		}
	}

	// 2. Model picker renders calm Loading indicator when engine catalog is actively fetching.
	a.gw.Mu.Lock()
	a.gw.Nodes["dev-host"].Providers.DaemonStatus = agentproto.DaemonStatus{}
	a.gw.Nodes["dev-host"].Providers.DaemonLoaded = false
	a.gw.Nodes["dev-host"].Providers.DaemonLoading = true
	a.gw.Mu.Unlock()

	if !a.settingsCtrl().ModelCatalogLoadingForEngine("dev-host", agentproto.EngineCodex) {
		t.Fatal("expected modelCatalogLoadingForEngine(dev-host, codex) == true while daemonLoading")
	}
	a.settingsCtrl().SelectSettingsTargetDevice("dev-host")
	a.settings.Navigate(settingsui.CategoryIndex("scheduled_tasks"))
	a.settings.OpenEditScheduledTaskEditor("dev-host", a.scheduledTasks().StateForServer("dev-host").Tasks[0])
	a.settings.SchedTasks.EditorUI.PickerOpen = true
	a.settings.SchedTasks.EditorUI.PickerListOpen = true
	a.settings.SchedTasks.EditorUI.PickerScope = agentproto.EngineCodex
	a.settings.SchedTasks.EditorUI.PickerFavOnly = false
	tt := testpreview.NewTester(t, a.settingsView, 920, 640)
	tt.Frame()
	if !tt.HasText(a.msg().ExplorerLoading()) {
		t.Fatalf("expected Loading indicator while dev-host Codex catalog is fetching, texts=%v", tt.Texts())
	}

	// 3. External CLI model cache failure must NOT permanently lock extModelsLoaded=true,
	//    and clearExternalEngineModelsCacheForServer must clear retry cooldown for that server only.
	a.gwMgr().EnsureExtCLIMaps()
	devKey := a.gwMgr().ExternalEngineModelsKey("dev-host", agentproto.EngineCursor)
	localKey := a.gwMgr().ExternalEngineModelsKey(localServerID, agentproto.EngineCursor)
	a.chatCtrl().State.BinExtB.ExtModelsLoaded[localKey] = true
	a.chatCtrl().State.BinExtB.ExtModelsFailedAt[devKey] = tt.Now()
	if a.chatCtrl().State.BinExtB.ExtModelsLoaded[devKey] {
		t.Fatal("failed ext CLI fetch must not mark extModelsLoaded=true")
	}
	a.clearExternalEngineModelsCacheForServer("dev-host")
	if _, ok := a.chatCtrl().State.BinExtB.ExtModelsFailedAt[devKey]; ok {
		t.Fatal("clearExternalEngineModelsCacheForServer did not clear dev-host failedAt")
	}
	if !a.chatCtrl().State.BinExtB.ExtModelsLoaded[localKey] {
		t.Fatal("clearExternalEngineModelsCacheForServer cleared local server cache")
	}

	// 4. Remote provider_status_changed push must update dev-host without touching local.
	a.gwMgr().HandleMeshNodeEvent("dev-host", kongrpc.SequencedEvent{
		Type: "provider_status_changed",
		Data: []byte(`{"driver":"codex","running":true,"detail":{"running":true,"codex_path":"/srv/bin/codex-v2","models":[{"model":"dev-codex-v2","display_name":"Dev Codex V2","is_default":true}]}}`),
	})
	if st, ok := a.chatCtrl().CodexStatusForServer("dev-host"); !ok || len(st.Models) != 1 || st.Models[0].Model != "dev-codex-v2" {
		t.Fatalf("remote provider_status_changed did not update dev-host status: ok=%v st=%+v", ok, st)
	}
	if len(a.chatCtrl().State.ProviderStat.Daemon.Models) != 1 || a.chatCtrl().State.ProviderStat.Daemon.Models[0].Model != "local-codex-model" {
		t.Fatalf("remote provider_status_changed clobbered local Codex models: %+v", a.chatCtrl().State.ProviderStat.Daemon.Models)
	}
}

func TestRemoteMachineSwitchUpdatesModelPickerAgentsFavoritesAndEmptyStates(t *testing.T) {
	a, _ := seedTwoMachineSettingsApp(t)
	a.chatCtrl().State.ProviderStat.AntigravityLoaded = true
	a.chatCtrl().State.ProviderStat.Antigravity = agentproto.AntigravityStatus{
		Installed:  true,
		BinaryPath: "/usr/local/bin/agy",
		Account:    agentproto.AccountStatus{SignedIn: true, AccountLabel: "mac@example.com"},
		Models: []agentproto.ModelOption{
			{Model: "gemini-4-carbon", DisplayName: "Gemini 4 Carbon", IsDefault: true},
		},
	}
	a.gw.Mu.Lock()
	localNC := a.gw.NodeConfigs[localServerID]
	localNC.Integrations.FavoriteModels = []string{
		"antigravity:gemini-4-carbon",
		"codex:local-codex-model",
		"codex:__default__",
		"orchestration:orchestrator",
	}
	a.gw.NodeConfigs[localServerID] = localNC
	devNC := a.gw.NodeConfigs["dev-host"]
	devNC.Integrations.FavoriteModels = []string{
		"codex:dev-codex-model",
	}
	a.gw.NodeConfigs["dev-host"] = devNC
	a.gw.Mu.Unlock()
	a.prefs.Interface.FavoriteModels = append([]string(nil), localNC.Integrations.FavoriteModels...)

	// 1. Before dev-host catalogs finish loading, switching to @dev-host/proj-dev must NOT
	//    leak local Mac favorites or show uninstalled Antigravity.
	a.gw.Mu.Lock()
	devNode := a.gw.Nodes["dev-host"]
	devNode.Providers = meshNodeProviderSnapshots{}
	a.gw.Mu.Unlock()
	a.gwMgr().EnsureExtCLIMaps()
	a.chatCtrl().State.BinExtB.ExtBinariesServerLoaded["dev-host"] = true

	remoteProjID := qualifyServerEntityID("dev-host", "proj-dev")
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)

	a.chatCtrl().AgentSelectProjectForPane(blk.ID, "proj-local")
	pv.PickerUI.ModelPickerOpen = true
	pv.PickerUI.ModelListOpen = true
	pv.PickerUI.ModelPickerScope = agentproto.EngineAntigravity

	a.chatCtrl().AgentSelectProjectForPane(blk.ID, remoteProjID)
	if pv.PickerUI.ModelPickerScope != "" {
		t.Fatalf("expected project switch to clear stale modelPickerScope, got %q", pv.PickerUI.ModelPickerScope)
	}
	if preFavs := a.chatCtrl().FavoriteComposerModelRows(a.msg(), "dev-host", true, agentproto.EngineCodex); len(preFavs) != 0 {
		t.Fatalf("expected 0 favorites before dev-host catalogs load, got %+v", preFavs)
	}
	for _, ag := range a.chatCtrl().AvailableComposerAgents(a.msg(), "dev-host") {
		if ag.ID == agentproto.EngineAntigravity {
			t.Fatalf("unexpected uninstalled Antigravity on dev-host before status load")
		}
	}

	// 2. Load dev-host status: Codex ready, Antigravity NOT installed, Claude installed but signed out.
	a.chatCtrl().ApplyCodexStatus("dev-host", agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/srv/bin/codex-dev",
		Models: []agentproto.ModelOption{
			{Model: "dev-codex-model", DisplayName: "Dev Codex Model", IsDefault: true, SupportedEfforts: []string{"low", "high"}},
		},
	})
	a.chatCtrl().ApplyAntigravityStatus("dev-host", agentproto.AntigravityStatus{Installed: false})
	a.settingsCtrl().ApplyClaudeStatus("dev-host", agentproto.ClaudeStatus{
		Installed:  true,
		BinaryPath: "/srv/bin/claude",
		AuthStatus: agentproto.ClaudeAuthStatusUnauthenticated,
		Account:    agentproto.AccountStatus{SignedIn: false},
	})

	// Switching from local Mac (scope="antigravity") to @dev-host/proj-dev resets scope and hides Antigravity.
	a.chatCtrl().AgentSelectProjectForPane(blk.ID, "proj-local")
	pv.PickerUI.ModelPickerOpen = true
	pv.PickerUI.ModelListOpen = true
	pv.PickerUI.ModelPickerScope = agentproto.EngineAntigravity
	a.chatCtrl().AgentSelectProjectForPane(blk.ID, remoteProjID)

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	if tt.HasText("Antigravity") {
		t.Fatalf("expected uninstalled Antigravity absent from dev-host picker rail, texts=%v", tt.Texts())
	}

	// 3. Favorites on dev-host must show ONLY Dev Codex Model (even while SWR daemonLoading is true).
	a.gw.Mu.Lock()
	a.gw.Nodes["dev-host"].Providers.DaemonLoading = true
	a.gw.Mu.Unlock()
	favRail, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentModelFavorites())
	if !ok {
		t.Fatalf("missing Favorites button in dev-host picker rail, texts=%v", tt.Texts())
	}
	tt.ClickAt(favRail.Bounds.X+favRail.Bounds.W/2, favRail.Bounds.Y+favRail.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Dev Codex Model") {
		t.Fatalf("expected Dev Codex Model in dev-host Favorites, texts=%v", tt.Texts())
	}
	if tt.HasText("Local Codex Model") || tt.HasText("Gemini 4 Carbon") {
		t.Fatalf("local Mac favorite leaked into dev-host Favorites, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "remote-picker-favorites-dark.png", tt)

	// 4. Clicking signed-out Claude Code renders ClaudeStatusAuthRequired instead of a fake Default Model row.
	claudeRail, ok := tt.AccessByRole(ui.RoleButton, a.msg().ComposerEngineClaude())
	if !ok {
		t.Fatalf("missing Claude Code rail button on dev-host, texts=%v", tt.Texts())
	}
	tt.ClickAt(claudeRail.Bounds.X+claudeRail.Bounds.W/2, claudeRail.Bounds.Y+claudeRail.Bounds.H/2)
	tt.Frame()
	if !tt.HasText(a.msg().ClaudeStatusAuthRequired()) {
		t.Fatalf("expected ClaudeStatusAuthRequired empty state for signed-out Claude on dev-host, texts=%v", tt.Texts())
	}
	if opt, ok := tt.AccessByRole(ui.RoleOption, a.msg().AgentModelDefault()); ok {
		t.Fatalf("unexpected fake Default Model row %+v for signed-out Claude on dev-host, texts=%v", opt, tt.Texts())
	}

	// Capture Light zh-Hans snapshot on Favorites scope.
	tt.ClickAt(favRail.Bounds.X+favRail.Bounds.W/2, favRail.Bounds.Y+favRail.Bounds.H/2)
	a.prefs.Interface.Language = "zh-Hans"
	tt.SetDark(false)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleOption, "默认模型"); ok || !tt.HasText("收藏") || tt.HasText("Antigravity") {
		t.Fatalf("unexpected zh-Hans remote picker state, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "remote-picker-favorites-light-zh.png", tt)
}
