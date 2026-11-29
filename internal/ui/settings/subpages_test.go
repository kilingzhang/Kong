package settings

import (
	"encoding/json"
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
	host.binSnaps = map[string]CLIRuntimeBinarySnapshot{
		agentproto.EngineCodex: {
			State: agentproto.ProviderBinaryState{
				Driver:           agentproto.EngineCodex,
				Installed:        true,
				InstalledVersion: "0.9.0",
				ManagedInstalled: true,
				ManagedVersion:   "0.9.0",
				Source:           agentproto.BinarySourceManaged,
				CanRemoveManaged: true,
				CanRemove:        true,
			},
		},
	}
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
